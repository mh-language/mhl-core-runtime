package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"google.golang.org/genai"
)

// modelAPI is the two endpoints this extension uses: models.generateContent
// for generate, models.batchEmbedContents (through EmbedContent) for embed.
type modelAPI interface {
	GenerateContent(ctx context.Context, model string, contents []*genai.Content, config *genai.GenerateContentConfig) (*genai.GenerateContentResponse, error)
	EmbedContent(ctx context.Context, model string, contents []*genai.Content, config *genai.EmbedContentConfig) (*genai.EmbedContentResponse, error)
}

// newAPI is the Gemini API client of one declaration. The process inherits
// no GEMINI_*/GOOGLE_* variable: the key and the URL are the declaration's.
func newAPI(cfg config) (modelAPI, error) {
	client, err := genai.NewClient(context.Background(), &genai.ClientConfig{
		APIKey:      cfg.APIKey,
		Backend:     genai.BackendGeminiAPI,
		HTTPOptions: genai.HTTPOptions{BaseURL: cfg.BaseURL},
	})
	if err != nil {
		return nil, fmt.Errorf("gemini api client: %w", err)
	}
	return client.Models, nil
}

// toolFunc runs one tool through the host: its value as JSON, or an error —
// a *wireErr with code "tool_error" is the tool's own failure, for the model.
type toolFunc func(ctx context.Context, name string, args map[string]any) (json.RawMessage, error)

// generate runs the model, and the function calls it asks for, until it
// answers: the manual function-calling loop of generateContent. Every
// function call of a turn is run (one at a time, through the host) and all
// their responses go back in one user turn, after the model's turn as it
// came (its thought signatures included). It returns {text, usage, turns}.
func generate(ctx context.Context, api modelAPI, cfg config, req request, run toolFunc) (map[string]any, error) {
	config := &genai.GenerateContentConfig{MaxOutputTokens: cfg.MaxTokens}
	if system := systemPrompt(cfg.System, req.Schema); system != "" {
		config.SystemInstruction = genai.NewContentFromText(system, genai.RoleUser)
	}
	if len(req.Tools) > 0 {
		decls := make([]*genai.FunctionDeclaration, 0, len(req.Tools))
		for _, t := range req.Tools {
			decls = append(decls, functionDeclaration(t))
		}
		config.Tools = []*genai.Tool{{FunctionDeclarations: decls}}
	}
	if cfg.Effort != "" {
		config.ThinkingConfig = &genai.ThinkingConfig{ThinkingLevel: genai.ThinkingLevel(strings.ToUpper(cfg.Effort))}
	}
	contents := []*genai.Content{genai.NewContentFromText(req.Prompt, genai.RoleUser)}

	var usage tokenUsage
	for turn := 1; turn <= cfg.MaxTurns; turn++ {
		resp, err := api.GenerateContent(ctx, cfg.Model, contents, config)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			return nil, fmt.Errorf("gemini api: %w", err)
		}
		usage.add(resp.UsageMetadata)
		if fb := resp.PromptFeedback; fb != nil && fb.BlockReason != "" {
			return nil, blockedError("the prompt was blocked", string(fb.BlockReason), fb.BlockReasonMessage)
		}
		if len(resp.Candidates) == 0 || resp.Candidates[0] == nil {
			return nil, errors.New("the model returned no candidate")
		}
		cand := resp.Candidates[0]
		if err := finishError(cand, cfg); err != nil {
			return nil, err
		}
		calls := functionCalls(cand.Content)
		if len(calls) == 0 {
			return map[string]any{"text": replyText(cand.Content), "usage": usage.object(), "turns": turn}, nil
		}
		parts, err := runTools(ctx, calls, run)
		if err != nil {
			return nil, err
		}
		contents = append(contents, cand.Content, genai.NewContentFromParts(parts, genai.RoleUser))
	}
	return nil, fmt.Errorf("the model was still calling tools after %d turns: raise max_turns in the declaration", cfg.MaxTurns)
}

// finishError is the error a candidate's finish reason means, if any: a
// reply cut off at max tokens, or one the API stopped (safety, recitation,
// a malformed function call, ...). STOP, an unset reason and anything the
// API adds later that is not a stop are a finished reply.
func finishError(cand *genai.Candidate, cfg config) error {
	switch cand.FinishReason {
	case "", genai.FinishReasonUnspecified, genai.FinishReasonStop:
		return nil
	case genai.FinishReasonMaxTokens:
		return fmt.Errorf("the reply was cut off at max_output_tokens (%d): raise max_tokens in the declaration", cfg.MaxTokens)
	case genai.FinishReasonSafety, genai.FinishReasonRecitation, genai.FinishReasonBlocklist,
		genai.FinishReasonProhibitedContent, genai.FinishReasonSPII, genai.FinishReasonModelArmor:
		return blockedError("the model declined the request", string(cand.FinishReason), cand.FinishMessage)
	default:
		return blockedError("the reply did not finish", string(cand.FinishReason), cand.FinishMessage)
	}
}

func blockedError(what, reason, message string) error {
	msg := what + " (" + strings.ToLower(reason) + ")"
	if message != "" {
		msg += ": " + message
	}
	return errors.New(msg)
}

// functionCalls are the function calls of the model's turn, in order.
func functionCalls(c *genai.Content) []*genai.FunctionCall {
	if c == nil {
		return nil
	}
	var calls []*genai.FunctionCall
	for _, p := range c.Parts {
		if p != nil && p.FunctionCall != nil {
			calls = append(calls, p.FunctionCall)
		}
	}
	return calls
}

// runTools runs every function call and returns their function responses,
// in order: {"output": value} or, for a tool's own failure, {"error":
// message}, which the model reads. Anything else (a cancelled call, a host
// that refused the request) ends the call.
func runTools(ctx context.Context, calls []*genai.FunctionCall, run toolFunc) ([]*genai.Part, error) {
	parts := make([]*genai.Part, 0, len(calls))
	for _, call := range calls {
		response := map[string]any{}
		value, err := run(ctx, call.Name, call.Args)
		var toolErr *wireErr
		switch {
		case errors.As(err, &toolErr) && toolErr.Code == "tool_error":
			response["error"] = toolErr.Message
		case err != nil:
			return nil, fmt.Errorf("tool %s: %w", call.Name, err)
		default:
			response["output"] = resultValue(value)
		}
		parts = append(parts, &genai.Part{FunctionResponse: &genai.FunctionResponse{
			ID:       call.ID,
			Name:     call.Name,
			Response: response,
		}})
	}
	return parts, nil
}

// resultValue is a tool's value as the function response carries it: the
// decoded JSON value, null for none.
func resultValue(v json.RawMessage) any {
	var value any
	if len(v) == 0 || json.Unmarshal(v, &value) != nil {
		return nil
	}
	return value
}

// replyText is the text of the model's last turn, leaving out its thoughts.
func replyText(c *genai.Content) string {
	if c == nil {
		return ""
	}
	var b strings.Builder
	for _, p := range c.Parts {
		if p != nil && !p.Thought {
			b.WriteString(p.Text)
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

// functionDeclaration is a tool the runtime offers, its parameters as the
// JSON Schema the runtime made.
func functionDeclaration(t toolSpec) *genai.FunctionDeclaration {
	schema := t.InputSchema
	if schema == nil {
		schema = map[string]any{"type": "object", "properties": map[string]any{}}
	}
	return &genai.FunctionDeclaration{Name: t.Name, Description: t.Description, ParametersJsonSchema: schema}
}

// tokenUsage sums the usage of every turn of one call. input_tokens counts
// every prompt token, cached or not; cache_read_input_tokens says how many
// were read from the cache. output_tokens counts the reply and the
// thinking, thoughts_tokens the thinking alone.
type tokenUsage struct {
	input, output, cached, thoughts int64
}

func (u *tokenUsage) add(m *genai.GenerateContentResponseUsageMetadata) {
	if m == nil {
		return
	}
	u.input += int64(m.PromptTokenCount) + int64(m.ToolUsePromptTokenCount)
	u.output += int64(m.CandidatesTokenCount) + int64(m.ThoughtsTokenCount)
	u.cached += int64(m.CachedContentTokenCount)
	u.thoughts += int64(m.ThoughtsTokenCount)
}

func (u tokenUsage) object() map[string]any {
	return map[string]any{
		"input_tokens":            u.input,
		"output_tokens":           u.output,
		"cache_read_input_tokens": u.cached,
		"thoughts_tokens":         u.thoughts,
	}
}
