---
name: harness2-evolve
description: Run the Harness² v2.3.0 Contrastive Evolution Loop across multi-IDE harnesses and plugins — audit with ide="all", run 6-check doctor & exp drift, anchored recall, distill git commits, auto-link/upgrade/consolidate, and store atomic lessons.
---

# Harness² Contrastive Evolution Loop (v2.3.0)

Evolve multi-IDE harnesses (`AGENTS.md`, `SKILL.md`, `hooks.json`, `mcp_config.json`, `plugin.json`) and plugin setups using verified evidence instead of speculative rewrites.

## Step 1: Audit & Recall

Run in parallel before forming any hypothesis:

1. Call `harness2_audit_harness(path=..., ide="all")` (set `format="sarif"` for SARIF 2.1.0 output). Record `ok`, `errors`, `warnings`, `ides`, and `stats` (`always_on_chars`, `skill_count`, `rule_count`, `mcp_server_count`).
2. Call `harness2_exp_search` with `compact: true` and an explicit `budget_chars` (e.g. `4000`) plus domain/project keywords (use `spread_hops`, `as_of`, or `include_superseded` when tracing prior changes). When targeting specific files or symbols, also call `harness2_exp_for_files(files=[...], symbols=[...], compact=true)`.
3. On repeated build/test/runtime failures, call `harness2_exp_capture_failure` on the exact command and error output first to surface scrubbed matches and a `suggested_cue`.
4. Run `harness2 doctor [--json]` (6 checks incl. `code_drift`), `harness2 exp drift [--repo DIR]`, and `harness2_plugin_doctor` when external plugins are active to verify binary, store locks/BOMs, IDE configs, plugins, embeddings, and anchored file/symbol drift. Use `harness2_exp_graph` (with `include_superseded: true` when helpful) to inspect existing `link` and `supersedes` chains.

## Step 2: Diagnose from Real Evidence

Accept **only** concrete, observed defects:

- Failing auditor checks across Antigravity, Cursor, Claude Code, Windsurf, or Copilot (invalid JSON, broken `mcp_config.json` command/URL, cleartext non-loopback `http://` MCP endpoints, suspicious hook shell commands, missing `SKILL.md` frontmatter, duplicate skill names, UTF-8 BOMs, plugin `rules/AGENTS.md` frontmatter).
- Hygiene warnings: cumulative always-on token budget (`H2-BUDGET-001`), duplicate paragraphs (`H2-DUP-001`), contradicting directives (`H2-CONFLICT-001`), or oversized skills (`>300` lines).
- Issues surfaced by `harness2 doctor`, `harness2 exp drift` (`missing_file` / `missing_symbol`), `harness2_exp_capture_failure`, plugin doctor, or explicit user corrections.
- Secret hygiene warnings (never quote secrets in lessons or outputs).

Do **not** invent hypothetical problems or unrequested refactors. If zero real issues are found, stop and report clean health.

## Step 3: Contrastive Propose

For each diagnosed issue, draft **2–3 minimal candidate edits** targeting the smallest appropriate harness file. Compare candidates explicitly on:

- **Specificity**: fixes the observed failure without broad side effects.
- **Context cost**: keeps `AGENTS.md` lean and moves procedures into on-demand `SKILL.md` files.
- **Reversibility & safety**: preserves working behavior, BOM-free UTF-8 JSON, and clean frontmatter.
- **Checkability**: verifiable via auditor re-run, `harness2 doctor`, `harness2 exp drift`, plugin reload, or concrete tests.

Select the single cleanest candidate per issue (or combine only orthogonal edits). Explain why rejected candidates lost.

## Step 4: Probe & Select

Apply the selected minimal edit(s), then verify:

1. Re-run `harness2_audit_harness(path=..., ide="all")` and compare `errors`, `warnings`, and `always_on_chars` against Step 1.
2. Run `harness2 doctor` (use `--fix` only for safe store/BOM/lock repairs after review) and `harness2 exp drift` if anchored files or symbols moved; if plugins changed, call `harness2_plugin_doctor` and `harness2_plugin_reload` to hot-reload cleanly.
3. Run the relevant real workspace checks/tests (e.g. `go vet`, `go test`, JSON parse, BOM check, or CLI smoke test).
4. **Keep ONLY verified wins**: revert immediately if an edit introduces new errors, fails tests, or increases noise without measurable benefit.

## Step 5: Distill & Consolidate

Keep the Experience Library sharp, anchored, and non-redundant:

1. For committed fixes, call `harness2_exp_distill_git(rev="HEAD", repo_dir=...)` to generate a secret-scrubbed draft record; refine it into atomic records before calling `harness2_exp_add`.
2. Call `harness2_exp_add` for each verified **atomic** win (1 root cause or rule per record):
   - `domain`, `project` (kebab-case), `cue`, `lesson`, `evidence`, `edits`, `confidence` (`high`/`medium`), `tags` (2–5 lowercase keywords), plus `files` and `symbols` anchors when tied to source code.
   - Use `supersedes` when replacing older records and `auto_link: true` to attach up to 3 related active links; always inspect returned `conflicts` and `similar_hints`.
3. Send `harness2_exp_feedback` (`helpful` or `stale`) for recalled records; call `harness2_exp_forget` only for disproven entries.
4. Run maintenance dry-runs first (`apply: false`): `harness2_exp_upgrade` (legacy BOM strip, `valid_from`/anchor backfill, auto-link, optional `include_consolidate`), `harness2_exp_auto_link` (bidirectional related edges), and `harness2_exp_consolidate` (duplicates, fragmented projects, oversized lessons, stale candidates). Apply (`apply: true`) only after review, then check `harness2_exp_graph` and `harness2 exp drift` for clean lineage.

Never store secrets, temporary paths, or unverified guesses.

## Output Format

Report a compact summary:

1. **Baseline vs After** (`harness2_audit_harness(ide="all")` errors, warnings, `always_on_chars`, `ides`).
2. **Health, Drift & Plugin Checks** (`harness2 doctor` 6 checks, `harness2 exp drift`, `harness2_plugin_doctor` / `harness2_plugin_reload`, if run).
3. **Kept Changes** (file, issue, why chosen over alternatives, verification proof).
4. **Reverted / Deferred** (if any).
5. **Experience Library Updates** (`distill_git`, `added`/`superseded`/`auto_link`/`conflicts`, feedback, `upgrade`/`auto_link`/`consolidate` dry-run vs apply counts, `graph` check).
