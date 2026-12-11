package cli_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// pkgDir is this package's source directory: the working directory `go test`
// starts the test binary in, before TestMain leaves it.
var pkgDir string

// TestMain runs the whole package from a scratch working directory. Many tests
// run a pipeline without --state-dir, and a run's checkpoints default to
// ./.mhl/state: from the package directory they piled up in the source tree
// and outlived the run, so a later `go test` could meet an earlier run's
// checkpoint. The scratch directory is removed when the tests end. A test that
// reads a checked-in fixture names it through testdataPath, never by a path
// relative to the working directory.
func TestMain(m *testing.M) {
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "getwd:", err)
		os.Exit(1)
	}
	pkgDir = wd
	scratch, err := os.MkdirTemp("", "mhl-cli-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "scratch dir:", err)
		os.Exit(1)
	}
	if err := os.Chdir(scratch); err != nil {
		fmt.Fprintln(os.Stderr, "chdir:", err)
		os.Exit(1)
	}
	defer func() {
		// Leave the directory before removing it: Windows refuses to delete
		// the working directory.
		_ = os.Chdir(wd)
		_ = os.RemoveAll(scratch)
	}()
	m.Run()
}

// testdataPath returns the absolute path of a fixture in this package's
// testdata directory.
func testdataPath(name string) string {
	return filepath.Join(pkgDir, "testdata", name)
}
