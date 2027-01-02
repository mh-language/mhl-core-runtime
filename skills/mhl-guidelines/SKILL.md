---
name: mhl-guidelines
description: Entry point and good-practice checklists for mhl (.mh) code. Load first for any task that writes, edits or reviews .mh files; it says which mhl-* skill to read for each part of the task and lists what to confirm before calling the work done.
---

# mhl guidelines

Read this first. It is the short form of the other `mhl-*` skills: which one to read for
each part of a task, and the checks a finished change has to pass. Each checklist names
the skill that explains its items; when an item is unclear, or you are about to write
the construct it is about, read that skill before writing.

mhl is newer than your training data and reads like TypeScript, which is where most bugs
come from. Trust these skills and the `mhl` binary over what you remember.

## Which skill to read

| The task involves | Read |
|---|---|
| Any `.mh` file at all | `mhl-language`, then `mhl-style` |
| A `pipeline` or `workflow`: steps, branching, loops, `parallel`, `pause`, resume | `mhl-workflows` |
| An `agent`, `router`, `prompt`, `schema`, guardrail, retry, cache or fallback | `mhl-agents` |
| A `tool`, a native op (`cmd`, `fs`, `git`, `http`, `json`), `memory`, an `extension`, `env()` | `mhl-tools` |
| A `test`, an agent mock, an `eval`, or a failure message to read | `mhl-testing` |
| `mhl serve`, MCP tools, A2A skills, `mhl pack` | `mhl-serving` |
| The exact signature of a native op or value method | `mhl-language/references/stdlib.md` |

## How to work

1. Decide the files before writing (see *Project layout* below). Do not write everything
   in one file and plan to split it later.
2. Start each new file from a template (`mhl new list`, `mhl new <type> <template> -o
   <file>`) instead of a blank page: it matches the binary that wrote it. A template is
   one file; move its declarations to the files of the layout.
3. Write the smallest change, in the house style.
4. Run `mhl lint <path>` until it prints `No problems found.`
5. Run `mhl test <path>` until it exits 0, with the new behavior covered by a test.
6. Use `mhl run <file> --dry-run --input key=value` to check the input contract and the
   step plan. It executes nothing.

A plain `mhl run` launches real agents and real side effects. Run it only when the user
asked for a real run. When `mhl` is not available, say plainly that the code is unverified.

## Project layout

From `mhl-style` (*Files and modules*). A workflow and everything it calls do **not** go
in one file. This is the layout of anything you create, a first draft included:

```text
review-bot/
├── main.mh                  the entry workflow, the types only it uses, its tests
├── types.mh                 types and enums shared across files
├── agents.mh                agents, routers and prompts
├── prompts/
│   └── review-request.md    a prompt body longer than a few lines, loaded with `from`
└── tools/
    └── review-verdict.mh    one tool and its tests
```

```mh-fragment
// tools/review-verdict.mh
export tool ReviewVerdict {
    is_clean(review: string): bool -> !review.contains("BLOCKER")
}

// main.mh
import {Reviewer, ReviewRequest} from "agents.mh"
import {ReviewVerdict} from "tools/review-verdict.mh"
```

- The workflow file holds the workflow, the types only it uses, and its tests. It
  imports the rest by name.
- Each tool has its own file under `tools/`, with its tests beside it.
- An `extension` (or `memory`) only one tool uses is declared in that tool's file, above
  the tool. One that several files use goes in `extensions.mh`, with `export`.
- Agents, routers and prompts share `agents.mh`; shared types live in `types.mh`.
- A declaration another file imports carries `export`; nothing else does.
- One entry workflow per file. A workflow past about 10 steps is split by stage (see
  `mhl-workflows`, *Stages*).
- One file is the exception: a program under about 80 lines with at most one tool, or a
  user who asks for a single file.
- An existing project keeps the layout it already has; add to its files, and split a
  file that has outgrown the limits when you touch it.

## Language checklist

From `mhl-language` (*Priors that break*, *Scope and state*). A clean lint does not prove
the items marked *(lint silent)*; cover them with a test.

- Pipeline state is written with `self.x = value`. No `var x` inside a step hides a
  pipeline `x` the step means to write *(lint silent)*.
- No `break` is used to leave a `for` or `while`: it ends the whole run *(lint silent)*.
  No `continue` at all. Stop early with `.find()`, `.filter()` or a `while` with a flag.
- No lambda assigns to an outer variable: it sees a snapshot *(lint silent)*. It returns
  the value, or the code uses `.reduce()`.
- Tool methods and lambdas are called with positional arguments in the declared order;
  prompts are called with named arguments.
- No duration is stored in a variable; the literal sits at its use site (`timeout: 30s`).
- No line starts with `-`, `(` or `[` unless it continues the previous expression.
- Conditionals are `if (a) b else c`; `match` arms hold one expression; a guarded
  `return` or `break` is braced (`if (x) { return }`).
- Strings are built with `"${value}"`, never `+` on a value that may be `null`.
- Enum values are compared to the enum (`Status.Draft`), never to a string.

## Style checklist

From `mhl-style`. Lint does not check style.

- Declarations are PascalCase, methods and variables snake_case, constants
  CONSTANT_CASE, files and folders kebab-case.
- The files follow *Project layout* above: each holds one concern, and the program is
  not one file unless it meets the exception there.
- Every method does one job, every step only orchestrates, every lambda is one expression.
- Phases are separated by one blank line; signatures sit on one line; bodies are braced.
- No closed set of strings is left as free text: it is an `enum`.
- Every file or directory path is typed `path`, every address `url`, every instant
  `datetime` and every calendar day `date`, not `string`: a form then offers a file
  picker or a calendar for it. Every number that is always whole is an `int`.
- Every workflow, input and exported declaration has a `///` description.

## Workflow checklist

From `mhl-workflows` (*Step design*, *Review checklist*).

- One step per externally visible effect, and every step that changes the outside world
  is safe to run twice: a resume repeats it.
- Logic lives in `tool` methods; the step holds calls, assignments and its exit (`goto`,
  `pause`, `complete`).
- Every step that blocks on an agent or the network has a `timeout`.
- Every backward `goto` and every `loop` has a bound.
- Every terminal convergence step calls `complete()`.
- Pipeline `var`s are JSON-shaped: no closure or spawn handle is left in one.
- Every gate pauses before doing work, and a gate a person may reach twice is typed
  (`pause(reason, decision: T)`).
- `output:` exposes only what callers should see.

## Agent checklist

From `mhl-agents`.

- Every network-bound agent has a `timeout:` (per attempt), and the step's `timeout` is
  longer than the attempts and delays it has to cover.
- An agent that edits files leaves `"timeout"` out of `retry_on`.
- Any agent call that a resume may repeat has a `cache`.
- The deterministic work is done by the program around the model: it fetches the data,
  builds the prompt and validates the answer.
- Structured output is parsed (`json.parse`) and checked before it is trusted.
- A `guard` lists tool methods (`input: [Policy.no_password]`), not inline lambdas, so a
  refusal names the check and a test covers it.
- No secret is in `args`, `stdin` or a prompt; the agent CLI reads its own environment.

## Tool and integration checklist

From `mhl-tools` (*The failure convention*, *Choosing where state lives*, *Credentials*).

- Every `cmd.exec` and `git.status`/`add`/`commit` result has its `exit_code` checked;
  every `http.*` result has `.ok` checked, or the call sets `raise_for_status: true`.
- `try` wraps a raising op only where the code can recover.
- State lives in the narrowest place that fits: a pipeline `var` for one run, `mem`
  across loop iterations and a resume, a `memory` declaration for a named store.
- A credential read in a step or tool is guarded (`if (env("API_TOKEN").is_empty())
  fail(...)`): there `env()` returns `""` when unset.
- A credential whose name the automatic masking rule misses is read with
  `sensitive: true`. No secret is written in `.mh` source.

## Testing checklist

From `mhl-testing` (*What to cover*).

- Tests are hermetic: no real model, no network, no paid call. Agents are mocked.
- Each workflow has one `describe` per terminal state it can reach, per `goto` target,
  `route` arm and `match` branch, and per bound hitting its limit.
- The `output:` shape is asserted.
- Each trap lint misses that the code could hit has a test.
- Each `describe` is named as a behavior, so the report reads as a specification.

## Serving checklist

Only for a workflow exposed with `mhl serve`. From `mhl-serving` (*Hardening*, *Before
publishing*).

- The declaration is written as an API for the calling model: typed inputs, a declared
  `output:`, a `///` description.
- Every step is safe to repeat: a client retry is a second run.
- Tool inputs are treated as untrusted: argv arrays, `path_guard: "no_traversal"`.
- Long or gated workflows are documented to use `mhl_run_start`.
- Beyond loopback, the server has `--token`, `--state-dir`, `--max-concurrent-runs` and
  `--drain-timeout`.

## Before calling it done

- `mhl lint` prints `No problems found.` and `mhl test` exits 0.
- Every checklist above that applies to the change has been walked, item by item.
- Code you touched is brought up to the style guide; untouched code is left alone unless
  asked.
- The reply says what was verified and what was not, such as a real run that was never
  made.
