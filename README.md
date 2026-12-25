<p align="center">
  <a href="README.vi.md">Tiếng Việt</a> · <strong>English</strong> · <a href="README.zh-CN.md">中文</a>
</p>

<p align="center">
  <img src="assets/banner-go.jpg" alt="Harness² Native Go" width="100%">
</p>

<h1 align="center">HarnessGo <small>(Harness²)</small></h1>

<p align="center">
  <strong>Recursive Agent Harnessing · Universal MCP Server · Native Go (Zero External Dependencies)</strong><br>
  A native Go port of <a href="https://github.com/google-research/harness2">Google Research's Harness²</a> (<a href="https://arxiv.org/pdf/2610.14224">arXiv:2610.14224</a>), shipping as a single binary with cross-session experience memory, a harness auditor, and a dynamic MCP plugin host for <strong>9 IDEs &amp; AI clients</strong>.
</p>

<p align="center">
  <a href=".github/workflows/ci.yml"><img src="https://img.shields.io/badge/CI-GitHub%20Actions-2088FF?logo=githubactions&logoColor=white" alt="CI"></a>
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.24%2B%20stdlib-00ADD8?logo=go&logoColor=white" alt="Go"></a>
  <a href="docs/MCP.md"><img src="https://img.shields.io/badge/MCP-Any%20IDE%20%2F%20Client-10B981" alt="MCP"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-Apache%202.0-34A853" alt="License"></a>
</p>

---

## What It Is

A **harness** is everything around an AI model that makes it an effective agent: system prompts, rules, skills, memory, scripts, subagents, and plugins. **Harness²** optimizes that harness across two coupled loops while keeping model weights fixed:

1. **Task-level recursion (`Propose–Probe–Compose`)** — proposes targeted harness edits, probes them on the same task (`R = 4k` rollouts, `P = 3k` editor sessions), and composes the winner from execution contrasts without ground-truth rubrics.
2. **Harnessing-level recursion (`Experience Library`)** — distills verified `cue` / `lesson` / `evidence` records into a per-domain library (`INDEX.md` + `EXPERIENCE.md`) recalled before future tasks.

<p align="center">
  <img src="assets/architecture-go.jpg" alt="Harness² Native Go Architecture — Universal MCP Server for Any IDE" width="100%">
</p>

> **Works everywhere MCP stdio is supported:** Antigravity (`agy`), Cursor, Windsurf, VS Code (Copilot / Cline / Roo Code), Claude Code, Claude Desktop, Perch, and DeepSeek Harness — **not tied to any single IDE**.

---

## Why Go (and Not Rust)?

For a lightweight stdio MCP server and plugin host, fast iteration and trivial cross-compilation matter more than squeezing out the last microsecond of CPU time. Building this in Rust would mean long `cargo build` cycles and a bloated `target/` directory for a tool whose bottleneck is I/O and LLM latency anyway.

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

<details>
<summary>Manual JSON / CLI setup</summary>

`harness2 mcp` speaks **newline-delimited JSON-RPC 2.0** over stdio (`protocolVersion` negotiated: `2025-11-25`, `2025-06-18`, `2025-03-26`, `2024-11-05`) with `annotations`, `structuredContent`, `prompts/*`, `resources/*`, and `notifications/tools/list_changed`. Set `HARNESS2_HOME` so your plugins and Experience Library resolve consistently regardless of working directory.

### Standard JSON (`Cursor`, `Windsurf`, `VS Code`, `Claude Desktop`, `Antigravity`)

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

### Claude Code CLI

```bash
claude mcp add harness2 -e HARNESS2_HOME=/path/to/harness2/.harness2 -- /path/to/harness2 mcp
```

Full setup snippets for **Antigravity (`agy`), Cursor, Windsurf, VS Code (Copilot / Cline / Roo Code), Claude Code, Claude Desktop, Perch, and DeepSeek Harness** are in [docs/MCP.md](docs/MCP.md).
</details>

---

## Built-in MCP Tools (20 + Dynamic Plugins)

- **Hybrid Cognitive Memory:** **BM25F + packed character-trigram RRF + ACT-R decay** ranking with code-identifier splitting, Vietnamese `Đ/đ` folding, CJK unigrams/bigrams, near-duplicate hints, and an mtime-invalidated domain cache.
- **MCP `2025-11-25` Native:** Tool `annotations`, `structuredContent` output (negotiated for `2025-06-18`+), MCP **Prompts** (`harness2_recall`, `harness2_distill`, `harness2_evolve`), MCP **Resources** (`harness2://experience/index`, `harness2://experience/stats`, `harness2://experience/{domain}`, `harness2://plugins`), and `notifications/tools/list_changed` on hot-reload.

| Category | Tools |
|---|---|
| **Experience Memory** | `harness2_exp_search`, `harness2_exp_get`, `harness2_exp_add`, `harness2_exp_list`, `harness2_exp_forget`, `harness2_exp_feedback`, `harness2_exp_merge`, `harness2_exp_stats` |
| **Harness Auditor** | `harness2_audit_harness` |
| **Plugin Host** | `harness2_plugin_list`, `harness2_plugin_call`, `harness2_plugin_doctor`, `harness2_plugin_reload`, plus dynamic `plugin__<name>__<tool>` |
| **Benchmarks & Demo** | `harness2_demo`, `harness2_tasks`, `harness2_version`, `harness2_check`, `harness2_run`, `harness2_judge`, `harness2_report` |

---

## CLI Commands (14 Subcommands in One Binary)

| Command | Description |
|---|---|
| `harness2 mcp [--profile NAME]` | Start stdio MCP `2025-11-25` server & dynamic plugin host |
| `harness2 exp <search\|add\|get\|list\|forget\|feedback\|merge\|stats\|export\|import>` | Experience Library: hybrid BM25F + trigram RRF + ACT-R search (`--project`, `--compact`, `--details`), feedback, merge, JSON/JSONL import/export, secret guard |
| `harness2 audit [path]` | Audit an IDE plugin, `.agents/` folder, rules, skills, and MCP config |
| `harness2 plugin <list\|info\|add\|remove\|doctor\|profile\|call>` | Manage builtin & external MCP stdio plugins, profiles, bundles |
| `harness2 demo [--output] [--k] [--mode]` | Deterministic local recursion demo |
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
  harness2/            Unified CLI, MCP server, plugin host, exp & audit
  harness2-jb-runner/  Native Go JobBench OpenCode launcher
  harness2-gif/        Pure Go typing GIF generator
internal/
  exp/                 Experience Library store (weighted ranking, CJK/Unicode, secret guard)
  tree/                Harness validator & multi-check IDE/plugin auditor
  plugin/              Plugin registry, lazy MCP client, lifecycle hooks, profiles/bundles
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
- **This repository:** A standalone **native Go port** (`go.mod`, zero external deps) extended with a **universal stdio MCP server**, **Experience Library store**, **Harness Auditor**, and **external MCP micro-plugin host** (the legacy Python package has been removed).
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
