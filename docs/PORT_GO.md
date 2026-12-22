# Native Go port — plan

Status: in progress. This document is the contract for the port. Every package
agent works from it.

## 1. Why Go

The original is pure Python 3.12 with no required dependencies. The work it does
is I/O-bound: spawning agent CLIs, waiting on model calls, reading/writing
harness trees and JSON summaries. CPU is not the bottleneck, so the win is not
raw compute — it is startup, process control, and packaging.

| | Go | Rust | Zig |
|---|---|---|---|
| toolchain on this machine | 1.27.4 present | 1.99.1 present | not installed |
| build a single static .exe | yes, `CGO_ENABLED=0` | yes | yes |
| compile time for a 9k-line port | seconds | minutes per crate | fast, but ecosystem thin |
| concurrency model for rollouts | goroutines + `errgroup`-style | tokio/threads | manual |
| JSON / regex / HTTP in stdlib | yes | serde/regex crates | no stdlib JSON |
| parallel agent porting | low friction | borrow checker across 20 agents | high friction |

Decision: **Go**. Rust would be marginally faster at string work we do once per
task; it would cost far more in porting time and cross-agent compile friction,
and the hot path is waiting on subprocesses either way. Zig is out: no toolchain
here and no stdlib JSON.

## 2. What "native on Windows" actually requires

The Python original fails on Windows for concrete, fixable reasons:

| Blocker | Where | Go replacement |
|---|---|---|
| `import fcntl` | `core/schedule.py:311` | portable lock file (`O_CREATE|O_EXCL` + retry, stale-age break) |
| `os.killpg(pid, SIGKILL)` | `benchmarks/jobbench.py:62`, `benchmarks/lab.py:430` | `taskkill /T /F /PID` on Windows, process-group kill on Unix |
| `start_new_session=True` | same | `SysProcAttr{CreationFlags: CREATE_NEW_PROCESS_GROUP}` on Windows |
| `/tmp/hevo_ws` | `benchmarks/jb_opencode_runner.py:31` | `os.TempDir()` |
| `.venv/bin/python` | `config.py:133,138`, `preflight.py:127` | configurable interpreter path, `Scripts/python.exe` on Windows |
| `bash scripts/run.sh` | `benchmarks/workbuddy.py:629` | Go-native runner; bash only if present |
| `chmod 0o600` | `cli/bridge.py:60` | no-op on Windows (ACLs are not mode bits) |
| Docker for WorkBuddy | `benchmarks/workbuddy.py` | optional; core method and demo run without it |

The port keeps the same on-disk formats (namespace strings, `summary.json`,
`.adapt_complete`, library layout) so existing run directories stay readable.

## 3. Module map

Python -> Go, one package per row.

| Python | Go package | Depends on |
|---|---|---|
| `harness2/config.py` | `internal/config` | model |
| `harness2/core/tree.py` | `internal/tree` | model |
| `harness2/core/runmark.py` | `internal/runmark` | model |
| `harness2/core/ledger.py` | `internal/ledger` | model |
| `harness2/core/prompts.py` | `internal/prompts` | model |
| `harness2/core/context.py` | `internal/context` | model, tree |
| `harness2/core/proposer.py` | `internal/proposer` | model, config |
| `harness2/core/library.py` | `internal/library` | model, tree, context |
| `harness2/substrate/opencode.py` | `internal/substrate/opencode` | model, config, tree, runmark |
| `harness2/substrate/codex.py` | `internal/substrate/codex` | model, config, tree |
| `harness2/core/selection.py` | `internal/selection` | model, context, prompts, proposer |
| `harness2/core/recursion.py` | `internal/recursion` | model, tree, context, prompts, proposer, ledger |
| `harness2/core/judge.py` | `internal/judge` | model |
| `harness2/core/report.py` | `internal/report` | judge, model |
| `harness2/core/schedule.py` | `internal/schedule` | model, tree, library, recursion, selection, runmark, proposer |
| `harness2/benchmarks/jobbench.py` | `internal/benchmarks/jobbench` | model, config, tree, runmark, substrate |
| `harness2/benchmarks/lab.py` | `internal/benchmarks/lab` | same |
| `harness2/benchmarks/workbuddy.py` | `internal/benchmarks/workbuddy` | same |
| `harness2/demo.py` | `internal/demo` | model, tree, substrate/opencode, proposer |
| `harness2/cli/*.py` | `cmd/harness2` (+ `internal/cli`) | everything |
| — | `harness2 mcp` (`cmd/harness2`) | internal/cli, model (MCP stdio server) |

`internal/model/model.go` is the shared contract: `Tree`, `SurfaceSpec`,
`BenchPrompts`, `ChannelSpec`, `BenchSpec`, `RunView`, `Install`, `RunRequest`,
`Reply`, `Proposer`, `Substrate`, `BenchmarkAdapter`, plus optional-capability
interfaces that replace Python's `getattr` probing.

## 4. Porting rules

1. Faithful first. Same behaviour, same error text where it is user-facing,
   same JSON keys, same file names, same directory layout. No new features
   inside a ported package.
2. Stdlib only. No cgo, no third-party modules. `CGO_ENABLED=0` must build.
3. Windows-native. No POSIX-only syscall without a Windows branch. Anything
   that shells out must work from PowerShell.
4. Cross-platform paths. `filepath.Join`; tree keys and on-disk relative paths
   use forward slashes (documented deviation: Python used the OS separator, so
   fingerprints are stable across OSes here but not byte-identical to a
   Python-on-Linux run).
5. Regex: Go RE2. The Python source uses no lookahead, lookbehind or
   backreferences (checked), so every pattern ports directly.
6. Errors are values. `ProposerError`-style failures carry attempts and cost.
7. Each package ships `_test.go` with table tests for the pure functions.

## 5. Waves

Agents run in parallel within a wave; a wave only starts when its dependencies
build.

- **Wave 1** — `config`, `tree`, `runmark`, `ledger`, `prompts`
- **Wave 2** — `context`, `proposer`, `library`, `substrate/opencode`, `substrate/codex`
- **Wave 3** — `selection`, `recursion`, `judge`, `report`
- **Wave 4** — `schedule`, `benchmarks/jobbench`, `benchmarks/lab`, `benchmarks/workbuddy`, `demo`
- **Wave 5** — `internal/cli`, `cmd/harness2` (including `harness2 mcp`), skill file

## 6. Verification

- `go build ./...` and `go vet ./...` clean on windows/amd64.
- `go test ./...` green.
- Golden parity: for `prompts`, `tree`, `runmark`, `library`, `schedule`
  namespace/stream helpers, compare Go output against the Python original on
  the same inputs. Where output is a string, compare byte-for-byte.
- End-to-end: `harness2 demo --output runs/demo_go --k 2` completes both
  recursion modes on Windows with no Docker and no WSL, producing the same
  `demo.json` shape as the Python demo.
- Binary size and startup: record `harness2.exe` size and `harness2 --version`
  wall time.

## 7. MCP surface

`harness2 mcp` is a stdio MCP server (JSON-RPC 2.0, newline-delimited)
exposing the operator surface so Perch or any MCP client can drive it:

- `harness2_demo` — run the deterministic local demo
- `harness2_preflight` — readiness check for a benchmark cell
- `harness2_tasks` — list tasks/domains for a benchmark
- `harness2_run` — run a sweep (dry-run or real)
- `harness2_report` — read results

No third-party MCP SDK: the protocol subset is small and stdlib JSON is enough.
