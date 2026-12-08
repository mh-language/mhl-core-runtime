package mcpserver

import (
	"errors"
	"fmt"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/engine/runtime"
)

// An input of the wrong type is reported like a missing one — kind
// invalid_inputs — naming it under `invalid`, so a client can branch on it.
func TestToolErrorResultNamesAnInputOfTheWrongType(t *testing.T) {
	err := &runtime.InputValueError{Pipeline: "W", Input: "cmd", Type: "string[]", Err: errors.New(`input "cmd": "ls" is not valid JSON for a string[] value`)}
	r := toolErrorResult(err)
	sc, _ := r["structuredContent"].(map[string]any)
	if r["isError"] != true || sc["kind"] != "invalid_inputs" {
		t.Fatalf("result = %v", r)
	}
	if inv, _ := sc["invalid"].([]string); len(inv) != 1 || inv[0] != "cmd" {
		t.Fatalf("invalid = %v", sc["invalid"])
	}
}

// A step a guard stopped is kind guardrail, naming the check under `guard`.
func TestToolErrorResultNamesTheGuardThatRefused(t *testing.T) {
	refused := &runtime.GuardrailError{Agent: "Echo", Phase: "output", Check: "Policy.no_secrets", Reason: "quotes a key"}
	r := toolErrorResult(&runtime.StepError{Pipeline: "W", Step: "S", Kind: "guardrail", Err: fmt.Errorf("main.mh:3:5: %w", refused)})
	sc, _ := r["structuredContent"].(map[string]any)
	if r["isError"] != true || sc["kind"] != "guardrail" || sc["step"] != "S" {
		t.Fatalf("result = %v", r)
	}
	guard, _ := sc["guard"].(map[string]any)
	if guard["agent"] != "Echo" || guard["phase"] != "output" || guard["check"] != "Policy.no_secrets" {
		t.Fatalf("guard = %v", sc["guard"])
	}
}
