# Experiments & Reporting

Every adaptation sweep runs under a deterministic namespace derived from `(benchmark, substrate, mode, k, seed)`.

## Recursion Budget

For scale parameter `k`:
- **Rollouts:** `R = 4k`
- **Editor / composer sessions:** `P = 3k`
- Modes: `parallel` (`agg`), `sequential` (`seq`), or both (`--mode parallel,sequential`).

## Running Sweeps

```bash
# Single sweep with a plugin profile
harness2 run --bench lab --substrate oc --k 1 --mode parallel --profile default

# Resume safely — completed tasks with matching input fingerprints are skipped
harness2 run --bench lab --substrate oc --k 1 --mode parallel
```

`harness2 run` returns a non-zero exit code if zero tasks are scheduled, any task fails, or a domain dies.

## Scoring & Reports

```bash
harness2 judge --bench lab --substrate oc --k 1 --modes parallel,sequential
harness2 report --bench lab --substrate oc --k 1 --modes parallel,sequential
```

- Judge results are cached in `judged.json` under the namespace directory.
- Sweep records are saved in `_sweeps/<namespace>-<timestamp>.json`.
- Proposer audit trails are isolated per namespace in `_audit/<namespace>/`.

## Experience Memory Across Tasks

For interactive coding sessions (outside benchmarks), use the standalone Experience Library:

```bash
harness2 exp add --domain go-windows --cue "os.Rename EXDEV across drives" \
  --lesson "Fallback to recursive copy preserving mode before removing src" \
  --evidence "jobbench movePath test passed" --confidence high
harness2 exp search --query "EXDEV rename"
harness2 exp list
```
