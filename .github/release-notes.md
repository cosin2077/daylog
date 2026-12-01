Daylog 0.18.1 修复了 `daylog web` 中 Notion 保存、表单状态与命令行同步一致性的 5 处问题。

- **修复 Web 端 Notion 保存未初始化数据库与 `daily_source`**：保存 Notion 设置时在首次配置、更换页面/数据库或缺少 `daily_source` 时自动调用 `Setup()` 建库/绑定、拉取数据源并校验 `名称 / 日期 / 状态` 字段。
- **修复 Web 与命令行检查口径不一致**：「检查连通性」现在同步核对本机 `settings.json` 是否已保存且 `daily_source` 就绪，远端正常但本地尚未保存初始化时会明确标黄提醒，确保 Web 全绿与命令行 `daylog notion check` / `sync` 一致。
- **修复 Notion 表单新输入值被重渲染覆盖**：前端改用独立 `notionDraft`，增删同步时间点或切换状态不再把未保存的输入框内容冲回旧值；后端改用指针字段，支持显式清空设备名或数据库链接。
- **更清晰的同步报错**：`Deliver()` 入口拦截空的 `daily_source` 并给出修复指引；Notion API 返回 HTTP 400 时附带具体错误说明，便于排查。

运行 daylog update 升级；后台会恢复并确认新进程就绪。
