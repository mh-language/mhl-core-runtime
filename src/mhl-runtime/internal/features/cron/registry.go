package cron

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"
)

// Catch-up policies: what a tick does with occurrences missed while the
// machine was off or asleep.
const (
	// CatchUpOnce runs a late job once, however many occurrences it missed.
	CatchUpOnce = "once"
	// CatchUpSkip drops an occurrence more than Grace late.
	CatchUpSkip = "skip"
)

// Job is one scheduled workflow, as `mhl cron add` recorded it. Everything
// a run needs is captured here, at add time, because the scheduler starts
// it in a different directory, with a minimal PATH and no shell profile.
type Job struct {
	ID       string `json:"id"`
	Schedule string `json:"schedule"`
	// File is the .mh file's absolute path; Workflow the name resolved at
	// add time, so a workflow added above it later does not change what runs.
	File     string `json:"file"`
	Workflow string `json:"workflow"`
	// Inputs are raw `key=value` pairs, coerced to their declared types on
	// every run, like `mhl run --input`.
	Inputs []string `json:"inputs,omitempty"`
	// Dir is the working directory at add time: the run enters it, so its
	// .env, extension lock and relative paths resolve as in the terminal.
	Dir string `json:"dir"`
	// EnvFiles are absolute --env-file paths; empty loads Dir's .env.
	EnvFiles []string `json:"env_files,omitempty"`
	// StateDir is the root of the run's .mhl/state.
	StateDir string `json:"state_dir"`
	// Path is the PATH at add time — the only variable captured: the rest
	// belongs in an env file, so no secret from the shell lands on disk.
	Path string `json:"path"`
	// Digest is the workflow's DefinitionDigest at add time.
	Digest string `json:"digest"`
	// Pin refuses a run once the definition no longer matches Digest.
	Pin        bool      `json:"pin,omitempty"`
	CatchUp    string    `json:"catch_up"`
	MHLVersion string    `json:"mhl_version"`
	Created    time.Time `json:"created"`
}

// Registry is the directory jobs are recorded in, ~/.mhl/cron:
//
//	tick.lock, tick.json, tick.log   the dispatcher's lock, heartbeat, output
//	<id>/job.json                    the job, written only by add
//	<id>/sched.json                  the last occurrence handled, only by tick
//	<id>/run.lock                    held for the whole of a run
//	<id>/runs/<start>-<seq>-<pid>.jsonl  one file per firing
//	<id>/cron.log                    a run's own stdout/stderr
//	<id>/state/                      the default state dir
type Registry struct{ Dir string }

// DefaultRegistry is ~/.mhl/cron, beside the ~/.mhl/extensions the runtime
// already reads.
func DefaultRegistry() (*Registry, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("locating the home directory: %w", err)
	}
	return &Registry{Dir: filepath.Join(home, ".mhl", "cron")}, nil
}

// ErrNoJob is returned for an id the registry does not hold.
var ErrNoJob = errors.New("no such cron job")

var idPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// ValidID checks a job id given with --name.
func ValidID(id string) error {
	if !idPattern.MatchString(id) {
		return fmt.Errorf("job name %q: use lowercase letters, digits and -, up to 32 characters", id)
	}
	return nil
}

// JobDir is the directory a job's files live in.
func (r *Registry) JobDir(id string) string { return filepath.Join(r.Dir, id) }

// RunLock is the lock a run holds while it executes.
func (r *Registry) RunLock(id string) string { return filepath.Join(r.JobDir(id), "run.lock") }

// RunLog is where a fired run's own stdout and stderr go.
func (r *Registry) RunLog(id string) string { return filepath.Join(r.JobDir(id), "cron.log") }

// TickLock is the dispatcher's lock.
func (r *Registry) TickLock() string { return filepath.Join(r.Dir, "tick.lock") }

// TickLog is the dispatcher's output, where the system entry sends it.
func (r *Registry) TickLog() string { return filepath.Join(r.Dir, "tick.log") }

func (r *Registry) runsDir(id string) string   { return filepath.Join(r.JobDir(id), "runs") }
func (r *Registry) jobFile(id string) string   { return filepath.Join(r.JobDir(id), "job.json") }
func (r *Registry) schedFile(id string) string { return filepath.Join(r.JobDir(id), "sched.json") }
func (r *Registry) tickFile() string           { return filepath.Join(r.Dir, "tick.json") }

// Init creates the registry directory, private to the user.
func (r *Registry) Init() error {
	if err := os.MkdirAll(r.Dir, 0o700); err != nil {
		return err
	}
	return os.Chmod(r.Dir, 0o700)
}

// Exists reports whether a job with this id is recorded.
func (r *Registry) Exists(id string) bool {
	_, err := os.Stat(r.jobFile(id))
	return err == nil
}

// NewID returns an unused random six-hex-digit id.
func (r *Registry) NewID() (string, error) {
	for range 16 {
		var b [3]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "", err
		}
		if id := hex.EncodeToString(b[:]); !r.Exists(id) {
			return id, nil
		}
	}
	return "", errors.New("could not pick an unused job id")
}

// Save records j, replacing a job of the same id. The schedule restarts
// from j.Created: a replaced job never fires for occurrences before it.
func (r *Registry) Save(j *Job) error {
	if err := r.Init(); err != nil {
		return err
	}
	if err := os.MkdirAll(r.JobDir(j.ID), 0o700); err != nil {
		return err
	}
	if err := writeJSON(r.jobFile(j.ID), j); err != nil {
		return err
	}
	if err := os.Remove(r.schedFile(j.ID)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// Load reads the job with this id.
func (r *Registry) Load(id string) (*Job, error) {
	b, err := os.ReadFile(r.jobFile(id))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %q (see `mhl cron list`)", ErrNoJob, id)
	}
	if err != nil {
		return nil, err
	}
	var j Job
	if err := json.Unmarshal(b, &j); err != nil {
		return nil, fmt.Errorf("reading job %q: %w", id, err)
	}
	return &j, nil
}

// List returns every recorded job, sorted by id, and a problem for each
// job directory it could not read — one broken job never hides the rest.
func (r *Registry) List() (jobs []*Job, problems []error, err error) {
	entries, err := os.ReadDir(r.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	for _, e := range entries {
		if !e.IsDir() || !r.Exists(e.Name()) {
			continue
		}
		j, err := r.Load(e.Name())
		if err != nil {
			problems = append(problems, err)
			continue
		}
		jobs = append(jobs, j)
	}
	sort.Slice(jobs, func(a, b int) bool { return jobs[a].ID < jobs[b].ID })
	return jobs, problems, nil
}

// Remove deletes a job with everything under it: its runs and its default
// state directory.
func (r *Registry) Remove(id string) error {
	if !r.Exists(id) {
		return fmt.Errorf("%w: %q (see `mhl cron list`)", ErrNoJob, id)
	}
	return os.RemoveAll(r.JobDir(id))
}

type schedRecord struct {
	LastScheduled time.Time `json:"last_scheduled"`
}

// LastScheduled is the latest occurrence a tick has handled for j, or its
// creation time when none has been.
func (r *Registry) LastScheduled(j *Job) time.Time {
	var rec schedRecord
	if b, err := os.ReadFile(r.schedFile(j.ID)); err == nil && json.Unmarshal(b, &rec) == nil && !rec.LastScheduled.IsZero() {
		return rec.LastScheduled
	}
	return j.Created
}

// SetLastScheduled records the latest occurrence handled for a job.
func (r *Registry) SetLastScheduled(id string, t time.Time) error {
	return writeJSON(r.schedFile(id), schedRecord{LastScheduled: t})
}

type tickRecord struct {
	LastTick time.Time `json:"last_tick"`
}

// MarkTick records that the dispatcher ran at t.
func (r *Registry) MarkTick(t time.Time) error {
	if err := r.Init(); err != nil {
		return err
	}
	return writeJSON(r.tickFile(), tickRecord{LastTick: t})
}

// LastTick is when the dispatcher last ran, false when it never has.
func (r *Registry) LastTick() (time.Time, bool) {
	var rec tickRecord
	b, err := os.ReadFile(r.tickFile())
	if err != nil || json.Unmarshal(b, &rec) != nil || rec.LastTick.IsZero() {
		return time.Time{}, false
	}
	return rec.LastTick, true
}

// writeJSON replaces path with v's JSON through a rename, so a reader never
// sees half a file.
func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
