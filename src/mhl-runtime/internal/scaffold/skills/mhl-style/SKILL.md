---
name: mhl-style
description: House style for mhl (.mh) code, covering naming, file and module layout, spacing, method and step size, constants, comments. Load with mhl-language whenever writing, editing, refactoring or reviewing .mh code.
---

# mhl style guide

The house style for `.mh` code. `mhl lint` checks correctness, not style, so this
guide is yours to apply: follow it in every line you write, and bring the code you
touch up to it. Restyle untouched code only when asked. Assumes the `mhl-language`
skill.

The aim is code a reader takes in at a glance: names that say what a thing is,
files that each hold one concern, steps that read as a plan, and methods short
enough to check by eye.

## Naming

| Declaration | Case | Shape | Example |
|---|---|---|---|
| `workflow`, `pipeline` | PascalCase | verb + object: the job, as a caller reads it | `ReviewChange`, `TriageIssue` |
| `step` | PascalCase | verb or verb + object | `Analyze`, `PublishRelease` |
| stage | PascalCase | noun for the phase | `Specification` |
| `agent`, `router` | PascalCase | role noun | `Reviewer`, `SupportDesk` |
| `prompt` | PascalCase | noun for the message | `ReviewRequest` |
| `tool` | PascalCase | noun for the domain | `Shell`, `ReviewVerdict` |
| tool method | snake_case | verb for an action; `is_`/`has_`/`can_` for a `bool`; noun for a derived value | `create_branch`, `is_clean`, `blocker_count` |
| `type` | PascalCase | singular noun; plural for an array alias; `Input`/`Output` for a signature | `Finding`, `Findings`, `ReviewInput` |
| `enum` and its variants | PascalCase | singular noun | `Severity.Blocker` |
| `memory`, `extension`, `skill`, `schema` | PascalCase | noun | `ReviewHistory` |
| `input`, `var`, `mem`, parameter | snake_case | noun; a predicate for a `bool`; plural for an array | `base_branch`, `approved`, `findings` |
| `const` | CONSTANT_CASE | noun | `MAX_ATTEMPTS`, `DEFAULT_BASE` |
| `test` | snake_case | the declaration under test | `review_change` |
| `describe` | snake_case | the behavior, as a sentence | `blocker_takes_the_reject_branch` |
| file, folder | kebab-case | the main declaration, or the concern | `review-change.mh`, `tools/` |
| environment variable | CONSTANT_CASE | | `REVIEWER_CMD` |

- **Name the content.** A name says what the value holds: `changed_files` over `files2`,
  `review` over `data`, `blockers` over `list`. Lambda parameters name the element:
  `(finding) -> finding.ok`.
- **Booleans read as a yes/no question**: `approved`, `has_tests`, `is_draft`.
- **Acronyms are words**: `PrReviewer`, `api_url`, `API_URL`.
- **A name is a contract.** A workflow's name is its MCP tool name, its inputs are the
  tool's arguments, its step names appear in `executed`, logs, events and mhl studio, and
  its stage names are what `--resume --from` takes. Choose these names carefully up front,
  and treat a rename as a breaking change for every caller.

## Files and modules

Isolate each concern in its own file, named in kebab-case after its main declaration
(`tool ReviewVerdict` → `review-verdict.mh`) or after the concern (`agents.mh`). This
layout is the default for anything you create, a first draft included. Decide the files
before writing the first line, and write each declaration straight into its file: do not
write one file and plan to split it later.

```text
review-bot/
├── main.mh                  entry workflow and its tests
├── types.mh                 types and enums shared across files
├── agents.mh                agents, routers and prompts
├── prompts/
│   └── review-request.md    a long prompt body, loaded with `from`
└── tools/
    └── review-verdict.mh    one tool and its tests
```

- **Workflows orchestrate; tools compute.** A workflow file holds the workflow, the types
  only it uses, and its tests. The logic its steps call lives in tools under `tools/`, one
  tool per file, each with its own tests.
- **An `extension` or `memory` belongs to the tool that wraps it.** Declare it in that
  tool's file, above the tool (`tools/report-store.mh` holds `extension data Reports` and
  `tool ReportStore`). One that several files use goes in `extensions.mh`, with `export`,
  and is imported by name. Never a file of its own beside `main.mh` for one tool's store.
- **Agents and prompts** share `agents.mh` until they grow, then get one file each. A
  prompt body longer than a few lines moves to `prompts/<prompt-name>.md`:
  `prompt ReviewRequest(diff: string) from "prompts/review-request.md"`.
- **Shared types** live in `types.mh`.
- **One entry workflow per file.** A flow other workflows share is an `internal
  workflow`.
- **Named imports**, and `export` only what another file imports. The bare
  `import "x.mh"` form is for `partial` fragments only.
- **A workflow split by stage** keeps its base fragment (the `entry step` and the
  shared state) in `story.mh`, beside a `story/` folder holding one fragment per stage,
  named after it: `story/implementation.mh`. See the `mhl-workflows` skill, *Stages*.
- **One file is the exception.** A program stays in one file only when it is under about
  80 lines with at most one tool, or when the user asks for a single file. A second tool,
  a second agent or a prompt body longer than a few lines is the signal to use the layout
  above. A file that has outgrown this is split when you next touch it.

```mh-fragment
// tools/review-verdict.mh
export tool ReviewVerdict {
    is_clean(review: string): bool -> !review.contains("BLOCKER")
}

// main.mh
import {Reviewer, ReviewRequest} from "agents.mh"
import {ReviewVerdict} from "tools/review-verdict.mh"
```

### Declaration order

The example below is one file only to show the order: a program of this size follows the
layout above (`types.mh`, `agents.mh`, `tools/review-verdict.mh`, `main.mh`).

In a file: imports; types and enums; agents, routers, prompts, skills and schemas;
memory and extensions; tools; workflows; tests last. In a tool: `const`s, `var`s,
public methods, then `internal` helpers. In a workflow: the order in the `mhl-workflows`
skill, *Anatomy*.

```mh
enum Verdict { Approve, Reject }

type ReviewInput = { diff: string, base?: string }
type ReviewOutput = { verdict: Verdict, summary: string }

agent Reviewer {
    command: "echo"            // swap for a real CLI such as "claude"
    args: ["${prompt}"]
}

prompt ReviewRequest(diff: string, base: string) {
    "Review this diff against ${base}. Flag each problem that must stop the merge.\n${diff}"
}

tool ReviewVerdict {
    const BLOCKER_MARKERS = ["BLOCKER", "SECURITY"]

    /// Rejects a review that names a blocker marker, and approves any other.
    decide(review: string): Verdict {
        if (self.has_blocker(review)) {
            return Verdict.Reject
        }

        return Verdict.Approve
    }

    internal has_blocker(review: string): bool ->
        BLOCKER_MARKERS.any((marker) -> review.contains(marker))
}

/// Reviews a diff and reports whether it can merge. Read-only: never merges.
workflow ReviewChange(req: ReviewInput): ReviewOutput {
    const DEFAULT_BASE = "main"

    var review = ""
    var verdict = Verdict.Reject

    output: {
        verdict: verdict
        summary: review
    }

    step Analyze timeout 5m {
        var base_branch = req.base ?? DEFAULT_BASE

        self.review = Reviewer.run(prompt: ReviewRequest(diff: req.diff, base: base_branch))
    }

    step Decide {
        self.verdict = ReviewVerdict.decide(review)
    }
}

test review_verdict {
    describe a_review_without_markers_is_approved {
        are_equal(ReviewVerdict.decide("looks good"), Verdict.Approve)
    }

    describe a_security_marker_rejects {
        are_equal(ReviewVerdict.decide("SECURITY: token in a log"), Verdict.Reject)
    }
}

test review_change {
    describe a_clean_diff_is_approved {
        var result = ReviewChange.run(inputs: {diff: "fix typo"})

        are_equal(result.executed, ["Analyze", "Decide"])
        are_equal(result.output.verdict, Verdict.Approve)
    }
}
```

## Layout

Layout is how a reader sees the phases of the code before reading a word of it.

- **Indent** block bodies with four spaces. Keep lines within about 100 columns.
- **One blank line** between top-level declarations, between tool methods, between
  sibling steps and `parallel` branches, and before a `merge` block.
- **Signatures stay on one line**, parameters included. When a body is long, break the
  body, not the signature: an expression body continues on the next line, indented
  (`has_blocker` above).
- **Separate phases with one blank line**: preparation, validation, effects, the final
  `return`. Inside a step the phases are guards, context preparation, agent and tool calls,
  result checks, artifact writes, and the final `goto`, `break`, `complete()` or `pause()`.
  Keep closely related lines together: a blank line marks a new phase, so a step with one
  action has none.
- **In a `describe`**, separate the setup and the call from the assertions with one blank
  line.
- **Statement bodies take braces on their own lines**: `if`/`else`, `while`, `for`,
  steps, and block-bodied methods and lambdas, even for one statement. Expression forms
  stay compact: `-> expr` bodies, `if (a) b else c`, one-expression lambdas.
- **Leave a blank line between independent `if` blocks**, and before the final `return`
  after other work.
- **Break a long call or chain** at argument or operation boundaries: one chained call
  per line, indented under the receiver.
- **Multi-line literals** put one entry per line: an object without commas, like a
  declaration body; an array with commas, which it requires.
- **Align the `->` of short `match` arms** so the arms read as a table.

```mh
tool Documents {
    required(ui_changes: bool, database_changes: bool): string[] {
        var names = ["acceptance.md", "design.md"]

        if (ui_changes) {
            names = names.append("views.md")
        }

        if (database_changes) {
            names = names.append("tables.md")
        }

        return names
    }

    pending(findings: any[]): string[] ->
        findings
            .filter((finding) -> !finding.resolved)
            .sort_by((finding) -> finding.line)
            .map((finding) -> finding.file)
}
```

## Size

Small units are easy to name, test and check by eye. Treat these limits as the
signal to split, not as a target.

- **A tool method does one job**, and its name says which, without an "and". Prefer an
  expression body. A block body past about 15 lines splits into `internal` helpers called
  through `self.`.
- **A step orchestrates**: it calls, assigns and exits. Logic belongs in a tool method; a
  block inside a step that needs a comment to explain it is a tool method waiting to be
  named.
- **A lambda is one expression.** One that needs statements becomes a tool method, which
  also sidesteps the snapshot trap of lambdas (see `mhl-language`, *Priors that break*).
- **An agent's `before` and `after` hooks** stay a few lines that call tool methods.
- **A file past about 300 lines, or a workflow past about 10 steps**, splits: tools out to
  their own files, phases into stage fragments.

## Constants and literals

- **`const` holds a value fixed when the code is written**: a limit, an allowlist, a
  label, a marker, a model name. Name it in CONSTANT_CASE and declare it in the tool or
  workflow that owns it; mhl has no top-level `const`. A value computed at run time is a
  snake_case `var`, even when it is assigned once.
- **A closed set of strings is an `enum`.** Branch on it with `match`, which lint checks
  for exhaustiveness.
- **A file or directory path is a `path`, and an address is a `url`**, never a plain
  `string`. Type every input, parameter, return and field that holds one, above all an
  input a person fills in by choosing a file or a folder: the type is what lets a form
  offer a picker. Say in the `///` line whether it is a file or a directory.
- **A number that is always whole is an `int`**: a count, an index, a size, a limit, a
  line number. A measure, a score or a ratio stays a `number`.
- **An instant is a `datetime` and a calendar day is a `date`**, never a plain `string`.
  Keep instants in RFC 3339, as `time.now()` returns them, and format one for people
  only where it is shown (`time.format`).
- **Name an agent with `nameof(Reviewer)`**, which lint checks, rather than the string
  `"Reviewer"`.
- **A literal repeated, or whose meaning is not obvious, becomes a `const`.** A literal
  used once with an obvious meaning stays inline. Durations and `max N` are always
  written at their use site (`timeout 5m`), since durations are not values.

## Expressions

- Build text with interpolation, `"${count} of ${total}"`, which also renders `null`.
- Transform arrays with `.filter`, `.map`, `.sort_by` and `.reduce` chains.
- Pick a value with an expression: `if (a) b else c`, `match`, `?? default`.
- Derive a changed copy with `obj with { field: value }`.
- Write pipeline state through `self.x`, or `base.x` in a stage fragment, so each write
  says where the name lives. Give a step's local `var` a name no pipeline var has.
- Make a `fail()` message name what failed and the value that caused it:
  `fail("parse_findings: no JSON array in the reply")`.

## Comments

- **`///` documents** every workflow and pipeline, every `input`, every exported
  declaration, every tool method a model engine calls through `tools:`, and every typed
  gate. These lines become MCP and A2A descriptions, the model's tool description, and
  editor hovers. Say what it does and what it never does, not the type.
- **`//` explains why**: a constraint, a workaround, an outside reason. The code already
  says what.
- **Delete unused code** instead of commenting it out; version control keeps it.

## Style checklist

Before finishing, confirm each item:

- Every name follows the naming table, and says what it holds.
- Every file and folder name is kebab-case, and each file holds one concern: workflows,
  tools, agents and prompts, shared types.
- The program is not one file, unless it is under about 80 lines with at most one tool:
  tools are under `tools/`, one per file with its tests; agents and prompts are in
  `agents.mh`; shared types are in `types.mh`; the workflow file imports them by name.
- Every `const` is CONSTANT_CASE with a fixed value; no closed set of strings is left
  as free text.
- Every file or directory path is typed `path`, every address `url`, every instant
  `datetime` and every calendar day `date`; none is left as `string`. Every whole number
  is an `int`.
- Every method does one job, every step only orchestrates, and every lambda is one
  expression.
- Phases are separated by one blank line, signatures sit on one line, and statement
  bodies are braced.
- Every workflow, input and exported declaration has a `///` description.
- `mhl lint` prints `No problems found.` and `mhl test` passes (see `mhl-language`, *The
  verification loop*).
