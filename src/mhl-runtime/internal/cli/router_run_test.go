package cli_test

import (
	"encoding/json"
	"strings"
	"testing"
)

const routerRunAgents = `
agent Billing { command: "echo" args: ["billing:", "${prompt}"] }
agent Support { command: "echo" args: ["support:", "${prompt}"] }
`

// A router answers `.run(...)` like an agent: its select hook picks the
// agent, which runs with the call's arguments.
func TestRouterRunPicksAndRunsAnAgent(t *testing.T) {
	out, err := runSpawn(t, routerRunAgents+`
router Frontdesk {
    agents: [Billing, Support]
    on select(prompt) {
        if (prompt.contains("invoice")) return nameof(Billing)
        return nameof(Support)
    }
}

pipeline P {
    step S {
        log(Frontdesk.run(prompt: "invoice 7"))
        log(Frontdesk.delegate(prompt: "locked out"))
    }
}
`)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	for _, want := range []string{"billing: invoice 7", "support: locked out"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

// The hook's second parameter carries what the call passed besides the
// prompt, so a router can decide on an input.
func TestRouterSelectReadsTheCall(t *testing.T) {
	out, err := runSpawn(t, `
agent Billing { input tier: string = "free" command: "echo" args: ["billing:", "${tier}", "${prompt}"] }
agent Support { input tier: string = "free" command: "echo" args: ["support:", "${tier}", "${prompt}"] }

router Frontdesk {
    agents: [Billing, Support]
    on select(prompt, call) {
        if (call.inputs.tier == "gold") return nameof(Billing)
        if (call.schema != null) return nameof(Billing)
        return nameof(Support)
    }
}

pipeline P {
    step S {
        log(Frontdesk.run(prompt: "a", tier: "gold"))
        log(Frontdesk.run(prompt: "b"))
        log(Frontdesk.select(prompt: "c", schema: "{}"))
        log(Frontdesk.select(prompt: "d", tier: "gold"))
    }
}
`)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	want := "billing: gold a\nsupport: free b\nBilling\nBilling\n"
	if !strings.Contains(out, want) {
		t.Errorf("want %q in:\n%s", want, out)
	}
}

// `spawn` accepts a router: each call of a fan-out is routed on its own.
func TestSpawnRoutesEachCall(t *testing.T) {
	out, err := runSpawn(t, routerRunAgents+`
router Frontdesk {
    agents: [Billing, Support]
    on select(prompt) {
        if (prompt.contains("invoice")) return nameof(Billing)
        return nameof(Support)
    }
}

pipeline P {
    step S {
        spawn replies = Frontdesk.run(prompt: m) for m in ["invoice 1", "login", "invoice 2"]
        spawn one = Frontdesk.delegate(prompt: "password")
        wait replies, one timeout 10s
        for (var r in replies) { log(r.result) }
        log(one.result)
    }
}
`)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	want := "billing: invoice 1\nsupport: login\nbilling: invoice 2\nsupport: password\n"
	if !strings.Contains(out, want) {
		t.Errorf("want %q in:\n%s", want, out)
	}
}

// The older property spelling still runs.
func TestRouterSelectPropertyStillRuns(t *testing.T) {
	out, err := runSpawn(t, routerRunAgents+`
router Frontdesk {
    agents: [Billing, Support]
    select: (prompt) -> nameof(Support)
}

pipeline P {
    step S { log(Frontdesk.run(prompt: "hi")) }
}
`)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if !strings.Contains(out, "support: hi") {
		t.Errorf("unexpected output:\n%s", out)
	}
}

const routerDecideSrc = routerRunAgents + `
agent Judge { command: "sh" args: ["-c", "printf Support"] }

router Frontdesk {
    agents: [Billing, Support]
    on select(prompt) {
        if (prompt.contains("invoice")) return nameof(Billing)
    }
    decider: Judge
}

pipeline P {
    step S {
        var a = Frontdesk.decide(prompt: "invoice 7")
        var b = Frontdesk.decide(prompt: "locked out")
        log("${a.agent} by ${a.by}; ${b.agent} by ${b.by}")
        log(Frontdesk.run(prompt: "locked out"))
    }
}
`

// decide() makes the whole decision without running the agent, and says who
// made it; select() alone cannot tell what the decider would pick.
func TestRouterDecideReportsAgentAndSource(t *testing.T) {
	out, err := runSpawn(t, routerDecideSrc)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	for _, want := range []string{"Billing by select; Support by decider", "support: locked out"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

// A router that cannot decide fails decide() as it fails run().
func TestRouterDecideFailsWithoutADecision(t *testing.T) {
	out, err := runSpawn(t, routerRunAgents+`
router Frontdesk {
    agents: [Billing, Support]
    on select(prompt) { return null }
}

pipeline P {
    step S { log(Frontdesk.decide(prompt: "x")) }
}
`)
	if err == nil || !strings.Contains(err.Error(), "Frontdesk.decide: select did not resolve an agent") {
		t.Fatalf("expected a decide error, got %v\n%s", err, out)
	}
}

// --format jsonl carries one "router" event per decision, with the step.
func TestRouterEventsInJSONL(t *testing.T) {
	out, err := runSpawn(t, routerDecideSrc, "--format", "jsonl")
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	var got []string
	for _, line := range strings.Split(out, "\n") {
		var ev map[string]any
		if json.Unmarshal([]byte(line), &ev) != nil || ev["type"] != "router" {
			continue
		}
		if ev["step"] != "S" || ev["router"] != "Frontdesk" {
			t.Errorf("unexpected event: %s", line)
		}
		got = append(got, ev["agent"].(string)+"/"+ev["by"].(string))
	}
	want := "Billing/select Support/decider Support/decider"
	if strings.Join(got, " ") != want {
		t.Errorf("router events = %v, want %s\n%s", got, want, out)
	}
}

// delegate, decide and select are router calls only on a declared router: a
// tool may name its own methods so.
func TestToolMethodsMayShareRouterMethodNames(t *testing.T) {
	out, err := runSpawn(t, `
tool Policy {
    decide(x: string): string -> "decided " + x
    select(x: string): string -> "selected " + x
    delegate(x: string): string -> "delegated " + x
}

pipeline P {
    step S {
        var a = Policy.decide("a")
        var b = Policy.select("b")
        var c = Policy.delegate("c")
        log("${a}; ${b}; ${c}")
    }
}
`)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if !strings.Contains(out, "decided a; selected b; delegated c") {
		t.Errorf("unexpected output:\n%s", out)
	}
}

// A router may list another router: each decides in turn, on the same
// prompt, and each decision is reported.
func TestRouterListsARouter(t *testing.T) {
	src := `
agent Billing { command: "echo" args: ["billing:", "${prompt}"] }
agent Refunds { command: "echo" args: ["refunds:", "${prompt}"] }
agent Support { command: "echo" args: ["support:", "${prompt}"] }
agent Judge { command: "sh" args: ["-c", "printf Money"] }

router Money {
    description: "Invoices and refunds"
    agents: [Billing, Refunds]
    on select(prompt) {
        if (prompt.contains("refund")) return nameof(Refunds)
        return nameof(Billing)
    }
}

router Frontdesk {
    agents: [Money, Support]
    on select(prompt) {
        if (prompt.contains("login")) return nameof(Support)
    }
    decider: Judge
}

pipeline P {
    step S {
        log(Frontdesk.run(prompt: "refund me"))
        log(Frontdesk.run(prompt: "login broken"))
        var d = Frontdesk.decide(prompt: "an invoice")
        log("${d.agent} by ${d.by}")
    }
}
`
	out, err := runSpawn(t, src)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	want := "refunds: refund me\nsupport: login broken\nMoney by decider\n"
	if !strings.Contains(out, want) {
		t.Errorf("want %q in:\n%s", want, out)
	}

	out, err = runSpawn(t, src, "--format", "jsonl")
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	var got []string
	for _, line := range strings.Split(out, "\n") {
		var ev map[string]any
		if json.Unmarshal([]byte(line), &ev) == nil && ev["type"] == "router" {
			got = append(got, ev["router"].(string)+">"+ev["agent"].(string)+"/"+ev["by"].(string))
		}
	}
	wantEvents := "Frontdesk>Money/decider Money>Refunds/select Frontdesk>Support/select Frontdesk>Money/decider"
	if strings.Join(got, " ") != wantEvents {
		t.Errorf("router events = %v, want %s", got, wantEvents)
	}
}

// Routers that list each other fail the call instead of looping.
func TestRouterCycleFails(t *testing.T) {
	out, err := runSpawn(t, `
agent A { command: "echo" args: ["a"] }

router One {
    agents: [A, Two]
    on select(prompt) { return nameof(Two) }
}

router Two {
    agents: [One]
    on select(prompt) { return nameof(One) }
}

pipeline P {
    step S { log(One.run(prompt: "x")) }
}
`)
	_ = out
	if err == nil || !strings.Contains(err.Error()+out, "routes back to itself") {
		t.Fatalf("expected a cycle error, got %v\n%s", err, out)
	}
}

// A router in `fallback:` picks, for the failed call, which of its agents is
// the leg — on the call's prompt and inputs.
func TestRouterAsFallback(t *testing.T) {
	out, err := runSpawn(t, `
agent Primary {
    input tier: string = "free"
    command: "sh"
    args: ["-c", "exit 3"]
    fallback: [Backup]
}
agent Cheap { input tier: string = "free" command: "echo" args: ["cheap:", "${prompt}"] }
agent Strong { input tier: string = "free" command: "echo" args: ["strong:", "${prompt}"] }

router Backup {
    agents: [Cheap, Strong]
    on select(prompt, call) {
        if (call.inputs.tier == "gold") return nameof(Strong)
        return nameof(Cheap)
    }
}

pipeline P {
    step S {
        log(Primary.run(prompt: "a"))
        log(Primary.run(prompt: "b", tier: "gold"))
    }
}
`)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	want := "cheap: a\nstrong: b\n"
	if !strings.Contains(out, want) {
		t.Errorf("want %q in:\n%s", want, out)
	}
}

// The decider is called as Decider.run(...) would be: its hooks, guard and
// fallback apply to the decision call.
func TestDeciderRunsLikeAnAgentCall(t *testing.T) {
	src := func(decider string) string {
		return routerRunAgents + decider + `
router Frontdesk {
    agents: [Billing, Support]
    decider: Judge
}

pipeline P {
    step S { log(Frontdesk.run(prompt: "hello")) }
}
`
	}
	cases := []struct{ name, decider, want, wantErr string }{
		{"after hook", `
agent Judge {
    command: "sh"
    args: ["-c", "printf 'I pick: nothing useful'"]
    after: () -> "Support"
}`, "support: hello", ""},
		{"fallback", `
agent Spare { command: "sh" args: ["-c", "printf Billing"] }
agent Judge {
    command: "sh"
    args: ["-c", "exit 4"]
    fallback: [Spare]
}`, "billing: hello", ""},
		{"output guard", `
agent Judge {
    command: "sh"
    args: ["-c", "printf Billing"]
    guard: { output: [(text) -> text == "Support"] }
}`, "", "guard"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := runSpawn(t, src(tc.decider))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("expected an error containing %q, got %v\n%s", tc.wantErr, err, out)
				}
				return
			}
			if err != nil {
				t.Fatalf("run: %v\n%s", err, out)
			}
			if !strings.Contains(out, tc.want) {
				t.Errorf("missing %q in:\n%s", tc.want, out)
			}
		})
	}
}
