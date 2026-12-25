package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/cli"
	"github.com/mh-language/mhl-core-runtime/internal/extension"
)

// fakeWire is an in-process extension whose show() answers with the
// properties and arguments it received.
type fakeWire struct{}

func (fakeWire) ID() string      { return "test.wire" }
func (fakeWire) Version() string { return "0.0.1" }
func (fakeWire) Declarations() []extension.DeclarationSpec {
	return []extension.DeclarationSpec{{Kind: "wire", Properties: []extension.PropertySpec{
		{Name: "host", Type: "string"},
		{Name: "mode", Type: "string", Values: []string{"fast", "safe"}},
		{Name: "timeout", Type: "duration"},
		{Name: "token", Type: "string", Sensitive: true},
	}}}
}
func (fakeWire) Validate(extension.Declaration) []extension.Diagnostic { return nil }
func (fakeWire) Bind(extension.Declaration, extension.HostContext) (extension.Instance, error) {
	return fakeWireInstance{}, nil
}

type fakeWireInstance struct{}

func (fakeWireInstance) Methods() []extension.MethodSpec { return nil }
func (fakeWireInstance) Call(_ context.Context, req extension.CallRequest) (extension.Value, error) {
	var parts []string
	for _, p := range req.Declaration.Props {
		parts = append(parts, fmt.Sprintf("%s=%v", p.Name, p.Value))
	}
	for k, v := range req.NamedArgs {
		parts = append(parts, fmt.Sprintf("arg.%s=%v", k, v))
	}
	sort.Strings(parts)
	return strings.Join(parts, " "), nil
}

func init() { extension.RegisterBuiltin(fakeWire{}) }

// runWire runs a workflow with the given step body, after decls.
func runWire(t *testing.T, decls, body string) (string, error) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "main.mh")
	src := decls + `
workflow W {
    input target: string = "input-host"
    var out = null
    output: {out}
    step S {
` + body + `
    }
}
`
	if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	err := cli.Run([]string{"run", file, "--state-dir", t.TempDir(), "--format", "json"}, &buf)
	var res struct {
		Vars struct{ Out any }
		Log  string
	}
	if jerr := json.Unmarshal(buf.Bytes(), &res); jerr != nil {
		t.Fatalf("not JSON: %v\n%s", jerr, buf.String())
	}
	if err != nil {
		return "", err
	}
	return fmt.Sprint(res.Vars.Out), nil
}

func TestExtensionClient(t *testing.T) {
	const wire = `extension wire Wire { host: "default" mode: "safe" }`
	cases := []struct{ name, decls, body, want string }{
		{"sets and keeps properties", wire,
			`var c = Wire with { host: target, timeout: 5s }
			 self.out = c.show()`, "host=input-host mode=safe timeout=5s"},
		{"declaration is unchanged", wire,
			`var c = Wire with { host: "other" }
			 self.out = Wire.show()`, "host=default mode=safe"},
		{"properties are read where with is written", wire,
			`var h = "before"
			 var c = Wire with { host: h }
			 h = "after"
			 self.out = c.show()`, "host=before mode=safe"},
		{"two clients", wire,
			`self.out = [Wire with { host: "a" }, Wire with { host: "b" }].map((c) -> c.show()).join("|")`, "host=a mode=safe|host=b mode=safe"},
		{"chained and derived", wire,
			`var c = Wire with { host: "a" } with { mode: "fast" }
			 var d = c with { host: "b" }
			 self.out = c.show() + "|" + d.show()`, "host=a mode=fast|host=b mode=fast"},
		{"in parentheses, named arguments", wire,
			`self.out = (Wire with { host: "a" }).show(limit: 3)`, "arg.limit=3 host=a mode=safe"},
		{"passed to a tool method", wire + `
			tool Ask { it(c: any): string -> c.show() }`,
			`self.out = Ask.it(Wire with { host: "a" })`, "host=a mode=safe"},
		{"an overridden credential is not required", `extension wire Wire { token: env("MHL_WIRE_UNSET") }`,
			`self.out = (Wire with { token: "" }).show()`, "token="},
		{"a client may take the declaration's name", wire,
			`var Wire = Wire with { host: "a" }
			 self.out = Wire.show()`, "host=a mode=safe"},
		{"never shows its properties", wire,
			`var c = Wire with { token: "hunter2-secret" }
			 self.out = "${c} " + type_of(c)`, "<extension wire Wire> extension"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := runWire(t, tc.decls, tc.body)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestExtensionClientErrors(t *testing.T) {
	const wire = `extension wire Wire { host: "default" }
tool Make { client(): any -> Wire with { host: "a" } }
`
	const escapes = "can't leave the scope"
	cases := []struct{ name, body, want string }{
		{"unknown property", `var c = Wire with { hots: "a" }`, `unknown property "hots"`},
		{"value outside the set", `var m = "slow"
			var c = Wire with { mode: m }`, `mode "slow" is not supported`},
		{"required credential", `var c = Wire with { token: env("MHL_WIRE_UNSET") }`, "MHL_WIRE_UNSET"},
		{"pipeline var", `self.out = Wire with { host: "a" }`, escapes},
		{"pipeline var, bare", `out = Wire with { host: "a" }`, escapes},
		{"inside an array", `self.out = [Wire with { host: "a" }]`, escapes},
		{"field of an object", `var o = {}
			o.c = Wire with { host: "a" }`, escapes},
		{"ref", `var r = ref { c: Wire with { host: "a" } }`, escapes},
		{"tool return", `var c = Make.client()`, escapes},
		{"json", `var s = json.stringify(Wire with { host: "a" })`, escapes},
		{"extension argument", `var s = Wire.show(Wire with { host: "a" })`, escapes},
		{"break", `break Wire with { host: "a" }`, escapes},
		{"pause", `pause(Wire with { host: "a" })`, escapes},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runWire(t, wire, tc.body)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}
