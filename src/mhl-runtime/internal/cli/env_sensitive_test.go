package cli_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/cli"
)

const envSensitiveFile = `
workflow Sensitive {
    var senha = env("MHL_SENS_SENHA", sensitive: true)
    var curto = env("MHL_SENS_CURTO", sensitive: true)
    var aberto = env("MHL_SENS_ABERTO")

    step One {
        log("one: " + senha + " " + curto + " " + aberto)
    }

    step Two {
        if (senha == "senha-sens-7a1") {
            log("senha-ok")
        } else {
            log("senha-bad")
        }
        fail("stop before done")
    }
}
`

// env(name, sensitive: true) masks the value whatever the variable's name
// and length, keeps it out of the checkpoint (which stores the reference),
// and a fresh-process --resume re-reads it. A plain env() of a name that
// does not look like a credential stays visible.
func TestEnvSensitiveMasksAnyNameAndLength(t *testing.T) {
	dir := chdirTemp(t)
	t.Setenv("MHL_SENS_SENHA", "senha-sens-7a1")
	t.Setenv("MHL_SENS_CURTO", "q9z")
	t.Setenv("MHL_SENS_ABERTO", "aberto-visivel-1")
	if err := os.WriteFile("w.mh", []byte(envSensitiveFile), 0o644); err != nil {
		t.Fatal(err)
	}

	var first bytes.Buffer
	if err := cli.Run([]string{"run", "w.mh"}, &first); err == nil {
		t.Fatalf("expected the run to fail at step Two:\n%s", first.String())
	}
	out := first.String()
	if strings.Contains(out, "senha-sens-7a1") || strings.Contains(out, "q9z") {
		t.Fatalf("a sensitive value reached the output:\n%s", out)
	}
	if !strings.Contains(out, "one: [REDACTED] [REDACTED] aberto-visivel-1") {
		t.Fatalf("output = %s, want both sensitive values masked and the plain one visible", out)
	}

	var data []byte
	_ = filepath.WalkDir(filepath.Join(dir, ".mhl", "state"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, "Sensitive.json") {
			b, _ := os.ReadFile(p)
			data = append(data, b...)
		}
		return nil
	})
	if len(data) == 0 {
		t.Fatal("no checkpoint written")
	}
	if strings.Contains(string(data), "senha-sens-7a1") || strings.Contains(string(data), `"q9z"`) {
		t.Fatalf("checkpoint holds a sensitive value:\n%s", data)
	}
	if !strings.Contains(string(data), "MHL_SENS_SENHA") {
		t.Fatalf("checkpoint did not store the reference:\n%s", data)
	}

	var second bytes.Buffer
	if err := cli.Run([]string{"run", "w.mh", "--resume"}, &second); err == nil {
		t.Fatalf("expected the resumed run to fail at step Two again:\n%s", second.String())
	}
	if !strings.Contains(second.String(), "senha-ok") {
		t.Fatalf("resumed step did not see the re-read value:\n%s", second.String())
	}
}

func TestEnvSensitiveRejectsBadArguments(t *testing.T) {
	for src, want := range map[string]string{
		`env("HOME", sensitive: "yes")`: "sensitive must be a bool",
		`env("HOME", secret: true)`:     `unknown argument "secret"`,
	} {
		chdirTemp(t)
		prog := "workflow W {\n    step S {\n        log(" + src + ")\n    }\n}\n"
		if err := os.WriteFile("w.mh", []byte(prog), 0o644); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		err := cli.Run([]string{"run", "w.mh"}, &buf)
		if err == nil || !strings.Contains(err.Error()+buf.String(), want) {
			t.Errorf("%s: err = %v, output = %s; want %q", src, err, buf.String(), want)
		}
	}
}
