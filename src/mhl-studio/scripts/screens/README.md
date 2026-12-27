# Screens

The site's screenshots of mhl studio (`docs/site/assets/studio/*.webp` and
`docs/site/assets/mhl-studio.png`) are taken from the app itself, by a script, so they can be
taken again after any change.

- `host.mjs` opens the built front end (`dist/`) in a headless browser and stands in for the
  Tauri backend, command by command, with the real file system and the real `mhl`: the diagram
  is `mhl graph`, the editor talks to `mhl lsp`, the MCP mode starts `mhl serve mcp`. Only the
  chat's coding CLI is not run: a screen plays its turn, or starts from a saved session.
- `shots.mjs` is the script: it opens the demo project, goes through the Chat, the Designer,
  the Packages dialog and the MCP mode over stdio and HTTP, and writes each screen.
- `demo/support-desk` is the project on the screens, the same one the studio guide prints
  (`docs/site/Docs-Studio.dc.html#example`). It runs offline: its two agents are `sh` commands.
  When it changes, copy its files into the guide.

## Taking the screens

From `src/mhl-studio`:

```sh
npm run sidecar && npx vite build
PLAYWRIGHT=/path/to/node_modules/playwright node scripts/screens/shots.mjs
```

- `PLAYWRIGHT` names a Playwright install whose Chromium is downloaded
  (`npx playwright install chromium`). The project does not depend on Playwright.
- `cwebp` must be on the `PATH` (`brew install webp`).
- `MHL_SCREENS_MHL=/path/to/mhl` runs another build in place of the sidecar. The sidecar reports
  `git describe` (`v3.15.0-5-g9703ecc`); for screens that show a release's version, build one
  with `-ldflags "-X …/internal/cli.Version=v3.15.0"`.
- `SCENES=design,stdio,http` runs some of the three scenes; names after the script
  (`shots.mjs chat mcp-form`) write only those screens.

A step that fails is listed at the end and the script exits 1; the screens it could take are
still written. Look at every screen before committing it.

## Screens not taken here

`new-file`, `agent-picker`, `drop-state`, `drop-prompt`, `call-site`, `code-hover` and
`tool-method` are older captures of the Designer, from before the toolbar had **Chat**. They
show drags, hovers and dialogs the script does not reproduce yet.
