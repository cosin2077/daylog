Daylog 0.18.6 新增对 `grok`、`antigravity`（`agy`）与 `pi` 三个本地 Agent 的完整支持，可在 Web 控制台与命令行统一检测、排序、测试并参与屏幕活动整理。

- **新增 Grok Agent 适配**：支持 `--prompt-file` + 截图拼图与 `--output-format json` 响应解析（规避 Windows 命令行长度限制），并支持 `XAI_*` / `GROK_*` 登录环境变量继承。
- **新增 Antigravity（`agy`）Agent 适配**：自动识别 `agy` 与 `antigravity` 命令，支持 `stream-json` 非交互调用、截图拼图分析与 `GEMINI_*` / `GOOGLE_*` / `ANTIGRAVITY_*` / `AGY_*` 环境变量继承。
- **新增 Pi Agent 适配**：支持 `pi -p --mode json` + stdin 提示词与 `@<image.jpg>` 多图挂载，自动解析 NDJSON 终端结果并继承常见模型密钥环境变量。
- **Web 控制台与 CLI 全量接入**：默认本机 Agent 列表扩展为 `claude → codex → hermes → grok → antigravity → pi`，保留已有配置排序并自动补齐新增 Agent；全部支持独立「测试」探针与优先级调整。

运行 daylog update 升级；后台会恢复并确认新进程就绪。
