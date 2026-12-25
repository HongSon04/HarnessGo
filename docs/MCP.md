<p align="center">
  <a href="vi/MCP.md">Tiếng Việt</a> · <strong>English</strong> · <a href="zh-CN/MCP.md">中文</a>
</p>

# Harness² MCP Server (Universal — Works with Any IDE)

`harness2 mcp [--profile NAME]` is a standard **newline-delimited JSON-RPC 2.0 stdio MCP server** (`protocolVersion` negotiation: `2025-11-25`, `2025-06-18`, `2025-03-26`, `2024-11-05`). It ships tool `annotations`, `structuredContent`, `prompts/*`, `resources/*`, and `notifications/tools/list_changed`, and works with **every IDE and AI client that supports MCP stdio** — not just Antigravity.

---

## IDE & Client Setup

Replace `/path/to/harness2` (or `C:\\path\\to\\harness2.exe` on Windows) and set `HARNESS2_HOME` so plugins and the Experience Library stay consistent regardless of the client's working directory.

### 1. Cursor (`~/.cursor/mcp.json` or `.cursor/mcp.json`)

```json
{
  "mcpServers": {
    "harness2": {
      "command": "/path/to/harness2",
      "args": ["mcp"],
      "env": { "HARNESS2_HOME": "/path/to/harness2/.harness2" }
    }
  }
}
```

### 2. Windsurf (`~/.codeium/windsurf/mcp_config.json`)

```json
{
  "mcpServers": {
    "harness2": {
      "command": "/path/to/harness2",
      "args": ["mcp"],
      "env": { "HARNESS2_HOME": "/path/to/harness2/.harness2" }
    }
  }
}
```

### 3. VS Code (`.vscode/mcp.json` — GitHub Copilot Agent Mode)

```json
{
  "servers": {
    "harness2": {
      "type": "stdio",
      "command": "/path/to/harness2",
      "args": ["mcp"],
      "env": { "HARNESS2_HOME": "/path/to/harness2/.harness2" }
    }
  }
}
```

*(For **Cline** / **Roo Code**, add the `mcpServers` block from Cursor above inside their MCP settings JSON.)*

### 4. Antigravity App & `agy` CLI (`~/.gemini/config/plugins/harness2/mcp_config.json`)

```json
{
  "mcpServers": {
    "harness2": {
      "command": "/path/to/harness2",
      "args": ["mcp"],
      "env": { "HARNESS2_HOME": "/path/to/harness2/.harness2" }
    }
  }
}
```

Validate with `harness2 audit ~/.gemini/config/plugins/harness2` and `agy plugin validate ~/.gemini/config/plugins/harness2`.

### 5. Claude Desktop (`claude_desktop_config.json`)

Use the same `mcpServers` JSON block as Cursor/Windsurf.

### 6. Claude Code CLI

```bash
# POSIX (Linux / macOS / Git Bash)
claude mcp add harness2 -e HARNESS2_HOME="/path/to/harness2/.harness2" -- "/path/to/harness2" mcp
```

```powershell
# Windows PowerShell
claude mcp add harness2 -e HARNESS2_HOME="C:\path\to\harness2\.harness2" -- "C:\path\to\harness2.exe" mcp
```

### 7. Perch Terminal (`.perch/mcp.json`)

Same `mcpServers` block; see `.perch/mcp.json` in this repository.

### 8. DeepSeek Harness (Cordis patch)

Merge `docs/dsh-harness2.cordis.yml` into `~/.dsh/profiles/desktop/cordis.patch.yml` (set `HARNESS2_HOME` and raise `toolCallTimeoutMs` to `3600000`+ for long benchmark sweeps).

---

## Tool Reference (20 Built-in + Dynamic Plugins)

### Experience Library (Persistent Cross-Session Memory)

Search runs a pure-Go **Hybrid BM25F + Character Trigram RRF + ACT-R Decay** ranker with code-identifier splitting, Vietnamese `Đ/đ` folding, CJK unigrams/bigrams, near-duplicate detection, and an mtime-invalidated domain cache.

| Tool | Required | Optional | Returns |
|---|---|---|---|
| `harness2_exp_search` | — | `query`, `domain`, `project`, `tag`, `min_confidence`, `limit` (`1..50`, default `10`), `compact`, `include_score_details` | Ranked `{store_root, results}` (compact projection when `compact: true`) |
| `harness2_exp_get` | `id` | `domain` | Full record incl. `evidence`, `edits`, `links`, and recall telemetry |
| `harness2_exp_add` | `domain`, `cue`, `lesson`, `evidence` | `project`, `task`, `confidence` (`high\|medium\|low`), `tags`, `links`, `edits`, `id` | Flattened record + `upserted` + cross-domain `similar_hints` (secret guard) |
| `harness2_exp_list` | — | `domain`, `project` | Domain summaries or records in one domain |
| `harness2_exp_forget` | `domain`, `id` | — | `{removed, domain, id}` |
| `harness2_exp_feedback` | `id`, `outcome` (`helpful\|stale\|recalled`) | `domain`, `note` | Updated record with ACT-R counters (repeated `stale` auto-demotes confidence) |
| `harness2_exp_merge` | `from_domain`, `to_domain` | — | `{from, to, moved, merged, skipped}` |
| `harness2_exp_stats` | — | — | Store totals, confidence breakdown, projects, hits, helpful & stale counts |

### Harness Auditor

| Tool | Required | Optional | Returns |
|---|---|---|---|
| `harness2_audit_harness` | — | `path` (default repo root / cwd) | `{path, ok, errors, warnings, stats}` |

### Dynamic Plugin Host

| Tool | Required | Optional | Returns |
|---|---|---|---|
| `harness2_plugin_list` | — | — | Registered builtin + lazy external manifests (no spawn) |
| `harness2_plugin_call` | `plugin`, `tool` | `arguments` (object) | Tool output text from the external plugin |
| `harness2_plugin_doctor` | — | — | Health check per discovered plugin (incl. relative path traversal guard) |
| `harness2_plugin_reload` | — | — | Hot-reload profile plugins; emits `notifications/tools/list_changed` |
| `plugin__<name>__<tool>` | per plugin schema | per plugin schema | Direct proxy to external MCP plugin tools |

### MCP Prompts & Resources (`2025-11-25`)

- **Prompts (`prompts/list`, `prompts/get`):** `harness2_recall` (`topic`, optional `project`/`domain`), `harness2_distill` (`domain`, optional `project`/`summary`), `harness2_evolve` (optional `path`/`domain`).
- **Resources (`resources/list`, `resources/read`):** `harness2://experience/index` (`text/markdown`), `harness2://experience/stats` (`application/json`), `harness2://plugins` (`application/json`), and dynamic `harness2://experience/<domain>` (`text/markdown`, template `harness2://experience/{domain}`).

### Benchmarks & Demo

| Tool | Key Parameters |
|---|---|
| `harness2_demo` | `output` (confined to repo/cwd/temp subdir), `k` (`1..10`), `mode` (`both\|parallel\|sequential`) |
| `harness2_tasks` | none (lists demo tasks) |
| `harness2_version` | none |
| `harness2_check` | `bench` (`jb\|lab\|wb`), `subset` (`office\|web\|code`), `substrate` (`oc\|cx`) |
| `harness2_run` | `bench`, `subset`, `substrate`, `k`, `modes`, `split`, `max_tasks`, `dry_run` |
| `harness2_judge` | `bench`, `subset`, `substrate`, `k`, `modes` |
| `harness2_report` | `bench`, `subset`, `substrate`, `k`, `modes` |

---

## Protocol Guarantees

- **MCP `2025-11-25` capabilities:** Every built-in tool carries `annotations`; successful JSON-object results include `structuredContent` alongside `content` for protocol versions `2025-06-18` and `2025-11-25`; `tools.listChanged` emits `notifications/tools/list_changed` on plugin reload.
- **Strict stdout purity:** `os.Stdout` is redirected to `os.Stderr` once for the entire process lifetime; only mutex-serialized NDJSON JSON-RPC frames ever touch stdout.
- **Concurrent requests & cancellation:** `ping`, `tools/list`, `resources/list`, and `prompts/list` remain instant even during active tool calls; `notifications/cancelled` cancels matching request contexts.
- **JSON-RPC 2.0 error codes:** `-32700` (parse error, `id: null`), `-32600` (invalid request envelope), `-32601` (unknown method), `-32602` (invalid params / unknown tool / wrong argument type — never silently defaults `max_tasks` or `k`). Notifications (`notifications/*` or omitted `id`) receive zero bytes.
- **License & Source:** Apache-2.0, native Go port of Google LLC's **Harness²** ([arXiv:2610.14224](https://arxiv.org/pdf/2610.14224)).
