# mhl-browser-playwright

**Prototype.** Not released, and not in the runtime's official list.

A `browser` extension for mhl: a workflow, or a model through its tools, drives Chrome or
Edge by way of the [Playwright MCP server](https://github.com/microsoft/playwright-mcp). The
browser stays open between calls and steps, so no server has to be started beside the run.

It needs Node 20 or newer and Chrome or Edge. `npx` downloads the pinned server on first use.

## Use

```sh
make build
cd <your project>
mhl extension install <this directory>   # a warning says it is a development build
```

```mh
extension browser Chrome from "mhl.browser.playwright" {
    allowed_hosts: ["example.com"]
}

extension model Claude from "mhl.model.anthropic" {
    model: "claude-sonnet-5-6"
    api_key: env("ANTHROPIC_API_KEY")
}

// What the model may do is what this tool offers.
tool Web {
    /// Opens a URL in the browser.
    open(url: string): string {
        return Chrome.open(url)
    }

    /// Returns the current page as text, with a ref for each element.
    read(): string {
        return Chrome.snapshot()
    }

    /// Clicks an element, given its ref from read().
    click(ref: string): string {
        return Chrome.click(ref)
    }
}

agent Navigator {
    engine: Claude
    tools: [Web.open, Web.read, Web.click]
    timeout: 5m
}

workflow Explore {
    input goal: string = "Open https://example.com and tell me the page title"
    var answer = ""
    output: {answer}

    step Navigate {
        self.answer = Navigator.run(prompt: goal)
    }
}
```

## Operations

| Call | Returns |
|---|---|
| `open(url)` | The page's address and title. An error when the page redirects to a host outside `allowed_hosts` |
| `snapshot()` | Address, title and accessibility tree, with a `ref` for each element |
| `click(ref)` | The page's address and title |
| `type(ref, text, submit = false)` | The same, or `"ok"` when the page did not change. Replaces the field's text |
| `screenshot(path, full_page = false)` | `path`, a `.png` or `.jpeg`. Do not hand `path` to a model: it can name any directory |
| `close()` | Whether a browser was open |

## Configuration

| Property | |
|---|---|
| `allowed_hosts` | Required. `"example.com"`, `"*.example.com"` (subdomains only) or `"*"` |
| `session` | Default `"default"`. Calls with the same declaration, settings and session share a browser |
| `headless` | Default `true` |
| `browser` | `"chrome"` (default) or `"msedge"` |
| `timeout` | One call as a whole. Default 60s |
| `idle_timeout` | Closes a browser with no calls for this long. Default 15m |
| `server` | Default `["npx", "-y", "@playwright/mcp@0.0.88"]` |

### Sessions

Under `mhl serve` one process answers every run, so runs that do not set `session` **share a
browser, logins included**. The same goes for the branches of a `parallel` group. Give each its own,
in a step of a workflow that declares `context: { ... }`:

```text
var browser = Chrome with { session: context.session_id }
browser.open("https://example.com")
```

A browser belongs to the `mhl` command that opened it. After a `pause()` resumed by another
command, or `--resume`, `open` the page again: other calls fail until then.

### What allowed_hosts covers

The browser reaches the network only through a proxy inside the extension, which checks every
connection: pages, redirects, scripts, images, `fetch`, web sockets. This machine is checked like any host.
WebRTC's UDP, which would go around a proxy, is off. A page whose files come
from another host (a CDN) looks broken until that host is listed too.

It matches names, not addresses, and says nothing about what a page on an allowed host does with
what is typed into it. A proxy of the environment (`HTTPS_PROXY`) is used by `npx`, not for pages.

## Not there yet

- Saved logins (`storage_state`), dialogs (`alert`, `confirm`), tabs, uploads and downloads.
- Firefox and WebKit: the proxy's hold on them is untested.
- Windows and Linux: the package compiles for both, and has run only on macOS.

## Check

```sh
make vet test                 # a fake server; no Node, browser or network
make smoke MHL=/path/to/mhl   # a real Chrome, pages served on this machine
```
