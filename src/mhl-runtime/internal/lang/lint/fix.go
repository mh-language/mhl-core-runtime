package lint

import (
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strings"

	"github.com/alecthomas/participle/v2/lexer"

	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
	"github.com/mh-language/mhl-core-runtime/internal/lang/parser"
)

// Rewrite is one deprecated spelling `mhl lint --fix` rewrote, or one it
// left alone (Skipped), at its line in the source it was given.
type Rewrite struct {
	Line int
	// Message says what was rewritten into what, or why it was not.
	Message string
	Skipped bool
}

// Fix returns src — the .mh file at path — with its deprecated spellings
// rewritten into the current ones, and what it rewrote or skipped, by line.
// Only a rewrite that cannot change what the program does is made:
//
//   - a hook written as a property (a workflow's `step_end: (step) -> {...}`,
//     a router's `select:`, an agent's `before:`/`after:`/`system_prompt:`)
//     becomes its `on <event>(...) { ... }` handler;
//   - `description: "..."` of a workflow, alias, agent or router becomes the
//     `///` lines above the declaration;
//   - `Router.delegate(...)` becomes `Router.run(...)`;
//   - `wait xs timeout: 30s on_error: "collect"` loses the colon and takes
//     the `collect` clause;
//   - a workflow's `checkpoint: { ... }`, which is ignored, is removed;
//   - `not_equal(...)` becomes `are_not_equal(...)` and `fs.list(...)`
//     becomes `dir.list(...)`: each pair is one operation under two names.
//
// `repeat:`, `context:` and `spawn: { max_concurrency }` are not rewritten:
// where their replacement goes is the author's choice. Each edit replaces
// only the bytes of what it rewrites, so comments and layout stay. The
// result is parsed and linted before it is returned: if it does not parse,
// or has an error the source did not, Fix returns an error and src is to be
// left as it was. path is used to resolve imports (a router declared in
// another file) and is never written.
func Fix(path, src string) (string, []Rewrite, error) {
	prog, err := parser.Parse(src)
	if err != nil {
		return src, nil, nil // lint reports the parse error
	}
	toks, err := parser.Tokens(src)
	if err != nil {
		return src, nil, nil
	}
	f := &fixer{src: src, toks: toks}
	f.hooks(prog)
	f.descriptions(prog)
	f.checkpoints(prog)
	f.waits(prog)
	f.twins()
	// Imports are resolved on a second parse: merging shares and stamps
	// nodes, and the positions read above are this file's own.
	if again, err := parser.Parse(src); err == nil {
		merged, _ := mergeImports(path, again, nil)
		f.delegates(merged)
	}
	out, applied := f.apply()
	if out == src {
		return src, applied, nil
	}
	if _, err := parser.Parse(out); err != nil {
		return src, nil, fmt.Errorf("%s: the rewritten source does not parse (%v); nothing was changed", path, err)
	}
	before := map[string]bool{}
	for _, finding := range Source(path, src) {
		if !finding.IsWarning() {
			before[finding.Message] = true
		}
	}
	for _, finding := range Source(path, out) {
		if !finding.IsWarning() && !before[finding.Message] {
			return src, nil, fmt.Errorf("%s: the rewritten source has an error the original did not (%s); nothing was changed", path, finding.Message)
		}
	}
	return out, applied, nil
}

// textEdit replaces src[start:end] with text; an edit group is applied
// whole or not at all.
type textEdit struct {
	start, end int
	text       string
}

type fixGroup struct {
	line    int
	message string
	edits   []textEdit
}

type fixer struct {
	src     string
	toks    []parser.Token
	groups  []fixGroup
	skipped []Rewrite
}

func (f *fixer) add(line int, message string, edits ...textEdit) {
	f.groups = append(f.groups, fixGroup{line: line, message: message, edits: edits})
}

func (f *fixer) skip(line int, message string) {
	f.skipped = append(f.skipped, Rewrite{Line: line, Message: message, Skipped: true})
}

// apply makes every group whose edits overlap no earlier group's, and
// returns the new source with what was done, by line.
func (f *fixer) apply() (string, []Rewrite) {
	var taken []textEdit
	overlaps := func(e textEdit) bool {
		for _, t := range taken {
			if e.start < t.end && t.start < e.end {
				return true
			}
			// Two insertions at one point would have no defined order.
			if e.start == e.end && t.start == t.end && e.start == t.start {
				return true
			}
		}
		return false
	}
	out := append([]Rewrite(nil), f.skipped...)
	for _, g := range f.groups {
		clash := false
		for _, e := range g.edits {
			if overlaps(e) {
				clash = true
			}
		}
		if clash {
			out = append(out, Rewrite{Line: g.line, Message: g.message + " — not rewritten: it overlaps another rewrite; run --fix again", Skipped: true})
			continue
		}
		taken = append(taken, g.edits...)
		out = append(out, Rewrite{Line: g.line, Message: g.message})
	}
	sort.SliceStable(taken, func(i, j int) bool { return taken[i].start > taken[j].start })
	src := f.src
	for _, e := range taken {
		src = src[:e.start] + e.text + src[e.end:]
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Line < out[j].Line })
	return src, out
}

// span is the tokens of the node from pos to end (the first token past it).
func (f *fixer) span(pos, end lexer.Position) []parser.Token {
	var out []parser.Token
	for _, t := range f.toks {
		if t.Offset >= pos.Offset && t.Offset < end.Offset {
			out = append(out, t)
		}
	}
	return out
}

func isPunct(t parser.Token, v string) bool { return t.Kind == "Punct" && t.Value == v }

// hookHead reads the head of a property written `name: (params) -> body`
// from its tokens: the parameter text as written and the offset its body
// starts at. ok is false for any other shape.
func (f *fixer) hookHead(toks []parser.Token) (params string, body int, ok bool) {
	if len(toks) < 6 || toks[0].Kind != "Ident" || !isPunct(toks[1], ":") || !isPunct(toks[2], "(") {
		return "", 0, false
	}
	depth := 0
	for i := 2; i < len(toks)-2; i++ {
		switch {
		case isPunct(toks[i], "("):
			depth++
		case isPunct(toks[i], ")"):
			depth--
		}
		if depth == 0 {
			if !isPunct(toks[i+1], "->") {
				return "", 0, false
			}
			return strings.TrimSpace(f.src[toks[2].End():toks[i].Offset]), toks[i+2].Offset, true
		}
	}
	return "", 0, false
}

var declaresResult = regexp.MustCompile(`\b(var|const)\s+result\b`)

// hook rewrites one property-spelled hook into `on <event>[(params)] {...}`.
// owner names the declaration for the message; implicitResult is set for an
// agent's `after`, whose zero-parameter lambda reads the response as
// `result`: the handler then takes it as its parameter, under that name.
func (f *fixer) hook(owner string, prop *ast.Property, implicitResult bool) {
	lambda, isLambda := ast.LambdaValue(prop.Value)
	toks := f.span(prop.Pos, prop.EndPos)
	params, body, ok := f.hookHead(toks)
	if !isLambda || !ok {
		f.skip(prop.Pos.Line, fmt.Sprintf("%s: `%s:` is not written as a lambda literal — rewrite it by hand as `on %s ... { ... }`", owner, prop.Name, prop.Name))
		return
	}
	end := toks[len(toks)-1].End()
	if implicitResult && params == "" {
		if declaresResult.MatchString(f.src[body:end]) {
			f.skip(prop.Pos.Line, fmt.Sprintf("%s: `after:` declares its own `result` — rewrite it by hand as `on after(<name>) { ... }`", owner))
			return
		}
		params = "result"
	}
	head := "on " + prop.Name
	if params != "" {
		head += "(" + params + ")"
	}
	message := fmt.Sprintf("%s: `%s: (...) -> ...` → `%s { ... }`", owner, prop.Name, head)
	if lambda.Block != nil || (lambda.Body == nil && f.src[body] == '{') {
		f.add(prop.Pos.Line, message, textEdit{prop.Pos.Offset, body, head + " "})
		return
	}
	// An expression body keeps its value: `-> expr` is `{ return expr }`.
	f.add(prop.Pos.Line, message,
		textEdit{prop.Pos.Offset, body, head + " { return "},
		textEdit{end, end, " }"})
}

func (f *fixer) hooks(prog *ast.Program) {
	for _, d := range prog.Decls {
		switch {
		case d.Pipeline != nil:
			for _, m := range d.Pipeline.Body {
				if m.Prop == nil || m.Prop.On {
					continue
				}
				if _, isHook := hookParamTypes[m.Prop.Name]; isHook {
					f.hook(fmt.Sprintf("%s %q", pipelineKind(d.Pipeline), d.Pipeline.Name), m.Prop, false)
				}
			}
		case d.Router != nil:
			for _, p := range d.Router.Props {
				if p.Name == "select" && !p.On {
					f.hook(fmt.Sprintf("router %q", d.Router.Name), p, false)
				}
			}
		}
	}
	// Agents by reflection: an inline one (a fallback, a decider) has hooks
	// too.
	agentType := reflect.TypeOf(&ast.Agent{})
	seen := map[*ast.Agent]bool{}
	var walk func(v reflect.Value)
	walk = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.Ptr:
			if v.IsNil() {
				return
			}
			if v.Type() == agentType {
				a := v.Interface().(*ast.Agent)
				if seen[a] {
					return
				}
				seen[a] = true
				name := a.Name
				if name == "" {
					name = "<inline>"
				}
				for _, p := range a.Props {
					if _, isHook := ast.AgentHookNamed(p.Name); isHook && !p.On {
						f.hook(fmt.Sprintf("agent %q", name), p, p.Name == "after")
					}
				}
			}
			walk(v.Elem())
		case reflect.Interface:
			if !v.IsNil() {
				walk(v.Elem())
			}
		case reflect.Slice:
			for i := 0; i < v.Len(); i++ {
				walk(v.Index(i))
			}
		case reflect.Struct:
			for i := 0; i < v.NumField(); i++ {
				if v.Type().Field(i).IsExported() {
					walk(v.Field(i))
				}
			}
		}
	}
	walk(reflect.ValueOf(prog))
}

// lineStart is the offset of the first byte of the line holding offset.
func (f *fixer) lineStart(offset int) int {
	return strings.LastIndexByte(f.src[:offset], '\n') + 1
}

// removal is the edit that deletes the property whose tokens are toks: its
// whole lines when nothing else is on them, else just its text and the
// spaces after it.
func (f *fixer) removal(toks []parser.Token) textEdit {
	start, end := toks[0].Offset, toks[len(toks)-1].End()
	ls := f.lineStart(start)
	le := end
	for le < len(f.src) && (f.src[le] == ' ' || f.src[le] == '\t' || f.src[le] == '\r') {
		le++
	}
	if strings.TrimSpace(f.src[ls:start]) == "" && (le == len(f.src) || f.src[le] == '\n') {
		if le < len(f.src) {
			le++
		}
		return textEdit{ls, le, ""}
	}
	return textEdit{start, le, ""}
}

// docLines is text as the `///` lines that read back as exactly text
// (parser.paragraphsAbove joins a paragraph's lines with a space and
// paragraphs with a blank line). ok is false when no such lines exist: a
// single line break, or space at either end, would not survive.
func docLines(text, indent string) (string, bool) {
	if text == "" || strings.TrimSpace(text) != text {
		return "", false
	}
	var b strings.Builder
	for i, para := range strings.Split(text, "\n\n") {
		if para == "" || strings.TrimSpace(para) != para || strings.Contains(para, "\n") || strings.Join(strings.Fields(para), " ") != para {
			return "", false
		}
		if i > 0 {
			b.WriteString(indent + "///\n")
		}
		b.WriteString(indent + "/// " + para + "\n")
	}
	return b.String(), true
}

// description moves a `description: "..."` property to `///` lines above
// the declaration at declPos, which has no such lines yet (doc is "").
func (f *fixer) description(owner string, declPos lexer.Position, doc string, props []*ast.Property) {
	for _, p := range props {
		if p.Name != "description" {
			continue
		}
		text, isString := ast.StringValue(p.Value)
		ls := f.lineStart(declPos.Offset)
		indent := f.src[ls:declPos.Offset]
		lines, fits := docLines(text, indent)
		switch {
		case doc != "":
			f.skip(p.Pos.Line, fmt.Sprintf("%s: it has `///` lines and `description:` — remove the one that does not apply", owner))
		case !isString || !fits || strings.TrimSpace(indent) != "":
			f.skip(p.Pos.Line, fmt.Sprintf("%s: `description:` cannot be written as `///` lines word for word — rewrite it by hand", owner))
		default:
			f.add(p.Pos.Line, fmt.Sprintf("%s: `description: \"...\"` → `///` above the declaration", owner),
				textEdit{ls, ls, lines}, f.removal(f.span(p.Pos, p.EndPos)))
		}
		return
	}
}

func (f *fixer) descriptions(prog *ast.Program) {
	for _, d := range prog.Decls {
		switch {
		case d.Pipeline != nil && !d.Pipeline.Partial:
			var props []*ast.Property
			for _, m := range d.Pipeline.Body {
				if m.Prop != nil {
					props = append(props, m.Prop)
				}
			}
			f.description(fmt.Sprintf("%s %q", pipelineKind(d.Pipeline), d.Pipeline.Name), d.Pos, d.Pipeline.Doc, props)
		case d.Alias != nil:
			f.description(fmt.Sprintf("%s %q", d.Alias.Kind, d.Alias.Name), d.Pos, d.Alias.Doc, d.Alias.Props)
		case d.Agent != nil:
			f.description(fmt.Sprintf("agent %q", d.Agent.Name), d.Pos, d.Agent.Doc, d.Agent.Props)
		case d.Router != nil:
			f.description(fmt.Sprintf("router %q", d.Router.Name), d.Pos, d.Router.Doc, d.Router.Props)
		}
	}
}

func (f *fixer) checkpoints(prog *ast.Program) {
	for _, d := range prog.Decls {
		if d.Pipeline == nil {
			continue
		}
		for _, m := range d.Pipeline.Body {
			if m.Prop != nil && m.Prop.Name == "checkpoint" {
				f.add(m.Prop.Pos.Line, fmt.Sprintf("%s %q: `checkpoint: { ... }` removed — it is ignored: every run is checkpointed", pipelineKind(d.Pipeline), d.Pipeline.Name),
					f.removal(f.span(m.Prop.Pos, m.Prop.EndPos)))
			}
		}
	}
}

// waits drops the colon of `timeout: 30s` and turns `on_error: "collect"`
// into the `collect` clause, in every wait statement.
func (f *fixer) waits(prog *ast.Program) {
	walkStatements(reflect.ValueOf(prog), func(s *ast.Statement) {
		if s.Wait == nil {
			return
		}
		toks := f.span(s.Pos, s.EndPos)
		depth := 0
		for i := 0; i+1 < len(toks); i++ {
			t := toks[i]
			switch {
			case isPunct(t, "("), isPunct(t, "["), isPunct(t, "{"):
				depth++
			case isPunct(t, ")"), isPunct(t, "]"), isPunct(t, "}"):
				depth--
			}
			if depth != 0 || t.Kind != "Ident" || !isPunct(toks[i+1], ":") {
				continue
			}
			switch {
			case t.Value == "timeout":
				f.add(t.Line, "wait: `timeout: <duration>` → `timeout <duration>`", textEdit{t.End(), toks[i+1].End(), ""})
			case t.Value == "on_error" && i+2 < len(toks) && toks[i+2].Kind == "String" && toks[i+2].Value == `"collect"`:
				f.add(t.Line, "wait: `on_error: \"collect\"` → `collect`", textEdit{t.Offset, toks[i+2].End(), "collect"})
			}
		}
	})
}

// twins renames the two calls that have a second name for the same
// operation: the assertion `not_equal(` and the native op `fs.list(`.
func (f *fixer) twins() {
	for i := 0; i+1 < len(f.toks); i++ {
		t := f.toks[i]
		if t.Kind != "Ident" || (i > 0 && (isPunct(f.toks[i-1], ".") || isPunct(f.toks[i-1], "?."))) {
			continue
		}
		switch {
		case t.Value == "not_equal" && isPunct(f.toks[i+1], "("):
			f.add(t.Line, "`not_equal(...)` → `are_not_equal(...)`", textEdit{t.Offset, t.End(), "are_not_equal"})
		case t.Value == "fs" && i+3 < len(f.toks) && isPunct(f.toks[i+1], ".") && f.toks[i+2].Kind == "Ident" && f.toks[i+2].Value == "list" && isPunct(f.toks[i+3], "("):
			f.add(t.Line, "`fs.list(...)` → `dir.list(...)`", textEdit{t.Offset, t.End(), "dir"})
		}
	}
}

// delegates renames `Router.delegate(` to `Router.run(` wherever the name
// before the dot is a router of merged — the file with its imports.
func (f *fixer) delegates(merged *ast.Program) {
	for i := 0; i+3 < len(f.toks); i++ {
		name, dot, member, paren := f.toks[i], f.toks[i+1], f.toks[i+2], f.toks[i+3]
		if name.Kind != "Ident" || !isPunct(dot, ".") || member.Kind != "Ident" || member.Value != "delegate" || !isPunct(paren, "(") {
			continue
		}
		if i > 0 && (isPunct(f.toks[i-1], ".") || isPunct(f.toks[i-1], "?.")) {
			continue // a member of something else that happens to share the name
		}
		if _, ok := findRouter(merged, resolveName(merged, name.Value)); !ok {
			continue
		}
		f.add(member.Line, fmt.Sprintf("`%s.delegate(...)` → `%s.run(...)`", name.Value, name.Value),
			textEdit{member.Offset, member.End(), "run"})
	}
}
