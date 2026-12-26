# Harness² (HarnessGo v2.3.0) for Antigravity

Portable Antigravity plugin backed by the native Go `harness2` MCP `2025-11-25` server (`harness2 mcp`).

## Included Skills

- **`/harness2`** — Cognitive Retrieval v2, Code-Anchored Recall & Drift, Auto-Link & Legacy Store Upgrade, embedded `/ui/` web dashboard (full record CRUD: `+ New Lesson`, Edit, Supersede, 2-step Delete; legacy store Upgrade & Auto-Link preview+apply; Code Drift detector) + SSE watcher, Native TLS & Background Daemon, live `hooks run`, 6-check `doctor`, Multi-IDE SARIF Auditor, Resilient Plugin Supervisor, CI `-race` hardening, and demos/benchmarks.
- **`/harness2-evolve`** — Run the 5-step **Harness² Contrastive Evolution Loop** (`ide="all"` audit, 6-check `doctor`, `exp drift`, & anchored recall -> diagnose -> contrastive propose -> probe & select -> `distill_git`, `upgrade`/`auto_link`/`consolidate`, & graph check).

## Capabilities (27 Built-in MCP Tools + Dynamic Plugins)

- **Cognitive Retrieval v2 Experience Library** (persistent under `HARNESS2_HOME`, default `~/.harness2` or `<repo>/.harness2`): hybrid BM25F + trigram RRF + ACT-R decay, stemming & synonyms, A-MEM spreading activation, code-anchored recall (`files`/`symbols`) & drift checks, auto-link, idempotent legacy store upgrade, bi-temporal `supersedes`/`as_of`, context-budget packing (`budget_chars`), graph export, git commit distillation, consolidation, failure capture, secret scrubbing, and BOM-free atomic writes.
  - Tools (15): `harness2_exp_search`, `harness2_exp_for_files`, `harness2_exp_get`, `harness2_exp_add`, `harness2_exp_capture_failure`, `harness2_exp_auto_link`, `harness2_exp_upgrade`, `harness2_exp_graph`, `harness2_exp_distill_git`, `harness2_exp_consolidate`, `harness2_exp_list`, `harness2_exp_feedback`, `harness2_exp_merge`, `harness2_exp_forget`, `harness2_exp_stats`
- **Multi-IDE SARIF Auditor**: checks Antigravity, Cursor, Claude Code, Windsurf, and Copilot harnesses for manifests, MCP configs, hooks, skills, cumulative budgets (`H2-BUDGET-001`), duplicates (`H2-DUP-001`), conflicts (`H2-CONFLICT-001`), BOMs, and secrets with JSON or SARIF 2.1.0 output.
  - Tool (1): `harness2_audit_harness`
- **Resilient Plugin Supervisor**: crash auto-restart with exponential backoff, TTL `tools/list` caching, call timeouts, env secret scrubbing, redacted `Config` over MCP, and CI `-race`-hardened subprocess/stderr handling.
  - Tools (4 + dynamic `plugin__<name>__<tool>`): `harness2_plugin_list`, `harness2_plugin_call`, `harness2_plugin_doctor`, `harness2_plugin_reload`
- **Web Dashboard `/ui/` Workbench**: full record CRUD (`+ New Lesson`, Edit, Supersede, 2-step Delete), legacy store Upgrade & Auto-Link preview+apply, and workspace-scoped Code Drift detector over guarded `/api/*` routes with SSE updates.
- **Benchmarks & Demo** (7): `harness2_demo`, `harness2_check`, `harness2_run`, `harness2_judge`, `harness2_report`, `harness2_tasks`, `harness2_version`

## Always-On Rule

`rules/AGENTS.md` stays concise and plain markdown (no frontmatter), reminding agents to use `compact: true` + `budget_chars`, call `harness2_exp_for_files` when editing files/symbols, capture repeated failures, write atomic lessons with `files`/`symbols`/`supersedes`/`auto_link`, inspect `conflicts`/`similar_hints`, use `harness2_exp_graph` and `harness2_exp_distill_git`, give feedback, and run `auto_link`/`upgrade`/`consolidate` safely (dry-run default).

## Install & Quick CLI Equivalents

Install directly from source (Go 1.24+) or run `harness2 install antigravity` to unpack this full bundle and wire your resolved binary path into `mcp_config.json`:

```bash
go install github.com/HongSon04/HarnessGo/v2/cmd/harness2@latest
harness2 install antigravity

harness2 mcp --http 127.0.0.1:8787 --auth-token <TOKEN> [--tls-cert CERT --tls-key KEY]
harness2 daemon start --http 127.0.0.1:8787 --auth-token <TOKEN> [--tls-cert CERT --tls-key KEY]
harness2 daemon status [--json]
harness2 doctor [--fix] [--json]   # 6 checks incl. code_drift
harness2 install [target] --http URL --token-env VAR --with-hooks
harness2 audit [path] --ide all --format sarif
harness2 hooks init antigravity
harness2 hooks run --ide antigravity --event <EVENT> [--budget-chars N]
harness2 exp for-files --files a.go,b.go --symbols Foo --compact
harness2 exp drift [--repo DIR]
harness2 exp auto-link --dry-run
harness2 exp upgrade --dry-run
harness2 exp graph --format mermaid
harness2 exp sync --remote <PATH> --dry-run
harness2 exp distill-git --rev HEAD
harness2 exp consolidate --dry-run
harness2 plugin health
harness2 plugin call --timeout 30s <plugin> <tool> '{"key":"value"}'
```
