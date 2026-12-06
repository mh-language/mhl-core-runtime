//go:build !js

package tools

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
)

// envHelperVar makes the test binary, started as a child by
// TestCmdExecEnv, print the variables named on its command line and exit —
// a child that runs the same on every platform, with no shell or `env`.
const envHelperVar = "MHL_TOOLS_ENV_HELPER"

func TestMain(m *testing.M) {
	if os.Getenv(envHelperVar) == "1" {
		var b strings.Builder
		for _, name := range os.Args[1:] {
			v, ok := os.LookupEnv(name)
			fmt.Fprintf(&b, "%s=%t:%s;", name, ok, v)
		}
		fmt.Print(b.String())
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestCmdExecEnv(t *testing.T) {
	t.Setenv(envHelperVar, "1")
	t.Setenv("SEGREDO", "valor")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	run := func(env Env) string {
		t.Helper()
		r, err := Cmd{Env: env}.Exec(context.Background(), self, "SEGREDO", "A", "HOME_OR_PATH")
		if err != nil {
			t.Fatalf("Exec: %v", err)
		}
		return r.Stdout
	}
	if got := run(Env{}); got != "SEGREDO=true:valor;A=false:;HOME_OR_PATH=false:;" {
		t.Errorf("inherit: %q", got)
	}
	if got := run(Env{Remove: []string{"SEGREDO"}}); got != "SEGREDO=false:;A=false:;HOME_OR_PATH=false:;" {
		t.Errorf("env_remove: %q", got)
	}
	// env_clear drops the helper switch too, so the helper has to be
	// re-enabled through env — which is the point: only what env sets.
	got := run(Env{Clear: true, Set: map[string]string{"A": "1", envHelperVar: "1"}})
	if got != "SEGREDO=false:;A=true:1;HOME_OR_PATH=false:;" {
		t.Errorf("env_clear + env: %q", got)
	}
}
