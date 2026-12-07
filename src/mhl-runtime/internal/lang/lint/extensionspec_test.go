package lint_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/extension"
	"github.com/mh-language/mhl-core-runtime/internal/lang/lint"
)

// TestCheckExtensionValuesComeFromTheSpec proves the `in [...]` rule is the
// serving extension's data: a kind lint has never heard of gets the same check
// once the installed resolver returns a spec declaring Values.
func TestCheckExtensionValuesComeFromTheSpec(t *testing.T) {
	lint.SetExtensionSpecs(func(path, kind, provider string) (extension.DeclarationSpec, bool) {
		if kind != "queue" {
			return extension.DeclarationSpec{}, false
		}
		return extension.DeclarationSpec{Kind: "queue", Properties: []extension.PropertySpec{
			{Name: "mode", Type: "string", Values: []string{"fifo", "lifo"}},
		}}, true
	})
	t.Cleanup(func() { lint.SetExtensionSpecs(nil) })

	cases := []struct {
		name, value, want string
	}{
		{"allowed", `"fifo"`, ""},
		{"outside the set", `"random"`, `queue "Jobs" mode "random" is not supported — use "fifo" or "lifo"`},
		{"literal of another type", `3`, `queue "Jobs" mode must be a string`},
		{"expression is left to the runtime", `env("MODE")`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			main := filepath.Join(t.TempDir(), "main.mh")
			write(t, main, "extension queue Jobs {\n    mode: "+tc.value+"\n}\n")
			findings := lint.File(main)
			if tc.want == "" {
				if len(findings) != 0 {
					t.Fatalf("expected no findings, got %+v", findings)
				}
				return
			}
			if len(findings) != 1 || findings[0].Message != tc.want {
				t.Fatalf("expected one finding %q, got %+v", tc.want, findings)
			}
			if findings[0].Line != 2 {
				t.Errorf("finding should point at the property (line 2), got line %d", findings[0].Line)
			}
		})
	}
}

// TestCheckExtensionUnknownProperty: a property the serving extension's spec
// does not declare is an error at the property, whether its value is a
// literal or an expression; the extension would never read it.
func TestCheckExtensionUnknownProperty(t *testing.T) {
	lint.SetExtensionSpecs(func(path, kind, provider string) (extension.DeclarationSpec, bool) {
		return extension.DeclarationSpec{Kind: "a2a", Properties: []extension.PropertySpec{
			{Name: "url", Type: "string"}, {Name: "poll_timeout", Type: "duration"},
		}}, kind == "a2a"
	})
	t.Cleanup(func() { lint.SetExtensionSpecs(nil) })

	main := filepath.Join(t.TempDir(), "main.mh")
	write(t, main, "extension a2a Raven {\n    url: env(\"RAVEN_URL\", sensitive: false)\n    poll_timout: 5s\n    timeout: env(\"T\")\n}\n")
	findings := lint.File(main)
	want := []string{
		`a2a "Raven": unknown property "poll_timout" — the a2a extension declares only url, poll_timeout`,
		`a2a "Raven": unknown property "timeout" — the a2a extension declares only url, poll_timeout`,
	}
	if len(findings) != len(want) {
		t.Fatalf("expected %d findings, got %+v", len(want), findings)
	}
	for i, f := range findings {
		if f.Message != want[i] || f.Line != 3+i || f.Severity == lint.SeverityWarning {
			t.Errorf("finding %d = %+v, want the error %q at line %d", i, f, want[i], 3+i)
		}
	}
}

// TestCheckExtensionUnknownKindIsSkipped: with no spec for the kind, lint has
// no rule to apply (the runtime reports the unknown kind).
func TestCheckExtensionUnknownKindIsSkipped(t *testing.T) {
	main := filepath.Join(t.TempDir(), "main.mh")
	write(t, main, "extension nosuchkind X {\n    protocol: \"1999-01-01\"\n}\n")
	if findings := lint.File(main); len(findings) != 0 {
		t.Fatalf("expected no findings, got %+v", findings)
	}
}

// TestCheckExtensibleRuleClauses covers an extension manifest's `in [...]` and
// `sensitive [...]` clauses: each must fit the property's type.
func TestCheckExtensibleRuleClauses(t *testing.T) {
	cases := []struct {
		name, props, want string
	}{
		{"valid clauses", `
        protocol: string in ["auto", "2026-07-28"]
        password: string sensitive
        headers: object sensitive ["Authorization", "Cookie"]
        sensitive: string`, ""},
		{"values on a non-string", `
        retries: number in ["1", "2"]`, `property "retries" is number; "in [...]" lists allowed values of a string property`},
		{"empty values", `
        mode: string in []`, `property "mode" has an empty "in []"`},
		{"keys on a non-object", `
        token: string sensitive ["x"]`, `property "token" is string; "sensitive [keys]" names entries of an object property`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			main := filepath.Join(t.TempDir(), "extension.mh")
			write(t, main, `extensible demo {
    manifest: { id: "x.demo", version: "1.0.0", api_version: "1", executable: "bin/demo" }
    properties: {`+tc.props+`
    }
}
`)
			findings := lint.File(main)
			if tc.want == "" {
				if len(findings) != 0 {
					t.Fatalf("expected no findings, got %+v", findings)
				}
				return
			}
			if len(findings) != 1 || !strings.Contains(findings[0].Message, tc.want) {
				t.Fatalf("expected one finding containing %q, got %+v", tc.want, findings)
			}
		})
	}
}
