package extension

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func rulesSpec() DeclarationSpec {
	return DeclarationSpec{Kind: "svc", Properties: []PropertySpec{
		{Name: "mode", Type: "string", Values: []string{"a", "b", "c"}},
		{Name: "password", Type: "string", Sensitive: true},
		{Name: "headers", Type: "object", SensitiveKeys: []string{"Authorization"}},
		{Name: "url", Type: "string"},
	}}
}

func TestCheckValues(t *testing.T) {
	tests := []struct {
		name  string
		props []Property
		want  string
	}{
		{"absent property", nil, ""},
		{"allowed value", []Property{{Name: "mode", Value: "b"}}, ""},
		{"undeclared property is not checked", []Property{{Name: "other", Value: "zzz"}}, ""},
		{"property without values is not checked", []Property{{Name: "url", Value: "anything"}}, ""},
		{"value outside the set", []Property{{Name: "mode", Value: "z"}}, `svc "S" mode "z" is not supported — use "a", "b", or "c"`},
		{"non-string value", []Property{{Name: "mode", Value: 3.0}}, `svc "S" mode must be a string`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckValues(rulesSpec(), Declaration{Kind: "svc", Name: "S", Props: tt.props})
			if tt.want == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || err.Error() != tt.want {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestCheckDeclared(t *testing.T) {
	ok := Declaration{Kind: "svc", Name: "S", Props: []Property{{Name: "mode", Value: "a"}, {Name: "url", Value: "u"}}}
	if err := CheckDeclared(rulesSpec(), ok); err != nil {
		t.Fatalf("declared properties: %v", err)
	}
	typo := Declaration{Kind: "svc", Name: "S", Props: []Property{{Name: "url", Value: "u"}, {Name: "mdoe", Value: "a"}}}
	want := `svc "S": unknown property "mdoe" — the svc extension declares only mode, password, headers, url`
	if err := CheckDeclared(rulesSpec(), typo); err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	none := DeclarationSpec{Kind: "svc"}
	want = `svc "S": unknown property "url" — the svc extension declares no properties`
	if err := CheckDeclared(none, ok); err == nil || !strings.Contains(err.Error(), "declares no properties") {
		t.Fatalf("err = %v, want %q", err, want)
	}
}

func TestValuesMessageListsEveryCount(t *testing.T) {
	for n, want := range map[int]string{
		1: `use "v0"`,
		2: `use "v0" or "v1"`,
		3: `use "v0", "v1", or "v2"`,
	} {
		values := make([]string, n)
		for i := range values {
			values[i] = "v" + string(rune('0'+i))
		}
		if got := ValuesMessage("k", "N", "p", "x", values); !strings.HasSuffix(got, want) {
			t.Errorf("%d values: %q does not end with %q", n, got, want)
		}
	}
}

func TestSensitiveValues(t *testing.T) {
	decl := Declaration{Kind: "svc", Name: "S", Props: []Property{
		{Name: "password", Value: "hunter2-secret"},
		{Name: "headers", Value: map[string]any{
			"authorization": "Bearer abc", // keys match case-insensitively
			"Accept":        "text/plain", // not a sensitive key
		}},
		{Name: "url", Value: "https://example.test"}, // not sensitive
	}}
	got := SensitiveValues(rulesSpec(), decl)
	slices.Sort(got)
	want := []string{"Bearer abc", "hunter2-secret"}
	if !slices.Equal(got, want) {
		t.Fatalf("SensitiveValues = %q, want %q", got, want)
	}

	// A sensitive property holding a structure: every string in it counts.
	decl = Declaration{Kind: "svc", Name: "S", Props: []Property{
		{Name: "password", Value: map[string]any{"a": []any{"one", "", 2.0}, "b": "two"}},
	}}
	got = SensitiveValues(rulesSpec(), decl)
	slices.Sort(got)
	if want := []string{"one", "two"}; !slices.Equal(got, want) {
		t.Fatalf("SensitiveValues = %q, want %q", got, want)
	}
}

// recordingHost is a HostContext that is also a SecretRegistrar.
type recordingHost struct {
	NopHost
	secrets []string
}

func (h *recordingHost) RegisterSecret(v string) { h.secrets = append(h.secrets, v) }

// rulesExt serves rulesSpec and counts binds.
type rulesExt struct{ binds int }

func (e *rulesExt) ID() string                        { return "test.rules" }
func (e *rulesExt) Version() string                   { return "0.0.1" }
func (e *rulesExt) Declarations() []DeclarationSpec   { return []DeclarationSpec{rulesSpec()} }
func (e *rulesExt) Validate(Declaration) []Diagnostic { return nil }
func (e *rulesExt) Bind(Declaration, HostContext) (Instance, error) {
	e.binds++
	return &fakeInstance{greeting: "ok"}, nil
}

// TestRegistryResolveAppliesPropertyRules: before a Bind, a value outside a
// property's Values fails the resolve (the extension never binds), and the
// sensitive values are handed to a SecretRegistrar host.
func TestRegistryResolveAppliesPropertyRules(t *testing.T) {
	host := &recordingHost{}
	ext := &rulesExt{}
	reg := NewRegistry(host)
	if err := reg.TryRegister(ext); err != nil {
		t.Fatal(err)
	}

	_, err := reg.Resolve(Declaration{Kind: "svc", Name: "S", Props: []Property{{Name: "mode", Value: "z"}}})
	if err == nil || !strings.Contains(err.Error(), `mode "z" is not supported`) {
		t.Fatalf("err = %v, want the values error", err)
	}
	_, err = reg.Resolve(Declaration{Kind: "svc", Name: "S", Props: []Property{{Name: "timeout", Value: "2s"}}})
	if err == nil || !strings.Contains(err.Error(), `unknown property "timeout"`) {
		t.Fatalf("err = %v, want the unknown-property error", err)
	}
	if ext.binds != 0 {
		t.Fatalf("Bind ran %d times for a rejected declaration", ext.binds)
	}

	_, err = reg.Call(context.Background(), CallRequest{
		Declaration: Declaration{Kind: "svc", Name: "S", Props: []Property{
			{Name: "mode", Value: "a"},
			{Name: "password", Value: "hunter2-secret"},
		}},
		Method: "echo",
		Args:   []Value{"x"},
	})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if !slices.Equal(host.secrets, []string{"hunter2-secret"}) {
		t.Fatalf("registered secrets = %q, want the password", host.secrets)
	}
}
