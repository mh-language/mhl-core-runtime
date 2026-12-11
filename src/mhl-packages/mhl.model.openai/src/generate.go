package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/responses"
	"github.com/openai/openai-go/v4/shared"
)

// modelAPI is the two endpoints this extension uses: POST /responses for
// generate, POST /embeddings for embed.
type modelAPI interface {
	New(ctx context.Context, params responses.ResponseNewParams) (*responses.Response, error)
	Embed(ctx context.Context, params openai.EmbeddingNewParams) (*openai.CreateEmbeddingResponse, error)
}

type sdkClient struct{ client openai.Client }

func (s sdkClient) New(ctx context.Context, params responses.ResponseNewParams) (*responses.Response, error) {
	return s.client.Responses.New(ctx, params)
}

func (s sdkClient) Embed(ctx context.Context, params openai.EmbeddingNewParams) (*openai.CreateEmbeddingResponse, error) {
	return s.client.Embeddings.New(ctx, params)
}

// newAPI is the OpenAI client of one declaration. The process inherits no
// OPENAI_* variable: the key and the URL are the declaration's. An http://
// base_url is allowed only for a loopback host (a local OpenAI-compatible
// server): the SDK refuses to send the key in plain text anywhere else.
func newAPI(cfg config) (modelAPI, error) {
	opts := []option.RequestOption{option.WithAPIKey(cfg.APIKey), option.WithBaseURL(cfg.BaseURL)}
	if strings.HasPrefix(strings.ToLower(cfg.BaseURL), "http://") {
		opts = append(opts, option.WithUnsafeAllowHTTP())
	}
	return sdkClient{client: openai.NewClient(opts...)}, nil
}

// toolFunc runs one tool through the host: its value as JSON, or an error —
// a *wireErr with code "tool_error" is the tool's own failure, for the model.
type toolFunc func(ctx context.Context, name string, args map[string]any) (json.RawMessage, error)

// generate runs the model, and the function calls it asks for, until it
// answers. Every function call of a turn is run (one at a time, through the
// host) and all their outputs go back in the next request, chained to the
// previous response with previous_response_id: the API keeps the
// conversation (its default, store: true). It returns {text, usage, turns}.
func generate(ctx context.Context, api modelAPI, cfg config, req request, run toolFunc) (map[string]any, error) {
	params := responses.ResponseNewParams{
		Model: shared.ResponsesModel(cfg.Model),
		Input: responses.ResponseNewParamsInputUnion{OfString: openai.String(req.Prompt)},
	}
	if instructions := systemPrompt(cfg.System, req.Schema); instructions != "" {
		// Instructions are not carried over from a previous response: every
		// request sends them, as it sends the tools.
		params.Instructions = openai.String(instructions)
	}
	for _, t := range req.Tools {
		params.Tools = append(params.Tools, toolParam(t))
	}
	if cfg.MaxTokens > 0 {
		params.MaxOutputTokens = openai.Int(cfg.MaxTokens)
	}
	if cfg.Effort != "" {
		params.Reasoning = shared.ReasoningParam{Effort: shared.ReasoningEffort(cfg.Effort)}
	}

	var usage tokenUsage
	for turn := 1; turn <= cfg.MaxTurns; turn++ {
		resp, err := api.New(ctx, params)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			return nil, fmt.Errorf("openai api: %w", err)
		}
		usage.add(resp.Usage)
		switch resp.Status {
		case responses.ResponseStatusFailed:
			return nil, fmt.Errorf("the response failed: %s", resp.Error.Message)
		case responses.ResponseStatusIncomplete:
			if resp.IncompleteDetails.Reason == "max_output_tokens" {
				return nil, fmt.Errorf("the reply was cut off at max_output_tokens (%d): raise max_tokens in the declaration", cfg.MaxTokens)
			}
			return nil, fmt.Errorf("the response is incomplete: %s", resp.IncompleteDetails.Reason)
		}
		if refusal, ok := refusalText(resp); ok {
			return nil, fmt.Errorf("the model declined the request: %s", refusal)
		}
		outputs, err := runTools(ctx, resp, run)
		if err != nil {
			return nil, err
		}
		if len(outputs) == 0 {
			return map[string]any{"text": replyText(resp), "usage": usage.object(), "turns": turn}, nil
		}
		params.PreviousResponseID = openai.String(resp.ID)
		params.Input = responses.ResponseNewParamsInputUnion{OfInputItemList: outputs}
	}
	return nil, fmt.Errorf("the model was still calling tools after %d turns: raise max_turns in the declaration", cfg.MaxTurns)
}

// runTools runs every function call of resp and returns their outputs, in
// order. A tool's own failure is an output the model reads, prefixed
// "error: "; anything else (a cancelled call, a host that refused the
// request) ends the call.
func runTools(ctx context.Context, resp *responses.Response, run toolFunc) (responses.ResponseInputParam, error) {
	var outputs responses.ResponseInputParam
	for _, item := range resp.Output {
		if item.Type != "function_call" {
			continue
		}
		call := item.AsFunctionCall()
		var output string
		var args map[string]any
		if raw := strings.TrimSpace(call.Arguments); raw != "" {
			if err := json.Unmarshal([]byte(raw), &args); err != nil {
				outputs = append(outputs, functionOutput(call.CallID, "error: the arguments are not a JSON object: "+err.Error()))
				continue
			}
		}
		value, err := run(ctx, call.Name, args)
		var toolErr *wireErr
		switch {
		case errors.As(err, &toolErr) && toolErr.Code == "tool_error":
			output = "error: " + toolErr.Message
		case err != nil:
			return nil, fmt.Errorf("tool %s: %w", call.Name, err)
		default:
			output = resultText(value)
		}
		outputs = append(outputs, functionOutput(call.CallID, output))
	}
	return outputs, nil
}

func functionOutput(callID, output string) responses.ResponseInputItemUnionParam {
	return responses.ResponseInputItemUnionParam{
		OfFunctionCallOutput: &responses.ResponseInputItemFunctionCallOutputParam{
			CallID: openai.String(callID),
			Output: responses.ResponseInputItemFunctionCallOutputOutputUnionParam{OfString: openai.String(output)},
		},
	}
}

// resultText is a tool's value as the model reads it: a string as itself,
// anything else as JSON.
func resultText(v json.RawMessage) string {
	var s string
	if json.Unmarshal(v, &s) == nil {
		return s
	}
	if len(v) == 0 {
		return "null"
	}
	return string(v)
}

// replyText is the answer of the model's last response: the text of its
// messages, leaving out commentary (a progress note between tool calls).
func replyText(resp *responses.Response) string {
	var b strings.Builder
	for _, item := range resp.Output {
		if item.Type != "message" {
			continue
		}
		msg := item.AsMessage()
		if msg.Phase == responses.ResponseOutputMessagePhaseCommentary {
			continue
		}
		for _, c := range msg.Content {
			if c.Type == "output_text" {
				b.WriteString(c.Text)
			}
		}
	}
	return b.String()
}

// refusalText is the refusal of the model's response, if it gave one.
func refusalText(resp *responses.Response) (string, bool) {
	for _, item := range resp.Output {
		if item.Type != "message" {
			continue
		}
		for _, c := range item.AsMessage().Content {
			if c.Type == "refusal" {
				return c.Refusal, true
			}
		}
	}
	return "", false
}

// systemPrompt is the declaration's system prompt and, when the call passed
// a schema, the instruction to answer with JSON matching it. The runtime
// validates the reply against the schema itself.
func systemPrompt(system string, schema any) string {
	parts := []string{}
	if strings.TrimSpace(system) != "" {
		parts = append(parts, system)
	}
	if schema != nil {
		b, _ := json.Marshal(schema)
		parts = append(parts, "Reply with only a JSON value that matches this JSON Schema: no prose, no code fence.\n"+string(b))
	}
	return strings.Join(parts, "\n\n")
}

// toolParam is a tool the runtime offers, as a function tool. Not strict:
// strict mode requires every parameter, and a tool method's defaulted ones
// are optional.
func toolParam(t toolSpec) responses.ToolUnionParam {
	schema := t.InputSchema
	if schema == nil {
		schema = map[string]any{"type": "object", "properties": map[string]any{}}
	}
	fn := responses.FunctionToolParam{Name: t.Name, Parameters: schema, Strict: openai.Bool(false)}
	if t.Description != "" {
		fn.Description = openai.String(t.Description)
	}
	return responses.ToolUnionParam{OfFunction: &fn}
}

// tokenUsage sums the usage of every turn of one call. input_tokens counts
// every prompt token, cached or not; cache_read_input_tokens says how many
// were read from the cache, reasoning_tokens how many output tokens were
// reasoning.
type tokenUsage struct {
	input, output, cached, reasoning int64
}

func (u *tokenUsage) add(r responses.ResponseUsage) {
	u.input += r.InputTokens
	u.output += r.OutputTokens
	u.cached += r.InputTokensDetails.CachedTokens
	u.reasoning += r.OutputTokensDetails.ReasoningTokens
}

func (u tokenUsage) object() map[string]any {
	return map[string]any{
		"input_tokens":            u.input,
		"output_tokens":           u.output,
		"cache_read_input_tokens": u.cached,
		"reasoning_tokens":        u.reasoning,
	}
}
