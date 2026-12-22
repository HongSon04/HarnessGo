<p align="center">
  <a href="vi/MCP.md">Tiếng Việt</a> · <strong>English</strong> · <a href="zh-CN/MCP.md">中文</a>
</p>

# Harness² MCP Server (Universal — Works with Any IDE)

`harness2 mcp [--profile NAME]` is a standard **newline-delimited JSON-RPC 2.0 stdio MCP server** (`protocolVersion` negotiation: `2025-06-18`, `2025-03-26`, `2024-11-05`). It works with **every IDE and AI client that supports MCP stdio** — not just Antigravity.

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

## Tool Reference (14 Built-in + Dynamic Plugins)

### Experience Library (Persistent Cross-Session Memory)

| Tool | Required | Optional | Returns |
|---|---|---|---|
| `harness2_exp_search` | — | `query`, `domain`, `limit` (`1..50`, default `10`) | Ranked `{store_root, results: [{record, score}]}` |
| `harness2_exp_add` | `domain`, `cue`, `lesson`, `evidence` | `task`, `confidence` (`high\|medium\|low`), `tags` (`string[]`), `edits`, `id` | Saved record (auto-dedup, secret guard) |
| `harness2_exp_list` | — | `domain` | Domain summaries or records in one domain |
| `harness2_exp_forget` | `domain`, `id` | — | `{removed, domain, id}` |

### Harness Auditor

| Tool | Required | Optional | Returns |
|---|---|---|---|
| `harness2_audit_harness` | — | `path` (default repo root / cwd) | `{path, ok, errors, warnings, stats}` |

### Dynamic Plugin Host

| Tool | Required | Optional | Returns |
|---|---|---|---|
| `harness2_plugin_list` | — | — | Registered builtin + lazy external manifests (no spawn) |
| `harness2_plugin_call` | `plugin`, `tool` | `arguments` (object) | Tool output text from the external plugin |
| `plugin__<name>__<tool>` | per plugin schema | per plugin schema | Direct proxy to external MCP plugin tools |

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

- **Strict stdout purity:** `os.Stdout` is redirected to `os.Stderr` once for the entire process lifetime; only mutex-serialized NDJSON JSON-RPC frames ever touch stdout.
- **Concurrent requests & cancellation:** `ping`, `tools/list`, `resources/list`, and `prompts/list` remain instant even during active tool calls; `notifications/cancelled` cancels matching request contexts.
- **JSON-RPC 2.0 error codes:** `-32700` (parse error, `id: null`), `-32600` (invalid request envelope), `-32601` (unknown method), `-32602` (invalid params / unknown tool / wrong argument type — never silently defaults `max_tasks` or `k`). Notifications (`notifications/*` or omitted `id`) receive zero bytes.
- **License & Source:** Apache-2.0, native Go port of Google LLC's **Harness²** ([arXiv:2610.14224](https://arxiv.org/pdf/2610.14224)).
