Daylog 0.19.2 是面向正式开源发布前的极简收口版本，修复了代码审查中发现的高优功能与安全细节，并补齐了开源社区文档与贡献指南。

### 安全与核心修复
- **`antigravity`（`agy`）沙箱加固**：为手动启用的 `antigravity` 适配器增加 `--sandbox` 参数，并在 Web 控制台与 `SECURITY.md` 中如实标明其高权限沙箱边界。
- **`daylog forget` 同步清理 Notion 来源索引**：擦除近期本地记录时同步移除 `integrations/notion/**/manifests/*.json` 与 `sync-state.json` 中被擦除的批次 ID，避免当天后续 Notion 同步因误判本地历史缺失而永久卡在 `source_incomplete`。
- **`Runner` 擦除后重锚观测状态**：执行 `forget` 时同步重置内存中的 `observedState` / `observedApp` 并纳入互斥锁保护，防止紧随其后的活跃工作时段漏记。
- **跨平台凭据管理一致性**：`daylog auth set --stdin` 校验单行文本并统一为跨平台提示文案；Web 控制台开放 Windows 系统凭据库选项，点击「清除密钥」时同步删除系统凭据存储中的旧密钥。

### Web 控制台与复盘报告修复
- 修复 Web 控制台首屏连接失败时 `$('top-pill-text')` 空指针导致「重试连接」按钮无法弹出的 Bug，并在「开始记录」旁补上「开机自启」勾选框。
- 修复复盘报告「深度专注率」未过滤活动类别导致非深度工作连续时段计入专注块的问题。
- 修复 Web 控制台在线 `/report` 页面误显示「离线快照」引导文案及切换历史日期丢失缩略图的问题。

### 开源文档与安装体验
- 新增英文简介 [README.en.md](README.en.md) 与 GitHub Issue / PR 模板。
- 在 [CONTRIBUTING.md](CONTRIBUTING.md) 补充无签名密钥本地编译指南，更新 [SECURITY.md](SECURITY.md) 与 `skills/daylog/` 文档以对齐 `v0.19` 实际行为。
- `scripts/install-skills.py` 遇到已存在的 Skill 目录时改为友好跳过（支持 `--force` 覆盖）；`install-runtime.sh` 安装后若 `~/.local/bin` 不在 `$PATH` 中自动打印配置提示。
