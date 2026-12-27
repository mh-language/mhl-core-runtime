package lsp

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
	"github.com/mh-language/mhl-core-runtime/internal/lang/mhfile"
	"github.com/mh-language/mhl-core-runtime/internal/lang/parser"
)

// symbolKind identifies what a declared top-level name is, which in turn
// decides what completion.go offers after "name." (an agent gets `run`, a
// tool gets its own declared methods, ...).
type symbolKind int

const (
	symAgent symbolKind = iota
	symRouter
	symMemory
	symTool
	symPrompt
	symPipeline
	symExtension
	symNative
	symString
	symArray
	symObject
	symNumber
	symType
	symEnum
	symExtensible
	symSchema
	symLimits
)

// limitsMembers is what follows a `limits` name in a `timeout
// Polling.timeouts.<entry>` reference (ast.LimitRef).
var limitsMembers = []string{"timeouts"}

// schemaFields is what a declared `schema` evaluates to (ast.Schema.Value).
var schemaFields = []string{"content", "path"}

func (k symbolKind) label() string {
	switch k {
	case symAgent:
		return "agent"
	case symRouter:
		return "router"
	case symMemory:
		return "memory"
	case symTool:
		return "tool"
	case symPrompt:
		return "prompt"
	case symPipeline:
		return "pipeline"
	case symExtension:
		return "extension"
	case symNative:
		return "native"
	case symString:
		return "string"
	case symArray:
		return "array"
	case symObject:
		return "object"
	case symNumber:
		return "number"
	case symType:
		return "type"
	case symEnum:
		return "enum"
	case symExtensible:
		return "extensible"
	case symSchema:
		return "schema"
	case symLimits:
		return "limits"
	default:
		return ""
	}
}

// symbol is one declared top-level name, as gathered from a parsed AST or a
// best-effort regex scan of unparseable buffer text.
type symbol struct {
	Name    string
	Kind    symbolKind
	Methods []string // dot-callable members, e.g. an agent's "run" or a tool's declared method names
	// ExtKind is the extension declaration kind ("mcp", "a2a", ...) when Kind
	// is symExtension — what signatureForMethod/completion use to look the
	// method set and signatures up from the registered adapter's metadata.
	ExtKind string
	// ExtProvider is the `from "<id>"` provider of a symExtension
	// declaration ("" when the kind alone picks the extension).
	ExtProvider string
	// Internal names the tool methods declared `internal`: still offered
	// after `self.` inside the tool, never after `Tool.` from outside it.
	Internal map[string]bool
	// Targets lists a symPrompt's `for` variant patterns, in declaration
	// order (hover shows them; never completed after `Name.`).
	Targets []string
}

// public is s without its internal methods — what `Tool.` completes to.
func (s symbol) public() symbol {
	if len(s.Internal) == 0 {
		return s
	}
	out := s
	out.Methods = nil
	for _, m := range s.Methods {
		if !s.Internal[m] {
			out.Methods = append(out.Methods, m)
		}
	}
	return out
}

// symbolsFromProgram walks a successfully parsed AST and returns every
// top-level declared symbol, memory/tool member methods included.
func symbolsFromProgram(path string, prog *ast.Program) []symbol {
	var syms []symbol
	for _, decl := range prog.Decls {
		switch {
		case decl.Agent != nil && decl.Agent.Name != "":
			syms = append(syms, symbol{Name: decl.Agent.Name, Kind: symAgent, Methods: []string{"run"}})
		case decl.Router != nil:
			syms = append(syms, symbol{Name: decl.Router.Name, Kind: symRouter, Methods: []string{"run", "delegate", "decide", "select"}})
		case decl.Memory != nil:
			syms = append(syms, symbol{Name: decl.Memory.Name, Kind: symMemory, Methods: memoryMethods(decl.Memory)})
		case decl.Tool != nil:
			methods := make([]string, 0, len(decl.Tool.Methods))
			internal := map[string]bool{}
			for _, m := range decl.Tool.Methods {
				methods = append(methods, m.Name)
				if m.Internal {
					internal[m.Name] = true
				}
			}
			syms = append(syms, symbol{Name: decl.Tool.Name, Kind: symTool, Methods: methods, Internal: internal})
		case decl.Prompt != nil:
			syms = append(syms, symbol{Name: decl.Prompt.Name, Kind: symPrompt, Targets: decl.Prompt.Targets()})
		case decl.Schema != nil:
			syms = append(syms, symbol{Name: decl.Schema.Name, Kind: symSchema, Methods: schemaFields})
		case decl.Pipeline != nil:
			// "run" completes `Name.run(inputs: {...})` — MHL-Melhorias.md
			// #13, valid only inside a test's describe block
			// (interpreter.runWorkflowCall enforces that at runtime; static
			// completion here doesn't distinguish the two contexts, the same
			// looseness every other symbol kind already has).
			syms = append(syms, symbol{Name: decl.Pipeline.Name, Kind: symPipeline, Methods: []string{"run"}})
		case decl.Alias != nil:
			syms = append(syms, symbol{Name: decl.Alias.Name, Kind: symPipeline, Methods: []string{"run"}})
		case decl.Type != nil:
			syms = append(syms, symbol{Name: decl.Type.Name, Kind: symType})
		case decl.Enum != nil:
			syms = append(syms, symbol{Name: decl.Enum.Name, Kind: symEnum, Methods: decl.Enum.Variants})
		case decl.Limits != nil:
			syms = append(syms, symbol{Name: decl.Limits.Name, Kind: symLimits, Methods: limitsMembers})
		case decl.Extensible != nil:
			syms = append(syms, symbol{Name: decl.Extensible.Kind, Kind: symExtensible, Methods: extensibleMethodNames(decl.Extensible)})
		default:
			// An `extension <kind> <Name>` declaration; its method set comes
			// from the registered adapter's DeclarationSpec.
			if k, name, _, ok := ast.AsExtension(decl); ok && name != "" {
				provider := decl.Extension.Provider
				syms = append(syms, symbol{Name: name, Kind: symExtension, ExtKind: k, ExtProvider: provider, Methods: extensionMethodNames(path, k, provider)})
			}
		}
	}
	return syms
}

// extensibleMethodNames lists the bare method signatures declared directly
// inside an `extensible ... { ... }` block, in source order — the same
// names internal/extension/external's loadExtensibleManifest turns into
// extension.MethodSpec entries.
func extensibleMethodNames(ext *ast.Extensible) []string {
	var methods []string
	for _, item := range ext.Items {
		if item.Method != nil {
			methods = append(methods, item.Method.Name)
		}
	}
	return methods
}

// memoryMethods mirrors internal/lang/lint.checkMemoryOp's per-type method
// set, so completion offers exactly the operations lint would accept.
func memoryMethods(mem *ast.Memory) []string {
	memType := ""
	for _, p := range mem.Props {
		if p.Name == "type" {
			memType, _ = ast.StringValue(p.Value)
		}
	}
	return memoryMethodsForType(memType)
}

func memoryMethodsForType(memType string) []string {
	switch memType {
	case "kv", "json":
		return []string{"get", "set"}
	case "append_log", "jsonl":
		return []string{"append"}
	default:
		return []string{"get", "set", "append"}
	}
}

// declRe recognizes a top-level `<keyword> <Name>` declaration line even in
// source that doesn't fully parse yet — the common case while the user is
// mid-edit (most obviously: the exact moment they've typed "name." and are
// choosing a member off it, which by construction is invalid syntax until
// the member name is finished). Name and kind alone are cheap to recover
// this way; memberMethodsFromText below recovers the dot-callable members
// too, since that's exactly the information member completion needs most
// when the buffer won't parse. An optional leading `loop` (as in `loop
// pipeline X`) is skipped, not captured — it's a modifier on `pipeline`, not
// a declaration kind of its own.
var (
	declRe = regexp.MustCompile(`(?m)^\s*(?:export\s+)?(?:internal\s+)?(?:partial\s+)?(?:loop\s+)?(agent|router|memory|tool|prompt|pipeline|workflow|type|enum|schema|limits)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	// extDeclRe recognises `extension <kind> <Name> [from "<id>"]`, which unlike every
	// other declaration keyword is followed by two identifiers.
	extDeclRe = regexp.MustCompile(`(?m)^\s*(?:export\s+)?extension\s+([A-Za-z_][A-Za-z0-9_]*)\s+([A-Za-z_][A-Za-z0-9_]*)(?:\s+from\s+"([^"]*)")?`)
)

func symbolsFromText(path, src string) []symbol {
	var syms []symbol
	for _, m := range declRe.FindAllStringSubmatch(src, -1) {
		kind, ok := kindFromKeyword(m[1])
		if !ok {
			continue
		}
		s := symbol{Name: m[2], Kind: kind}
		switch kind {
		case symAgent:
			s.Methods = []string{"run"}
		case symRouter:
			s.Methods = []string{"delegate"}
		case symMemory:
			s.Methods = memoryMethodsFromText(src, m[2])
		case symTool:
			s.Methods, s.Internal = toolMethodsFromText(src, m[2])
		case symEnum:
			s.Methods = enumVariantsFromText(src, m[2])
		case symSchema:
			s.Methods = schemaFields
		case symLimits:
			s.Methods = limitsMembers
		}
		syms = append(syms, s)
	}
	for _, m := range extDeclRe.FindAllStringSubmatch(src, -1) {
		syms = append(syms, symbol{Name: m[2], Kind: symExtension, ExtKind: m[1], ExtProvider: m[3], Methods: extensionMethodNames(path, m[1], m[3])})
	}
	return syms
}

// toolMethodDeclRe matches a tool method declaration `name(params) ->` or
// `name(params) {` (the arrow is optional before a block body) — the one
// shape (ast.ToolMethod) that's unambiguous even scanned out of context,
// since an ordinary call inside a method body is never followed by `->` or
// by a `{` ending the line. The control statements that do look like that
// (`if (x) {`, `while (x) {`) are filtered out by toolMethodDeclKeywords.
// The optional `: Type` between `)` and the body is the return annotation
// most methods carry; `internal ` marks one hidden from `Tool.` completion.
var toolMethodDeclRe = regexp.MustCompile(`(?m)^\s*(internal\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*\([^()]*\)\s*(?::[^\n]*?)?(?:->|\{[ \t]*$)`)

// toolMethodDeclKeywords are the statement keywords toolMethodDeclRe's
// `name(...) {` shape would otherwise mistake for a method name.
var toolMethodDeclKeywords = map[string]bool{"if": true, "while": true, "for": true, "match": true}

func toolMethodsFromText(src, name string) ([]string, map[string]bool) {
	body, ok := extractBlock(src, "tool", name)
	if !ok {
		return nil, nil
	}
	var methods []string
	internal := map[string]bool{}
	for _, m := range toolMethodDeclRe.FindAllStringSubmatch(body, -1) {
		if toolMethodDeclKeywords[m[2]] {
			continue
		}
		methods = append(methods, m[2])
		if m[1] != "" {
			internal[m[2]] = true
		}
	}
	return methods, internal
}

// enumVariantRe matches one variant identifier inside an enum body — the
// grammar (ast.Enum.Variants) is just a comma-separated identifier list, no
// nested structure to worry about the way a tool method's body has.
var enumVariantRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

// enumVariantsFromText mirrors toolMethodsFromText/memoryMethodsFromText for
// an `enum Name { A, B, ... }` declaration in source that doesn't parse yet —
// without this, member completion right after `Name.` (the exact moment the
// buffer is mid-edit and invalid, e.g. the cursor sitting right after the
// dot with nothing typed yet) found the enum symbol but never populated its
// variants, since symbolsFromText's per-kind switch had no case for
// symEnum.
func enumVariantsFromText(src, name string) []string {
	body, ok := extractBlock(src, "enum", name)
	if !ok {
		return nil
	}
	return enumVariantRe.FindAllString(body, -1)
}

var memoryTypeRe = regexp.MustCompile(`\btype\s*:\s*"([^"]*)"`)

func memoryMethodsFromText(src, name string) []string {
	body, ok := extractBlock(src, "memory", name)
	if !ok {
		return memoryMethodsForType("")
	}
	memType := ""
	if m := memoryTypeRe.FindStringSubmatch(body); m != nil {
		memType = m[1]
	}
	return memoryMethodsForType(memType)
}

// extractBlock finds `<keyword> <name> { ... }` in src and returns the
// content between its outermost braces, brace-depth matched so a nested
// `{`/`}` inside a value never truncates the block early. String and
// double-quoted-string contents are skipped while counting so a stray
// brace character inside a string literal can't confuse the depth count
// either. ok is false when the declaration isn't found or its opening
// brace is never closed (typically: the user hasn't typed the closing `}`
// yet).
func extractBlock(src, keyword, name string) (string, bool) {
	declStart := regexp.MustCompile(`\b` + regexp.QuoteMeta(keyword) + `\s+` + regexp.QuoteMeta(name) + `\b`).FindStringIndex(src)
	if declStart == nil {
		return "", false
	}
	rest := src[declStart[1]:]
	brace := strings.IndexByte(rest, '{')
	if brace < 0 {
		return "", false
	}
	body := rest[brace+1:]

	depth := 1
	inString := false
	for i := 0; i < len(body); i++ {
		switch c := body[i]; c {
		case '"':
			inString = !inString
		case '{':
			if !inString {
				depth++
			}
		case '}':
			if !inString {
				depth--
				if depth == 0 {
					return body[:i], true
				}
			}
		}
	}
	return "", false
}

func kindFromKeyword(kw string) (symbolKind, bool) {
	switch kw {
	case "agent":
		return symAgent, true
	case "router":
		return symRouter, true
	case "memory":
		return symMemory, true
	case "tool":
		return symTool, true
	case "prompt":
		return symPrompt, true
	case "pipeline", "workflow":
		return symPipeline, true
	case "type":
		return symType, true
	case "enum":
		return symEnum, true
	case "schema":
		return symSchema, true
	case "limits":
		return symLimits, true
	}
	return 0, false
}

// stringMethods/arrayMethods/objectMethods/numberMethods mirror the value-kind
// restrictions internal/engine/interpreter/eval.go's callValueMethod
// switch actually enforces at runtime (each case's `receiver.(string)` /
// `receiver.([]any)` / `receiver.(map[string]any)` type assertion) — kept
// in sync by hand the same way nativeSymbols already is, since there's no
// single source these are generated from either.
var (
	stringMethods = []string{"size", "is_empty", "equals", "deep_equal", "contains", "split", "replace", "starts_with", "ends_with", "matches", "trim", "to_upper", "to_lower", "substring", "remove", "remove_content", "extract_content", "target"}
	arrayMethods  = []string{"size", "is_empty", "equals", "deep_equal", "contains", "get_index", "index_of", "filter", "find", "sort_by", "map", "flat_map", "reduce", "any", "all", "append", "join", "unique", "enumerate"}
	objectMethods = []string{"size", "is_empty", "equals", "deep_equal", "keys", "values", "get"}
	numberMethods = []string{"equals", "deep_equal", "floor", "ceil", "trunc", "round"}
)

func methodsForKind(k symbolKind) []string {
	switch k {
	case symString:
		return stringMethods
	case symArray:
		return arrayMethods
	case symObject:
		return objectMethods
	case symNumber:
		return numberMethods
	default:
		return nil
	}
}

// localVarSymbols walks every `var` declaration in prog — pipeline-scoped,
// step-scoped, tool-method-scoped, and describe-scoped, including ones
// nested inside if/while/for-in/try bodies — and returns a symbol for each
// one whose initializer expression is simple enough to infer a value kind
// from: a string/array/object literal, or a `Something.run(...)` call
// (runAgent always returns a string, see agent.go). A var initialized from
// anything else (a computed expression, a call other than `.run(...)`, a
// plain identifier reference, ...) is skipped rather than guessed at —
// dynamically typed, so a wrong guess offering the wrong method list is
// worse than offering none. This is the AST-accurate counterpart to
// localVarSymbolsFromText below, used whenever text parses cleanly.
func localVarSymbols(prog *ast.Program) []symbol {
	var syms []symbol
	add := func(name string, value *ast.Expr) {
		if strings.HasPrefix(name, "$") {
			return // a parser-generated temporary (parser.expandDestructure)
		}
		kind, ok := inferLocalKind(value)
		if !ok {
			return
		}
		syms = append(syms, symbol{Name: name, Kind: kind, Methods: methodsForKind(kind)})
	}

	var walkStmts func([]*ast.Statement)
	walkStmts = func(stmts []*ast.Statement) {
		for _, st := range stmts {
			switch {
			case st.Var != nil:
				add(st.Var.Name, st.Var.Value)
			case st.If != nil:
				walkStmts(st.If.Then)
				walkStmts(st.If.Else)
			case st.While != nil:
				walkStmts(st.While.Body)
			case st.ForIn != nil:
				walkStmts(st.ForIn.Body)
			case st.Try != nil:
				walkStmts(st.Try.Body)
				walkStmts(st.Try.Catch)
				walkStmts(st.Try.Finally)
			}
		}
	}

	for _, decl := range prog.Decls {
		switch {
		case decl.Pipeline != nil:
			for _, m := range decl.Pipeline.Body {
				if m.Var != nil {
					add(m.Var.Name, m.Var.Value)
				}
				if m.Step != nil {
					walkStmts(m.Step.Body)
				}
				if m.Parallel != nil {
					for _, s := range m.Parallel.Steps {
						walkStmts(s.Body)
					}
				}
			}
		case decl.Tool != nil:
			for _, meth := range decl.Tool.Methods {
				walkStmts(meth.Block)
			}
		case decl.Test != nil:
			for _, d := range decl.Test.Describes {
				walkStmts(d.Body)
			}
		}
	}
	return syms
}

// inferLocalKind classifies value's shape as a string/array/object literal,
// or as a `X.run(...)` call (always a string), returning ok=false for
// anything else — see localVarSymbols' doc comment for the rationale.
func inferLocalKind(value *ast.Expr) (symbolKind, bool) {
	if _, ok := ast.StringValue(value); ok {
		return symString, true
	}
	if ast.BareArray(value) != nil {
		return symArray, true
	}
	if ast.BareObject(value) != nil {
		return symObject, true
	}
	if _, ok := ast.NumberValue(value); ok {
		return symNumber, true
	}
	if isMemberCall(value, "run") || isMemberCall(value, "delegate") {
		return symString, true
	}
	return 0, false
}

// isMemberCall reports whether value is shaped like `<expr>.<member>(...)` —
// a member-access trailer named member immediately followed by a call
// trailer. A `.replace(...).run(...)`-style chain still matches (only the
// final two trailers are inspected), same as any other postfix chain. Used
// for `.run(...)` (agent) and `.delegate(...)` (router), both of which
// always return a string.
func isMemberCall(value *ast.Expr, member string) bool {
	pf := ast.BarePostfix(value)
	if pf == nil || len(pf.Ops) < 2 {
		return false
	}
	last := pf.Ops[len(pf.Ops)-1]
	prev := pf.Ops[len(pf.Ops)-2]
	return prev.Member == member && last.Call != nil
}

// varDeclLineRe recognizes a single-line `var name = <rest of line>`
// declaration in source that doesn't fully parse yet — the common case
// while the user is mid-edit, same rationale as declRe above (most
// obviously: the exact moment they've typed "content." and are choosing a
// member off it, which is invalid syntax — and therefore breaks the whole
// file's parse — until the member name is finished).
var varDeclLineRe = regexp.MustCompile(`(?m)^\s*var\s+([A-Za-z_][A-Za-z0-9_]*)\s*=\s*(.+?)\s*$`)

// runCallSuffixRe recognizes an initializer text ending in a `.run(...)` or
// `.delegate(...)` call, the text-scanning counterpart to isMemberCall —
// both always return a string.
// numberLiteralRe is a `var x = 3.5` initializer: a number literal and
// nothing after it (a duration, `30s`, is not a value).
var numberLiteralRe = regexp.MustCompile(`^-?\d+(\.\d+)?\s*$`)

var runCallSuffixRe = regexp.MustCompile(`\.(?:run|delegate)\([^()]*\)\s*$`)

// localVarSymbolsFromText is localVarSymbols' regex-based fallback for
// source that doesn't parse, classifying each `var` initializer by its
// leading/trailing punctuation instead of walking a real AST.
func localVarSymbolsFromText(src string) []symbol {
	var syms []symbol
	for _, m := range varDeclLineRe.FindAllStringSubmatch(src, -1) {
		name, rhs := m[1], strings.TrimSpace(m[2])
		kind, ok := inferKindFromText(rhs)
		if !ok {
			continue
		}
		syms = append(syms, symbol{Name: name, Kind: kind, Methods: methodsForKind(kind)})
	}
	return syms
}

func inferKindFromText(rhs string) (symbolKind, bool) {
	switch {
	case strings.HasPrefix(rhs, `"`):
		return symString, true
	case strings.HasPrefix(rhs, "["):
		return symArray, true
	case strings.HasPrefix(rhs, "{"):
		return symObject, true
	case numberLiteralRe.MatchString(rhs):
		return symNumber, true
	case runCallSuffixRe.MatchString(rhs):
		return symString, true
	default:
		return 0, false
	}
}

// nativeSymbols are the built-in cmd/git/fs/dir/http/json/log/time/uuid/html/os namespaces —
// never declared in any .mh source, so symbolsFromProgram/symbolsFromText
// can't find them, yet a .mh author calls their members constantly. Method
// sets mirror the case labels nativeOpCall actually implements
// (internal/engine/interpreter/tool.go) and evalLogCall's log.info/warn/error
// (internal/engine/interpreter/eval.go); keep both lists in sync by hand —
// there's no single source these are generated from.
var nativeSymbols = []symbol{
	{Name: "cmd", Kind: symNative, Methods: []string{"exec", "exec_all"}},
	{Name: "git", Kind: symNative, Methods: []string{"diff", "add", "commit", "status", "rev_parse", "log"}},
	{Name: "fs", Kind: symNative, Methods: []string{"read", "exists", "write", "append", "delete", "list", "join"}},
	{Name: "dir", Kind: symNative, Methods: []string{"list", "create", "exists", "clear", "delete"}},
	{Name: "http", Kind: symNative, Methods: []string{"get", "post", "put", "patch", "delete", "head", "options", "download"}},
	{Name: "json", Kind: symNative, Methods: []string{"parse", "parse_lines", "stringify"}},
	{Name: "log", Kind: symNative, Methods: []string{"info", "warn", "error"}},
	{Name: "time", Kind: symNative, Methods: []string{"now", "parse", "format", "add", "diff", "compare", "sleep"}},
	{Name: "uuid", Kind: symNative, Methods: []string{"v4", "v7", "is_valid"}},
	{Name: "html", Kind: symNative, Methods: []string{"parse", "get_element", "get_elements", "get_element_by_id", "get_attribute", "get_text", "to_html", "escape", "attr_escape"}},
	{Name: "os", Kind: symNative, Methods: []string{"user", "home_dir", "hostname", "platform", "arch", "cwd", "pid", "executable"}},
}

// documentSymbols returns every symbol visible from path/text: the fixed
// native namespaces, the buffer's own declarations (parsed properly when
// text is syntactically valid, regex-recovered otherwise so completion keeps
// working mid-edit), plus every declaration in sibling .mh files under the
// same directory — a plain, import-oblivious "everything nearby is in
// scope" approximation that's good enough for completion (lint.Source is
// what actually enforces real import rules). Native symbols are listed
// first so they win dedupeSymbols' "first occurrence wins" tie-break,
// matching how the runtime itself always resolves e.g. "log" as the
// built-in namespace regardless of what a .mh author declares (eval.go's
// nativeNamespaces check runs before any user-declaration lookup).
func documentSymbols(path, text string) []symbol {
	syms := append([]symbol{}, nativeSymbols...)
	if prog, err := parser.Parse(text); err == nil {
		syms = append(syms, symbolsFromProgram(path, prog)...)
		syms = append(syms, localVarSymbols(prog)...)
	} else {
		syms = append(syms, symbolsFromText(path, text)...)
		syms = append(syms, localVarSymbolsFromText(text)...)
	}
	nearby := append(importedSymbols(path, text), workspaceSymbols(path)...)
	syms = append(syms, clientVarSymbols(text, syms, nearby)...)
	return dedupeSymbols(append(syms, nearby...))
}

// clientVarRe matches `var client = Server with {`.
var clientVarRe = regexp.MustCompile(`(?m)^[ \t]*(?:var|const)[ \t]+(\w+)[ \t]*=[ \t]*(\w+)[ \t]+with[ \t]*\{`)

// clientVarSymbols returns a symbol for each variable holding an extension
// client (`Server with { ... }`): it answers the methods of the extension
// Server names, found in scopes, or those of the client Server already is.
func clientVarSymbols(text string, scopes ...[]symbol) []symbol {
	extensions := map[string]symbol{}
	for _, scope := range scopes {
		for _, s := range scope {
			if _, seen := extensions[s.Name]; !seen && s.Kind == symExtension {
				extensions[s.Name] = s
			}
		}
	}
	var out []symbol
	for _, m := range clientVarRe.FindAllStringSubmatch(text, -1) {
		if s, ok := extensions[m[2]]; ok {
			s.Name = m[1]
			extensions[s.Name] = s
			out = append(out, s)
		}
	}
	return out
}

// parsedFileCache memoizes each file's parse result by mtime, so
// importedSymbols/workspaceSymbols — invoked on effectively every
// completion/hover/signatureHelp request via documentSymbols — don't
// re-read and re-parse every imported/sibling .mh file when nothing on disk
// changed since the last call. The LSP server handles one client message at
// a time (server.go's Serve loop never runs two handlers concurrently), so
// this package-level cache needs no locking.
var parsedFileCache = map[string]parsedFile{}

// parsedFile is one cached file read: prog is non-nil on a successful
// parse; src is kept regardless so a caller that wants the regex-based
// fallback (symbolsFromText) on a parse failure doesn't need to re-read the
// file.
type parsedFile struct {
	modTime time.Time
	src     string
	prog    *ast.Program
}

// parseFileCached reads and parses path, reusing the previous result when
// the file's mtime hasn't changed since it was last cached. ok is false
// when the file can't be stat'd or read (deleted, permissions, ...) — the
// same "just skip it" outcome importedSymbols/workspaceSymbols already had
// before caching.
func parseFileCached(path string) (parsedFile, bool) {
	info, err := os.Stat(path)
	if err != nil {
		delete(parsedFileCache, path)
		return parsedFile{}, false
	}
	if cached, ok := parsedFileCache[path]; ok && cached.modTime.Equal(info.ModTime()) {
		return cached, true
	}
	src, err := os.ReadFile(path)
	if err != nil {
		delete(parsedFileCache, path)
		return parsedFile{}, false
	}
	pf := parsedFile{modTime: info.ModTime(), src: string(src)}
	if prog, err := parser.Parse(pf.src); err == nil {
		pf.prog = prog
	}
	parsedFileCache[path] = pf
	return pf, true
}

// importedSymbols resolves every `import { A, B as C } from "path"` in text
// (the same importRe/alias shape definition.go's locateDeclaration follows)
// and returns the imported declarations' symbols under their local name —
// workspaceSymbols only sees siblings in path's own directory, which misses
// every name pulled in from a "shared/" tree one or more directories away, a
// common way to lay out a real MHL project. Declared before workspaceSymbols
// in documentSymbols so an explicit import wins dedupeSymbols' first-occurrence
// tie-break over a same-named sibling-directory guess.
func importedSymbols(path, text string) []symbol {
	var syms []symbol
	for _, m := range importRe.FindAllStringSubmatch(text, -1) {
		rel := m[2]
		tgt := rel
		if !filepath.IsAbs(tgt) {
			tgt = filepath.Join(filepath.Dir(path), rel)
		}
		pf, ok := parseFileCached(tgt)
		if !ok {
			continue
		}
		var tgtSyms []symbol
		if pf.prog != nil {
			tgtSyms = symbolsFromProgram(tgt, pf.prog)
		} else {
			tgtSyms = symbolsFromText(tgt, pf.src)
		}
		byName := make(map[string]symbol, len(tgtSyms))
		for _, s := range tgtSyms {
			byName[s.Name] = s
		}
		for _, item := range strings.Split(m[1], ",") {
			fields := strings.Fields(item)
			orig, local := "", ""
			switch {
			case len(fields) == 1:
				orig, local = fields[0], fields[0]
			case len(fields) == 3 && fields[1] == "as":
				orig, local = fields[0], fields[2]
			default:
				continue
			}
			if s, ok := byName[orig]; ok {
				s.Name = local
				syms = append(syms, s)
			}
		}
	}
	return syms
}

// workspaceSymbols scans every other .mh file in path's directory (one
// level, not recursive — mirrors how a project typically groups related
// .mh files together) and returns their declared symbols.
func workspaceSymbols(path string) []symbol {
	dir := filepath.Dir(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var syms []symbol
	for _, e := range entries {
		if e.IsDir() || !mhfile.Is(e.Name()) {
			continue
		}
		full := filepath.Join(dir, e.Name())
		if full == path {
			continue
		}
		pf, ok := parseFileCached(full)
		if !ok || pf.prog == nil {
			continue
		}
		syms = append(syms, symbolsFromProgram(full, pf.prog)...)
	}
	return syms
}

// dedupeSymbols keeps the first occurrence of each name (the buffer's own
// declaration, when present, wins over a workspace one) and sorts the
// result for stable completion ordering.
func dedupeSymbols(syms []symbol) []symbol {
	seen := make(map[string]bool, len(syms))
	out := make([]symbol, 0, len(syms))
	for _, s := range syms {
		if seen[s.Name] {
			continue
		}
		seen[s.Name] = true
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
