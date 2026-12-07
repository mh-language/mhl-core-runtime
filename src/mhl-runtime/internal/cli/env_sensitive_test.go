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

// env's arguments bind by its documented signature, env(name, default?,
// sensitive?): name and default by position or by name, as v3.0.0 accepted
// them (it read every argument by position, whatever its name).
func TestEnvBindsArgumentsBySignature(t *testing.T) {
	t.Setenv("MHL_ENV_SET", "set-value")
	for src, want := range map[string]string{
		`env("MHL_ENV_UNSET_9f", default: "fb-named")`:            "got:fb-named",
		`env("MHL_ENV_UNSET_9f", "fb-positional")`:                "got:fb-positional",
		`env(name: "MHL_ENV_SET")`:                                "got:set-value",
		`env(name: "MHL_ENV_UNSET_9f", default: "fb-both")`:       "got:fb-both",
		`env(default: "fb-first", name: "MHL_ENV_UNSET_9f")`:      "got:fb-first",
		`env("MHL_ENV_SET", default: "unused", sensitive: false)`: "got:set-value",
	} {
		chdirTemp(t)
		prog := "workflow W {\n    step S {\n        log(\"got:\" + " + src + ")\n    }\n}\n"
		if err := os.WriteFile("w.mh", []byte(prog), 0o644); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if err := cli.Run([]string{"run", "w.mh"}, &buf); err != nil {
			t.Errorf("%s: %v\n%s", src, err, buf.String())
			continue
		}
		if !strings.Contains(buf.String(), want) {
			t.Errorf("%s: output = %s, want %q", src, buf.String(), want)
		}
	}
}

func TestEnvSensitiveRejectsBadArguments(t *testing.T) {
	for src, want := range map[string]string{
		`env("HOME", sensitive: "yes")`:                 "sensitive must be a bool",
		`env("HOME", secret: true)`:                     `unknown argument "secret"`,
		`env("HOME", "a", default: "b")`:                "default is given twice",
		`env("HOME", name: "PATH")`:                     "name is given twice",
		`env(default: "x")`:                             "requires the variable name",
		`env("HOME", sensitive: true, sensitive: true)`: "sensitive is given twice",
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

const envBlankFile = `
workflow Blank {
    var msg = ""

    step A {
        var v = env("MHL_BLANK_SENS", sensitive: true)
        msg = "hello world"
        log("value size: ${v.size()}")
    }

    step B {
        log("msg = ${msg}")
        fail("stop here")
    }
}
`

// A blank value marked sensitive is a misconfiguration, not a secret: it is
// returned to the program but never registered, so later output, the error
// and checkpointed state keep their spaces, and a --resume sees them intact.
func TestEnvSensitiveBlankValueIsNotMasked(t *testing.T) {
	dir := chdirTemp(t)
	t.Setenv("MHL_BLANK_SENS", " ")
	if err := os.WriteFile("w.mh", []byte(envBlankFile), 0o644); err != nil {
		t.Fatal(err)
	}

	var first bytes.Buffer
	err := cli.Run([]string{"run", "w.mh"}, &first)
	if err == nil {
		t.Fatalf("expected the run to fail at step B:\n%s", first.String())
	}
	all := first.String() + err.Error()
	if strings.Contains(all, "[REDACTED]") {
		t.Fatalf("a blank sensitive value was masked:\n%s", all)
	}
	for _, want := range []string{"value size: 1", "msg = hello world", `step "B" failed`} {
		if !strings.Contains(all, want) {
			t.Fatalf("output = %s, want %q", all, want)
		}
	}

	var data []byte
	_ = filepath.WalkDir(filepath.Join(dir, ".mhl", "state"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, "Blank.json") {
			b, _ := os.ReadFile(p)
			data = append(data, b...)
		}
		return nil
	})
	if !strings.Contains(string(data), `"hello world"`) {
		t.Fatalf("checkpoint did not keep the variable intact:\n%s", data)
	}

	var second bytes.Buffer
	_ = cli.Run([]string{"run", "w.mh", "--resume"}, &second)
	if !strings.Contains(second.String(), "msg = hello world") {
		t.Fatalf("resumed step did not see the variable intact:\n%s", second.String())
	}
}

// env("NAME") as a credential reference (here an agent's args) fails closed
// on a blank value as on an unset one, with an error that names the
// variable and is not masked at every space.
func TestCredentialReferenceBlankFailsClosed(t *testing.T) {
	chdirTemp(t)
	t.Setenv("MHL_BLANK_CRED", " ")
	prog := `
agent Echo {
    command: "sh"
    args: ["-c", "echo \"a b c\"", env("MHL_BLANK_CRED")]
}

workflow W {
    step S {
        log("reply: " + Echo.run(prompt: "two words"))
    }
}
`
	if err := os.WriteFile("w.mh", []byte(prog), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	err := cli.Run([]string{"run", "w.mh"}, &buf)
	if err == nil {
		t.Fatalf("expected a blank credential to fail closed:\n%s", buf.String())
	}
	all := buf.String() + err.Error()
	if !strings.Contains(all, `environment variable "MHL_BLANK_CRED" is blank`) {
		t.Fatalf("err = %v, output = %s; want the blank-credential error", err, buf.String())
	}
	if strings.Contains(all, "[REDACTED]") {
		t.Fatalf("a blank credential was masked:\n%s", all)
	}
}

// env("NAME", sensitive: false) in a declaration property (here an agent's
// args; an extension property works the same) is still required, but its
// value is not masked: a url stays readable in the reply and in any later
// output that contains it. Without the argument it is masked.
func TestCredentialReferenceSensitiveFalseStaysReadable(t *testing.T) {
	chdirTemp(t)
	t.Setenv("MHL_ARGS_PLAIN_URL", "http://127.0.0.1:18797/plain")
	t.Setenv("MHL_ARGS_MASKED_URL", "http://127.0.0.1:18797/masked")
	prog := func(ref string) string {
		return `
agent Echo {
    command: "sh"
    args: ["-c", "echo \"url=$0\"", ` + ref + `]
}

workflow W {
    step S {
        log("reply: " + Echo.run(prompt: "p"))
        log("calling " + env("` + strings.Split(ref, `"`)[1] + `", "") + " again")
    }
}
`
	}
	run := func(src string) (string, error) {
		if err := os.WriteFile("w.mh", []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		err := cli.Run([]string{"run", "w.mh"}, &buf)
		return buf.String(), err
	}

	out, err := run(prog(`env("MHL_ARGS_PLAIN_URL", sensitive: false)`))
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	for _, want := range []string{"reply: url=http://127.0.0.1:18797/plain", "calling http://127.0.0.1:18797/plain again"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output is missing %q:\n%s", want, out)
		}
	}

	out, err = run(prog(`env("MHL_ARGS_MASKED_URL")`))
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if strings.Contains(out, "18797/masked") || !strings.Contains(out, "reply: url=[REDACTED]") {
		t.Fatalf("env() without sensitive: false was not masked:\n%s", out)
	}

	out, err = run(prog(`env("MHL_ARGS_UNSET_URL", sensitive: false)`))
	if err == nil || !strings.Contains(out+err.Error(), `environment variable "MHL_ARGS_UNSET_URL" is missing or empty`) {
		t.Fatalf("err = %v, output = %s; want it to fail closed", err, out)
	}
}
