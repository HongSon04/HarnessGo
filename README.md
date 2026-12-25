<p align="center">
  <a href="README.vi.md">Tiếng Việt</a> · <strong>English</strong> · <a href="README.zh-CN.md">中文</a>
</p>

<p align="center">
  <img src="assets/banner-go.jpg" alt="Harness² Native Go" width="100%">
</p>

<h1 align="center">HarnessGo <small>(Harness²)</small></h1>

<p align="center">
  <strong>Recursive Agent Harnessing · Universal MCP <code>2025-11-25</code> Server · Native Go (Zero External Dependencies)</strong><br>
  A native Go port of <a href="https://github.com/google-research/harness2">Google Research's Harness²</a> (<a href="https://arxiv.org/pdf/2610.14224">arXiv:2610.14224</a>), shipping as a single ~14.5–15.5 MB binary with Cognitive Retrieval v2 memory, a multi-IDE SARIF harness auditor, safe reflexion hooks, and a supervised MCP plugin host for <strong>9 IDEs &amp; AI clients</strong>.
</p>

<p align="center">
  <a href=".github/workflows/ci.yml"><img src="https://img.shields.io/badge/CI-GitHub%20Actions-2088FF?logo=githubactions&logoColor=white" alt="CI"></a>
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.24%2B%20stdlib-00ADD8?logo=go&logoColor=white" alt="Go"></a>
  <a href="docs/MCP.md"><img src="https://img.shields.io/badge/MCP-2025--11--25%20%2F%20HTTP-10B981" alt="MCP"></a>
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

## What's New in `v1.0.0`

### Cognitive Retrieval Engine v2 (`internal/exp/`)

- **Conservative English suffix stemmer + 26 bidirectional engineering synonym clusters** (`exact=1.0`, `stem=0.70`, `synonym=0.55`) alongside BM25F, packed character trigrams, Vietnamese `Đ/đ` folding, CJK unigrams/bigrams, and ACT-R decay.
- **A-MEM causal graph spreading activation** (1-hop `0.35`, 2-hop `0.12`, outgoing `1.0x` / incoming `0.7x`, capped below `0.85 * seedScore`) with optional `--auto-link`.
- **Bi-temporal memory & conflict detection** (`status`: `active|superseded|archived`, `valid_from`, `valid_to`, `supersedes`, `superseded_by`, `conflicts`, `--include-superseded`, `--as-of`).
- **Context-budget-aware packing** (`--budget-chars`, `--max-tokens`), **memory consolidation** (`harness2 exp consolidate [--dry-run|--apply]` using 64-bit SimHash + Jaccard; never hard-deletes), and **opt-in zero-dep 3-Way RRF dense vectors** (`HARNESS2_EMBED_URL`, `HARNESS2_EMBED_MODEL`, optional `HARNESS2_EMBED_API_KEY`, `HARNESS2_EMBED_ALLOW_PRIVATE=1`) with an SSRF-guarded `net/http` client, quantized `int8` `.vectors.json` cache (`0o600`), and silent 2-Way RRF fallback offline.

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

| Corpus Size | `v0.4.0` | `v1.0.0` | Gain |
|---|---|---|---|
| `100` records | `373.8 µs` / `23.3 KB` / `103 allocs` | **`187.7 µs` / `9.2 KB` / `69 allocs`** | **2.0x faster, 2.5x less B** |
| `1,000` records | `3.45 ms` / `162.6 KB` / `142 allocs` | **`1.43 ms` / `12.8 KB` / `89 allocs`** | **2.4x faster, 12.7x less B** |
| `10,000` records (selective, `TTL=0`) | — | **`374.0 µs` / `6.97 KB` / `54 allocs`** | — |

### Multi-IDE Auditor, SARIF 2.1.0, Reflexion Hooks & Hardening

- **Universal Harness Auditor:** `harness2 audit [path] [--ide auto|all|antigravity|cursor|claude-code|windsurf|copilot] [--strict] [--fix] [--format json|text|sarif]` checks all 5 IDEs, cumulative always-on token budgets (`H2-BUDGET-001`), duplicate paragraphs (`H2-DUP-001`), contradicting directives (`H2-CONFLICT-001`), suspicious hook commands, cleartext non-loopback `http://` MCP URLs, BOMs, secrets (incl. AWS STS, JWT, URL userinfo), and FIFO/symlink guards — with GitHub Code Scanning **SARIF 2.1.0** output.
- **Safe Reflexion Hooks:** `harness2 hooks init <antigravity|claude-code|cursor> [--output DIR] [--dry-run] [--force]` writes static, BOM-free, injection-safe hook and rule templates.
- **Resilient Plugin Supervisor:** crash auto-restart with exponential backoff & stability window, TTL `tools/list` caching, per-call `--timeout` / `timeout_ms`, `plugin health`, typed 6-event hook payloads, scrubbed secrets, strict env key validation, and redacted `Manifest.Config` over MCP. See [docs/PLUGINS.md](docs/PLUGINS.md).
- **Security Audit & Test Coverage:** Red-team audited (**0 CRITICAL**; all 4 HIGH, 14 MEDIUM, and targeted LOW findings fixed with regression tests). Core package coverage: `context` `92.5%`, `demo` `94.9%`, `recursion` `98.2%`, `proposer` `94.2%`, `preflight` `97.1%`.

---

## Why Go (and Not Rust)?

For a lightweight stdio/HTTP MCP server and plugin host, fast iteration and trivial cross-compilation matter more than squeezing out the last microsecond of CPU time. Building this in Rust would mean long `cargo build` cycles and a bloated `target/` directory for a tool whose bottleneck is I/O and LLM latency anyway.

**Go** compiles the entire zero-dependency binary in **under 2 seconds**, cross-compiles cleanly to Windows, macOS, and Ubuntu, and keeps the codebase small enough to read in one sitting.

<p align="center">
  <img src="assets/platforms-go.jpg" alt="HarnessGo runs natively on Windows, macOS, and Ubuntu" width="100%">
</p>

## Supported Platforms

| OS | Architectures | Installer | CI Status |
|---|---|---|---|
| **Windows** | `amd64` | `install.ps1` / `harness2.exe` | Tested on `windows-latest` |
| **macOS** | `arm64`, `amd64` | `install.sh` | Tested on `macos-latest` (`-race`) |
| **Ubuntu / Linux** | `amd64`, `arm64` | `install.sh` | Tested on `ubuntu-latest` (`-race`) |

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
# Build native binaries
go build -o harness2 ./cmd/harness2
go build -o harness2-jb-runner ./cmd/harness2-jb-runner
go build -o examples/plugins/wordcount/wordcount ./examples/plugins/wordcount

# Verify
go vet ./...
go test -count=1 ./...
./harness2 version
./harness2 plugin list
```

*(On Windows PowerShell, append `.exe` to the output paths.)*

Run the deterministic local demo (needs Python 3 on `PATH` for the embedded ledger script; no API keys required):

```bash
./harness2 demo --output runs/demo --k 2 --mode both
```

---

## Connect Any IDE or AI Client (One Command)

Auto-detect and wire `harness2 mcp` into **9 supported IDEs & AI clients** (**Antigravity / `agy`, Cursor, Windsurf, VS Code, Cline, Roo Code, Claude Desktop, Claude Code, Perch**) without overwriting your existing MCP servers:

```bash
./harness2 install             # auto-detect & configure all installed IDEs
./harness2 install --list      # inspect detected IDEs and config paths
./harness2 install --dry-run   # preview changes first
./harness2 install --uninstall # remove harness2 cleanly without touching other servers
./harness2 install vscode      # or target one explicitly
```

*(On Windows PowerShell: `.\harness2.exe install`. Just restart your IDE afterwards!)*

### Streamable HTTP Mode (Optional)

```bash
# Loopback only (recommended for local multi-client sharing)
./harness2 mcp --http 127.0.0.1:8787

# Remote bind requires --allow-remote AND a token (place behind a TLS reverse proxy)
HARNESS2_MCP_TOKEN="replace-with-strong-token" \
  ./harness2 mcp --http 0.0.0.0:8787 --allow-remote
```

Exposes `/mcp` (`POST` / `GET` SSE / `DELETE`) and `/healthz` with CSRF (`Host`/`Origin`/`Content-Type`), constant-time Bearer auth, `MCP-Protocol-Version` checks, `Mcp-Session-Id` lifecycle (256 sessions, 30m idle TTL), and a 4 MiB body cap.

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

## Built-in MCP Tools (22 + Dynamic Plugins)

Full MCP `2025-11-25` primitives: tool `annotations`, `outputSchema` + `structuredContent`, `completion/complete` (for prompt/resource `domain` & `project`), `logging/setLevel` + `notifications/message`, `notifications/progress`, `notifications/resources/list_changed`, `notifications/tools/list_changed`, `--read-only`, and `--max-concurrency`.

- **Prompts:** `harness2_recall`, `harness2_distill`, `harness2_evolve`
- **Resources:** `harness2://experience/index`, `harness2://experience/stats`, `harness2://experience/{domain}`, `harness2://plugins`

| Category | Tools |
|---|---|
| **Experience Memory (10)** | `harness2_exp_search`, `harness2_exp_get`, `harness2_exp_add`, `harness2_exp_list`, `harness2_exp_forget`, `harness2_exp_feedback`, `harness2_exp_merge`, `harness2_exp_consolidate`, `harness2_exp_capture_failure`, `harness2_exp_stats` |
| **Harness Auditor (1)** | `harness2_audit_harness` (`json` or `sarif` 2.1.0) |
| **Plugin Host (4 + dynamic)** | `harness2_plugin_list`, `harness2_plugin_call`, `harness2_plugin_doctor`, `harness2_plugin_reload`, plus dynamic `plugin__<name>__<tool>` |
| **Benchmarks & Demo (7)** | `harness2_demo`, `harness2_tasks`, `harness2_version`, `harness2_check`, `harness2_run`, `harness2_judge`, `harness2_report` |

---

## CLI Commands (16 Subcommands in One Binary)

| Command | Description |
|---|---|
| `harness2 mcp [--profile NAME] [--read-only] [--max-concurrency N] [--http ADDR] [--auth-token TOKEN] [--allow-remote]` | Start stdio or Streamable HTTP MCP `2025-11-25` server & dynamic plugin host |
| `harness2 install [target] [--list] [--dry-run] [--uninstall] [--profile NAME] [--scope user\|project]` | Auto-detect and wire `harness2 mcp` into 9 IDEs & AI clients |
| `harness2 exp <search\|add\|get\|list\|forget\|feedback\|merge\|consolidate\|stats\|export\|import>` | Cognitive Retrieval v2 library (`--project`, `--compact`, `--details`, `--budget-chars`, `--max-tokens`, `--supersedes`, `--auto-link`, `--include-superseded`, `--as-of`, `--spread-hops`, `consolidate --dry-run\|--apply`) |
| `harness2 audit [path] [--ide LIST] [--strict] [--fix] [--format json\|text\|sarif]` | Multi-IDE harness auditor (Antigravity, Cursor, Claude Code, Windsurf, Copilot) + SARIF 2.1.0 |
| `harness2 hooks init <antigravity\|claude-code\|cursor> [--output DIR] [--dry-run] [--force]` | Generate static, BOM-free, injection-safe reflexion hooks & rules |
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
  harness2/            CLI, stdio & Streamable HTTP MCP server, hooks generator, installer, exp & audit
  harness2-jb-runner/  Native Go JobBench OpenCode launcher
  harness2-gif/        Pure Go typing GIF generator
internal/
  exp/                 Cognitive Retrieval v2 (BM25F, trigrams, stem/synonym, spreading activation, bi-temporal, consolidate, vector fusion)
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
- **This repository:** A standalone **native Go port** (`go.mod`, zero external deps) extended with a **universal stdio/HTTP MCP server**, **Cognitive Retrieval v2 Experience Library**, **multi-IDE SARIF Harness Auditor**, **safe reflexion hooks**, and **supervised external MCP micro-plugin host** (the legacy Python package has been removed).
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
