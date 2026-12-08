package extension

import "context"

// ModelKind is the extension kind of a model engine: an extension an agent
// names as its `engine:` (`extension model Claude from "mhl.model.anthropic"
// { ... }`, `agent A { engine: Claude }`). The runtime calls its
// ModelMethod with the prompt and the tools the agent offers, and serves
// the model's tool calls while that call is in flight (ToolCaller).
const ModelKind = "model"

// ModelMethod is the method a model extension serves, called with the named
// arguments `prompt` (string), `schema` (object, absent without one), and
// `tools` (an array of ToolSpec, absent when the agent offers none). It
// returns an object whose `text` is the agent's response; `usage`
// ({input_tokens, output_tokens}) and `turns` are optional.
const ModelMethod = "generate"

// ToolSpec describes one tool a model may call: its wire name, what it does,
// and the JSON Schema of the object its arguments form.
type ToolSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"input_schema"`
}

// ToolCaller runs a tool a model asked for, by its ToolSpec name, with the
// arguments the model wrote. The error is the tool's own failure, which a
// model engine hands back to the model rather than failing the call.
type ToolCaller func(ctx context.Context, name string, args map[string]any) (Value, error)

type toolCallerKey struct{}

// WithToolCaller returns ctx carrying caller, for an Instance.Call whose
// extension may ask the host to run a tool while the call is in flight (an
// out-of-process extension through the `tool.call` request).
func WithToolCaller(ctx context.Context, caller ToolCaller) context.Context {
	return context.WithValue(ctx, toolCallerKey{}, caller)
}

// ToolCallerFrom returns the ToolCaller ctx carries, or nil.
func ToolCallerFrom(ctx context.Context) ToolCaller {
	caller, _ := ctx.Value(toolCallerKey{}).(ToolCaller)
	return caller
}
