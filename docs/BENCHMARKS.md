# Benchmarks

Harness² supports three benchmark adapters on both **OpenCode (`oc`)** and **Codex (`cx`)** substrates.

## Common Workflow

```bash
# 1. Install benchmark repo & overlays
harness2 setup <jb|lab|wb> [--subset office|web|code]

# 2. Verify prerequisites
harness2 check --bench <jb|lab|wb> --substrate <oc|cx>

# 3. Preview task stream (no API cost)
harness2 run --bench <jb|lab|wb> --substrate <oc|cx> --k 1 --mode parallel --dry-run --max-tasks 2

# 4. Run adaptation sweep
harness2 run --bench <jb|lab|wb> --substrate <oc|cx> --k 1 --mode parallel

# 5. Score selected runs & render report
harness2 judge --bench <jb|lab|wb> --substrate <oc|cx> --k 1 --modes parallel
harness2 report --bench <jb|lab|wb> --substrate <oc|cx> --k 1 --modes parallel
```

## JobBench (`jb`)

- Requires `harness2-jb-runner` (`.exe` on Windows) built beside `harness2` or at the repository root.
- Run `harness2 provenance` to verify `third_party/` checksums against `dependencies/ASSETS.json`.

## LAB (`lab`)

- Supports domain filtering with `--only-domains <domain1,domain2>` and task caps with `--max-tasks N`.
- Install Pandoc and Poppler before running `harness2 check --bench lab`.

## WorkBuddy-Bench (`wb`)

- Requires `--subset office`, `web`, or `code`.
- Requires Docker and `uv` on `PATH` for batch execution.
- Set `HARNESS2_WB_RENDER_PY` if your `openpyxl` / `python-pptx` interpreter is outside default `.venv` or `PATH`.

## Stratified Splits

Create a reproducible train/test split without overwriting an existing file:

```bash
harness2 split --bench lab --seed 42 --train-fraction 0.5 --output splits/lab.json
```
