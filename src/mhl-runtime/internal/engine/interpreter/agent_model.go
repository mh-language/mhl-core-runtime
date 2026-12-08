package interpreter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/engine/runtime"
	"github.com/mh-language/mhl-core-runtime/internal/engine/value"
	"github.com/mh-language/mhl-core-runtime/internal/extension"
	"github.com/mh-language/mhl-core-runtime/internal/features/auth"
	"github.com/mh-language/mhl-core-runtime/internal/features/telemetry"
	"github.com/mh-language/mhl-core-runtime/internal/features/tools"
	"github.com/mh-language/mhl-core-runtime/internal/lang/ast"
	"github.com/mh-language/mhl-core-runtime/internal/lang/types"
)

// modelEngine is a resolved `engine: Name` of one agent leg: the declared
// `extension model Name { ... }` it calls, and the tools (`tools:`) the model
// may call back while that call is in flight. Resolved once per leg, before
// any attempt — a missing extension or a bad tool is a configuration error,
// never retried.
type modelEngine struct {
	agentName string
	agent     *ast.Agent
	decl      extension.Declaration
	reg       *extension.Registry
	specs     []extension.ToolSpec
	tools     map[string]modelTool // by ToolSpec name
	toolMu    *sync.Mutex          // one tool call at a time
}

// modelTool is one tool method an agent offers its model.
type modelTool struct {
	label  string // Tool.method, as the program writes it
	tool   *ast.Tool
	method *ast.ToolMethod
}

// modelToolName is the name a model sees for Tool.method. A hyphen cannot
// appear in an mhl identifier, so the name is unambiguous, and it is valid
// for the providers' tool-name rules ([a-zA-Z0-9_-]).
func modelToolName(tool, method string) string { return tool + "-" + method }

// resolveModelEngine resolves the model extension agent's `engine:` names,
// and the tools its `tools:` offers.
func resolveModelEngine(ctx *evalCtx, agentName string, agent *ast.Agent, extName string, depth int) (*modelEngine, error) {
	if ctx == nil {
		return nil, fmt.Errorf("agent %q: engine %s needs a run scope", agentName, extName)
	}
	if p, refused := ast.AgentModelRefusedProperty(agent); refused {
		return nil, fmt.Errorf("agent %q: %s does not apply to a model engine (engine: %s); its model and settings are the extension's", agentName, p.Name, extName)
	}
	decl, ok := findExtensionDecl(ctx.prog, extName)
	if !ok {
		return nil, fmt.Errorf("agent %q: engine %s is not a declared extension: declare extension model %s from \"...\" { ... }", agentName, extName, extName)
	}
	kind, name, _, _ := ast.AsExtension(decl)
	if kind != extension.ModelKind {
		return nil, fmt.Errorf("agent %q: engine %s is an extension %s, not an extension %s", agentName, extName, kind, extension.ModelKind)
	}
	edecl, err := resolveExtensionDeclaration(ctx, decl, extension.ModelMethod, depth)
	if err != nil {
		return nil, fmt.Errorf("agent %q: %w", agentName, err)
	}
	reg := extRegistryOf(ctx)
	if _, err := reg.Lookup(kind, edecl.Provider); err != nil {
		return nil, fmt.Errorf("agent %q: %s.%s: %w", agentName, name, extension.ModelMethod, err)
	}
	m := &modelEngine{agentName: agentName, agent: agent, decl: edecl, reg: reg, tools: map[string]modelTool{}, toolMu: &sync.Mutex{}}
	refs, _, err := ast.AgentTools(agent)
	if err != nil {
		return nil, err
	}
	for _, ref := range refs {
		tool, ok := findTool(ctx.prog, ref.Tool)
		if !ok {
			return nil, fmt.Errorf("agent %q: tools: %s is not a declared tool", agentName, ref.Tool)
		}
		var methods []*ast.ToolMethod
		if ref.Method == "" {
			for _, method := range tool.Methods {
				if !method.Internal {
					methods = append(methods, method)
				}
			}
		} else {
			method := findToolMethod(tool, ref.Method)
			if method == nil {
				return nil, fmt.Errorf("agent %q: tools: tool %s has no method %s", agentName, ref.Tool, ref.Method)
			}
			if method.Internal {
				return nil, fmt.Errorf("agent %q: tools: %s.%s is internal to its tool", agentName, ref.Tool, ref.Method)
			}
			methods = append(methods, method)
		}
		for _, method := range methods {
			wire := modelToolName(tool.Name, method.Name)
			if _, dup := m.tools[wire]; dup {
				continue
			}
			m.tools[wire] = modelTool{label: tool.Name + "." + method.Name, tool: tool, method: method}
			m.specs = append(m.specs, extension.ToolSpec{
				Name:        wire,
				Description: toolMethodDescription(tool, method),
				InputSchema: toolMethodSchema(ctx, method),
			})
		}
	}
	return m, nil
}

// toolMethodDescription is what the model reads about a tool method: its
// `///` doc when it has one, else its signature.
func toolMethodDescription(tool *ast.Tool, method *ast.ToolMethod) string {
	if doc := strings.TrimSpace(method.Doc); doc != "" {
		return doc
	}
	params := make([]string, len(method.Params))
	for i, p := range method.Params {
		params[i] = p.Name
		if p.Type != nil {
			params[i] += ": " + p.Type.String()
		}
	}
	sig := tool.Name + "." + method.Name + "(" + strings.Join(params, ", ") + ")"
	if method.Returns != nil {
		sig += ": " + method.Returns.String()
	}
	return sig
}

// toolMethodSchema is the JSON Schema of the object a model passes as a tool
// method's arguments: one property per parameter, typed from its declared
// type (any when it has none), required unless it has a default.
func toolMethodSchema(ctx *evalCtx, method *ast.ToolMethod) map[string]any {
	props := map[string]any{}
	required := []string{}
	for _, p := range method.Params {
		prop := map[string]any{}
		if p.Type != nil {
			if t, ok := types.FromExprAlias(p.Type, ctx.aliasTypes); ok {
				prop = t.JSONSchema()
			}
		}
		props[p.Name] = prop
		if p.Default == nil {
			required = append(required, p.Name)
		}
	}
	return map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false}
}

// cacheKey is the part of the agent's cache key the engine contributes: the
// extension, its resolved properties and the tools offered. Hashed whole
// (traffic.RequestKey), so no property value is stored.
func (m *modelEngine) cacheKey() *agentModelCacheKey {
	props := make(map[string]any, len(m.decl.Props))
	for _, p := range m.decl.Props {
		props[p.Name] = p.Value
	}
	names := make([]string, 0, len(m.tools))
	for name := range m.tools {
		names = append(names, name)
	}
	sort.Strings(names)
	return &agentModelCacheKey{Extension: m.decl.Name, Provider: m.decl.Provider, Props: props, Tools: names}
}

type agentModelCacheKey struct {
	Extension string         `json:"extension"`
	Provider  string         `json:"provider,omitempty"`
	Props     map[string]any `json:"props,omitempty"`
	Tools     []string       `json:"tools,omitempty"`
}

// attempt is one call of the model: the extension's generate, with the
// prompt, the call's schema and the tools; while it runs, the model's tool
// calls come back through caller. timeout bounds the attempt like an ollama
// agent's (a retryable tools.ErrTimeout).
func (m *modelEngine) attempt(goctx context.Context, ctx *evalCtx, promptText, schemaText string, timeout time.Duration, depth int) (string, error) {
	named := map[string]extension.Value{"prompt": promptText}
	if strings.TrimSpace(schemaText) != "" {
		var schema any
		if err := json.Unmarshal([]byte(schemaText), &schema); err != nil {
			return "", fmt.Errorf("schema is not JSON: %w", err)
		}
		named["schema"] = schema
	}
	if len(m.specs) > 0 {
		specs := make([]any, len(m.specs))
		for i, s := range m.specs {
			specs[i] = map[string]any{"name": s.Name, "description": s.Description, "input_schema": s.InputSchema}
		}
		named["tools"] = specs
	}
	callCtx := goctx
	if timeout > 0 {
		var cancel context.CancelFunc
		callCtx, cancel = context.WithTimeout(goctx, timeout)
		defer cancel()
	}
	callCtx = extension.WithToolCaller(callCtx, m.caller(ctx, depth))
	result, err := m.reg.Call(callCtx, extension.CallRequest{Declaration: m.decl, Method: extension.ModelMethod, NamedArgs: named})
	if err != nil {
		if goctx.Err() == nil && errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("%s: %w after %s", m.decl.Name, tools.ErrTimeout, tools.FormatDuration(timeout))
		}
		return "", err
	}
	return m.readResult(goctx, result)
}

// readResult takes the response text from generate's result — {text, usage?,
// turns?} — and records its token usage on the attempt's span.
func (m *modelEngine) readResult(goctx context.Context, result any) (string, error) {
	obj, ok := result.(map[string]any)
	if !ok {
		return "", fmt.Errorf("%s.%s returned %s, want an object {text, usage?}", m.decl.Name, extension.ModelMethod, typeName(result))
	}
	text, ok := obj["text"].(string)
	if !ok {
		return "", fmt.Errorf("%s.%s returned no text", m.decl.Name, extension.ModelMethod)
	}
	if usage, ok := obj["usage"].(map[string]any); ok {
		if n, ok := usage["input_tokens"].(float64); ok {
			telemetry.Annotate(goctx, "", telemetry.InputTokens.Int(int(n)))
		}
		if n, ok := usage["output_tokens"].(float64); ok {
			telemetry.Annotate(goctx, "", telemetry.OutputTokens.Int(int(n)))
		}
	}
	if n, ok := obj["turns"].(float64); ok {
		telemetry.Annotate(goctx, "", telemetry.Turns.Int(int(n)))
	}
	return text, nil
}

// caller runs the tool methods a model asks for, each through the runtime:
// its arguments are checked against the method's parameters and types, it
// runs in the agent's scope under its own `mhl.tool` span, and its result —
// or its error, which the model reads — is redacted before it leaves.
func (m *modelEngine) caller(ctx *evalCtx, depth int) extension.ToolCaller {
	return func(goctx context.Context, name string, args map[string]any) (extension.Value, error) {
		t, ok := m.tools[name]
		if !ok {
			return nil, fmt.Errorf("no tool %q: the agent offers %s", name, strings.Join(m.toolNames(), ", "))
		}
		// A model may ask for several tools at once; they run one at a
		// time, like the statements of a step.
		m.toolMu.Lock()
		defer m.toolMu.Unlock()
		// The tools are this call's: an extension the tool itself calls
		// must not be able to call them back.
		goctx = extension.WithToolCaller(goctx, nil)
		spanCtx, span := telemetry.Start(goctx, "mhl.tool "+t.label, telemetry.Agent.String(m.agentName), telemetry.Tool.String(t.label))
		v, err := m.runTool(spanCtx, ctx, t, args, depth)
		telemetry.End(span, err)
		if agentTrace(m.agent) {
			status := "ok"
			if err != nil {
				status = "error"
			}
			fmt.Fprintf(ctx.out, "agent %s: tool %s: %s\n", m.agentName, t.label, status)
		}
		if err != nil {
			return nil, errors.New(auth.Redact(err.Error()))
		}
		return v, nil
	}
}

func (m *modelEngine) runTool(goctx context.Context, ctx *evalCtx, t modelTool, args map[string]any, depth int) (any, error) {
	for key := range args {
		if !hasParam(t.method, key) {
			return nil, fmt.Errorf("%s has no parameter %q", t.label, key)
		}
	}
	// A tool method takes positional arguments, and only trailing ones may
	// take their defaults: the model's named arguments map onto the prefix
	// up to the last one it gave.
	last := -1
	for i, p := range t.method.Params {
		if _, ok := args[p.Name]; ok {
			last = i
		}
	}
	var positional []any
	for i, p := range t.method.Params {
		v, ok := args[p.Name]
		switch {
		case ok:
		case p.Default == nil:
			return nil, fmt.Errorf("%s: missing argument %q", t.label, p.Name)
		case i < last:
			return nil, fmt.Errorf("%s: give %q too: an argument after it was given, and only the last ones may be left out", t.label, p.Name)
		default:
			continue // a trailing one: it takes its default
		}
		positional = append(positional, v)
	}
	child := *ctx
	child.goctx = goctx
	result, err := invokeToolMethod(&child, t.tool, t.method.Name, positional, depth)
	if err != nil {
		if isControlSignal(err) {
			return nil, fmt.Errorf("%s: a tool a model calls cannot pause, break, goto or complete the run", t.label)
		}
		return nil, err
	}
	result, err = value.Materialize(result)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", t.label, err)
	}
	return runtime.RedactVars(map[string]any{"v": result})["v"], nil
}

func hasParam(method *ast.ToolMethod, name string) bool {
	for _, p := range method.Params {
		if p.Name == name {
			return true
		}
	}
	return false
}

func (m *modelEngine) toolNames() []string {
	names := make([]string, 0, len(m.tools))
	for name := range m.tools {
		names = append(names, name)
	}
	sort.Strings(names)
	if len(names) == 0 {
		return []string{"none"}
	}
	return names
}
