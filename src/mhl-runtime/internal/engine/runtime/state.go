// Package runtime provides the pipeline checkpointing & state-recovery
// subsystem (§4 "3. Auth & State Recovery Manager", ADR-4). It persists
// per-step checkpoints under `.mhl/state` and supports resuming a pipeline
// from the step following the last successfully completed/saved step.
//
// Scope: checkpoint persistence and resume continuation only. Parsing of the
// pipeline syntax is consumed from internal/ast and not implemented here.
// Resolved secrets in persisted state are masked recursively on the way out
// (RedactVars / redactValue), shared with every other run-variable output
// boundary.
package runtime

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/engine/value"
	"github.com/mh-language/mhl-core-runtime/internal/features/auth"
)

// StateDirName is the checkpoint storage directory, relative to a project root.
const StateDirName = ".mhl/state"

// Checkpoint is the persisted progress of a pipeline. Per DR-1 it records,
// per pipeline, the last completed step, the accumulated variable/session
// state, and a timestamp; entries older than TTL are ignored on resume.
//
// NextStep is the step name Runner.Run already resolved as what comes after
// LastStep — resolved once, at the moment LastStep finished, and persisted
// as-is, never recomputed on resume from declaration order. That
// distinction matters once `goto` exists: a step can redirect execution
// anywhere, so "the step declared right after LastStep" is only ever the
// *default* transition, not necessarily the one that was actually about to
// happen. If resume recomputed it fresh from Pipeline.Steps instead of
// trusting NextStep, a crash between a step finishing and its goto being
// applied would resume down the wrong branch. An empty NextStep means
// LastStep was the pipeline's final step — nothing left to resume.
type Checkpoint struct {
	Pipeline       string         `json:"pipeline"`
	LastStep       string         `json:"last_step"`
	NextStep       string         `json:"next_step"`
	CompletedSteps []string       `json:"completed_steps"`
	Variables      map[string]any `json:"variables"`
	SavedAt        time.Time      `json:"saved_at"`
	TTLSeconds     int64          `json:"ttl_seconds"`

	// DefinitionDigest binds this checkpoint to the exact program structure it
	// was written for (DefinitionDigest of the resolved AST). A --resume whose
	// current definition digests differently is refused — resuming would run
	// the persisted variable state through changed control flow. Empty on a
	// checkpoint written before this field existed (resume is then allowed,
	// for backward compatibility).
	DefinitionDigest string `json:"definition_digest,omitempty"`
	// RuntimeVersion is the build that wrote the checkpoint — informational,
	// surfaced on a resume; never a resume gate on its own.
	RuntimeVersion string `json:"runtime_version,omitempty"`
	// StateSchema is the Checkpoint on-disk format version (StateSchemaVersion).
	// A checkpoint from a newer schema than this build knows is refused. 0 (the
	// zero value, from a pre-versioning checkpoint) is treated as compatible.
	StateSchema int `json:"state_schema,omitempty"`
	// Gate is set when the run is suspended at a typed pause,
	// `pause(reason, decision: T)`: the decision a resume must supply.
	// Absent from every other checkpoint, and from one an older build wrote.
	Gate *Gate `json:"gate,omitempty"`
	// InputGate is set when the run is suspended on entering a named stage
	// whose required inputs were unbound: what a resume must supply.
	InputGate *InputGate `json:"input_gate,omitempty"`
	// Parallel is set when the run stopped inside the `parallel` group
	// NextStep names after some of its branches had finished: a resume runs
	// only the others. Absent from every other checkpoint, and from one an
	// older build wrote (which re-runs the whole group).
	Parallel *ParallelProgress `json:"parallel,omitempty"`
}

// ParallelProgress is how far a `parallel` group got before the run stopped
// inside it — a branch failed, timed out, was cancelled or paused, or the
// merge failed, after other branches had finished. A resume re-enters the
// group restoring each branch in Done from its snapshot instead of running
// it again, runs the rest, and merges them all as the group always does.
//
// The checkpoint's Variables are the group's pre-fork state, its own vars
// (GroupVars) included as they were seeded, so the resumed branches fork
// from the same state the finished ones did instead of evaluating those
// vars again.
type ParallelProgress struct {
	// Group is the group's name: the checkpoint's NextStep.
	Group string `json:"group"`
	// GroupVars names the group's own vars held in Checkpoint.Variables.
	GroupVars []string `json:"group_vars,omitempty"`
	// Done maps each branch step that finished to its vars at the barrier,
	// keeping only what the merge needs: each var whose value differs from
	// the pre-fork state, and every var holding a ref object (whose fields
	// the branch may have changed). The rest is the pre-fork state.
	Done map[string]map[string]any `json:"done"`
}

// Redacted returns a copy of c in its persisted form: Variables and each of
// Parallel's branch snapshots with ref objects encoded and resolved secrets
// redacted (RedactVarsForCheckpoint). Each snapshot is encoded on its own: a
// branch holds its own copies of the run's ref objects, under the same IDs.
func (c *Checkpoint) Redacted() *Checkpoint {
	out := *c
	out.Variables = RedactVarsForCheckpoint(c.Variables)
	if c.Parallel != nil {
		p := *c.Parallel
		p.Done = make(map[string]map[string]any, len(c.Parallel.Done))
		for step, vars := range c.Parallel.Done {
			p.Done[step] = RedactVarsForCheckpoint(vars)
		}
		out.Parallel = &p
	}
	return &out
}

// Rehydrate reverses Redacted in place, on a checkpoint just decoded:
// secret placeholders are resolved again and ref markers rebuilt.
func (c *Checkpoint) Rehydrate() error {
	if c.Variables != nil {
		vars, err := RehydrateVars(c.Variables)
		if err != nil {
			return err
		}
		c.Variables = vars
	}
	if c.Parallel != nil {
		p := *c.Parallel
		p.Done = make(map[string]map[string]any, len(c.Parallel.Done))
		for step, vars := range c.Parallel.Done {
			restored, err := RehydrateVars(vars)
			if err != nil {
				return fmt.Errorf("runtime: restoring parallel branch %q: %w", step, err)
			}
			p.Done[step] = restored
		}
		c.Parallel = &p
	}
	return nil
}

// ErrCheckpointDefinitionMismatch is returned by a resume whose current
// pipeline definition no longer matches the one the checkpoint was written
// for. It is deliberately not recoverable automatically: the operator either
// restores the original .mh or re-runs without --resume.
var ErrCheckpointDefinitionMismatch = fmt.Errorf("runtime: checkpoint was written for a different pipeline definition")

// ErrCheckpointSchemaTooNew is returned when a checkpoint's StateSchema is
// higher than this build's StateSchemaVersion — a newer mhl wrote it.
var ErrCheckpointSchemaTooNew = fmt.Errorf("runtime: checkpoint state schema is newer than this runtime supports")

// CompatibleWith reports whether this checkpoint may be resumed by a build
// whose current definition digest is wantDigest. An empty stored digest (a
// pre-versioning checkpoint) or an empty wantDigest (the caller opted out of
// the check) passes. A newer state schema always fails.
func (c *Checkpoint) CompatibleWith(wantDigest string) error {
	if c.StateSchema > StateSchemaVersion {
		return fmt.Errorf("%w (%d > %d)", ErrCheckpointSchemaTooNew, c.StateSchema, StateSchemaVersion)
	}
	if wantDigest == "" || c.DefinitionDigest == "" {
		return nil
	}
	if c.DefinitionDigest != wantDigest {
		return fmt.Errorf("%w (checkpoint %s..., current %s...); restore the original .mh or re-run without --resume",
			ErrCheckpointDefinitionMismatch, short(c.DefinitionDigest), short(wantDigest))
	}
	return nil
}

func short(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

// Expired reports whether the checkpoint is older than its TTL as of now. A
// non-positive TTL (a checkpoint saved before the TTL was fixed, or by a
// zero-config Pipeline) means CheckpointTTL, so no stopped run stays
// resumable — or on disk — forever.
func (c *Checkpoint) Expired(now time.Time) bool {
	if c.SavedAt.IsZero() {
		return false // no save time recorded: nothing to measure the TTL from
	}
	ttl := time.Duration(c.TTLSeconds) * time.Second
	if ttl <= 0 {
		ttl = CheckpointTTL
	}
	return now.After(c.SavedAt.Add(ttl))
}

// StateStore is the checkpoint persistence a Runner performs: load/save/clear
// the in-progress checkpoint for a pipeline, and write a completed run's
// result.json. The built-in implementation is *Store (JSON files under
// .mhl/state); the serve layer supplies an alternative — an extension-backed
// store for a fleet of concurrent runs — via Runner.WithStateStore (Phase 3).
// Session scoping stays a concern of the concrete store: a Runner is always
// handed an already-scoped StateStore.
type StateStore interface {
	Load(pipeline string) (*Checkpoint, bool, error)
	Save(cp *Checkpoint) error
	Clear(pipeline string) error
	WriteResult(pipeline string, vars map[string]any) error
}

var _ StateStore = (*Store)(nil)

// Store persists checkpoints as JSON files under <root>/.mhl/state. When
// Session has scoped it to a per-execution id, dir is <base>/<sessionID> and
// checkpoints for two concurrent runs of the same pipeline never collide;
// base still points at the shared .mhl/state so the .latest pointer can be
// written there.
type Store struct {
	dir       string
	base      string
	sessionID string
	now       func() time.Time
}

// NewStore returns a Store rooted at root; checkpoint files live under
// root/.mhl/state. It is unscoped — call Session to isolate one execution.
func NewStore(root string) *Store {
	dir := filepath.Join(root, StateDirName)
	return &Store{dir: dir, base: dir, now: time.Now}
}

// Session returns a copy of s whose checkpoint files live under
// <base>/<id>, isolating this execution from any other run of the same
// pipeline. An empty id returns s unchanged (the legacy, unscoped layout),
// which is what a --resume that fell back to a pre-session checkpoint, and
// direct-construction unit tests, rely on.
func (s *Store) Session(id string) *Store {
	if id == "" {
		return s
	}
	return &Store{
		dir:       filepath.Join(s.base, id),
		base:      s.base,
		sessionID: id,
		now:       s.now,
	}
}

// WithClock overrides the store's clock; used in tests to simulate TTL expiry.
func (s *Store) WithClock(now func() time.Time) *Store {
	s.now = now
	return s
}

func (s *Store) path(pipeline string) string {
	return filepath.Join(s.dir, pipeline+".json")
}

// Save writes the checkpoint for its pipeline, creating the state directory as
// needed. It stamps SavedAt with the store's clock.
func (s *Store) Save(cp *Checkpoint) error {
	if cp == nil || cp.Pipeline == "" {
		return fmt.Errorf("runtime: cannot save checkpoint without a pipeline name")
	}
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return fmt.Errorf("runtime: creating state dir: %w", err)
	}
	cp.SavedAt = s.now()
	// Checkpoint state is resumed, so a secret with a known credential
	// reference is stored as a re-resolvable placeholder rather than a dead
	// mask (Rehydrate restores it on Load).
	data, err := json.MarshalIndent(cp.Redacted(), "", "  ")
	if err != nil {
		return fmt.Errorf("runtime: encoding checkpoint: %w", err)
	}
	tmp := s.path(cp.Pipeline) + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("runtime: writing checkpoint: %w", err)
	}
	// Atomic replace so a crash mid-write never leaves a torn file.
	if err := os.Rename(tmp, s.path(cp.Pipeline)); err != nil {
		return fmt.Errorf("runtime: committing checkpoint: %w", err)
	}
	// Record this session as the pipeline's most recent, so a later bare
	// `mhl run --resume` knows which per-session directory to continue.
	if s.sessionID != "" {
		if err := writeLatest(s.base, cp.Pipeline, s.sessionID); err != nil {
			return err
		}
	}
	return nil
}

// Load returns the last valid (non-expired) checkpoint for a pipeline. It
// returns ok=false when no checkpoint exists or when the stored checkpoint is
// past its TTL (DR-1); an expired checkpoint is removed so the pipeline
// restarts cleanly.
func (s *Store) Load(pipeline string) (*Checkpoint, bool, error) {
	data, err := os.ReadFile(s.path(pipeline))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("runtime: reading checkpoint: %w", err)
	}
	var cp Checkpoint
	if err := json.Unmarshal(data, &cp); err != nil {
		return nil, false, fmt.Errorf("runtime: decoding checkpoint: %w", err)
	}
	if cp.Expired(s.now()) {
		// Stale state must not be trusted; drop it.
		_ = s.Clear(pipeline)
		return nil, false, nil
	}
	if err := cp.Rehydrate(); err != nil {
		return nil, false, err
	}
	return &cp, true, nil
}

// Clear removes any checkpoint for a pipeline. It is idempotent. For a
// session-scoped store it also drops the session directory once nothing else
// is left in it, and removes a legacy top-level <base>/<pipeline>.json left
// by a pre-session mhl so a subsequent run doesn't resume from stale state.
func (s *Store) Clear(pipeline string) error {
	err := os.Remove(s.path(pipeline))
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("runtime: clearing checkpoint: %w", err)
	}
	if s.sessionID != "" {
		legacy := filepath.Join(s.base, pipeline+".json")
		if rmErr := os.Remove(legacy); rmErr != nil && !os.IsNotExist(rmErr) {
			return fmt.Errorf("runtime: clearing legacy checkpoint: %w", rmErr)
		}
		// Best-effort: succeeds only when the session dir is now empty.
		_ = os.Remove(s.dir)
	}
	return nil
}

// RedactVars returns a deep copy of vars with every nested string value and
// object key scrubbed through auth.Redact, so a secret stored one level down
// (`{"creds": {"token": "…"}}`, `["…"]`) or used as a dynamic key is masked
// too. Top-level keys are source-level variable names, not runtime values, and
// are preserved. Numbers and bools pass through untouched. WriteResult and
// protocol output boundaries use this directly; resumable checkpoints use the
// equivalent RedactVarsForCheckpoint policy so exact credential references can
// be rehydrated instead of becoming dead masks.
func RedactVars(vars map[string]any) map[string]any {
	out := make(map[string]any, len(vars))
	for key, value := range vars {
		out[key] = redactValue(value)
	}
	return out
}

// redactValue applies auth.Redact to every string reachable from v, copying
// any map or slice it descends into so the caller's structure is left
// unmodified. Map shapes other than map[string]any (map[any]any from a
// decoded literal) and []any are both handled; unknown types pass through.
func redactValue(v any) any {
	switch t := v.(type) {
	case string:
		return auth.Redact(t)
	case map[string]any:
		m := make(map[string]any, len(t))
		for k, val := range t {
			m[auth.Redact(k)] = redactValue(val)
		}
		return m
	case map[any]any:
		m := make(map[any]any, len(t))
		for k, val := range t {
			if key, ok := k.(string); ok {
				k = auth.Redact(key)
			}
			m[k] = redactValue(val)
		}
		return m
	case []any:
		s := make([]any, len(t))
		for i, val := range t {
			s[i] = redactValue(val)
		}
		return s
	case []string:
		s := make([]string, len(t))
		for i, val := range t {
			s[i] = auth.Redact(val)
		}
		return s
	default:
		return v
	}
}

// RedactValue is the exported entry point for redacting an arbitrary value
// (a single variable, a protocol result payload) with the same recursive
// policy RedactVars applies to a checkpoint's variable map.
func RedactValue(v any) any { return redactValue(v) }

// secretRefKey is the sole field of the placeholder object a checkpoint
// stores in place of a resolved secret whose credential reference is known.
// RehydrateVars re-resolves it on load, so a fresh-process --resume recovers
// the live value instead of a dead mask.
const secretRefKey = "__mhl_secret_ref__"

// secretKeyRefPrefix marks an object key that was itself a resolved secret.
// JSON object keys cannot carry the object-shaped secretRefKey placeholder
// used for values, so the credential reference is encoded into a reserved
// string key and resolved again by RehydrateVars.
const secretKeyRefPrefix = "__mhl_secret_key_ref__:"

// ErrNonSerializableVar is wrapped by the error CheckpointableVars returns
// for a pipeline variable holding a value a checkpoint cannot faithfully
// round-trip through JSON (a closure, a function, a channel, an opaque
// handle). Persisting it would silently drop the value to `{}` and a
// --resume would then fail far from the cause, so the run fails here instead.
var ErrNonSerializableVar = fmt.Errorf("runtime: pipeline variable is not checkpointable")

// CheckpointableVars reports the first pipeline variable whose value cannot
// be checkpointed. Checkpoint state is JSON: only nil, strings, numbers,
// bools, and arrays/objects of those survive a Save/Load round-trip
// (resolved secrets are additionally stored as re-resolvable references, see
// RedactVarsForCheckpoint). A value of any other kind — most often a closure
// assigned to a pipeline-scoped `var` — is rejected up front.
func CheckpointableVars(vars map[string]any) error {
	// Checked in encoded form: a ref object becomes a plain marker there
	// (value.EncodeRefs), and a ref cycle a finite one.
	for key, value := range value.EncodeRefs(vars) {
		if t, ok := firstUnserializable(value); ok {
			return fmt.Errorf("%w: %q holds a %s — assign only strings, numbers, bools, arrays and objects to a pipeline-scoped var (a closure or handle cannot be resumed)", ErrNonSerializableVar, key, t)
		}
	}
	return nil
}

// firstUnserializable returns the type description of the first value
// reachable from v that JSON cannot represent, or ok=false when the whole
// structure is checkpoint-safe.
func firstUnserializable(v any) (string, bool) {
	switch t := v.(type) {
	case nil, string, bool,
		int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64,
		float32, float64,
		json.Number:
		return "", false
	case []any:
		for _, e := range t {
			if d, bad := firstUnserializable(e); bad {
				return d, true
			}
		}
		return "", false
	case []string:
		return "", false
	case map[string]any:
		for _, e := range t {
			if d, bad := firstUnserializable(e); bad {
				return d, true
			}
		}
		return "", false
	case map[any]any:
		for _, e := range t {
			if d, bad := firstUnserializable(e); bad {
				return d, true
			}
		}
		return "", false
	default:
		return fmt.Sprintf("%T", v), true
	}
}

// RedactVarsForCheckpoint is RedactVars for state that will be resumed: a
// string value or object key that is exactly a resolved secret with a known
// reference (auth.RefFor) is replaced by a rehydratable marker rather than the
// "[REDACTED]" mask. Every other string (including a secret only embedded as a
// substring) is masked exactly as RedactVars does.
//
// Ref objects are encoded first (value.EncodeRefs): each is written with its
// id, so RehydrateVars can give back one shared object per id.
func RedactVarsForCheckpoint(vars map[string]any) map[string]any {
	vars = value.EncodeRefs(vars)
	out := make(map[string]any, len(vars))
	for key, value := range vars {
		out[key] = redactValueForCheckpoint(value)
	}
	return out
}

func redactValueForCheckpoint(v any) any {
	switch t := v.(type) {
	case string:
		if ref, ok := auth.RefFor(t); ok {
			return map[string]any{secretRefKey: ref}
		}
		return auth.Redact(t)
	case map[string]any:
		m := make(map[string]any, len(t))
		for k, val := range t {
			m[redactCheckpointKey(k)] = redactValueForCheckpoint(val)
		}
		return m
	case map[any]any:
		m := make(map[any]any, len(t))
		for k, val := range t {
			if key, ok := k.(string); ok {
				k = redactCheckpointKey(key)
			}
			m[k] = redactValueForCheckpoint(val)
		}
		return m
	case []any:
		s := make([]any, len(t))
		for i, val := range t {
			s[i] = redactValueForCheckpoint(val)
		}
		return s
	case []string:
		s := make([]any, len(t))
		for i, val := range t {
			s[i] = redactValueForCheckpoint(val)
		}
		return s
	default:
		return v
	}
}

func redactCheckpointKey(key string) string {
	if ref, ok := auth.RefFor(key); ok {
		return secretKeyRefPrefix + base64.RawURLEncoding.EncodeToString([]byte(ref))
	}
	return auth.Redact(key)
}

// RehydrateVars walks a checkpoint's decoded variables and replaces every
// {secretRefKey: ref} placeholder written by RedactVarsForCheckpoint with the
// value re-resolved from that reference. A reference that no longer resolves
// (the environment variable is gone) is a hard error: a resumed run must not
// silently proceed with a missing credential. Ambiguous references recorded
// when distinct credentials shared a value also fail explicitly on resume.
func RehydrateVars(vars map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(vars))
	for key, value := range vars {
		rv, err := rehydrateValue(value)
		if err != nil {
			return nil, fmt.Errorf("runtime: restoring checkpoint variable %q: %w", key, err)
		}
		out[key] = rv
	}
	return value.DecodeRefs(out), nil
}

func rehydrateValue(v any) (any, error) {
	switch t := v.(type) {
	case map[string]any:
		if ref, ok := placeholderRef(t); ok {
			return auth.Resolve(ref)
		}
		m := make(map[string]any, len(t))
		for k, val := range t {
			rk, err := rehydrateCheckpointKey(k)
			if err != nil {
				return nil, err
			}
			rv, err := rehydrateValue(val)
			if err != nil {
				return nil, err
			}
			m[rk] = rv
		}
		return m, nil
	case map[any]any:
		m := make(map[any]any, len(t))
		for k, val := range t {
			if key, ok := k.(string); ok {
				rk, err := rehydrateCheckpointKey(key)
				if err != nil {
					return nil, err
				}
				k = rk
			}
			rv, err := rehydrateValue(val)
			if err != nil {
				return nil, err
			}
			m[k] = rv
		}
		return m, nil
	case []any:
		s := make([]any, len(t))
		for i, val := range t {
			rv, err := rehydrateValue(val)
			if err != nil {
				return nil, err
			}
			s[i] = rv
		}
		return s, nil
	default:
		return v, nil
	}
}

func rehydrateCheckpointKey(key string) (string, error) {
	if !strings.HasPrefix(key, secretKeyRefPrefix) {
		return key, nil
	}
	encoded := strings.TrimPrefix(key, secretKeyRefPrefix)
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || len(raw) == 0 {
		return "", fmt.Errorf("invalid credential reference in checkpoint object key")
	}
	value, err := auth.Resolve(string(raw))
	if err != nil {
		return "", err
	}
	return value, nil
}

// placeholderRef reports whether m is exactly a {secretRefKey: "<ref>"}
// placeholder and returns the reference string.
func placeholderRef(m map[string]any) (string, bool) {
	if len(m) != 1 {
		return "", false
	}
	ref, ok := m[secretRefKey].(string)
	return ref, ok && ref != ""
}

// WriteResult persists a completed run's final variable state as result.json
// in this (session-scoped) store's directory, and records the session as the
// pipeline's most recent — the two things a later run's `context:` element
// reads back. Strings are redacted exactly as a checkpoint's are. A no-op on
// an unscoped store (there is no session directory to write into).
func (s *Store) WriteResult(pipeline string, vars map[string]any) error {
	if s.sessionID == "" {
		return nil
	}
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return fmt.Errorf("runtime: creating session dir: %w", err)
	}
	data, err := json.MarshalIndent(RedactVars(vars), "", "  ")
	if err != nil {
		return fmt.Errorf("runtime: encoding result: %w", err)
	}
	tmp := filepath.Join(s.dir, "result.json.tmp")
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("runtime: writing result: %w", err)
	}
	if err := os.Rename(tmp, filepath.Join(s.dir, "result.json")); err != nil {
		return fmt.Errorf("runtime: committing result: %w", err)
	}
	return writeLatest(s.base, pipeline, s.sessionID)
}
