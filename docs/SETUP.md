# Setup & Environment

Harness² is a native Go binary (`go 1.24+`, zero external dependencies).

## 1. Build from Source

```bash
go build -o harness2 ./cmd/harness2
go build -o harness2-jb-runner ./cmd/harness2-jb-runner
go build -o examples/plugins/wordcount/wordcount ./examples/plugins/wordcount
```

On Windows PowerShell, append `.exe` to each output path.

Verify:

```bash
go vet ./...
go test -count=1 ./...
./harness2 version
./harness2 plugin list
```

## 2. Environment Variables (`.env`)

`harness2` loads `<repo-root>/.env` automatically at startup (without overriding variables already set in your shell).

```bash
cp .env.example .env
```

Common settings:

| Variable | Purpose |
|---|---|
| `HARNESS2_HOME` | Plugin & Experience Library root (defaults to `<cwd>/.harness2`, falling back to `<repo-root>/.harness2`) |
| `HARNESS2_RUNS_DIR` | Output directory for sweeps and demos (default `<repo-root>/runs`) |
| `HARNESS2_WB_RENDER_PY` | Optional Python interpreter for WorkBuddy `.xlsx`/`.pptx` preflight |
| `VERTEX_PROJECT` / `VERTEX_REGION` | Google Cloud Vertex AI configuration for model-backed benchmarks |
| `HARNESS2_CODEX_BASE_URL` / `HARNESS2_CODEX_API_KEY` | Endpoint settings for the Codex substrate |

Secrets are automatically scrubbed when spawning proposer and external plugin subprocesses.

## 3. Optional Runtime Dependencies

- **Local demo (`harness2 demo`)**: Python 3 on `PATH` (for the embedded ledger script).
- **JobBench (`jb`)**: `harness2-jb-runner` built beside `harness2` (or in repo root), Node.js 20+, and benchmark checkout via `harness2 setup jb`.
- **LAB (`lab`)**: Pandoc, Poppler, and `harness2 setup lab`.
- **WorkBuddy (`wb`)**: Docker, `uv`, and `harness2 setup wb`.
- **Codex bridge (`harness2 bridge`)**: `litellm` available on `PATH` or configured venv.
