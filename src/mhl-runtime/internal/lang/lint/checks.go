package lint

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/alecthomas/participle/v2/lexer"

	"github.com/mh-language/mhl-core-runtime/internal/extension"
	"github.com/mh-language/mhl-core-runtime/internal/extension/official"
	"github.com/mh-language/mhl-core-runtime/internal/features/prompt"
	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
	"github.com/mh-language/mhl-core-runtime/internal/lang/types"
)

// checkAgentCalls statically mirrors the agent/memory-call checks that
// internal/engine/interpreter.RunStep performs at run time. The runtime now
// executes if/while/try for real (a step-scoped variable environment backs
// var/assign — see internal/engine/interpreter/eval.go), so lint recurses into those
// blocks too instead of skipping them, mirroring that change.
func checkAgentCalls(file string, prog *ast.Program, aliases map[string]types.Type) []Finding {
	var findings []Finding
	for _, decl := range prog.Decls {
		if decl.Pipeline == nil {
			continue
		}
		// A `partial` pipeline resolved without enough of its fragments to
		// carry exactly one `entry step` (see ast.Step.Entry, mergePartials)
		// is known-incomplete: its step bodies reference vars/inputs
		// declared in a sibling fragment this lint pass never saw, so
		// checking them here would be nothing but false "undefined
		// variable" positives — the same reasoning mergePartialGroup
		// already applies to its own entry-count Finding. Full validation
		// happens once the file that actually assembles the fragments
		// together is linted.
		if decl.Pipeline.Partial && decl.Pipeline.EntryStepCount() != 1 {
			continue
		}
		pipelineInputs := pipelineInputTypes(decl.Pipeline, aliases)
		pipelineVars := collectPipelineVarNames(prog, decl.Pipeline)
		pipelineMemVars := collectPipelineMemNames(prog, decl.Pipeline)
		for _, member := range decl.Pipeline.Body {
			// A `parallel` group's branch steps are checked exactly like
			// plain steps — the runtime runs them through the same RunStep.
			steps := pipelineMemberSteps(member)
			for _, step := range steps {
				// A pipeline-level `input`, `var`, or `mem` is a valid
				// plain-assignment target inside any of that pipeline's steps
				// too — see interpreter.execAssign's pipelineEnv and mem
				// fallbacks — so all three must count as "declared" here the
				// same way a step's own `var` does, or this would
				// false-positive "undefined variable" on every step that
				// mutates one. Seeded fresh per step (a real copy, not a
				// shared reference): a step-local var/mem downgrade must not
				// leak into another step's belief about the same
				// pipeline-level binding.
				seed := make(map[string]types.Type, len(pipelineInputs)+len(pipelineVars)+len(pipelineMemVars))
				for name, t := range pipelineInputs {
					seed[name] = t
				}
				for name, t := range pipelineVars {
					seed[name] = t
				}
				for name, t := range pipelineMemVars {
					seed[name] = t
				}
				// The read-only identifier `context` resolves to an object inside
				// every step (this run's session metadata); a `context:` block only
				// adds `context.vars` on top. See interpreter.isContextRef.
				seed["context"] = types.Object
				groupScope(member, step, seed)
				declared := collectVarNames(prog, step.Body, seed, nil)
				findings = append(findings, checkStatements(file, prog, step.Body, declared, nil, aliases)...)
			}
		}
	}
	return findings
}

// checkParallelGroups statically enforces the rules a `parallel` group's
// atomic-checkpoint / concurrent-branch model depends on, mirroring the
// guards runtime.Runner.Run applies at run time:
//   - every step name in a pipeline is unique (a `parallel` branch step
//     and a group's own name included) — findStep/goto resolve a name to
//     the first match, so a duplicate is silently ambiguous;
//   - `goto` is not used from inside a branch step, and does not target a
//     step that lives inside a group (either would need the pipeline state
//     machine to jump into or out of a barrier) — the group itself, by its
//     name, is a valid target: the whole group runs;
//   - `break` is not used from inside a branch step (it unwinds the whole
//     pipeline/loop — meaningless from one concurrent branch).
func checkParallelGroups(file string, prog *ast.Program) []Finding {
	var findings []Finding
	for _, decl := range prog.Decls {
		if decl.Pipeline == nil {
			continue
		}

		// Which step names belong to a parallel group, and every step name
		// seen so far (for the uniqueness check).
		inGroup := map[string]bool{}
		seen := map[string]bool{}
		for _, m := range decl.Pipeline.Body {
			switch {
			case m.Step != nil:
				if seen[m.Step.Name] {
					findings = append(findings, Finding{File: fileAt(file, m.Step.Pos), Line: stepLine(m.Step), Column: 1,
						Message: fmt.Sprintf("pipeline %q declares more than one step named %q", decl.Pipeline.Name, m.Step.Name)})
				}
				seen[m.Step.Name] = true
			case m.Parallel != nil:
				// The group's own name is a goto target, so it shares the
				// step namespace.
				if seen[m.Parallel.Name] {
					findings = append(findings, Finding{File: fileAt(file, m.Parallel.Pos), Line: m.Parallel.Pos.Line, Column: m.Parallel.Pos.Column,
						Message: fmt.Sprintf("pipeline %q declares more than one step or parallel group named %q", decl.Pipeline.Name, m.Parallel.Name)})
				}
				seen[m.Parallel.Name] = true
				for _, s := range m.Parallel.Steps {
					inGroup[s.Name] = true
					if seen[s.Name] {
						findings = append(findings, Finding{File: fileAt(file, m.Parallel.Pos), Line: m.Parallel.Pos.Line, Column: m.Parallel.Pos.Column,
							Message: fmt.Sprintf("pipeline %q declares more than one step named %q", decl.Pipeline.Name, s.Name)})
					}
					seen[s.Name] = true
				}
			}
		}

		for _, m := range decl.Pipeline.Body {
			// `goto <T>` anywhere in the pipeline may not target a grouped step.
			steps := pipelineMemberSteps(m)
			branch := m.Parallel != nil
			for _, step := range steps {
				// A group's merge runs after the barrier, so it may leave the
				// group with a goto like a plain step; a branch may not.
				where, merge := "", isMergeStep(m, step)
				if branch {
					where = fmt.Sprintf("a parallel group (step %q of group %q)", step.Name, m.Parallel.Name)
					if merge {
						where = fmt.Sprintf("the merge of parallel group %q", m.Parallel.Name)
					}
				}
				walkGotoBreak(step.Body, func(target string, isBreak bool, pos lexer.Position) {
					switch {
					case isBreak && branch:
						findings = append(findings, Finding{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
							Message: "`break` cannot be used inside " + where})
					case !isBreak && branch && !merge:
						findings = append(findings, Finding{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
							Message: "`goto` cannot be used inside " + where})
					case !isBreak && inGroup[target]:
						findings = append(findings, Finding{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
							Message: fmt.Sprintf("`goto %s` targets a step inside a parallel group", target)})
					}
				})
			}
		}
	}
	return findings
}

// checkAgentProperties flags any property in an `agent { ... }` body — a
// top-level agent or an inline `fallback: [agent { ... }]` literal — whose
// name the runtime does not read, so a typo or a docs-only field
// (`api_key`, `system_instructions`) fails `mhl lint` instead of
// being silently dropped.
func checkAgentProperties(file string, prog *ast.Program, aliases map[string]types.Type) []Finding {
	var findings []Finding
	seen := map[*ast.Agent]bool{}
	var check func(a *ast.Agent)
	check = func(a *ast.Agent) {
		if a == nil || seen[a] {
			return
		}
		seen[a] = true
		name := a.Name
		if name == "" {
			name = "<inline>"
		}
		findings = append(findings, checkAgentHookSpelling(file, name, a)...)
		for _, p := range a.Props {
			if !ast.IsAgentProperty(p.Name) && !p.On {
				findings = append(findings, Finding{File: fileAt(file, p.Pos), Line: p.Pos.Line, Column: p.Pos.Column,
					Message: fmt.Sprintf("agent %q: unknown property %q — the runtime reads only %s", name, p.Name, ast.AgentPropertyList())})
			}
			findings = append(findings, checkAgentPlaceholders(file, name, a, p)...)
		}
		findings = append(findings, checkAgentTimeout(file, name, a)...)
		findings = append(findings, checkAgentSubprocess(file, name, a)...)
		findings = append(findings, checkAgentInputs(file, prog, aliases, name, a)...)
		findings = append(findings, checkAgentGuard(file, prog, name, a)...)
		findings = append(findings, checkAgentModel(file, prog, name, a)...)
		if refs, err := ast.AgentFallbackRefs(a); err == nil {
			for _, r := range refs {
				check(r.Inline)
			}
		}
	}
	for _, decl := range prog.Decls {
		if decl.Agent != nil {
			check(decl.Agent)
		}
		if decl.Router != nil {
			if ref, ok, err := ast.RouterDeciderRef(decl.Router); ok && err == nil {
				check(ref.Inline)
			}
		}
	}
	return findings
}

// checkAgentSkillsProperty flags a top-level agent that declares a
// non-empty `skills: [...]` allow-list but no `system_prompt` hook to
// receive them — the only place composed skill instructions can reach the
// outgoing request (runAgentSystemPromptHook, agent_hooks.go). Without this,
// selecting a skill at a call site would silently have no effect on the
// request actually sent, the one failure mode this feature must never allow
// to pass quietly. Only top-level named agents are checked: an inline
// `fallback: [agent {...}]` literal is never itself the target of
// `.run(skills: ...)` — runAgent composes with the *called* agent's
// system_prompt exactly once, before any fallback leg, and every leg
// (retried primary or fallback) reuses that same already-composed prompt —
// so a fallback agent's own skills/system_prompt properties, if any, are
// simply never consulted.
func checkAgentSkillsProperty(file string, prog *ast.Program) []Finding {
	var findings []Finding
	for _, decl := range prog.Decls {
		if decl.Agent == nil {
			continue
		}
		a := decl.Agent
		skills, err := ast.AgentSkillRefs(a)
		if err != nil {
			findings = append(findings, Finding{File: fileAt(file, a.Pos), Line: a.Pos.Line, Column: a.Pos.Column, Message: err.Error()})
			continue
		}
		if len(skills) == 0 {
			continue
		}
		if _, ok := agentHookLambda(a, "system_prompt"); !ok {
			findings = append(findings, Finding{File: fileAt(file, a.Pos), Line: a.Pos.Line, Column: a.Pos.Column,
				Message: fmt.Sprintf("agent %q: declares skills but no system_prompt to receive them — add `on system_prompt(skills, prompt) { ... }`", a.Name)})
		}
	}
	return findings
}

// agentHookLambda reads an agent's before/after/system_prompt-shaped
// property as a lambda literal, for static checks that need to look inside
// the body (checkAgentSkillsProperty, checkAgentSystemPromptBody) without
// going through full expression evaluation — the same graceful-degradation
// shape ast.LambdaValue already has: ok is false for anything else,
// including a variable that merely holds a lambda at runtime.
func agentHookLambda(a *ast.Agent, propName string) (*ast.Lambda, bool) {
	for _, p := range a.Props {
		if p.Name == propName {
			return ast.LambdaValue(p.Value)
		}
	}
	return nil, false
}

// checkAgentSystemPromptBody statically walks an agent's `system_prompt:
// (skills, prompt) -> {...}` hook body the same way checkRouterSelectBody
// walks a router's `select` hook — reusing collectVarNames/checkStatements
// with the hook's own two parameters seeded as known variables. This is
// what lets a `nameof(Biling)` typo inside system_prompt be caught at `mhl
// lint` time instead of only at the first `.run(skills: ...)` call that
// reaches it. Only the common, literal `(skills, prompt) -> ...`/`(skills,
// prompt) -> { ... }` shape is walked (ast.LambdaValue); a system_prompt
// written some other way (e.g. a variable holding a lambda) is left
// unchecked here, the same graceful degradation every other static-AST
// reader in this codebase already has.
func checkAgentSystemPromptBody(file string, prog *ast.Program, aliases map[string]types.Type) []Finding {
	var findings []Finding
	for _, decl := range prog.Decls {
		if decl.Agent == nil {
			continue
		}
		lambda, ok := agentHookLambda(decl.Agent, "system_prompt")
		if !ok {
			continue
		}
		seed := map[string]types.Type{}
		if len(lambda.Params) == 2 {
			seed[lambda.Params[0].Name] = types.ArrayOf(types.Any)
			seed[lambda.Params[1].Name] = types.String
		}
		if lambda.Body != nil {
			findings = append(findings, checkExprCall(file, prog, decl.Agent.Pos, lambda.Body, seed, nil, aliases)...)
			continue
		}
		if lambda.Block == nil {
			continue
		}
		declared := collectVarNames(prog, lambda.Block, seed, nil)
		findings = append(findings, checkStatements(file, prog, lambda.Block, declared, nil, aliases)...)
	}
	return findings
}

// knownRouterProperties is the allow-list of bare `name: ...` properties a
// `router` body may carry, shared with the interpreter and the LSP via
// ast.RouterBodyProperties (the single source of truth) — derived the same
// way checkPipelineProperties's knownPipelineProperties is (agent properties
// likewise come from ast.IsAgentProperty).
var knownRouterProperties = ast.RouterBodyPropertyNames()

// knownRouterPropertyList is the same set as a stable, comma-joined string
// for the diagnostic message.
var knownRouterPropertyList = func() string {
	names := make([]string, len(ast.RouterBodyProperties))
	for i, p := range ast.RouterBodyProperties {
		names[i] = p.Name
	}
	return strings.Join(names, ", ")
}()

// checkRouterProperties flags any property in a `router { ... }` body whose
// name the runtime does not read, matching checkPipelineProperties.
func checkRouterProperties(file string, prog *ast.Program) []Finding {
	var findings []Finding
	for _, decl := range prog.Decls {
		if decl.Router == nil {
			continue
		}
		for _, p := range decl.Router.Props {
			// An `on <event>` hook is checkRouterHookSpelling's.
			if knownRouterProperties[p.Name] || p.On {
				continue
			}
			findings = append(findings, Finding{File: fileAt(file, p.Pos), Line: p.Pos.Line, Column: p.Pos.Column,
				Message: fmt.Sprintf("router %q: unknown property %q — the runtime reads only %s", decl.Router.Name, p.Name, knownRouterPropertyList)})
		}
	}
	return findings
}

// checkRouterAgentRefs flags a router's `agents: [...]` entry that doesn't
// name a declared agent, mirroring the fallback-ref check inside
// checkExprCallShape.
func checkRouterAgentRefs(file string, prog *ast.Program) []Finding {
	var findings []Finding
	for _, decl := range prog.Decls {
		if decl.Router == nil {
			continue
		}
		names, err := ast.RouterAgentRefs(decl.Router)
		if err != nil {
			findings = append(findings, Finding{File: fileAt(file, decl.Router.Pos), Line: decl.Router.Pos.Line, Column: decl.Router.Pos.Column, Message: err.Error()})
			continue
		}
		for _, name := range names {
			if _, ok := findAgent(prog, name); ok {
				continue
			}
			// An entry may be another router, which decides in turn.
			if _, ok := findRouter(prog, name); ok {
				continue
			}
			findings = append(findings, Finding{File: fileAt(file, decl.Router.Pos), Line: decl.Router.Pos.Line, Column: decl.Router.Pos.Column,
				Message: fmt.Sprintf("router %q: agent %q is not declared", decl.Router.Name, name)})
		}
		if path := routerCycle(prog, decl.Router, nil); path != nil {
			findings = append(findings, Finding{File: fileAt(file, decl.Router.Pos), Line: decl.Router.Pos.Line, Column: decl.Router.Pos.Column,
				Message: fmt.Sprintf("router %q routes back to itself (%s) — a router listed in `agents` must not lead back here", decl.Router.Name, strings.Join(path, " -> "))})
		}
	}
	return findings
}

// routerCycle returns the path of routers that leads from router back to
// itself through `agents:` entries (router's name first and last), or nil.
// via is the routers already on the path.
func routerCycle(prog *ast.Program, router *ast.Router, via []string) []string {
	via = append(via, router.Name)
	names, err := ast.RouterAgentRefs(router)
	if err != nil {
		return nil
	}
	for _, name := range names {
		sub, ok := findRouter(prog, name)
		if !ok {
			continue
		}
		if sub.Name == via[0] {
			return append(append([]string(nil), via...), sub.Name)
		}
		if contains(via, sub.Name) {
			continue // a cycle that does not pass through via[0]: reported at its own routers
		}
		if path := routerCycle(prog, sub, via); path != nil {
			return path
		}
	}
	return nil
}

// checkRouterDecidable flags a router that declares neither a `select` hook
// nor a `decider` — with neither, `.delegate()` can never resolve an agent,
// so this is caught statically rather than only surfacing as a runtime
// error on the first call. The LLM cascade itself stays optional: a router
// with only `select` (an exhaustive one) is a legitimate, purely
// deterministic router and is not flagged here.
func checkRouterDecidable(file string, prog *ast.Program) []Finding {
	var findings []Finding
	for _, decl := range prog.Decls {
		if decl.Router == nil {
			continue
		}
		_, hasSelect := ast.RouterSelectExpr(decl.Router)
		if hasSelect || ast.RouterHasDecider(decl.Router) {
			continue
		}
		findings = append(findings, Finding{File: fileAt(file, decl.Router.Pos), Line: decl.Router.Pos.Line, Column: decl.Router.Pos.Column,
			Message: fmt.Sprintf("router %q: declares neither select nor a decider — delegate() can never resolve an agent", decl.Router.Name)})
	}
	return findings
}

// checkRouterDeciderRef flags a router's `decider: ...` property that
// doesn't resolve — a malformed value (ast.RouterDeciderRef's own error), or
// a bare name that isn't a declared agent — mirroring the equivalent
// fallback-ref check for agent's own `fallback: [...]`.
func checkRouterDeciderRef(file string, prog *ast.Program) []Finding {
	var findings []Finding
	for _, decl := range prog.Decls {
		if decl.Router == nil {
			continue
		}
		ref, ok, err := ast.RouterDeciderRef(decl.Router)
		if err != nil {
			findings = append(findings, Finding{File: fileAt(file, decl.Router.Pos), Line: decl.Router.Pos.Line, Column: decl.Router.Pos.Column, Message: err.Error()})
			continue
		}
		if !ok || ref.Inline != nil {
			continue
		}
		if _, found := findAgent(prog, ref.Name); !found {
			findings = append(findings, Finding{File: fileAt(file, decl.Router.Pos), Line: decl.Router.Pos.Line, Column: decl.Router.Pos.Column,
				Message: fmt.Sprintf("router %q: decider agent %q is not declared", decl.Router.Name, ref.Name)})
		}
	}
	return findings
}

// checkRouterSelectBody statically walks a router's select hook — `on
// select(prompt[, call]) { ... }`, or the `on select(prompt) {...}`
// property it is rewritten into — the same way checkToolBlocks walks a tool
// method's, reusing collectVarNames/checkStatements with the hook's own
// parameters seeded as the only known variables: the prompt (a string) and,
// when declared, the call (`{inputs, schema, skills}`,
// interpreter.routerCallInfo). This is what lets a `nameof(Billing)` call
// inside select be validated at `mhl lint` time rather than only at the
// first call that reaches it. Only the literal lambda shape is walked
// (ast.LambdaValue); a select written some other way (e.g. a variable
// holding a lambda) is left unchecked here, same graceful degradation every
// other static-AST reader in this codebase already has.
func checkRouterSelectBody(file string, prog *ast.Program, aliases map[string]types.Type) []Finding {
	var findings []Finding
	for _, decl := range prog.Decls {
		if decl.Router == nil {
			continue
		}
		findings = append(findings, checkRouterHookSpelling(file, decl.Router)...)
		expr, ok := ast.RouterSelectExpr(decl.Router)
		if !ok {
			continue
		}
		lambda, ok := ast.LambdaValue(expr)
		if !ok {
			continue
		}
		seed := map[string]types.Type{}
		if len(lambda.Params) > 0 {
			seed[lambda.Params[0].Name] = types.String
		}
		if len(lambda.Params) == 2 {
			seed[lambda.Params[1].Name] = types.Any
		}
		if lambda.Body != nil {
			findings = append(findings, checkExprCall(file, prog, decl.Router.Pos, lambda.Body, seed, nil, aliases)...)
			continue
		}
		if lambda.Block == nil {
			continue
		}
		declared := collectVarNames(prog, lambda.Block, seed, nil)
		findings = append(findings, checkStatements(file, prog, lambda.Block, declared, nil, aliases)...)
	}
	return findings
}

// checkRouterHookSpelling checks the hooks of one router body. A router has
// one event, `select`: any other `on <event>` is an error, as is a select
// taking more than the prompt and the call, or one written twice (only one
// would run). The property spelling — `on select(prompt) { ... }` — still
// works, with a warning to write it as `on select(prompt) { ... }`.
func checkRouterHookSpelling(file string, router *ast.Router) []Finding {
	var findings []Finding
	at := func(prop *ast.Property, sev Severity, msg string) {
		findings = append(findings, Finding{File: fileAt(file, prop.Pos), Line: prop.Pos.Line, Column: prop.Pos.Column, Severity: sev,
			Message: fmt.Sprintf("router %q: %s", router.Name, msg)})
	}
	selects := 0
	for _, prop := range router.Props {
		if prop.Name != "select" {
			if prop.On {
				at(prop, SeverityError, fmt.Sprintf("`on %s`: not a router event — the only one is select: `on select(prompt) { ... }`", prop.Name))
			}
			continue
		}
		selects++
		if selects == 2 {
			at(prop, SeverityError, "select is declared twice — only one would run; merge them into one `on select(prompt) { ... }`")
		}
		if !prop.On {
			at(prop, SeverityWarning, "`select: (prompt) -> { ... }` is deprecated — write the hook as an event handler: `on select(prompt) { ... }`")
		}
		if lambda, ok := ast.LambdaValue(prop.Value); ok && len(lambda.Params) > 2 {
			at(prop, SeverityError, fmt.Sprintf("select takes the prompt and, optionally, the call (`on select(prompt, call) { ... }`), got %d parameters", len(lambda.Params)))
		}
	}
	return findings
}

// knownPipelineProperties is the allow-list of bare `name: ...` properties a
// `pipeline` / `workflow` body may carry, shared with runtime.PipelineFromAST
// and the LSP via ast.PipelineBodyProperties (the single source of truth).
// `input` / `var` / `mem` / `const` / `step` / `parallel` are distinct body
// members, not Property nodes, so they never reach here.
var knownPipelineProperties = ast.PipelineBodyPropertyNames()

// knownPipelinePropertyList is the same set as a stable, comma-joined string
// for the diagnostic message.
var knownPipelinePropertyList = func() string {
	names := make([]string, len(ast.PipelineBodyProperties))
	for i, p := range ast.PipelineBodyProperties {
		names[i] = p.Name
	}
	return strings.Join(names, ", ")
}()

// checkPipelineProperties flags a bare property in a pipeline/workflow body
// whose name nothing reads — a typo (`checkpont:`) or a docs-only field —
// rather than silently ignoring it, matching checkAgentProperties.
func checkPipelineProperties(file string, prog *ast.Program) []Finding {
	var findings []Finding
	for _, decl := range prog.Decls {
		if decl.Pipeline == nil {
			continue
		}
		for _, m := range decl.Pipeline.Body {
			if m.Prop != nil && m.Prop.Name == "checkpoint" {
				msg := "`checkpoint: { ... }` is deprecated and ignored — every run is checkpointed after each step and stays resumable with --resume for 30 days"
				if checkpointDisabled(m.Prop.Value) {
					msg = "`checkpoint: { enabled: false }` no longer turns checkpointing off — every run is checkpointed after each step (resumable with --resume for 30 days); remove the block"
				}
				findings = append(findings, Finding{File: fileAt(file, m.Prop.Pos), Line: m.Prop.Pos.Line, Column: m.Prop.Pos.Column, Severity: SeverityWarning,
					Message: fmt.Sprintf("%s %q: %s", pipelineKind(decl.Pipeline), decl.Pipeline.Name, msg)})
			}
			if m.Prop != nil && m.Prop.Name == "repeat" {
				findings = append(findings, Finding{File: fileAt(file, m.Prop.Pos), Line: m.Prop.Pos.Line, Column: m.Prop.Pos.Column, Severity: SeverityWarning,
					Message: fmt.Sprintf("%s %q: %s", pipelineKind(decl.Pipeline), decl.Pipeline.Name, repeatDeprecation(m.Prop.Value))})
			}
			if m.Prop != nil && m.Prop.Name == "spawn" {
				findings = append(findings, Finding{File: fileAt(file, m.Prop.Pos), Line: m.Prop.Pos.Line, Column: m.Prop.Pos.Column, Severity: SeverityWarning,
					Message: fmt.Sprintf("%s %q: `spawn: { max_concurrency }` is deprecated — put the limit on the statement: `spawn xs concurrency N = Agent.run(...) for item in items`", pipelineKind(decl.Pipeline), decl.Pipeline.Name)})
			}
			if m.Prop != nil {
				findings = append(findings, checkHookSpelling(file, decl.Pipeline, m.Prop)...)
			}
			if m.Prop == nil || m.Prop.On || knownPipelineProperties[m.Prop.Name] {
				continue
			}
			findings = append(findings, Finding{File: fileAt(file, m.Prop.Pos), Line: m.Prop.Pos.Line, Column: m.Prop.Pos.Column,
				Message: fmt.Sprintf("%s %q: unknown property %q — the body reads only %s", pipelineKind(decl.Pipeline), decl.Pipeline.Name, m.Prop.Name, knownPipelinePropertyList)})
		}
	}
	return findings
}

// checkpointDisabled reports whether a `checkpoint: { ... }` literal says
// `enabled: false` — the one spelling whose meaning changed when the block
// was deprecated, so its warning names it.
func checkpointDisabled(e *ast.Expr) bool {
	obj := ast.BareObject(e)
	if obj == nil {
		return false
	}
	for _, f := range obj.Fields {
		if f.KeyIdent != nil && *f.KeyIdent == "enabled" || f.KeyStr != nil && *f.KeyStr == "enabled" {
			if b, ok := ast.BoolValue(f.Value); ok && !b {
				return true
			}
		}
	}
	return false
}

// pipelineKind is "workflow" or "pipeline" for a diagnostic prefix.
func pipelineKind(p *ast.Pipeline) string {
	if p.IsWorkflow() {
		return "workflow"
	}
	return "pipeline"
}

// checkPipelineGoto enforces the two static rules on `goto`:
//   - it is only legal inside a `workflow` (a plain `pipeline` runs its steps
//     in declared order, each once — that guarantee is the whole reason the
//     two keywords are separate);
//   - its target must name a step declared in the same declaration — every
//     other cross-reference in the language is caught before `mhl run`, and a
//     typo'd `goto` target should be too, rather than only failing mid-run
//     (runtime.Runner.Run's own "goto target %q is not a step" error).
//
// The parallel-group restrictions on `goto` are checkParallelGroups' job and
// stay there; this check does not re-report them.
func checkPipelineGoto(file string, prog *ast.Program) []Finding {
	var findings []Finding
	for _, decl := range prog.Decls {
		if decl.Pipeline == nil {
			continue
		}
		p := decl.Pipeline
		// A `partial` pipeline resolved without enough fragments to carry
		// exactly one `entry step` is known-incomplete: a route arm or
		// `goto` naming a step this lint pass never saw (because it's
		// declared in a sibling fragment) is not a real typo, just a gap
		// in what's visible from here — see checkAgentCalls' matching
		// guard for the fuller rationale. Every *other* rule in this
		// function (route arity/param shape, `route`/`goto` needing a
		// `workflow`, duplicate route names) is local to what this pass
		// can already see and still applies.
		incomplete := p.Partial && p.EntryStepCount() != 1

		steps := map[string]bool{}
		routes := map[string]*ast.WorkflowRoute{}
		for _, m := range p.Body {
			if m.Route != nil {
				if routes[m.Route.Name] != nil {
					findings = append(findings, Finding{File: fileAt(file, m.Route.Pos), Line: m.Route.Pos.Line, Column: m.Route.Pos.Column, Message: fmt.Sprintf("workflow %q declares more than one route named %q", p.Name, m.Route.Name)})
				}
				routes[m.Route.Name] = m.Route
			}
			for _, s := range pipelineMemberSteps(m) {
				steps[s.Name] = true
			}
			// A `parallel` group is a goto target too, by its own name: the
			// whole group runs. (A branch step inside it is not — see
			// checkParallelGroups.)
			if m.Parallel != nil {
				steps[m.Parallel.Name] = true
			}
			// So is a named stage, by its name: the run enters it at its
			// first member.
			if st := memberStage(m); st != "" {
				steps[st] = true
			}
		}
		for _, route := range routes {
			findings = append(findings, checkRouteArms(file, route)...)
			if !p.IsWorkflow() {
				findings = append(findings, Finding{File: fileAt(file, route.Pos), Line: route.Pos.Line, Column: route.Pos.Column, Message: "`route` is only valid inside a `workflow`"})
			}
			if len(route.Params) != 1 {
				findings = append(findings, Finding{File: fileAt(file, route.Pos), Line: route.Pos.Line, Column: route.Pos.Column, Message: fmt.Sprintf("route %q must declare exactly one match parameter", route.Name)})
			}
			if len(route.Params) == 1 && route.Params[0].Type == nil {
				findings = append(findings, Finding{File: fileAt(file, route.Params[0].Pos), Line: route.Params[0].Pos.Line, Column: route.Params[0].Pos.Column, Message: fmt.Sprintf("route %q parameter %q requires a type", route.Name, route.Params[0].Name)})
			}
			if len(route.Params) == 1 && route.Params[0].Default != nil {
				findings = append(findings, Finding{File: fileAt(file, route.Params[0].Pos), Line: route.Params[0].Pos.Line, Column: route.Params[0].Pos.Column, Message: fmt.Sprintf("route %q parameter cannot have a default", route.Name)})
			}
			for _, arm := range route.Arms {
				if arm.Fail == nil && !steps[arm.Target] && !incomplete {
					findings = append(findings, Finding{File: fileAt(file, arm.Pos), Line: arm.Pos.Line, Column: arm.Pos.Column, Message: fmt.Sprintf("route %q targets step %q, which isn't declared in workflow %q", route.Name, arm.Target, p.Name)})
				}
			}
		}

		for _, m := range p.Body {
			for _, step := range pipelineMemberSteps(m) {
				findings = append(findings, checkGotoMatchArms(file, step.Body, p.IsWorkflow())...)
				walkGotoRouteCalls(step.Body, func(call *ast.GotoStmt, pos lexer.Position) {
					route := routes[call.Target]
					if route == nil {
						if !incomplete {
							findings = append(findings, Finding{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column, Message: fmt.Sprintf("workflow route %q isn't declared in workflow %q", call.Target, p.Name)})
						}
					} else if len(call.Args) != len(route.Params) {
						findings = append(findings, Finding{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column, Message: fmt.Sprintf("route %q expects %d argument(s), got %d", route.Name, len(route.Params), len(call.Args))})
					}
				})
				walkGotoBreak(step.Body, func(target string, isBreak bool, pos lexer.Position) {
					if isBreak {
						return
					}
					if route := routes[target]; route != nil {
						return
					}
					if !p.IsWorkflow() {
						findings = append(findings, Finding{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
							Message: fmt.Sprintf("`goto` is only valid inside a `workflow`; pipeline %q runs its steps in order — change `pipeline` to `workflow`, or restructure the jump", p.Name)})
						return
					}
					if !steps[target] && !incomplete {
						findings = append(findings, Finding{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
							Message: fmt.Sprintf("`goto %s` in workflow %q targets a step that isn't declared in it", target, p.Name)})
					}
				})
			}
		}
	}
	return findings
}

func checkRouteArms(file string, route *ast.WorkflowRoute) []Finding {
	var findings []Finding
	seen := map[string]bool{}
	wildcard := false
	for _, arm := range route.Arms {
		if wildcard {
			findings = append(findings, Finding{File: fileAt(file, arm.Pos), Line: arm.Pos.Line, Column: arm.Pos.Column, Message: "route arm is unreachable: it follows the `_` wildcard"})
		}
		if arm.Wildcard {
			wildcard = true
			continue
		}
		key := patternKey(arm.Pattern)
		if key != "" && seen[key] {
			findings = append(findings, Finding{File: fileAt(file, arm.Pos), Line: arm.Pos.Line, Column: arm.Pos.Column, Message: fmt.Sprintf("duplicate route pattern %s", key)})
		}
		seen[key] = true
	}
	return findings
}

func walkGotoRouteCalls(stmts []*ast.Statement, fn func(*ast.GotoStmt, lexer.Position)) {
	for _, s := range stmts {
		if s == nil {
			continue
		}
		if s.Goto != nil && s.Goto.Called {
			fn(s.Goto, s.Pos)
		}
		switch {
		case s.If != nil:
			walkGotoRouteCalls(s.If.Then, fn)
			walkGotoRouteCalls(s.If.Else, fn)
		case s.While != nil:
			walkGotoRouteCalls(s.While.Body, fn)
		case s.ForIn != nil:
			walkGotoRouteCalls(s.ForIn.Body, fn)
		case s.Try != nil:
			walkGotoRouteCalls(s.Try.Body, fn)
			walkGotoRouteCalls(s.Try.Catch, fn)
			walkGotoRouteCalls(s.Try.Finally, fn)
		}
	}
}

func checkGotoMatchArms(file string, stmts []*ast.Statement, workflow bool) []Finding {
	var findings []Finding
	for _, s := range stmts {
		if s == nil {
			continue
		}
		if m := s.GotoMatch; m != nil {
			if !workflow && len(m.Arms) > 0 && allGotoMatchArmsFail(m) {
				findings = append(findings, Finding{File: fileAt(file, s.Pos), Line: s.Pos.Line, Column: s.Pos.Column, Message: "`goto` is only valid inside a `workflow`"})
			}
			seen := map[string]bool{}
			wildcard := false
			for _, arm := range m.Arms {
				if wildcard {
					findings = append(findings, Finding{File: fileAt(file, arm.Pos), Line: arm.Pos.Line, Column: arm.Pos.Column, Message: "goto match arm is unreachable: it follows the `_` wildcard"})
				}
				if arm.Wildcard {
					wildcard = true
					continue
				}
				key := patternKey(arm.Pattern)
				if key != "" && seen[key] {
					findings = append(findings, Finding{File: fileAt(file, arm.Pos), Line: arm.Pos.Line, Column: arm.Pos.Column, Message: fmt.Sprintf("duplicate goto match pattern %s", key)})
				}
				seen[key] = true
			}
		}
		switch {
		case s.If != nil:
			findings = append(findings, checkGotoMatchArms(file, s.If.Then, workflow)...)
			findings = append(findings, checkGotoMatchArms(file, s.If.Else, workflow)...)
		case s.While != nil:
			findings = append(findings, checkGotoMatchArms(file, s.While.Body, workflow)...)
		case s.ForIn != nil:
			findings = append(findings, checkGotoMatchArms(file, s.ForIn.Body, workflow)...)
		case s.Try != nil:
			findings = append(findings, checkGotoMatchArms(file, s.Try.Body, workflow)...)
			findings = append(findings, checkGotoMatchArms(file, s.Try.Catch, workflow)...)
			findings = append(findings, checkGotoMatchArms(file, s.Try.Finally, workflow)...)
		}
	}
	return findings
}

func allGotoMatchArmsFail(m *ast.GotoMatchStmt) bool {
	for _, arm := range m.Arms {
		if arm.Fail == nil {
			return false
		}
	}
	return true
}

// pipelineMemberSteps returns the step(s) a pipeline body member contributes
// — one for a plain `step`, all branches for a `parallel` group (and its
// merge, as ast.MergeStep — see mergeParam for the name it adds to scope),
// none otherwise.
func pipelineMemberSteps(m *ast.PipelineMember) []*ast.Step {
	switch {
	case m.Step != nil:
		return []*ast.Step{m.Step}
	case m.Parallel != nil:
		if ms := m.Parallel.MergeStep(); ms != nil {
			return append(append([]*ast.Step(nil), m.Parallel.Steps...), ms)
		}
		return m.Parallel.Steps
	default:
		return nil
	}
}

// stepLine reports a step's source line, preferring the `step` keyword's own
// position and falling back to its first statement (then to 1 for an empty
// body with no position at all).
func stepLine(s *ast.Step) int {
	if s.Pos.Line > 0 {
		return s.Pos.Line
	}
	if len(s.Body) > 0 && s.Body[0].Pos.Line > 0 {
		return s.Body[0].Pos.Line
	}
	return 1
}

// walkGotoBreak invokes fn for every `goto` and `break` statement reachable
// in stmts, recursing into if/while/for/try bodies (the same structural,
// non-flow-sensitive traversal collectVarNames uses).
func walkGotoBreak(stmts []*ast.Statement, fn func(target string, isBreak bool, pos lexer.Position)) {
	for _, s := range stmts {
		switch {
		case s.Goto != nil:
			fn(s.Goto.Target, false, s.Pos)
		case s.GotoMatch != nil:
			for _, arm := range s.GotoMatch.Arms {
				if arm.Fail == nil {
					fn(arm.Target, false, arm.Pos)
				}
			}
		case s.Break != nil:
			fn("", true, s.Pos)
		case s.If != nil:
			walkGotoBreak(s.If.Then, fn)
			walkGotoBreak(s.If.Else, fn)
		case s.While != nil:
			walkGotoBreak(s.While.Body, fn)
		case s.ForIn != nil:
			walkGotoBreak(s.ForIn.Body, fn)
		case s.Try != nil:
			walkGotoBreak(s.Try.Body, fn)
			walkGotoBreak(s.Try.Catch, fn)
			walkGotoBreak(s.Try.Finally, fn)
		}
	}
}

// collectPipelineVarNames returns the names (and best statically-known
// type — see mergeVarType) p declares at its own top level with `var`
// (PipelineMember.Var, ast/pipeline.go) — mirrors interpreter.EvalPipelineVars,
// which is what actually seeds them at run time. Deliberately excludes
// `mem` (collectPipelineMemNames, below): checkLoopStopWhen (loop.go) uses
// this one alone specifically because a `mem` reference in stop_when is
// fine — only a `var` one is the footgun that check exists to catch.
func collectPipelineVarNames(prog *ast.Program, p *ast.Pipeline) map[string]types.Type {
	known := map[string]types.Type{}
	for _, member := range p.Body {
		switch {
		case member.Const != nil:
			mergeVarType(known, prog, member.Const.Name, member.Const.Value, nil)
		case member.Var != nil:
			mergeVarType(known, prog, member.Var.Name, member.Var.Value, nil) // no `self` at pipeline scope
		}
	}
	return known
}

// collectPipelineMemNames returns the names (and best statically-known
// type) p declares at its own top level with `mem` (PipelineMember.Mem) —
// mirrors interpreter.PipelineMemInit. Kept separate from
// collectPipelineVarNames (above) rather than folded into it: callers
// that need "every valid pipeline-level assignment target" (checkAgentCalls)
// combine both; checkLoopStopWhen wants var names only. Inferred the same
// way as `var` — only the declared initializer expression's shape matters
// here; `mem`'s get-or-init runtime semantics are irrelevant to a purely
// static reader.
func collectPipelineMemNames(prog *ast.Program, p *ast.Pipeline) map[string]types.Type {
	known := map[string]types.Type{}
	for _, member := range p.Body {
		if member.Mem != nil {
			mergeVarType(known, prog, member.Mem.Name, member.Mem.Value, nil)
		}
	}
	return known
}

// checkToolBlocks statically mirrors internal/engine/interpreter.evalToolCall's Block-body
// execution: it walks every declared `tool` method's Block (the same
// checkStatements/collectVarNames machinery checkAgentCalls uses for
// checkExtensions checks every `extension <kind> <Name>` declaration against
// the spec of the extension serving it (extensionSpec): every property must
// be one the spec declares (extension.CheckDeclared at run time), and a
// literal given to a property that declares Values must be one of them. The rule is the
// extension's own data — an `mcp` server's accepted `protocol:` revisions come
// from the mcp extension's spec, not from the language core — so a new kind,
// or a new revision, needs no edit here. A non-literal value is left to the
// Registry, which applies the same rule to the evaluated value at run time
// (extension.CheckValues). Everything else an extension needs validated it
// validates itself at run time, keeping lint network-free.
func checkExtensions(file string, prog *ast.Program) []Finding {
	var findings []Finding
	for _, decl := range prog.Decls {
		kind, name, props, ok := ast.AsExtension(decl)
		if !ok {
			continue
		}
		spec, ok := extensionSpec(fileAt(file, decl.Extension.Pos), kind, decl.Extension.Provider)
		if !ok {
			if message := missingOfficialPackage(fileAt(file, decl.Extension.Pos), kind, name, decl.Extension.Provider); message != "" {
				pos := decl.Extension.Pos
				findings = append(findings, Finding{
					File: fileAt(file, pos), Line: pos.Line, Column: pos.Column, Severity: SeverityWarning, Message: message,
				})
			}
			continue
		}
		for _, p := range props {
			if p == nil {
				continue
			}
			if message := extensionPropertyProblem(spec, kind, name, p.Name, p.Value); message != "" {
				findings = append(findings, Finding{
					File: fileAt(file, p.Pos), Line: p.Pos.Line, Column: p.Pos.Column, Message: message,
				})
			}
		}
	}
	return findings
}

// extensionPropertyProblem is what is wrong with setting property to value on
// extension kind name, by its spec: a property it does not declare, or a
// literal outside the property's Values. "" when nothing is.
func extensionPropertyProblem(spec extension.DeclarationSpec, kind, name, property string, value *ast.Expr) string {
	ps, declared := spec.Property(property)
	if !declared {
		return extension.UnknownPropertyMessage(kind, name, property, spec)
	}
	if len(ps.Values) == 0 {
		return ""
	}
	if s, isString := ast.StringValue(value); isString {
		if !slices.Contains(ps.Values, s) {
			return extension.ValuesMessage(kind, name, property, s, ps.Values)
		}
	} else if _, literal := ast.LiteralValue(value); literal {
		return extension.NotStringMessage(kind, name, property)
	}
	return ""
}

// missingOfficialPackage is the warning for a declaration no installed
// extension serves when the runtime's official list says what to install
// (official.InstallHint): its `from` id when that is an official package, or
// the official package for its kind (`mcp` → mhl.mcp) when it has no `from`.
// The runtime has no client of its own for any of them, so the declaration
// only works once the project runs the install the message names. A warning,
// not an error: lint sees what is installed where it runs, and the program may
// run where it is. "" when the list has nothing to suggest (a `from` naming
// another package, a kind no single official package serves), and for a
// `from` naming an installed package that serves another kind: the runtime
// reports that mismatch.
func missingOfficialPackage(path, kind, name, provider string) string {
	hint := official.InstallHint(kind, provider)
	switch {
	case hint == "":
		return ""
	case provider == "":
		return fmt.Sprintf("extension %s %s: no installed extension serves kind %q; %s", kind, name, kind, hint)
	case extensionProvider(path, provider):
		return ""
	default:
		return fmt.Sprintf("extension %s %s: no installed extension has id %q; %s", kind, name, provider, hint)
	}
}

// propertyPos returns the position of the named property, or the zero position
// if it is absent.
func propertyPos(props []*ast.Property, name string) lexer.Position {
	for _, p := range props {
		if p != nil && p.Name == name {
			return p.Pos
		}
	}
	return lexer.Position{}
}

// pipeline steps), so a tool method's own agent/memory calls, assigns, and
// return values get checked too. Single-expression Body methods have
// nothing to walk this way — checkExprCall only applies to statement
// positions with a lexer.Position to report against, and ToolMethod has
// none — so those remain unchecked beyond parsing, same as before this.
func checkToolBlocks(file string, prog *ast.Program, aliases map[string]types.Type) []Finding {
	var findings []Finding
	for _, decl := range prog.Decls {
		if decl.Tool == nil {
			continue
		}
		toolNames := map[string]types.Type{}
		for _, member := range decl.Tool.Members {
			if member.Const != nil {
				mergeVarType(toolNames, prog, member.Const.Name, member.Const.Value, decl.Tool)
			} else if member.Var != nil {
				mergeVarType(toolNames, prog, member.Var.Name, member.Var.Value, decl.Tool)
			}
		}
		for _, m := range decl.Tool.Methods {
			params := toolMethodParamTypes(m, aliases)
			for name, typ := range toolNames {
				if _, exists := params[name]; !exists {
					params[name] = typ
				}
			}
			if m.Body != nil {
				// A single-expression body is not walked by checkStatements;
				// still validate any `match` inside it.
				findings = append(findings, checkMatchInExpr(file, prog, m.Body, params, aliases)...)
				continue
			}
			if m.Block == nil {
				continue
			}
			declared := collectVarNames(prog, m.Block, params, decl.Tool)
			findings = append(findings, checkStatements(file, prog, m.Block, declared, decl.Tool, aliases)...)
		}
	}
	return findings
}

// collectVarNames returns every name declared with `var` anywhere in
// statements, recursing into if/while/try bodies. The runtime's variable
// environment (internal/engine/interpreter.Env) is flat and step-scoped, not block-scoped,
// so a `var` anywhere in the step makes that name a valid assign target
// anywhere else in the step. This is a structural approximation, not a
// flow-sensitive one — it can't tell whether the var statement actually
// runs before a given assign at runtime (e.g. one declared inside an `if`
// branch that isn't taken); that's the same kind of approximation the rest
// of lint already makes (see checkExprCall's doc comment).
//
// Beyond names, this also infers each variable's best statically-known
// Type (types.Any when unknown) via mergeVarType — a single, non-flow-
// sensitive forward pass: every branch (If/While/ForIn/Try) is visited
// unconditionally, same as before, and a name's type only ever downgrades
// to Any on conflict/uncertainty, never back to something more specific.
// seed pre-populates the map (e.g. a pipeline's typed `input`s/`var`s/`mem`s
// before a step's own statements run) and may be nil for a fresh map.
func collectVarNames(prog *ast.Program, statements []*ast.Statement, seed map[string]types.Type, selfTool *ast.Tool) map[string]types.Type {
	known := seed
	if known == nil {
		known = map[string]types.Type{}
	}
	var walk func([]*ast.Statement)
	walk = func(stmts []*ast.Statement) {
		for _, s := range stmts {
			switch {
			case s.Var != nil:
				mergeVarType(known, prog, s.Var.Name, s.Var.Value, selfTool)
			case s.Const != nil:
				// A `const` name is a readable binding like `var` — infer its
				// type so a read isn't a false "undefined variable".
				// checkConstReassign separately forbids writing to it.
				mergeVarType(known, prog, s.Const.Name, s.Const.Value, selfTool)
			case s.Spawn != nil:
				// A spawn binds a task handle — no static Type for it, but
				// the name must count as declared so a later `wait s` /
				// `s.result` isn't flagged "undefined". A fan-out
				// (`spawn xs = ... for item in ...`) also introduces its loop
				// variable; like ForIn above, its element type is Any.
				known[s.Spawn.Name] = types.Any
				if s.Spawn.Iterable != nil && s.Spawn.EachVar != "" {
					if _, declared := known[s.Spawn.EachVar]; !declared {
						known[s.Spawn.EachVar] = types.Any
					}
				}
			case s.Assign != nil:
				if name, ok := bareAssignName(s.Assign.Target); ok {
					if _, declared := known[name]; declared {
						mergeVarType(known, prog, name, s.Assign.Value, selfTool)
					}
				}
			case s.If != nil:
				walk(s.If.Then)
				walk(s.If.Else)
			case s.While != nil:
				walk(s.While.Body)
			case s.ForIn != nil:
				if _, declared := known[s.ForIn.VarName]; !declared {
					known[s.ForIn.VarName] = types.Any // element type: out of scope for v1
				}
				walk(s.ForIn.Body)
			case s.Try != nil:
				walk(s.Try.Body)
				if s.Try.ErrName != "" {
					if _, declared := known[s.Try.ErrName]; !declared {
						known[s.Try.ErrName] = types.Any
					}
				}
				walk(s.Try.Catch)
				walk(s.Try.Finally)
			}
		}
	}
	walk(statements)
	return known
}

// selfTool is nil except when statements is a tool method's own Block
// (checkToolBlocks), in which case it's that tool — what a `self.method(...)`
// call inside these statements (or any if/while/try nested within them)
// resolves against, mirroring interpreter.evalToolCall's childCtx.selfTool.
func checkStatements(file string, prog *ast.Program, statements []*ast.Statement, declared map[string]types.Type, selfTool *ast.Tool, aliases map[string]types.Type) []Finding {
	var findings []Finding
	for _, statement := range statements {
		findings = append(findings, checkStatement(file, prog, statement, declared, selfTool, aliases)...)
	}
	return findings
}

func checkStatement(file string, prog *ast.Program, statement *ast.Statement, declared map[string]types.Type, selfTool *ast.Tool, aliases map[string]types.Type) []Finding {
	switch {
	case statement.Var != nil:
		return checkExprCall(file, prog, statement.Pos, statement.Var.Value, declared, selfTool, aliases)
	case statement.Return != nil:
		if statement.Return.Value == nil {
			return nil
		}
		return checkExprCall(file, prog, statement.Pos, statement.Return.Value, declared, selfTool, aliases)
	case statement.Spawn != nil:
		return checkSpawnStmt(file, prog, statement, declared, selfTool, aliases)
	case statement.Wait != nil:
		return checkWaitStmt(file, statement, declared, selfTool)
	case statement.Expr != nil:
		return checkExprCall(file, prog, statement.Pos, statement.Expr.Expr, declared, selfTool, aliases)
	case statement.Assign != nil:
		findings := checkAssignTarget(file, statement, declared, selfTool)
		return append(findings, checkExprCall(file, prog, statement.Pos, statement.Assign.Value, declared, selfTool, aliases)...)
	case statement.If != nil:
		findings := checkExprCall(file, prog, statement.Pos, statement.If.Cond, declared, selfTool, aliases)
		findings = append(findings, checkStatements(file, prog, statement.If.Then, declared, selfTool, aliases)...)
		findings = append(findings, checkStatements(file, prog, statement.If.Else, declared, selfTool, aliases)...)
		return findings
	case statement.While != nil:
		findings := checkExprCall(file, prog, statement.Pos, statement.While.Cond, declared, selfTool, aliases)
		findings = append(findings, checkStatements(file, prog, statement.While.Body, declared, selfTool, aliases)...)
		return findings
	case statement.ForIn != nil:
		findings := checkExprCall(file, prog, statement.Pos, statement.ForIn.Iterable, declared, selfTool, aliases)
		findings = append(findings, checkStatements(file, prog, statement.ForIn.Body, declared, selfTool, aliases)...)
		return findings
	case statement.Try != nil:
		var findings []Finding
		findings = append(findings, checkStatements(file, prog, statement.Try.Body, declared, selfTool, aliases)...)
		findings = append(findings, checkStatements(file, prog, statement.Try.Catch, declared, selfTool, aliases)...)
		findings = append(findings, checkStatements(file, prog, statement.Try.Finally, declared, selfTool, aliases)...)
		return findings
	}
	return nil
}

// checkSpawnStmt mirrors interpreter.execSpawn's static rules: `spawn` is a
// step-only statement, and its right-hand side must be an `<Agent>.run(...)`
// call — which is then validated (known agent, non-empty prompt) exactly
// like a plain `Agent.run(...)` statement.
func checkSpawnStmt(file string, prog *ast.Program, statement *ast.Statement, declared map[string]types.Type, selfTool *ast.Tool, aliases map[string]types.Type) []Finding {
	pos := statement.Pos
	if selfTool != nil {
		return []Finding{{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
			Message: "spawn is only valid inside a pipeline step, not a tool method"}}
	}
	_, _, isRun := agentRunCall(statement.Spawn.Call)
	if !isRun {
		// `<Router>.delegate(...)`, the older spelling of a router's run.
		if _, name, ok := routerDelegateCall(statement.Spawn.Call); ok {
			_, isRun = findRouter(prog, name)
		}
	}
	if !isRun {
		return []Finding{{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
			Message: fmt.Sprintf("spawn %q: right-hand side must be an <Agent>.run(...) or <Router>.run(...) call", statement.Spawn.Name)}}
	}
	var findings []Finding
	if c := statement.Spawn.Concurrency; c != "" {
		if n, err := strconv.Atoi(c); err != nil || n <= 0 {
			findings = append(findings, Finding{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
				Message: fmt.Sprintf("spawn %q: concurrency %q is not a positive integer (e.g. concurrency 2)", statement.Spawn.Name, c)})
		} else if statement.Spawn.Iterable == nil {
			findings = append(findings, Finding{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column, Severity: SeverityWarning,
				Message: fmt.Sprintf("spawn %q: concurrency has no effect on a single spawn — it limits a fan-out (`spawn %s concurrency %s = ... for item in items`)", statement.Spawn.Name, statement.Spawn.Name, c)})
		}
	}
	callScope := declared
	if statement.Spawn.Iterable != nil {
		// The fan-out `for <var> in <expr>` clause: check the iterable, and
		// make <var> visible while the `<Agent>.run(...)` arguments are checked.
		findings = append(findings, checkExprCall(file, prog, pos, statement.Spawn.Iterable, declared, selfTool, aliases)...)
		if statement.Spawn.EachVar != "" {
			callScope = make(map[string]types.Type, len(declared)+1)
			for k, v := range declared {
				callScope[k] = v
			}
			callScope[statement.Spawn.EachVar] = types.Any
		}
	}
	return append(findings, checkExprCall(file, prog, pos, statement.Spawn.Call, callScope, selfTool, aliases)...)
}

// checkWaitStmt mirrors interpreter.execWait's static rules: `wait` is a
// step-only statement and every name it lists must have been introduced in
// this step (by `spawn`, in practice — collectVarNames records the handle
// name).
func checkWaitStmt(file string, statement *ast.Statement, declared map[string]types.Type, selfTool *ast.Tool) []Finding {
	pos := statement.Pos
	if selfTool != nil {
		return []Finding{{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
			Message: "wait is only valid inside a pipeline step, not a tool method"}}
	}
	var findings []Finding
	seen := map[string]bool{}
	for _, name := range statement.Wait.Names {
		if seen[name] {
			findings = append(findings, Finding{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
				Message: fmt.Sprintf("wait: handle %q listed twice", name)})
			continue
		}
		seen[name] = true
		if _, ok := declared[name]; !ok {
			findings = append(findings, Finding{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
				Message: fmt.Sprintf("wait: %q is not a spawned handle in this step", name)})
		}
	}
	return append(findings, checkWaitOpts(file, statement)...)
}

// checkWaitOpts mirrors interpreter.execWait's option rules — a duration
// literal or a computed expression for `timeout`, `collect` only on a plain
// wait-all — and warns on
// the deprecated `key: value` spellings (`timeout: 30s`, `on_error:
// "collect"`) in favour of the clause forms (`timeout 30s`, `collect`).
func checkWaitOpts(file string, statement *ast.Statement) []Finding {
	pos := statement.Pos
	w := statement.Wait
	var findings []Finding
	add := func(sev Severity, format string, args ...any) {
		findings = append(findings, Finding{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column, Severity: sev,
			Message: fmt.Sprintf(format, args...)})
	}
	for _, o := range w.Opts {
		collect := o.Collect
		switch o.Key {
		case "timeout":
			// A computed value (`timeout env("T", "30s")`) is checked when it
			// runs (interpreter.waitTimeout); only a literal of another kind
			// is wrong here.
			if _, ok := ast.DurationValue(o.Value); !ok && !ast.Computed(o.Value) {
				add(SeverityError, "wait: timeout must be a duration (e.g. timeout 30s) or an expression yielding one (e.g. timeout env(\"T\", \"30s\"))")
			} else if o.Colon {
				add(SeverityWarning, "wait: `timeout: <duration>` is deprecated — drop the colon (`timeout 30s`)")
			}
		case "on_error":
			if s, ok := ast.StringValue(o.Value); !ok || s != "collect" {
				add(SeverityError, "wait: on_error only accepts \"collect\" — write the `collect` clause instead")
			} else {
				collect = true
				add(SeverityWarning, "wait: `on_error: \"collect\"` is deprecated — write the `collect` clause: `wait %s collect`", strings.Join(w.Names, ", "))
			}
		}
		if collect && (w.Any || w.Quorum != "") {
			add(SeverityError, "wait: collect only applies to a plain `wait`, not `wait any` / `wait N of`")
		}
	}
	return findings
}

// checkAssignTarget mirrors internal/engine/interpreter.execAssign's two static rules:
// the target must have an assignable shape (ast.AssignTarget: a variable,
// `self.name` or `base.name`, each with any `.field`/`[i]` chain), and its
// base name must have been `var`-declared somewhere in the step (see
// collectVarNames).
func checkAssignTarget(file string, statement *ast.Statement, declared map[string]types.Type, selfTool *ast.Tool) []Finding {
	name, self, _, ok := assignTarget(statement.Assign.Target, func(n string) bool { _, ok := declared[n]; return ok })
	if !ok {
		return []Finding{{File: fileAt(file, statement.Pos), Line: statement.Pos.Line, Column: statement.Pos.Column,
			Message: ast.NotAssignable}}
	}
	if self {
		if selfTool != nil {
			return []Finding{{File: fileAt(file, statement.Pos), Line: statement.Pos.Line, Column: statement.Pos.Column,
				Message: fmt.Sprintf("self.%s: self.<name> is only valid inside a pipeline/workflow step, not a tool method", name)}}
		}
		if _, ok := declared[name]; !ok {
			return []Finding{{File: fileAt(file, statement.Pos), Line: statement.Pos.Line, Column: statement.Pos.Column,
				Message: fmt.Sprintf("self.%s: not a declared input, var, or mem of this pipeline", name)}}
		}
		return nil
	}
	if _, ok := declared[name]; !ok {
		return []Finding{{File: fileAt(file, statement.Pos), Line: statement.Pos.Line, Column: statement.Pos.Column,
			Message: fmt.Sprintf("undefined variable %q", name)}}
	}
	return nil
}

// assignTarget is ast.AssignTarget resolved against a scope, as
// interpreter.assignTarget resolves it: where a variable named `base` is in
// scope (inScope("base")), `base.x` is a field of that variable, not the
// pipeline's own x.
func assignTarget(p *ast.Postfix, inScope func(string) bool) (name string, self bool, path []*ast.Trailer, ok bool) {
	name, self, path, ok = ast.AssignTarget(p)
	if ok && self && p.Primary.Ident == "base" && inScope("base") {
		return "base", false, p.Ops, true
	}
	return name, self, path, ok
}

// checkExprCall applies the narrow "is this a bare Agent.run(...) or
// memory.method(...) call" shape check to expr — the same check previously
// only applied to var/expression statements, now applied uniformly to
// if/while conditions and assign values too, since the runtime's evaluator
// (internal/engine/interpreter/eval.go) treats all of these as ordinary expressions. Like
// before, only an *unwrapped* call is recognized (barePostfix requires no
// surrounding operator) — `if (session_mem.get("x") == "y")` is not
// checked, matching the runtime's own narrow, literal-shape recognition for
// which calls get special dispatch vs. generic evaluation.
func checkExprCall(file string, prog *ast.Program, pos lexer.Position, expr *ast.Expr, declared map[string]types.Type, selfTool *ast.Tool, aliases map[string]types.Type) []Finding {
	// Every expression position routes through here, so this is also where a
	// `match` anywhere in the expression tree is validated (exhaustiveness,
	// duplicate/unreachable arms).
	out := checkMatchInExpr(file, prog, expr, declared, aliases)
	return append(out, checkExprCallShape(file, prog, pos, expr, declared, selfTool, aliases)...)
}

func checkExprCallShape(file string, prog *ast.Program, pos lexer.Position, expr *ast.Expr, declared map[string]types.Type, selfTool *ast.Tool, aliases map[string]types.Type) []Finding {
	if call, ok := nameofCall(expr); ok {
		return checkNameofCallShape(file, prog, pos, call)
	}
	// `delegate` and `select` are plain names: on a tool or a variable they
	// are that receiver's method (the runtime takes them for a router call
	// only on a declared router), checked further down like any other.
	notRouter := func(name string) bool {
		if _, isTool := findTool(prog, name); isTool {
			return true
		}
		_, isVar := declared[name]
		return isVar
	}
	if call, routerName, ok := routerDelegateCall(expr); ok && !notRouter(routerName) {
		return checkRouterDelegateCallShape(file, prog, pos, call, routerName, "delegate")
	}
	if call, routerName, ok := routerSelectCall(expr); ok && !notRouter(routerName) {
		return checkRouterSelectCallShape(file, prog, pos, call, routerName)
	}
	// `<Router>.decide(...)` needs what its run does. Only a declared router
	// is taken for one: `decide` is a plain name a tool method may carry.
	if postfix := ast.BarePostfix(expr); postfix != nil && postfix.Primary != nil && postfix.Primary.Ident != "" &&
		len(postfix.Ops) == 2 && postfix.Ops[0].Member == "decide" && postfix.Ops[1].Call != nil {
		if _, isRouter := findRouter(prog, postfix.Primary.Ident); isRouter {
			return checkRouterDelegateCallShape(file, prog, pos, postfix.Ops[1].Call, postfix.Primary.Ident, "decide")
		}
	}
	call, agentName, ok := agentRunCall(expr)
	if !ok {
		if memCall, target, method, mOk := methodCall(expr); mOk {
			switch {
			case nativeNamespaces[target]:
				// Reserved cmd/git/fs/http calls do real I/O (subprocess,
				// filesystem, network) — lint never executes anything, so
				// there's nothing to statically check beyond the shape
				// already matched here.
			case target == "self":
				if selfTool == nil {
					return []Finding{{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
						Message: "self is only valid inside a tool method"}}
				}
				if err := checkToolCall(selfTool, method, memCall, declared, aliases); err != nil {
					return []Finding{{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
						Message: fmt.Sprintf("self.%s: %s", method, err)}}
				}
			default:
				if mem, found := findMemory(prog, target); found {
					if err := checkMemoryOp(mem, method, memCall, declared); err != nil {
						return []Finding{{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
							Message: fmt.Sprintf("%s.%s: %s", target, method, err)}}
					}
					break
				}
				if tool, found := findTool(prog, target); found {
					if err := checkToolCall(tool, method, memCall, declared, aliases); err != nil {
						return []Finding{{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
							Message: fmt.Sprintf("%s.%s: %s", target, method, err)}}
					}
					break
				}
				if _, found := findExtension(prog, target); found {
					// `S.get(...)` on `extension state S { ... }`: extension
					// method calls are dispatched dynamically against the bound
					// instance at run time, and the manifest that declares the
					// method set isn't loaded here. Shape is already matched —
					// nothing more to check statically. (A `state` extension's
					// get/set/append also happen to be memory method names, so
					// this must come before the isMemoryMethod fallback.)
					break
				}
				if _, found := declared[target]; found {
					// target is a plain var/const/parameter (e.g. an array or
					// object), not a memory declaration — `.append`/`.set`/
					// `.get` on it is an ordinary built-in value method
					// (callValueMethod, interpreter/eval.go), checked at run
					// time, not something lint can resolve statically here.
					// Without this, a local `items.append(x)` was flagged as
					// "memory \"items\" not found" purely because its method
					// name happens to collide with a memory method name.
					break
				}
				if isMemoryMethod(method) {
					return []Finding{{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
						Message: fmt.Sprintf("memory %q not found", target)}}
				}
			}
		}
		return nil
	}

	agent, ok := findAgent(prog, agentName)
	if !ok {
		// A router answers `.run(...)` too (interpreter.runRouterDelegate).
		if _, isRouter := findRouter(prog, agentName); isRouter {
			return checkRouterDelegateCallShape(file, prog, pos, call, agentName, "run")
		}
		return []Finding{{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
			Message: fmt.Sprintf("agent %q not found", agentName)}}
	}

	engine, _ := ast.AgentEngine(agent)
	_, isModel := ast.AgentModelEngine(agent)
	switch {
	case isModel:
		// checkAgentModel (agent_model.go) checks the declaration it names.
	case engine == "" || strings.HasPrefix(engine, "cli/"):
		if _, _, err := ast.AgentCommand(agent); err != nil {
			return []Finding{{File: fileAt(file, agent.Pos), Line: agent.Pos.Line, Column: agent.Pos.Column, Message: err.Error()}}
		}
	case strings.HasPrefix(engine, "ollama/"):
		if _, _, _, err := ast.AgentOllamaConfig(agent, engine); err != nil {
			return []Finding{{File: fileAt(file, agent.Pos), Line: agent.Pos.Line, Column: agent.Pos.Column, Message: err.Error()}}
		}
	default:
		return []Finding{{File: fileAt(file, agent.Pos), Line: agent.Pos.Line, Column: agent.Pos.Column,
			Message: fmt.Sprintf("agent %q: engine %q is not supported yet", agentName, engine)}}
	}
	if _, err := ast.AgentRetryConfig(agent); err != nil {
		return []Finding{{File: fileAt(file, agent.Pos), Line: agent.Pos.Line, Column: agent.Pos.Column, Message: err.Error()}}
	}
	if _, _, err := ast.AgentCacheConfig(agent); err != nil {
		return []Finding{{File: fileAt(file, agent.Pos), Line: agent.Pos.Line, Column: agent.Pos.Column, Message: err.Error()}}
	}
	if _, _, err := ast.AgentLimiterConfig(agent); err != nil {
		return []Finding{{File: fileAt(file, agent.Pos), Line: agent.Pos.Line, Column: agent.Pos.Column, Message: err.Error()}}
	}
	if refs, err := ast.AgentFallbackRefs(agent); err != nil {
		return []Finding{{File: fileAt(file, agent.Pos), Line: agent.Pos.Line, Column: agent.Pos.Column, Message: err.Error()}}
	} else {
		for _, ref := range refs {
			if ref.Inline != nil {
				continue
			}
			_, isAgent := findAgent(prog, ref.Name)
			_, isRouter := findRouter(prog, ref.Name) // a router picks the leg per call
			if !isAgent && !isRouter {
				return []Finding{{File: fileAt(file, agent.Pos), Line: agent.Pos.Line, Column: agent.Pos.Column,
					Message: fmt.Sprintf("agent %q fallback: agent %q is not declared", agent.Name, ref.Name)}}
			}
		}
	}

	// The argument names/inputs are checkRunCallArguments' (run_calls.go),
	// which sees every call site, not only a bare one in a step.

	promptText, resolved, present, err := resolvePromptArgument(prog, call)
	if err != nil {
		return []Finding{{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
			Message: fmt.Sprintf("%s.run: %s", agentName, err)}}
	}
	if !present || (resolved && promptText == "") {
		return []Finding{{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
			Message: fmt.Sprintf("%s.run requires a non-empty prompt", agentName)}}
	}

	if selected, hasSkills, err := callSkillsArg(call); err != nil {
		return []Finding{{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
			Message: fmt.Sprintf("%s.run: %s", agentName, err)}}
	} else if hasSkills {
		if finding, ok := checkCallSkillsSelection(file, prog, pos, agent, agentName, selected); !ok {
			return []Finding{finding}
		}
	}

	return nil
}

// callSkillsArg reads call's `skills: [...]` argument statically — mirrors
// interpreter.resolveCallSkillsArg exactly, since a `skills:` argument is
// always a bare array of declared-skill identifiers, never a dynamic
// expression, so lint and the interpreter read it the same way.
func callSkillsArg(call *ast.Call) (names []string, ok bool, err error) {
	for _, arg := range call.Args {
		if arg.Name != "skills" {
			continue
		}
		arr := ast.BareArray(arg.Value)
		if arr == nil {
			return nil, false, fmt.Errorf("skills must be an array of declared skill names")
		}
		names = make([]string, 0, len(arr.Items))
		for _, item := range arr.Items {
			name, identOk := ast.IdentValue(item)
			if !identOk {
				return nil, false, fmt.Errorf("skills entries must be a declared skill name, not a string or expression")
			}
			names = append(names, name)
		}
		return names, true, nil
	}
	return nil, false, nil
}

// checkCallSkillsSelection validates a `.run(skills: [...])` call's
// selection against agent's `skills:` allow-list — mirrors
// interpreter.resolveSkillObjects' validation exactly (not permitted,
// repeated, or not declared at all), so a mistake here is caught at `mhl
// lint` time with the same message `mhl run` would fail with.
func checkCallSkillsSelection(file string, prog *ast.Program, pos lexer.Position, agent *ast.Agent, agentName string, selected []string) (Finding, bool) {
	allowed, err := ast.AgentSkillRefs(agent)
	if err != nil {
		return Finding{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column, Message: fmt.Sprintf("%s: %s", agentName, err)}, false
	}
	if len(allowed) == 0 {
		return Finding{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
			Message: fmt.Sprintf("%s.run: skills selected but agent %q declares no skills property", agentName, agentName)}, false
	}
	allowedSet := make(map[string]bool, len(allowed))
	for _, a := range allowed {
		allowedSet[a] = true
	}
	seen := make(map[string]bool, len(selected))
	for _, name := range selected {
		if !allowedSet[name] {
			return Finding{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
				Message: fmt.Sprintf("%s.run: skill %q not permitted (declared skills: %s)", agentName, name, strings.Join(allowed, ", "))}, false
		}
		if seen[name] {
			return Finding{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
				Message: fmt.Sprintf("%s.run: skill %q selected more than once", agentName, name)}, false
		}
		seen[name] = true
		if !declaredNameExists(prog, name) {
			return Finding{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
				Message: fmt.Sprintf("%s.run: skill %q is not declared", agentName, name)}, false
		}
	}
	return Finding{}, true
}

// --- lint-specific expression helpers (shared literal reading now lives in internal/lang/ast) -----
// (this pattern used to be duplicated across internal/engine/interpreter and internal/engine/runtime
// — both now share internal/lang/ast's literal readers)

// nameofCall recognizes the literal shape `nameof(...)` — a bare call with
// no receiver, unlike agentRunCall/routerDelegateCall's `<Ident>.member(...)`
// shape.
func nameofCall(expr *ast.Expr) (*ast.Call, bool) {
	postfix := ast.BarePostfix(expr)
	if postfix == nil || postfix.Primary == nil || postfix.Primary.Ident != "nameof" || len(postfix.Ops) != 1 {
		return nil, false
	}
	if postfix.Ops[0].Call != nil {
		return postfix.Ops[0].Call, true
	}
	return nil, false
}

// checkNameofCallShape statically mirrors interpreter.evalNameofCall: the
// call must carry exactly one bare-identifier argument, and that identifier
// must name a real top-level declaration — catching a typo in
// `nameof(Billing)` at `mhl lint` time instead of only at the first call
// that reaches it.
func checkNameofCallShape(file string, prog *ast.Program, pos lexer.Position, call *ast.Call) []Finding {
	if len(call.Args) != 1 {
		return []Finding{{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
			Message: "nameof takes exactly one argument, e.g. nameof(Billing)"}}
	}
	name, ok := ast.IdentValue(call.Args[0].Value)
	if !ok {
		return []Finding{{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
			Message: "nameof's argument must be a bare declared name, e.g. nameof(Billing) — not a string, variable, or expression"}}
	}
	if !declaredNameExists(prog, name) {
		return []Finding{{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
			Message: fmt.Sprintf("nameof: %q is not a declared name", name)}}
	}
	return nil
}

// declaredNameExists reports whether name (after resolving any import
// alias) names a top-level declaration of any kind in prog — mirrors
// interpreter.declaredNameExists exactly.
func declaredNameExists(prog *ast.Program, name string) bool {
	name = resolveName(prog, name)
	for _, decl := range prog.Decls {
		switch {
		case decl.Agent != nil && decl.Agent.Name == name:
			return true
		case decl.Router != nil && decl.Router.Name == name:
			return true
		case decl.Memory != nil && decl.Memory.Name == name:
			return true
		case decl.Tool != nil && decl.Tool.Name == name:
			return true
		case decl.Prompt != nil && decl.Prompt.Name == name:
			return true
		case decl.Skill != nil && decl.Skill.Name == name:
			return true
		case decl.Schema != nil && decl.Schema.Name == name:
			return true
		case decl.Alias != nil && decl.Alias.Name == name:
			return true
		case decl.Pipeline != nil && decl.Pipeline.Name == name:
			return true
		case decl.Type != nil && decl.Type.Name == name:
			return true
		case decl.Enum != nil && decl.Enum.Name == name:
			return true
		case decl.Limits != nil && decl.Limits.Name == name:
			return true
		case decl.Extensible != nil && decl.Extensible.Kind == name:
			return true
		}
		if _, extName, _, ok := ast.AsExtension(decl); ok && extName == name {
			return true
		}
	}
	return false
}

func agentRunCall(expr *ast.Expr) (*ast.Call, string, bool) {
	postfix := ast.BarePostfix(expr)
	if postfix == nil || postfix.Primary == nil || postfix.Primary.Ident == "" || len(postfix.Ops) != 2 {
		return nil, "", false
	}
	if postfix.Ops[0].Member != "" && postfix.Ops[0].Member == "run" && postfix.Ops[1].Call != nil {
		return postfix.Ops[1].Call, postfix.Primary.Ident, true
	}
	return nil, "", false
}

// routerDelegateCall recognizes the literal shape `<Ident>.delegate(...)`,
// mirroring agentRunCall.
func routerDelegateCall(expr *ast.Expr) (*ast.Call, string, bool) {
	postfix := ast.BarePostfix(expr)
	if postfix == nil || postfix.Primary == nil || postfix.Primary.Ident == "" || len(postfix.Ops) != 2 {
		return nil, "", false
	}
	if postfix.Ops[0].Member != "" && postfix.Ops[0].Member == "delegate" && postfix.Ops[1].Call != nil {
		return postfix.Ops[1].Call, postfix.Primary.Ident, true
	}
	return nil, "", false
}

// routerSelectCall recognizes the literal shape `<Ident>.select(...)`,
// mirroring routerDelegateCall.
func routerSelectCall(expr *ast.Expr) (*ast.Call, string, bool) {
	postfix := ast.BarePostfix(expr)
	if postfix == nil || postfix.Primary == nil || postfix.Primary.Ident == "" || len(postfix.Ops) != 2 {
		return nil, "", false
	}
	if postfix.Ops[0].Member != "" && postfix.Ops[0].Member == "select" && postfix.Ops[1].Call != nil {
		return postfix.Ops[1].Call, postfix.Primary.Ident, true
	}
	return nil, "", false
}

// checkRouterDelegateCallShape validates a `<router>.run(...)` call site, or
// one written with the older `delegate` (method is the name the call used,
// for the message): the router must be declared, and the call must carry a non-empty
// `prompt:` argument — the same shape agentRunCall's body validates for
// `.run(...)`. Router-internal validation (unknown properties, `agents:`
// entries that don't resolve) is checkRouterProperties/checkRouterAgentRefs'
// job, run once per program rather than once per call site.
func checkRouterDelegateCallShape(file string, prog *ast.Program, pos lexer.Position, call *ast.Call, routerName, method string) []Finding {
	if _, ok := findRouter(prog, routerName); !ok {
		return []Finding{{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
			Message: fmt.Sprintf("router %q not found", routerName)}}
	}
	// delegate's argument names/inputs (the chosen agent's run set) are
	// checkRunCallArguments' (run_calls.go).
	promptText, resolved, present, err := resolvePromptArgument(prog, call)
	if err != nil {
		return []Finding{{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
			Message: fmt.Sprintf("%s.%s: %s", routerName, method, err)}}
	}
	if !present || (resolved && promptText == "") {
		return []Finding{{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
			Message: fmt.Sprintf("%s.%s requires a non-empty prompt", routerName, method)}}
	}
	return nil
}

// checkRouterSelectCallShape validates a `<router>.select(...)` call site —
// the same prompt-argument shape as `.delegate(...)`, plus a check specific
// to `select` itself: the router must actually declare a `select:` hook.
// A decider-only router has nothing deterministic to report ahead of a real
// `.delegate()` call, so this is caught statically here rather than left as
// a runtime error at the first call site.
func checkRouterSelectCallShape(file string, prog *ast.Program, pos lexer.Position, call *ast.Call, routerName string) []Finding {
	router, ok := findRouter(prog, routerName)
	if !ok {
		return []Finding{{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
			Message: fmt.Sprintf("router %q not found", routerName)}}
	}
	if _, ok := ast.RouterSelectExpr(router); !ok {
		return []Finding{{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
			Message: fmt.Sprintf("%s.select: router has no select hook declared (only a decider) — its choice can't be known before calling .delegate(...)", routerName)}}
	}
	promptText, resolved, present, err := resolvePromptArgument(prog, call)
	if err != nil {
		return []Finding{{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
			Message: fmt.Sprintf("%s.select: %s", routerName, err)}}
	}
	if !present || (resolved && promptText == "") {
		return []Finding{{File: fileAt(file, pos), Line: pos.Line, Column: pos.Column,
			Message: fmt.Sprintf("%s.select requires a non-empty prompt", routerName)}}
	}
	return nil
}

func findRouter(prog *ast.Program, name string) (*ast.Router, bool) {
	name = resolveName(prog, name)
	for _, decl := range prog.Decls {
		if decl.Router != nil && decl.Router.Name == name {
			return decl.Router, true
		}
	}
	return nil, false
}

func findAgent(prog *ast.Program, name string) (*ast.Agent, bool) {
	name = resolveName(prog, name)
	for _, decl := range prog.Decls {
		if decl.Agent != nil && decl.Agent.Name == name {
			return decl.Agent, true
		}
	}
	return nil, false
}

func findMemory(prog *ast.Program, name string) (*ast.Memory, bool) {
	name = resolveName(prog, name)
	for _, decl := range prog.Decls {
		if decl.Memory != nil && decl.Memory.Name == name {
			return decl.Memory, true
		}
	}
	return nil, false
}

func findTool(prog *ast.Program, name string) (*ast.Tool, bool) {
	name = resolveName(prog, name)
	for _, decl := range prog.Decls {
		if decl.Tool != nil && decl.Tool.Name == name {
			return decl.Tool, true
		}
	}
	return nil, false
}

// findExtension resolves an `extension <kind> <Name> { ... }` declaration by
// the name methods are called on (`S` in `S.get("k")`).
func findExtension(prog *ast.Program, name string) (*ast.Extension, bool) {
	name = resolveName(prog, name)
	for _, decl := range prog.Decls {
		if decl.Extension != nil && decl.Extension.Name == name {
			return decl.Extension, true
		}
	}
	return nil, false
}

// nativeNamespaces mirrors internal/engine/interpreter.nativeNamespaces: the reserved
// cmd/git/fs/dir/http/json/log/time/uuid/html/os method-call targets (language-design.md §7) that are
// never looked up against user declarations.
var nativeNamespaces = map[string]bool{"cmd": true, "git": true, "fs": true, "dir": true, "http": true, "json": true, "log": true, "time": true, "uuid": true, "html": true, "os": true}

// checkToolCall mirrors internal/engine/interpreter.evalToolCall's validation: the method
// must exist on tool, and the call's argument count must match the
// method's declared Params exactly (tool method calls bind positionally —
// language-design.md §8's `execution.write_file(fix.file_path,
// fix.content)`, unlike `prompt Name(param: "x")`'s named convention).
// Purely structural — lint never executes a tool method body, so it can't
// validate what's inside it (e.g. a bad native-op argument) beyond this.
// known is the caller's inferred variable-type map (see varinfer.go): a
// non-literal argument that's a bare identifier with a known, non-Any type
// gets checked too, not just a literal — anything else (arithmetic,
// member/index access, an unresolved name) is still left unchecked, same
// "can't prove it, don't fail" stance checkMemoryOp already takes.
func checkToolCall(tool *ast.Tool, method string, call *ast.Call, known map[string]types.Type, aliases map[string]types.Type) error {
	var m *ast.ToolMethod
	for _, cand := range tool.Methods {
		if cand.Name == method {
			m = cand
			break
		}
	}
	if m == nil {
		return fmt.Errorf("tool %q has no method %q", tool.Name, method)
	}
	required := ast.RequiredParamCount(m.Params)
	if len(call.Args) < required || len(call.Args) > len(m.Params) {
		return fmt.Errorf("tool %q: %s %s, got %d", tool.Name, method, paramArityText(required, len(m.Params)), len(call.Args))
	}
	for i, p := range m.Params {
		if i >= len(call.Args) {
			continue // omitted arg filled from the param's default at run time
		}
		if p.Type == nil {
			continue // untyped param: dynamic, exactly as today
		}
		paramType, ok := types.FromExprAlias(p.Type, aliases)
		if !ok {
			return fmt.Errorf("tool %q: %s: parameter %q has an unrecognized type %q", tool.Name, method, p.Name, p.Type)
		}
		if lv, err := literalValue(call.Args[i].Value); err == nil {
			if err := types.Check(fmt.Sprintf("tool %q: %s: parameter %q", tool.Name, method, p.Name), paramType, lv); err != nil {
				return err
			}
			continue
		}
		name, ok := ast.IdentValue(call.Args[i].Value)
		if !ok {
			continue
		}
		argType, ok := known[name]
		if !ok || argType.Equal(types.Any) {
			continue
		}
		if err := types.CheckType(fmt.Sprintf("tool %q: %s: parameter %q", tool.Name, method, p.Name), paramType, argType); err != nil {
			return err
		}
	}
	return nil
}

// methodCall recognizes `target.method(...)` — a bare identifier, one
// member access, then one call, e.g. `session_mem.set("key", "value")`.
func methodCall(expr *ast.Expr) (call *ast.Call, target, method string, ok bool) {
	postfix := ast.BarePostfix(expr)
	if postfix == nil || postfix.Primary == nil || postfix.Primary.Ident == "" || len(postfix.Ops) != 2 {
		return nil, "", "", false
	}
	if postfix.Ops[0].Member != "" && postfix.Ops[1].Call != nil {
		return postfix.Ops[1].Call, postfix.Primary.Ident, postfix.Ops[0].Member, true
	}
	return nil, "", "", false
}

func isMemoryMethod(method string) bool {
	return method == "set" || method == "get" || method == "append"
}

// memoryProp reads a named property off a memory declaration (e.g. "type",
// "store", "path").
func memoryProp(mem *ast.Memory, name string) (string, bool) {
	for _, prop := range mem.Props {
		if prop.Name == name {
			return ast.StringValue(prop.Value)
		}
	}
	return "", false
}

// maxValueDepth caps how deeply nested an array/object literal passed to a
// memory operation may be, so a malformed or pathological .mh file can't
// blow the stack during evaluation. Mirrors internal/engine/interpreter.maxValueDepth.
const maxValueDepth = 10

// errTooDeep marks a literalValue error as specifically the depth-limit
// error (as opposed to "this isn't a literal at all"), so checkMemoryOp can
// tell the two apart with errors.Is.
var errTooDeep = errors.New("value nesting too deep")

// literalValue mirrors internal/engine/interpreter.evalPrimary's literal cases: it
// evaluates expr as a JSON-compatible literal (string, number, bool, array,
// or object), recursively for array/object up to maxValueDepth levels of
// nesting, with no identifier/call resolution — purely static, same as
// everywhere else in lint. Since the runtime now accepts variables and
// nested calls as memory-op arguments too (not just literals), an error
// here only ever means "this argument isn't statically checkable" or "this
// literal is too deeply nested" (errors.Is(err, errTooDeep)) — never a hard
// lint failure on its own; see checkMemoryOp for how each is used.
func literalValue(expr *ast.Expr) (any, error) {
	return literalValueAt(expr, 0)
}

func literalValueAt(expr *ast.Expr, depth int) (any, error) {
	postfix := ast.BarePostfix(expr)
	if postfix == nil || postfix.Primary == nil || len(postfix.Ops) != 0 {
		return nil, fmt.Errorf("value must be a literal (string, number, bool, array, or object)")
	}
	p := postfix.Primary
	switch {
	case p.Str != nil:
		return *p.Str, nil
	case p.MultiStr != nil:
		return *p.MultiStr, nil
	case p.Number != nil:
		return *p.Number, nil
	case p.Bool != nil:
		return *p.Bool == "true", nil
	case p.Array != nil:
		if depth >= maxValueDepth {
			return nil, fmt.Errorf("value nesting exceeds the maximum depth of %d: %w", maxValueDepth, errTooDeep)
		}
		items := make([]any, 0, len(p.Array.Items))
		for _, item := range p.Array.Items {
			v, err := literalValueAt(item, depth+1)
			if err != nil {
				return nil, err
			}
			items = append(items, v)
		}
		return items, nil
	case p.Object != nil:
		if depth >= maxValueDepth {
			return nil, fmt.Errorf("value nesting exceeds the maximum depth of %d: %w", maxValueDepth, errTooDeep)
		}
		obj := make(map[string]any, len(p.Object.Fields))
		for _, f := range p.Object.Fields {
			var key string
			switch {
			case f.KeyStr != nil:
				key = *f.KeyStr
			case f.KeyIdent != nil:
				key = *f.KeyIdent
			}
			v, err := literalValueAt(f.Value, depth+1)
			if err != nil {
				return nil, err
			}
			obj[key] = v
		}
		return obj, nil
	default:
		return nil, fmt.Errorf("value must be a literal (string, number, bool, array, or object)")
	}
}

// checkMemoryOp mirrors internal/engine/interpreter.executeMemoryOp's validation as far as
// it can statically: argument *counts* are always checkable (they don't
// need any argument's value), but a "this must be a string" check can only
// fire when the argument in question is recognizably a literal, or — via
// known (see varinfer.go) — a bare-identifier variable whose type inference
// already pinned down. The runtime also accepts nested memory/agent calls
// as memory-op arguments (internal/engine/interpreter/eval.go's
// evalPositionalValues), whose type lint still can't know without
// executing. Any argument this can't prove is simply left unchecked here;
// the runtime still enforces its own type rules when it actually runs.
// Purely static either way — no store write, no file write, lint never has
// side effects.
func checkMemoryOp(mem *ast.Memory, method string, call *ast.Call, known map[string]types.Type) error {
	memType, _ := memoryProp(mem, "type")
	n := len(call.Args)

	// path_guard is an opt-in defense against path traversal
	// (MHL-Melhorias.md #3): a "..".mh-interpolated `path:` like
	// `path: "projects/${project_id}/f.json"` writes wherever `project_id`
	// says to, with nothing in the runtime stopping it. Declaring
	// `path_guard: "no_traversal"` makes interpreter.memoryPath fail closed
	// on an absolute or `..`-escaping interpolated path instead. Only one
	// value is implemented today (mirrors retry.backoff/cache.strategy/
	// rate_limit.on_exceeded: an unrecognized value is a build-time error,
	// not silently accepted).
	if guard, ok := memoryProp(mem, "path_guard"); ok && guard != "no_traversal" {
		return fmt.Errorf("memory %q: path_guard %q is not supported yet", mem.Name, guard)
	}

	checkStringArg := func(i int, label string) error {
		if i >= len(call.Args) {
			return nil
		}
		if v, err := literalValue(call.Args[i].Value); err == nil {
			if _, ok := v.(string); !ok {
				return fmt.Errorf("memory %q: %s must be a string", mem.Name, label)
			}
			return nil
		}
		name, ok := ast.IdentValue(call.Args[i].Value)
		if !ok {
			return nil // not a literal or a bare identifier — can't check statically, not an error
		}
		if t, ok := known[name]; ok && !t.Equal(types.Any) && !t.Equal(types.String) {
			return fmt.Errorf("memory %q: %s must be a string", mem.Name, label)
		}
		return nil
	}
	checkValueDepth := func(i int) error {
		if i >= len(call.Args) {
			return nil
		}
		if _, err := literalValue(call.Args[i].Value); err != nil && errors.Is(err, errTooDeep) {
			return err
		}
		return nil
	}

	switch memType {
	case "kv":
		memStore, _ := memoryProp(mem, "store")
		if memStore != "memory" {
			return fmt.Errorf("memory %q: store %q is not supported yet", mem.Name, memStore)
		}
		switch method {
		case "set":
			if n != 2 {
				return fmt.Errorf("memory %q: set requires (key, value)", mem.Name)
			}
			if err := checkStringArg(0, "key"); err != nil {
				return err
			}
			return checkValueDepth(1)
		case "get":
			if n != 1 && n != 2 {
				return fmt.Errorf("memory %q: get requires (key) or (key, default)", mem.Name)
			}
			return checkStringArg(0, "key")
		default:
			return fmt.Errorf("memory %q: kv memory has no method %q", mem.Name, method)
		}
	case "json":
		path, hasPath := memoryProp(mem, "path")
		if !hasPath || path == "" {
			return fmt.Errorf("memory %q has no path", mem.Name)
		}
		switch method {
		case "set":
			if n != 2 {
				return fmt.Errorf("memory %q: set requires (key, value)", mem.Name)
			}
			if err := checkStringArg(0, "key"); err != nil {
				return err
			}
			return checkValueDepth(1)
		case "get":
			if n != 1 && n != 2 {
				return fmt.Errorf("memory %q: get requires (key) or (key, default)", mem.Name)
			}
			return checkStringArg(0, "key")
		case "remove":
			if n != 1 {
				return fmt.Errorf("memory %q: remove requires (key)", mem.Name)
			}
			return checkStringArg(0, "key")
		default:
			return fmt.Errorf("memory %q: json memory has no method %q", mem.Name, method)
		}
	case "append_log":
		path, hasPath := memoryProp(mem, "path")
		if !hasPath || path == "" {
			return fmt.Errorf("memory %q has no path", mem.Name)
		}
		if method != "append" {
			return fmt.Errorf("memory %q: append_log memory has no method %q", mem.Name, method)
		}
		if n != 1 {
			return fmt.Errorf("memory %q: append requires (text)", mem.Name)
		}
		if v, err := literalValue(call.Args[0].Value); err == nil {
			if _, ok := v.(string); !ok {
				return fmt.Errorf("memory %q: append_log entries must be plain text (a string), not a structured value", mem.Name)
			}
		}
	case "jsonl":
		path, hasPath := memoryProp(mem, "path")
		if !hasPath || path == "" {
			return fmt.Errorf("memory %q has no path", mem.Name)
		}
		if method != "append" {
			return fmt.Errorf("memory %q: jsonl memory has no method %q", mem.Name, method)
		}
		if n != 1 {
			return fmt.Errorf("memory %q: append requires (text)", mem.Name)
		}
	case "":
		return fmt.Errorf("memory %q has no type", mem.Name)
	default:
		return fmt.Errorf("memory %q: type %q is not supported yet", mem.Name, memType)
	}
	return nil
}

// resolvePromptArgument statically validates what it can prove about call's
// `prompt:` argument: a plain string literal, or a reference to a declared
// `prompt Name(...) { "..." }` template (recursively resolving any nested
// prompt-reference argument — see renderPromptCallArgs). present reports
// whether a `prompt:` argument exists at all — lint's only real "requires a
// non-empty prompt" signal. Since internal/engine/interpreter.
// resolvePromptArgument now accepts *any* expression evaluating to a string
// there (a variable, string concatenation, ...), not just these two literal
// shapes, present-but-not-`resolved` isn't an error lint can raise: lint
// never evaluates anything, so it has no way to know such an expression is
// empty (or even that it isn't itself a valid prompt) — only the runtime
// does. resolved is true only when text was actually computed.
func resolvePromptArgument(prog *ast.Program, call *ast.Call) (text string, resolved, present bool, err error) {
	for _, arg := range call.Args {
		if arg.Name != "prompt" {
			continue
		}
		present = true
		if s, ok := ast.StringValue(arg.Value); ok {
			return s, true, true, nil
		}
		promptCall, name, ok := promptRefCall(arg.Value)
		if !ok {
			return "", false, true, nil
		}
		rendered, r, err := renderPromptCall(prog, name, promptCall)
		if err != nil {
			return "", false, true, err
		}
		return rendered, r, true, nil
	}
	return "", false, false, nil
}

// renderPromptCall resolves the declared prompt template named name and
// statically validates call's arguments against it (renderPromptCallArgs) —
// every argument named, matching a declared parameter, and every declared
// parameter supplied — regardless of whether each argument's *value* is
// itself statically known. resolved is true only when every argument's
// value was known too, in which case text is the fully rendered template;
// mirrors internal/engine/interpreter.renderPromptCallDynamic's structural
// checks (prompt.Render's own parameter validation), just without the
// runtime values needed to compute text when resolved is false.
func renderPromptCall(prog *ast.Program, name string, call *ast.Call) (text string, resolved bool, err error) {
	decl, ok := findPrompt(prog, name)
	if !ok {
		return "", false, fmt.Errorf("prompt %q not found", name)
	}
	values, resolved, err := renderPromptCallArgs(prog, decl, call)
	if err != nil {
		return "", false, fmt.Errorf("prompt %q: %w", name, err)
	}
	if !resolved {
		return "", false, nil
	}
	rendered, err := prompt.Render(decl, values)
	if err != nil {
		return "", false, fmt.Errorf("prompt %q: %w", name, err)
	}
	return rendered, true, nil
}

func promptRefCall(expr *ast.Expr) (*ast.Call, string, bool) {
	postfix := ast.BarePostfix(expr)
	if postfix == nil || postfix.Primary == nil || postfix.Primary.Ident == "" || len(postfix.Ops) != 1 {
		return nil, "", false
	}
	if postfix.Ops[0].Call != nil {
		return postfix.Ops[0].Call, postfix.Primary.Ident, true
	}
	return nil, "", false
}

func findPrompt(prog *ast.Program, name string) (*ast.Prompt, bool) {
	name = resolveName(prog, name)
	for _, decl := range prog.Decls {
		if decl.Prompt != nil && decl.Prompt.Name == name {
			return decl.Prompt, true
		}
	}
	return nil, false
}

// renderPromptCallArgs validates call's arguments against decl's declared
// parameters — every argument named and matching a declared parameter
// exactly once, and every declared parameter supplied — the same
// structural checks prompt.Render itself makes before ever touching
// placeholder text (internal/features/prompt/render.go), decoupled here
// from whether each argument's *value* is statically known. A value that's
// a string literal or a (recursively resolved) nested prompt reference is
// collected into values; any other expression shape (a variable, string
// concatenation, `feature.title`, ...) can be anything at runtime now
// (renderPromptCallDynamic, internal/engine/interpreter/prompt_ops.go), so
// lint accepts the shape — it's still a validly-named argument — but
// reports resolved=false rather than guessing at a value.
func renderPromptCallArgs(prog *ast.Program, decl *ast.Prompt, call *ast.Call) (values map[string]string, resolved bool, err error) {
	declared := make(map[string]bool, len(decl.Params))
	for _, p := range decl.Params {
		declared[p.Name] = true
	}
	supplied := make(map[string]bool, len(call.Args))
	values = make(map[string]string, len(call.Args))
	resolved = true
	for _, arg := range call.Args {
		if arg.Name == "" {
			return nil, false, fmt.Errorf("arguments must be named")
		}
		if !declared[arg.Name] {
			return nil, false, fmt.Errorf("unexpected argument %q", arg.Name)
		}
		if supplied[arg.Name] {
			return nil, false, fmt.Errorf("argument %q supplied more than once", arg.Name)
		}
		supplied[arg.Name] = true
		if s, ok := ast.StringValue(arg.Value); ok {
			values[arg.Name] = s
			continue
		}
		nestedCall, nestedName, ok := promptRefCall(arg.Value)
		if !ok {
			resolved = false
			continue
		}
		rendered, nestedResolved, err := renderPromptCall(prog, nestedName, nestedCall)
		if err != nil {
			return nil, false, err
		}
		if !nestedResolved {
			resolved = false
			continue
		}
		values[arg.Name] = rendered
	}
	// An omitted parameter falls back to its default, evaluated in the
	// caller's scope at run time (interpreter.renderPromptCallDynamic): a
	// string-literal default is a known value, anything else is only known
	// then. Only a parameter with no default is genuinely missing.
	for _, p := range decl.Params {
		if supplied[p.Name] {
			continue
		}
		if p.Default == nil {
			return nil, false, fmt.Errorf("missing value for parameter %q", p.Name)
		}
		if s, ok := ast.StringValue(p.Default); ok {
			values[p.Name] = s
			continue
		}
		resolved = false
	}
	return values, resolved, nil
}

// checkAgentTimeout validates an agent's `timeout:`/`kill_grace:` when they
// are written as literals — mirroring interpreter.agentTimeout: timeout must
// be a positive duration, kill_grace a non-negative one, and kill_grace is
// meaningless without timeout. A string literal must parse as a duration and
// a number literal counts as seconds; any other expression (a variable, a
// tool call) is only known at run time and is left to the interpreter.
func checkAgentTimeout(file, name string, a *ast.Agent) []Finding {
	var findings []Finding
	var timeoutProp, graceProp *ast.Property
	for _, p := range a.Props {
		switch p.Name {
		case "timeout":
			timeoutProp = p
		case "kill_grace":
			graceProp = p
		}
	}
	check := func(p *ast.Property, allowZero bool) {
		d, literal, ok := literalDuration(p.Value)
		if !literal {
			return
		}
		switch {
		case !ok:
			findings = append(findings, Finding{File: fileAt(file, p.Pos), Line: p.Pos.Line, Column: p.Pos.Column,
				Message: fmt.Sprintf("agent %q: %s must be a duration (e.g. 30m), a duration string or a number of seconds", name, p.Name)})
		case d < 0 || (d == 0 && !allowZero):
			want := "a positive duration"
			if allowZero {
				want = "a non-negative duration"
			}
			findings = append(findings, Finding{File: fileAt(file, p.Pos), Line: p.Pos.Line, Column: p.Pos.Column,
				Message: fmt.Sprintf("agent %q: %s must be %s", name, p.Name, want)})
		}
	}
	if timeoutProp != nil {
		check(timeoutProp, false)
	}
	if graceProp != nil {
		check(graceProp, true)
		if timeoutProp == nil {
			findings = append(findings, Finding{File: fileAt(file, graceProp.Pos), Line: graceProp.Pos.Line, Column: graceProp.Pos.Column,
				Message: fmt.Sprintf("agent %q: kill_grace has no effect without timeout", name)})
		}
	}
	return findings
}

// literalDuration reads e as a literal duration value: a duration literal, a
// string literal in duration notation, or a number literal of seconds.
// literal is false when e is not a bare literal at all (evaluated at run
// time); ok is false when it is a literal of an unusable kind or format.
func literalDuration(e *ast.Expr) (d time.Duration, literal, ok bool) {
	if d, ok := ast.DurationValue(e); ok {
		return d, true, true
	}
	if s, isStr := ast.StringValue(e); isStr {
		if strings.Contains(s, "${") {
			return 0, false, false // interpolated at run time
		}
		d, ok := ast.ParseDuration(strings.TrimSpace(s))
		return d, true, ok
	}
	if n, isNum := ast.NumberValue(e); isNum {
		d, ok := ast.DurationFromSeconds(n)
		return d, true, ok
	}
	if _, isLit := ast.LiteralValue(e); isLit {
		return 0, true, false
	}
	return 0, false, false
}
