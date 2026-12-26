<p align="center">
  <a href="README.vi.md">Tiếng Việt</a> · <strong>English</strong> · <a href="README.zh-CN.md">中文</a>
</p>

<p align="center">
  <img src="assets/banner-go.jpg" alt="Harness² Native Go" width="100%">
</p>

<h1 align="center">HarnessGo <small>(Harness²)</small></h1>

<p align="center">
  <strong>Recursive Agent Harnessing · Universal MCP <code>2025-11-25</code> Server &amp; Web Dashboard · Native Go (Zero External Dependencies)</strong><br>
  A native Go port of <a href="https://github.com/google-research/harness2">Google Research's Harness²</a> (<a href="https://arxiv.org/pdf/2610.14224">arXiv:2610.14224</a>), shipping <code>v2.3.0</code> as a single ~15 MB pure-stdlib binary (0 external Go dependencies, <code>go 1.24</code>, <code>CGO_ENABLED=0</code>, direct <code>go install</code> support via <code>/v2</code>) with code-anchored Cognitive Retrieval v2 memory, native TLS, a background <code>daemon</code>, a full-CRUD embedded <code>/ui/</code> workbench, real-time SSE watcher, embedded Antigravity plugin bundle, live reflexion hooks, 6-check <code>doctor</code>, multi-IDE SARIF auditor, and a supervised MCP plugin host for <strong>9 IDEs &amp; AI clients</strong>.
</p>

<p align="center">
  <a href="https://github.com/HongSon04/HarnessGo/actions/workflows/ci.yml"><img src="https://github.com/HongSon04/HarnessGo/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.24%2B%20stdlib-00ADD8?logo=go&logoColor=white" alt="Go"></a>
  <a href="docs/MCP.md"><img src="https://img.shields.io/badge/MCP-2025--11--25%20%2F%20HTTP%20%2B%20UI-10B981" alt="MCP"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-Apache%202.0-34A853" alt="License"></a>
</p>

---

## What It Is

A **harness** is everything around an AI model that makes it an effective agent: system prompts, rules, skills, memory, hooks, scripts, subagents, and plugins. **Harness²** optimizes that harness across two coupled loops while keeping model weights fixed:

1. **Task-level recursion (`Propose–Probe–Compose`)** — proposes targeted harness edits, probes them on the same task (`R = 4k` rollouts, `P = 3k` editor sessions), and composes the winner from execution contrasts without ground-truth rubrics.
2. **Harnessing-level recursion (`Experience Library`)** — distills verified `cue` / `lesson` / `evidence` records into a bi-temporal, graph-linked library (`INDEX.md` + `EXPERIENCE.md`) recalled before future tasks.

<p align="center">
  <img src="assets/architecture-go.jpg" alt="Harness² Native Go Architecture — Universal MCP Server for Any IDE" width="100%">
</p>

> **Works everywhere MCP stdio or Streamable HTTP is supported:** Antigravity (`agy`), Cursor, Windsurf, VS Code (Copilot / Cline / Roo Code), Claude Code, Claude Desktop, Perch, and DeepSeek Harness — **not tied to any single IDE**.

---

## What's New in `v2.3.0`

- **6-Target Release Parity (`windows/arm64` Added):** Releases now ship pre-built `CGO_ENABLED=0` archives for **`windows/amd64`, `windows/arm64`, `darwin/arm64`, `darwin/amd64`, `linux/amd64`, and `linux/arm64`**, plus `install.ps1` automatic Windows ARM64/AMD64 detection.
- **Canonical Embedded & Packaged Antigravity Plugin:** Added portable [`plugins/antigravity/`](plugins/antigravity/) (manifest, `skills/harness2`, `skills/harness2-evolve`, `rules/AGENTS.md`, `README.md`, `assets/logo.jpg`) — embedded directly into the binary so `harness2 install antigravity` installs the full bundle offline, and published standalone as `harness2_antigravity_plugin_v2.3.0.zip` (`plugin.json` at zip root, audited with `--strict` and `agy plugin validate --strict`).
- **Direct `go install` from Source (`/v2` SIV):** Switched `go.mod` to `module github.com/HongSon04/HarnessGo/v2` so Go 1.24+ users can install directly with:
  ```bash
  go install github.com/HongSon04/HarnessGo/v2/cmd/harness2@latest
  ```
- **Test-Gated Release & Green 3-OS CI:** `release.yml` now runs a `vet` + `test` + `-race` gate before building and packaging; `ci.yml` runs native tests on **`ubuntu-latest` (`-race`)**, **`windows-latest`**, and **`macos-15-intel` (`-race`)** (avoiding GitHub's congested ARM64 macOS queue), plus a mandatory **6-target `CGO_ENABLED=0` cross-compile check** and an optional manual `workflow_dispatch` job for native `macos-latest` (ARM64).

---

## Highlights from `v2.2.0`

### Full CRUD, Upgrade, Auto-Link & Code Drift in `/ui/`

The embedded Web Dashboard (`harness2 mcp --http 127.0.0.1:8787`, zero CDN, zero `innerHTML`/`localStorage`/`eval`) now exposes **16 guarded `/api/*` routes** — adding **7 new endpoints** behind `Host` / single-value loopback `Origin` / constant-time Bearer auth (`--read-only` → `403`, JSON `415`, 1 MiB body cap → `413`, SSE `notifications/resources/list_changed` broadcast on mutations):

- **`POST /api/record/save`** — create, upsert, or supersede records with `files`, `symbols`, `supersedes`, and `auto_link`; returns `{record, upserted, similar_hints, conflicts}` (`400` on validation or secret errors without echoing secrets).
- **`POST /api/record/delete`** — deletes by `{domain, id}` (`400` if blank, `404` if missing, `200 {deleted: true, domain, id}`).
- **`GET /api/upgrade` & `POST /api/upgrade/apply`** — non-destructive legacy store upgrade dry-run/apply (`include_consolidate`, `min_similarity` `0.05..1.0`, `domain`, `project`).
- **`GET /api/autolink` & `POST /api/autolink/apply`** — related-link preview/apply (`min_similarity` `0.05..1.0`, `max_links_per_record` `1..20`, `same_domain_only`, `domain`, `project`).
- **`GET /api/drift`** — code drift check strictly scoped to server workspace/`cwd` (ignores caller `repo` query param).

**UI enhancements (still zero `innerHTML`/`localStorage`/`eval`):**

- **`+ New Lesson` modal** (`role="dialog"`, `Esc` closes; disabled in `--read-only`) with `domain`/`project`/`cue`/`lesson`/`evidence`/`edits`/`confidence`, comma-separated `tags`/`files`/`symbols`/`links`/`supersedes`, `auto_link` toggle, and clickable `similar_hints`/`conflicts` feedback.
- **Detail Drawer** — shows `files`/`symbols` code-anchor chips alongside `valid_from`/`valid_to`, plus `Edit`, `Supersede` (prefills `supersedes`), and 2-step inline `Delete` (`Confirm Delete` / `Cancel`), all disabled in `--read-only`.
- **Consolidate tab** — keeps Store Consolidation and adds **Legacy Store Upgrade & Auto-Link** (dry-run preview, proposed edges table, inline-confirmed Apply buttons) plus **Code Drift Detector** (`anchored_records`, `drifted_count`, `missing_file`/`missing_symbol` list).

### CI `-race` Hardening

- **`MCPClient.Close()` / `cmd.Wait()` race fix (`internal/plugin/plugin.go`):** added `reaped atomic.Bool` and deferred reaping to a background goroutine when `CloseReaderTimeout` expires before `readLoop` finishes, keeping `os/exec.Cmd.StdoutPipe` contract-safe.
- **Plugin test synchronization (`internal/plugin/plugin_test.go`):** guarded `l.client` reads under `startMu` and replaced unsynchronized `cmd.ProcessState` polling with `reaped.Load()`.
- **Thread-safe MCP logging (`cmd/harness2/mcp.go`):** wrapped MCP `errOut` with a mutex-protected `syncWriter` so concurrent tool goroutines never race on stderr/test buffers.

---

## Highlights from `v2.1.0`

### Backward Compatibility & One-Command Legacy Store Upgrade (`v0.1.0`–`v2.0.0`)

All older `records.json` files from `v0.1.0`–`v2.0.0` **load seamlessly with zero migration** because new fields (`files`, `symbols`, `valid_from`, `valid_to`, `status`, `supersedes`, `superseded_by`) are `omitempty`. When you want to enrich an existing store:

```bash
./harness2 exp upgrade --dry-run    # preview changes (safe default; no writes)
./harness2 exp upgrade --apply      # non-destructively backfill, anchor & link
```

- **`harness2 exp upgrade [--dry-run|--apply] [--consolidate] [--min-similarity F] [--domain D] [--project P]`** — strips UTF-8 BOMs, backfills `valid_from = created_at`, extracts and validates `files`/`symbols` anchors, runs `auto-link` (`default min_similarity = 0.14`), rewrites clean `EXPERIENCE.md`/`INDEX.md`, and optionally runs `consolidate`. Strictly idempotent with zero record loss.
- **Verified on a temp copy of a real 96-record / 29-domain store:** `0` → `32` real cross-linked edges, `96/96` `valid_from` & anchors backfilled, `0` records lost, and the 2nd run reports `0` changes.

### Code-Anchored Recall & Drift Detector

HarnessGo stays pure stdlib (`CGO_ENABLED=0`, 0 external deps) with a lightweight **Experience/Memory Graph** instead of duplicating heavy CGO AST parsing: AST servers like `codebase-memory-mcp` handle call graphs and code navigation, while HarnessGo tracks verified engineering lessons—linking both cleanly via `files` and `symbols`.

- **`harness2 exp for-files [--files f1,f2] [--symbols s1,s2] [--domain D] [--project P] [--limit N] [--budget-chars N] [--spread-hops -1..2] [--compact] [--include-superseded] [file1 file2...]`** — recalls lessons anchored to relative source files and symbols (with 1-hop spreading activation). `harness2 hooks run` also runs file-anchored recall on `PreToolUse` (`Edit`/`Write`/`Read`).
- **`harness2 exp drift [--repo DIR] [--domain D] [--project P]`** — symlink-safe detector reporting active records whose anchored `files` or `symbols` are missing (`missing_file` / `missing_symbol`).
- **`harness2 doctor` (now 6 checks):** adds a read-only `code_drift` check (skipped when no `.git` repository is detected) alongside `binary`, `experience_store`, `ide_configs`, `plugins`, and `embeddings`.

### 3 New MCP Tools (Total: 27 Built-in)

- **`harness2_exp_for_files`** (read-only) — `files`, `symbols`, `domain`, `project`, `limit`, `budget_chars`, `spread_hops`, `compact`.
- **`harness2_exp_auto_link`** — `apply` (default `false` = dry-run), `min_similarity` (default `0.14`, range `0.05..1.0`), `max_links_per_record` (default `4`, range `1..20`), `same_domain_only`, `domain`, `project`.
- **`harness2_exp_upgrade`** — `apply` (default `false` = dry-run), `include_consolidate`, `min_similarity` (`0.05..1.0`), `domain`, `project`.
- **`harness2_exp_add`** now accepts optional `files` and `symbols` string arrays.

### Native TLS & Background Daemon

- **Native TLS (TLS 1.2+):** `harness2 mcp --http ADDR --tls-cert FILE --tls-key FILE` validates both files together, serves HTTPS directly, and suppresses the cleartext remote-bind warning when enabled.
- **Background Daemon (18th CLI subcommand):** `harness2 daemon <start|stop|status> [--http ADDR] [--auth-token TOK] [--allow-remote] [--tls-cert F --tls-key F] [--profile NAME] [--read-only] [--json]` (default `--http 127.0.0.1:8787`). Writes `daemon.json` and `daemon.log` with `0o600` permissions; passes the auth token strictly via `HARNESS2_MCP_TOKEN` env var (never persisted to disk or child argv).

### Test Coverage & Bug Fixes (`v2.1.0`)

Fixed `DeliverableImages` dropping `[]string` from `rawExtract` and the `renderDir` temp leak in `launchOpencode` (`jobbench`), `splitFields` preserving spaces in domain names, and `parseCellArgsChecked` deduplicating `--modes` (`cmd/harness2`).

| Package | Before | `v2.1.0` |
|---|---:|---:|
| `internal/benchmarks/lab` | `40.4%` | **`92.6%`** |
| `internal/benchmarks/jobbench` | `32.6%` | **`89.4%`** |
| `internal/exp` | — | **`80.6%`** |
| `cmd/harness2` | `53.7%` | **`69.7%`** |

---

## Foundation from `v2.0.0`

### Embedded Web Dashboard & Real-Time SSE Watcher

Served directly by `harness2 mcp --http 127.0.0.1:8787` with **zero CDN assets** (`//go:embed ui/*`, pure stdlib, Light/Dark theme):

- **`GET /ui/`** (`/` and `/ui` redirect `302` to `/ui/`): strict CSP (`default-src 'self'`, `frame-ancestors 'none'`), `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`, 100% XSS-safe DOM/SVG APIs (zero `innerHTML`/`localStorage`), and a Bearer token modal stored in `sessionStorage` only.
- **5 Workbench Tabs:**
  1. **Search & Score Inspector** — visual `BM25F` / `Trigram` / `Spread` / `Vector` / `RRF` breakdown plus slide-over detail & feedback drawer (`/` shortcut).
  2. **Memory Graph** — interactive SVG with pan, zoom, and filters (solid `link`, dashed `supersedes`, capped at 500 nodes).
  3. **Consolidate** — hygiene dry-run & inline-confirm apply (never hard-deletes; disabled in `--read-only`).
  4. **IDE Audit** — 5-IDE always-on token gauge & filterable findings scoped to the server workspace root.
  5. **Plugins** — runtime supervision health & redacted `config` values.
- **9 Base JSON API Routes (expanded to 16 in `v2.2.0`):** `/api/overview`, `/api/search`, `/api/record`, `/api/graph`, `/api/consolidate`, `/api/consolidate/apply`, `/api/feedback`, `/api/audit`, `/api/plugins`.
- **Real-Time SSE Watcher (`mcp_watcher.go`):** polls the experience store fingerprint (default `1s`) and broadcasts `notifications/resources/list_changed` to open SSE sessions when external edits occur.

### Experience Power Tools

- **`harness2 exp graph [--format json|mermaid|dot] [--domain D] [--project P] [--include-superseded] [--max-nodes N]`** (`1..1000`, default `200`) — deterministic export of `link` and `supersedes` relationships as JSON, Mermaid flowchart, or Graphviz DOT.
- **`harness2 exp sync --remote PATH [--direction both|pull|push] [--dry-run|--apply]`** — idempotent CRDT/union merge across store directories (newest `UpdatedAt`, earliest `CreatedAt`/`ValidFrom`, max counters, secret rejection; defaults to `--dry-run`).
- **`harness2 exp distill-git [--rev HEAD] [--repo DIR] [--domain D] [--project P] [--save]`** — safe rev validation, secret scrubbing, and heuristic `cue`/`lesson`/`evidence`/`tags` drafting from a single git commit.
- **`harness2 exp auto-link [--dry-run|--apply] [--min-similarity F] [--max-links N] [--same-domain-only] [--domain D] [--project P]`** — proposes or adds bidirectional related links (`default min_similarity = 0.14`, `max_links = 4`).

### Live Active Reflexion Hooks (`harness2 hooks <init|run>`)

- Fixed tool names (`harness2_exp_search` / `harness2_exp_add`) across all 3 IDE templates (`antigravity`, `claude-code`, `cursor`), wired to `harness2 hooks run`.
- **`harness2 hooks run [--ide antigravity|claude-code|cursor|generic] --event NAME [--budget-chars N] [--domain D] [--project P]`** — reads stdin JSON (256 KiB cap, **always exits `0`** so tool execution is never blocked), injects file-anchored lessons on `PreToolUse` (`Edit`/`Write`/`Read`), and injects matching verified lessons on failures (`hookSpecificOutput.additionalContext` for Claude Code; compact JSON for Cursor and Antigravity).

### Upgraded Installer & Unified Doctor

- **`harness2 install [target] [--list] [--dry-run] [--uninstall] [--profile NAME] [--scope user|project] [--http URL] [--token-env VARNAME] [--with-hooks]`** — supports Streamable HTTP entries (loopback `http://` or `https://`), emits `Authorization: Bearer ${VARNAME}` headers without hardcoding tokens, and optionally invokes `hooks init`.
- **`harness2 doctor [--fix] [--json] [--profile NAME]`** — runs 6 checks: binary metadata, experience store health (stale `.store.lock` reclaim, UTF-8 BOM strip, consolidation hygiene), all **9 IDE configs**, non-spawning plugin doctor, optional embedding endpoint (without leaking API keys), and read-only `code_drift`.

### Earlier Bug Fixes & Coverage (`v2.0.0`)

Fixed **19 real bugs**, including the `selection.distil` leak-tripwire JSON-escaping bypass, `install/extras.go` `hfAllowed` path traversal, `workbuddy` tar slip & empty `RunIDs` panic, `schedule` `[]string` error drop & lock spin, `judge` `NaN`/`Inf` & atomic write, `context` unclosed `[`, and `recursion` untyped-nil ledger.

| Package | Before | `v2.0.0` |
|---|---:|---:|
| `schedule` | `3.4%` | **`86.7%`** |
| `selection` | `21.2%` | **`88.5%`** |
| `judge` | `15.1%` | **`92.3%`** |
| `report` | `40.3%` | **`100.0%`** |
| `workbuddy` | `16.4%` | **`61.7%`** |
| `install` | `0.0%` | **`53.0%`** |

### Baseline: Cognitive Retrieval v2 (`v1.0.0`)

Conservative English suffix stemmer + 26 bidirectional engineering synonym clusters (`exact=1.0`, `stem=0.70`, `synonym=0.55`), BM25F, packed character trigrams, Vietnamese `Đ/đ` folding, CJK unigrams/bigrams, ACT-R decay, A-MEM causal graph spreading activation (1-hop `0.35`, 2-hop `0.12`, outgoing `1.0x` / incoming `0.7x`, capped `< 0.85 * seedScore`), bi-temporal conflict detection, context-budget packing, non-destructive `consolidate`, and opt-in zero-dep 3-Way RRF dense vectors (`HARNESS2_EMBED_URL`, `HARNESS2_EMBED_MODEL`, `HARNESS2_EMBED_API_KEY`, `HARNESS2_EMBED_ALLOW_PRIVATE=1`) with SSRF guard and `int8` `.vectors.json` cache (`0o600`).

#### Retrieval Quality (`TestRetrievalEval`, 29 positive / 4 negative queries)

| Metric | `v0.4.0` | `v1.0.0` | Delta |
|---|---:|---:|---:|
| `NDCG@5` | `0.8115` | **`0.9873`** | `+0.1758` |
| `MRR` | `0.8276` | **`0.9828`** | `+0.1552` |
| `Recall@5` | `0.7874` | **`1.0000`** | `+0.2126` |
| `FalsePositiveRate` | `0.5000` | **`0.0000`** | `-0.5000` |
| `synonym` (`n=6`) `NDCG@5` / `Recall@5` | `0.1667` / `0.1667` | **`0.9385` / `1.0000`** | `+0.7718` / `+0.8333` |
| `graph` (`n=2`) `NDCG@5` / `Recall@5` | `0.7662` / `0.4167` | **`1.0000` / `1.0000`** | `+0.2338` / `+0.5833` |

*(Covers EN, VI diacritics & folded, CJK, code IDs, typos, morphology, synonyms, and 1-hop/2-hop causal links.)*

#### Latency & Memory (`windows/amd64`, i5-14600KF)

| Corpus Size | `v0.4.0` | `v1.0.0+` | Gain |
|---|---|---|---|
| `100` records | `373.8 µs` / `23.3 KB` / `103 allocs` | **`187.7 µs` / `9.2 KB` / `69 allocs`** | **2.0x faster, 2.5x less B** |
| `1,000` records | `3.45 ms` / `162.6 KB` / `142 allocs` | **`1.43 ms` / `12.8 KB` / `89 allocs`** | **2.4x faster, 12.7x less B** |
| `10,000` records (selective, `TTL=0`) | — | **`168.8 µs/op` / `6.8 KB` / `54 allocs`** | — |

---

## Why Go (and Not Rust)?

For a lightweight stdio/HTTP MCP server, embedded workbench, and plugin host, fast iteration and trivial cross-compilation matter more than squeezing out the last microsecond of CPU time. Building this in Rust would mean long `cargo build` cycles and a bloated `target/` directory for a tool whose bottleneck is I/O and LLM latency anyway.

**Go** compiles the entire zero-dependency binary (`go 1.24`, pure stdlib, `CGO_ENABLED=0`) in **~1 second**, cross-compiles cleanly to Windows, macOS, and Ubuntu, and keeps the codebase small enough to read in one sitting.

<p align="center">
  <img src="assets/platforms-go.jpg" alt="HarnessGo runs natively on Windows, macOS, and Ubuntu" width="100%">
</p>

## Supported Platforms

| OS | Architectures | Installer | CI Status |
|---|---|---|---|
| **Windows** | `amd64`, `arm64` | `install.ps1` / `harness2.exe` | Tested on `windows-latest` + `arm64` cross-build |
| **macOS** | `arm64`, `amd64` | `install.sh` | Tested on `macos-15-intel` (`-race`) + `arm64` cross-build |
| **Ubuntu / Linux** | `amd64`, `arm64` | `install.sh` | Tested on `ubuntu-latest` (`-race`) + `arm64` cross-build |

---

## Quick Start

### One-Line Install (No Go Required)

```bash
# macOS / Linux
curl -fsSL https://raw.githubusercontent.com/HongSon04/HarnessGo/main/install.sh | bash
```

```powershell
# Windows PowerShell
irm https://raw.githubusercontent.com/HongSon04/HarnessGo/main/install.ps1 | iex
```

Both scripts download the latest pre-built release and automatically run `harness2 install` to wire MCP into every detected IDE.

### Build from Source

Requires **Go 1.24+** (pure stdlib, `CGO_ENABLED=0`, zero external dependencies).

```bash
# Install directly from GitHub (Go 1.24+, SIV /v2)
go install github.com/HongSon04/HarnessGo/v2/cmd/harness2@latest

# Or clone & build all native binaries (~1s)
go build -o harness2 ./cmd/harness2
go build -o harness2-jb-runner ./cmd/harness2-jb-runner
go build -o examples/plugins/wordcount/wordcount ./examples/plugins/wordcount

# Verify
go vet ./...
go test -count=1 ./...
./harness2 version
./harness2 doctor
./harness2 plugin list
```

*(On Windows PowerShell, append `.exe` to the output paths.)*

Run the deterministic local demo (needs Python 3 on `PATH` for the embedded ledger script; no API keys required):

```bash
./harness2 demo --output runs/demo --k 2 --mode both
```

---

## Connect Any IDE or AI Client (One Command)

Auto-detect and wire `harness2 mcp` into **9 supported IDEs & AI clients** (**Antigravity / `agy`, Cursor, Windsurf, VS Code, Cline, Roo Code, Claude Desktop, Claude Code, Perch**) without overwriting existing MCP servers:

```bash
./harness2 install                                        # auto-detect & configure all installed IDEs
./harness2 install --list                                 # inspect detected IDEs and config paths
./harness2 install --dry-run                              # preview changes first
./harness2 install --with-hooks                           # also write live reflexion hooks & rules
./harness2 install --http http://127.0.0.1:8787 \
  --token-env HARNESS2_MCP_TOKEN                          # wire shared HTTP server with Bearer env var
./harness2 install --uninstall                            # remove harness2 cleanly without touching others
./harness2 install vscode                                 # or target one explicitly
./harness2 doctor --fix                                   # verify store, IDE configs, plugins & embeddings
```

*(On Windows PowerShell: `.\harness2.exe install`. Just restart your IDE afterwards!)*

### Streamable HTTP Mode + Web Dashboard

```bash
# Loopback only (recommended for local multi-client sharing + Web Dashboard at /ui/)
./harness2 mcp --http 127.0.0.1:8787

# Remote bind requires --allow-remote AND a token (pass --tls-cert/--tls-key or place behind a TLS proxy)
HARNESS2_MCP_TOKEN="replace-with-strong-token" \
  ./harness2 mcp --http 0.0.0.0:8787 --allow-remote \
  --tls-cert /path/to/cert.pem --tls-key /path/to/key.pem

# Or manage it as a background daemon (token passed strictly via HARNESS2_MCP_TOKEN env var)
./harness2 daemon start --http 127.0.0.1:8787
./harness2 daemon status --json
./harness2 daemon stop
```

Exposes `/ui/` (5-tab full-CRUD Web Dashboard), `/api/*` (16 JSON routes), `/mcp` (`POST` / `GET` SSE / `DELETE`), and `/healthz` with CSRF (`Host`/`Origin`/`Content-Type`), constant-time Bearer auth, `MCP-Protocol-Version` checks, `Mcp-Session-Id` lifecycle (256 sessions, 30m idle TTL), real-time SSE store watcher, and body caps (4 MiB `/mcp`, 1 MiB `/api/*`).

<details>
<summary>Manual JSON / CLI setup</summary>

`harness2 mcp` speaks **newline-delimited JSON-RPC 2.0** over stdio (and Streamable HTTP with `--http`), negotiating `protocolVersion` `2025-11-25`, `2025-06-18`, `2025-03-26`, or `2024-11-05`. Set `HARNESS2_HOME` so your plugins and Experience Library resolve consistently regardless of working directory.

```json
{
  "mcpServers": {
    "harness2": {
      "command": "/path/to/harness2",
      "args": ["mcp"],
      "env": {
        "HARNESS2_HOME": "/path/to/harness2/.harness2"
      }
    }
  }
}
```

```bash
claude mcp add harness2 -e HARNESS2_HOME=/path/to/harness2/.harness2 -- /path/to/harness2 mcp
```

Full setup snippets for **Antigravity (`agy`), Cursor, Windsurf, VS Code (Copilot / Cline / Roo Code), Claude Code, Claude Desktop, Perch, and DeepSeek Harness** are in [docs/MCP.md](docs/MCP.md).
</details>

---

## Built-in MCP Tools (27 + Dynamic Plugins)

Full MCP `2025-11-25` primitives: tool `annotations`, `outputSchema` + `structuredContent`, `completion/complete` (for prompt/resource `domain` & `project`), `logging/setLevel` + `notifications/message`, `notifications/progress`, `notifications/resources/list_changed` (also pushed by the SSE watcher), `notifications/tools/list_changed`, `--read-only`, and `--max-concurrency`.

- **Prompts:** `harness2_recall`, `harness2_distill`, `harness2_evolve`
- **Resources:** `harness2://experience/index`, `harness2://experience/stats`, `harness2://experience/{domain}`, `harness2://plugins`

| Category | Tools |
|---|---|
| **Experience Memory (15)** | `harness2_exp_search`, `harness2_exp_for_files`, `harness2_exp_get`, `harness2_exp_add`, `harness2_exp_list`, `harness2_exp_forget`, `harness2_exp_feedback`, `harness2_exp_merge`, `harness2_exp_consolidate`, `harness2_exp_auto_link`, `harness2_exp_upgrade`, `harness2_exp_graph`, `harness2_exp_distill_git`, `harness2_exp_capture_failure`, `harness2_exp_stats` |
| **Harness Auditor (1)** | `harness2_audit_harness` (`json` or `sarif` 2.1.0) |
| **Plugin Host (4 + dynamic)** | `harness2_plugin_list`, `harness2_plugin_call`, `harness2_plugin_doctor`, `harness2_plugin_reload`, plus dynamic `plugin__<name>__<tool>` |
| **Benchmarks & Demo (7)** | `harness2_demo`, `harness2_tasks`, `harness2_version`, `harness2_check`, `harness2_run`, `harness2_judge`, `harness2_report` |

---

## CLI Commands (18 Subcommands in One Binary)

| Command | Description |
|---|---|
| `harness2 mcp [--profile NAME] [--read-only] [--max-concurrency N] [--http ADDR] [--auth-token TOKEN] [--allow-remote] [--tls-cert FILE --tls-key FILE]` | Start stdio or Streamable HTTP/HTTPS MCP `2025-11-25` server (also serves `/ui/`, `/api/*`, and SSE watcher) |
| `harness2 daemon <start\|stop\|status> [--http ADDR] [--auth-token TOK] [--allow-remote] [--tls-cert F --tls-key F] [--profile NAME] [--read-only] [--json]` | Manage background Streamable HTTP/HTTPS MCP daemon (`daemon.json` `0o600`; token via `HARNESS2_MCP_TOKEN` only) |
| `harness2 install [target] [--list] [--dry-run] [--uninstall] [--profile NAME] [--scope user\|project] [--http URL] [--token-env VARNAME] [--with-hooks]` | Auto-detect and wire `harness2 mcp` (stdio or HTTP) & optional hooks into 9 IDEs & AI clients |
| `harness2 doctor [--fix] [--json] [--profile NAME]` | 6 checks: binary, experience store (+ lock reclaim, BOM strip, hygiene), 9 IDE configs, plugins, embeddings & read-only `code_drift` |
| `harness2 exp <search\|add\|get\|list\|forget\|feedback\|merge\|consolidate\|graph\|sync\|distill-git\|for-files\|drift\|auto-link\|upgrade\|stats\|export\|import>` | Cognitive Retrieval v2 library, code-anchored recall, drift detection, `auto-link`, 1-command `upgrade`, graph export, `sync` & `distill-git` |
| `harness2 audit [path] [--ide LIST] [--strict] [--fix] [--format json\|text\|sarif]` | Multi-IDE harness auditor (Antigravity, Cursor, Claude Code, Windsurf, Copilot) + SARIF 2.1.0 |
| `harness2 hooks <init\|run> ...` | Generate static reflexion templates (`init <antigravity\|claude-code\|cursor> [--output DIR] [--dry-run] [--force]`) or run live stdin hook handler (`run [--ide ...] --event NAME [--budget-chars N] [--domain D] [--project P]`) |
| `harness2 plugin [--profile NAME] <list\|info\|add\|remove\|doctor\|health\|profile\|call [--timeout DUR]>` | Manage supervised builtin & external MCP stdio plugins, profiles, and bundles |
| `harness2 demo [--output DIR] [--k N] [--mode both\|parallel\|sequential] [--profile NAME]` | Deterministic local recursion demo |
| `harness2 setup <jb\|lab\|wb>` | Install benchmark repositories & overlays |
| `harness2 check --bench <b>` | Preflight readiness checks |
| `harness2 run --bench <b>` | Adaptation sweep (`--substrate oc\|cx`, `--k`, `--mode`, `--profile`) |
| `harness2 judge --bench <b>` | Score selected runs and cache `judged.json` |
| `harness2 report --bench <b>` | Render summary report tables |
| `harness2 split --bench <b>` | Stratified domain train/test split (never overwrites existing file) |
| `harness2 provenance` | Verify `third_party/` SHA256 checksums (`CRLF`-normalized) |
| `harness2 bridge` | OpenAI Responses bridge for Codex |
| `harness2 version` | Print build version and platform |

---

## Repository Layout

```text
cmd/
  harness2/            CLI, stdio/HTTPS MCP server, daemon, /ui/ dashboard (ui/*), SSE watcher, 6-check doctor, hooks init/run, installer, exp & audit
  harness2-jb-runner/  Native Go JobBench OpenCode launcher
  harness2-gif/        Pure Go typing GIF generator
internal/
  exp/                 Cognitive Retrieval v2, code anchors & drift, auto-link & legacy upgrade, graph export (json/mermaid/dot), CRDT sync, git distiller & vectors
  tree/                Multi-IDE harness auditor, token budgets, conflict checks & SARIF 2.1.0 formatter
  plugin/              Registry, lazy MCP client, crash supervisor, TTL cache, typed hooks, profiles/bundles
  recursion/           Parallel & sequential Propose–Probe–Compose engine
  schedule/            Domain/task scheduler, locking, resume fingerprinting
  selection/           Anonymized contrastive selection & CPython-matched MT19937 RNG
  proposer/            OpenCode & Claude CLI proposer runner
  substrate/           OpenCode & Codex executors
  benchmarks/          JobBench (jb), LAB (lab), WorkBuddy (wb), task discovery
  config/              Environment, .env loader, secret scrubbing
examples/plugins/      Minimal reference external MCP plugin (wordcount)
docs/                  English, Tiếng Việt (docs/vi/), 中文 (docs/zh-CN/) guides
.github/workflows/     Multi-OS CI & tag-based Release workflow
third_party/           Upstream overlays, patches & license files
```

---

## Documentation

| Language | Main | MCP (All IDEs) | Guide & Plugins |
|---|---|---|---|
| **Tiếng Việt** | [README.vi.md](README.vi.md) | [docs/vi/MCP.md](docs/vi/MCP.md) | [GUIDE](docs/vi/GUIDE.md) · [PLUGINS](docs/vi/PLUGINS.md) |
| **English** | [README.md](README.md) | [docs/MCP.md](docs/MCP.md) | [SETUP](docs/SETUP.md) · [PLUGINS](docs/PLUGINS.md) · [BENCHMARKS](docs/BENCHMARKS.md) · [EXPERIMENTS](docs/EXPERIMENTS.md) |
| **中文** | [README.zh-CN.md](README.zh-CN.md) | [docs/zh-CN/MCP.md](docs/zh-CN/MCP.md) | [GUIDE](docs/zh-CN/GUIDE.md) · [PLUGINS](docs/zh-CN/PLUGINS.md) |

---

## Upstream Source, Attribution & License

- **Original research & Python reference:** **Harness²: Recursive Agent Harnessing for an Open World** by **Google LLC** — [arXiv:2610.14224](https://arxiv.org/pdf/2610.14224) · [harness2.github.io](https://harness2.github.io).
- **This repository:** A standalone **native Go port** (`go.mod`, zero external deps) extended with a **universal stdio/HTTPS MCP server & background daemon**, **embedded `/ui/` Web Dashboard & SSE watcher**, **Cognitive Retrieval v2 Experience Library** (code-anchored recall, drift detection, auto-link, 1-command legacy upgrade, graph export, sync, git distillation), **live reflexion hooks**, **6-check `doctor`**, **multi-IDE SARIF Harness Auditor**, and **supervised external MCP micro-plugin host** (the legacy Python package has been removed).
- **Third-party notices:** Upstream runner overlays, patches, and licenses live under [`third_party/`](third_party/README.md) and [`third_party/licenses/`](third_party/licenses/) (Harvey Labs, JobBench Eval, OpenCode, WorkBuddy-Bench).
- **License:** Licensed under the **[Apache License, Version 2.0](LICENSE)**.

```bibtex
@article{harness2_2026,
  title   = {Harness$^2$: Recursive Agent Harnessing for an Open World},
  author  = {Google LLC},
  journal = {arXiv preprint arXiv:2610.14224},
  year    = {2026}
}
```

---

## Star History

<a href="https://star-history.com/#HongSon04/HarnessGo&Date">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/svg?repos=HongSon04/HarnessGo&type=Date&theme=dark" />
    <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/svg?repos=HongSon04/HarnessGo&type=Date" />
    <img alt="Star History Chart" src="https://api.star-history.com/svg?repos=HongSon04/HarnessGo&type=Date" />
  </picture>
</a>
