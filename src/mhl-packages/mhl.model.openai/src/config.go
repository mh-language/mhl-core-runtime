package main

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

// Defaults of a declaration that leaves the property out.
const (
	defaultBaseURL  = "https://api.openai.com/v1"
	defaultMaxTurns = 20
)

// efforts are the reasoning efforts the Responses API takes; a model takes
// some of them.
var efforts = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}

// config is one `extension model Name from "mhl.model.openai" { ... }`
// declaration, read for each call.
type config struct {
	Name      string // the declaration's, for messages
	Model     string
	APIKey    string
	BaseURL   string
	MaxTokens int64 // 0: the model's own limit
	MaxTurns  int
	Effort    string
	System    string

	EmbeddingModel      string
	EmbeddingDimensions int64 // 0: the model's own
}

func readConfig(d declaration) (config, error) {
	cfg := config{Name: d.Name, BaseURL: defaultBaseURL, MaxTurns: defaultMaxTurns}
	for _, p := range d.Props {
		var err error
		switch p.Name {
		case "model":
			cfg.Model, err = stringProp(p)
		case "api_key":
			cfg.APIKey, err = stringProp(p)
		case "base_url":
			cfg.BaseURL, err = stringProp(p)
		case "system":
			cfg.System, err = stringProp(p)
		case "effort":
			cfg.Effort, err = oneOf(p, efforts)
		case "max_tokens":
			var n int
			n, err = positiveInt(p)
			cfg.MaxTokens = int64(n)
		case "max_turns":
			cfg.MaxTurns, err = positiveInt(p)
		case "embedding_model":
			cfg.EmbeddingModel, err = stringProp(p)
		case "embedding_dimensions":
			var n int
			n, err = positiveInt(p)
			cfg.EmbeddingDimensions = int64(n)
		default:
			err = fmt.Errorf("%s: unknown property %q", d.Name, p.Name)
		}
		if err != nil {
			return config{}, err
		}
	}
	if strings.TrimSpace(cfg.APIKey) == "" {
		return config{}, fmt.Errorf(`%s: api_key is required: api_key: env("OPENAI_API_KEY")`, d.Name)
	}
	return cfg, nil
}

// requireModel is the check generate makes: a declaration that only embeds
// needs no model.
func (c config) requireModel() error {
	if strings.TrimSpace(c.Model) == "" {
		return fmt.Errorf(`%s: model is required, e.g. model: "gpt-6.2-sol"`, c.Name)
	}
	return nil
}

// requireEmbeddingModel is the check embed makes. There is no default: a
// default would go stale, and the vectors of two models cannot be compared.
func (c config) requireEmbeddingModel() error {
	if strings.TrimSpace(c.EmbeddingModel) == "" {
		return fmt.Errorf(`%s: embedding_model is required to embed, e.g. embedding_model: "text-embedding-3-small"`, c.Name)
	}
	return nil
}

func stringProp(p property) (string, error) {
	var s string
	if err := json.Unmarshal(p.Value, &s); err != nil {
		return "", fmt.Errorf("%s must be a string", p.Name)
	}
	return s, nil
}

func oneOf(p property, values []string) (string, error) {
	s, err := stringProp(p)
	if err != nil {
		return "", err
	}
	for _, v := range values {
		if s == v {
			return s, nil
		}
	}
	return "", fmt.Errorf("%s must be one of %s, not %q", p.Name, strings.Join(values, ", "), s)
}

func positiveInt(p property) (int, error) {
	var f float64
	if err := json.Unmarshal(p.Value, &f); err != nil || f < 1 || f != math.Trunc(f) || f > math.MaxInt32 {
		return 0, fmt.Errorf("%s must be a positive whole number", p.Name)
	}
	return int(f), nil
}

// request is generate's arguments: the prompt, the JSON Schema the reply
// must match (when the agent call passed one), and the tools the model may
// call.
type request struct {
	Prompt string
	Schema any
	Tools  []toolSpec
}

// toolSpec is one tool the runtime offers: its name, what it is for, and the
// JSON Schema of its arguments.
type toolSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"input_schema"`
}

func readRequest(p callParams) (request, error) {
	var req request
	raw, ok := p.NamedArgs["prompt"]
	if !ok && len(p.Args) > 0 {
		raw, ok = p.Args[0], true
	}
	if !ok {
		return request{}, fmt.Errorf("generate: prompt is required")
	}
	if err := json.Unmarshal(raw, &req.Prompt); err != nil {
		return request{}, fmt.Errorf("generate: prompt must be a string")
	}
	if raw, ok := p.NamedArgs["schema"]; ok && string(raw) != "null" {
		if err := json.Unmarshal(raw, &req.Schema); err != nil {
			return request{}, fmt.Errorf("generate: schema: %v", err)
		}
	}
	if raw, ok := p.NamedArgs["tools"]; ok && string(raw) != "null" {
		if err := json.Unmarshal(raw, &req.Tools); err != nil {
			return request{}, fmt.Errorf("generate: tools must be an array of {name, description, input_schema}: %v", err)
		}
		for i, t := range req.Tools {
			if t.Name == "" {
				return request{}, fmt.Errorf("generate: tools[%d] has no name", i)
			}
		}
	}
	return req, nil
}
