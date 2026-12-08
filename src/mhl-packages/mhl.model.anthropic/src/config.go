package main

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

// Defaults of a declaration that leaves the property out.
const (
	defaultModel     = "claude-opus-5-5"
	defaultBaseURL   = "https://api.anthropic.com"
	defaultMaxTokens = 16000
	defaultMaxTurns  = 20
)

// fallbackModels are the models server-side refusal fallbacks are on for by
// default (fallbacks: "default"): the ones that take the `fallbacks`
// parameter. Any other model has them off unless the declaration says
// fallbacks: "default".
var fallbackModels = map[string]bool{
	"claude-fable-5-2":  true,
	"claude-fable-5-1":  true,
	"claude-opus-5-5":   true,
	"claude-opus-5":     true,
	"claude-sonnet-5-5": true,
}

var efforts = []string{"low", "medium", "high", "xhigh", "max"}

// config is one `extension model Name from "mhl.model.anthropic" { ... }`
// declaration, read for each call.
type config struct {
	Model     string
	APIKey    string
	BaseURL   string
	MaxTokens int64
	MaxTurns  int
	Effort    string
	System    string
	Fallbacks bool
}

func readConfig(d declaration) (config, error) {
	cfg := config{Model: defaultModel, BaseURL: defaultBaseURL, MaxTokens: defaultMaxTokens, MaxTurns: defaultMaxTurns}
	fallbacks := ""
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
		case "fallbacks":
			fallbacks, err = oneOf(p, []string{"default", "off"})
		case "max_tokens":
			var n int
			n, err = positiveInt(p)
			cfg.MaxTokens = int64(n)
		case "max_turns":
			cfg.MaxTurns, err = positiveInt(p)
		default:
			err = fmt.Errorf("%s: unknown property %q", d.Name, p.Name)
		}
		if err != nil {
			return config{}, err
		}
	}
	if strings.TrimSpace(cfg.APIKey) == "" {
		return config{}, fmt.Errorf(`%s: api_key is required: api_key: env("ANTHROPIC_API_KEY")`, d.Name)
	}
	if strings.TrimSpace(cfg.Model) == "" {
		return config{}, fmt.Errorf("%s: model is empty", d.Name)
	}
	switch fallbacks {
	case "default":
		cfg.Fallbacks = true
	case "":
		cfg.Fallbacks = fallbackModels[cfg.Model]
	}
	return cfg, nil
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
