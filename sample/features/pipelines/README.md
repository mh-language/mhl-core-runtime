# pipelines

Declaring a `pipeline` and wiring it to other features. Each example is run with `mhl run`,
not `mhl test` — pipelines aren't assertions, they're programs.

- [agent_pipeline_example.mh](agent_pipeline_example.mh) — one `agent`, one `pipeline` with a
  single `step` that interpolates the input and calls the agent. Run with:
  ```
  mhl run sample/features/pipelines/agent_pipeline_example.mh --input name=World
  ```
- [loop_poll_pipeline_example.mh](loop_poll_pipeline_example.mh) — a `loop pipeline` that
  repeats a `step` until it ends the loop with `break "reason"`, or a
  `max 5` ceiling is hit. Run with:
  ```
  mhl run sample/features/pipelines/loop_poll_pipeline_example.mh
  ```
- [limits_workflow_example.mh](limits_workflow_example.mh) — a `limits Polling { ... }`
  declaration holds operational limits — `iterations` and named `timeouts` — each a literal
  or `env("NAME", default)`. A workflow applies it with `limits Polling` (its `iterations`
  cap a `loop`, its `timeouts.default` every step without a timeout of its own) and a step
  or `parallel` group names one timeout with `timeout Polling.timeouts.deploy`. The literal
  `max N` / `timeout 30s` clauses are unchanged and win over the policy. Run with:
  ```
  MAX_CHECKS=2 mhl run sample/features/pipelines/limits_workflow_example.mh
  mhl run sample/features/pipelines/limits_workflow_example.mh --workflow Release --dry-run
  ```
- [concurrent_agents_pipeline_example.mh](concurrent_agents_pipeline_example.mh) — `spawn`
  starts an agent call in the background and binds a task handle; `wait` joins them
  (`wait a, b`, `wait any a, b`, `wait 2 of a, b, c`, `wait xs timeout 10s collect`). The fan-out form
  `spawn xs = Agent.run(...) for item in <array>` starts one background call per element
  (each with a distinct prompt) and binds `xs` to an array of handles that `wait xs` joins
  as a group; `spawn xs concurrency N = ...` keeps at most N of them running at once
  (spawns without the clause share a run-wide limit of 4; the old pipeline-wide
  `spawn: { max_concurrency: N }` still works but is deprecated). Run with:
  ```
  mhl run sample/features/pipelines/concurrent_agents_pipeline_example.mh --input topic=caching
  ```
- [parallel_steps_pipeline_example.mh](parallel_steps_pipeline_example.mh) — a
  `parallel <Name> { step … step … }` group runs whole steps concurrently and joins them all
  before the pipeline advances (a barrier); each branch's var writes are merged back on join,
  with a different-value collision failing the run. The step-level counterpart of `spawn`.
  Run with:
  ```
  mhl run sample/features/pipelines/parallel_steps_pipeline_example.mh --input topic=caching
  ```
- [parallel_merge_workflow_example.mh](parallel_merge_workflow_example.mh) — a `parallel`
  group's optional `merge (branches) { ... }` block, last in the group, is its explicit join:
  it runs once after every branch (as the step `Ask.merge`), in the workflow's scope, with
  `branches.<Step>.<var>` holding what each branch left. Branches may then assign the same
  var — the merge must assign it (`self.replies = [...branches.A.replies, ...]`); vars the
  branches agree on are already merged. Run with:
  ```
  mhl run sample/features/pipelines/parallel_merge_workflow_example.mh --input question=caching
  ```
- [parallel_group_vars_workflow_example.mh](parallel_group_vars_workflow_example.mh) — a
  `parallel` group's own `var`s, declared before its branches: fresh each time the group
  starts (a `goto` back to it starts them over), read and written as `self.x` by its branches
  and its merge, gone after it. Each branch fills its own, and a `merge { ... }` (no
  `branches` needed) combines them. Run with:
  ```
  mhl run sample/features/pipelines/parallel_group_vars_workflow_example.mh --input question=caching
  ```
- [context_pipeline_example.mh](context_pipeline_example.mh) — the read-only `context`
  object (`context.session_id`, `context.started_at`, `context.resumed`) needs nothing
  declared, and a `mem` counter saved in the run's checkpoint: every new run starts it
  again, a `--resume` continues it. (The old `context: { source, require }` block and
  `context.vars` are deprecated: a run does not read another run's state.) Each run gets
  its own `.mhl/state/<session-id>/` directory;
  `--session <id>` pins it, a bare `--resume` follows the `.latest` pointer. Run it twice:
  ```
  mhl run sample/features/pipelines/context_pipeline_example.mh
  mhl run sample/features/pipelines/context_pipeline_example.mh
  ```
- [doc_comment_description_workflow_example.mh](doc_comment_description_workflow_example.mh) —
  a workflow's description is the `///` lines right above it: what `mhl serve` publishes as
  the MCP tool / A2A skill description, what `mhl graph` reports and the editor shows on
  hover. An empty `///` line separates paragraphs; a blank line or a plain `//` line detaches
  the block. Editing it never invalidates a checkpoint. The older `description: "..."`
  property still works with a lint warning:
  ```
  mhl graph sample/features/pipelines/doc_comment_description_workflow_example.mh
  mhl run sample/features/pipelines/doc_comment_description_workflow_example.mh --input branch=main
  ```
- [lifecycle_hooks_workflow_example.mh](lifecycle_hooks_workflow_example.mh) — the five
  lifecycle hooks as event handlers, `on <event>(param) { ... }`, the parameter optional
  (`on step_start { ... }`). They observe the run — logging, a `mem` step counter written
  from `on step_end` — and can't change it. Run it, then make Build fail to see
  `on stop_failure`:
  ```
  mhl run sample/features/pipelines/lifecycle_hooks_workflow_example.mh
  mhl run sample/features/pipelines/lifecycle_hooks_workflow_example.mh --input broken=true
  ```
- [mem_run_state_workflow_example.mh](mem_run_state_workflow_example.mh) — a `mem` is saved
  in the run's checkpoint with its `var`s, so it goes wherever the checkpoint goes (including
  an `extension state` shared by `mhl serve` replicas). A step that fails after writing one
  leaves no trace (the resume prints `visit 1` again, not `visit 2`), and `parallel` branches
  merge it like a `var`, with `merge` reconciling one `mem` two branches set. `memory` stores,
  by contrast, are local to one process. Crash it, then resume:
  ```
  mhl run sample/features/pipelines/mem_run_state_workflow_example.mh --input crash=true
  mhl run sample/features/pipelines/mem_run_state_workflow_example.mh --resume
  ```
- [session_scoped_memory_pipeline_example.mh](session_scoped_memory_pipeline_example.mh) — a
  `memory` block's `path:` is interpolated for `${...}` spans (like an agent's `log:` path), so
  `path: ".mhl/session/state.${context.session_id}.json"` gives every run its own store. Run it
  twice to see a file pair per session id:
  ```
  mhl run sample/features/pipelines/session_scoped_memory_pipeline_example.mh
  mhl run sample/features/pipelines/session_scoped_memory_pipeline_example.mh
  ```
