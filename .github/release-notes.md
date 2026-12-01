Daylog 0.19.0 完成了面向开源发布前的全面安全、稳定性、跨平台、CLI 与报告交互加固。

### 安全与隐私加固
- **本地 Web 控制台安全边界**：新增 `Host` 回环地址 + 端口白名单中间件（防 DNS Rebinding）、`Cross-Origin-Resource-Policy: same-origin` 与更严格的 `Origin` 端口校验；`/report` 增加显式 HTTP CSP 响应头；锁定 Web 配置接口不接受篡改更新源地址。
- **紧急擦除（Forget）缓存同步清空**：执行 `forget` 时同步清空内存截图缓存与报告缓存，并将 `/api/frame/` 响应头调整为 `Cache-Control: private, no-store`，避免已擦除截图残留。
- **本机 Agent 最小权限策略**：默认自动顺序收口为无工具/只读沙盒 Agent（`claude → codex → hermes → pi`）；`grok` 收紧为仅允许 `read_file` 读图，`grok` 与 `antigravity` 改为在控制台/配置中按需手动启用；扩展诊断日志与 `TestAgent` 的敏感凭据脱敏规则。
- **更新器加固**：禁止远程 HTTPS manifest 指向 HTTP 或回环地址，拆分更新下载握手超时（30s）与传输超时（5 分钟）。

### 核心可靠性与跨平台修复
- **修复并发竞争与锁争用**：保护 `Runner` 中的草稿/配置并发访问，`forget` 删盘与 `Store.Overview` 多月聚合移出互斥锁；修复 `ReportWorkTime` 漏拷贝应用归属导致 Notion 导出「仅应用」归零的问题；修复 `IsSystemicFailure` 漏匹配 `AI HTTP status 401/403`。
- **Windows / macOS 细节完善**：`agentPath` 补齐 Windows `npm`/`scoop`/`Programs` 目录并去重 `PATH`、环境变量大小写不敏感匹配；Windows 隐私窗口检测过滤 `DWMWA_CLOAKED` 隐藏 UWP 窗口并避免被系统受保护进程误拦；新增 Windows 系统时区到 IANA 映射；macOS 钥匙串读取增加 `interactionNotAllowed`。

### CLI、Web 控制台与日晷复盘报告
- **CLI 与补全**：`explainError` 不再吞掉英文参数/权限/未运行错误；`analyze --all` 失败或熔断返回非零退出码；裸跑 `daylog` 菜单改为只读探测并支持 `Ctrl+C` 即时退出；4 套 Shell 补全（Zsh/Bash/Fish/PowerShell）全面同步最新命令与参数。
- **Web 控制台**：消除 Agent 列表 `innerHTML` 潜在 XSS 注入点；批量整理轮询仅刷新概览不再打断表单输入与并发测试；修复密钥模式切换、自定义 API 地址保留、9 字段档位高亮、`beforeunload` 提醒与首屏失败重试。
- **日晷复盘报告**：修复点击 24 小时表盘弧段筛选恒为 0 条的 Bug（补齐任务 key 前缀与键盘访问）；修复周期切换回到日视图状态漂移、主题刷新失效、浅色模式对比度、跨小时时长分摊、Lightbox 切图与分享卡片长时长溢出。
- **开源治理与文档**：新增 `SECURITY.md` 与 `CONTRIBUTING.md`，清理误跟踪的 `.DS_Store`，全面同步 `README.md` 与 `skills/` 文档。

运行 daylog update 升级；后台会恢复并确认新进程就绪。
