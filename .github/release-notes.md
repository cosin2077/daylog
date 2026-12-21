Daylog 0.20.2 默认开启开机/登录自启，并在 CLI 状态与 Web 控制台提供直观的自启状态展示与实时开关，解决 Windows / macOS 重启后遗忘重新启动录制的问题。

### 新特性与优化
- **`daylog start` 默认开启开机自启**：在 Windows（`HKCU\...\Run`）与 macOS（`LaunchAgents` `RunAtLoad`）上，运行 `daylog start` 默认注册登录自启；新增 `--no-login`（兼容 `--login=false`）用于仅本次启动，旧的 `--login` 参数继续兼容。
- **`daylog status` 显示开机自启状态**：精简输出、`--verbose` 及 `--json`（新增 `start_at_login` 字段）均直接展示当前是否已开启开机自启。
- **`daylog web` 实时查看与切换开机自启**：概览状态卡片显示自启状态，「快捷控制」常驻「开机自启」勾选框（默认勾选），后台运行期间可直接实时开关，无需中断当前录制。
