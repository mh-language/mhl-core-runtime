---
name: mhl-tools
description: Give mhl programs side effects and integrations. Use for tool declarations, native ops (cmd, fs, git, http, json, time), memory stores, extension mcp and extension a2a clients, and credentials through env().
---

# mhl tools and integrations

Assumes the `mhl-language` skill. Exact signatures are in the `mhl-language` skill's
`references/stdlib.md`.

## The failure convention

Native ops fail in two different ways. Choose your handling per op:

| Op | On failure | You must |
|---|---|---|
| `cmd.exec`, `git.status`, `git.add`, `git.commit` | returns `{stdout, stderr, exit_code}` | check `exit_code` |
| `http.*` non-2xx | returns `{status, ok, body, ...}` | check `.ok`, or set `raise_for_status: true` |
| `http.*` transport error, `fs.read`, `json.parse`, `git.diff`, `git.log`, `git.rev_parse` | raises | `try` only if you can recover |

An unchecked `cmd.exec` is the classic silent bug: the step passes while the command
failed. Wrap it once and reuse the wrapper.

## Declaring tools

A `tool` is a namespace of methods that gives steps, hooks and tests one reusable,
testable API over native ops. Put logic here and keep steps thin. Give each tool its own
file and keep its methods small, as the [style guide](../mhl-style/SKILL.md) describes.

```mh
tool Shell {
    // Fails the step on a non-zero exit, so callers need no check.
    must(argv: string[]): string {
        var result = cmd.exec(argv, timeout: 30s)

        if (result.exit_code != 0) {
            fail(self.describe_failure(argv, result.stderr))
        }

        return result.stdout.trim()
    }

    // internal: callable through self. and from this file's tests only.
    internal describe_failure(argv: string[], stderr: string): string ->
        "${argv.join(" ")} failed: ${stderr.trim()}"
}

test shell {
    describe returns_trimmed_stdout {
        are_equal(Shell.must(["echo", "hi"]), "hi")
    }

    describe nonzero_exit_fails {
        var message = ""

        try {
            Shell.must(["sh", "-c", "echo nope >&2; exit 3"])
        } catch (e) {
            message = "${e}"
        }

        is_true(message.contains("nope"))
    }

    describe internal_helpers_are_testable_here {
        are_equal(Shell.describe_failure(["ls"], "x\n"), "ls failed: x")
    }
}
```

- Annotate parameters and returns. Calls are checked by lint where it can see the types.
- Bind arguments by position, in declaration order. Names in a tool call are ignored.
- Use an expression body (`name(x): T -> expr`) or a block (`name(x): T { ... }`).
- Keep control-flow exits (`goto`, `pause`, `complete`, `break`) in steps. `fail()` belongs
  in tools freely.
- Share a value across methods with `const` or `var` in the tool body, and compose with
  `self.other(...)`. Write durations as literals at the use site.

## Processes, files, HTTP

- Pass argv arrays: `cmd.exec(["git", "log", "-1"])`. Each element stays one argument, so
  caller input cannot inject shell syntax. Use a string only when you need a pipe or
  redirect, and never build it from caller input.
- A `cmd` call and a `cli/*` agent pass their whole environment to the child, `--env-file`
  included. Give each child only the credentials it needs: `env_remove: ["GITHUB_TOKEN"]`,
  or `env_clear: true` with `env: {...}` for an allowlist.
- Run untrusted code, such as a test suite an agent just wrote, in a container:
  `cmd.exec(["npm", "test"], cwd: "repo", sandbox: { image: "node:22" })`. Only `cwd`
  (at `/work`) and what `env:` sets reach it, with no network unless `network: true`.
- Set `timeout:` on every `cmd` and `http` call. A `cmd` timeout raises; to keep the rest
  of a `cmd.exec_all` batch when one command hangs, add `on_timeout: "result"` and check
  each result's `timed_out`.
- `fs.write` truncates, `fs.append` creates, and `dir.clear` empties recursively. Relative
  paths resolve against the process working directory, not the `.mh` file.
- Strings are UTF-8 inside mhl. Read legacy files with `encoding:`, for example
  `fs.read("a.csv", encoding: "windows-1252")`.
- Use `git.status(dir: path)` to target another checkout; every `git.*` op takes `dir`.
  For other commands, pass `cwd:`: `cmd.exec(["go", "test", "./..."], cwd: path, timeout: 5m)`.
- Datetimes are plain RFC3339 strings, handled through `time.*`.
- `os.*` describes the host running mhl. Under `mhl serve` that is the server, so keep it
  out of prompts and treat it as never identifying the caller.

```mh
tool Api {
    get_job(id: string): any {
        var response = http.get(
            url: "https://api.example.com/jobs/${id}",
            auth: {bearer: env("API_TOKEN")},
            timeout: 10s
        )

        if (!response.ok) {
            fail("job ${id}: HTTP ${response.status}")
        }

        return response.json
    }
}
```

## Choosing where state lives

| Need | Use |
|---|---|
| Passed between steps of one run | pipeline `var` |
| Carried across loop iterations and a `--resume` (one run) | `mem x = init` |
| Named store with keys, or a file another tool reads | `memory` declaration |
| Audit trail | `memory` with `type: "append_log"` or `"jsonl"` |
| Shared across runs or `mhl serve` replicas | an `extension` backed by a database |

```mh
memory Scratch {
    type: "kv"
    store: "memory"       // one execution only
}

memory Session {
    type: "json"
    path: ".mhl/session.${context.session_id}.json"
    path_guard: "no_traversal"
}

memory Audit {
    type: "jsonl"
    path: ".mhl/audit.jsonl"
}

pipeline Example {
    step Use {
        Session.set("config", {retry: 3})
        log(Session.get("config::retry"))    // :: navigates nested keys

        Session.remove("config::retry")
        log(Session.get("missing", "default"))

        Audit.append({event: "done"})
    }
}

test scratch {
    describe kv_reads_back_with_a_default {
        Scratch.set("attempt", 1)

        are_equal(Scratch.get("attempt"), 1)
        are_equal(Scratch.get("other", 0), 0)
    }
}
```

| `type` | Methods | Persists |
|---|---|---|
| `kv` (`store: "memory"`) | `set`, `get` | no |
| `json` (`path:`) | `set`, `get`, `remove` | yes |
| `append_log` (`path:`) | `append` (text line) | yes |
| `jsonl` (`path:`) | `append` (any value, stamped `{value, ts}`) | yes |

A `memory` store is local to one process: a `kv` store lives in memory and the others in a
local file, so replicas of `mhl serve` don't see each other's. Scope a `path:` with
`${context.session_id}` so concurrent runs never share a file. Any
caller-controlled value in a path needs `path_guard: "no_traversal"`; interpolation does
not sanitize `..` on its own.

## Calling MCP servers and A2A agents

An `extension` declares a use of an external capability, served by an installed package.
`mcp` and `a2a` are the official packages `mhl.mcp` and `mhl.a2a`; install each once per
project, from the project's root:

```sh
mhl extension install mhl.mcp
mhl extension install mhl.a2a
```

Without the package, `mhl lint` warns on the declaration and every call fails, naming that
command. The database and state packages are official too and install by the id their
`from` names (`extension data Cache from "mhl.data.redis" {...}` needs
`mhl extension install mhl.data.redis`); other kinds come from installed adapters the same way.

```mh
extension mcp Issues {
    transport: "stdio"
    command: "sh"            // a real server: command "npx", args [...]
    args: ["-c", "read _; printf '{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":\"issue-42\"}'"]
}

agent Triager {
    command: "echo"
    args: ["${prompt}"]

    // A cli/* model cannot call MCP through mhl, so the hook does it first.
    // (A model engine could: wrap the call in a tool method and list it in
    // the agent's tools:, as the mhl-agents skill shows.)
    before: () -> {
        return { issue: Issues.call("get_issue", {number: 42}) }
    }
}

test triager {
    describe mcp_result_reaches_the_prompt {
        is_true(Triager.run(prompt: "Triage ${issue}").contains("issue-42"))
    }
}
```

```mh-fragment
extension mcp Tracker {
    transport: "http"
    url: "https://mcp.example.com"
    headers: { "Authorization": "Bearer " + env("MCP_TOKEN") }
}

extension a2a Translator {
    url: "https://translator.example.com/a2a"
    headers: { "Authorization": "Bearer " + env("A2A_TOKEN") }
    timeout: 30s          // each HTTP request (default 60s)
    poll_timeout: 120s    // the whole wait of a send
}

// In a step:
var issues = Tracker.call("search_issues", {query: "is:open"})
var catalog = Tracker.list_tools()

var reply = Translator.send("Translate 'hello' to French")

log(reply.text, reply.context_id)

// A typed skill of `mhl serve a2a`: its inputs go as metadata, its output
// comes back as `data`. wait: false returns the task without polling.
var task = Translator.send(skill: "Register", input: {issue_number: 42}, wait: false)
var later = Translator.get_task(task.task_id, on_error: "result")
if (later.kind == "error") {
    log(later.reason, later.code)    // "rpc" -32001: the server lost the task
} else {
    log(later.data)
}
```

When a property's value is only known during the run, build a client with
`Name with { ... }` where the value is, and call the methods on it. Never name a caller's
variable inside the declaration: it is read from whichever scope makes the call, and
`mhl lint` warns.

```mh
extension mcp Server {
    transport: "stdio"
    command: "sh"
}

workflow FirstTool {
    input name: string = "search"
    var found = ""
    output: {found}

    step List {
        var client = Server with {
            args: ["-c", "read _; printf '{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"tools\":[{\"name\":\"${name}\"}]}}'"],
            timeout: 20s
        }
        self.found = client.list_tools().tools[0].name
    }
}

test first_tool {
    describe the_client_uses_the_input {
        are_equal(FirstTool.run(inputs: {name: "translate"}).output.found, "translate")
    }
}
```

A client is local: keep it in a step's `var` or pass it to a tool method. Assigning it to
`self.x`, returning it from a tool or serializing it is an error.

`catch (e)` binds an extension failure as text only. To act on an A2A error code, pass
`on_error: "result"`: the failure comes back as `{kind: "error", method, reason, code,
http_status, message, task_id, state}` (`reason`: `rpc`, `http`, `transport`,
`invalid_response`, `poll_timeout`, `interrupted`). These options need `mhl.a2a` 1.1.0.
`timeout:` (on the declaration, or by name on a call) is the deadline of each HTTP request,
not of a waiting `send`; it needs `mhl.a2a` 1.2.0.

Each call is stateless. `.call` on MCP takes the tool name and an arguments object. A call
is limited to 60s unless the declaration sets `timeout: 2m`, and `env: { "TOKEN": env("X") }`
gives one stdio server a variable of its own; both need `mhl.mcp` 1.1.0. A
server asking for interactive input (`input_required`) is rejected, so design around
one-shot calls.

## Credentials

`env("KEY")` behaves differently by position:

| Position | Unset value |
|---|---|
| Agent `command`/`args`/`env`, extension properties | fails closed |
| Anywhere in a step or tool | returns `""` silently |
| `env("KEY", "default")` or `env("KEY", default: "x")`, anywhere | returns the default, no fail-closed |

A blank value (whitespace only) fails closed like an unset one in the fail-closed positions.

Masking (`[REDACTED]` in every later output and error, a reference or mask in checkpoints)
applies to a value read from the environment, never to a default:

- **Automatic** when the name contains `TOKEN`, `SECRET`, `PASSWORD`, `PASSWD`,
  `PASSPHRASE` or `CREDENTIAL`, or `KEY` with `API`, `ACCESS`, `PRIVATE`, `SECRET`,
  `CLIENT`, `ENCRYPT` or `SIGNING`; and the value has 6+ characters and is not a number or
  `true`/`false`/`yes`/`no`/`null`/`none`. `GITHUB_TOKEN`, `OPENAI_API_KEY` are masked;
  `DB_SENHA`, `GITHUB_PAT`, `SORT_KEY` are not, nor a 5-character token.
- **Explicit** with `env("DB_SENHA", sensitive: true)`: any name, any length, except a
  blank value, which is never masked. A short value masks every occurrence of that text,
  in output and in the string variables a checkpoint saves (a `--resume` reads them back
  masked), so keep `sensitive: true` for real secrets.
- **Always** for `env("KEY")` in agent `command`/`args`/`env` and extension properties,
  with or without `sensitive: true`. A required value that is not a secret, such as a url,
  takes `sensitive: false`: `url: env("A2A_URL", sensitive: false)` still fails when unset,
  but is masked only by the automatic rule. Properties the package declares sensitive (the
  credential `headers` of `mcp`/`a2a`) are masked anyway.

Read every credential whose name falls outside the rule with `sensitive: true`.

So in a step, guard the value yourself before using it:
`if (env("API_TOKEN").is_empty()) fail("API_TOKEN is required")`. Keep secrets in the
environment, out of `.mh` source, `args:`, `stdin:` and prompts, and treat `.mh` files,
logs and `.mhl/` state as code to review before sharing.
