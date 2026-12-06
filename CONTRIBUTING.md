# Contributing to Daylog

Thanks for your interest in contributing to Daylog!

## Prerequisites

- **Go 1.24+**
- **macOS 14+** (Xcode Command Line Tools required for native macOS ScreenCaptureKit / Cocoa bridge builds) or **Windows 10/11 x64** (`CGO_ENABLED=0`)
- Linux is supported for running pure-Go tests, `go vet`, and Windows cross-compilation checks.

## Development Workflow

1. Fork and clone the repository:
   ```sh
   git clone https://github.com/cosin2077/daylog.git
   cd daylog
   ```
2. Run the full test suite and static checks:
   ```sh
   go test -race ./...
   go vet ./...
   ```
3. Verify Windows cross-compilation (works on Linux/macOS):
   ```sh
   GOOS=windows GOARCH=amd64 go test -c ./cmd/daylog -o /tmp/daylog-win.test && rm -f /tmp/daylog-win.test
   GOOS=windows GOARCH=amd64 go test -c ./internal/journal -o /tmp/daylog-journal-win.test && rm -f /tmp/daylog-journal-win.test
   ```

## Building & Running Locally (Without Signing Keys)

Production release scripts enforce the maintainer's fixed publisher signing key. Contributors without signing keys can build and test locally using development flags:

- **Quick CLI build** (any OS):
  ```sh
  go build -o daylog ./cmd/daylog
  ```
- **Local macOS app bundle** (`dist/Daylog.app`):
  ```sh
  DAYLOG_DEVELOPMENT_BUILD=1 sh scripts/build.sh
  ```
- **Local Windows zip package** (`dist/daylog-windows-amd64.zip`):
  ```sh
  DAYLOG_DEVELOPMENT_BUILD=1 python3 scripts/build-windows.py
  ```
- **Isolated local install test** (uses an isolated directory so it won't collide with a signed production install):
  ```sh
  DAYLOG_DEVELOPMENT_INSTALL=1 sh skills/daylog/scripts/install-runtime.sh \
    --apps-dir /tmp/daylog-dev/Apps --bin-dir /tmp/daylog-dev/bin \
    --data-dir /tmp/daylog-dev/data --source "$PWD/skills/daylog/assets/release.json"
  ```

## Design Principles to Keep in Mind

- **Objective Data First**: Local `~/.daylog/reports/YYYYMMDD/<batch-id>.json` and Notion daily pages must remain pure, objective activity records. Derived focus scores, 7-day baselines, and time-management suggestions belong in the HTML report presentation layer (`internal/journal/report.html`), not baked into raw JSON.
- **Privacy & Safety by Default**:
  - Never interpolate prompts, file paths, or untrusted data into shell commands (`sh -c`, `cmd.exe`, PowerShell).
  - Keep `daylog web` strictly loopback-only with `Host` and CSRF validation, and avoid `innerHTML` with dynamic data.
  - Ensure credentials, auth headers, and base64 screenshots are never written to `logs/llm/` or stdout/stderr error excerpts.
- **Zero Heavy Runtime Dependencies**: Keep `go.mod` minimal and avoid requiring Python, Node, or Electron at runtime.

## Pull Requests

- Keep PRs focused and include unit/regression tests for bug fixes or new behavior.
- Update relevant documentation (`README.md`, `docs/`, `skills/daylog/`) and CLI help/completions when adding or changing commands or flags.
- See [docs/development.md](docs/development.md) for architecture notes and build/signing scripts.
