Daylog 0.18.5 修复了 Windows 下 Claude 非官方 npm 安装路径无法启动与新版 Hermes `--toolsets none` 参数报错问题，并清理了 Agent 测试错误输出中的终端转义字符。

- **兼容更多 Windows Agent 启动器（pnpm / yarn / nvm / fnm / scoop）**：重构 Windows `.cmd/.bat/.ps1` shim 静态解析逻辑（不经由 `cmd.exe` 执行），自动展开 `%~dp0`、`%dp0%`、`$PSScriptRoot` 与环境变量，支持最多 3 层嵌套 shim 与同目录原生 `.exe` 兜底，解决 `unsupported Windows agent launcher` 导致 `claude` 无法启动的问题；若仍无法解析，错误信息将附上检测到的实际路径。
- **修复新版 Hermes 调用失败**：移除 `hermes chat` 中已失效的 `--toolsets none` 参数（保留 `--max-turns 1 --ignore-rules --source tool`），解决新版 Hermes 返回 `invalid_params (toolsets: unknown or invalid toolset ...)` 的问题。
- **清理 Agent 错误摘要 ANSI 控制字符**：自动剥离终端颜色转义序列（如 `\x1b[1;31m`），让 Web 控制台测试结果与失败提示更清晰易读。

运行 daylog update 升级；后台会恢复并确认新进程就绪。
