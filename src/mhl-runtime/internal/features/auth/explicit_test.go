package auth

import (
	"strconv"
	"strings"
	"testing"
)

// These tests exercise process-wide registration with tiny secrets. Restore
// the registry so unrelated tests do not inherit intentionally broad masks.
func isolatedRegistry(t *testing.T) {
	t.Helper()
	secrets.Lock()
	oldValues := secrets.values
	secrets.values = nil
	secrets.Unlock()
	refs.Lock()
	oldRefs := refs.byValue
	refs.byValue = map[string]string{}
	refs.Unlock()
	t.Cleanup(func() {
		secrets.Lock()
		secrets.values = oldValues
		secrets.Unlock()
		refs.Lock()
		refs.byValue = oldRefs
		refs.Unlock()
	})
}

func TestExplicitCredentialsPreserveExactValues(t *testing.T) {
	for _, value := range []string{"x9!", "12345678", "true", "  padded-secret  ", " a "} {
		t.Run(value, func(t *testing.T) {
			isolatedRegistry(t)
			t.Setenv("MHL_EXPLICIT", value)
			got, err := Resolve(`env("MHL_EXPLICIT")`)
			if err != nil || got != value {
				t.Fatalf("Resolve did not preserve value: %v", err)
			}
			if Redact(value) != "[REDACTED]" {
				t.Fatal("explicit value was not fully masked")
			}
			if ref, ok := RefFor(value); !ok || ref != `env("MHL_EXPLICIT")` {
				t.Fatal("exact credential reference lost")
			}
		})
	}
}

// A blank credential is a misconfiguration, not a secret: Resolve fails
// closed as for an unset one, and nothing is registered, so the error that
// names the variable is not itself masked at every space.
func TestBlankCredentialFailsClosedUnregistered(t *testing.T) {
	for _, value := range []string{" ", "   ", "\t", "\n", " \t\n "} {
		t.Run(strconv.Quote(value), func(t *testing.T) {
			isolatedRegistry(t)
			t.Setenv("MHL_BLANK", value)
			_, err := Resolve(`env("MHL_BLANK")`)
			if err == nil || !strings.Contains(err.Error(), `"MHL_BLANK" is blank`) {
				t.Fatalf("want blank-credential error, got %v", err)
			}
			if got := Redact("a b\tc\nd"); got != "a b\tc\nd" {
				t.Fatalf("blank value was registered: Redact = %q", got)
			}
			if _, ok := RefFor(value); ok {
				t.Fatal("blank value recorded as a reference")
			}
		})
	}
}

// RememberRef is also reached by env(name, sensitive: true), which never
// fails: a blank value is returned to the program but not registered.
func TestRememberRefSkipsBlank(t *testing.T) {
	isolatedRegistry(t)
	for _, value := range []string{"", " ", "\t\n"} {
		RememberRef(value, `env("SENSITIVE")`)
		if _, ok := RefFor(value); ok {
			t.Fatalf("blank %q recorded as a reference", value)
		}
	}
	if got := Redact("value size: 1"); got != "value size: 1" {
		t.Fatalf("blank value was registered: Redact = %q", got)
	}
	if MaxLen() != 0 {
		t.Fatalf("MaxLen = %d, want 0 (nothing registered)", MaxLen())
	}
}

func TestCredentialReferenceCollisionFailsClosed(t *testing.T) {
	isolatedRegistry(t)
	const value = "shared-credential-material"
	RememberRef(value, `env("FIRST")`)
	RememberRef(value, `env("SECOND")`)
	RememberRef(value, `env("FIRST")`) // ambiguity must remain sticky
	ref, ok := RefFor(value)
	if !ok {
		t.Fatal("ambiguous credential must retain a fail-closed checkpoint marker")
	}
	if _, err := Resolve(ref); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("want explicit ambiguity error, got %v", err)
	}
	if Redact(value) != "[REDACTED]" {
		t.Fatal("ambiguous secret was exposed")
	}
}

func TestInferredReferenceKeepsFalsePositiveGuard(t *testing.T) {
	isolatedRegistry(t)
	for _, value := range []string{"x9!", "12345678", "true", "false", "none", " "} {
		RememberInferredRef(value, `env("INFERRED_TOKEN")`)
		if Redact(value) != value {
			t.Fatal("heuristic registered ordinary value")
		}
		if _, ok := RefFor(value); ok {
			t.Fatal("heuristic recorded ordinary reference")
		}
	}
	value := "  inferred-secret-material  "
	RememberInferredRef(value, `env("INFERRED_TOKEN")`)
	if ref, ok := RefFor(value); !ok || ref != `env("INFERRED_TOKEN")` {
		t.Fatal("inferred reference lost whitespace")
	}
}

func TestRedactionDoesNotRewriteInsertedMask(t *testing.T) {
	isolatedRegistry(t)
	RememberRef("long-secret", `env("LONG")`)
	RememberRef("E", `env("SHORT")`)
	if Redact("long-secret E") != "[REDACTED] [REDACTED]" {
		t.Fatal("inserted mask was rewritten")
	}
}

// ResolvePlain (env("KEY", sensitive: false)) fails closed like Resolve but
// does not declare the value a secret: a url stays readable, while a name
// that looks like a credential is still masked, as any env() read is.
func TestResolvePlainFailsClosedWithoutMasking(t *testing.T) {
	isolatedRegistry(t)
	t.Setenv("MHL_PLAIN_URL", "http://127.0.0.1:18793/")
	t.Setenv("MHL_PLAIN_TIMEOUT", "2s")
	t.Setenv("MHL_PLAIN_API_TOKEN", "tok-plain-4c2e")
	t.Setenv("MHL_PLAIN_BLANK", "  ")

	for _, key := range []string{"MHL_PLAIN_URL", "MHL_PLAIN_TIMEOUT"} {
		value, err := ResolvePlain(`env("` + key + `")`)
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		if got := Redact("calling " + value); got != "calling "+value {
			t.Fatalf("%s was masked: %q", key, got)
		}
	}
	if _, err := ResolvePlain(`env("MHL_PLAIN_API_TOKEN")`); err != nil {
		t.Fatal(err)
	}
	if got := Redact("tok-plain-4c2e"); got == "tok-plain-4c2e" {
		t.Fatal("a credential-shaped name was not masked")
	}
	for _, key := range []string{"MHL_PLAIN_UNSET", "MHL_PLAIN_BLANK"} {
		if _, err := ResolvePlain(`env("` + key + `")`); err == nil {
			t.Fatalf("%s: expected it to fail closed", key)
		}
	}
}
