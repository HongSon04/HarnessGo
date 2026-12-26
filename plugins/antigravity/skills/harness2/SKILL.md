---
name: harness2
description: Use HarnessGo (Harness²) v2.3.0 via MCP (2025-11-25, stdio or Streamable HTTP + TLS + /ui/ CRUD/upgrade/drift workbench) or CLI — 27 built-in tools across Cognitive Retrieval v2, Code-Anchored Recall & Drift, Auto-Link & Upgrade, Background Daemon, Live Hooks, Doctor, Multi-IDE SARIF Auditor, Resilient Plugin Supervisor, and CI -race hardening.
---

# HarnessGo (Harness²) v2.3.0

`harness2` serves MCP `2025-11-25` over stdio or Streamable HTTP (optional native TLS 1.2+, embedded `/ui/` workbench + SSE watcher) with state in `HARNESS2_HOME`, zero external Go dependencies, 6-arch releases (`linux|darwin|windows` × `amd64|arm64`), embedded Antigravity plugin bundle, CI `-race` hardening, `structuredContent`/`outputSchema`, `completion/complete`, `logging/setLevel`, `notifications/progress`, `notifications/resources/list_changed`, and `notifications/tools/list_changed`.

## 27 Built-in MCP Tools (+ Dynamic Plugins)

### Experience Library (15 tools)

Cognitive Retrieval v2 combines **6-field BM25F + trigram RRF + ACT-R decay + conservative stemming & synonym clusters + A-MEM spreading activation** (opt-in 3-way dense vector fusion via `HARNESS2_EMBED_URL`, offline-safe 2-way fallback), code-anchored recall, bi-temporal visibility, and secret scrubbing.

- **`harness2_exp_search`** — Search lessons (`query`, `domain`, `project`, `tag`, `min_confidence`, `limit`, `compact: true`, `budget_chars`, `max_tokens`, `spread_hops` `-1..2`, `as_of` RFC3339, `include_superseded`, `include_score_details`). Use `compact: true` + `budget_chars` first.
- **`harness2_exp_for_files`** — Code-anchored recall for relative `files` and/or code `symbols` (optional `domain`, `project`, `limit`, `budget_chars`, `spread_hops` `-1..2`, `compact`).
- **`harness2_exp_get`** — Fetch one full record (`id`, optional `domain`) with `evidence`, `edits`, `links`, anchors, and bi-temporal fields.
- **`harness2_exp_add`** — Upsert an **atomic** verified lesson (`domain`, `cue`, `lesson`, `evidence`; optional `project`, `task`, `confidence`, `tags`, `links`, `files`, `symbols`, `supersedes`, `auto_link`, `edits`, `id`). Returns `upserted`, `similar_hints`, and `conflicts`.
- **`harness2_exp_capture_failure`** — Read-only repeat-failure helper (`error_output`, optional `command`, `domain`, `project`, `budget_chars`): scrubs secrets/ephemeral paths, recalls matching fixes, and returns `suggested_cue` + `distill_hint`.
- **`harness2_exp_auto_link`** — Propose or add high-precision bidirectional links (`apply` default `false` dry-run; `min_similarity` `0.05..1.0`, `max_links_per_record` `1..20`, `same_domain_only`, `domain`, `project`).
- **`harness2_exp_upgrade`** — Non-destructively modernize legacy stores: strip BOMs, backfill `valid_from` & `files`/`symbols` anchors, run auto-link, rewrite markdown, optional `include_consolidate` (`apply` default `false` dry-run, `min_similarity`, `domain`, `project`).
- **`harness2_exp_graph`** — Export relationship graph (`link` and `supersedes` edges) in `format` (`json`, `mermaid`, `dot`), filtered by `domain`, `project`, `include_superseded`, `max_nodes` (`1..1000`, default `200`).
- **`harness2_exp_distill_git`** — Read-only git commit distiller (`rev`, `repo_dir`, optional `domain`, `project`): scrubs secrets from metadata/diff and returns a draft record for `harness2_exp_add`.
- **`harness2_exp_consolidate`** — Detect near-duplicates, fragmented projects, oversized lessons, and stale entries (`apply` defaults to `false` dry-run; `apply: true` merges/archives without hard-deleting).
- **`harness2_exp_list`** — List domain summaries, or records in one `domain` (optional `project` filter).
- **`harness2_exp_feedback`** — Record `helpful`, `stale`, or `recalled` (`id`, `outcome`, optional `domain`, `note`).
- **`harness2_exp_merge`** — Merge overlapping domains (`from_domain`, `to_domain`).
- **`harness2_exp_forget`** — Delete a disproven record by `domain` and `id`.
- **`harness2_exp_stats`** — Store totals, confidence breakdown, active hits, helpful, and stale counts.

### Multi-IDE Harness Auditor (1 tool)

- **`harness2_audit_harness`** — Audit `path` across `ide` (`auto`, `all`, `antigravity`, `cursor`, `claude-code`, `windsurf`, `copilot`) with `format` (`json` or `sarif` 2.1.0). Checks manifests, MCP configs, hooks, skills, cumulative budgets (`H2-BUDGET-001`), duplicates (`H2-DUP-001`), conflicts (`H2-CONFLICT-001`), BOMs, and secrets.

### Resilient Plugin Supervisor (4 tools + dynamic proxies)

Auto-restarts crashed external plugins with exponential backoff, caches `tools/list`, scrubs inherited env secrets, and redacts `Config` values over MCP.

- **`harness2_plugin_list`** — List loaded builtin and lazy external plugins without spawning subprocesses.
- **`harness2_plugin_call`** — Invoke an external plugin tool (`plugin`, `tool`, `arguments`, optional `timeout_ms` `100..300000`).
- **`harness2_plugin_doctor`** — Validate plugin manifests, entry executables, and traversal guards.
- **`harness2_plugin_reload`** — Hot-reload active profile plugins and emit `notifications/tools/list_changed`.
- **Dynamic `plugin__<name>__<tool>`** — External plugin tools exposed directly at top level.

### Benchmarks & Demo (7 tools)

- **`harness2_demo`**, **`harness2_check`**, **`harness2_run`**, **`harness2_judge`**, **`harness2_report`**, **`harness2_tasks`**, **`harness2_version`**.

## Web Dashboard (`/ui/`)

The embedded `/ui/` web dashboard supports full record CRUD (`+ New Lesson`, Edit, Supersede, 2-step Delete), legacy store Upgrade & Auto-Link preview+apply, and a workspace-scoped Code Drift detector, backed by guarded `/api/*` endpoints and live SSE refresh.

## MCP Prompts & Resources

- **Prompts:** `harness2_recall`, `harness2_distill`, `harness2_evolve`.
- **Resources:** `harness2://experience/index`, `harness2://experience/stats`, `harness2://experience/{domain}`, `harness2://plugins`.

## Key CLI Commands

```bash
# Streamable HTTP MCP 2025-11-25 (/mcp, /healthz, /ui + SSE) with optional native TLS 1.2+
harness2 mcp --http 127.0.0.1:8787 --auth-token <TOKEN> [--allow-remote] [--tls-cert CERT --tls-key KEY] [--read-only] [--max-concurrency N]

# Background MCP daemon (auth token passed via HARNESS2_MCP_TOKEN env var, never persisted)
harness2 daemon <start|stop|status> [--http 127.0.0.1:8787] [--auth-token <TOKEN>] [--allow-remote] [--tls-cert CERT --tls-key KEY] [--profile NAME] [--read-only] [--json]

# Unified Doctor (6 checks: binary, experience_store, ide_configs, plugins, embeddings, code_drift)
harness2 doctor [--fix] [--json] [--profile NAME]

# Installer & Live Reflexion Hooks (antigravity unpacks the full embedded plugin bundle)
harness2 install [target] --http URL --token-env VAR --with-hooks [--dry-run] [--scope user|project]
harness2 hooks init <antigravity|claude-code|cursor> [--output DIR] [--dry-run] [--force]
harness2 hooks run [--ide antigravity|claude-code|cursor|generic] --event NAME [--budget-chars N]

# Multi-IDE SARIF Audit
harness2 audit [path] --ide all --format sarif [--strict] [--fix]

# Experience Power Tools (v2.3)
harness2 exp for-files [--files f1,f2] [--symbols s1,s2] [--compact] [--budget-chars N] [--spread-hops -1..2]
harness2 exp drift [--repo DIR] [--domain D] [--project P]
harness2 exp auto-link [--dry-run|--apply] [--min-similarity F] [--max-links N] [--same-domain-only] [--domain D] [--project P]
harness2 exp upgrade [--dry-run|--apply] [--consolidate] [--min-similarity F] [--domain D] [--project P]
harness2 exp graph [--format json|mermaid|dot] [--domain D] [--project P] [--include-superseded] [--max-nodes N]
harness2 exp sync --remote <PATH> [--direction both|pull|push] [--dry-run|--apply]
harness2 exp distill-git [--rev HEAD] [--repo DIR] [--domain D] [--project P] [--save]
harness2 exp consolidate [--dry-run|--apply] [--project P] [--domain D]
harness2 exp search "<query>" --compact --budget-chars 4000 [--spread-hops -1..2] [--as-of RFC3339] [--include-superseded]
harness2 exp add --domain D --cue "<cue>" --lesson "<lesson>" --evidence "<proof>" [--files f1,f2] [--symbols s1,s2] [--supersedes id1,id2] [--auto-link]
harness2 exp feedback --id <id> --outcome helpful|stale|recalled [--domain D]

# Resilient Plugin Supervisor
harness2 plugin list
harness2 plugin health [--profile NAME]
harness2 plugin doctor
harness2 plugin call --timeout 30s <plugin> <tool> '{"text":"a b c"}'
```

## Good Practices

- Start tasks with `harness2_exp_search(compact=true, budget_chars=...)` and call `harness2_exp_for_files` before editing specific files/symbols; call `harness2_exp_get` only for full evidence.
- Run `harness2_exp_capture_failure` on repeated errors before retrying; use `harness2_exp_distill_git` to draft commit lessons and `harness2_exp_graph` to trace history.
- Run `harness2 doctor` (6 checks incl. `code_drift`) and `harness2 exp drift` when memory or configs look stale; inspect `--dry-run` before `--apply` on `auto-link`, `upgrade`, `consolidate`, or `sync`.
- Prefer `--token-env VAR` / `HARNESS2_MCP_TOKEN` over inline tokens on shared command lines; bind `--http` to loopback unless behind `--tls-cert`/`--tls-key`.
- Set `HARNESS2_HOME` when a CLI call needs to target a specific store directory.
