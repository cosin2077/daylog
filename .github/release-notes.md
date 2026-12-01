Daylog 0.18.4 修复了 Windows Git Bash 环境变量加载问题，并在 Web 控制台新增了 Agent 逐项连通性测试与一键重置今日预算计数功能。

- **修复 Windows Git Bash `.bashrc` / `HOME` 环境变量继承**：改用非交互 `-lc` 模式，自动补齐 `HOME` 并显式加载 `$HOME/.profile`、`$HOME/.bash_profile` 与 `$HOME/.bashrc`，稳定提取 `ANTHROPIC_*`、`OPENAI_*` 与代理变量，解决 CMD / 后台任务下 `claude` 报 `Not logged in` 的问题。
- **Web 端 Agent 一键「测试」按钮**：在「AI 与模型」的 `claude`、`codex`、`hermes` 列表项新增「测试」按钮，复用真实整理相同的环境变量继承逻辑进行实测，直接展示耗时、已继承环境变量名或真实报错原因。
- **一键重置今日调用计数 & 进度条排版修复**：遇到每日预算上限提示时可直接点击「重置今日调用计数并重试」；修复 `1 / 49` 计数折行问题。

运行 daylog update 升级；后台会恢复并确认新进程就绪。
