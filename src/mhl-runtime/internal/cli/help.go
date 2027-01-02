package cli

import (
	"fmt"
	"io"
	"strings"
)

// logo is the mhl wordmark rendered in ASCII, shown at the top of `mhl help`
// (and its `-h` / `--help` aliases). Kept deliberately small so it fits an
// 80-column terminal without wrapping.
const logo = `
   ███╗   ███╗ ██╗  ██╗ ██╗
   ████╗ ████║ ██║  ██║ ██║
   ██╔████╔██║ ███████║ ██║
   ██║╚██╔╝██║ ██╔══██║ ██║
   ██║ ╚═╝ ██║ ██║  ██║ ███████╗
   ╚═╝     ╚═╝ ╚═╝  ╚═╝ ╚══════╝
   Meta-Harness Language · declarative AI agent pipelines
`

// helpText is the full `mhl help` body: the ASCII logo, a one-line usage
// summary, and every subcommand with a short description and its own usage.
// It is intentionally hand-maintained rather than generated — the CLI has a
// small, stable command surface and the wording here is part of the docs.
func helpText() string {
	return logo + `
usage: mhl <command> [arguments]

Commands:
  init [dir]                 Scaffold a project: main.mh, mhlproj.json, .mhl/skills
  new <type> [template]      Write a .mh file from a template (see "mhl new list")
  run <file.mh> [flags]      Execute a pipeline or workflow
  test <file.mh|dir>         Run every test { ... } block in a file or directory
  eval <file.mh|dir> [flags] Score workflows over cases: every eval { ... } block
  lint [--fix] [dir]         Statically check .mh files (default "."); --fix rewrites deprecated spellings
  graph <file.mh> [--stdin] [--merged]  Print a file's workflow control-flow graph as JSON
  lsp                        Start the language server over stdio (used by mhl-vscode)
  serve <mcp|a2a> [flags]    Expose workflows as MCP tools or A2A skills
  pack <dir> -o <file>       Seal a workflow directory into an encrypted pack
  extension <subcommand>     Manage extensions: list, doctor, init, test, package, install
  cron <subcommand>          Schedule workflows on this machine: add, list, run, logs, remove
  version                    Print the mhl version
  help                       Show this help (aliases: -h, --help)

Flags for "run":
  --workflow <name>          Run this pipeline/workflow (default: the first in the file)
  --input key=value          Bind a pipeline input (repeatable)
  --resume [--force]         Resume from the last checkpoint; --force ignores a shape change
  --session <id>             Reuse a named session for durable state
  --state-dir <path>         Keep the run's checkpoints under <path>/.mhl/state (default .)
  --format text|json|jsonl   Output format (default "text"); jsonl streams step events
  --dry-run                  Validate and print the static plan without executing
  --no-cache                 Call every agent again instead of reusing a cached reply
  --env-file <path>          Load env vars from a file (repeatable; default ./.env)

Examples:
  mhl init myproject
  mhl new agent cli-gemini
  mhl run main.mh --input name=World
  mhl run pipeline.mh --resume --format json
  mhl test ./sample/features
  mhl eval ./evals --baseline main.json -o report.json
  mhl serve mcp --http --addr :8080 ./workflows
  mhl cron add "0 5 * * *" daily.mh --input days=7

Language reference: https://mh-language.github.io/mhl-core-runtime/reference.html
`
}

// printHelp writes helpText to out.
func printHelp(out io.Writer) error {
	fmt.Fprint(out, helpText())
	return nil
}

// wantsHelp reports whether args carries a bare `-h` / `--help` flag, so a
// subcommand can print its focused usage instead of running.
func wantsHelp(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == "-h" || a == "--help" {
			return true
		}
	}
	return false
}

// helpPath collapses the leading non-flag tokens of args into a command path
// ("serve", "serve mcp", "extension install"), capped at two words — the key
// commandHelp is looked up by.
func helpPath(args []string) string {
	var parts []string
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			break
		}
		parts = append(parts, a)
		if len(parts) == 2 {
			break
		}
	}
	return strings.Join(parts, " ")
}

// commandHelp holds the focused `mhl <command> --help` body for each
// subcommand, keyed by the command path helpPath produces. Hand-maintained
// alongside the argument parsing in cli.go / serve.go / extension.go.
var commandHelp = map[string]string{
	"cron": `mhl cron <subcommand> [args]

Schedule workflows on this machine (Linux: the user's crontab; macOS: a
launchd agent; not Windows yet). The system runs one entry, ` + "`mhl cron tick`" + `,
every minute; it starts each due job. A job runs as if ` + "`mhl run`" + ` were typed
in the directory it was added from: that directory's .env (or the
--env-file given), extension lock and relative paths, the PATH of the add.
Jobs live in ~/.mhl/cron/<id>/: job.json, one runs/*.jsonl per firing (the
--format jsonl stream), and state/, the run's state dir by default.

Subcommands:
  add <expr> <file.mh> [flags]
                   Validate like ` + "`mhl run --dry-run`" + `, record the job, install
                   the scheduler. <expr> is five fields (minute hour
                   day-of-month month day-of-week) or @hourly/@daily/@weekly/
                   @monthly/@yearly; it is shown in words, with the next runs.
                   Refuses a workflow that can pause for a human.
      --workflow <name>     The workflow to run (default: the first)
      --input key=value     Bind an input (repeatable; stored in plain text)
      --env-file <path>     Env file to load (repeatable; default: the dir's .env)
      --name <id>           Name the job (default: a random id)
      --replace             Replace the job --name names, keeping its runs
      --state-dir <dir>     Root of the run's .mhl/state (default: the job's state/)
      --catch-up once|skip  Run a missed occurrence once when the machine is
                            back (default), or skip it
      --pin                 Refuse to run once the workflow's definition changed
      --no-install          Record the job, print the scheduler entry, install nothing
  list [--format text|json]
                   Every job: schedule, next run, last result; the scheduler
  run <id>         Run a job now, the way the scheduler would
  logs <id> [--format text|jsonl]
                   The latest firing, with a resume command if it failed
  remove <id>      Delete a job, its runs and its state (aliases: rm, del);
                   with the last job, the scheduler entry too
  tick             What the system runs every minute (not for direct use)

Examples:
  mhl cron add "0 5 * * *" daily.mh --workflow Daily --input days=7
  mhl cron add "*/15 9-18 * * 1-5" poll.mh --name poll --env-file prod.env
  mhl cron list
  mhl cron logs poll
`,
	"init": `mhl init [dir]

Scaffold a new project in dir (default "."):

  main.mh        an immediately-runnable sample with a test block
  mhlproj.json   the mhl version that created the project
  .mhl/skills/   the mhl skills that teach an AI agent to write .mh
  AGENTS.md      points an AI agent at .mhl/skills
  .gitignore     keeps run state (.mhl/state/) and .env out of git

Never overwrites a file: an existing main.mh or mhlproj.json aborts before
anything is written; any other existing file is skipped and reported.

  mhl init            # scaffold the current directory
  mhl init myproject  # scaffold ./myproject
`,
	"new": `mhl new <type> [template] [path] [flags]

Write one .mh file from a template built into this binary. A template is a
usual, complete implementation of its subject: it passes mhl lint as written,
and its tests run without a model or a network. Edit it from there.

  mhl new list [type]   Every template, by type; each type's default is marked
  mhl new help          This help

Types: agent, prompt, tool, pipeline, workflow, router, memory, extension,
test, eval. Without a template, the type's default is written.

The file is <type>.mh in the current directory, unless a path is given:

  -o, --output <path>   The file to write, or a directory to write <type>.mh
                        into (a trailing "/" creates it); "-" prints the
                        template instead. The path may also be given bare,
                        after the template.
  -f, --force           Overwrite an existing file (default: refuse)

Templates belong to the mhl version that wrote them (named in the file's first
line) and change between versions; a file already written is never touched.

  mhl new agent cli-gemini               # ./agent.mh
  mhl new agent api-claude -o agents/    # agents/agent.mh
  mhl new workflow approval -o flows/release.mh
  mhl new prompt prompts/review.mh       # the default prompt template
  mhl new tool http -o -                 # print it
`,
	"run": `mhl run <file.mh> [flags]

Execute a pipeline or workflow.

Flags:
  --workflow <name>     Run this declared pipeline/workflow (default: the first
                        entry point in the file)
  --input key=value     Bind a pipeline input (repeatable)
  --resume              Resume from the last saved checkpoint
  --force               With --resume, proceed even if the pipeline shape changed
  --decision <json>     With --resume, answer the gate the run paused at
                        (pause(..., decision: T)): JSON of type T, or a bare
                        string. Checked before anything runs; answers that
                        gate once. The paused run's output names T ("awaiting").
  --from <stage>        With --resume, redo a stage of the stopped run: re-enter
                        it at its first step, with the variables as of the stop
                        (nothing rolled back) and any pending gate dropped.
  --session <id>        Reuse a named session for durable state
  --state-dir <path>    Keep the run's state (checkpoints, sessions) under
                        <path>/.mhl/state instead of ./.mhl/state; a --resume
                        of that run passes the same --state-dir
  --format text|json|jsonl
                        Output format (default "text"); json emits one typed
                        object at the end, jsonl streams one event per line
                        (run_start, step_start, step_end, log, result)
  --dry-run             Validate (parse, imports, lint, input contract) and print
                        the static plan without executing any step
  --no-cache            Make every agent call again instead of returning an
                        agent's cached response (its "cache:"); each fresh
                        response replaces the cached one
  --env-file <path>     Load environment variables from this file before running
                        (repeatable; a later file wins). Without it, ./.env is
                        loaded when present. Variables already set always win.

  mhl run main.mh --input name=World
  mhl run pipe.mh --resume --force
  mhl run pipe.mh --resume --decision '{"action": "Approve"}'
  mhl run pipe.mh --resume --from Implementation
  mhl run pipe.mh --dry-run --format json
`,
	"test": `mhl test <file.mh|dir> [--env-file <path> ...]

Run every test { ... } block. Given a directory, recurse into every .mh
file under it and aggregate one report. Exit non-zero if any assertion
failed or no test blocks were found. Like run, it first loads ./.env (or
each --env-file instead); variables already set always win.

  mhl test main.mh
  mhl test ./sample/features
`,
	"eval": `mhl eval <file.mh|dir> [flags]

Run every eval { ... } block: each case of its cases runs its workflow
(repeat times), and every scorer scores each run from 0 to 1. Print each
scorer's mean — and, with more than one repeat, how much a case's repeats
disagree — against its threshold. Exit non-zero when a scorer's mean is
below its threshold, falls more than --tolerance below the --baseline
report, or an eval cannot run. Agents do not answer from their cache:
unless --cache is given, so every repeat calls the model. Like run, it first
loads ./.env (or each --env-file instead).

  --eval <name>              Run only this eval (repeatable)
  --repeat N                 Runs per case, replacing each eval's repeat:
  --concurrency N            Runs at once, replacing each eval's concurrency:
  --cache                    Let agents answer from their cache:
  --baseline <report.json>   Compare each scorer's mean with an earlier report
  --tolerance X              How far below the baseline a mean may fall (default 0)
  -o, --output <path>        Write the JSON report to path
  --format text|json         Print the report as text (default) or JSON
  -v, --verbose              Print each run's own output
  --env-file <path>          Load env vars from a file (repeatable; default ./.env)

  mhl eval evals/quality.mh
  mhl eval ./evals -o main.json
  mhl eval ./evals --baseline main.json --tolerance 0.05
`,
	"pack": `mhl pack <dir> -o <file> [--new-key]

Seal every file under dir into an encrypted workflows pack (DMPK v2) for
"mhl serve mcp --http --workflows-pack <file>". The key is read from
MHL_SERVE_WORKFLOWS_KEY (64 hex characters) — never a flag. With
--new-key, a fresh key is generated and printed as the only stdout line;
the summary then goes to stderr. Hidden entries (.mhl/, .git, ...) are
skipped, symlinks are an error, and the pack is opened and its workflows
loaded before it is written, so a pack that would not serve is never
produced. The output is written atomically with mode 0600.

  KEY=$(mhl pack ./workflows -o workflows.dmpk --new-key)
  MHL_SERVE_WORKFLOWS_KEY=$KEY mhl pack ./workflows -o workflows.dmpk
`,
	"lint": `mhl lint [--fix [--dry-run]] [dir]

Statically scan dir (default ".") for .mh files and report every problem
that would otherwise only surface at run time — broken imports, undeclared
or misconfigured agents, syntax errors — each with a file and line.

  --fix      rewrite the deprecated spellings a warning names into the
             current ones, in place, then lint: a hook written as a
             property (step_end: (step) -> {...}, select:, before:, after:,
             system_prompt:) into its "on <event>" handler, description:
             into /// lines, Router.delegate(...) into Router.run(...), a
             wait's "timeout:" / on_error: "collect" into the clauses, and
             the ignored checkpoint: block away, not_equal(...) into
             are_not_equal(...), fs.list(...) into dir.list(...). Only the
             rewritten text
             changes; a file whose result would not parse, or would have a
             new error, is left as it was. repeat:, context: and spawn:
             are never rewritten.
  --dry-run  with --fix: list what would be rewritten, write nothing

  mhl lint
  mhl lint ./workflows
  mhl lint --fix --dry-run
`,
	"graph": `mhl graph <file.mh> [--stdin] [--merged [--root <entry.mh>]]

Print the control-flow graph of every workflow/pipeline in file.mh as one
JSON object: steps and parallel groups (nodes), fall-through, goto, goto
match, route and terminal transitions (edges), the declarations a workflow
can call, and parse/lint diagnostics. Every node and edge carries the byte
span it came from, so an editor can turn a graph edit into a text edit.
With --stdin the source is read from stdin and file.mh only names it
(imports resolve relative to it). A source that does not parse reports
"ok": false with its diagnostics and still exits 0. Meant for editors
and visual workflow tools.

--merged shows each partial workflow whole: the fragments in file.mh's
import closure (or entry.mh's, with --root) are joined in run order, and a
node, input, var, prop or route from another fragment carries that file's
absolute path in "file" (its spans index that file).

  mhl graph main.mh
  cat main.mh | mhl graph main.mh --stdin
  mhl graph story/review.mh --merged --root story.mh
`,
	"lsp": `mhl lsp

Start the Language Server Protocol server on stdin/stdout, for editor
integrations (used by mhl-vscode). Takes no arguments; stdout is a raw
LSP-framed JSON-RPC stream.
`,
	"serve": `mhl serve <mcp|a2a> [flags] [dir]

Expose every pipeline/workflow under dir (default ".") to another agent.

  mcp   as MCP tools — stdio JSON-RPC, or Streamable HTTP with --http
  a2a   as Agent2Agent skills over HTTP JSON-RPC

Run "mhl serve mcp --help" or "mhl serve a2a --help" for the flag list.
`,
	"serve mcp": `mhl serve mcp [dir]
mhl serve mcp --http [flags] [dir]

Expose workflows as MCP tools. Without --http, speaks newline-delimited
JSON-RPC on stdin/stdout (the form an MCP client spawns). Diagnostics go
to stderr.

HTTP flags (env var in parentheses):
  --http                        Serve over Streamable HTTP (POST /mcp)
  --addr host:port              Listen address (default 127.0.0.1:8711)
  --token t                     Bearer token (MHL_SERVE_TOKEN)
  --principal-header h          Trust this header for the caller principal;
                                requires --token (MHL_SERVE_PRINCIPAL_HEADER)
  --state-dir path              Persist session/run state here (MHL_SERVE_STATE_DIR)
  --single-replica              Allow a non-cas extension state store (MHL_SERVE_SINGLE_REPLICA)
  --drain-timeout d             Graceful-shutdown drain window (MHL_SERVE_DRAIN_TIMEOUT)
  --max-concurrent-runs n       Cap in-flight async runs (MHL_SERVE_MAX_CONCURRENT_RUNS)
  --workflows-pack file         Load the program from this encrypted pack, in memory
                                only; key as 64 hex chars in MHL_SERVE_WORKFLOWS_KEY.
                                [dir] is then only the root for subprocess paths
                                (MHL_SERVE_WORKFLOWS_PACK)

  mhl serve mcp ./workflows
  mhl serve mcp --http --addr :8080 --token $TOK ./workflows
`,
	"serve a2a": `mhl serve a2a [flags] [dir]

Expose workflows as Agent2Agent skills over HTTP JSON-RPC.

Flags (env var in parentheses):
  --addr host:port        Listen address (default 127.0.0.1:8710)
  --token t               Bearer token (MHL_SERVE_TOKEN)
  --principal-header h     Trust this header for the caller principal;
                          requires --token (MHL_SERVE_PRINCIPAL_HEADER)
  --public-url u          Endpoint the Agent Card advertises, for a server
                          behind a proxy or on 0.0.0.0 (MHL_SERVE_PUBLIC_URL)
  --drain-timeout d       On SIGTERM, let running tasks finish for up to d
                          before canceling them (MHL_SERVE_DRAIN_TIMEOUT)

GET /healthz, /readyz and /metrics answer without the token.

  mhl serve a2a --addr :8081 --token $TOK ./workflows
`,
	"extension": `mhl extension <subcommand> [args]

Manage extensions vendored under .mhl/extensions/, and see those bundled
with mhl (an extensions/ directory next to the binary; MHL_BUNDLED_EXTENSIONS
overrides it, empty turns it off). The project's lock wins over a bundled
extension of the same id or kind.

Subcommands:
  list [--format json]
                   Every locked and bundled extension and its status. As JSON:
                   each with the kinds it serves, their properties and methods,
                   plus the official packages and whether the project has them
  doctor           Validate each; non-zero exit if any is broken
  init <dir>       Scaffold an extension project (manifest + sidecar + README)
  test <dir>       Spawn the extension and smoke-test the protocol
  package <dir>    Refresh the declarations sidecar from the running extension
  install <src> [--allow-unofficial]
                   Vendor and pin an extension; src is a local dir, an official
                   package id such as mhl.mcp (the version this runtime lists),
                   a git remote (<url>[//<subdir>][#<ref>]), or an archive URL
                   (….tar.gz / .zip[#sha256=<hex>]). mhl.* ids are reserved:
                   from a URL only the archive the official list pins, unless
                   --allow-unofficial; from a dir with a warning
  bundle <pin.json> --out <dir> [--target <goos>/<goarch>] [--only <id> ...]
         [--allow-unofficial]
                   Packaging: build the bundled-extensions directory a runtime
                   distribution ships, from a pin of id → archive URL#sha256;
                   --only bundles just those ids; mhl.* ids follow install's rule
`,
}

// printCommandHelp writes the focused help for the command path, falling
// back to the first word's help and then the top-level help.
func printCommandHelp(out io.Writer, path string) error {
	if txt, ok := commandHelp[path]; ok {
		fmt.Fprint(out, txt)
		return nil
	}
	if first, _, cut := strings.Cut(path, " "); cut {
		if txt, ok := commandHelp[first]; ok {
			fmt.Fprint(out, txt)
			return nil
		}
	}
	return printHelp(out)
}
