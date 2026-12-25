package lint_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/extension"
	"github.com/mh-language/mhl-core-runtime/internal/lang/lint"
)

func TestExtensionClientLint(t *testing.T) {
	lint.SetExtensionSpecs(func(path, kind, provider string) (extension.DeclarationSpec, bool) {
		return extension.DeclarationSpec{Kind: kind, Properties: []extension.PropertySpec{
			{Name: "host", Type: "string"}, {Name: "mode", Type: "string", Values: []string{"fast", "safe"}},
		}}, kind == "wire" || kind == extension.ModelKind
	})
	t.Cleanup(func() { lint.SetExtensionSpecs(nil) })

	step := func(body string) string {
		return "extension wire Wire {}\nworkflow W {\n input target: string\n var out = null\n step S {\n" + body + "\n }\n}\n"
	}
	cases := []struct {
		name, src, want string
		line            int
		warning         bool
	}{
		{name: "client", src: step("  var c = Wire with { host: target, mode: \"fast\" }\n  self.out = c.show()")},
		{name: "unknown property", src: step("  var c = Wire with { hots: target }"), want: `unknown property "hots"`, line: 6},
		{name: "outside the set", src: step("  var c = Wire with { mode: \"slow\" }"), want: `mode "slow" is not supported`, line: 6},
		{name: "stored in self", src: step("  var c = Wire with { host: target }\n  self.out = c"), want: `cannot assign to "out"`, line: 7},
		{name: "stored bare", src: step("  out = Wire with { host: target }"), want: `cannot assign to "out"`, line: 6},
		{name: "reassigned local", src: step("  var c = Wire with { host: target }\n  c = Wire with { host: \"b\" }")},
		{name: "plain object with", src: step("  var o = {a: 1}\n  self.out = o with { b: 2 }")},
		{name: "returned by a tool", src: "extension wire Wire {}\ntool T {\n make(): any -> Wire with { host: \"a\" }\n}\n", want: "T.make cannot return", line: 3},
		{name: "caller's variable", src: "extension wire Wire {\n host: server.host\n}\n", want: `property "host" reads "server" from the scope of whoever calls Wire`, line: 2, warning: true},
		{name: "caller's variable, optional", src: "extension wire Wire {\n host: server?.host ?? \"\"\n}\n", want: `reads "server"`, line: 2, warning: true},
		{name: "caller's variable, method", src: "extension wire Wire {\n host: server.get(\"host\")\n}\n", want: `reads "server"`, line: 2, warning: true},
		{name: "caller's variable, interpolated", src: "extension wire Wire {\n host: \"${server}.example\"\n}\n", want: `reads "server"`, line: 2, warning: true},
		{name: "caller's pipeline state", src: "extension wire Wire {\n host: self.server\n}\n", want: `reads "self"`, line: 2, warning: true},
		{name: "several names", src: "extension wire Wire {\n host: a + b + a\n}\n", want: `reads "a", "b" from`, line: 2, warning: true},
		{name: "self-contained", src: "tool Net { host(): string -> \"h\" }\nextension wire Wire {\n host: Net.host() + env(\"X\", \"y\") + [\"a\"].map((n) -> n).join(\"\")\n}\n"},
		{name: "model engine", src: "extension model Wire {\n host: server\n}\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			main := filepath.Join(t.TempDir(), "main.mh")
			write(t, main, tc.src)
			findings := lint.File(main)
			if tc.want == "" {
				if len(findings) != 0 {
					t.Fatalf("expected no findings, got %+v", findings)
				}
				return
			}
			if len(findings) != 1 || !strings.Contains(findings[0].Message, tc.want) || findings[0].Line != tc.line ||
				(findings[0].Severity == lint.SeverityWarning) != tc.warning {
				t.Fatalf("want one finding %q on line %d (warning %v), got %+v", tc.want, tc.line, tc.warning, findings)
			}
		})
	}
}
