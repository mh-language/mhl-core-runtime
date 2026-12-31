# mhl-browser-playwright

The **official** `browser` extension for mhl: a workflow, or a model through its tools, drives Chrome or
Edge by way of the [Playwright MCP server](https://github.com/microsoft/playwright-mcp). The
browser stays open between calls and steps, so no server has to be started beside the run.

## Getting started

### 1. Check what it needs

| | Check |
|---|---|
| `mhl` | `mhl version` |
| Node 20 or newer | `node --version` |
| Google Chrome (or Edge) | installed in its usual place |

You do not install Playwright: the first run downloads its MCP server with `npx`. If your network
blocks that, or downloads must be approved, [install the server yourself](#without-npx). The
browser is never downloaded.

### 2. Install the package

Once per project, in the directory you run `mhl` from:

```sh
mkdir my-project && cd my-project     # or the project you have
mhl extension install mhl.browser.playwright
mhl extension doctor                  # ok    mhl.browser.playwright 0.2.0
```

If `mhl` answers that it does not know the package, your version is older than it: update `mhl`,
or [install it from its release](#from-a-release-or-the-source).

### 3. Write a program

Save this as `main.mh`. `allowed_hosts` is required: the browser reaches only the hosts in it.

```mh
extension browser Chrome from "mhl.browser.playwright" {
    allowed_hosts: ["example.com"]
}

workflow Look {
    step Open {
        Chrome.open("https://example.com")
    }

    // The page is still open in the next step.
    step Read {
        log(Chrome.snapshot())
        Chrome.screenshot("page.png")
    }
}
```

### 4. Run it

```sh
mhl run main.mh
```

It prints the page as text, and saves `page.png`:

```text
- Page URL: https://example.com/
- Page Title: Example Domain
...
  - link "Learn more" [ref=e13] [cursor=pointer]:
```

The `ref` is how an element is named: `Chrome.click("e13")`, `Chrome.type("e5", "text")`. Refs
change with the page, so take them from the last `snapshot()`. To watch the browser work, add
`headless: false` to the declaration.

### Where to go next

- Your application asks for a login: [Logins](#logins).
- Your network has a proxy: [The company's proxy](#the-companys-proxy).
- A model should do the browsing: [With a model](#with-a-model).

### If it fails

| Message | What to do |
|---|---|
| `no extension registered with id "mhl.browser.playwright"` | Do step 2 in the directory you run `mhl` from |
| `starting the Playwright MCP server: ...` | Node is missing, or `npx` can't download: see [Without npx](#without-npx) |
| `... is not in allowed_hosts` | Add the host to `allowed_hosts` |
| `no page is open in session ...` | Call `open` first, in the same `mhl` command |
| The page looks broken or empty | Its files come from another host, such as a CDN: add it to `allowed_hosts` |

## With a model

The model gets a `tool` whose methods call the browser. It needs a model package and its key:

```sh
mhl extension install mhl.model.anthropic
export ANTHROPIC_API_KEY=...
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
| `login(url, until, wait = 5m)` | The path of the saved login. Opens a window for a person to sign in: see [Logins](#logins) |
| `close()` | Whether a browser was open |

## Configuration

| Property | |
|---|---|
| `allowed_hosts` | Required. `"example.com"`, `"*.example.com"` (subdomains only) or `"*"` |
| `session` | Default `"default"`. Calls with the same declaration, settings and session share a browser |
| `headless` | Default `true` |
| `browser` | `"chrome"` (default) or `"msedge"` |
| `storage_state` | The file of a saved login |
| `login_pages` | Where the application sends who is not signed in: `"login.example.com"` or `"app.example.com/login"` |
| `proxy` | The network's proxy. Default: the environment's; `"direct"` for none |
| `no_proxy` | With `proxy`, the hosts reached without it |
| `timeout` | One call as a whole. Default 60s |
| `idle_timeout` | Closes a browser with no calls for this long. Default 15m |
| `server` | The command that starts the Playwright MCP server. Default `["npx", "-y", "@playwright/mcp@0.0.88"]`: see [Without npx](#without-npx) |

### Without npx

By default the first run downloads the server from the npm registry, and later ones take it from
npm's cache. To have nothing downloaded while a workflow runs:

**1. Install the server in your project**, at the version this package is tested with:

```sh
npm install --save-exact @playwright/mcp@0.0.88
```

**2. Point the declaration at it:**

```mh
extension browser Chrome from "mhl.browser.playwright" {
    allowed_hosts: ["example.com"]
    server: ["./node_modules/.bin/playwright-mcp"]
}
```

A relative path starts from the directory `mhl` runs in. After `npm install -g`, the name is
enough: `server: ["playwright-mcp"]`.

`npm` and `npx` use the registry of your `~/.npmrc` or of `NPM_CONFIG_REGISTRY`.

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

### Logins

A person signs in once, in a window, with whatever the company asks for (SSO, a second factor). The
cookies and local storage are saved to a file, and later runs start signed in, with no window.

**1. Declare the login.** Save this as `main.mh`, with your application's addresses in place of
`portal.example.com`, and your SSO's host in place of `login.example.com`:

```mh
extension browser Portal from "mhl.browser.playwright" {
    allowed_hosts: ["portal.example.com", "login.example.com"]
    storage_state: ".auth/portal.json"
    login_pages: ["login.example.com"]
}

// Run by a person: mhl run main.mh --workflow SignIn
workflow SignIn {
    step Login {
        Portal.login("https://portal.example.com/", until: "https://portal.example.com/home")
    }
}

workflow Report {
    step Open {
        try {
            Portal.open("https://portal.example.com/home")
        } catch (e) {
            if ("${e}".contains("login expired") || "${e}".contains("no saved login")) {
                pause("sign in with --workflow SignIn, then resume")
            }

            fail("${e}")
        }

        log(Portal.snapshot())
    }
}
```

**2. Keep the saved login out of git:**

```sh
echo ".auth/" >> .gitignore
```

**3. Sign in**, on a machine with a screen. A window opens; it closes by itself once you are at the
`until` page (you have 5 minutes):

```sh
mhl run main.mh --workflow SignIn
```

**4. Run the work**, as many times as you like, with no window:

```sh
mhl run main.mh --workflow Report
```

**5. When the login expires**, `Report` pauses and says so. Repeat step 3, then continue it:

```sh
mhl run main.mh --workflow Report --resume
```

What to know:

- `until` is the page that means "signed in". A login that never gets there fails, naming the host
  it stopped at and those `allowed_hosts` refused: that is how to find the hosts an SSO needs.
- **The file is as good as a password.** It is written readable by its owner only, and one others
  can read is refused. Keep its directory out of git.
- With `login_pages`, a page of the SSO that passes by itself is waited for (10s). One that stays
  is the error `login expired`, and nothing is shown or typed there, by a model included.
- The file is not updated as the browser runs. Session storage is not saved, so an application that
  keeps its login only there signs in again through the SSO.
- A company may tie logins to a managed device or to a short time, and then a saved one is refused.
  That is its security team's to decide: ask for a service account.
- Basic auth and a token in a header are not supported yet.

### The company's proxy

Pages, like `npx`, go through `HTTPS_PROXY` / `HTTP_PROXY`, except the hosts of `NO_PROXY`. To
choose it in the program:

```text
proxy: env("CORP_PROXY")      // http://user:password@proxy.example.com:3128
no_proxy: ["*.corp.example.com"]
```

`allowed_hosts` is checked first, so the proxy sees only allowed hosts. It takes an `http://` or
`https://` proxy with a Basic login or none; not NTLM or Kerberos, SOCKS, or a PAC file.

### What allowed_hosts covers

The browser reaches the network only through a proxy inside the extension, which checks every
connection: pages, redirects, scripts, images, `fetch`, web sockets. This machine is checked like any host.
WebRTC's UDP, which would go around a proxy, is off. A page whose files come
from another host (a CDN) looks broken until that host is listed too.

It matches names, not addresses, and says nothing about what a page on an allowed host does with
what is typed into it.

## Not there yet

- Basic auth and tokens per host, dialogs (`alert`, `confirm`), tabs, uploads and downloads.
- Firefox and WebKit: the proxy's hold on them is untested.
- Windows: the package is built for it, and has not run there. It is tested on macOS and on Ubuntu
  (amd64), with Chrome.

## From a release or the source

An `mhl` whose list does not have the package takes it from a `packages-v*`
[release](https://github.com/mh-language/mhl-core-runtime/releases?q=packages-v&expanded=true) that
has `mhl-browser-playwright.tar.gz`. Replace `<bundle-tag>`, and `<sha256>` with its line in the
release's `SHA256SUMS`:

```sh
mhl extension install 'https://github.com/mh-language/mhl-core-runtime/releases/download/<bundle-tag>/mhl-browser-playwright.tar.gz#sha256=<sha256>' --allow-unofficial
```

To change the package, build it from the repository (Go 1.25 or newer), then install its
directory in your project. The install warns that it is a development build:

```sh
make -C /path/to/mhl-core-runtime/src/mhl-packages/mhl.browser.playwright build
mhl extension install /path/to/mhl-core-runtime/src/mhl-packages/mhl.browser.playwright
```

Repeat both after each change.

## Check

```sh
make vet test                 # a fake server; no Node, browser or network
make smoke MHL=/path/to/mhl   # a real Chrome, pages served on this machine; one window opens for seconds (a Linux without a screen needs xvfb)
```
