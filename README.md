<div align="center">

<img src="assets/icon/daylog.png" width="92" height="92" alt="Daylog：日光与日志" />

# Daylog

**轻量级自动时间记录与科学复盘工具**

后台低频采样 · 本机 Agent / 本地模型整理 · 日晷复盘报告 · 开放客观 JSON 与多设备 Notion 同步

[![macOS 14+](https://img.shields.io/badge/macOS-14%2B-111111?style=flat-square&logo=apple&logoColor=white)](#快速安装)
[![Windows 10/11](https://img.shields.io/badge/Windows-10%2F11%20x64-0078D6?style=flat-square&logo=windows&logoColor=white)](skills/daylog/references/windows.md)
[![Releases](https://img.shields.io/github/v/release/cosin2077/daylog?style=flat-square&color=47745d)](https://github.com/cosin2077/daylog/releases)

[English](README.en.md) · [快速安装](#快速安装) · [复盘报告](#复盘报告与科学时间管理) · [可视化控制台](#可视化配置控制台) · [隐私与数据](#隐私与开放数据) · [Notion 同步](#notion-多设备同步)

</div>

---

<p align="center">
  <img src="docs/assets/report-preview.jpg" alt="Daylog 每日复盘报告（演示数据）" width="100%" />
</p>

## 为什么选择 Daylog

绝大多数时间工具要么只统计「你在 Chrome 呆了 4 小时」却不知道你在做什么，要么常驻录屏录音、拖慢电脑还把数据锁在封闭客户端里。Daylog 保持克制，只做好两件事：**无感记清客观事实**，以及**帮你科学优化时间管理**。

| 特性 | 说明 |
| --- | --- |
| **极简轻量** | 单一原生二进制，零 Python / Electron / Docker 依赖；低频变化采样，锁屏、空闲、低电量与热压力自动暂停。 |
| **零门槛模型接入** | 默认复用本机已有的 **Claude Code / Codex / Hermes / Pi**（无工具/只读沙盒模式），也支持在控制台手动启用 **Grok / Antigravity**；或一键接入 **Ollama / LM Studio** 100% 本地视觉模型及任意 OpenAI-compatible 视觉 API。 |
| **科学时间管理诊断** | 离线 HTML 报告内置 24 小时日晷表盘、深度专注率、主线集中度、**近 7 天个人黄金时段**、**高频干扰源定位**与可执行微调建议。 |
| **开放客观数据源** | 本地 `~/.daylog/reports/YYYYMMDD/<batch-id>.json` 与 Notion 每日页只保留客观原始活动，不固化主观评分，可直接交给任意第三方 Agent 自由分析。 |
| **隐私默认拉满** | 默认屏蔽密码管理器（1Password / Bitwarden / KeePass / 钥匙串）与无痕浏览标题；支持**分析完即焚**、`forget` 一键擦除最近记录与无标题隐私分享卡片。 |
| **双平台 + Notion 合并** | 原生支持 macOS 14+ 与 Windows 10/11 x64（见 [Windows 说明](skills/daylog/references/windows.md)），多台设备活动自动合并到同一 Notion 每日页。 |

---

## 快速安装

> **首次授权提示**：macOS 首次执行 `daylog start` 时，按系统提示在「系统设置 › 隐私与安全性 › 录屏与系统录音」中开启 Daylog，命令会自动等待并继续。Windows 无需管理员权限，锁屏或安全桌面时自动暂停。

### 方式一：一句话让你的 AI Agent 安装（推荐）

把下面这句话直接发给 **Claude Code、Codex 或 Hermes**：

```text
请按 https://github.com/cosin2077/daylog 的 README，为我安装 Daylog 和当前 Agent 的 skill，并验证安装成功。
```

### 方式二：Agent 安装步骤 / 手动安装

<details>
<summary>展开查看完整安装与更新步骤</summary>

1. **确认平台**：macOS 14+ 或 Windows 10/11 x64。获取本仓库的 `skills/daylog`，或下载 [最新 Release 的轻量 skill 包](https://github.com/cosin2077/daylog/releases/latest/download/daylog-skill.tar.gz)（获取不到时检查 [Releases](https://github.com/cosin2077/daylog/releases)）。不需要安装 Go、Node、Python 或任何编译工具。
2. **安装 skill**：将 `skills/daylog` 放到当前 Agent 的目录：
   - Codex：`~/.agents/skills/daylog`
   - Claude Code：`~/.claude/skills/daylog`
   - Hermes：`~/.hermes/skills/daylog`
   - 源码仓库可用 `python3 scripts/install-skills.py --agent codex|claude|hermes|all`（目标已存在时保留用户修改）。
3. **安装二进制**：从 skill 目录执行：
   - macOS：`sh scripts/install-runtime.sh`（安装到 `~/Applications/Daylog.app`，命令链接到 `~/.local/bin/daylog`）
   - Windows：`powershell.exe -NoProfile -File scripts/install-runtime.ps1`（安装到 `%LOCALAPPDATA%\Daylog\bin\daylog.exe`）
   - 安装器仅下载匹配平台的预编译包，并校验 SHA-256 摘要与固定发布身份；已有安装会原地升级并保留全部配置与记录。
4. **验证安装**：运行 `daylog version` 与 `daylog -h`（PATH 尚未生效时直接使用上述绝对路径）。只有用户明确要求开始记录时才执行 `daylog start`；macOS 录屏授权由本人完成。

**版本更新**：运行 `daylog update`（加 `--check` 仅检查）。更新会校验 SHA-256、固定发布证书与签名后替换，无后台自动更新，配置与记录完整保留（安全细节见 [开发与发布](docs/development.md)）。

</details>

---

## 日常使用

```sh
daylog                       # 交互终端直接进入实时状态与 1–6 快捷菜单
daylog start                 # 开始记录（自动初始化配置、准备后台并检查权限）
daylog web                   # 打开本地可视化控制台（别名 daylog ui；支持主题保存、Notion 连通性检查与一键更新）
daylog today                 # 查看今天摘要与终端微诊断（快捷：daylog yesterday / today -2）
daylog report                # 生成并打开复盘报告（快捷：daylog week / daylog month）
daylog pause 30m             # 暂停记录（支持 30m / 1h 等自然写法）；daylog resume 提前恢复
daylog forget 15m            # 立即擦除最近 N 分钟的截图、记录与诊断日志
daylog restart               # 重启后台（未运行时直接启动，保留暂停与登录自启设置）
daylog stop                  # 停止记录（同时关闭登录自启）
daylog status                # 查看运行状态、今日估时、待整理队列与下一步建议
daylog completion zsh        # 生成 zsh / bash / fish / powershell 自动补全脚本
```

- 首批日记通常约 **15 分钟**后生成，反映屏幕活动估时而非精确打卡工时。
- `start` 幂等，默认开启开机自启且退出终端不会中断记录；如不想开机自启，可用 `daylog start --no-login` 或在 `daylog web` 中关闭。
- 所有查询命令默认输出中文，供脚本或 Agent 解析时追加 `--json`；完整命令见 `daylog -h` 与 [命令参考](skills/daylog/references/commands.md)。
- 默认按 `Claude → Codex → Hermes → Pi` 顺序调用无工具/只读沙盒本机 Agent（`Grok`、`Antigravity` 需读图工具，默认不加入自动顺序，可在 `daylog web` 或 `daylog config --agent` 中手动启用与测试）。无可用模型时截图会安全留在本地等待整理。

---

## 复盘报告与科学时间管理

```sh
daylog report                          # 今日离线报告
daylog report week                     # 本周报告；daylog report month 为本月热力图
daylog report --date 2026-10-13        # 指定日期所在的日／周／月
daylog report --no-images              # 不内嵌截图，便于外部分享
daylog report --period week --json     # 输出供第三方 Agent 读取的结构化汇总
```

- **离线日晷报告**：生成单文件快照 `~/.daylog/reports/report.html`（也可在 `daylog web` 的 `/report` 懒加载秒开），支持曜石深色 / 暖纸浅色切换、日期跳转、全文搜索、类型/任务筛选、截图预览、打印 PDF 与本地生成 1080px 分享卡片（默认不含任务标题、软件名与截图）。
- **科学专注诊断**：不依赖额外模型调用，在报告渲染时结合近期记录动态计算：
  - **深度专注率 & 主线集中度**：识别连续专注块与多线碎片化风险；
  - **近 7 天个人黄金时段**：从多日记录中找出你深度产出最稳定的时间窗口；
  - **高频干扰源定位**：区分今天偶发切窗与连续多天反复打断你的「常客」；
  - **可执行微调建议**：基于个人 7 天均值给出具体到时间段的明日调整方案。
- **客观数据与主观诊断分离**：所有时间管理诊断只在 HTML 报告展示层动态计算。**本地 JSON 日志（`~/.daylog/reports/YYYYMMDD/<batch-id>.json`）与 Notion 每日页保持纯客观、结构化的原始活动记录**——你可以随时交给任意第三方 Agent 做站会草稿、周报、OKR 对齐或自定义复盘。

> 估时、空闲判断、邻接推断与短时切换统计口径见 [工作原理与统计口径](docs/how-it-works.md)。

---

## 可视化配置控制台

推荐直接运行 `daylog web` 在浏览器中管理所有设置（仅监听本机回环地址，带会话令牌防跨站请求，保存后自动热重载生效，顶栏可一键秒开今日报告）：

<p align="center">
  <img src="docs/assets/web-preview.jpg" alt="Daylog 本地可视化配置控制台（演示数据）" width="100%" />
</p>

也支持全程在终端通过 `daylog config` 完成配置：

```sh
daylog config                                      # 查看配置概览（自动隐藏密钥）
daylog config --profile balanced|battery|detailed  # 切换均衡 / 省电 / 精细采样档位
daylog config --idle-minutes 20                    # 无键鼠输入多久记为离开（0 关闭）
daylog config --ollama qwen2.5vl:7b                # 一键切换本机 Ollama（100% 本地不出本机）
daylog config --lmstudio MODEL                     # 一键切换本机 LM Studio（100% 本地）
daylog config --delete-after-analysis=true         # 开启原图分析完即焚
daylog config --blocked-apps default|应用1,应用2    # 敏感应用黑名单（default 恢复默认）
daylog config --blocked-titles default|词1,词2      # 敏感窗口标题关键词（default 恢复默认）
daylog config --agent claude,hermes                # 指定本机 Agent 优先级（auto 恢复默认）
daylog config --endpoint https://.../chat/completions --model MODEL --api-key-stdin
```

<details>
<summary>查看采样档位与高级配置说明</summary>

| 档位 | 最短保存间隔 | 分批时长 | 每批目标／最多图片 | 每日请求／图片上限 |
| --- | --- | --- | --- | --- |
| **balanced（默认）** | 90 秒 | 15 分钟 | 4 / 8 | 192 / 1536 |
| **battery（省电）** | 120 秒 | 30 分钟 | 3 / 6 | 96 / 768 |
| **detailed（精细）** | 30 秒 | 10 分钟 | 6 / 12 | 288 / 2304 |

- 自定义 API 需为支持图片的 OpenAI-compatible Chat Completions 完整 URL；加 `--api-fallback` 仅在本机 Agent 全部失败后兜底使用。
- 密钥读取顺序：`config.json` 中 `ai.api_key` → `key_env` 环境变量 → 系统凭据存储。
- 电池供电默认不触发分析（截图保留，插电后自动补跑）；低电量、锁屏、息屏与严重热压力时自动暂停采样，不阻止系统休眠。
- 通过 `daylog web` 或 `daylog config` 修改配置会自动向运行中的后台热重载；如需手动重启或拉起后台，执行 `daylog restart`。

</details>

---

## 隐私与开放数据

所有数据仅保存在本机 `~/.daylog`（Windows 为 `%USERPROFILE%\.daylog`，旧版 macOS 路径自动迁移；字段规范见 [数据目录说明](skills/daylog/references/data-layout.md)）：

| 路径 | 用途与保留策略 |
| --- | --- |
| `reports/` | 每日客观结构化日记 JSON（默认保留 90 天）与最近生成的 `report.html`。 |
| `frames/YYYY-MM-DD/` | 本地压缩截图（默认保留 3 天，总量上限 256 MiB；可开启 `--delete-after-analysis=true` 分析完即焚）。 |
| `batches/` · `archive/` | 待整理（上限 96 段）与已处理批次；未分析的截图不会被自动清理。 |
| `observations/` · `usage/` | 窗口/输入状态变化与每日模型用量记录。 |
| `logs/` | 本地诊断日志（默认 7 天、32 MiB 上限；`logs/llm/` 不含图片 Base64 与认证头）。 |
| `config.json` · `integrations/` | 主配置与 Notion 便携加密凭据（`credentials.enc` 与 `credentials.key` 同目录存放，迁移时建议整目录保留，请勿同步至公共网盘）。 |

- **默认隐私防护**：开箱即屏蔽 1Password、Bitwarden、KeePassXC、Apple 密码/钥匙串等常见敏感应用，以及 `Incognito` / `InPrivate` / `无痕` / `隐私浏览` 等窗口标题。
- **100% 离线方案**：配合 `daylog config --ollama <视觉模型>` 或 `--lmstudio <视觉模型>`，所有截图与分析全程不出本机。

---

## 让任意 Agent 读取你的时间日志

安装 skill 后，你可以直接对 Claude Code、Codex 或 Hermes 说：

> 「用 Daylog 开始记录」 · 「看看我今天干了什么」 · 「基于本周 JSON 日志帮我写一份周报并分析拖延原因」

因为本地 `reports/*.json` 与 `daylog today --json` / `daylog report --json` 只输出干净的客观活动事实，任何你常用的 Agent 都能直接消费，无需重复分析截图。

---

## Notion 多设备同步

- **可视化配置**：打开 `daylog web` 进入「Notion 同步」页，直接填入 API Token（联网校验权限后加密存于本地）、目标页面链接、设备名、时区与白天同步时间点。
- **命令行配置**：运行 `daylog notion setup` 按提示输入；支持 `daylog notion schedule --times 12:00,18:00` 添加白天备份，或 `daylog notion sync --date YYYY-MM-DD --dry-run` 手动预览。
- **多设备单页合并**：同一天在公司电脑和家里电脑分别运行 Daylog，同步时会自动按时间轴交叉合并进同一个 Notion 每日页，且**从不上传任何截图**。详见 [Notion 同步说明](docs/notion-sync.md)。

---

## 常见问题与排障

<details>
<summary>展开查看排障命令与常见问题</summary>

- **更新后提示没有录屏权限（开关明明开着）？** 先用 `daylog doctor` 确认；然后在「系统设置 › 隐私与安全性」录屏权限列表中删除旧的 Daylog 条目，重新添加 `~/Applications/Daylog.app` 并授权，再运行 `daylog restart`。
- **一段时间没有新截图？** 可能处于暂停、空闲（默认 20 分钟无键鼠输入）、锁屏、低电量，或已达存储/队列上限；运行 `daylog status --verbose` 查看具体原因。
- **用电池时没有整理？** 默认 `power.analyze_on_battery` 为 `false`，插电后会自动处理积压；也可在 `daylog web` 或 `config.json` 中开启。
- **分析失败如何重试？** 失败批次会按 15 / 30 / 60 分钟递增退避自动重试（第 7 轮失败时发送系统通知，可用 `--notifications=false` 关闭）。需要立即手动重试：
  ```sh
  daylog pending --json
  daylog analyze --batch 批次ID --retry
  ```
- **报告或 Notion 同步会上传截图吗？** 不会。两者都不上传截图、不调用模型；截图只在分析阶段发送给已配置的模型。

</details>

---

## 卸载与开发

<details>
<summary>卸载步骤</summary>

```sh
daylog service uninstall     # 停止后台并移除系统服务注册（保留记录）
daylog auth delete           # 可选：删除系统凭据中保存的 API 密钥
rm -rf ~/Applications/Daylog.app ~/.local/bin/daylog
rm -rf ~/.daylog             # 可选：彻底删除全部记录与配置（不可恢复）
```

Windows 执行 `daylog service uninstall` 后删除 `%LOCALAPPDATA%\Daylog`（以及可选的 `%USERPROFILE%\.daylog`）。各 Agent 目录下的 `skills/daylog` 可直接删除。

</details>

源码构建、测试、发布与签名流程见 [开发与发布](docs/development.md)，实测覆盖范围见 [验证记录](VALIDATION.md)。
