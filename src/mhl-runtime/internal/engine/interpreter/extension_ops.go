package interpreter

import (
	"fmt"

	"github.com/alecthomas/participle/v2/lexer"

	"github.com/mh-language/mhl-core-runtime/internal/extension"
	"github.com/mh-language/mhl-core-runtime/internal/features/telemetry"
	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
)

// findExtensionDecl locates an `extension <kind> <Name> { ... }` declaration
// by name, via ast.AsExtension.
func findExtensionDecl(prog *ast.Program, name string) (*ast.Declaration, bool) {
	name = resolveName(prog, name)
	for _, decl := range prog.Decls {
		if _, declName, _, ok := ast.AsExtension(decl); ok && declName == name {
			return decl, true
		}
	}
	return nil, false
}

// evalExtensionCall dispatches `<Name>.<member>(...)` on a declared extension
// through the per-execution ExtensionRegistry: it resolves the declaration's
// properties to values (fail-closed on any unresolved credential), binds (or
// reuses) the extension Instance, evaluates the call arguments, and forwards
// them as an extension.CallRequest.
//
// The adapter owns its own error wording — it formats `<Name>.<method>: ...`
// exactly as the dedicated dispatch used to — so
// this function returns the adapter's error verbatim rather than wrapping it.
func evalExtensionCall(ctx *evalCtx, decl *ast.Declaration, member string, call *ast.Call, depth int) (any, error) {
	if _, _, _, ok := ast.AsExtension(decl); !ok {
		return nil, fmt.Errorf("%s is not an extension declaration", member)
	}
	edecl, err := resolveExtensionDeclaration(ctx, decl, member, depth)
	if err != nil {
		return nil, err
	}
	return callExtension(ctx, edecl, member, call, depth)
}

// callExtension calls member on an extension whose properties are already
// resolved: evalExtensionCall after its declaration's, or an extensionClient.
func callExtension(ctx *evalCtx, edecl extension.Declaration, member string, call *ast.Call, depth int) (any, error) {
	kind, name := edecl.Kind, edecl.Name
	reg := extRegistryOf(ctx)
	if _, err := reg.Lookup(kind, edecl.Provider); err != nil {
		return nil, fmt.Errorf("%s.%s: %w", name, member, err)
	}

	args, err := evalCallArgs(ctx, call, depth)
	if err != nil {
		return nil, err
	}
	if args, err = args.materialized(); err != nil {
		return nil, err
	}

	goctx, span := telemetry.Start(goctxOf(ctx), "mhl.extension "+name+"."+member,
		telemetry.Extension.String(name), telemetry.ExtensionKind.String(kind), telemetry.Method.String(member))
	result, err := reg.Call(goctx, extension.CallRequest{
		Declaration: edecl,
		Method:      member,
		Args:        args.positional,
		NamedArgs:   args.named,
	})
	telemetry.End(span, err)
	return result, err
}

// resolveExtensionDeclaration evaluates an extension declaration's property
// bag into the DTO the contract exposes. Property values go through the full
// expression evaluator (so `env(...)`, concatenation and object literals work
// as they do in any declaration body); a bare duration literal — an
// `extension a2a`'s `poll_interval:` — is read directly, since the evaluator
// rejects durations in expression position.
//
// Before evaluating, every credential reference reachable in a property
// (`env("KEY")`, including `"Bearer " + env("KEY")`) is resolved through
// internal/features/auth and fails closed on a missing value — reproducing
// the old BuildRegistryWithError guarantee, now uniformly for every
// extension kind and also registering the resolved secret for redaction
// (requireCredentials) — except an `env("KEY", sensitive: false)`, whose value
// is masked only as any env() read is. The spec's sensitive properties are
// registered after evaluation, by the Registry, whatever the program wrote.
func resolveExtensionDeclaration(ctx *evalCtx, decl *ast.Declaration, member string, depth int) (extension.Declaration, error) {
	_, name, props, _ := ast.AsExtension(decl)
	return resolveExtensionProperties(ctx, decl, props, name+"."+member, depth)
}

// resolveExtensionProperties is resolveExtensionDeclaration with props in
// place of decl's own: those plus what a `Name with { ... }` sets. at names
// the expression in errors.
func resolveExtensionProperties(ctx *evalCtx, decl *ast.Declaration, props []*ast.Property, at string, depth int) (extension.Declaration, error) {
	kind, name, _, _ := ast.AsExtension(decl)
	out, err := evalExtensionProperties(ctx, props, at, depth)
	if err != nil {
		return extension.Declaration{}, err
	}
	pos, provider := extension.Position{}, ""
	if decl.Extension != nil {
		pos, provider = posToExt(decl.Extension.Pos), decl.Extension.Provider
	}
	return extension.Declaration{Kind: kind, Provider: provider, Name: name, Props: out, Pos: pos}, nil
}

func posToExt(p lexer.Position) extension.Position {
	return extension.Position{File: p.Filename, Line: p.Line, Column: p.Column}
}
