# Security Policy

## Reporting a Vulnerability

If you discover a security or privacy issue in Daylog (such as credential exposure, unintended screenshot leakage, local web console bypass, or update verification flaws), please **do not open a public issue**.

Instead, report it privately via GitHub Security Advisories on this repository (`Security → Advisories → Report a vulnerability`). Please include:
- Affected version (`daylog version`) and OS (`macOS` / `Windows`)
- Clear reproduction steps or proof-of-concept
- Potential impact and any suggested mitigation

## Supported Versions

Only the latest published minor/patch release on the `main` branch receives security fixes.

## Security Model & Known Boundaries

- **Local Web Console (`daylog web`)**: Binds strictly to loopback (`127.0.0.1` / `localhost` / `::1`), enforces loopback `Host` header validation to mitigate DNS rebinding, sets `Cross-Origin-Resource-Policy: same-origin`, requires a per-session 256-bit CSRF token (`X-Daylog-Token`) + loopback `Origin` (when `Origin` is present) on all state-changing `POST` requests, and serves frame previews with `Cache-Control: private, no-store`. Note that `daylog web` is designed for single-user personal workstations and does not require a login cookie for local `GET` endpoints; stop the foreground `daylog web` process when not in use on shared machines.
- **Screen Capture & Emergency Forget**: Password managers and private-browsing window titles are excluded by default (`blocked_apps` / `blocked_title_keywords`). Running `daylog forget` or clicking Forget in `daylog web` deletes matching local frames, batches, reports, diagnostic logs, prunes local integration sync manifests, and evicts in-memory report/frame caches.
- **Local CLI Agents & Prompt Injection**: Default automatic agents (`claude`, `codex`, `hermes`, `pi`) run with tools disabled or in read-only sandbox mode. Opt-in agents (`grok`, `antigravity`) require local file-reading tools to inspect screenshots and are **excluded from the default auto-run order** (`grok` is restricted to `--tools read_file --max-turns 4`; `antigravity` runs with `--sandbox --dangerously-skip-permissions --add-dir <batch-dir>`). Enable opt-in agents only if you accept the indirect prompt-injection trust boundary when feeding untrusted screen content to tool-capable CLIs.
- **Portable Notion Credentials**: Notion tokens are stored in `~/.daylog/integrations/credentials.enc` (AES-256-GCM) with its key in `~/.daylog/integrations/credentials.key` (`0600`, user-only directory). Because the key is co-located for directory portability, avoid syncing `~/.daylog/integrations/` to untrusted or shared cloud drives.
- **Updates**: Release binaries are verified against SHA-256 and the pinned publisher certificate ([signing-certificate.der](internal/update/signing-certificate.der)). Note that macOS builds use a pinned self-signed release identity (not Apple Developer ID notarization), and Windows builds use a detached RSA-SHA256 signature (not Authenticode).
