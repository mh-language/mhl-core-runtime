package execsvc_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/execsvc"
)

// A ConfigMap volume is links beside a hidden directory holding the files:
// hello.mh -> ..data/hello.mh, ..data -> ..<timestamp>.
func TestLoadConfigMapVolume(t *testing.T) {
	dir := t.TempDir()
	real := "..2026_12_30_00_00_00.1"
	if err := os.Mkdir(filepath.Join(dir, real), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, src := range map[string]string{
		"lib.mh":   "export tool Lib { hi(): string { return \"hi\" } }\n",
		"hello.mh": "import { Lib } from \"./lib.mh\"\nworkflow Hello { step S { log(Lib.hi()) } }\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, real, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join("..data", name), filepath.Join(dir, name)); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
	}
	if err := os.Symlink(real, filepath.Join(dir, "..data")); err != nil {
		t.Fatal(err)
	}
	// The second root is itself hidden: only subdirectories are skipped.
	for _, root := range []string{dir, filepath.Join(dir, real)} {
		wfs, err := execsvc.Load(root)
		if err != nil {
			t.Fatalf("Load(%s): %v", root, err)
		}
		if _, ok := wfs["Hello"]; !ok || len(wfs) != 1 {
			t.Errorf("Load(%s) = %v, want only Hello", root, wfs)
		}
	}
}
