package cli_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/extension/external"
	"github.com/mh-language/mhl-core-runtime/internal/extension/official"
)

// requireKind is for a test that runs a real `extension <kind>` declaration
// — `mcp` or `a2a` — which the runtime no longer serves itself: the official
// package (mhl.mcp / mhl.a2a) must be visible the way `mhl run` finds it.
// `make test` bundles the listed packages and points MHL_BUNDLED_EXTENSIONS
// at them; a bare `go test` has none, so the test is skipped with how to get
// them. When MHL_BUNDLED_EXTENSIONS is set but does not serve kind, the
// setup is broken, and the test fails rather than skip, so CI cannot pass
// without running it.
func requireKind(t *testing.T, kind string) {
	t.Helper()
	if _, ok := external.SpecFor(filepath.Join(t.TempDir(), "main.mh"), kind, ""); ok {
		return
	}
	id, _ := official.ForKind(kind)
	if dir := os.Getenv("MHL_BUNDLED_EXTENSIONS"); dir != "" {
		t.Fatalf("MHL_BUNDLED_EXTENSIONS=%s does not serve kind %q (the official package %s): run `make official-extensions`", dir, kind, id)
	}
	t.Skipf("no extension serves kind %q: run `make test`, which bundles the official package %s (or set MHL_BUNDLED_EXTENSIONS)", kind, id)
}
