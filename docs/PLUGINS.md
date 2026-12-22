# Plugins — "everything is a plugin"

The Go port ships a plugin layer modelled on the Cordis kernel that
[DeepSeek Harness](https://github.com/deepseek-ai/deepseek-harness) is built on.
The idea is the same: no capability is hard-coded into a main loop. A capability
is a plugin that declares a manifest, runs `Apply(ctx)` immediately on
registration, and reverses itself through `Dispose()` (called in LIFO order on
registry close). If `Apply(ctx)` returns an error, registration fails cleanly.

## What a plugin can be

| Kind | What it provides |
|---|---|
| `tool` | a callable capability (e.g. the demo runner) |
| `proposer` | a model channel |
| `substrate` | an agent framework (opencode, codex, ...) |
| `benchmark` | a benchmark adapter |
| `judge` | a scorer |
| `hook` | a subscriber to lifecycle events |

## Two ways to write one

### 1. Builtin (Go, in-process)

```go
reg := plugin.NewRegistry()
reg.Register(plugin.Manifest{
    Name:        "my-tool",
    Version:     "0.1.0",
    Description: "Does one thing.",
    Kind:        plugin.KindTool,
    Hooks:       []string{plugin.EventAfterTask},
}, &plugin.FuncPlugin{
    ApplyFn: func(ctx *plugin.Context) error {
        ctx.Hooks.On(plugin.EventAfterTask, ctx.Name, func(p map[string]any) error {
            ctx.Log("task finished: %v", p["task"])
            return nil
        })
        return nil
    },
    DisposeFn: func() error { return nil },
})
```

### 2. External (any language, over MCP stdio)

A directory with a `plugin.json` manifest and an entry command that speaks MCP
(JSON-RPC 2.0, newline-delimited) over stdio. The harness is the MCP client, so
**any MCP server is already a harness2 plugin**.

```
.harness2/plugins/wordcount/
  plugin.json
  wordcount.exe        (or node, python, ...)
```

`plugin.json`:

```json
{
  "name": "wordcount",
  "version": "0.1.0",
  "description": "Counts words in text.",
  "kind": "tool",
  "entry": "wordcount.exe",
  "args": [],
  "hooks": ["after_task"]
}
```

The entry must answer `initialize` (with `protocolVersion` negotiation),
`ping`, `resources/list`, `prompts/list`, `tools/list`, and `tools/call`, and
silently ignore `notifications/*` and `harness2/hook` notifications. Relative
`entry` paths in `plugin.json` are resolved against the plugin's own directory,
so manifests stay portable across machines. External plugins start **lazily**
on first tool call or hook dispatch rather than spawning eagerly at discovery.
A complete working example is in `examples/plugins/wordcount/main.go`.

Save `plugin.json`, `bundle.json`, and profile JSON files as **BOM-free UTF-8**
(a leading `\uFEFF` breaks strict JSON parsers).

## Profiles and bundles

Mirroring dsh:

- **Profile** — a named composition of plugins plus config, stored at
  `.harness2/profiles/<name>.json`. `{"name":"web","plugins":["*"]}` loads every
  plugin in `.harness2/plugins/`. Select a profile at runtime with
  `--profile <name>` on `run`, `demo`, `mcp`, and `plugin` commands.
- **Bundle or single plugin** — `harness2 plugin add <dir>` installs either a
  bundle directory (with `bundle.json` listing plugin subdirectories) or a
  single plugin directory (with `plugin.json`) into the plugin home.

## CLI

```
harness2 plugin list [--profile <name>]
harness2 plugin info <name> [--profile <name>]
harness2 plugin add <dir>
harness2 plugin profile [name]
harness2 plugin call <plugin> <tool> '<json-args>' [--profile <name>]
harness2 exp search [--query Q] [--domain D] [--limit N] [query]
harness2 exp add --domain D --cue C --lesson L --evidence E [--task T] [--confidence high|medium|low] [--tags t1,t2] [--edits S] [--id ID]
harness2 exp list [--domain D]
harness2 exp forget --domain D --id ID
harness2 audit [path]
```

Built-in plugins registered by the CLI: `harness2-demo` (local recursion demo),
`harness2-hooks` (lifecycle hook bus), and `harness2-exp` (cross-session
Experience Library and Antigravity harness auditor).

`harness2 plugin list` is **manifest-only**: it reports built-in plugins and
discovered external `plugin.json` manifests without spawning external MCP
subprocesses.

## Antigravity Plugin

`~/.gemini/config/plugins/harness2/` packages harness2 as a native Antigravity
plugin backed by `harness2.exe mcp`, with plain-markdown rules
(`rules/AGENTS.md`) and two slash-invoked skills:

- `/harness2` — recall lessons from `$HARNESS2_HOME/experience/` and run harness2 MCP tools.
- `/harness2-evolve` — record verified cue/lesson/evidence entries after a task and validate harness directories with `harness2 audit` / `harness2_audit_harness`.

Run `harness2 audit ~/.gemini/config/plugins/harness2` to check manifest
schema, MCP command resolution, skill frontmatter, rule size budgets, UTF-8 BOM
absence, and secret hygiene. Exit code is `0` when `ok` is `true`, else `1`.

## Hooks

All 6 lifecycle hook events are wired into the runtime: `before_task`,
`after_task`, `after_rollout`, `after_selection`, `before_propose`, and
`after_propose`. An external plugin subscribes by naming events in its
manifest's `hooks` list; the harness lazily starts the plugin if needed and
forwards each event as an MCP notification `harness2/hook`.

## Where the plugin home lives

`$HARNESS2_HOME`, else `<cwd>/.harness2`. Plugins: `.harness2/plugins/`.
Profiles: `.harness2/profiles/`.

## Relationship to DeepSeek Harness

DeepSeek Harness (dsh) is an open-source agent harness built on Cordis with the
same "everything is a plugin" philosophy: models, tools, skills, sessions,
sandboxes, loops and UI are all swappable, a plugin registers through
`apply(ctx)` and cleans up on unload, and installable plugins declare a
`dsh.bundle` manifest. This package ports that shape to Go: `Apply(ctx)` /
`Dispose()`, a manifest, profiles, bundles, and an MCP client so the ecosystem
of MCP servers plugs straight in.
