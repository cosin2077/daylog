Daylog 0.18.0 全面升级了 `daylog web` 控制台与终端 CLI 交互体验。

- **Web 默认主题持久化**：在 `daylog web` 切换曜石深色 / 暖纸浅色后自动写入 `config.json` 的 `theme` 字段，`/report` 与离线报告同步沿用你的默认主题。
- **Notion 连通性一键检查**：在 `daylog web` 的 Notion 同步页新增「检查连通性」按钮，逐项实时校验 API Token 鉴权、目标页面权限、每日数据库及必需字段（`名称 / 日期 / 状态`），并给出清晰的分项状态与排查建议。
- **Web 端一键检查与安装更新**：控制台顶栏新增带平滑加载动效的更新按钮，自动静默检测新版本，支持点击后直接完成下载、SHA-256 与签名校验并自动重启后台。
- **更聪明友好的 CLI 交互**：
  - 自然快捷写法与顶层别名：`daylog pause 30m` / `1h`、`daylog forget 15m`、`daylog yesterday`、`daylog today -2`、`daylog week` / `month`、`daylog ui`。
  - 交互终端快捷菜单：在 TTY 终端直接运行 `daylog` 显示实时运行状态与 1–6 快捷操作菜单（非 TTY 与脚本管道保持纯文本帮助）。
  - 终端视觉升级与微诊断：在交互终端启用克制配色（自动遵守 `NO_COLOR`），`daylog today` 新增分类占比条、专注诊断与微调建议，`daylog doctor` 采用 `✓ / ! / ✕` 清单化输出。
  - 参数拼写模糊纠错（如 `--minuts` → `--minutes`）与全平台 Shell 自动补全（`daylog completion zsh|bash|fish|powershell`）。

运行 daylog update 升级；后台会恢复并确认新进程就绪。
