package runtime_test

import (
	"sync"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/engine/runtime"
)

// TestConcurrentSaveAcrossSessionsOfTheSamePipelineNeverErrors reproduces a
// real failure: a side-effect-free workflow (e.g. ArtifactPreview) called
// once per item of a batch instead of once for the whole batch runs several
// sessions of the *same* pipeline name concurrently. Each session's own
// checkpoint file is already isolated (Store.Session scopes it under
// <base>/<sessionID>/), but every one of them also updates the pipeline's
// shared ".latest" pointer under <base>/ — and that used a single
// unconditional "pipeline.latest.tmp" temp file for every writer, so one
// session's os.Rename could find another had already renamed the same tmp
// file away first: "runtime: committing latest pointer: rename
// .../P.latest.tmp .../P.latest: no such file or directory". Seen for real
// against the MCP server, not just in theory.
func TestConcurrentSaveAcrossSessionsOfTheSamePipelineNeverErrors(t *testing.T) {
	base := runtime.NewStore(t.TempDir())

	const n = 20
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sess := base.Session(runtime.NewSessionID())
			errs <- sess.Save(&runtime.Checkpoint{Pipeline: "ArtifactPreview", LastStep: "Dispatch", NextStep: "Done"})
		}(i)
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Errorf("concurrent Save on the same pipeline name failed: %v", err)
		}
	}
}

// TestRepeatedConcurrentSaveOfTheSamePipelineNeverErrors: the same race,
// kept up long enough to hit Windows, where os.Rename (MoveFileEx with
// MOVEFILE_REPLACE_EXISTING) onto a target that another writer is replacing
// at that moment — or that an antivirus scan holds open — fails with "Access
// is denied". Seen for real: an app firing four reads of the same workflow
// at once lost about one read in forty.
func TestRepeatedConcurrentSaveOfTheSamePipelineNeverErrors(t *testing.T) {
	base := runtime.NewStore(t.TempDir())

	const writers, saves = 8, 60
	errs := make(chan error, writers*saves)
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < saves; j++ {
				sess := base.Session(runtime.NewSessionID())
				errs <- sess.Save(&runtime.Checkpoint{Pipeline: "WorkItem", LastStep: "Dispatch", NextStep: "Done"})
			}
		}()
	}
	wg.Wait()
	close(errs)

	failed := 0
	for err := range errs {
		if err != nil {
			if failed == 0 {
				t.Errorf("concurrent Save on the same pipeline name failed: %v", err)
			}
			failed++
		}
	}
	if failed > 0 {
		t.Errorf("%d of %d saves failed", failed, writers*saves)
	}
}
