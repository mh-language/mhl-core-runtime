package extension

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/mh-language/mhl-core-runtime/internal/extension/official"
)

// Registry holds the extensions available to one mhl execution and caches the
// Instance bound for each declaration. It is built once per execution (see
// the interpreter's registryFor) and is safe for concurrent use — a
// `parallel` pipeline block runs steps, and therefore extension calls, from
// several goroutines.
//
// Every extension carries an Origin. For a kind, only the providers of the
// most explicit origin serving it answer a declaration without `from`: an
// extension the project locked shadows a bundled one, and either shadows a
// built-in. An extension that has the ID of a less explicit one replaces it
// outright — that is how a bundled `mhl.mcp` package takes over from the
// built-in of the same ID, and how a project pins its own version of it.
type Registry struct {
	host HostContext

	mu      sync.Mutex
	byKind  map[string][]Extension
	byID    map[string]Extension
	origin  map[string]Origin // by ID
	ordered []Extension

	instMu    sync.Mutex
	instances map[string]Instance
}

// NewRegistry returns an empty Registry that binds instances against host.
func NewRegistry(host HostContext) *Registry {
	return &Registry{
		host:      host,
		byKind:    map[string][]Extension{},
		byID:      map[string]Extension{},
		origin:    map[string]Origin{},
		instances: map[string]Instance{},
	}
}

// Register adds a built-in ext (OriginBuiltin). Two built-ins serving one
// kind, or sharing an ID, is a programming error and panics: the set of
// built-in extensions is fixed at build time.
func (r *Registry) Register(ext Extension) {
	if err := r.register(ext, OriginBuiltin); err != nil {
		panic("extension: " + err.Error())
	}
}

// TryRegister is Register without the panic — for extensions that are not
// fixed at build time (external ones, bundled or discovered from a lock
// file), where a collision must fail that one extension, not the whole
// process. Its origin is ext's own (Origined), OriginProject when it doesn't
// say. The kinds it serves are shared: several external extensions may serve
// the same kind (mhl.data.redis and mhl.data.postgres both serve `data`), and
// a declaration picks one with `from "<id>"` (see Lookup).
func (r *Registry) TryRegister(ext Extension) error {
	origin := OriginProject
	if o, ok := ext.(Origined); ok {
		origin = o.Origin()
	}
	return r.register(ext, origin)
}

func (r *Registry) register(ext Extension, origin Origin) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	id := ext.ID()
	if prev, dup := r.byID[id]; dup {
		if r.origin[id] >= origin {
			return fmt.Errorf("ID %q registered twice", id)
		}
		r.unregister(prev)
	}
	if origin == OriginBuiltin {
		for _, spec := range ext.Declarations() {
			for _, prev := range r.byKind[spec.Kind] {
				if r.origin[prev.ID()] == OriginBuiltin {
					return fmt.Errorf("kind %q claimed by both %q and %q", spec.Kind, prev.ID(), id)
				}
			}
		}
	}
	r.byID[id] = ext
	r.origin[id] = origin
	for _, spec := range ext.Declarations() {
		r.byKind[spec.Kind] = append(r.byKind[spec.Kind], ext)
	}
	r.ordered = append(r.ordered, ext)
	return nil
}

// unregister drops ext from every index. The caller holds r.mu.
func (r *Registry) unregister(ext Extension) {
	id := ext.ID()
	delete(r.byID, id)
	delete(r.origin, id)
	for kind, exts := range r.byKind {
		r.byKind[kind] = slices.DeleteFunc(exts, func(e Extension) bool { return e.ID() == id })
	}
	r.ordered = slices.DeleteFunc(r.ordered, func(e Extension) bool { return e.ID() == id })
}

// OriginOf reports the origin of the registered extension with id.
func (r *Registry) OriginOf(id string) (Origin, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	o, ok := r.origin[id]
	return o, ok
}

// LookupError explains why Lookup could not pick an extension. Code is one of
// "unknown-extension-kind", "unknown-extension-provider",
// "extension-provider-kind-mismatch" or "ambiguous-extension-kind" — the same
// codes Validate reports as diagnostics.
type LookupError struct {
	Code    string
	Message string
}

func (e *LookupError) Error() string { return e.Message }

// Lookup returns the extension serving a declaration of the given kind. With
// a provider (the id named by `extension <kind> <Name> from "<id>"`), it is
// that extension, which must serve kind. Without one, kind must be served by
// exactly one registered extension — several is an ambiguity the declaration
// resolves by naming a provider.
func (r *Registry) Lookup(kind, provider string) (Extension, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if provider != "" {
		ext, ok := r.byID[provider]
		if !ok {
			msg := fmt.Sprintf("no extension registered with id %q", provider)
			if hint := official.InstallHint(kind, provider); hint != "" {
				msg += "; " + hint
			}
			return nil, &LookupError{Code: "unknown-extension-provider", Message: msg}
		}
		for _, spec := range ext.Declarations() {
			if spec.Kind == kind {
				return ext, nil
			}
		}
		return nil, &LookupError{Code: "extension-provider-kind-mismatch",
			Message: fmt.Sprintf("extension %q does not serve kind %q", provider, kind)}
	}

	switch exts := r.servingLocked(kind); len(exts) {
	case 0:
		msg := fmt.Sprintf("no extension registered for kind %q", kind)
		if hint := official.InstallHint(kind, ""); hint != "" {
			msg += "; " + hint
		}
		return nil, &LookupError{Code: "unknown-extension-kind", Message: msg}
	case 1:
		return exts[0], nil
	default:
		ids := make([]string, len(exts))
		for i, e := range exts {
			ids[i] = e.ID()
		}
		sort.Strings(ids)
		return nil, &LookupError{Code: "ambiguous-extension-kind",
			Message: fmt.Sprintf("kind %q is served by %s; name one with `from \"<id>\"`", kind, strings.Join(ids, ", "))}
	}
}

// servingLocked returns the providers of kind that answer a declaration
// without `from`: those of the most explicit origin among all that serve it.
// The caller holds r.mu.
func (r *Registry) servingLocked(kind string) []Extension {
	var (
		best Origin = -1
		out  []Extension
	)
	for _, e := range r.byKind[kind] {
		switch o := r.origin[e.ID()]; {
		case o > best:
			best, out = o, []Extension{e}
		case o == best:
			out = append(out, e)
		}
	}
	return out
}

// Extensions returns the registered extensions in registration order.
func (r *Registry) Extensions() []Extension {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Extension, len(r.ordered))
	copy(out, r.ordered)
	return out
}

// Specs returns every declaration spec across all registered extensions,
// sorted by kind. Consumed by lint and the LSP so neither has to know which
// extension owns which kind.
func (r *Registry) Specs() []DeclarationSpec {
	var out []DeclarationSpec
	for _, ext := range r.Extensions() {
		out = append(out, ext.Declarations()...)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Kind < out[j].Kind })
	return out
}

// Validate runs the owning extension's static checks for one declaration. A
// declaration Lookup cannot resolve (unknown kind or provider, ambiguous kind)
// is itself a single error diagnostic.
func (r *Registry) Validate(decl Declaration) []Diagnostic {
	ext, err := r.Lookup(decl.Kind, decl.Provider)
	if err != nil {
		code := "unknown-extension-kind"
		var le *LookupError
		if errors.As(err, &le) {
			code = le.Code
		}
		return []Diagnostic{Errorf(decl.Pos, code, "%s", err.Error())}
	}
	return ext.Validate(decl)
}

// Resolve returns the Instance for decl, binding it on first use and reusing
// it thereafter for the life of the Registry. Binding is keyed by the
// declaration's kind, provider, name, and the content of its resolved properties, so a
// re-resolve with identical config hits the cache while a changed config does
// not. Before a first Bind, the owning spec's property rules are applied: a
// property the spec does not declare fails the resolve (CheckDeclared), so
// does a value outside a property's Values (CheckValues), and the
// values it marks sensitive are registered with the host for redaction
// (SensitiveValues, when the host is a SecretRegistrar).
func (r *Registry) Resolve(decl Declaration) (Instance, error) {
	ext, err := r.Lookup(decl.Kind, decl.Provider)
	if err != nil {
		return nil, err
	}

	key := declKey(decl)

	r.instMu.Lock()
	defer r.instMu.Unlock()
	if inst, cached := r.instances[key]; cached {
		return inst, nil
	}
	if err := r.applyRules(ext, decl); err != nil {
		return nil, err
	}
	inst, err := ext.Bind(decl, r.host)
	if err != nil {
		return nil, err
	}
	r.instances[key] = inst
	return inst, nil
}

// Check applies to decl what Resolve does before a Bind — an extension must
// serve it, with only properties its spec declares and accepts, and its
// sensitive values are registered for redaction — without binding anything.
func (r *Registry) Check(decl Declaration) error {
	ext, err := r.Lookup(decl.Kind, decl.Provider)
	if err != nil {
		return err
	}
	return r.applyRules(ext, decl)
}

func (r *Registry) applyRules(ext Extension, decl Declaration) error {
	spec, ok := specFor(ext, decl.Kind)
	if !ok {
		return nil
	}
	if err := CheckDeclared(spec, decl); err != nil {
		return err
	}
	if err := CheckValues(spec, decl); err != nil {
		return err
	}
	if reg, ok := r.host.(SecretRegistrar); ok {
		for _, v := range SensitiveValues(spec, decl) {
			reg.RegisterSecret(v)
		}
	}
	return nil
}

// Call resolves decl and invokes one method on it.
func (r *Registry) Call(ctx context.Context, req CallRequest) (Value, error) {
	inst, err := r.Resolve(req.Declaration)
	if err != nil {
		return nil, err
	}
	return inst.Call(ctx, req)
}

// specFor returns ext's spec for kind.
func specFor(ext Extension, kind string) (DeclarationSpec, bool) {
	for _, spec := range ext.Declarations() {
		if spec.Kind == kind {
			return spec, true
		}
	}
	return DeclarationSpec{}, false
}

// declKey is a stable identity for a declaration + its resolved config.
func declKey(decl Declaration) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00", decl.Kind, decl.Provider, decl.Name)
	// json.Marshal of the property slice is deterministic for the
	// JSON-compatible values that cross this boundary (object keys are
	// sorted), which is all Property.Value is allowed to hold.
	if b, err := json.Marshal(decl.Props); err == nil {
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil))
}
