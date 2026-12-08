package interpreter

import (
	"context"
	"testing"

	"github.com/mh-language/mhl-core-runtime/internal/features/telemetry"
	"github.com/mh-language/mhl-core-runtime/internal/features/tools"
)

func TestWithTraceEnv(t *testing.T) {
	const parent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	traced := telemetry.ExtractEnv(context.Background(), func(k string) string {
		if k == "TRACEPARENT" {
			return parent
		}
		return ""
	})

	cases := []struct {
		name  string
		ctx   context.Context
		env   tools.Env
		want  string // TRACEPARENT in the result's Set, "" = absent
		owned string // the call's own value, which must survive
	}{
		{"injected", traced, tools.Env{}, parent, ""},
		{"no trace", context.Background(), tools.Env{}, "", ""},
		{"call removes it", traced, tools.Env{Remove: []string{"traceparent"}}, "", ""},
		{"call sets it", traced, tools.Env{Set: map[string]string{"TraceParent": "mine"}}, "", "mine"},
		{"call clears the environment", traced, tools.Env{Clear: true}, "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var before map[string]string
			if tc.env.Set != nil {
				before = map[string]string{}
				for k, v := range tc.env.Set {
					before[k] = v
				}
			}
			got := withTraceEnv(tc.env, tc.ctx)
			if got.Set["TRACEPARENT"] != tc.want {
				t.Errorf("TRACEPARENT = %q, want %q", got.Set["TRACEPARENT"], tc.want)
			}
			if tc.owned != "" && got.Set["TraceParent"] != tc.owned {
				t.Errorf("the call's own value became %q", got.Set["TraceParent"])
			}
			if len(tc.env.Set) != len(before) {
				t.Errorf("withTraceEnv modified the caller's Set: %v", tc.env.Set)
			}
		})
	}
}
