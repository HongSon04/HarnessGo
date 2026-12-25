<p align="center">
  <a href="vi/MCP.md">Tiếng Việt</a> · <strong>English</strong> · <a href="zh-CN/MCP.md">中文</a>
</p>

# Harness² MCP Server (Universal — Stdio & Streamable HTTP)

`harness2 mcp [--profile NAME] [--read-only] [--max-concurrency N] [--http ADDR] [--auth-token TOKEN] [--allow-remote]` is a zero-dependency **MCP `2025-11-25`** server (`protocolVersion` negotiation: `2025-11-25`, `2025-06-18`, `2025-03-26`, `2024-11-05`) supporting **stdio** (newline-delimited JSON-RPC 2.0) and **Streamable HTTP** (`/mcp` + `/healthz`). It works with **every IDE and AI client that speaks MCP**, not just Antigravity.

---

## IDE & Client Setup

Replace `/path/to/harness2` (or `C:\\path\\to\\harness2.exe` on Windows) and set `HARNESS2_HOME` so plugins and the Experience Library stay consistent regardless of the client's working directory. Or run `harness2 install` to auto-configure 9 detected IDEs in one step.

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

Validate with `harness2 audit ~/.gemini/config/plugins/harness2 --ide antigravity` and `agy plugin validate ~/.gemini/config/plugins/harness2`.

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

## Streamable HTTP Transport

```bash
# Loopback bind (default safe mode for local shared MCP clients)
./harness2 mcp --http 127.0.0.1:8787

# Optional read-only & concurrency tuning
./harness2 mcp --http 127.0.0.1:8787 --read-only --max-concurrency 16

# Non-loopback bind requires BOTH --allow-remote AND a token (env fallback: HARNESS2_MCP_TOKEN)
HARNESS2_MCP_TOKEN="replace-with-strong-token" \
  ./harness2 mcp --http 0.0.0.0:8787 --allow-remote
```

- **Endpoints:** `/mcp` (`POST` JSON-RPC, `GET` SSE stream, `DELETE` session teardown) and `/healthz`.
- **Security controls:**
  - Strict `Host`, `Origin`, and `Content-Type` CSRF checks on loopback requests.
  - SHA-256 constant-time Bearer authentication (`--auth-token TOKEN` or `HARNESS2_MCP_TOKEN`).
  - `MCP-Protocol-Version` header validation against negotiated versions.
  - `Mcp-Session-Id` lifecycle: max **256** concurrent sessions, **30-minute** idle TTL.
  - **4 MiB** request body cap (`413` on oversized payloads).
  - **Remote-bind guard:** refuses non-loopback addresses without `--allow-remote` and a non-empty auth token. The built-in listener serves plain HTTP, so **terminate TLS at a reverse proxy** (Caddy, nginx, etc.) before exposing it beyond loopback.

---

## Tool Reference (22 Built-in + Dynamic Plugins)

### Experience Library (Cognitive Retrieval v2)

Search combines **BM25F + packed character trigrams + conservative English stemming + 26 bidirectional synonym clusters (`exact=1.0`, `stem=0.70`, `synonym=0.55`) + A-MEM spreading activation (1-hop `0.35`, 2-hop `0.12`, outgoing `1.0x` / incoming `0.7x`, capped `< 0.85 * seedScore`) + ACT-R decay**, with Vietnamese `Đ/đ` folding and CJK unigrams/bigrams. Optional 3-Way RRF dense vector fusion activates when `HARNESS2_EMBED_URL` is configured (with `HARNESS2_EMBED_MODEL`, optional `HARNESS2_EMBED_API_KEY`, and `HARNESS2_EMBED_ALLOW_PRIVATE=1` for private/local endpoints); uses an SSRF-guarded `net/http` client, quantized `int8` `.vectors.json` cache (`0o600`), and silent 2-Way RRF fallback offline.

| Tool | Required | Optional | Returns |
|---|---|---|---|
| `harness2_exp_search` | — | `query`, `domain`, `project`, `tag`, `min_confidence`, `limit` (`1..50`, default `10`), `compact`, `include_score_details`, `budget_chars`, `max_tokens`, `include_superseded`, `as_of` (RFC3339), `spread_hops` (`-1..2`) | `{store_root, compact, results}` |
| `harness2_exp_get` | `id` | `domain` | Full record incl. `evidence`, `edits`, `links`, bi-temporal fields, and recall telemetry |
| `harness2_exp_add` | `domain`, `cue`, `lesson`, `evidence` | `project`, `task`, `confidence` (`high\|medium\|low`), `tags`, `links`, `supersedes`, `auto_link`, `edits`, `id` | Flattened record + `upserted` + `similar_hints` + `conflicts` (secret guard) |
| `harness2_exp_list` | — | `domain`, `project` | Domain summaries or records in one domain |
| `harness2_exp_forget` | `domain`, `id` | — | `{removed, domain, id}` |
| `harness2_exp_feedback` | `id`, `outcome` (`helpful\|stale\|recalled`) | `domain`, `note` | Updated record with ACT-R counters (repeated `stale` auto-demotes confidence) |
| `harness2_exp_merge` | `from_domain`, `to_domain` | — | `{from, to, moved, merged, skipped}` |
| `harness2_exp_consolidate` | — | `apply` (default `false` = dry-run), `project`, `domain`, `min_similarity` (`0.1..1.0`), `max_lesson_runes` (`100..8192`), `stale_threshold` (`1..100`) | Duplicate clusters (SimHash + Jaccard), fragmented projects, oversized lessons, stale candidates, merge/archive counts (never hard-deletes) |
| `harness2_exp_capture_failure` | `error_output` | `command`, `domain`, `project`, `budget_chars` (`256..200000`, default `4000`) | Read-only scrub of secrets/temp paths/line numbers → `{extracted_query, matched_lessons, is_repeat_failure, suggested_cue, distill_hint}` |
| `harness2_exp_stats` | — | — | Store totals, confidence breakdown, projects, hits, helpful & stale counts |

### Harness Auditor

| Tool | Required | Optional | Returns |
|---|---|---|---|
| `harness2_audit_harness` | — | `path` (default workspace root / cwd), `ide` (comma-separated: `auto\|all\|antigravity\|cursor\|claude-code\|windsurf\|copilot`), `format` (`json` default or `sarif` 2.1.0) | Audit report incl. `H2-BUDGET-001`, `H2-DUP-001`, `H2-CONFLICT-001`, hook/MCP/BOM/secret findings, or SARIF 2.1.0 JSON |

### Dynamic Plugin Host

| Tool | Required | Optional | Returns |
|---|---|---|---|
| `harness2_plugin_list` | — | — | Registered builtin + lazy external manifests (no spawn; `config` values redacted as `<redacted>`) |
| `harness2_plugin_call` | `plugin`, `tool` | `arguments` (object), `timeout_ms` (`100..300000`) | Tool output text from the external plugin |
| `harness2_plugin_doctor` | — | — | Manifest check & runtime supervision `health` array (no spawn) |
| `harness2_plugin_reload` | — | — | Hot-reload profile plugins; invalidates tool cache & emits `notifications/tools/list_changed` |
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

## MCP `2025-11-25` Primitives

- **Prompts (`prompts/list`, `prompts/get`):** `harness2_recall` (`topic`, optional `project`/`domain`), `harness2_distill` (`domain`, optional `project`/`summary`), `harness2_evolve` (optional `path`/`domain`).
- **Resources (`resources/list`, `resources/read`):** `harness2://experience/index` (`text/markdown`), `harness2://experience/stats` (`application/json`), `harness2://plugins` (`application/json`, `config` redacted), and dynamic `harness2://experience/<domain>` (`text/markdown`, template `harness2://experience/{domain}`).
- **Completions (`completion/complete`):** Prefix completions for `domain` and `project` on prompts and `harness2://experience/{domain}` (capped at 100 values with `hasMore`).
- **Logging (`logging/setLevel`):** RFC 5424 levels (`debug` through `emergency`) emitting `notifications/message`.
- **Notifications:** `notifications/progress`, `notifications/resources/list_changed`, `notifications/tools/list_changed`, and `notifications/cancelled`.
- **Structured outputs & annotations:** Tool `annotations` on all 22 built-in tools; `outputSchema` and `structuredContent` alongside `content` for `2025-06-18`+.
- **Operational flags:** `--read-only` (blocks mutating tools and skips vector-cache writes), `--max-concurrency N` (`1..128`, default `16`).

---

## Protocol Guarantees

- **Strict stdout purity (stdio):** `os.Stdout` is redirected to `os.Stderr` once for the entire process lifetime; only mutex-serialized NDJSON JSON-RPC frames ever touch stdout.
- **Concurrent requests & cancellation:** `ping`, `tools/list`, `resources/list`, and `prompts/list` remain instant during active tool calls; `notifications/cancelled` cancels matching request contexts.
- **JSON-RPC 2.0 error codes:** `-32700` (parse error, `id: null`), `-32600` (invalid envelope), `-32601` (unknown method), `-32602` (invalid params / unknown tool / wrong argument type — never silently defaults `max_tasks` or `k`). Notifications (`notifications/*` or omitted `id`) receive zero bytes.
- **License & Source:** Apache-2.0, native Go port of Google LLC's **Harness²** ([arXiv:2610.14224](https://arxiv.org/pdf/2610.14224)). See [PLUGINS.md](PLUGINS.md) for the supervised plugin host.
