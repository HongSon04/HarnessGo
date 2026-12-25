# Plugins — "everything is a plugin"

The Go port ships a plugin layer modelled on the Cordis kernel that
[DeepSeek Harness](https://github.com/deepseek-ai/deepseek-harness) is built on.
No capability is hard-coded into a main loop: each plugin declares a manifest,
runs `Apply(ctx)` on registration, and reverses itself through `Dispose()` (in
LIFO order on registry close). If `Apply(ctx)` returns an error, registration
fails cleanly.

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
    Version:     "1.0.0",
    Description: "Does one thing.",
    Kind:        plugin.KindTool,
    Hooks:       []string{plugin.EventAfterTask},
}, &plugin.FuncPlugin{
    ApplyFn: func(ctx *plugin.Context) error {
        ctx.Hooks.On(plugin.EventAfterTask, ctx.Name, func(p map[string]any) error {
            ctx.Log("task finished: %v", p["task_id"])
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

```text
.harness2/plugins/wordcount/
  plugin.json
  wordcount.exe        (or node, python, ...)
```

`plugin.json`:

```json
{
  "name": "wordcount",
  "version": "1.0.0",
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

## Resilient Supervisor (`v1.0.0`)

External plugins are supervised in `internal/plugin/supervisor.go`:

- **Crash auto-restart with exponential backoff & stability window:** dead subprocesses restart automatically with backoff (`250ms` base, doubling up to `15s`) and reset failure count only after staying alive past the stability window (`5s`), preventing restart storms.
- **TTL `tools/list` caching:** tool schemas are cached in memory (`30s` default TTL) with generation tracking and invalidated immediately on `notifications/tools/list_changed` or `ReloadProfile`.
- **Per-call timeouts:** use `harness2 plugin call --timeout 30s <plugin> <tool> [json]` on the CLI or `timeout_ms` (`100..300000`) in MCP `harness2_plugin_call`.
- **Non-spawning health inspection:** `harness2 plugin health [--profile NAME]` (and `health` inside MCP `harness2_plugin_doctor`) reports `running`, `alive`, `restarts`, `fail_count`, `cached_tools`, and `last_error` without spawning stopped plugins.
- **Environment hygiene & redaction:** child processes receive a scrubbed environment (`HARNESS2_MCP_TOKEN`, `HARNESS2_EMBED_API_KEY`, and other host/runner secrets removed via `config.ScrubEnv`), strict env key validation (`isValidPluginEnvKey` + protected loader/shell vars blocked), and redacted `Manifest.Config` values (`<redacted>`) over MCP (`harness2_plugin_list` and `harness2://plugins`).

## Profiles and bundles

- **Profile** — a named composition of plugins plus config, stored at
  `.harness2/profiles/<name>.json`. `{"name":"web","plugins":["*"]}` loads every
  plugin in `.harness2/plugins/`. Select a profile at runtime with
  `--profile <name>` on `run`, `demo`, `mcp`, and `plugin` commands.
- **Bundle or single plugin** — `harness2 plugin add <dir>` installs either a
  bundle directory (with `bundle.json` listing plugin subdirectories) or a
  single plugin directory (with `plugin.json`) into the plugin home.

## CLI

```text
harness2 plugin [--profile NAME] list
harness2 plugin [--profile NAME] info <name>
harness2 plugin add <dir>
harness2 plugin remove <name>
harness2 plugin [--profile NAME] doctor
harness2 plugin [--profile NAME] health
harness2 plugin profile [name]
harness2 plugin [--profile NAME] call [--timeout DUR] <plugin> <tool> [json-args]
harness2 hooks init <antigravity|claude-code|cursor> [--output DIR] [--dry-run] [--force]
harness2 audit [path] [--ide auto|all|antigravity|cursor|claude-code|windsurf|copilot] [--strict] [--fix] [--format json|text|sarif]
```

Built-in plugins registered by the CLI: `harness2-demo` (local recursion demo),
`harness2-hooks` (lifecycle hook bus), and `harness2-exp` (Cognitive Retrieval
v2 Experience Library and multi-IDE harness auditor).

`harness2 plugin list`, `doctor`, and `health` are **non-spawning**: they
inspect manifests and supervision state without launching external MCP
subprocesses.

## Antigravity Plugin & Multi-IDE Audit

`~/.gemini/config/plugins/harness2/` packages harness2 as a native Antigravity
plugin backed by `harness2.exe mcp`, with plain-markdown rules and slash
skills. Generate BOM-free, injection-safe reflexion hooks for Antigravity,
Claude Code, or Cursor with `harness2 hooks init <ide> [--output DIR]`.

Validate any plugin or workspace harness with:

```text
harness2 audit ~/.gemini/config/plugins/harness2 --ide antigravity --format text
harness2 audit . --ide all --strict --format sarif
```

Checks manifest schema, MCP command resolution, cleartext non-loopback `http://`
MCP URLs, hook shell safety, skill frontmatter, cumulative always-on token
budgets (`H2-BUDGET-001`), duplicate paragraphs (`H2-DUP-001`), contradicting
directives (`H2-CONFLICT-001`), UTF-8 BOM absence (auto-fixable with `--fix`),
secrets (incl. AWS STS, JWT, URL userinfo), and FIFO/symlink guards. Exit code
is `0` when `ok` is `true` (and no warnings under `--strict`), else `1`.

## Hooks (6 Typed Lifecycle Events)

All 6 lifecycle hook events have typed payload structs in `internal/plugin/hooks.go`:

| Event | Struct | Key Fields |
|---|---|---|
| `before_task` | `BeforeTaskPayload` | `domain`, `task_id`, `k`, `modes` |
| `after_task` | `AfterTaskPayload` | `domain`, `task_id`, `k`, `modes`, `ok`, `status` |
| `after_rollout` | `AfterRolloutPayload` | `task_id`, `label`, `ok`, `run_id` |
| `after_selection` | `AfterSelectionPayload` | `task_id`, `mode`, `k`, `chosen_label`, `ok` |
| `before_propose` | `BeforeProposePayload` | `label`, `channel` |
| `after_propose` | `AfterProposePayload` | `label`, `channel`, `ok`, `cost_usd`, `attempts` |

An external plugin subscribes by naming events in its manifest's `hooks` list;
the harness lazily starts the plugin if needed and forwards each event as an
MCP notification `harness2/hook`.

## Where the plugin home lives

`$HARNESS2_HOME`, else `<cwd>/.harness2`. Plugins: `.harness2/plugins/`.
Profiles: `.harness2/profiles/`.

## Relationship to DeepSeek Harness

DeepSeek Harness (dsh) is an open-source agent harness built on Cordis with the
same "everything is a plugin" philosophy: models, tools, skills, sessions,
sandboxes, loops, and UI are all swappable, a plugin registers through
`apply(ctx)` and cleans up on unload, and installable plugins declare a
`dsh.bundle` manifest. This package ports that shape to Go: `Apply(ctx)` /
`Dispose()`, a manifest, profiles, bundles, a resilient supervisor, and an MCP
client so the ecosystem of MCP servers plugs straight in.
