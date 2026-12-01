Daylog 0.18.3 新增了 Windows Git Bash 环境变量自动继承，以及模型前置检查与批量整理失败熔断机制。

- **Windows Git Bash 环境变量自动继承**：在 Windows 上运行 `daylog`（含 CMD、任务计划程序后台与 `daylog web`）调用 Claude / Codex / Hermes 时，自动定位 Git for Windows 的 `bash.exe` 并无弹窗读取 `~/.bashrc` / `~/.bash_profile` 中的白名单环境变量（`ANTHROPIC_*`、`OPENAI_*`、代理配置等），解决 Git Bash 内可用但命令行报 `Not logged in` 的问题。
- **未配置模型前置提醒**：`daylog start`、`daylog web` 启动及 Web 概览页顶部新增模型就绪检查，未检测到可用 Agent 且未配置本地/远程模型时第一时间提醒并引导一键前往「AI 与模型」配置。
- **批量整理系统性失败熔断**：Web「立即整理队列」与 CLI `daylog analyze --all` 新增前置校验与熔断机制，遇到 Agent 登录失效、无可用模型、鉴权失败或额度用尽等系统性错误时立即中止剩余批次，不再无意义循环重试与刷屏报错。

运行 daylog update 升级；后台会恢复并确认新进程就绪。
