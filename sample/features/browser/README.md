# browser

A model that browses the web: [model_navigates_a_browser.mh](model_navigates_a_browser.mh) gives
Claude four tools (`open`, `read`, `click`, `submit`), and each one calls `extension browser`, a
real Chrome that stays on the same page from one call to the next.

`extension browser` is served by `mhl.browser.playwright`
([`src/mhl-packages/mhl.browser.playwright`](../../../src/mhl-packages/mhl.browser.playwright/README.md)),
which has no release yet: it is not in the runtime's official list, so `mhl extension install` takes it from its
directory, not by id. Until it is installed, a call to the browser fails; `mhl lint` does not warn.

## Set up

It needs Go (to build the package), Node 20 or newer, and Chrome. From the repository's root:

```sh
make -C src/mhl-packages/mhl.browser.playwright build

cd sample/features/browser
mhl extension install ../../../src/mhl-packages/mhl.browser.playwright
mhl extension install mhl.model.anthropic
export ANTHROPIC_API_KEY=...
```

No server to start: the package runs the Playwright MCP server itself. The first run downloads it
with `npx`.

## Run

```sh
mhl run model_navigates_a_browser.mh --format json
```

The default goal is to open https://example.com and tell the page's title. Give another one with
`--input`:

```sh
mhl run model_navigates_a_browser.mh --input goal="Open https://example.com and list its links"
```

The browser reaches only the hosts the declaration names. For a goal about another site, add its
host, and those its scripts and images come from:

```text
extension browser Browser from "mhl.browser.playwright" {
    allowed_hosts: ["example.com", "*.wikipedia.org", "*.wikimedia.org"]
    headless: false     // show the window while it works
}
```

## Without a model

The same browser works as plain steps, with no API key:

```mh
extension browser Browser from "mhl.browser.playwright" {
    allowed_hosts: ["example.com"]
}

workflow Capture {
    step Open {
        Browser.open("https://example.com")
    }

    // The page is still open in the next step.
    step Save {
        log(Browser.snapshot())
        Browser.screenshot("page.png", full_page: true)
    }
}
```

## Test

```sh
mhl test .                        # every case is incomplete: no browser is started
MHL_SAMPLE_BROWSER=1 mhl test .   # a real browser; the model's case also needs the key
```

A run served by `mhl serve` shares its browser with the other runs unless each sets its own
`session`; the package's README shows how.
