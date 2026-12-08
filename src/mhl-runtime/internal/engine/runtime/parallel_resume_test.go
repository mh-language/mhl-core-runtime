package runtime_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/engine/runtime"
	"github.com/mh-language/mhl-core-runtime/internal/engine/value"
	"github.com/mh-language/mhl-core-runtime/internal/features/auth"
)

// groupResumePipeline is Pre → parallel G { A, B } → Post, checkpointed
// per step.
func groupResumePipeline() runtime.Pipeline {
	return runtime.Pipeline{
		Name:  "ParResume",
		Steps: []string{"Pre", "A", "B", "Post"},
		Stages: []runtime.Stage{
			{Name: "Pre", Steps: []string{"Pre"}},
			{Name: "G", Steps: []string{"A", "B"}, Parallel: true},
			{Name: "Post", Steps: []string{"Post"}},
		},
		Checkpoint: runtime.CheckpointConfig{Enabled: true, Strategy: "per_step"},
	}
}

// stepLog records which steps ran, from concurrent branches too.
type stepLog struct {
	mu  sync.Mutex
	ran []string
}

func (l *stepLog) add(step string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ran = append(l.ran, step)
}

func (l *stepLog) sorted() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := append([]string(nil), l.ran...)
	sort.Strings(out)
	return out
}

// A branch that finished before its sibling failed is not run again by the
// resume: its writes come back from the checkpoint and merge as they would
// have, and it is reported skipped, not executed.
func TestResumeSkipsFinishedParallelBranch(t *testing.T) {
	root := t.TempDir()
	p := groupResumePipeline()

	_, err := runtime.NewRunner(root).Run(context.Background(), p, nil, func(_ context.Context, step string, rc *runtime.RunContext) error {
		switch step {
		case "Pre":
			rc.Vars["seed"] = "s"
		case "A":
			rc.Vars["a"] = "from A"
		case "B":
			return errSimulatedCrash
		}
		return nil
	}, false)
	if err == nil {
		t.Fatal("expected the simulated crash from branch B")
	}

	var log stepLog
	var post map[string]any
	res, err := runtime.NewRunner(root).Run(context.Background(), p, nil, func(_ context.Context, step string, rc *runtime.RunContext) error {
		log.add(step)
		switch step {
		case "B":
			rc.Vars["b"] = "from B"
		case "Post":
			post = map[string]any{"a": rc.Vars["a"], "b": rc.Vars["b"], "seed": rc.Vars["seed"]}
		}
		return nil
	}, true)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if got := log.sorted(); !equalStrings(got, []string{"B", "Post"}) {
		t.Fatalf("resume ran %v, want only the failed branch B, then Post", got)
	}
	if post["a"] != "from A" || post["b"] != "from B" || post["seed"] != "s" {
		t.Fatalf("Post saw %v, want both branches' writes and the pre-group state", post)
	}
	if !equalStrings(res.Executed, []string{"B", "Post"}) {
		t.Fatalf("Executed = %v, want [B Post]", res.Executed)
	}
	if !equalStrings(res.Skipped, []string{"Pre", "A"}) {
		t.Fatalf("Skipped = %v, want [Pre A]", res.Skipped)
	}
}

// The restored branch's writes still meet the merge rules: a var it wrote
// and the re-run sibling writes differently is the same conflict as
// without a stop in between.
func TestResumedParallelBranchStillConflicts(t *testing.T) {
	root := t.TempDir()
	p := groupResumePipeline()

	_, _ = runtime.NewRunner(root).Run(context.Background(), p, nil, func(_ context.Context, step string, rc *runtime.RunContext) error {
		switch step {
		case "A":
			rc.Vars["x"] = 1.0
		case "B":
			return errSimulatedCrash
		}
		return nil
	}, false)

	_, err := runtime.NewRunner(root).Run(context.Background(), p, nil, func(_ context.Context, step string, rc *runtime.RunContext) error {
		if step == "B" {
			rc.Vars["x"] = 2.0
		}
		return nil
	}, true)
	if err == nil || !strings.Contains(err.Error(), "both assigned") {
		t.Fatalf("err = %v, want the conflict on x", err)
	}
}

// A restored branch's change to a field of a shared ref object merges by
// identity with the re-run sibling's change to another field, and every
// name holding that ref still holds one object afterwards.
func TestResumedParallelBranchMergesRefFields(t *testing.T) {
	root := t.TempDir()
	p := groupResumePipeline()

	_, _ = runtime.NewRunner(root).Run(context.Background(), p, nil, func(_ context.Context, step string, rc *runtime.RunContext) error {
		switch step {
		case "Pre":
			r := value.NewRef(map[string]any{"a": 0.0, "b": 0.0})
			rc.Vars["r"] = r
			rc.Vars["alias"] = map[string]any{"same": r}
		case "A":
			rc.Vars["r"].(*value.Ref).Fields["a"] = 1.0
		case "B":
			return errSimulatedCrash
		}
		return nil
	}, false)

	var r, alias *value.Ref
	_, err := runtime.NewRunner(root).Run(context.Background(), p, nil, func(_ context.Context, step string, rc *runtime.RunContext) error {
		switch step {
		case "B":
			rc.Vars["r"].(*value.Ref).Fields["b"] = 2.0
		case "Post":
			r = rc.Vars["r"].(*value.Ref)
			alias = rc.Vars["alias"].(map[string]any)["same"].(*value.Ref)
		}
		return nil
	}, true)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if r.Fields["a"] != 1.0 || r.Fields["b"] != 2.0 {
		t.Fatalf("ref fields = %v, want a from the restored branch and b from the re-run one", r.Fields)
	}
	if r != alias {
		t.Fatal("both names must hold one ref object after the merge")
	}
}

// A group's own vars are not seeded again by a resume: the re-run branches
// fork from the values the finished ones saw, and the vars still end with
// the group.
func TestResumedParallelGroupKeepsItsSeededVars(t *testing.T) {
	root := t.TempDir()
	p := groupResumePipeline()
	p.Stages[1].Vars = []string{"ticket"}
	seeded := 0
	p.GroupVarsInit = func(_ context.Context, group string, rc *runtime.RunContext) error {
		seeded++
		rc.Vars["ticket"] = float64(seeded) // differs every time it is evaluated
		return nil
	}

	_, _ = runtime.NewRunner(root).Run(context.Background(), p, nil, func(_ context.Context, step string, rc *runtime.RunContext) error {
		switch step {
		case "A":
			rc.Vars["ticket_a"] = rc.Vars["ticket"]
		case "B":
			return errSimulatedCrash
		}
		return nil
	}, false)

	var post map[string]any
	_, err := runtime.NewRunner(root).Run(context.Background(), p, nil, func(_ context.Context, step string, rc *runtime.RunContext) error {
		switch step {
		case "B":
			rc.Vars["ticket_b"] = rc.Vars["ticket"]
		case "Post":
			post = map[string]any{}
			for k, v := range rc.Vars {
				post[k] = v
			}
		}
		return nil
	}, true)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if seeded != 1 {
		t.Fatalf("group vars seeded %d times, want once (the resume reuses the first seed)", seeded)
	}
	if post["ticket_a"] != 1.0 || post["ticket_b"] != 1.0 {
		t.Fatalf("branches saw tickets %v and %v, want both 1", post["ticket_a"], post["ticket_b"])
	}
	if _, leaked := post["ticket"]; leaked {
		t.Fatal("the group's own var outlived the group")
	}
}

// A finished branch's snapshot is persisted like the run's variables: a
// resolved secret as its credential reference, never its value, resolved
// again when the resume restores the branch.
func TestParallelBranchSnapshotRedactsSecrets(t *testing.T) {
	secret := "branch-snapshot-secret-value"
	t.Setenv("MHL_BRANCH_SNAPSHOT_SECRET", secret)
	resolved, err := auth.Resolve(`env("MHL_BRANCH_SNAPSHOT_SECRET")`)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	p := groupResumePipeline()

	_, _ = runtime.NewRunner(root).Run(context.Background(), p, nil, func(_ context.Context, step string, rc *runtime.RunContext) error {
		switch step {
		case "A":
			rc.Vars["token"] = resolved
		case "B":
			return errSimulatedCrash
		}
		return nil
	}, false)

	data, err := os.ReadFile(filepath.Join(root, runtime.StateDirName, p.Name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), secret) {
		t.Fatalf("checkpoint persisted the resolved secret: %s", data)
	}
	if !strings.Contains(string(data), `"parallel"`) || !strings.Contains(string(data), `env(\"MHL_BRANCH_SNAPSHOT_SECRET\")`) {
		t.Fatalf("checkpoint lacks the branch snapshot's credential reference: %s", data)
	}

	var token any
	_, err = runtime.NewRunner(root).Run(context.Background(), p, nil, func(_ context.Context, step string, rc *runtime.RunContext) error {
		if step == "Post" {
			token = rc.Vars["token"]
		}
		return nil
	}, true)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if token != secret {
		t.Fatalf("restored branch token = %v, want the live secret", token)
	}
}

// A pause in one branch keeps its finished sibling too: the resume runs the
// pausing branch again, not the sibling.
func TestResumeAfterBranchPauseSkipsFinishedSibling(t *testing.T) {
	root := t.TempDir()
	p := groupResumePipeline()

	res, err := runtime.NewRunner(root).Run(context.Background(), p, nil, func(_ context.Context, step string, rc *runtime.RunContext) error {
		if step == "B" {
			return &runtime.PauseSignal{Reason: "approve B"}
		}
		return nil
	}, false)
	if err != nil || !res.Paused {
		t.Fatalf("expected a pause: res=%+v err=%v", res, err)
	}

	var log stepLog
	if _, err := runtime.NewRunner(root).Run(context.Background(), p, nil, func(_ context.Context, step string, _ *runtime.RunContext) error {
		log.add(step)
		return nil
	}, true); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if got := log.sorted(); !equalStrings(got, []string{"B", "Post"}) {
		t.Fatalf("resume ran %v, want [B Post]", got)
	}
}

// A branch that blew its own timeout, with checkpointing but not per_step,
// still leaves its finished sibling for the resume.
func TestResumeAfterBranchTimeoutSkipsFinishedSibling(t *testing.T) {
	root := t.TempDir()
	p := groupResumePipeline()
	p.Checkpoint = runtime.CheckpointConfig{Enabled: true}
	p.StepTimeouts = map[string]time.Duration{"B": 20 * time.Millisecond}

	_, err := runtime.NewRunner(root).Run(context.Background(), p, nil, func(ctx context.Context, step string, _ *runtime.RunContext) error {
		if step == "B" {
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	}, false)
	if !errors.Is(err, runtime.ErrStepTimeout) {
		t.Fatalf("err = %v, want a step timeout", err)
	}

	var log stepLog
	if _, err := runtime.NewRunner(root).Run(context.Background(), p, nil, func(_ context.Context, step string, _ *runtime.RunContext) error {
		log.add(step)
		return nil
	}, true); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if got := log.sorted(); !equalStrings(got, []string{"B", "Post"}) {
		t.Fatalf("resume ran %v, want [B Post]", got)
	}
}

// A merge that fails after the barrier leaves every branch finished: the
// resume runs the merge again, no branch.
func TestResumeAfterMergeFailureRunsOnlyTheMerge(t *testing.T) {
	root := t.TempDir()
	p := groupResumePipeline()
	p.Stages[1].Merge = "G.merge"

	_, err := runtime.NewRunner(root).Run(context.Background(), p, nil, func(_ context.Context, step string, rc *runtime.RunContext) error {
		switch step {
		case "A":
			rc.Vars["a"] = "A"
		case "G.merge":
			return errSimulatedCrash
		}
		return nil
	}, false)
	if err == nil {
		t.Fatal("expected the merge to fail")
	}

	var log stepLog
	var merged any
	if _, err := runtime.NewRunner(root).Run(context.Background(), p, nil, func(_ context.Context, step string, rc *runtime.RunContext) error {
		log.add(step)
		if step == "G.merge" {
			merged = rc.Vars["a"]
		}
		return nil
	}, true); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if got := log.sorted(); !equalStrings(got, []string{"G.merge", "Post"}) {
		t.Fatalf("resume ran %v, want [G.merge Post]", got)
	}
	if merged != "A" {
		t.Fatalf("merge saw a = %v, want the restored branch's write", merged)
	}
}

// With no branch finished there is nothing to keep: the checkpoint is the
// one before the group, and the resume runs it whole.
func TestResumeWithNoFinishedBranchRunsWholeGroup(t *testing.T) {
	root := t.TempDir()
	p := groupResumePipeline()

	_, _ = runtime.NewRunner(root).Run(context.Background(), p, nil, func(_ context.Context, step string, _ *runtime.RunContext) error {
		if step == "A" || step == "B" {
			return errSimulatedCrash
		}
		return nil
	}, false)
	cp, ok, err := runtime.NewStore(root).Load(p.Name)
	if err != nil || !ok {
		t.Fatalf("load: ok=%v err=%v", ok, err)
	}
	if cp.Parallel != nil || cp.NextStep != "G" {
		t.Fatalf("checkpoint = next %q, parallel %+v; want the group, no progress", cp.NextStep, cp.Parallel)
	}

	var log stepLog
	if _, err := runtime.NewRunner(root).Run(context.Background(), p, nil, func(_ context.Context, step string, _ *runtime.RunContext) error {
		log.add(step)
		return nil
	}, true); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if got := log.sorted(); !equalStrings(got, []string{"A", "B", "Post"}) {
		t.Fatalf("resume ran %v, want [A B Post]", got)
	}
}

// --from redoes a stage whole: the group's finished branches run again, and
// its own vars kept for the restore are not left behind in the run's vars.
func TestResumeFromStageRerunsFinishedBranches(t *testing.T) {
	root := t.TempDir()
	p := groupResumePipeline()
	p.StageOf = map[string]string{"Pre": "S", "G": "S", "A": "S", "B": "S", "Post": "S"}
	p.StageEntry = map[string]string{"S": "Pre"}
	p.Stages[1].Vars = []string{"ticket"}
	p.GroupVarsInit = func(_ context.Context, _ string, rc *runtime.RunContext) error {
		rc.Vars["ticket"] = 1.0
		return nil
	}

	_, _ = runtime.NewRunner(root).Run(context.Background(), p, nil, func(_ context.Context, step string, _ *runtime.RunContext) error {
		if step == "B" {
			return errSimulatedCrash
		}
		return nil
	}, false)

	var log stepLog
	var preSawTicket bool
	if _, err := runtime.NewRunner(root).WithResumeFrom("S").Run(context.Background(), p, nil, func(_ context.Context, step string, rc *runtime.RunContext) error {
		log.add(step)
		if step == "Pre" {
			_, preSawTicket = rc.Vars["ticket"]
		}
		return nil
	}, true); err != nil {
		t.Fatalf("resume --from: %v", err)
	}
	if got := log.sorted(); !equalStrings(got, []string{"A", "B", "Post", "Pre"}) {
		t.Fatalf("resume --from ran %v, want every step", got)
	}
	if preSawTicket {
		t.Fatal("the group's own var was left in the run's vars before the group started")
	}
}

// A resume of a run whose group no longer declares the same own vars (a
// forced resume across an edit) does not restore branches measured against
// the old ones: the group starts afresh.
func TestResumeDropsProgressOfAChangedGroup(t *testing.T) {
	root := t.TempDir()
	p := groupResumePipeline()
	if err := runtime.NewStore(root).Save(&runtime.Checkpoint{
		Pipeline:  p.Name,
		NextStep:  "G",
		Variables: map[string]any{"old": 1.0},
		Parallel: &runtime.ParallelProgress{
			Group:     "G",
			GroupVars: []string{"old"},
			Done:      map[string]map[string]any{"A": {"a": "stale"}},
		},
	}); err != nil {
		t.Fatal(err)
	}

	var log stepLog
	var sawOld bool
	if _, err := runtime.NewRunner(root).Run(context.Background(), p, nil, func(_ context.Context, step string, rc *runtime.RunContext) error {
		log.add(step)
		if step == "A" {
			_, sawOld = rc.Vars["old"]
		}
		return nil
	}, true); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if got := log.sorted(); !equalStrings(got, []string{"A", "B", "Post"}) {
		t.Fatalf("resume ran %v, want the whole group", got)
	}
	if sawOld {
		t.Fatal("the dropped progress's group var was left in the run's vars")
	}
}
