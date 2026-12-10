package cron

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// A run file is one firing: a Header line, then either a Skip line (the job
// did not run) or the `mhl run --format jsonl` stream, whose last line is
// its `result` event. The last line is the run's outcome, so there is no
// other status file to keep in step.

// Header is the first line of a run file.
type Header struct {
	Type string `json:"type"` // "cron"
	Job  string `json:"job"`
	// Scheduled is the occurrence a tick fired it for; nil for a run
	// started by hand with `mhl cron run`.
	Scheduled  *time.Time `json:"scheduled,omitempty"`
	Started    time.Time  `json:"started"`
	MHLVersion string     `json:"mhl_version"`
	// Changed: the workflow's definition no longer matches the job's digest.
	Changed bool `json:"changed,omitempty"`
}

// Skip statuses: a firing that did not run the workflow.
const (
	// StatusSkipped: the previous run still held the job's lock.
	StatusSkipped = "skipped"
	// StatusMissed: the occurrence was late and the job's catch-up is skip.
	StatusMissed = "missed"
	// StatusRefused: mhl would not start it (pinned digest changed, file
	// gone, program no longer parses).
	StatusRefused = "refused"
)

// Run outcomes besides the skip statuses.
const (
	StatusOK     = "ok"
	StatusFailed = "failed"
	StatusPaused = "paused"
	// StatusUnfinished: no outcome line yet. The caller tells a run still
	// going (its lock is held) from one that crashed.
	StatusUnfinished = "unfinished"
)

// Skip is the last line of a firing that did not run the workflow.
type Skip struct {
	Type   string `json:"type"` // "cron_skip"
	Status string `json:"status"`
	Reason string `json:"reason"`
}

// WriteLine writes v as one JSON line.
func WriteLine(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}

// CreateRun creates a new run file for job id, named after started.
func (r *Registry) CreateRun(id string, started time.Time) (*os.File, error) {
	dir := r.runsDir(id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	// <start>-<seq>-<pid>: the sequence orders two runs started in the
	// same millisecond, so the newest is always last.
	stamp := started.UTC().Format("20060102T150405.000Z")
	for seq := range 1000 {
		name := fmt.Sprintf("%s-%03d-%d.jsonl", stamp, seq, os.Getpid())
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		return f, err
	}
	return nil, fmt.Errorf("too many runs of %s started at %s", id, stamp)
}

// Runs lists a job's run files, oldest first.
func (r *Registry) Runs(id string) ([]string, error) {
	entries, err := os.ReadDir(r.runsDir(id))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".jsonl") {
			out = append(out, filepath.Join(r.runsDir(id), e.Name()))
		}
	}
	sort.Strings(out)
	return out, nil
}

// PruneRuns deletes all but a job's keep most recent run files (at least
// the newest one is always kept: it may be a run in progress).
func (r *Registry) PruneRuns(id string, keep int) error {
	keep = max(keep, 1)
	runs, err := r.Runs(id)
	if err != nil || len(runs) <= keep {
		return err
	}
	for _, p := range runs[:len(runs)-keep] {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// RunStatus is what a run file says about its firing.
type RunStatus struct {
	File   string
	Header Header
	// Status is one of the Status* constants.
	Status string
	// Ended is when the outcome line was written (the file's mtime); zero
	// while unfinished.
	Ended time.Time
	// Reason, Kind and Step explain a failure or a skip.
	Reason, Kind, Step string
	// Pipeline and Session name the run, for a resume.
	Pipeline, Session string
}

// ReadRun summarizes a run file from its first and last lines.
func ReadRun(path string) (RunStatus, error) {
	st := RunStatus{File: path, Status: StatusUnfinished}
	b, err := os.ReadFile(path)
	if err != nil {
		return st, err
	}
	lines := bytes.Split(bytes.TrimRight(b, "\n"), []byte("\n"))
	if len(lines) == 0 || len(lines[0]) == 0 {
		return st, nil
	}
	if err := json.Unmarshal(lines[0], &st.Header); err != nil {
		return st, fmt.Errorf("%s: unreadable header: %w", path, err)
	}
	var last struct {
		Type     string `json:"type"`
		Status   string `json:"status"`
		Reason   string `json:"reason"`
		OK       bool   `json:"ok"`
		Paused   bool   `json:"paused"`
		Error    string `json:"error"`
		Kind     string `json:"kind"`
		Step     string `json:"step"`
		Pipeline string `json:"pipeline"`
		Session  string `json:"session"`
	}
	if json.Unmarshal(lines[len(lines)-1], &last) != nil {
		return st, nil // a line cut short: the run is still writing it, or died
	}
	switch last.Type {
	case "cron_skip":
		st.Status, st.Reason = last.Status, last.Reason
	case "result":
		st.Pipeline, st.Session = last.Pipeline, last.Session
		switch {
		case !last.OK:
			st.Status, st.Reason, st.Kind, st.Step = StatusFailed, last.Error, last.Kind, last.Step
		case last.Paused:
			st.Status = StatusPaused
		default:
			st.Status = StatusOK
		}
	default:
		return st, nil
	}
	if info, err := os.Stat(path); err == nil {
		st.Ended = info.ModTime()
	}
	return st, nil
}
