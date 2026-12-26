# Harness² Experience Memory

- Before non-trivial work in a known domain, call `harness2_exp_search` with `compact: true` and `budget_chars`; use `spread_hops` (causal links), `as_of` (point-in-time), or `include_superseded` as needed, and `harness2_exp_get` for full evidence.
- Before editing or inspecting specific files/symbols, call `harness2_exp_for_files` for code-anchored recall (falls back to `harness2_exp_search` when unanchored).
- On repeated build, test, or runtime failures, call `harness2_exp_capture_failure` first to recall prior fixes from scrubbed error output.
- After resolving a verified root cause or user correction backed by proof, save **atomic** records via `harness2_exp_add` (1 root cause = 1 record, kebab-case `domain`/`project`, never secrets or guesses). Attach `files`/`symbols` anchors, `supersedes` when replacing older lessons, and `auto_link`; inspect returned `conflicts` and `similar_hints`.
- Use `harness2_exp_graph` to trace link/`supersedes` history and `harness2_exp_distill_git` to draft scrubbed lessons from commits before saving.
- Send `harness2_exp_feedback` (`helpful`/`stale`) after recalls; remove disproven entries with `harness2_exp_forget`. Maintain memory with `harness2_exp_auto_link`, `harness2_exp_upgrade`, and `harness2_exp_consolidate` (all dry-run by default; inspect before `apply: true`).