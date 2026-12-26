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

## Resilient Supervisor (`v1.0.0+`)

External plugins are supervised in `internal/plugin/supervisor.go`:

- **Crash auto-restart with exponential backoff & stability window:** dead subprocesses restart automatically with backoff (`250ms` base, doubling up to `15s`) and reset failure count only after staying alive past the stability window (`5s`), preventing restart storms.
- **TTL `tools/list` caching:** tool schemas are cached in memory (`30s` default TTL) with generation tracking and invalidated immediately on `notifications/tools/list_changed` or `ReloadProfile`.
- **Per-call timeouts:** use `harness2 plugin call --timeout 30s <plugin> <tool> [json]` on the CLI or `timeout_ms` (`100..300000`) in MCP `harness2_plugin_call`.
- **Non-spawning health inspection:** `harness2 plugin health [--profile NAME]`, `harness2 doctor [--fix] [--json] [--profile NAME]`, MCP `harness2_plugin_doctor`, and the `v2.2.0` full-CRUD Web Dashboard **Plugins** tab (`GET /api/plugins` on `harness2 mcp --http 127.0.0.1:8787`, alongside 15 other `/api/*` routes for CRUD, Upgrade, Auto-Link, and Code Drift) report `running`, `alive`, `restarts`, `fail_count`, `cached_tools`, and `last_error` without spawning stopped plugins.
- **Embedded Antigravity plugin bundle (`v2.3.0`):** The canonical portable Antigravity bundle lives in `plugins/antigravity/` (`plugin.json`, `mcp_config.json`, `README.md`, `rules/AGENTS.md`, `skills/harness2/SKILL.md`, `skills/harness2-evolve/SKILL.md`, `assets/logo.jpg`), is embedded via `plugins/embed.go` into `harness2 install antigravity`, and ships standalone in GitHub Releases as `harness2_antigravity_plugin_v2.3.0.zip`.
- **CI `-race` hardening (`v2.2.0`):** `MCPClient.Close()` tracks reaping with `reaped atomic.Bool` and spawns a deferred reaper goroutine if `CloseReaderTimeout` expires before `readLoop` finishes (strictly honoring `os/exec.Cmd.StdoutPipe` ordering with `cmd.Wait()`). In tests (`internal/plugin/plugin_test.go`), `l.client` reads are guarded under `startMu` and unsynchronized `cmd.ProcessState` polling is replaced by `reaped.Load()`. On the server side, MCP `errOut` is wrapped in a mutex-protected `syncWriter`.
- **Environment hygiene & redaction:** child processes receive a scrubbed environment (`HARNESS2_MCP_TOKEN`, `HARNESS2_EMBED_API_KEY`, and other host/runner secrets removed via `config.ScrubEnv`), strict env key validation (`isValidPluginEnvKey` + protected loader/shell vars blocked), and redacted `Manifest.Config` values (`<redacted>`) over MCP (`harness2_plugin_list`, `harness2://plugins`, and `/api/plugins`).

## Profiles and bundles

- **Profile** — a named composition of plugins plus config, stored at
  `.harness2/profiles/<name>.json`. `{"name":"web","plugins":["*"]}` loads every
  plugin in `.harness2/plugins/`. Select a profile at runtime with
  `--profile <name>` on `run`, `demo`, `mcp`, `install`, `doctor`, and `plugin` commands.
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
harness2 daemon <start|stop|status> [--http ADDR] [--auth-token TOK] [--allow-remote] [--tls-cert F --tls-key F] [--profile NAME] [--read-only] [--json]
harness2 mcp [--profile NAME] [--read-only] [--max-concurrency N] [--http ADDR] [--auth-token TOKEN] [--allow-remote] [--tls-cert FILE --tls-key FILE]
harness2 doctor [--fix] [--json] [--profile NAME]
harness2 install [target] [--http URL] [--token-env VARNAME] [--with-hooks] [--dry-run] [--uninstall] [--profile NAME] [--scope user|project]
harness2 exp <search|add|get|list|forget|feedback|merge|consolidate|graph|sync|distill-git|for-files|drift|auto-link|upgrade|stats|export|import>
harness2 hooks init <antigravity|claude-code|cursor> [--output DIR] [--dry-run] [--force]
harness2 hooks run [--ide antigravity|claude-code|cursor|generic] --event NAME [--budget-chars N] [--domain D] [--project P]
harness2 audit [path] [--ide auto|all|antigravity|cursor|claude-code|windsurf|copilot] [--strict] [--fix] [--format json|text|sarif]
```

Built-in plugins registered by the CLI: `harness2-demo` (local recursion demo),
`harness2-hooks` (lifecycle hook bus), and `harness2-exp` (Cognitive Retrieval
v2 Experience Library with code-anchored recall, drift detection, `auto-link`,
1-command legacy `upgrade`, graph export, sync, git commit distillation, and
multi-IDE harness auditor).

`harness2 plugin list`, `doctor`, `health`, and `harness2 doctor` (6 checks:
`binary`, `experience_store`, `ide_configs`, `plugins`, `embeddings`, and
read-only `code_drift`) are **non-spawning**: they inspect manifests and
supervision state without launching external MCP subprocesses.

## Antigravity Plugin, Live Reflexion Hooks & Multi-IDE Audit

`~/.gemini/config/plugins/harness2/` packages harness2 as a native Antigravity
plugin backed by `harness2.exe mcp` (27 built-in tools, optional native TLS 1.2+
via `--tls-cert`/`--tls-key`, and background `harness2 daemon`), with
plain-markdown rules and slash skills.

- **Static templates (`hooks init`):** generates BOM-free, injection-safe hook
  configs and rule templates referencing `harness2_exp_search` and
  `harness2_exp_add` for Antigravity, Claude Code, and Cursor (or pass
  `--with-hooks` to `harness2 install`).
- **Live hook handler (`hooks run`):** reads stdin JSON (capped at 256 KiB,
  **always exits `0`** so IDE tool execution is never blocked), runs
  file-anchored recall on `PreToolUse` (`Edit`/`Write`/`Read`), scrubs failure
  output, and injects matching verified lessons (`hookSpecificOutput.additionalContext`
  for Claude Code; compact JSON for Cursor and Antigravity). `Stop` events emit
  a brief distill reminder.
- **Complement to AST MCP servers:** HarnessGo keeps a pure-stdlib, zero-CGO
  **Experience/Memory Graph** rather than duplicating heavy AST call-graph
  parsing; pair it with tools like `codebase-memory-mcp` by anchoring verified
  lessons via `files` and `symbols`.

Validate any plugin or workspace harness with:

```text
harness2 audit ~/.gemini/config/plugins/harness2 --ide antigravity --format text
harness2 audit . --ide all --strict --format sarif
harness2 doctor --fix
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
