package cron

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRegistrySaveLoadListRemove(t *testing.T) {
	r := &Registry{Dir: filepath.Join(t.TempDir(), "cron")}
	created := time.Date(2026, 12, 10, 4, 59, 0, 0, time.UTC)
	j := &Job{ID: "nightly", Schedule: "0 5 * * *", File: "/p/daily.mh", Workflow: "Daily", Dir: "/p", CatchUp: CatchUpOnce, Created: created}
	if err := r.Save(j); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(r.Dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("registry dir mode: %v %v, want 0700", info.Mode().Perm(), err)
	}
	if info, err := os.Stat(r.jobFile("nightly")); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("job.json mode: %v %v, want 0600", info.Mode().Perm(), err)
	}
	got, err := r.Load("nightly")
	if err != nil || got.Workflow != "Daily" || !got.Created.Equal(created) {
		t.Fatalf("Load = %+v, %v", got, err)
	}
	if _, err := r.Load("nope"); !errors.Is(err, ErrNoJob) {
		t.Errorf("Load(nope) = %v, want ErrNoJob", err)
	}

	// The schedule starts at creation; a tick moves it; a replace resets it.
	if got := r.LastScheduled(j); !got.Equal(created) {
		t.Errorf("LastScheduled = %s, want the creation time", got)
	}
	fired := created.Add(time.Minute)
	if err := r.SetLastScheduled("nightly", fired); err != nil {
		t.Fatal(err)
	}
	if got := r.LastScheduled(j); !got.Equal(fired) {
		t.Errorf("LastScheduled = %s, want %s", got, fired)
	}
	if err := r.Save(j); err != nil {
		t.Fatal(err)
	}
	if got := r.LastScheduled(j); !got.Equal(created) {
		t.Errorf("after replace, LastScheduled = %s, want the creation time", got)
	}

	// A broken job is a problem, not a failure of the whole list.
	if err := os.MkdirAll(r.JobDir("broken"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.jobFile("broken"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	jobs, problems, err := r.List()
	if err != nil || len(jobs) != 1 || jobs[0].ID != "nightly" || len(problems) != 1 {
		t.Errorf("List = %v, %v, %v; want nightly and one problem", jobs, problems, err)
	}

	if err := r.Remove("nightly"); err != nil {
		t.Fatal(err)
	}
	if r.Exists("nightly") {
		t.Error("job still exists after Remove")
	}
	if err := r.Remove("nightly"); !errors.Is(err, ErrNoJob) {
		t.Errorf("second Remove = %v, want ErrNoJob", err)
	}
}

func TestValidIDAndNewID(t *testing.T) {
	for id, ok := range map[string]bool{"nightly": true, "a1b2c3": true, "poll-build": true, "Nightly": false, "-x": false, "a b": false, "../x": false, "": false, strings.Repeat("a", 33): false} {
		if err := ValidID(id); (err == nil) != ok {
			t.Errorf("ValidID(%q) = %v, want ok=%v", id, err, ok)
		}
	}
	r := &Registry{Dir: t.TempDir()}
	id, err := r.NewID()
	if err != nil || len(id) != 6 || ValidID(id) != nil {
		t.Errorf("NewID = %q, %v", id, err)
	}
}

func TestRunFiles(t *testing.T) {
	r := &Registry{Dir: t.TempDir()}
	write := func(started time.Time, lines ...any) string {
		t.Helper()
		f, err := r.CreateRun("j", started)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range lines {
			if err := WriteLine(f, l); err != nil {
				t.Fatal(err)
			}
		}
		f.Close()
		return f.Name()
	}
	base := time.Date(2026, 12, 10, 5, 0, 0, 0, time.UTC)
	hdr := func(at time.Time) Header { return Header{Type: "cron", Job: "j", Started: at, MHLVersion: "dev"} }

	ok := write(base, hdr(base), map[string]any{"type": "run_start"}, map[string]any{"type": "result", "ok": true, "pipeline": "Daily", "session": "s1"})
	failed := write(base.Add(time.Minute), hdr(base), map[string]any{"type": "result", "ok": false, "error": "boom", "kind": "step_timeout", "step": "Deploy", "session": "s2"})
	paused := write(base.Add(2*time.Minute), hdr(base), map[string]any{"type": "result", "ok": true, "paused": true})
	skipped := write(base.Add(3*time.Minute), hdr(base), Skip{Type: "cron_skip", Status: StatusSkipped, Reason: "still running"})
	unfinished := write(base.Add(4*time.Minute), hdr(base), map[string]any{"type": "step_start"})

	for path, want := range map[string]RunStatus{
		ok:         {Status: StatusOK, Pipeline: "Daily", Session: "s1"},
		failed:     {Status: StatusFailed, Reason: "boom", Kind: "step_timeout", Step: "Deploy", Session: "s2"},
		paused:     {Status: StatusPaused},
		skipped:    {Status: StatusSkipped, Reason: "still running"},
		unfinished: {Status: StatusUnfinished},
	} {
		got, err := ReadRun(path)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != want.Status || got.Reason != want.Reason || got.Kind != want.Kind || got.Step != want.Step || got.Session != want.Session || got.Pipeline != want.Pipeline {
			t.Errorf("ReadRun(%s) = %+v, want %+v", filepath.Base(path), got, want)
		}
		if got.Header.Job != "j" {
			t.Errorf("ReadRun(%s) header = %+v", filepath.Base(path), got.Header)
		}
		if (got.Status == StatusUnfinished) != got.Ended.IsZero() {
			t.Errorf("ReadRun(%s): Ended %v for status %s", filepath.Base(path), got.Ended, got.Status)
		}
	}

	runs, _ := r.Runs("j")
	if len(runs) != 5 || runs[0] != ok || runs[4] != unfinished {
		t.Fatalf("Runs = %v, want oldest first", runs)
	}
	if err := r.PruneRuns("j", 2); err != nil {
		t.Fatal(err)
	}
	if runs, _ = r.Runs("j"); len(runs) != 2 || runs[0] != skipped || runs[1] != unfinished {
		t.Errorf("after PruneRuns(2): %v", runs)
	}
	if err := r.PruneRuns("j", 0); err != nil {
		t.Fatal(err)
	}
	if runs, _ = r.Runs("j"); len(runs) != 1 || runs[0] != unfinished {
		t.Errorf("PruneRuns(0) must keep the newest: %v", runs)
	}
}

func TestDecide(t *testing.T) {
	s := mustParse(t, "0 5 * * *")
	at := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, time.UTC) }
	cases := []struct {
		name      string
		last, now time.Time
		catchUp   string
		want      Decision
	}{
		{"not yet", at(10, 4, 59), at(10, 4, 59), CatchUpOnce, Decision{}},
		{"on time", at(10, 4, 59), at(10, 5, 0), CatchUpOnce, Decision{Fire: true, Scheduled: at(10, 5, 0)}},
		{"a tick late", at(10, 4, 59), at(10, 5, 1), CatchUpSkip, Decision{Fire: true, Scheduled: at(10, 5, 0)}},
		{"already handled", at(10, 5, 0), at(10, 5, 1), CatchUpOnce, Decision{}},
		{"late, once", at(10, 5, 0), at(13, 8, 12), CatchUpOnce, Decision{Fire: true, Scheduled: at(13, 5, 0)}},
		{"late, skip", at(10, 5, 0), at(13, 8, 12), CatchUpSkip, Decision{Missed: true, Scheduled: at(13, 5, 0)}},
		{"several missed, latest on time", at(10, 5, 0), at(13, 5, 2), CatchUpSkip, Decision{Fire: true, Scheduled: at(13, 5, 0)}},
	}
	for _, tc := range cases {
		if got := Decide(s, tc.last, tc.now, tc.catchUp); got != tc.want {
			t.Errorf("%s: Decide = %+v, want %+v", tc.name, got, tc.want)
		}
	}
}
