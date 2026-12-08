package lsp

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/lang/lint"
)

func hasLabel(items []completionItem, label string) bool {
	for _, it := range items {
		if it.Label == label {
			return true
		}
	}
	return false
}

// posAtMarker locates the first "§" in text and returns the source with the
// marker stripped out, plus the position it marked — lets a test place the
// cursor inline in a source literal instead of counting lines/columns by
// hand.
func posAtMarker(t *testing.T, text string) (string, position) {
	t.Helper()
	idx := strings.Index(text, "§")
	if idx < 0 {
		t.Fatalf("posAtMarker: no § marker in text: %s", text)
	}
	before := text[:idx]
	line := strings.Count(before, "\n")
	col := len(before) - strings.LastIndex(before, "\n") - 1
	return before + text[idx+len("§"):], position{Line: line, Character: col}
}

func TestCompletionNativeNamespaceMembers(t *testing.T) {
	cases := []struct {
		namespace string
		want      []string
	}{
		{"log", []string{"info", "warn", "error"}},
		{"cmd", []string{"exec", "exec_all"}},
		{"git", []string{"diff", "add", "commit", "status", "rev_parse", "log"}},
		{"fs", []string{"read", "exists", "write", "append", "delete", "list", "join"}},
		{"dir", []string{"list", "create", "exists", "delete"}},
		{"http", []string{"get", "post", "put", "patch", "delete", "head", "options", "download"}},
		{"json", []string{"parse", "parse_lines", "stringify"}},
		{"time", []string{"now", "parse", "format", "add", "diff", "compare"}},
		{"uuid", []string{"v4", "v7", "is_valid"}},
	}
	for _, c := range cases {
		text := c.namespace + "."
		items := completionAt("main.mh", text, position{Line: 0, Character: len(text)})
		for _, want := range c.want {
			if !hasLabel(items, want) {
				t.Errorf("%s.: missing member %q, got %+v", c.namespace, want, items)
			}
		}
	}
}

func TestCompletionOffersNativeNamespaceNames(t *testing.T) {
	items := completionAt("main.mh", "", position{Line: 0, Character: 0})
	for _, name := range []string{"cmd", "git", "fs", "http", "json", "log", "time", "uuid"} {
		if !hasLabel(items, name) {
			t.Errorf("general completion missing native namespace %q", name)
		}
	}
}

func TestCompletionLocalVarMembers(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want []string
		skip []string
	}{
		{
			name: "string var offers string methods, mid-typing the trailer (broken parse)",
			src: `
pipeline P {
    step S {
        var content = "a\r\nb"
        content.§
    }
}
`,
			want: []string{"replace", "split", "trim", "starts_with", "ends_with", "to_upper", "to_lower", "substring", "contains", "size", "is_empty"},
			skip: []string{"keys", "values", "filter", "find", "sort_by", "get_index"},
		},
		{
			name: "array var offers array methods",
			src: `
pipeline P {
    step S {
        var items = [1, 2, 3]
        items.§
    }
}
`,
			want: []string{"filter", "find", "sort_by", "get_index", "index_of", "size", "is_empty", "contains"},
			skip: []string{"replace", "split", "trim", "keys", "values"},
		},
		{
			name: "object var offers object methods",
			src: `
pipeline P {
    step S {
        var config = {a: 1}
        config.§
    }
}
`,
			want: []string{"keys", "values", "size", "is_empty"},
			skip: []string{"replace", "filter", "get_index"},
		},
		{
			name: "agent.run() result is inferred as string",
			src: `
agent Claude {
    command: "claude"
}
pipeline P {
    step S {
        var response = Claude.run(prompt: "hi")
        response.§
    }
}
`,
			want: []string{"replace", "split", "trim"},
		},
		{
			name: "var from an unresolvable expression offers nothing",
			src: `
pipeline P {
    step S {
        var total = a + b
        total.§
    }
}
`,
			skip: []string{"replace", "filter", "keys", "size"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			text, pos := posAtMarker(t, c.src)
			items := completionAt("main.mh", text, pos)
			for _, want := range c.want {
				if !hasLabel(items, want) {
					t.Errorf("missing %q, got %+v", want, items)
				}
			}
			for _, skip := range c.skip {
				if hasLabel(items, skip) {
					t.Errorf("unexpectedly offered %q", skip)
				}
			}
		})
	}
}

// TestCompletionExtensionMembers proves an extension declaration's
// dot-callable methods come from the registered adapter's metadata.
func TestCompletionExtensionMembers(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want []string
	}{
		{
			name: "extension queue",
			src:  "extension queue Jobs {\n url: \"x\"\n}\npipeline P {\n step S {\n  Jobs.§\n }\n}\n",
			want: []string{"push", "pop", "peek"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			text, pos := posAtMarker(t, c.src)
			items := completionAt("main.mh", text, pos)
			for _, want := range c.want {
				if !hasLabel(items, want) {
					t.Errorf("missing %q, got %+v", want, items)
				}
			}
		})
	}
}

// TestCompletionExtensionMembersFromProjectLockedExtension is the real
// regression this guards: a custom extension kind (installed via `mhl
// extension install`, not one of the two built-ins) previously offered no
// method/property completion at all — extensionMethodNames/
// extensionPropertyItems only ever consulted extension.BuiltinSpec. This
// sets up a minimal locked project (.mhl/extensions.lock + a vendored
// extension.mh, exactly what `mhl extension install` produces) and checks
// completion resolves the custom "cache" kind's declared members from it.
func TestCompletionExtensionMembersFromProjectLockedExtension(t *testing.T) {
	dir := t.TempDir()
	extDir := filepath.Join(dir, ".mhl", "extensions", "dev.mhl.cache-repro")
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `extensible cache {
    manifest: { id: "dev.mhl.cache-repro", api_version: "1", executable: "bin/cache-repro" }
    properties: {
        url: string /// Redis connection string.
    }
    get(key: string): any /// The JSON-decoded value, or null.
    set(key: string, value: any): void /// Store value.
}
`
	if err := os.WriteFile(filepath.Join(extDir, "extension.mh"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	lock := `{"extensions":{"dev.mhl.cache-repro":{"version":"","sha256":""}}}`
	lockPath := filepath.Join(dir, ".mhl", "extensions.lock")
	if err := os.WriteFile(lockPath, []byte(lock), 0o644); err != nil {
		t.Fatal(err)
	}

	main := filepath.Join(dir, "main.mh")
	src, pos := posAtMarker(t, `extension cache CacheM {
    url: env("REDIS_URL")
}

pipeline P {
    step S { var t = CacheM.§ }
}
`)
	items := completionAt(main, src, pos)
	for _, want := range []string{"get", "set"} {
		if !hasLabel(items, want) {
			t.Errorf("missing method %q, got %+v", want, items)
		}
	}

	// Property completion inside the extension body itself.
	propSrc, propPos := posAtMarker(t, "extension cache CacheM {\n    §\n}\n")
	propItems := completionAt(main, propSrc, propPos)
	if !hasLabel(propItems, "url") {
		t.Errorf("missing property %q, got %+v", "url", propItems)
	}
}

func TestCompletionPropertyPosition(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want []string
		skip []string // must NOT be offered — proves the context classifier actually narrowed things
	}{
		{
			name: "plain pipeline body offers checkpoint and context but not repeat",
			src: `
pipeline P {
    §
}
`,
			want: []string{"checkpoint", "context"},
			skip: []string{"repeat"},
		},
		{
			name: "inside context object",
			src: `
pipeline P {
    context: {
        §
    }
}
`,
			want: []string{"source", "require"},
			skip: []string{"checkpoint", "enabled"},
		},
		{
			name: "loop pipeline body offers checkpoint and repeat",
			src: `
loop pipeline P {
    §
}
`,
			want: []string{"checkpoint", "repeat"},
		},
		{
			name: "inside checkpoint object",
			src: `
pipeline P {
    checkpoint: {
        §
    }
}
`,
			want: []string{"enabled", "strategy", "storage", "ttl"},
		},
		{
			name: "inside repeat object",
			src: `
loop pipeline P {
    repeat: {
        §
    }
}
`,
			want: []string{"stop_when", "max_iterations"},
		},
		{
			name: "agent body",
			src: `
agent X {
    §
}
`,
			want: []string{"engine", "command", "args", "endpoint", "temperature", "log", "trace", "retry", "cache", "rate_limit", "fallback", "before", "after"},
		},
		{
			name: "extension body",
			src: `
extension queue Jobs {
    §
}
`,
			want: []string{"url", "headers", "mode"},
			skip: []string{"engine", "transport"},
		},
		{
			name: "inside agent retry object",
			src: `
agent X {
    retry: {
        §
    }
}
`,
			want: []string{"max_attempts", "delay", "retry_on", "backoff"},
		},
		{
			name: "inside agent cache object",
			src: `
agent X {
    cache: {
        §
    }
}
`,
			want: []string{"ttl", "storage", "strategy"},
		},
		{
			name: "inside agent rate_limit object",
			src: `
agent X {
    rate_limit: {
        §
    }
}
`,
			want: []string{"requests_per_minute", "concurrency", "on_exceeded"},
		},
		{
			name: "inside an eval body",
			src: `
eval Quality {
    §
}
`,
			want: []string{"workflow", "cases", "repeat", "concurrency", "score", "threshold"},
		},
		{
			name: "inside agent guard object",
			src: `
agent X {
    guard: {
        §
    }
}
`,
			want: []string{"input", "output"},
		},
		{
			name: "inline fallback agent literal is also agent context",
			src: `
agent X {
    fallback: [
        agent {
            §
        }
    ]
}
`,
			want: []string{"engine", "retry"},
		},
		{
			name: "inside a step body offers no property-position noise",
			src: `
pipeline P {
    step S {
        §
    }
}
`,
			skip: []string{"checkpoint", "repeat", "enabled", "stop_when", "engine"},
		},
		{
			name: "plain pipeline body offers the parallel keyword",
			src: `
pipeline P {
    §
}
`,
			want: []string{"parallel", "step"},
		},
		{
			name: "inside a parallel group body offers step, not property noise",
			src: `
pipeline P {
    parallel G {
        §
    }
}
`,
			want: []string{"step"},
			skip: []string{"checkpoint", "enabled", "max_concurrency", "engine"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			text, pos := posAtMarker(t, c.src)
			items := completionAt("main.mh", text, pos)
			for _, want := range c.want {
				if !hasLabel(items, want) {
					t.Errorf("missing %q, got %+v", want, items)
				}
			}
			for _, skip := range c.skip {
				if hasLabel(items, skip) {
					t.Errorf("unexpectedly offered %q", skip)
				}
			}
		})
	}
}

// TestCompletionDeclarationSnippets proves the curated declaration keywords
// (memory, agent, ...) offer a tab-through example body — snippet syntax,
// InsertTextFormat=2 — instead of just the bare word, while an untouched
// keyword like "var" is unaffected.
func TestCompletionDeclarationSnippets(t *testing.T) {
	items := completionAt("main.mh", "", position{Line: 0, Character: 0})
	itemByLabel := func(label string) completionItem {
		for _, it := range items {
			if it.Label == label {
				return it
			}
		}
		t.Fatalf("missing keyword %q", label)
		return completionItem{}
	}

	mem := itemByLabel("memory")
	if mem.InsertTextFormat != insertTextFormatSnippet {
		t.Errorf("memory: want snippet InsertTextFormat, got %d", mem.InsertTextFormat)
	}
	if !strings.Contains(mem.InsertText, "memory ${1:Name}") {
		t.Errorf("memory: InsertText missing tabstop body, got %q", mem.InsertText)
	}
	if mem.Kind != kindSnippet {
		t.Errorf("memory: want kindSnippet, got %d", mem.Kind)
	}

	// The agent snippet embeds a literal mhl "${prompt}" interpolation, which
	// must be escaped ("\$") in the snippet body so a snippet-aware client
	// doesn't treat it as its own tabstop syntax.
	agent := itemByLabel("agent")
	if !strings.Contains(agent.InsertText, `\${prompt}`) {
		t.Errorf("agent: want escaped literal ${prompt}, got %q", agent.InsertText)
	}

	// An ordinary keyword outside declarationSnippets keeps today's plain
	// behavior: no InsertText override, PlainText format.
	v := itemByLabel("var")
	if v.InsertTextFormat == insertTextFormatSnippet || v.InsertText != "" {
		t.Errorf("var: expected plain keyword item, got %+v", v)
	}
}

// TestPlainTextItemsDowngradesSnippets proves the server-side fallback for a
// client that didn't advertise textDocument.completion.completionItem.
// snippetSupport in "initialize": every snippet item loses its InsertText/
// InsertTextFormat/Kind override and falls back to a bare keyword, so it
// never inserts literal "${1:Name}" placeholder syntax as text.
func TestPlainTextItemsDowngradesSnippets(t *testing.T) {
	items := completionAt("main.mh", "", position{Line: 0, Character: 0})
	items = plainTextItems(items)
	for _, it := range items {
		if it.InsertTextFormat == insertTextFormatSnippet {
			t.Errorf("%s: still snippet-format after downgrade: %+v", it.Label, it)
		}
	}
	var mem completionItem
	for _, it := range items {
		if it.Label == "memory" {
			mem = it
		}
	}
	if mem.Kind != kindKeyword || mem.InsertText != "" {
		t.Errorf("memory: want plain keyword after downgrade, got %+v", mem)
	}
	// "agent (full)" has no plain-text fallback worth offering — its label
	// isn't itself valid mhl to insert — so the downgrade drops it entirely
	// rather than inserting the label text verbatim.
	if hasLabel(items, "agent (full)") {
		t.Errorf("agent (full): richer variant should be dropped, not downgraded, got %+v", items)
	}
}

// TestCompletionDeclarationFullVariants proves agent/pipeline/workflow each
// offer a second, richer snippet — labelled "<keyword> (full)" — alongside
// the minimal one, since their minimal shape doesn't hint at retry/cache/
// fallback/hooks (agent) or checkpoint/output/lifecycle hooks/goto
// (pipeline, workflow).
func TestCompletionDeclarationFullVariants(t *testing.T) {
	items := completionAt("main.mh", "", position{Line: 0, Character: 0})
	for _, label := range []string{"agent (full)", "pipeline (full)", "workflow (full)"} {
		found := false
		for _, it := range items {
			if it.Label != label {
				continue
			}
			found = true
			if it.InsertTextFormat != insertTextFormatSnippet || it.Kind != kindSnippet {
				t.Errorf("%s: want snippet item, got %+v", label, it)
			}
		}
		if !found {
			t.Errorf("missing %q", label)
		}
	}
	// The minimal "agent"/"pipeline"/"workflow" items still exist alongside
	// their "(full)" sibling.
	for _, label := range []string{"agent", "pipeline", "workflow"} {
		if !hasLabel(items, label) {
			t.Errorf("minimal variant %q should still be offered", label)
		}
	}
}

// snippetPlaceholderRe resolves LSP snippet placeholder syntax down to
// plain text — $0 / ${N} (no default) become "", ${N:default} becomes
// default — mirroring how an editor renders the snippet before any Tab is
// pressed. It never needs to handle nested placeholders: none of
// declarationSnippets' bodies nest one.
var snippetPlaceholderRe = regexp.MustCompile(`\$(?:\d+|\{\d+(?::([^}]*))?\})`)

func resolveSnippetText(body string) string {
	resolved := snippetPlaceholderRe.ReplaceAllStringFunc(body, func(m string) string {
		sub := snippetPlaceholderRe.FindStringSubmatch(m)
		return sub[1]
	})
	return strings.ReplaceAll(resolved, `\$`, "$")
}

// snippetPreludes supplies whatever a snippet's own body can't be
// self-contained about — router's default placeholder agent names
// (AgentA/AgentB) name no real declaration, exactly like a real user's
// first draft before they rename them to their own agents, so a bare lint
// of the resolved body alone would always flag "agent is not declared".
// Not a per-keyword field on declarationSnippet itself: it's test-only
// scaffolding, irrelevant to what actually gets sent to the editor.
var snippetPreludes = map[string]string{
	"router": "agent AgentA { command: \"true\" }\nagent AgentB { command: \"true\" }\n\n",
}

// snippetFiles are files a snippet's default placeholder points at — a
// `schema ... from "..."` must name a real JSON file to lint clean — written
// next to the resolved source before linting.
var snippetFiles = map[string]map[string]string{
	"schema": {"schemas/name.schema.json": `{"type": "object"}`},
}

// TestDeclarationSnippetsAreLintClean resolves every declarationSnippets
// body to plain mhl source (as an editor would render it before any
// placeholder is edited) and runs it through the same static checker `mhl
// lint` uses, catching a typo or an invalid property name in a hand-written
// template that a Go compile can't — these are string literals, not real
// .mh source, until this test parses/lints them.
func TestDeclarationSnippetsAreLintClean(t *testing.T) {
	for kw, variants := range declarationSnippets {
		for _, sn := range variants {
			label := sn.label
			if label == "" {
				label = kw
			}
			t.Run(label, func(t *testing.T) {
				src := snippetPreludes[label] + resolveSnippetText(sn.body)
				dir := t.TempDir()
				for rel, content := range snippetFiles[label] {
					full := filepath.Join(dir, rel)
					if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				findings := notInstalledAllowed(lint.Source(filepath.Join(dir, "snippet.mh"), src))
				if len(findings) != 0 {
					t.Errorf("lint findings for %q:\n%s\n--- resolved source ---\n%s", label, findings, src)
				}
			})
		}
	}
}

// notInstalledAllowed drops the warning an `extension mcp` snippet gets while
// no mhl.mcp is installed where the test runs (lint's missingOfficialPackage):
// the snippet is right, the project just has not run the install it names.
func notInstalledAllowed(findings []lint.Finding) []lint.Finding {
	var out []lint.Finding
	for _, f := range findings {
		if f.Severity == lint.SeverityWarning && strings.Contains(f.Message, "no installed extension serves kind") {
			continue
		}
		out = append(out, f)
	}
	return out
}

func TestCompletionTypeAnnotationPosition(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want []string
		skip []string // must NOT be offered — proves this doesn't false-positive on ordinary properties
	}{
		{
			name: "pipeline input type position",
			src: `
pipeline P {
    input count: §
    step S {}
}
`,
			want: []string{"string", "number", "bool", "array", "object", "any"},
		},
		{
			name: "tool method param type position",
			src: `
tool execution {
    read_file(path: §
}
`,
			want: []string{"string", "number", "bool", "array", "object", "any"},
		},
		{
			name: "ordinary agent property is not offered type keywords",
			src: `
agent X {
    command: §
}
`,
			skip: []string{"string", "number", "bool", "array", "object", "any"},
		},
		{
			name: "ordinary agent body property position keeps its own keywords",
			src: `
agent X {
    §
}
`,
			want: []string{"engine", "command"},
			skip: []string{"string", "number", "bool", "array", "object", "any"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			text, pos := posAtMarker(t, c.src)
			items := completionAt("main.mh", text, pos)
			for _, want := range c.want {
				if !hasLabel(items, want) {
					t.Errorf("missing %q, got %+v", want, items)
				}
			}
			for _, skip := range c.skip {
				if hasLabel(items, skip) {
					t.Errorf("unexpectedly offered %q", skip)
				}
			}
		})
	}
}

// A declared schema completes its two value fields, not methods, both from
// a parseable buffer and mid-edit (regex fallback).
func TestCompletionSchemaFields(t *testing.T) {
	for _, src := range []string{
		"schema Brief from \"b.json\"\npipeline P { step S { var p = Brief.§ } }\n",
		"schema Brief from \"b.json\"\npipeline P { step S { Brief.§\n",
	} {
		text, pos := posAtMarker(t, src)
		items := completionAt("main.mh", text, pos)
		for _, want := range []string{"content", "path"} {
			if !hasLabel(items, want) {
				t.Errorf("Brief.: missing field %q in %+v", want, items)
			}
		}
		for _, it := range items {
			if it.InsertText != "" && strings.HasSuffix(it.InsertText, "(") {
				t.Errorf("schema field %q completes as a call", it.Label)
			}
		}
	}
}

func TestCompletionEnumOffersParseAndValues(t *testing.T) {
	text, pos := posAtMarker(t, "enum Kind { brief, adr }\npipeline P { step S { var k = Kind.§ } }\n")
	items := completionAt("main.mh", text, pos)
	for _, want := range []string{"brief", "adr", "parse", "values"} {
		if !hasLabel(items, want) {
			t.Errorf("Kind.: missing %q in %+v", want, items)
		}
	}
}

func TestWorkflowAliasIsAPipelineSymbol(t *testing.T) {
	src := "workflow Flow { step A { log(\"x\") } }\nworkflow Delivery = Flow\n"
	for _, s := range documentSymbols("main.mh", src) {
		if s.Name == "Delivery" {
			if s.Kind != symPipeline || len(s.Methods) != 1 || s.Methods[0] != "run" {
				t.Fatalf("alias symbol = %+v, want a pipeline symbol with run", s)
			}
			return
		}
	}
	t.Fatal("the alias is not a document symbol")
}

// `Tool.` from outside the tool never offers an internal method; `self.`
// inside it still does. Both from a parseable buffer and mid-edit.
func TestCompletionHidesInternalToolMethods(t *testing.T) {
	tool := "tool Paths {\n    root(id: string): string -> self.clean(id)\n    internal clean(id: string): string -> id\n}\n"
	for _, src := range []string{
		tool + "pipeline P { step S { var r = Paths.§ } }\n",
		tool + "pipeline P { step S { Paths.§\n",
	} {
		text, pos := posAtMarker(t, src)
		items := completionAt("main.mh", text, pos)
		if !hasLabel(items, "root") || hasLabel(items, "clean") {
			t.Errorf("Paths.: want root and not clean, got %+v", items)
		}
	}
	text, pos := posAtMarker(t, "tool Paths {\n    root(id: string): string -> self.§\n    internal clean(id: string): string -> id\n}\n")
	if items := completionAt("main.mh", text, pos); !hasLabel(items, "clean") {
		t.Errorf("self.: want clean, got %+v", items)
	}
}

// A deprecated pipeline body property (checkpoint, spawn) is still offered,
// tagged Deprecated so the editor strikes it through, and sorted last.
func TestDeprecatedPipelinePropertiesAreTagged(t *testing.T) {
	deprecated := map[string]bool{}
	for _, it := range append(append([]completionItem{}, pipelinePropertyItems...), loopPipelineExtraPropertyItems...) {
		if len(it.Tags) == 1 && it.Tags[0] == completionTagDeprecated {
			deprecated[it.Label] = true
			if it.SortText != "~"+it.Label {
				t.Errorf("%s: SortText = %q, want it sorted last", it.Label, it.SortText)
			}
		}
	}
	for _, name := range []string{"checkpoint", "spawn", "repeat", "context", "description"} {
		if !deprecated[name] {
			t.Errorf("%s is not tagged deprecated", name)
		}
	}
	if deprecated["output"] {
		t.Errorf("a live property is tagged deprecated: %v", deprecated)
	}
}
