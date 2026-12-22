package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/engine/interpreter"
	"github.com/mh-language/mhl-core-runtime/internal/engine/runtime"
	"github.com/mh-language/mhl-core-runtime/internal/execsvc"
	"github.com/mh-language/mhl-core-runtime/internal/extension"
	"github.com/mh-language/mhl-core-runtime/internal/extension/external"
	"github.com/mh-language/mhl-core-runtime/internal/features/auth"
	"github.com/mh-language/mhl-core-runtime/internal/features/cron"
	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
	"github.com/mh-language/mhl-core-runtime/internal/lang/lint"
	"github.com/mh-language/mhl-core-runtime/internal/lang/parser"
)

// Seams for tests (export_test.go).
var (
	// cronBackend is this machine's scheduler.
	cronBackend = cron.SystemBackend
	// cronRegistry is ~/.mhl/cron.
	cronRegistry = cron.DefaultRegistry
	// cronSpawn starts a fired job's `mhl cron run`, detached.
	cronSpawn = spawnCronRun
	// cronNow is the clock.
	cronNow = time.Now
)

// cronKeepRuns is how many run files a tick keeps per job.
const cronKeepRuns = 50

const cronUsage = "usage: mhl cron <add|list|run|logs|remove> [args] (see `mhl cron --help`)"

// runCron implements `mhl cron`: schedule workflows on this machine. The
// operating system runs one entry, `mhl cron tick`, every minute; the tick
// reads the jobs under ~/.mhl/cron and starts `mhl cron run <id>` for each
// one due. A run enters the directory the job was added from and calls the
// same code as `mhl run`, so it behaves as if typed there. See
// docs/MHL-CRON.md.
func runCron(args []string, out io.Writer) error {
	if goruntime.GOOS == "windows" {
		return cron.ErrUnsupported
	}
	if len(args) == 0 {
		return errors.New(cronUsage)
	}
	switch args[0] {
	case "add":
		return cronAdd(args[1:], out)
	case "list", "ls":
		return cronList(args[1:], out)
	case "run":
		return cronRun(args[1:], out)
	case "logs":
		return cronLogs(args[1:], out)
	case "remove", "rm", "del":
		return cronRemove(args[1:], out)
	case "tick":
		return cronTick(out)
	default:
		return fmt.Errorf("unknown cron subcommand %q\n%s", args[0], cronUsage)
	}
}

// cronAdd implements:
//
//	mhl cron add <expr> <file.mh> [--workflow <name>] [--input key=value ...] [--env-file <path> ...]
//	             [--name <id>] [--replace] [--state-dir <dir>] [--catch-up once|skip] [--pin] [--no-install]
//
// It validates the job the way `mhl run --dry-run` would, in the job's own
// environment (its env files loaded), executes nothing, records it and
// installs the dispatcher if it is not in place.
func cronAdd(args []string, out io.Writer) error {
	args, envFiles, err := takeEnvFiles(args)
	if err != nil {
		return err
	}
	if len(args) < 2 || strings.HasPrefix(args[0], "-") || strings.HasPrefix(args[1], "-") {
		return errors.New(`usage: mhl cron add <expr> <file.mh> [--workflow <name>] [--input key=value ...] [--env-file <path> ...] [--name <id>] [--replace] [--state-dir <dir>] [--catch-up once|skip] [--pin] [--no-install]` +
			"\n  e.g. mhl cron add \"0 5 * * *\" daily.mh --input days=7")
	}
	expr, file := args[0], args[1]
	var workflow, name, stateDir string
	var rawInputs []string
	var replace, pin, noInstall bool
	catchUp := cron.CatchUpOnce
	inputs := map[string]any{}
	for i := 2; i < len(args); i++ {
		flag := args[i]
		value := func() (string, error) {
			if i+1 >= len(args) {
				return "", fmt.Errorf("%s requires a value", flag)
			}
			i++
			return args[i], nil
		}
		switch flag {
		case "--workflow":
			if workflow, err = value(); err != nil {
				return err
			}
		case "--input":
			kv, err := value()
			if err != nil {
				return err
			}
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				return fmt.Errorf("--input expects key=value, got %q", kv)
			}
			inputs[k] = v
			rawInputs = append(rawInputs, kv)
		case "--name":
			if name, err = value(); err != nil {
				return err
			}
		case "--state-dir":
			if stateDir, err = value(); err != nil {
				return err
			}
		case "--catch-up":
			if catchUp, err = value(); err != nil {
				return err
			}
			if catchUp != cron.CatchUpOnce && catchUp != cron.CatchUpSkip {
				return fmt.Errorf("--catch-up must be once or skip, got %q", catchUp)
			}
		case "--replace":
			replace = true
		case "--pin":
			pin = true
		case "--no-install":
			noInstall = true
		default:
			return fmt.Errorf("unknown flag %q", flag)
		}
	}

	sched, err := cron.Parse(expr)
	if err != nil {
		return err
	}
	now := cronNow()
	upcoming := nextOccurrences(sched, now, 3)
	if len(upcoming) == 0 {
		return fmt.Errorf("cron expression %q never fires", expr)
	}
	backend, err := cronBackend()
	if err != nil {
		return err
	}
	reg, err := cronRegistry()
	if err != nil {
		return err
	}
	id := name
	existed := false
	if id != "" {
		if err := cron.ValidID(id); err != nil {
			return err
		}
		existed = reg.Exists(id)
		if existed && !replace {
			return fmt.Errorf("a cron job named %q exists: pass --replace to update it", id)
		}
	} else {
		if replace {
			return errors.New("--replace needs --name: the job to replace")
		}
		if id, err = reg.NewID(); err != nil {
			return err
		}
	}

	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	if file, err = filepath.Abs(file); err != nil {
		return err
	}
	if _, err := os.Stat(file); err != nil {
		return err
	}
	for i, e := range envFiles {
		if envFiles[i], err = filepath.Abs(e); err != nil {
			return err
		}
		if _, err := os.Stat(envFiles[i]); err != nil {
			return fmt.Errorf("--env-file: %w", err)
		}
	}
	if stateDir == "" {
		stateDir = filepath.Join(reg.JobDir(id), "state")
	} else if stateDir, err = filepath.Abs(stateDir); err != nil {
		return err
	}

	// Validate in the job's environment: its env files (or dir's .env) set
	// what env() and `limits` read when it runs.
	if err := loadEnvFiles(envFiles); err != nil {
		return err
	}
	pipeline, digest, problems, warnings, err := validateCronJob(file, workflow, inputs, dir)
	if err != nil {
		return err
	}
	if sched.EveryMinute() {
		warnings = append(warnings, `the minute field is "*": this runs every minute while the other fields match`)
	}
	for _, kv := range rawInputs {
		if k, _, _ := strings.Cut(kv, "="); auth.LooksSecretName(k) {
			warnings = append(warnings, fmt.Sprintf("input %q looks like a secret: inputs are stored in plain text under %s; put secrets in an env file", k, reg.Dir))
		}
	}
	if w := protectedFolder(dir); w != "" {
		warnings = append(warnings, w)
	}
	for _, w := range warnings {
		fmt.Fprintln(out, "warning:", w)
	}
	if len(problems) > 0 {
		for _, p := range problems {
			fmt.Fprintln(out, "  -", p)
		}
		return fmt.Errorf("not scheduled: %d problem(s)", len(problems))
	}

	job := &cron.Job{
		ID: id, Schedule: sched.String(), File: file, Workflow: pipeline,
		Inputs: rawInputs, Dir: dir, EnvFiles: envFiles, StateDir: stateDir,
		Path: os.Getenv("PATH"), Digest: digest, Pin: pin, CatchUp: catchUp,
		MHLVersion: Version, Created: now,
	}
	if err := reg.Save(job); err != nil {
		return err
	}
	entry := cron.Entry{Exe: cronExecutable(), Log: reg.TickLog()}
	installed := ""
	if !noInstall {
		if err := backend.Install(entry); err != nil {
			if !existed {
				_ = reg.Remove(id)
			}
			return fmt.Errorf("installing the scheduler (%s): %w", backend.Name(), err)
		}
		installed = backend.Name()
	}

	verb := "scheduled"
	if existed {
		verb = "replaced"
	}
	fmt.Fprintf(out, "%s %s: %s from %s\n", verb, id, pipeline, file)
	fmt.Fprintf(out, "  when:   %s (local time)\n", sched.Describe())
	fmt.Fprintf(out, "  next:   %s\n", formatTimes(upcoming))
	fmt.Fprintf(out, "  runs in %s, state in %s\n", dir, stateDir)
	if installed != "" {
		fmt.Fprintf(out, "the scheduler is installed (%s)\n", installed)
	} else {
		fmt.Fprintf(out, "the scheduler was not installed (--no-install); have your system run this every minute:\n%s\n", backend.Show(entry))
	}
	fmt.Fprintf(out, "try it now: mhl cron run %s\n", id)
	return nil
}

// validateCronJob checks what `mhl run --dry-run` checks — parse, imports,
// lint, the input contract — plus what an unattended run cannot see
// through: a workflow that may pause for a human, and a broken extension
// in the project's lock. It returns the workflow's resolved name and its
// definition digest. A problem refuses the job; a warning does not.
func validateCronJob(file, workflow string, inputs map[string]any, dir string) (name, digest string, problems, warnings []string, err error) {
	prog, err := loadCronProgram(file)
	if err != nil {
		return "", "", nil, nil, err
	}
	pipeline, err := runtime.FindPipeline(prog, workflow)
	if err != nil {
		return "", "", nil, nil, err
	}
	for _, f := range lint.File(file) {
		msg := fmt.Sprintf("%s:%d:%d %s", f.File, f.Line, f.Column, f.Message)
		if f.IsWarning() {
			warnings = append(warnings, msg)
		} else {
			problems = append(problems, msg)
		}
	}
	ins, err := execsvc.Inspect(execsvc.Request{Program: prog, File: file, Workflow: pipeline.Name, Inputs: inputs})
	if err != nil {
		return "", "", nil, nil, err
	}
	for _, n := range ins.MissingInputs {
		problems = append(problems, fmt.Sprintf("missing input %q: pass --input %s=<value>", n, n))
	}
	for _, n := range ins.UnknownInputs {
		problems = append(problems, fmt.Sprintf("unknown input %q: %s declares no such input", n, pipeline.Name))
	}
	problems = append(problems, ins.InvalidInputs...)
	if pipeline.CanPause() {
		where := append([]string(nil), pipeline.PauseSteps...)
		for _, in := range pipeline.Inputs {
			if in.Stage != "" && in.Required() {
				where = append(where, fmt.Sprintf("input %s of stage %s", in.Name, in.Stage))
			}
		}
		problems = append(problems, fmt.Sprintf("%s can pause for a human (%s): a scheduled run has nobody to resume it, and mhl cron does not support that yet", pipeline.Name, strings.Join(where, ", ")))
	}
	statuses, err := external.Inspect(dir)
	if err != nil {
		problems = append(problems, fmt.Sprintf("reading %s: %v", external.LockPath, err))
	}
	for _, s := range statuses {
		if !s.OK && !s.Shadowed && s.Origin == extension.OriginProject {
			problems = append(problems, fmt.Sprintf("extension %q: %s (see `mhl extension doctor`)", s.ID, s.Problem))
		}
	}
	return pipeline.Name, runtime.DefinitionDigest(prog, pipeline.Name), problems, warnings, nil
}

// loadCronProgram parses file and resolves its imports, as `mhl run` does.
func loadCronProgram(file string) (*ast.Program, error) {
	src, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	prog, err := parser.ParseCached(file, string(src))
	if err != nil {
		return nil, fmt.Errorf("parsing %s: %w", file, err)
	}
	if err := interpreter.ResolveImports(file, prog); err != nil {
		return nil, err
	}
	return prog, nil
}

// protectedFolder warns, on macOS, about a job directory under a folder the
// system guards (TCC): a process started by launchd may be denied access
// there without any visible prompt.
func protectedFolder(dir string) string {
	if goruntime.GOOS != "darwin" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	for _, sub := range []string{"Desktop", "Documents", "Downloads", filepath.Join("Library", "Mobile Documents")} {
		p := filepath.Join(home, sub)
		if dir == p || strings.HasPrefix(dir, p+string(filepath.Separator)) {
			return fmt.Sprintf("%s is under ~/%s, which macOS guards: a scheduled run may be denied access there; prefer a directory outside it", dir, sub)
		}
	}
	return ""
}

// cronExecutable is the mhl binary the dispatcher entry runs: the `mhl`
// found on PATH when it is this same binary — a path that survives an
// upgrade (/opt/homebrew/bin/mhl rather than its versioned Cellar target)
// — else this binary's own path.
func cronExecutable() string {
	exe, err := os.Executable()
	if err != nil {
		return "mhl"
	}
	if p, err := exec.LookPath("mhl"); err == nil {
		if abs, err := filepath.Abs(p); err == nil && sameFile(abs, exe) {
			return abs
		}
	}
	return exe
}

func sameFile(a, b string) bool {
	ai, err := os.Stat(a)
	if err != nil {
		return false
	}
	bi, err := os.Stat(b)
	return err == nil && os.SameFile(ai, bi)
}

// nextOccurrences returns up to n occurrences after t.
func nextOccurrences(s *cron.Schedule, t time.Time, n int) []time.Time {
	var out []time.Time
	for len(out) < n {
		next, ok := s.Next(t)
		if !ok {
			break
		}
		out = append(out, next)
		t = next
	}
	return out
}

const cronTimeLayout = "2006-01-02 15:04"

func formatTimes(ts []time.Time) string {
	parts := make([]string, len(ts))
	for i, t := range ts {
		parts[i] = t.Format(cronTimeLayout)
	}
	return strings.Join(parts, ", ")
}

// cronRun implements `mhl cron run <id>`: what the dispatcher starts for a
// due job (with --scheduled <RFC 3339 time>), and what a user runs to try
// a job now. It holds the job's lock for the whole run — a run still going
// makes this one a "skipped" firing — enters the job's directory, restores
// its PATH, checks the workflow's digest, then runs it through the same
// code as `mhl run --format jsonl`, into a new run file.
func cronRun(args []string, out io.Writer) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return errors.New("usage: mhl cron run <id>")
	}
	id := args[0]
	var scheduled *time.Time
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "--scheduled":
			if i+1 >= len(args) {
				return errors.New("--scheduled requires a time")
			}
			i++
			t, err := time.Parse(time.RFC3339, args[i])
			if err != nil {
				return fmt.Errorf("--scheduled: %w", err)
			}
			scheduled = &t
		default:
			return fmt.Errorf("unknown flag %q", args[i])
		}
	}
	reg, err := cronRegistry()
	if err != nil {
		return err
	}
	job, err := reg.Load(id)
	if err != nil {
		return err
	}
	started := cronNow()
	f, err := reg.CreateRun(id, started)
	if err != nil {
		return err
	}
	defer f.Close()
	hdr := cron.Header{Type: "cron", Job: id, Scheduled: scheduled, Started: started, MHLVersion: Version}
	skip := func(status, reason string) error {
		_ = cron.WriteLine(f, hdr)
		_ = cron.WriteLine(f, cron.Skip{Type: "cron_skip", Status: status, Reason: reason})
		fmt.Fprintf(out, "%s: %s: %s\n", id, status, reason)
		return fmt.Errorf("%s: %s", status, reason)
	}

	lock, err := cron.TryLock(reg.RunLock(id))
	if errors.Is(err, cron.ErrLocked) {
		return skip(cron.StatusSkipped, "the previous run is still going")
	}
	if err != nil {
		return err
	}
	defer lock.Unlock()

	// The run behaves as if typed in the job's directory. Both are put
	// back afterwards, for an in-process caller.
	if prev, err := os.Getwd(); err == nil {
		defer os.Chdir(prev)
	}
	if err := os.Chdir(job.Dir); err != nil {
		return skip(cron.StatusRefused, fmt.Sprintf("entering %s: %v", job.Dir, err))
	}
	if job.Path != "" {
		defer os.Setenv("PATH", os.Getenv("PATH"))
		os.Setenv("PATH", job.Path)
	}
	prog, err := loadCronProgram(job.File)
	if err != nil {
		return skip(cron.StatusRefused, err.Error())
	}
	hdr.Changed = runtime.DefinitionDigest(prog, job.Workflow) != job.Digest
	if hdr.Changed && job.Pin {
		return skip(cron.StatusRefused, fmt.Sprintf("%s changed since it was scheduled (--pin): schedule it again with `mhl cron add ... --name %s --replace`", job.Workflow, id))
	}
	if err := os.MkdirAll(job.StateDir, 0o700); err != nil {
		return skip(cron.StatusRefused, err.Error())
	}
	if err := cron.WriteLine(f, hdr); err != nil {
		return err
	}

	runArgs := []string{job.File, "--workflow", job.Workflow, "--format", "jsonl", "--state-dir", job.StateDir}
	for _, in := range job.Inputs {
		runArgs = append(runArgs, "--input", in)
	}
	for _, e := range job.EnvFiles {
		runArgs = append(runArgs, "--env-file", e)
	}
	runErr := runPipeline(runArgs, f)
	st, _ := cron.ReadRun(f.Name())
	if st.Status == cron.StatusUnfinished && runErr != nil {
		// It failed before the run began (an env file, the extensions):
		// give the file the outcome line every run file ends with.
		_ = cron.WriteLine(f, map[string]any{"type": "result", "ok": false, "error": auth.Redact(runErr.Error())})
	}
	if scheduled == nil {
		// By hand: show what happened, as `mhl cron logs` would.
		if err := renderCronRun(out, f.Name(), job); err != nil {
			return err
		}
	} else if st, err := cron.ReadRun(f.Name()); err == nil {
		fmt.Fprintf(out, "%s %s: %s\n", started.Format(time.RFC3339), id, st.Status)
	}
	return runErr
}

// cronTick implements `mhl cron tick`, which the system runs every minute:
// it starts each due job's run, detached, and records missed occurrences.
// A second tick while one is still going exits at once.
func cronTick(out io.Writer) error {
	reg, err := cronRegistry()
	if err != nil {
		return err
	}
	if err := reg.Init(); err != nil {
		return err
	}
	lock, err := cron.TryLock(reg.TickLock())
	if errors.Is(err, cron.ErrLocked) {
		return nil
	}
	if err != nil {
		return err
	}
	defer lock.Unlock()
	now := cronNow()
	logf := func(format string, a ...any) {
		fmt.Fprintf(out, now.Format(time.RFC3339)+" "+format+"\n", a...)
	}
	if err := reg.MarkTick(now); err != nil {
		logf("recording the tick: %v", err)
	}
	jobs, problems, err := reg.List()
	if err != nil {
		return err
	}
	for _, p := range problems {
		logf("%v", p)
	}
	for _, j := range jobs {
		sched, err := cron.Parse(j.Schedule)
		if err != nil {
			logf("%s: %v", j.ID, err)
			continue
		}
		d := cron.Decide(sched, reg.LastScheduled(j), now, j.CatchUp)
		switch {
		case d.Missed:
			// Before the record, like a firing: at most once.
			if err := reg.SetLastScheduled(j.ID, d.Scheduled); err != nil {
				logf("%s: %v", j.ID, err)
				continue
			}
			if f, err := reg.CreateRun(j.ID, now); err == nil {
				_ = cron.WriteLine(f, cron.Header{Type: "cron", Job: j.ID, Scheduled: &d.Scheduled, Started: now, MHLVersion: Version})
				_ = cron.WriteLine(f, cron.Skip{Type: "cron_skip", Status: cron.StatusMissed, Reason: fmt.Sprintf("due at %s, more than %s ago, while the machine was off or asleep (--catch-up skip)", d.Scheduled.Format(cronTimeLayout), cron.Grace)})
				f.Close()
			}
		case d.Fire:
			if err := reg.SetLastScheduled(j.ID, d.Scheduled); err != nil {
				logf("%s: %v", j.ID, err)
				continue
			}
			if err := cronSpawn(reg, j.ID, d.Scheduled); err != nil {
				logf("%s: starting the run: %v", j.ID, err)
			}
		}
		// Never while a run is going: its file may no longer be the newest
		// once skipped firings pile up behind it.
		if !cron.Held(reg.RunLock(j.ID)) {
			if err := reg.PruneRuns(j.ID, cronKeepRuns); err != nil {
				logf("%s: pruning runs: %v", j.ID, err)
			}
		}
	}
	return nil
}

// spawnCronRun starts `mhl cron run <id> --scheduled <t>` with this binary,
// detached, its output appended to the job's cron.log.
func spawnCronRun(reg *cron.Registry, id string, scheduled time.Time) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return cron.SpawnDetached(exe, []string{"cron", "run", id, "--scheduled", scheduled.Format(time.RFC3339)}, reg.RunLog(id))
}

// cronRemove implements `mhl cron remove <id>`: the job, its runs and its
// default state go; with the last job, the dispatcher entry goes too.
func cronRemove(args []string, out io.Writer) error {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return errors.New("usage: mhl cron remove <id>")
	}
	id := args[0]
	reg, err := cronRegistry()
	if err != nil {
		return err
	}
	if cron.Held(reg.RunLock(id)) {
		return fmt.Errorf("a run of %s is in progress: wait for it to end, then remove the job", id)
	}
	if err := reg.Remove(id); err != nil {
		return err
	}
	fmt.Fprintf(out, "removed %s\n", id)
	jobs, problems, err := reg.List()
	if err != nil || len(jobs) > 0 || len(problems) > 0 {
		return err
	}
	backend, err := cronBackend()
	if err != nil {
		return nil
	}
	if ok, err := backend.Installed(); err != nil || !ok {
		return err
	}
	if err := backend.Uninstall(); err != nil {
		return fmt.Errorf("removing the scheduler (%s): %w", backend.Name(), err)
	}
	fmt.Fprintf(out, "no jobs left: removed the scheduler (%s)\n", backend.Name())
	return nil
}
