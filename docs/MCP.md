<p align="center">
  <a href="vi/MCP.md">Tiếng Việt</a> · <strong>English</strong> · <a href="zh-CN/MCP.md">中文</a>
</p>

# Harness² MCP Server (Universal — Stdio, Streamable HTTP & Web Dashboard)

`harness2 mcp [--profile NAME] [--read-only] [--max-concurrency N] [--http ADDR] [--auth-token TOKEN] [--allow-remote] [--tls-cert FILE --tls-key FILE]` is a zero-dependency **MCP `2025-11-25`** server (`protocolVersion` negotiation: `2025-11-25`, `2025-06-18`, `2025-03-26`, `2024-11-05`) supporting **stdio** (newline-delimited JSON-RPC 2.0), **Streamable HTTP/HTTPS** (`/mcp`, `/healthz`, embedded Web Dashboard `/ui/`, `/api/*`, and real-time SSE watcher), and a managed background daemon (`harness2 daemon`). It works with **every IDE and AI client that speaks MCP**, not just Antigravity.

---

## IDE & Client Setup

Replace `/path/to/harness2` (or `C:\\path\\to\\harness2.exe` on Windows) and set `HARNESS2_HOME` so plugins and the Experience Library stay consistent regardless of the client's working directory. Or run `harness2 install` to auto-configure 9 detected IDEs in one step (supports `--http URL`, `--token-env VARNAME`, `--with-hooks`, `--profile NAME`, `--scope user|project`, `--dry-run`, and `--uninstall`).

```bash
# Auto-wire stdio MCP + live reflexion hooks
harness2 install --with-hooks

# Or wire clients to a shared local HTTP server with Bearer token from env
harness2 install --http http://127.0.0.1:8787 --token-env HARNESS2_MCP_TOKEN

# Verify binary, store health, 9 IDE configs, plugins, embeddings, and code drift (6 checks)
harness2 doctor --fix
```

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

Running `harness2 install antigravity` automatically unpacks the full embedded portable plugin bundle from `plugins/antigravity/` (skills, `rules/AGENTS.md`, `README.md`, `assets/logo.jpg`, and `plugin.json`) while wiring your resolved binary into `mcp_config.json`. Standalone releases also include `harness2_antigravity_plugin_v2.3.0.zip`.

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

## Streamable HTTP Transport, Web Dashboard & SSE Watcher

```bash
# Loopback bind (default safe mode for local shared MCP clients + /ui/ dashboard)
./harness2 mcp --http 127.0.0.1:8787

# Optional read-only & concurrency tuning
./harness2 mcp --http 127.0.0.1:8787 --read-only --max-concurrency 16

# Non-loopback bind requires BOTH --allow-remote AND a token (env fallback: HARNESS2_MCP_TOKEN).
# Pass --tls-cert and --tls-key for native TLS 1.2+ (suppresses cleartext warning), or terminate TLS at a reverse proxy.
HARNESS2_MCP_TOKEN="replace-with-strong-token" \
  ./harness2 mcp --http 0.0.0.0:8787 --allow-remote \
  --tls-cert /path/to/cert.pem --tls-key /path/to/key.pem

# Background daemon (writes daemon.json / daemon.log with 0o600; auth token via HARNESS2_MCP_TOKEN only)
./harness2 daemon start --http 127.0.0.1:8787 [--auth-token TOK] [--allow-remote] [--tls-cert F --tls-key F] [--profile NAME] [--read-only] [--json]
./harness2 daemon status [--json]
./harness2 daemon stop [--json]
```

- **Endpoints:**
  - `/mcp` (`POST` JSON-RPC, `GET` SSE stream, `DELETE` session teardown)
  - `/healthz`
  - `/ui/` (`/` and `/ui` return `302` redirects to `/ui/`): embedded zero-CDN workbench (`//go:embed ui/*`, Light/Dark theme, Bearer token modal in `sessionStorage` only).
- **5 Dashboard Tabs (`v2.2.0` Full CRUD, Upgrade, Auto-Link & Code Drift):**
  - **Search & Score Inspector:** visual `BM25F` / `Trigram` / `Spread` / `Vector` / `RRF` score breakdown (`/` focuses search), `+ New Lesson` modal (`role="dialog"`, `Esc` closes, with `files`/`symbols`/`auto_link` and `similar_hints`/`conflicts`), plus a Detail Drawer showing `files`/`symbols` chips, `valid_from`/`valid_to`, feedback buttons, `Edit`, `Supersede` (prefills `supersedes`), and 2-step inline `Delete` (`Confirm Delete` / `Cancel`). All mutating controls are disabled in `--read-only`.
  - **Memory Graph:** interactive SVG with pan, zoom, and filters (solid `link`, dashed `supersedes`, capped at 500 nodes).
  - **Consolidate:** hygiene dry-run & inline-confirm apply (never hard-deletes), **Legacy Store Upgrade & Auto-Link** dry-run preview/proposed edges table & inline-confirmed Apply buttons, plus **Code Drift Detector** (`anchored_records`, `drifted_count`, `missing_file`/`missing_symbol` list).
  - **IDE Audit:** 5-IDE always-on token gauge & filterable findings table (strictly scoped to server workspace root).
  - **Plugins:** runtime supervision health table (`config` values redacted as `<redacted>`).
- **16 Guarded JSON API Routes (`/api/*`):**
  - `GET /api/overview` — version (`2.3.0`), mode, store totals, plugin health counts, active SSE sessions, watcher status
  - `GET /api/search` — hybrid search with score details (`SkipVectorWrite` respected in `--read-only`)
  - `GET /api/record` — fetch single record by `id` (optional `domain`)
  - `POST /api/record/save` — create, upsert, or supersede with `files`, `symbols`, `supersedes`, `auto_link`; returns `{record, upserted, similar_hints, conflicts}` (`400` on validation/secret errors without echoing secrets; broadcasts `notifications/resources/list_changed`)
  - `POST /api/record/delete` — delete `{domain, id}` (`400` if blank, `404` if missing, `200 {deleted: true, domain, id}`; broadcasts `notifications/resources/list_changed`)
  - `GET /api/graph` — deterministic relationship graph (capped at 500 nodes)
  - `GET /api/consolidate` — consolidation hygiene dry-run
  - `POST /api/consolidate/apply` — apply consolidation (blocked in `--read-only`; broadcasts `notifications/resources/list_changed` on change)
  - `GET /api/upgrade` & `POST /api/upgrade/apply` — legacy store upgrade dry-run/apply (`include_consolidate`, `min_similarity` `0.05..1.0`, `domain`, `project`; apply broadcasts `notifications/resources/list_changed` when `DomainsRewritten > 0 || LinksAdded > 0`)
  - `GET /api/autolink` & `POST /api/autolink/apply` — related-link preview/apply (`min_similarity` `0.05..1.0`, `max_links_per_record` `1..20`, `same_domain_only`, `domain`, `project`; apply broadcasts `notifications/resources/list_changed` when `EdgesAdded > 0`)
  - `GET /api/drift` — code drift check strictly scoped to server workspace/`cwd` (ignores caller `repo` query param)
  - `POST /api/feedback` — record `helpful` / `stale` feedback (blocked in `--read-only`)
  - `GET /api/audit` — multi-IDE audit strictly scoped to server workspace root (ignores caller `path` params)
  - `GET /api/plugins` — redacted manifests & runtime supervision health
- **Real-Time SSE Watcher (`mcp_watcher.go`):** polls the experience store fingerprint (`root` mtime, `INDEX.md` mtime/size, sorted domain directories + `records.json` mtime/size; default `1s`) and broadcasts `notifications/resources/list_changed` to open SSE sessions when external edits occur.
- **Security controls:**
  - Strict `Host`, single-value loopback `Origin`, and `Content-Type` CSRF checks.
  - Strict CSP on `/ui/` (`default-src 'self'; style-src 'self'; script-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'`), `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, 100% XSS-safe DOM/SVG APIs (zero `innerHTML`/`outerHTML`/`insertAdjacentHTML`/`document.write`/`localStorage`/`eval`/`new Function`).
  - POST mutation guard: `--read-only` returns `403`, non-JSON `Content-Type` returns `415`, and payloads over 1 MiB return `413`.
  - SHA-256 constant-time Bearer authentication (`--auth-token TOKEN` or `HARNESS2_MCP_TOKEN`).
  - `MCP-Protocol-Version` header validation against negotiated versions.
  - `Mcp-Session-Id` lifecycle: max **256** concurrent sessions, **30-minute** idle TTL.
  - Body caps: **4 MiB** on `/mcp`, **1 MiB** on `/api/*` (`413` on oversized payloads).
  - **Remote-bind & TLS guard:** refuses non-loopback addresses without `--allow-remote` and a non-empty auth token. Pass `--tls-cert FILE --tls-key FILE` for **native TLS 1.2+** (both flags required together, validated as regular readable files; suppresses the cleartext warning), or terminate TLS at a reverse proxy (Caddy, nginx, etc.).
  - **Daemon secret hygiene:** `harness2 daemon` stores metadata in `daemon.json` (`0o600`) and logs in `daemon.log` (`0o600`), passing the auth token strictly via `HARNESS2_MCP_TOKEN` env var (never persisted to disk or child argv).

---

## Tool Reference (27 Built-in + Dynamic Plugins)

### Experience Library (Cognitive Retrieval v2 + Code Anchors)

Search combines **BM25F + packed character trigrams + conservative English stemming + 26 bidirectional synonym clusters (`exact=1.0`, `stem=0.70`, `synonym=0.55`) + A-MEM spreading activation (1-hop `0.35`, 2-hop `0.12`, outgoing `1.0x` / incoming `0.7x`, capped `< 0.85 * seedScore`) + ACT-R decay**, with Vietnamese `Đ/đ` folding and CJK unigrams/bigrams. Optional 3-Way RRF dense vector fusion activates when `HARNESS2_EMBED_URL` is configured (with `HARNESS2_EMBED_MODEL`, optional `HARNESS2_EMBED_API_KEY`, and `HARNESS2_EMBED_ALLOW_PRIVATE=1` for private/local endpoints); uses an SSRF-guarded `net/http` client, quantized `int8` `.vectors.json` cache (`0o600`), and silent 2-Way RRF fallback offline.

All older `v0.1.0`–`v2.0.0` `records.json` files load seamlessly without migration (`files`, `symbols`, `valid_from`, `valid_to`, `status`, `supersedes`, `superseded_by` are `omitempty`). HarnessGo stays pure stdlib (`CGO_ENABLED=0`) with a lightweight **Experience/Memory Graph** instead of duplicating heavy CGO AST parsing—pair it with AST servers like `codebase-memory-mcp` by anchoring verified lessons via `files`/`symbols`.

| Tool | Required | Optional | Returns |
|---|---|---|---|
| `harness2_exp_search` | — | `query`, `domain`, `project`, `tag`, `min_confidence`, `limit` (`1..50`, default `10`), `compact`, `include_score_details`, `budget_chars`, `max_tokens`, `include_superseded`, `as_of` (RFC3339), `spread_hops` (`-1..2`) | `{store_root, compact, results}` |
| `harness2_exp_for_files` | — | `files` (string[]), `symbols` (string[]), `domain`, `project`, `limit` (`1..50`, default `10`), `budget_chars` (`1..200000`), `spread_hops` (`-1..2`), `compact` | Read-only `{store_root, compact, results}` anchored to relative file paths and/or symbols |
| `harness2_exp_get` | `id` | `domain` | Full record incl. `evidence`, `edits`, `links`, `files`, `symbols`, bi-temporal fields, and recall telemetry |
| `harness2_exp_add` | `domain`, `cue`, `lesson`, `evidence` | `project`, `task`, `confidence` (`high\|medium\|low`), `tags`, `links`, `files` (string[]), `symbols` (string[]), `supersedes`, `auto_link`, `edits`, `id` | Flattened record + `upserted` + `similar_hints` + `conflicts` (secret guard) |
| `harness2_exp_list` | — | `domain`, `project` | Domain summaries or records in one domain |
| `harness2_exp_forget` | `domain`, `id` | — | `{removed, domain, id}` |
| `harness2_exp_feedback` | `id`, `outcome` (`helpful\|stale\|recalled`) | `domain`, `note` | Updated record with ACT-R counters (repeated `stale` auto-demotes confidence) |
| `harness2_exp_merge` | `from_domain`, `to_domain` | — | `{from, to, moved, merged, skipped}` |
| `harness2_exp_consolidate` | — | `apply` (default `false` = dry-run), `project`, `domain`, `min_similarity` (`0.1..1.0`), `max_lesson_runes` (`100..8192`), `stale_threshold` (`1..100`) | Duplicate clusters (SimHash + Jaccard), fragmented projects, oversized lessons, stale candidates, merge/archive counts (never hard-deletes) |
| `harness2_exp_auto_link` | — | `apply` (default `false` = dry-run; allowed in `--read-only` when `false`), `min_similarity` (default `0.14`, range `0.05..1.0`), `max_links_per_record` (default `4`, range `1..20`), `same_domain_only`, `domain`, `project` | `{dry_run, scanned_records, records_updated, edges_added, proposed_edges}` |
| `harness2_exp_upgrade` | — | `apply` (default `false` = dry-run; allowed in `--read-only` when `false`), `include_consolidate`, `min_similarity` (`0.05..1.0`), `domain`, `project` | Non-destructive legacy store upgrade report (`valid_from_backfilled`, `anchors_backfilled`, `links_added`, `boms_stripped`, `domains_rewritten`) |
| `harness2_exp_graph` | — | `format` (`json\|mermaid\|dot`, default `json`), `domain`, `project`, `include_superseded`, `max_nodes` (`1..1000`, default `200`) | Read-only `GraphData` (`nodes`, `edges`, `domains`, `total_records`) for `json`, or `{format, nodes, edges, diagram}` for `mermaid`/`dot` |
| `harness2_exp_distill_git` | — | `rev` (default `HEAD`), `repo_dir` (validated against allowed roots), `domain`, `project` | Read-only secret-scrubbed `GitDistillDraft` incl. `suggested_*`, `record`, and `secrets_scrubbed` |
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
- **Notifications:** `notifications/progress`, `notifications/resources/list_changed` (including real-time SSE watcher broadcasts), `notifications/tools/list_changed`, and `notifications/cancelled`.
- **Structured outputs & annotations:** Tool `annotations` on all 27 built-in tools; `outputSchema` and `structuredContent` alongside `content` for `2025-06-18`+.
- **Operational flags:** `--read-only` (blocks mutating tools, `apply=true` on `consolidate`/`auto_link`/`upgrade`, API writes, and vector-cache writes), `--max-concurrency N` (`1..128`, default `16`), `--tls-cert FILE --tls-key FILE` (TLS 1.2+).

---

## Protocol Guarantees

- **Strict stdout purity (stdio):** `os.Stdout` is redirected to `os.Stderr` once for the entire process lifetime; only mutex-serialized NDJSON JSON-RPC frames ever touch stdout. Since `v2.2.0`, MCP `errOut` is wrapped with a mutex-protected `syncWriter` so concurrent tool goroutines never race on logging.
- **Concurrent requests & cancellation:** `ping`, `tools/list`, `resources/list`, and `prompts/list` remain instant during active tool calls; `notifications/cancelled` cancels matching request contexts.
- **JSON-RPC 2.0 error codes:** `-32700` (parse error, `id: null`), `-32600` (invalid envelope), `-32601` (unknown method), `-32602` (invalid params / unknown tool / wrong argument type — never silently defaults `max_tasks` or `k`). Notifications (`notifications/*` or omitted `id`) receive zero bytes.
- **License & Source:** Apache-2.0, native Go port of Google LLC's **Harness²** ([arXiv:2610.14224](https://arxiv.org/pdf/2610.14224)). See [PLUGINS.md](PLUGINS.md) for the supervised plugin host and reflexion hooks.
