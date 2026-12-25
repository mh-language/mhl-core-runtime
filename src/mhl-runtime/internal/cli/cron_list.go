package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/features/cron"
)

// staleTick is how long without a tick before list warns that the
// dispatcher is not running.
const staleTick = 5 * time.Minute

// cronJobJSON is one job in `mhl cron list --format json`.
type cronJobJSON struct {
	ID          string       `json:"id"`
	Schedule    string       `json:"schedule"`
	Description string       `json:"description"`
	File        string       `json:"file"`
	Workflow    string       `json:"workflow"`
	Dir         string       `json:"dir"`
	StateDir    string       `json:"state_dir"`
	CatchUp     string       `json:"catch_up"`
	Pin         bool         `json:"pin,omitempty"`
	Next        *time.Time   `json:"next,omitempty"`
	Last        *cronRunJSON `json:"last,omitempty"`
}

// cronRunJSON is a job's latest firing.
type cronRunJSON struct {
	Status    string     `json:"status"`
	Started   time.Time  `json:"started"`
	Scheduled *time.Time `json:"scheduled,omitempty"`
	Ended     *time.Time `json:"ended,omitempty"`
	Changed   bool       `json:"changed,omitempty"`
	Reason    string     `json:"reason,omitempty"`
	Kind      string     `json:"kind,omitempty"`
	Step      string     `json:"step,omitempty"`
	Session   string     `json:"session,omitempty"`
	File      string     `json:"file"`
}

type cronSchedulerJSON struct {
	Backend   string     `json:"backend"`
	Installed bool       `json:"installed"`
	LastTick  *time.Time `json:"last_tick,omitempty"`
	Error     string     `json:"error,omitempty"`
}

// cronList implements `mhl cron list [--format text|json]`.
func cronList(args []string, out io.Writer) error {
	format := "text"
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--format":
			if i+1 >= len(args) {
				return errors.New("--format requires text or json")
			}
			i++
			format = args[i]
			if format != "text" && format != "json" {
				return fmt.Errorf("--format must be text or json, got %q", format)
			}
		default:
			return fmt.Errorf("unknown flag %q", args[i])
		}
	}
	reg, err := cronRegistry()
	if err != nil {
		return err
	}
	jobs, problems, err := reg.List()
	if err != nil {
		return err
	}
	now := cronNow()
	var rows []cronJobJSON
	for _, j := range jobs {
		row := cronJobJSON{ID: j.ID, Schedule: j.Schedule, File: j.File, Workflow: j.Workflow, Dir: j.Dir, StateDir: j.StateDir, CatchUp: j.CatchUp, Pin: j.Pin}
		if s, err := cron.Parse(j.Schedule); err == nil {
			row.Description = s.Describe()
			if next, ok := s.Next(now); ok {
				row.Next = &next
			}
		}
		row.Last = lastCronRun(reg, j.ID)
		rows = append(rows, row)
	}
	sched := cronSchedulerJSON{}
	if backend, err := cronBackend(); err != nil {
		sched.Error = err.Error()
	} else {
		sched.Backend = backend.Name()
		if sched.Installed, err = backend.Installed(); err != nil {
			sched.Error = err.Error()
		}
	}
	if t, ok := reg.LastTick(); ok {
		sched.LastTick = &t
	}

	if format == "json" {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		problemText := make([]string, len(problems))
		for i, p := range problems {
			problemText[i] = p.Error()
		}
		return enc.Encode(struct {
			Jobs      []cronJobJSON     `json:"jobs"`
			Scheduler cronSchedulerJSON `json:"scheduler"`
			Problems  []string          `json:"problems,omitempty"`
		}{Jobs: append([]cronJobJSON{}, rows...), Scheduler: sched, Problems: problemText})
	}

	for _, p := range problems {
		fmt.Fprintln(out, "warning:", p)
	}
	if len(rows) == 0 {
		fmt.Fprintln(out, "no cron jobs: add one with `mhl cron add <expr> <file.mh>`")
	} else {
		tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tWORKFLOW\tWHEN\tNEXT\tLAST")
		for _, r := range rows {
			next := "-"
			if r.Next != nil {
				next = r.Next.Format(cronTimeLayout)
			}
			fmt.Fprintf(tw, "%s\t%s:%s\t%s\t%s\t%s\n", r.ID, filepath.Base(r.File), r.Workflow, r.Schedule, next, lastRunText(r.Last, now))
		}
		tw.Flush()
	}
	switch {
	case sched.Error != "":
		fmt.Fprintln(out, "scheduler:", sched.Error)
	case !sched.Installed:
		fmt.Fprintf(out, "scheduler: %s, not installed\n", sched.Backend)
	case sched.LastTick == nil:
		fmt.Fprintf(out, "scheduler: %s, no tick yet\n", sched.Backend)
	default:
		fmt.Fprintf(out, "scheduler: %s, last tick %s ago\n", sched.Backend, now.Sub(*sched.LastTick).Round(time.Second))
	}
	if len(rows) > 0 && sched.Error == "" {
		if !sched.Installed {
			fmt.Fprintln(out, "warning: no job will run until the scheduler is installed: run `mhl cron add` again, or install it by hand (`mhl cron add --no-install` prints it)")
		} else if sched.LastTick != nil && now.Sub(*sched.LastTick) > staleTick {
			fmt.Fprintf(out, "warning: the scheduler has not run for %s: see %s\n", now.Sub(*sched.LastTick).Round(time.Minute), reg.TickLog())
		}
	}
	return nil
}

// lastCronRun summarizes a job's latest run file, nil when it has none.
func lastCronRun(reg *cron.Registry, id string) *cronRunJSON {
	runs, err := reg.Runs(id)
	if err != nil || len(runs) == 0 {
		return nil
	}
	st, err := cron.ReadRun(runs[len(runs)-1])
	if err != nil {
		return &cronRunJSON{Status: "unreadable", Reason: err.Error(), File: st.File}
	}
	status := st.Status
	if status == cron.StatusUnfinished {
		status = "crashed"
		if cron.Held(reg.RunLock(id)) {
			status = "running"
		}
	}
	r := &cronRunJSON{Status: status, Started: st.Header.Started, Scheduled: st.Header.Scheduled, Changed: st.Header.Changed,
		Reason: st.Reason, Kind: st.Kind, Step: st.Step, Session: st.Session, File: st.File}
	if !st.Ended.IsZero() {
		r.Ended = &st.Ended
	}
	return r
}

func lastRunText(r *cronRunJSON, now time.Time) string {
	if r == nil {
		return "-"
	}
	at := r.Started.Local().Format(cronTimeLayout)
	var text string
	switch r.Status {
	case cron.StatusOK, cron.StatusPaused:
		text = fmt.Sprintf("%s %s", r.Status, at)
		if r.Ended != nil {
			text += fmt.Sprintf(" (%s)", r.Ended.Sub(r.Started).Round(time.Second))
		}
	case cron.StatusFailed:
		why := r.Kind
		if r.Step != "" {
			why = r.Step + ": " + r.Kind
		}
		if why == "" {
			why = r.Reason
		}
		text = fmt.Sprintf("failed %s (%s)", at, why)
	case "running":
		text = fmt.Sprintf("running since %s (%s)", at, now.Sub(r.Started).Round(time.Second))
	default:
		text = fmt.Sprintf("%s %s", r.Status, at)
	}
	if r.Changed {
		text += " [changed]"
	}
	return text
}

// cronLogs implements `mhl cron logs <id> [--format text|jsonl]`: the
// latest firing of a job, rendered, or its raw run file.
func cronLogs(args []string, out io.Writer) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return errors.New("usage: mhl cron logs <id> [--format text|jsonl]")
	}
	id, format := args[0], "text"
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "--format":
			if i+1 >= len(args) {
				return errors.New("--format requires text or jsonl")
			}
			i++
			format = args[i]
			if format != "text" && format != "jsonl" {
				return fmt.Errorf("--format must be text or jsonl, got %q", format)
			}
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
	runs, err := reg.Runs(id)
	if err != nil {
		return err
	}
	if len(runs) == 0 {
		fmt.Fprintf(out, "%s has not run yet (try it with `mhl cron run %s`)\n", id, id)
		return nil
	}
	latest := runs[len(runs)-1]
	if format == "jsonl" {
		b, err := os.ReadFile(latest)
		if err != nil {
			return err
		}
		_, err = out.Write(b)
		return err
	}
	return renderCronRun(out, latest, job)
}

// renderCronRun prints a run file for a person: the firing, each step and
// line of output, the outcome and, for a run that stopped, how to resume
// it in the job's environment.
func renderCronRun(out io.Writer, path string, job *cron.Job) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var failed bool
	var session, step string
	for _, line := range bytes.Split(bytes.TrimRight(b, "\n"), []byte("\n")) {
		var ev map[string]any
		if json.Unmarshal(line, &ev) != nil {
			fmt.Fprintf(out, "  %s\n", line) // plain text printed outside the event stream
			continue
		}
		str := func(k string) string { s, _ := ev[k].(string); return s }
		switch str("type") {
		case "cron":
			var h cron.Header
			_ = json.Unmarshal(line, &h)
			when := "by hand"
			if h.Scheduled != nil {
				when = "scheduled " + h.Scheduled.Local().Format(cronTimeLayout)
			}
			fmt.Fprintf(out, "%s: started %s (%s), mhl %s\n", h.Job, h.Started.Local().Format("2006-01-02 15:04:05"), when, h.MHLVersion)
			if h.Changed {
				fmt.Fprintf(out, "note: %s changed since it was scheduled\n", job.Workflow)
			}
		case "run_start":
			session = str("session")
			fmt.Fprintf(out, "%s, session %s\n", str("pipeline"), session)
		case "step_start":
			step = str("step")
		case "step_end":
			ms, _ := ev["ms"].(float64)
			fmt.Fprintf(out, "step %s: %s (%s)\n", str("step"), str("status"), (time.Duration(ms) * time.Millisecond).Round(time.Millisecond))
			if e := str("error"); e != "" {
				fmt.Fprintf(out, "  error: %s\n", e)
			}
		case "log":
			// `mhl run`'s own session/step banners: shown above already.
			if t := str("text"); t != "session: "+session && t != "step: "+step {
				fmt.Fprintf(out, "  | %s\n", t)
			}
		case "guard":
			if ok, _ := ev["ok"].(bool); !ok {
				fmt.Fprintf(out, "guard %s.%s %s refused: %s\n", str("agent"), str("phase"), str("check"), str("reason"))
			}
		case "router":
			fmt.Fprintf(out, "router %s: %s (by %s)\n", str("router"), str("agent"), str("by"))
		case "cron_skip":
			fmt.Fprintf(out, "%s: %s\n", str("status"), str("reason"))
		case "result":
			if s := str("session"); s != "" {
				session = s
			}
			okv, _ := ev["ok"].(bool)
			paused, _ := ev["paused"].(bool)
			switch {
			case !okv:
				failed = true
				fmt.Fprintf(out, "result: failed: %s\n", str("error"))
			case paused:
				fmt.Fprintln(out, "result: paused")
			default:
				fmt.Fprintln(out, "result: ok")
			}
		}
	}
	if failed && session != "" {
		fmt.Fprintf(out, "resume: %s\n", cronResumeCommand(job, session))
	}
	return nil
}

// cronResumeCommand is the `mhl run --resume` that continues a stopped run
// of job, in the job's directory and state.
func cronResumeCommand(job *cron.Job, session string) string {
	parts := []string{"cd", shellQuote(job.Dir), "&&", "mhl", "run", shellQuote(job.File), "--workflow", job.Workflow,
		"--resume", "--session", session, "--state-dir", shellQuote(job.StateDir)}
	for _, e := range job.EnvFiles {
		parts = append(parts, "--env-file", shellQuote(e))
	}
	return strings.Join(parts, " ")
}

// shellQuote quotes s for a POSIX shell when it needs it.
func shellQuote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-+=:@", r))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
