<div align="center">

<img src="assets/icon/daylog.png" width="84" height="84" alt="Daylog" />

# Daylog

**Lightweight, privacy-first automatic screen activity journal & focus review for macOS and Windows**

[中文文档](README.md) · [Releases](https://github.com/cosin2077/daylog/releases) · [Security](SECURITY.md) · [Contributing](CONTRIBUTING.md)

</div>

---

> **Language Note**: Daylog's CLI output, local Web console, HTML reports, and built-in vision prompt are currently in **Simplified Chinese**. Structured JSON outputs (`--json`), data layouts, and Agent Skills (`SKILL.md`) work seamlessly in any language. Contributions for English UI/prompt localization are welcome!

## What Daylog Does

- **Low-overhead background capture**: Single native Go binary (`macOS 14+` ScreenCaptureKit / `Windows 10/11 x64` Win32), deduplicated screenshot sampling, battery/idle/lock-screen awareness, zero Electron or runtime dependencies.
- **Evidence-backed AI summarization**: Uses installed local CLI agents (`claude`, `codex`, `hermes`, `pi` by default; `grok` and `antigravity` opt-in), 100% local vision models (`Ollama` / `LM Studio`), or any OpenAI-compatible vision API. Models return screenshot evidence IDs only; durations are computed deterministically on-device.
- **Solar Chronograph HTML reports & local Web console**: Offline HTML reports (`daylog report`) and a loopback-only visual configuration console (`daylog web`) with live report preview.
- **Privacy & open local data**: Password managers and private-browsing window titles are excluded out of the box; `daylog forget 15m` scrubs recent frames, batches, reports, logs, and sync manifests. All data stays in `~/.daylog` as plain JSON/JSONL, with optional multi-device Notion daily sync.

## Quick Start

### Option 1: Install via your AI Agent (Claude Code / Codex / Hermes)

Download `daylog-skill.tar.gz` from [GitHub Releases](https://github.com/cosin2077/daylog/releases/latest) into your agent's skills directory (e.g., `~/.claude/skills/daylog`, `~/.agents/skills/daylog`, or `~/.hermes/skills/daylog`), then ask your agent to install and start Daylog.

### Option 2: Build from Source

```sh
git clone https://github.com/cosin2077/daylog.git
cd daylog
go build -o daylog ./cmd/daylog
./daylog start
./daylog web
```

See [CONTRIBUTING.md](CONTRIBUTING.md) for local app-bundle / Windows ZIP builds without signing keys, and [README.md](README.md) for full documentation.

## License

[MIT](LICENSE)
