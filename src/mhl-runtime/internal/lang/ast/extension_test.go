package ast_test

import (
	"reflect"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
	"github.com/mh-language/mhl-core-runtime/internal/lang/parser"
)

func credRefsOf(t *testing.T, exprSrc string) []string {
	t.Helper()
	e, err := parser.ParseExpr(exprSrc)
	if err != nil {
		t.Fatalf("ParseExpr(%q): %v", exprSrc, err)
	}
	return ast.CredentialRefs(e)
}

func TestCredentialRefs(t *testing.T) {
	cases := []struct {
		src  string
		want []string
	}{
		{`"plain string"`, nil},
		{`env("TOKEN")`, []string{`env("TOKEN")`}},
		{`"Bearer " + env("GITHUB_TOKEN")`, []string{`env("GITHUB_TOKEN")`}},
		{`{ "Authorization": "Bearer " + env("A2A_TOKEN"), "X-Trace": "on" }`, []string{`env("A2A_TOKEN")`}},
		{`["--token", env("K1"), "--other", env("K2")]`, []string{`env("K1")`, `env("K2")`}},
		{`env("DUP") + "/" + env("DUP")`, []string{`env("DUP")`}},
		{`vault("db/password")`, []string{`vault("db/password")`}},
		{`(env("NESTED"))`, []string{`env("NESTED")`}},
		// MHL-Melhorias.md #1 follow-up: a reference reachable only through
		// one branch of if/match is still a real reference — hiding
		// env("TOKEN") behind `if (cond) env("TOKEN") else "x"` used to
		// silently skip both the fail-closed check and redaction.
		{`if (true) env("IF_THEN") else "x"`, []string{`env("IF_THEN")`}},
		{`if (true) "x" else env("IF_ELSE")`, []string{`env("IF_ELSE")`}},
		{`if (env("IF_COND") == "1") "x" else "y"`, []string{`env("IF_COND")`}},
		{`match status { Status.A -> env("MATCH_ARM") _ -> "x" }`, []string{`env("MATCH_ARM")`}},
		{`match env("MATCH_SUBJECT") { _ -> "x" }`, []string{`env("MATCH_SUBJECT")`}},
		// The 2-argument form, env(name, default), is the declarative way
		// to opt a reference *out* of credential treatment on purpose — it
		// must stay invisible to this scan regardless of where it appears.
		{`env("WITH_DEFAULT", "fallback")`, nil},
		{`if (true) env("WITH_DEFAULT", "fallback") else "x"`, nil},
		// A `with { ... }` override field is just as reachable as an object
		// literal's own field — the same "any branch counts" reasoning as
		// if/match above.
		{`{ url: "x" } with { token: env("WITH_TOKEN") }`, []string{`env("WITH_TOKEN")`}},
		// env's arguments bind by its signature (EnvCallArgs): a default
		// given by name opts out like a positional one, the name may be
		// named too, and sensitive: changes only masking — the call is still
		// a required credential (TestCredentialReferencesMasked).
		{`env("WITH_DEFAULT", default: "fallback")`, nil},
		{`env(name: "NAMED")`, []string{`env("NAMED")`}},
		{`env(name: "NAMED", default: "x")`, nil},
		{`env("SENS", sensitive: true)`, []string{`env("SENS")`}},
		{`env("SENS", "fallback", sensitive: true)`, nil},
		{`env("BAD", secret: true)`, nil},
	}
	for _, c := range cases {
		got := credRefsOf(t, c.src)
		if len(got) == 0 && len(c.want) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("CredentialRefs(%q) = %#v, want %#v", c.src, got, c.want)
		}
	}
}

// Masked is false only for env() with the literal `sensitive: false` at every
// place it names the variable: the reference is still required.
func TestCredentialReferencesMasked(t *testing.T) {
	cases := []struct {
		src  string
		want []ast.CredentialRef
	}{
		{`env("URL")`, []ast.CredentialRef{{Ref: `env("URL")`, Masked: true}}},
		{`env("URL", sensitive: false)`, []ast.CredentialRef{{Ref: `env("URL")`, Masked: false}}},
		{`env(name: "URL", sensitive: false)`, []ast.CredentialRef{{Ref: `env("URL")`, Masked: false}}},
		{`env("URL", sensitive: true)`, []ast.CredentialRef{{Ref: `env("URL")`, Masked: true}}},
		{`env("URL", sensitive: flag)`, []ast.CredentialRef{{Ref: `env("URL")`, Masked: true}}},
		{`env("URL", sensitive: false) + env("URL")`, []ast.CredentialRef{{Ref: `env("URL")`, Masked: true}}},
		{`env("URL", sensitive: false) + "/" + env("TOKEN")`, []ast.CredentialRef{{Ref: `env("URL")`, Masked: false}, {Ref: `env("TOKEN")`, Masked: true}}},
		{`env("URL", default: "", sensitive: false)`, nil},
		{`vault("db/password")`, []ast.CredentialRef{{Ref: `vault("db/password")`, Masked: true}}},
	}
	for _, c := range cases {
		e, err := parser.ParseExpr(c.src)
		if err != nil {
			t.Fatalf("ParseExpr(%q): %v", c.src, err)
		}
		got := ast.CredentialReferences(e)
		if len(got) == 0 && len(c.want) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("CredentialReferences(%q) = %+v, want %+v", c.src, got, c.want)
		}
	}
}
