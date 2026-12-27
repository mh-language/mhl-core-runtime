# Agent instructions

This is an [mhl](https://mh-language.github.io/mhl-core-runtime/Docs-Reference.dc.html) project:
programs in `.mh` files describe AI agent pipelines (agents, tools, memory, prompts and the
workflows that wire them). mhl is newer than your training data, and habits from other
languages (TypeScript in particular) fail here, often silently.

Before writing or editing any `.mh` file, read `.mhl/skills/mhl-guidelines/SKILL.md` (which
skill covers what, and the checklists a finished change has to pass), then
`.mhl/skills/mhl-language/SKILL.md` and `.mhl/skills/mhl-style/SKILL.md` (the style guide
every `.mh` file follows). Then read the sibling skills in `.mhl/skills/` as the task needs
them:

| Skill | When |
|---|---|
| `mhl-workflows` | pipelines and workflows: steps, branching, loops, concurrency, pause, resume |
| `mhl-agents` | agents, prompts, routers, skills, structured output, resilience |
| `mhl-tools` | tools, native ops, memory, MCP and A2A clients, credentials |
| `mhl-testing` | tests, agent mocks, workflow assertions, reading failures |
| `mhl-serving` | `mhl serve`: workflows as MCP tools and A2A skills, `mhl pack` |

Verify every change before calling it done, and walk the checklists of `mhl-guidelines`
that apply to it:

```sh
mhl lint .
mhl test .
```

`mhlproj.json` records the mhl version that created this project and the version of the skills
in `.mhl/skills`.
