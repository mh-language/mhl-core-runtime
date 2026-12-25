package interpreter

import (
	"errors"
	"fmt"

	"github.com/mh-language/mhl-core-runtime/internal/engine/value"
	"github.com/mh-language/mhl-core-runtime/internal/extension"
	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
)

// extensionClient is the value of `Name with { property: value, ... }` on a
// declared extension: that declaration with the listed properties set, all of
// them already evaluated where the `with` is written. A method called on it
// reaches the extension with exactly those properties, whatever the scope of
// the call. It is immutable, so copies may share it.
//
// Its properties may hold credentials and it means nothing outside the
// process, so it stays in local scope: refuseClient guards every way out.
type extensionClient struct {
	decl extension.Declaration
}

// String never shows the properties, which may hold credentials.
func (c *extensionClient) String() string {
	return fmt.Sprintf("<extension %s %s>", c.decl.Kind, c.decl.Name)
}

// MarshalJSON refuses: a client has no plain-data form.
func (c *extensionClient) MarshalJSON() ([]byte, error) {
	return nil, errClientEscapes
}

var errClientEscapes = errors.New("an extension client (Name with { ... }) can't leave the scope it is created in: keep it in a local var or pass it to a tool method, and build it again where it is needed")

// refuseClient is an error when v is, or contains, an extension client.
func refuseClient(v any) error {
	if holdsClient(v) {
		return errClientEscapes
	}
	return nil
}

// holdsClient does not look inside a ref object: none ever holds a client
// (evalRefExpr and writePath refuse it), and a ref may be cyclic.
func holdsClient(v any) bool {
	switch t := v.(type) {
	case *extensionClient:
		return true
	case []any:
		for _, e := range t {
			if holdsClient(e) {
				return true
			}
		}
	case map[string]any:
		for _, e := range t {
			if holdsClient(e) {
				return true
			}
		}
	}
	return false
}

// extensionOfWith returns the declaration p configures when p is `Name with
// { ... }` and Name is a declared extension no variable shadows.
func extensionOfWith(ctx *evalCtx, p *ast.Postfix) (*ast.Declaration, bool) {
	if len(p.WithTail) == 0 || len(p.Ops) != 0 || p.Primary.Ident == "" ||
		isBoundVar(ctx, p.Primary.Ident) || isMemVar(ctx, p.Primary.Ident) {
		return nil, false
	}
	return findExtensionDecl(ctx.prog, p.Primary.Ident)
}

// newExtensionClient evaluates `Name with { ... }`. A declared property the
// object sets is replaced before anything is evaluated, so its default is
// never read (an unset `env("KEY")` there does not matter).
func newExtensionClient(ctx *evalCtx, decl *ast.Declaration, op *ast.WithOp, depth int) (*extensionClient, error) {
	_, name, declared, _ := ast.AsExtension(decl)
	overrides := withProperties(op)
	props := make([]*ast.Property, 0, len(declared)+len(overrides))
	for _, p := range declared {
		if !setsProperty(overrides, p.Name) {
			props = append(props, p)
		}
	}
	edecl, err := resolveExtensionProperties(ctx, decl, append(props, overrides...), name+" with", depth)
	if err != nil {
		return nil, err
	}
	return checkedClient(ctx, edecl)
}

// with is `client with { ... }`: a new client with the listed properties set.
func (c *extensionClient) with(ctx *evalCtx, op *ast.WithOp, depth int) (*extensionClient, error) {
	overrides := withProperties(op)
	set, err := evalExtensionProperties(ctx, overrides, c.decl.Name+" with", depth)
	if err != nil {
		return nil, err
	}
	decl := c.decl
	decl.Props = nil
	for _, p := range c.decl.Props {
		if !setsProperty(overrides, p.Name) {
			decl.Props = append(decl.Props, p)
		}
	}
	decl.Props = append(decl.Props, set...)
	return checkedClient(ctx, decl)
}

// checkedClient applies the spec's property rules where the client is
// written, rather than at its first call. Nothing is started.
func checkedClient(ctx *evalCtx, decl extension.Declaration) (*extensionClient, error) {
	if err := extRegistryOf(ctx).Check(decl); err != nil {
		return nil, fmt.Errorf("%s with: %w", decl.Name, err)
	}
	return &extensionClient{decl: decl}, nil
}

// withProperties reads a `with` object as a declaration's properties. A name
// written twice keeps its last value, as in any object literal.
func withProperties(op *ast.WithOp) []*ast.Property {
	var out []*ast.Property
	at := map[string]int{}
	for _, f := range op.Object.Fields {
		p := &ast.Property{Pos: f.Pos, Name: f.Key(), Value: f.Value}
		if i, dup := at[p.Name]; dup {
			out[i] = p
			continue
		}
		at[p.Name] = len(out)
		out = append(out, p)
	}
	return out
}

func setsProperty(props []*ast.Property, name string) bool {
	for _, p := range props {
		if p.Name == name {
			return true
		}
	}
	return false
}

// evalExtensionProperties evaluates props in ctx's scope; see
// resolveExtensionDeclaration for the rules. at prefixes its errors.
func evalExtensionProperties(ctx *evalCtx, props []*ast.Property, at string, depth int) ([]extension.Property, error) {
	out := make([]extension.Property, 0, len(props))
	for _, p := range props {
		if err := requireCredentials(p.Value); err != nil {
			return nil, fmt.Errorf("%s: %w", at, err)
		}
		var v any
		if d, ok := ast.DurationValue(p.Value); ok {
			v = d
		} else {
			ev, err := evalExprAt(ctx, p.Value, depth)
			if err != nil {
				return nil, fmt.Errorf("%s: property %q: %w", at, p.Name, err)
			}
			if err := refuseClient(ev); err != nil {
				return nil, fmt.Errorf("%s: property %q: %w", at, p.Name, err)
			}
			if v, err = value.Materialize(ev); err != nil {
				return nil, fmt.Errorf("%s: property %q: %w", at, p.Name, err)
			}
		}
		out = append(out, extension.Property{Name: p.Name, Value: v, Pos: posToExt(p.Pos)})
	}
	return out, nil
}
