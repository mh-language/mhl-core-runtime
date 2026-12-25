# router

Declaring a `router` and calling `.delegate(prompt: ...)`: a hybrid decision between a
deterministic `select` hook and an LLM decision call made through a `decider` — an ordinary,
separately declared `agent`, not properties duplicated onto the router — the `nameof(...)`
builtin that makes a `select` return typo-safe and IDE-navigable, and the errors raised for an
undeclared `agents:`/`decider:` entry or a `select` return matching no declared agent. Shared
declarations live in [fixtures/router.mh](fixtures/router.mh).

- [router_select_hook_resolves_deterministically.mh](router_select_hook_resolves_deterministically.mh)
  — `on select(prompt) {...}` runs first; a matching return picks the agent directly, with no
  LLM decision call
- [router_cascades_to_llm_decision_when_select_is_inconclusive.mh](router_cascades_to_llm_decision_when_select_is_inconclusive.mh)
  — an absent (`null`) `select` result falls back to a decision call run through `decider: ...`
  (an ordinary declared agent), which then runs the agent it chose
- [router_delegates_without_any_llm_decision_engine.mh](router_delegates_without_any_llm_decision_engine.mh)
  — the LLM cascade is entirely optional: a router with only `select` (no `decider` at all) is a
  purely deterministic router, as long as `select` is exhaustive
- [router_select_is_callable_without_delegating.mh](router_select_is_callable_without_delegating.mh)
  — `Router.select(prompt: ...)` resolves the same decision `.delegate()` would, without running
  the chosen agent or falling back to the LLM cascade
- [router_select_typo_errors_immediately.mh](router_select_typo_errors_immediately.mh)
  — a `select` return that is non-null but matches no declared agent is always a specific,
  immediate error (naming the bad value and the real agents) — never a silent cascade
- [router_select_uses_nameof_for_ide_navigation.mh](router_select_uses_nameof_for_ide_navigation.mh)
  — `return nameof(Billing)` instead of `return "Billing"`: the same result, but `mhl lint`
  catches a typo in the name statically, and an editor's "go to definition" follows it
- [router_runs_like_an_agent.mh](router_runs_like_an_agent.mh)
  — `Router.run(...)` is the agent call: it can be spawned, and `on select(prompt, call)` reads
  the call's inputs
- [router_lists_a_router.mh](router_lists_a_router.mh)
  — a router in another's `agents:` decides in turn; a router in an agent's `fallback:` picks
  the leg
