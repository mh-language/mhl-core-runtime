//go:build unix

package cli_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/cli"
	"github.com/mh-language/mhl-core-runtime/internal/features/cron"
)

const cronProgram = `workflow Daily {
    input days: number
    step Report {
        fs.write("report.txt", "days=${days}")
        log("key=${env("MHL_CRON_TEST_KEY", "unset")}")
    }
}

workflow Broken {
    step Boom {
        fail("boom")
    }
}

workflow Gate {
    step Ask {
        pause("approve?")
    }
}
`

// fakeScheduler stands in for the crontab / launchd agent.
type fakeScheduler struct {
	installed bool
	entry     cron.Entry
}

func (f *fakeScheduler) Name() string               { return "fake" }
func (f *fakeScheduler) Install(e cron.Entry) error { f.installed, f.entry = true, e; return nil }
func (f *fakeScheduler) Uninstall() error           { f.installed = false; return nil }
func (f *fakeScheduler) Installed() (bool, error)   { return f.installed, nil }
func (f *fakeScheduler) Show(e cron.Entry) string   { return "ENTRY " + e.Exe }

type cronEnv struct {
	t       *testing.T
	home    string
	project string
	sched   *fakeScheduler
	now     time.Time
}

// newCronEnv gives a test its own HOME (so its own ~/.mhl/cron), a project
// directory holding cronProgram as the working directory, a fake scheduler
// and a clock at 2026-12-10 04:00 local time.
func newCronEnv(t *testing.T) *cronEnv {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	// Set and then unset, so the test's cleanup restores it: what the run
	// sees must come from the project's .env, not from this process.
	t.Setenv("MHL_CRON_TEST_KEY", "")
	os.Unsetenv("MHL_CRON_TEST_KEY")
	e := &cronEnv{t: t, home: home, project: chdirTemp(t), sched: &fakeScheduler{}, now: time.Date(2026, 12, 10, 4, 0, 0, 0, time.Local)}
	t.Cleanup(cli.SetCron(e.sched, func() time.Time { return e.now }))
	e.write("main.mh", cronProgram)
	e.write(".env", "MHL_CRON_TEST_KEY=from-dotenv\n")
	return e
}

func (e *cronEnv) write(name, content string) {
	e.t.Helper()
	if err := os.WriteFile(filepath.Join(e.project, name), []byte(content), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func (e *cronEnv) cron(args ...string) (string, error) {
	var buf bytes.Buffer
	err := cli.Run(append([]string{"cron"}, args...), &buf)
	return buf.String(), err
}

func (e *cronEnv) registry() *cron.Registry {
	return &cron.Registry{Dir: filepath.Join(e.home, ".mhl", "cron")}
}

func (e *cronEnv) runs(id string) []cron.RunStatus {
	e.t.Helper()
	paths, err := e.registry().Runs(id)
	if err != nil {
		e.t.Fatal(err)
	}
	var out []cron.RunStatus
	for _, p := range paths {
		st, err := cron.ReadRun(p)
		if err != nil {
			e.t.Fatal(err)
		}
		out = append(out, st)
	}
	return out
}

func TestCronAddSchedulesAValidJob(t *testing.T) {
	e := newCronEnv(t)
	out, err := e.cron("add", "0 5 * * *", "main.mh", "--workflow", "Daily", "--input", "days=7", "--name", "nightly")
	if err != nil {
		t.Fatalf("add: %v\n%s", err, out)
	}
	for _, want := range []string{
		"scheduled nightly: Daily from ",
		"when:   at 05:00, every day (local time)",
		"next:   2026-12-10 05:00, 2026-12-11 05:00, 2026-12-12 05:00",
		"the scheduler is installed (fake)",
		"try it now: mhl cron run nightly",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("add output missing %q:\n%s", want, out)
		}
	}
	if !e.sched.installed || e.sched.entry.Log != filepath.Join(e.home, ".mhl", "cron", "tick.log") {
		t.Errorf("scheduler entry = %+v, installed %v", e.sched.entry, e.sched.installed)
	}
	job, err := e.registry().Load("nightly")
	if err != nil {
		t.Fatal(err)
	}
	if job.Workflow != "Daily" || len(job.Inputs) != 1 || job.Inputs[0] != "days=7" || job.Digest == "" || job.CatchUp != cron.CatchUpOnce || job.Path != os.Getenv("PATH") {
		t.Errorf("job = %+v", job)
	}
	if job.StateDir != filepath.Join(e.registry().JobDir("nightly"), "state") {
		t.Errorf("state dir = %s, want the job's own", job.StateDir)
	}

	// The first workflow is resolved and recorded by name.
	out, err = e.cron("add", "@hourly", "main.mh", "--input", "days=1")
	if err != nil {
		t.Fatalf("add without --workflow: %v\n%s", err, out)
	}
	if !strings.Contains(out, ": Daily from ") {
		t.Errorf("default workflow not resolved to Daily:\n%s", out)
	}
}

func TestCronAddRefuses(t *testing.T) {
	e := newCronEnv(t)
	e.write("lint.mh", "workflow W {\n    step S {\n        goto Nowhere\n    }\n}\n")
	if out, err := e.cron("add", "0 5 * * *", "main.mh", "--workflow", "Daily", "--input", "days=7", "--name", "taken"); err != nil {
		t.Fatalf("setup: %v\n%s", err, out)
	}
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"bad expression", []string{"0 25 * * *", "main.mh"}, "out of range"},
		{"never fires", []string{"0 0 30 2 *", "main.mh", "--input", "days=1"}, "never fires"},
		{"missing input", []string{"0 5 * * *", "main.mh"}, `missing input "days"`},
		{"unknown input", []string{"0 5 * * *", "main.mh", "--input", "days=1", "--input", "nope=1"}, `unknown input "nope"`},
		{"wrong input type", []string{"0 5 * * *", "main.mh", "--input", "days=many"}, "days"},
		{"can pause", []string{"0 5 * * *", "main.mh", "--workflow", "Gate"}, "Gate can pause for a human (Ask)"},
		{"lint error", []string{"0 5 * * *", "lint.mh"}, "lint.mh:"},
		{"name taken", []string{"0 5 * * *", "main.mh", "--input", "days=1", "--name", "taken"}, "pass --replace"},
		{"replace without name", []string{"0 5 * * *", "main.mh", "--input", "days=1", "--replace"}, "--replace needs --name"},
		{"bad name", []string{"0 5 * * *", "main.mh", "--input", "days=1", "--name", "Bad Name"}, "lowercase"},
		{"bad catch-up", []string{"0 5 * * *", "main.mh", "--catch-up", "twice"}, "once or skip"},
		{"no such file", []string{"0 5 * * *", "nope.mh"}, "nope.mh"},
	}
	for _, tc := range cases {
		out, err := e.cron(append([]string{"add"}, tc.args...)...)
		if err == nil || !strings.Contains(out+err.Error(), tc.want) {
			t.Errorf("%s: err %v, want it to mention %q\n%s", tc.name, err, tc.want, out)
		}
	}
	jobs, _, _ := e.registry().List()
	if len(jobs) != 1 {
		t.Errorf("a refused add left a job behind: %d jobs", len(jobs))
	}
}

func TestCronAddWarns(t *testing.T) {
	e := newCronEnv(t)
	e.write("secret.mh", "workflow S {\n    input api_token: string\n    step A {\n        log(\"x\")\n    }\n}\n")
	out, err := e.cron("add", "* * * 5 *", "secret.mh", "--input", "api_token=abc", "--no-install")
	if err != nil {
		t.Fatalf("add: %v\n%s", err, out)
	}
	for _, want := range []string{
		`warning: the minute field is "*"`,
		"when:   every minute, in May (local time)",
		"next:   2027-05-01 00:00, 2027-05-01 00:01, 2027-05-01 00:02",
		`warning: input "api_token" looks like a secret`,
		"the scheduler was not installed (--no-install)",
		"ENTRY ",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("add output missing %q:\n%s", want, out)
		}
	}
	if e.sched.installed {
		t.Error("--no-install installed the scheduler")
	}
}

// A run behaves as if typed in the job's directory, wherever it is started
// from: the file it writes lands there, that directory's .env is loaded,
// and its state goes to the job's own state dir.
func TestCronRunRunsInTheJobsDirectory(t *testing.T) {
	e := newCronEnv(t)
	if out, err := e.cron("add", "0 5 * * *", "main.mh", "--workflow", "Daily", "--input", "days=7", "--name", "nightly"); err != nil {
		t.Fatalf("add: %v\n%s", err, out)
	}
	os.Unsetenv("MHL_CRON_TEST_KEY") // the add loaded the .env into this process
	elsewhere := t.TempDir()
	if err := os.Chdir(elsewhere); err != nil {
		t.Fatal(err)
	}

	out, err := e.cron("run", "nightly")
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	for _, want := range []string{"nightly: started", "(by hand)", "Daily, session ", "step Report: ok", "  | key=from-dotenv", "result: ok"} {
		if !strings.Contains(out, want) {
			t.Errorf("run output missing %q:\n%s", want, out)
		}
	}
	if b, err := os.ReadFile(filepath.Join(e.project, "report.txt")); err != nil || string(b) != "days=7" {
		t.Errorf("report.txt in the job's dir = %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(elsewhere, "report.txt")); err == nil {
		t.Error("the run wrote into the caller's directory")
	}
	if wd, _ := os.Getwd(); !sameDir(wd, elsewhere) {
		t.Errorf("cron run left the process in %s", wd)
	}
	if _, err := os.Stat(filepath.Join(e.registry().JobDir("nightly"), "state", ".mhl", "state")); err != nil {
		t.Errorf("no state under the job's state dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.project, ".mhl", "state")); err == nil {
		t.Error("the run wrote state into the project's .mhl/state")
	}

	runs := e.runs("nightly")
	if len(runs) != 1 || runs[0].Status != cron.StatusOK || runs[0].Header.Scheduled != nil || runs[0].Header.Changed {
		t.Fatalf("runs = %+v", runs)
	}
	out, err = e.cron("logs", "nightly")
	if err != nil || !strings.Contains(out, "result: ok") {
		t.Errorf("logs: %v\n%s", err, out)
	}
	out, err = e.cron("logs", "nightly", "--format", "jsonl")
	if err != nil || !strings.HasPrefix(out, `{"type":"cron"`) || !strings.Contains(out, `"type":"result"`) {
		t.Errorf("logs --format jsonl: %v\n%s", err, out)
	}
	out, err = e.cron("list")
	if err != nil || !strings.Contains(out, "nightly") || !strings.Contains(out, "main.mh:Daily") || !strings.Contains(out, "ok 2026-12-10 04:00") {
		t.Errorf("list: %v\n%s", err, out)
	}
}

func sameDir(a, b string) bool {
	ai, err1 := os.Stat(a)
	bi, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(ai, bi)
}

func TestCronRunFailureShowsHowToResume(t *testing.T) {
	e := newCronEnv(t)
	if out, err := e.cron("add", "0 5 * * *", "main.mh", "--workflow", "Broken", "--name", "broken"); err != nil {
		t.Fatalf("add: %v\n%s", err, out)
	}
	out, err := e.cron("run", "broken")
	if err == nil {
		t.Fatalf("a failing run returned no error:\n%s", out)
	}
	for _, want := range []string{"result: failed", "boom", "resume: cd ", "mhl run ", "--workflow Broken --resume --session ", "--state-dir "} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	if runs := e.runs("broken"); len(runs) != 1 || runs[0].Status != cron.StatusFailed || runs[0].Step != "Boom" {
		t.Errorf("runs = %+v", runs)
	}
	out, _ = e.cron("list")
	if !strings.Contains(out, "failed 2026-12-10 04:00 (Boom: step_failed)") {
		t.Errorf("list:\n%s", out)
	}
}

func TestCronTickFiresDueJobsOnce(t *testing.T) {
	e := newCronEnv(t)
	if out, err := e.cron("add", "0 5 * * *", "main.mh", "--workflow", "Daily", "--input", "days=7", "--name", "nightly"); err != nil {
		t.Fatalf("add: %v\n%s", err, out)
	}
	tick := func(at time.Time) {
		t.Helper()
		e.now = at
		if out, err := e.cron("tick"); err != nil {
			t.Fatalf("tick at %s: %v\n%s", at, err, out)
		}
	}
	day := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, time.Local) }

	tick(day(10, 4, 59))
	if n := len(e.runs("nightly")); n != 0 {
		t.Fatalf("fired before 05:00: %d runs", n)
	}
	tick(day(10, 5, 0))
	tick(day(10, 5, 1))
	runs := e.runs("nightly")
	if len(runs) != 1 || runs[0].Status != cron.StatusOK || runs[0].Header.Scheduled == nil || !runs[0].Header.Scheduled.Equal(day(10, 5, 0)) {
		t.Fatalf("after 05:00 and 05:01: %+v", runs)
	}

	// Off for three days: the missed occurrences fold into one run.
	tick(day(13, 8, 12))
	runs = e.runs("nightly")
	if len(runs) != 2 || !runs[1].Header.Scheduled.Equal(day(13, 5, 0)) {
		t.Fatalf("catch-up once: %+v", runs)
	}
	if last, ok := e.registry().LastTick(); !ok || !last.Equal(day(13, 8, 12)) {
		t.Errorf("LastTick = %v %v", last, ok)
	}

	// With catch-up skip, a late occurrence is recorded as missed.
	if out, err := e.cron("add", "0 5 * * *", "main.mh", "--workflow", "Daily", "--input", "days=7", "--name", "nightly", "--replace", "--catch-up", "skip"); err != nil {
		t.Fatalf("replace: %v\n%s", err, out)
	}
	tick(day(15, 9, 0))
	runs = e.runs("nightly")
	if len(runs) != 3 || runs[2].Status != cron.StatusMissed || !strings.Contains(runs[2].Reason, "--catch-up skip") {
		t.Fatalf("catch-up skip: %+v", runs)
	}
	tick(day(16, 5, 2))
	if runs = e.runs("nightly"); len(runs) != 4 || runs[3].Status != cron.StatusOK {
		t.Fatalf("on time after a miss: %+v", runs)
	}
}

func TestCronRunSkipsWhileThePreviousRunHoldsTheLock(t *testing.T) {
	e := newCronEnv(t)
	if out, err := e.cron("add", "0 5 * * *", "main.mh", "--workflow", "Daily", "--input", "days=7", "--name", "nightly"); err != nil {
		t.Fatalf("add: %v\n%s", err, out)
	}
	lock, err := cron.TryLock(e.registry().RunLock("nightly"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := e.cron("run", "nightly")
	if err == nil || !strings.Contains(out, "skipped: the previous run is still going") {
		t.Errorf("run while locked: %v\n%s", err, out)
	}
	if runs := e.runs("nightly"); len(runs) != 1 || runs[0].Status != cron.StatusSkipped {
		t.Errorf("runs = %+v", runs)
	}
	if _, err := e.cron("remove", "nightly"); err == nil || !strings.Contains(err.Error(), "in progress") {
		t.Errorf("remove while a run holds the lock: %v", err)
	}
	lock.Unlock()
}

func TestCronRunNoticesAChangedWorkflow(t *testing.T) {
	e := newCronEnv(t)
	for _, args := range [][]string{
		{"add", "0 5 * * *", "main.mh", "--workflow", "Daily", "--input", "days=7", "--name", "loose"},
		{"add", "0 5 * * *", "main.mh", "--workflow", "Daily", "--input", "days=7", "--name", "pinned", "--pin"},
	} {
		if out, err := e.cron(args...); err != nil {
			t.Fatalf("add: %v\n%s", err, out)
		}
	}
	// Editing another workflow of the file is not a change to Daily.
	e.write("main.mh", strings.Replace(cronProgram, `fail("boom")`, `fail("bang")`, 1))
	if _, err := e.cron("run", "pinned"); err != nil {
		t.Fatalf("pinned run after editing another workflow: %v", err)
	}
	e.write("main.mh", strings.Replace(cronProgram, `log("key=`, `log("changed key=`, 1))
	if out, err := e.cron("run", "loose"); err != nil || !strings.Contains(out, "note: Daily changed since it was scheduled") {
		t.Errorf("changed, not pinned: %v\n%s", err, out)
	}
	out, err := e.cron("run", "pinned")
	if err == nil || !strings.Contains(out, "refused: Daily changed since it was scheduled (--pin)") {
		t.Errorf("changed, pinned: %v\n%s", err, out)
	}
	if runs := e.runs("pinned"); len(runs) != 2 || runs[1].Status != cron.StatusRefused {
		t.Errorf("pinned runs = %+v", runs)
	}
	out, _ = e.cron("list")
	if !strings.Contains(out, "[changed]") {
		t.Errorf("list does not flag the changed run:\n%s", out)
	}
}

func TestCronListAndRemove(t *testing.T) {
	e := newCronEnv(t)
	out, err := e.cron("list")
	if err != nil || !strings.Contains(out, "no cron jobs") || !strings.Contains(out, "scheduler: fake, not installed") {
		t.Fatalf("empty list: %v\n%s", err, out)
	}
	for _, name := range []string{"one", "two"} {
		if out, err := e.cron("add", "*/5 * * * *", "main.mh", "--workflow", "Daily", "--input", "days=1", "--name", name); err != nil {
			t.Fatalf("add %s: %v\n%s", name, err, out)
		}
	}
	out, _ = e.cron("list")
	for _, want := range []string{"ID", "one", "two", "*/5 * * * *", "2026-12-10 04:05", "scheduler: fake, no tick yet"} {
		if !strings.Contains(out, want) {
			t.Errorf("list missing %q:\n%s", want, out)
		}
	}
	e.now = e.now.Add(time.Minute)
	if _, err := e.cron("tick"); err != nil {
		t.Fatal(err)
	}
	e.now = e.now.Add(10 * time.Minute)
	out, _ = e.cron("list")
	if !strings.Contains(out, "last tick 10m0s ago") || !strings.Contains(out, "warning: the scheduler has not run for 10m") {
		t.Errorf("stale tick not reported:\n%s", out)
	}

	out, err = e.cron("list", "--format", "json")
	if err != nil {
		t.Fatal(err)
	}
	var listed struct {
		Jobs []struct {
			ID          string `json:"id"`
			Description string `json:"description"`
		} `json:"jobs"`
		Scheduler struct {
			Backend   string `json:"backend"`
			Installed bool   `json:"installed"`
		} `json:"scheduler"`
	}
	if err := json.Unmarshal([]byte(out), &listed); err != nil || len(listed.Jobs) != 2 || listed.Jobs[0].Description != "every 5 minutes" || !listed.Scheduler.Installed {
		t.Errorf("list --format json = %+v, %v\n%s", listed, err, out)
	}

	if out, err := e.cron("remove", "one"); err != nil || !strings.Contains(out, "removed one") || strings.Contains(out, "scheduler") {
		t.Errorf("remove one: %v\n%s", err, out)
	}
	if !e.sched.installed {
		t.Error("the scheduler went with a job still left")
	}
	if out, err := e.cron("del", "two"); err != nil || !strings.Contains(out, "no jobs left: removed the scheduler (fake)") {
		t.Errorf("remove the last: %v\n%s", err, out)
	}
	if e.sched.installed {
		t.Error("the scheduler stayed with no job left")
	}
	if _, err := e.cron("remove", "two"); err == nil || !strings.Contains(err.Error(), "no such cron job") {
		t.Errorf("remove twice: %v", err)
	}
}
