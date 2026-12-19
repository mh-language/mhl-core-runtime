package cli_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/cli"
	"github.com/mh-language/mhl-core-runtime/internal/extension/external"
)

// changedPackage puts in the working directory a locked package serving kind
// "queue" whose files no longer match the lock.
func changedPackage(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv(external.BundledDirEnv, "")
	pkg := filepath.Join(".mhl", "extensions", "com.test.queue")
	if err := os.MkdirAll(pkg, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"id":"com.test.queue","version":"1.0.0","api_version":"` + external.APIVersion + `","executable":"run.exe",` +
		`"declarations":[{"kind":"queue","methods":[{"name":"push"}]}]}`
	for name, data := range map[string]string{"extension.json": manifest, "run.exe": "changed"} {
		if err := os.WriteFile(filepath.Join(pkg, name), []byte(data), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	wrong := strings.Repeat("0", 64)
	lock := external.Lock{LockfileVersion: 2, Extensions: map[string]external.LockEntry{
		"com.test.queue": {Version: "1.0.0", SHA256: wrong, PackageSHA256: wrong},
	}}
	if err := lock.Save(external.LockPath); err != nil {
		t.Fatal(err)
	}
}

const queueRefused = `warning: extension "com.test.queue" not loaded: package sha256 does not match the lock`

// TestRunRefusesAChangedPackageBeforeTheFirstStep: the package a program
// declares, itself or through an import, is checked before anything runs.
func TestRunRefusesAChangedPackageBeforeTheFirstStep(t *testing.T) {
	const step = `step A { log("step ran")  %s.push("x")  complete() }`
	for name, files := range map[string]map[string]string{
		"declared": {"main.mh": "extension queue Q {}\nworkflow W { " + strings.Replace(step, "%s", "Q", 1) + " }"},
		"imported": {
			"main.mh": "import \"./lib.mh\"\nworkflow W { " + strings.Replace(step, "%s", "Q", 1) + " }",
			"lib.mh":  "extension queue Q {}",
		},
	} {
		t.Run(name, func(t *testing.T) {
			changedPackage(t)
			for file, src := range files {
				if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			var buf bytes.Buffer
			err := cli.Run([]string{"run", "main.mh"}, &buf)
			if err == nil || !strings.Contains(err.Error(), `no extension registered for kind "queue"`) {
				t.Fatalf("err = %v, want the extension missing", err)
			}
			warned, ran := strings.Index(buf.String(), queueRefused), strings.Index(buf.String(), "step ran")
			if warned < 0 || ran < 0 || warned > ran || strings.Count(buf.String(), queueRefused) != 1 {
				t.Fatalf("want one warning, before the step:\n%s", buf.String())
			}

			buf.Reset()
			_ = cli.Run([]string{"run", "main.mh", "--dry-run"}, &buf)
			if !strings.Contains(buf.String(), queueRefused) {
				t.Fatalf("--dry-run did not report the package:\n%s", buf.String())
			}
		})
	}
}

// TestRunIgnoresAChangedPackageItDoesNotDeclare: such a program neither pays
// for the check nor hears of it; `mhl extension doctor` reports the package.
func TestRunIgnoresAChangedPackageItDoesNotDeclare(t *testing.T) {
	changedPackage(t)
	if err := os.WriteFile("main.mh", []byte(`workflow W { step A { log("step ran")  complete() } }`), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := cli.Run([]string{"run", "main.mh"}, &buf); err != nil || strings.Contains(buf.String(), "not loaded") {
		t.Fatalf("err = %v, output:\n%s", err, buf.String())
	}
	buf.Reset()
	if err := cli.Run([]string{"extension", "doctor"}, &buf); err == nil || !strings.Contains(buf.String(), "package sha256 does not match") {
		t.Fatalf("doctor: err = %v, output:\n%s", err, buf.String())
	}
}

// TestStartTelemetryReportsAChangedPackage: the sink package is checked too,
// and tracing is turned off with the reason, not as "not installed".
func TestStartTelemetryReportsAChangedPackage(t *testing.T) {
	changedPackage(t)
	t.Setenv("MHL_TELEMETRY", "com.test.queue")
	var errw bytes.Buffer
	cli.StartTelemetry(&errw)()
	if want := "mhl: tracing off: MHL_TELEMETRY=com.test.queue: package sha256 does not match the lock"; !strings.Contains(errw.String(), want) {
		t.Fatalf("got %q, want %q", errw.String(), want)
	}
}
