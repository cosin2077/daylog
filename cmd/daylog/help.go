package main

import "strings"

var commandUsage = map[string]string{
	"notion":     notionHelp,
	"today":      "daylog today [today|yesterday|-N|YYYY-MM-DD] [--date YYYY-MM-DD] [--full | --limit N] [--explain] [--json]\n\n查看当天活动与终端专注微诊断；支持 yesterday、-1（昨天）、-2（前天）或日期。默认最多 20 项，--full 查看全部。",
	"status":     "daylog status [--verbose] [--json]\n\n查看记录状态和下一步。--verbose 显示截图、进程和整理详情。",
	"report":     reportHelp,
	"web":        webHelp,
	"config":     configHelp,
	"pending":    "daylog pending [--limit N] [--json] [--prepare]\n\n文本默认最多显示 10 段；JSON 默认返回完整数组。显式 --limit 的 JSON 各项含 queue_total/queue_has_more。空数组表示队列为空。普通查询只预览上下文；手工读图前用 --prepare --json 冻结所选批次的关联候选。",
	"analyze":    "daylog analyze [ID | --batch ID | --all [--limit N] [--retries N]] [--retry] [--agent NAME] [--allow-battery] [--json]\n\n整理一段或批量整理待整理记录（--all 默认每次最多 100 段、每段自动重试 3 次，连续 3 段失败自动熔断；--limit 0 表示不限）。先用 daylog pending 查看待整理内容；--retry 立即重试，不重置额度。",
	"pause":      "daylog pause [30m|1h|--minutes 30] [--json]\n\n暂停 1–1440 分钟（支持 30m / 1h / 45 等自然写法），到时自动恢复。提前恢复：daylog resume。",
	"resume":     "daylog resume [--json]\n\n恢复记录，并确认后台已经恢复。",
	"forget":     "daylog forget [15m|--minutes 15] [--json]\n\n立即清理最近 1–1440 分钟（默认 15 分钟，支持 15m / 1h 等自然写法）的本地截图、草稿、待整理批次、日记和对应诊断日志；不影响此前历史。",
	"start":      "daylog start [--no-login] [--json]\n\n开始记录，首次需授权录屏。默认开启开机/登录自启；用 --no-login（或 --login=false）仅本次启动。",
	"restart":    "daylog restart [--json]\n\n停止并重新启动后台（未运行时直接启动），确认新进程就绪；保留原暂停到期时间与登录自启设置。",
	"completion": completionHelp,
	"stop":       "daylog stop [--json]\n\n停止记录，保留日记和截图，并关闭登录启动。",
	"doctor":     "daylog doctor [--json]\n\n检查屏幕、电源和配置，显示模型安装及最近整理结果；不截图、不联网调用模型。",
	"agents":     "daylog agents [--json]\n\n查看本机 Agent 安装及图片适配情况；安装状态不代表模型已连通。",
	"permission": "daylog permission [--json]\n\n检查或请求系统录屏权限。",
	"windows":    "daylog windows [--json]\n\n查看可选窗口；窗口标题可能包含个人内容。",
	"update":     "daylog update [--check] [--force] [--source URL] [--remember] [--json]\n\n检查或安装最新正式版本。--check 只检查；--force 强制重装当前或指定版本；默认保留配置和记录。",
	"init":       "daylog init [--json]\n\n准备配置，不开始记录。日常使用直接运行 daylog start 即可。",
	"run":        "daylog run [--fixture JPEG]\n\n在当前终端持续记录。--fixture 仅供合成图片测试使用。",
	"commit":     "daylog commit --file FILE|- [--json]\n\n导入 Agent 整理好的记录，校验截图引用后保存。",
	"prompt":     "daylog prompt [--json]\n\n查看整理提示词，不调用模型。",
	"auth":       "daylog auth set --stdin | delete [--json]\n\n将密钥存进系统凭据存储（不会回显），或移除已存密钥。",
	"service":    "daylog service install [--login] [--dry-run] | start | stop | uninstall [--json]\n\n管理当前用户的后台记录服务。普通使用请运行 daylog start / stop。",
	"version":    "daylog version [--json]\n\n查看当前版本。",
}

func subcommandHelp(name string) string {
	base := strings.Fields(name)
	key := name
	if len(base) > 0 {
		key = base[0]
	}
	if key == "config" || key == "report" || key == "web" || key == "completion" || key == "notion" {
		return commandUsage[key]
	}
	usage := commandUsage[key]
	if usage == "" {
		return help
	}
	return "Daylog — " + key + "\n\n  " + usage + "\n"
}
