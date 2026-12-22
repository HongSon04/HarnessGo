# Contributing to Harness²

Thanks for contributing! Harness² is a pure Go stdlib project (Go 1.24+, zero external dependencies).

## Development Checks

Before opening a pull request, run:

```bash
go mod verify
go vet ./...
go test -count=1 ./...
go build -o harness2 ./cmd/harness2
go build -o harness2-jb-runner ./cmd/harness2-jb-runner
```

## Guidelines

- Keep `go.mod` free of unnecessary external dependencies.
- Keep all JSON files **BOM-free UTF-8**.
- Add unit tests for every bug fix and new feature.
- Validate Antigravity plugin or skill edits with:
  ```bash
  harness2 audit <path>
  ```
- Never commit `.env`, API keys, `runs/`, or local binaries.

## Releases

Push a semantic version tag (`v0.2.0`) to trigger `.github/workflows/release.yml`, which builds and publishes archives + SHA256 checksums for Linux, macOS, and Windows.
