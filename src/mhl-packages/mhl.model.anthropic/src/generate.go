package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

// messagesAPI is the one endpoint generate uses: POST /v1/messages.
type messagesAPI interface {
	New(ctx context.Context, params anthropic.BetaMessageNewParams) (*anthropic.BetaMessage, error)
}

type sdkMessages struct{ client anthropic.Client }

func (s sdkMessages) New(ctx context.Context, params anthropic.BetaMessageNewParams) (*anthropic.BetaMessage, error) {
	return s.client.Beta.Messages.New(ctx, params)
}

// newAPI is the Claude API client of one declaration. The process inherits
// no ANTHROPIC_* variable: the key and the URL are the declaration's.
func newAPI(cfg config) messagesAPI {
	return sdkMessages{client: anthropic.NewClient(
		option.WithAPIKey(cfg.APIKey),
		option.WithBaseURL(cfg.BaseURL),
	)}
}

// toolFunc runs one tool through the host: its value as JSON, or an error —
// a *wireErr with code "tool_error" is the tool's own failure, for the model.
type toolFunc func(ctx context.Context, name string, args map[string]any) (json.RawMessage, error)

// generate runs the model, and the tools it asks for, until it answers: the
// manual tool-use loop of the Messages API. Every tool_use block of a turn is
// run (one at a time, through the host) and all their results go back in one
// user message. It returns {text, usage, turns}.
func generate(ctx context.Context, api messagesAPI, cfg config, req request, run toolFunc) (map[string]any, error) {
	params := anthropic.BetaMessageNewParams{
		Model:     anthropic.Model(cfg.Model),
		MaxTokens: cfg.MaxTokens,
		Messages:  []anthropic.BetaMessageParam{anthropic.NewBetaUserMessage(anthropic.NewBetaTextBlock(req.Prompt))},
		// The tools and the system prompt are the same each turn, and the
		// conversation only grows: cache the prefix.
		CacheControl: anthropic.NewBetaCacheControlEphemeralParam(),
	}
	if system := systemPrompt(cfg.System, req.Schema); system != "" {
		params.System = []anthropic.BetaTextBlockParam{{Text: system}}
	}
	for _, t := range req.Tools {
		params.Tools = append(params.Tools, toolParam(t))
	}
	if cfg.Effort != "" {
		params.OutputConfig = anthropic.BetaOutputConfigParam{Effort: anthropic.BetaOutputConfigEffort(cfg.Effort)}
	}
	if cfg.Fallbacks {
		// A request the model declines is served by the fallback model the
		// API picks for the refusal's category, within the same call.
		params.Fallbacks = anthropic.BetaFallbacksParamOfDefault()
		params.Betas = append(params.Betas, anthropic.AnthropicBetaServerSideFallback2026_07_01)
	}

	var usage tokenUsage
	for turn := 1; turn <= cfg.MaxTurns; turn++ {
		resp, err := api.New(ctx, params)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			return nil, fmt.Errorf("claude api: %w", err)
		}
		usage.add(resp.Usage)
		switch resp.StopReason {
		case anthropic.BetaStopReasonRefusal:
			return nil, refusalError(resp.StopDetails)
		case anthropic.BetaStopReasonMaxTokens:
			return nil, fmt.Errorf("the reply was cut off at max_tokens (%d): raise max_tokens in the declaration", cfg.MaxTokens)
		case anthropic.BetaStopReasonToolUse:
			params.Messages = append(params.Messages, resp.ToParam())
			results, err := runTools(ctx, resp, run)
			if err != nil {
				return nil, err
			}
			params.Messages = append(params.Messages, anthropic.NewBetaUserMessage(results...))
		case anthropic.BetaStopReasonPauseTurn:
			params.Messages = append(params.Messages, resp.ToParam())
		default:
			return map[string]any{"text": replyText(resp), "usage": usage.object(), "turns": turn}, nil
		}
	}
	return nil, fmt.Errorf("the model was still calling tools after %d turns: raise max_turns in the declaration", cfg.MaxTurns)
}

// runTools runs every tool_use block of resp and returns their tool_result
// blocks, in order. A tool's own failure is a result with is_error, which
// the model reads; anything else (a cancelled call, a host that refused the
// request) ends the call.
func runTools(ctx context.Context, resp *anthropic.BetaMessage, run toolFunc) ([]anthropic.BetaContentBlockParamUnion, error) {
	var results []anthropic.BetaContentBlockParamUnion
	for _, block := range resp.Content {
		use, ok := block.AsAny().(anthropic.BetaToolUseBlock)
		if !ok {
			continue
		}
		var args map[string]any
		if raw := use.JSON.Input.Raw(); raw != "" {
			if err := json.Unmarshal([]byte(raw), &args); err != nil {
				results = append(results, anthropic.NewBetaToolResultBlock(use.ID, "the arguments are not a JSON object: "+err.Error(), true))
				continue
			}
		}
		value, err := run(ctx, use.Name, args)
		var toolErr *wireErr
		switch {
		case errors.As(err, &toolErr) && toolErr.Code == "tool_error":
			results = append(results, anthropic.NewBetaToolResultBlock(use.ID, toolErr.Message, true))
		case err != nil:
			return nil, fmt.Errorf("tool %s: %w", use.Name, err)
		default:
			results = append(results, anthropic.NewBetaToolResultBlock(use.ID, resultText(value), false))
		}
	}
	return results, nil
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

// replyText is the text of the model's last reply.
func replyText(resp *anthropic.BetaMessage) string {
	var b strings.Builder
	for _, block := range resp.Content {
		if text, ok := block.AsAny().(anthropic.BetaTextBlock); ok {
			b.WriteString(text.Text)
		}
	}
	return b.String()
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

// toolParam is a tool the runtime offers, as the API takes it.
func toolParam(t toolSpec) anthropic.BetaToolUnionParam {
	schema := anthropic.BetaToolInputSchemaParam{ExtraFields: map[string]any{}}
	for key, v := range t.InputSchema {
		switch key {
		case "type":
		case "properties":
			schema.Properties = v
		case "required":
			if list, ok := v.([]any); ok {
				for _, r := range list {
					if s, ok := r.(string); ok {
						schema.Required = append(schema.Required, s)
					}
				}
			}
		default:
			schema.ExtraFields[key] = v
		}
	}
	if schema.Properties == nil {
		schema.Properties = map[string]any{}
	}
	tool := anthropic.BetaToolParam{Name: t.Name, InputSchema: schema}
	if t.Description != "" {
		tool.Description = anthropic.String(t.Description)
	}
	return anthropic.BetaToolUnionParam{OfTool: &tool}
}

func refusalError(d anthropic.BetaRefusalStopDetails) error {
	msg := "the model declined the request"
	if d.Category != "" {
		msg += " (" + string(d.Category) + ")"
	}
	if d.Explanation != "" {
		msg += ": " + d.Explanation
	}
	return errors.New(msg)
}

// tokenUsage sums the usage of every turn of one call. input_tokens counts
// every prompt token, cached or not; the cache fields say how many of them
// were read from or written to the cache.
type tokenUsage struct {
	input, output, cacheRead, cacheWrite int64
}

func (u *tokenUsage) add(r anthropic.BetaUsage) {
	u.input += r.InputTokens + r.CacheReadInputTokens + r.CacheCreationInputTokens
	u.output += r.OutputTokens
	u.cacheRead += r.CacheReadInputTokens
	u.cacheWrite += r.CacheCreationInputTokens
}

func (u tokenUsage) object() map[string]any {
	return map[string]any{
		"input_tokens":                u.input,
		"output_tokens":               u.output,
		"cache_read_input_tokens":     u.cacheRead,
		"cache_creation_input_tokens": u.cacheWrite,
	}
}
