package extension

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
)

// fakeExtension is a minimal in-process extension used to exercise the
// contract without any real protocol. It serves the "fake" kind and counts
// how many times Bind runs so the Instance cache can be observed.
type fakeExtension struct {
	binds int
}

func (f *fakeExtension) ID() string      { return "test.fake" }
func (f *fakeExtension) Version() string { return "0.0.1" }

func (f *fakeExtension) Declarations() []DeclarationSpec {
	return []DeclarationSpec{{
		Kind:          "fake",
		Documentation: "test-only extension",
		Properties: []PropertySpec{
			{Name: "greeting", Type: "string"},
		},
	}}
}

func (f *fakeExtension) Validate(decl Declaration) []Diagnostic {
	if _, ok := decl.StringProp("greeting"); !ok {
		return []Diagnostic{Errorf(decl.Pos, "fake-missing-greeting", "fake %q needs a string greeting", decl.Name)}
	}
	return nil
}

func (f *fakeExtension) Bind(decl Declaration, host HostContext) (Instance, error) {
	f.binds++
	greeting, _ := decl.StringProp("greeting")
	return &fakeInstance{greeting: greeting, host: host}, nil
}

type fakeInstance struct {
	greeting string
	host     HostContext
}

func (i *fakeInstance) Methods() []MethodSpec {
	return []MethodSpec{{
		Name:      "echo",
		Params:    []ParamSpec{{Name: "text", Type: "string"}},
		Returns:   "string",
		Signature: "echo(text: string) -> string",
	}}
}

func (i *fakeInstance) Call(ctx context.Context, req CallRequest) (Value, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch req.Method {
	case "echo":
		text, _ := req.Arg(0)
		return fmt.Sprintf("%s %v", i.greeting, text), nil
	default:
		return nil, fmt.Errorf("fake has no method %q", req.Method)
	}
}

func fakeDecl() Declaration {
	return Declaration{
		Kind:  "fake",
		Name:  "F",
		Props: []Property{{Name: "greeting", Value: "hi"}},
	}
}

func TestRegistryResolveAndCall(t *testing.T) {
	fake := &fakeExtension{}
	reg := NewRegistry(NopHost{})
	reg.Register(fake)

	got, err := reg.Call(context.Background(), CallRequest{
		Declaration: fakeDecl(),
		Method:      "echo",
		Args:        []Value{"world"},
	})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if got != "hi world" {
		t.Fatalf("got %q, want %q", got, "hi world")
	}
}

func TestRegistryCachesInstancePerConfig(t *testing.T) {
	fake := &fakeExtension{}
	reg := NewRegistry(NopHost{})
	reg.Register(fake)

	if _, err := reg.Resolve(fakeDecl()); err != nil {
		t.Fatalf("Resolve #1: %v", err)
	}
	if _, err := reg.Resolve(fakeDecl()); err != nil {
		t.Fatalf("Resolve #2: %v", err)
	}
	if fake.binds != 1 {
		t.Fatalf("expected 1 Bind for identical config, got %d", fake.binds)
	}

	changed := fakeDecl()
	changed.Props[0].Value = "hey"
	if _, err := reg.Resolve(changed); err != nil {
		t.Fatalf("Resolve changed: %v", err)
	}
	if fake.binds != 2 {
		t.Fatalf("expected a fresh Bind for changed config, got %d binds", fake.binds)
	}
}

func TestRegistryUnknownKind(t *testing.T) {
	reg := NewRegistry(NopHost{})

	if _, err := reg.Resolve(Declaration{Kind: "nope", Name: "X"}); err == nil {
		t.Fatal("expected an error resolving an unregistered kind")
	}
	diags := reg.Validate(Declaration{Kind: "nope", Name: "X"})
	if len(diags) != 1 || diags[0].Code != "unknown-extension-kind" {
		t.Fatalf("expected one unknown-extension-kind diagnostic, got %#v", diags)
	}
}

func TestRegistryValidateDelegates(t *testing.T) {
	reg := NewRegistry(NopHost{})
	reg.Register(&fakeExtension{})

	if diags := reg.Validate(fakeDecl()); len(diags) != 0 {
		t.Fatalf("expected clean validation, got %#v", diags)
	}
	bad := Declaration{Kind: "fake", Name: "F"}
	if diags := reg.Validate(bad); len(diags) != 1 || diags[0].Code != "fake-missing-greeting" {
		t.Fatalf("expected fake-missing-greeting, got %#v", diags)
	}
}

func TestRegistryDuplicateKindPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("expected a panic registering the same kind twice")
		}
	}()
	reg := NewRegistry(NopHost{})
	reg.Register(&fakeExtension{})
	reg.Register(&otherFakeSameKind{})
}

type otherFakeSameKind struct{}

func (o *otherFakeSameKind) ID() string      { return "test.other" }
func (o *otherFakeSameKind) Version() string { return "0.0.1" }
func (o *otherFakeSameKind) Declarations() []DeclarationSpec {
	return []DeclarationSpec{{Kind: "fake"}}
}
func (o *otherFakeSameKind) Validate(Declaration) []Diagnostic { return nil }
func (o *otherFakeSameKind) Bind(Declaration, HostContext) (Instance, error) {
	return nil, errors.New("unused")
}

func TestRegistryConcurrentResolve(t *testing.T) {
	fake := &fakeExtension{}
	reg := NewRegistry(NopHost{})
	reg.Register(fake)

	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := reg.Call(context.Background(), CallRequest{
				Declaration: fakeDecl(),
				Method:      "echo",
				Args:        []Value{"x"},
			}); err != nil {
				t.Errorf("concurrent Call: %v", err)
			}
		}()
	}
	wg.Wait()

	if fake.binds != 1 {
		t.Fatalf("expected exactly 1 Bind under concurrency, got %d", fake.binds)
	}
}

// kindExt is an external-style extension with a configurable id serving one
// kind — for exercising several providers of the same kind.
type kindExt struct{ id, kind string }

func (k *kindExt) ID() string      { return k.id }
func (k *kindExt) Version() string { return "0.0.1" }
func (k *kindExt) Declarations() []DeclarationSpec {
	return []DeclarationSpec{{Kind: k.kind}}
}
func (k *kindExt) Validate(Declaration) []Diagnostic { return nil }
func (k *kindExt) Bind(Declaration, HostContext) (Instance, error) {
	return &fakeInstance{greeting: k.id}, nil
}

func TestRegistryLookupByKindAndProvider(t *testing.T) {
	redis := &kindExt{id: "mhl.data.redis", kind: "data"}
	pg := &kindExt{id: "mhl.data.postgres", kind: "data"}
	sqlite := &kindExt{id: "mhl.state.sqlite", kind: "state"}

	tests := []struct {
		name      string
		exts      []Extension
		kind      string
		provider  string
		wantID    string
		wantCode  string
		wantInMsg string
	}{
		{name: "no provider registered", kind: "data", wantCode: "unknown-extension-kind"},
		{name: "single provider, no from", exts: []Extension{redis}, kind: "data", wantID: "mhl.data.redis"},
		{name: "single provider, matching from", exts: []Extension{redis}, kind: "data", provider: "mhl.data.redis", wantID: "mhl.data.redis"},
		{name: "two providers, no from", exts: []Extension{redis, pg}, kind: "data", wantCode: "ambiguous-extension-kind", wantInMsg: "mhl.data.postgres, mhl.data.redis"},
		{name: "two providers, from picks redis", exts: []Extension{redis, pg}, kind: "data", provider: "mhl.data.redis", wantID: "mhl.data.redis"},
		{name: "two providers, from picks postgres", exts: []Extension{redis, pg}, kind: "data", provider: "mhl.data.postgres", wantID: "mhl.data.postgres"},
		{name: "unknown provider", exts: []Extension{redis}, kind: "data", provider: "mhl.data.missing", wantCode: "unknown-extension-provider"},
		{name: "official provider not installed", exts: []Extension{redis}, kind: "data", provider: "mhl.data.sqlite", wantCode: "unknown-extension-provider",
			wantInMsg: "no extension registered with id \"mhl.data.sqlite\"; install the official package with `mhl extension install mhl.data.sqlite`"},
		{name: "official kind not installed", kind: "mcp", wantCode: "unknown-extension-kind",
			wantInMsg: "install the official package with `mhl extension install mhl.mcp`"},
		{name: "provider serves another kind", exts: []Extension{redis, sqlite}, kind: "data", provider: "mhl.state.sqlite", wantCode: "extension-provider-kind-mismatch"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reg := NewRegistry(NopHost{})
			for _, e := range tt.exts {
				if err := reg.TryRegister(e); err != nil {
					t.Fatalf("TryRegister %s: %v", e.ID(), err)
				}
			}
			ext, err := reg.Lookup(tt.kind, tt.provider)
			if tt.wantCode != "" {
				var le *LookupError
				if !errors.As(err, &le) || le.Code != tt.wantCode {
					t.Fatalf("err = %v, want code %q", err, tt.wantCode)
				}
				if tt.wantInMsg != "" && !strings.Contains(err.Error(), tt.wantInMsg) {
					t.Fatalf("err = %q, want it to mention %q", err, tt.wantInMsg)
				}
				diags := reg.Validate(Declaration{Kind: tt.kind, Provider: tt.provider, Name: "X"})
				if len(diags) != 1 || diags[0].Code != tt.wantCode {
					t.Fatalf("Validate = %+v, want one %q diagnostic", diags, tt.wantCode)
				}
				return
			}
			if err != nil {
				t.Fatalf("Lookup: %v", err)
			}
			if ext.ID() != tt.wantID {
				t.Fatalf("Lookup picked %q, want %q", ext.ID(), tt.wantID)
			}
		})
	}
}

// originExt is a kindExt that reports an Origin.
type originExt struct {
	kindExt
	origin Origin
}

func (o *originExt) Origin() Origin { return o.origin }

func ext(id, kind string, origin Origin) *originExt {
	return &originExt{kindExt: kindExt{id: id, kind: kind}, origin: origin}
}

// TestRegistryOriginRanksProvidersOfAKind: for a declaration without `from`,
// only the most explicit origin serving the kind answers — project over
// bundled over built-in — while `from "<id>"` still reaches a shadowed one.
func TestRegistryOriginRanksProvidersOfAKind(t *testing.T) {
	tests := []struct {
		name     string
		external []Extension
		wantID   string
		wantCode string
	}{
		{name: "built-in alone", wantID: "test.fake"},
		{name: "bundled shadows built-in", external: []Extension{ext("x.bundled", "fake", OriginBundled)}, wantID: "x.bundled"},
		{name: "project shadows bundled and built-in", external: []Extension{
			ext("x.bundled", "fake", OriginBundled), ext("x.project", "fake", OriginProject),
		}, wantID: "x.project"},
		{name: "no origin means project", external: []Extension{
			ext("x.bundled", "fake", OriginBundled), &kindExt{id: "x.plain", kind: "fake"},
		}, wantID: "x.plain"},
		{name: "two of the top origin are ambiguous", external: []Extension{
			ext("x.a", "fake", OriginProject), ext("x.b", "fake", OriginProject),
		}, wantCode: "ambiguous-extension-kind"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reg := NewRegistry(NopHost{})
			reg.Register(&fakeExtension{}) // built-in "test.fake" serving "fake"
			for _, e := range tt.external {
				if err := reg.TryRegister(e); err != nil {
					t.Fatalf("TryRegister %s: %v", e.ID(), err)
				}
			}
			got, err := reg.Lookup("fake", "")
			if tt.wantCode != "" {
				var le *LookupError
				if !errors.As(err, &le) || le.Code != tt.wantCode {
					t.Fatalf("err = %v, want code %q", err, tt.wantCode)
				}
				if strings.Contains(err.Error(), "test.fake") {
					t.Fatalf("the shadowed built-in should not be offered: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.ID() != tt.wantID {
				t.Fatalf("Lookup picked %q, want %q", got.ID(), tt.wantID)
			}
			// The built-in stays reachable by name.
			if b, err := reg.Lookup("fake", "test.fake"); err != nil || b.ID() != "test.fake" {
				t.Fatalf(`Lookup("fake", "test.fake") = %v, %v`, b, err)
			}
		})
	}
}

// TestRegistrySameIDReplacedByAMoreExplicitOrigin: a bundled package with a
// built-in's ID takes its place (kinds included); a project-locked one takes a
// bundled one's. The reverse — a less or equally explicit origin — is refused.
func TestRegistrySameIDReplacedByAMoreExplicitOrigin(t *testing.T) {
	reg := NewRegistry(NopHost{})
	reg.Register(&fakeExtension{}) // built-in "test.fake" serving "fake"

	bundled := ext("test.fake", "fake", OriginBundled)
	if err := reg.TryRegister(bundled); err != nil {
		t.Fatalf("bundled over built-in: %v", err)
	}
	if got, _ := reg.Lookup("fake", ""); got != bundled {
		t.Fatalf("Lookup = %v, want the bundled extension", got)
	}
	if o, _ := reg.OriginOf("test.fake"); o != OriginBundled {
		t.Fatalf("OriginOf = %v, want bundled", o)
	}
	if n := len(reg.Extensions()); n != 1 {
		t.Fatalf("%d extensions registered, want 1 (the built-in replaced)", n)
	}

	if err := reg.TryRegister(ext("test.fake", "fake", OriginBundled)); err == nil {
		t.Fatal("a second bundled extension with the same ID should be refused")
	}

	project := ext("test.fake", "other", OriginProject)
	if err := reg.TryRegister(project); err != nil {
		t.Fatalf("project over bundled: %v", err)
	}
	if _, err := reg.Lookup("fake", ""); err == nil {
		t.Fatal(`the replaced extension's kind "fake" should be gone`)
	}
	if got, _ := reg.Lookup("other", ""); got != project {
		t.Fatalf("Lookup(other) = %v, want the project extension", got)
	}
}

func TestRegistrySameKindProvidersBindSeparately(t *testing.T) {
	reg := NewRegistry(NopHost{})
	for _, e := range []Extension{&kindExt{id: "a", kind: "data"}, &kindExt{id: "b", kind: "data"}} {
		if err := reg.TryRegister(e); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"a", "b"} {
		got, err := reg.Call(context.Background(), CallRequest{
			Declaration: Declaration{Kind: "data", Provider: id, Name: "D"},
			Method:      "echo",
			Args:        []Value{"x"},
		})
		if err != nil {
			t.Fatalf("Call via %s: %v", id, err)
		}
		if got != id+" x" {
			t.Fatalf("Call via %s = %q, want %q", id, got, id+" x")
		}
	}
}
