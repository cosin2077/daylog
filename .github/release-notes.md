Daylog 0.17.0 带来全新「日晷天文台」双主题可视化报告、`daylog web` 本地可视化配置控制台（支持免重启实时热重载），以及全面的隐私保护与本地视觉模型支持。

- 本地可视化配置控制台（`daylog web`）：仅监听本机回环地址并带会话令牌防 CSRF，可视化管理 AI 模型方案、隐私黑名单、采集省电档位与 Notion 定时同步，保存配置后自动热重载至运行中的后台进程，无需重启即实时生效。
- 日晷天文台（Solar Chronograph）双主题报告：支持「曜石深色」与「暖纸浅色」一键切换，Hero 区新增 24 小时交互式 SVG 日晷表盘（悬停读数、点击筛选），本地 1080px 分享海报同步支持双主题与日晷表盘绘制。
- 100% 本地视觉模型接入：新增 `daylog config --ollama MODEL` 与 `--lmstudio MODEL` 一键预设，原始截图全程不出本机。
- 开箱即用的隐私保护：默认屏蔽常见密码管理器（1Password / Bitwarden / KeePass / 钥匙串等）及无痕／隐私浏览窗口标题；新增 `--delete-after-analysis=true`（分析完即焚）与 `daylog forget --minutes N` 一键擦除最近记录；云端上传前自动执行二次隐私检查。

运行 daylog update 升级；后台会恢复并确认新进程就绪。
