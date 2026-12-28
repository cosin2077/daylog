package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"daylog/internal/journal"
)

// isTTY reports whether w is backed by an interactive terminal device.
func isTTY(w any) bool {
	f, ok := w.(*os.File)
	if !ok || f == nil {
		return false
	}
	info, err := f.Stat()
	return err == nil && (info.Mode()&os.ModeCharDevice) != 0
}

// useColor enables subtle ANSI styling only on interactive terminals unless NO_COLOR is set.
func useColor(w io.Writer) bool {
	if os.Getenv("NO_COLOR") != "" || strings.EqualFold(os.Getenv("TERM"), "dumb") {
		return false
	}
	return isTTY(w)
}

func ansi(w io.Writer, code, text string) string {
	if !useColor(w) {
		return text
	}
	return "\x1b[" + code + "m" + text + "\x1b[0m"
}

func cBold(w io.Writer, text string) string  { return ansi(w, "1", text) }
func cDim(w io.Writer, text string) string   { return ansi(w, "2", text) }
func cGreen(w io.Writer, text string) string { return ansi(w, "32", text) }
func cAmber(w io.Writer, text string) string { return ansi(w, "33", text) }
func cRed(w io.Writer, text string) string   { return ansi(w, "31", text) }
func cCyan(w io.Writer, text string) string  { return ansi(w, "36", text) }

// parseNaturalMinutesToken distinguishes an out-of-range duration token from an unparseable token.
func parseNaturalMinutesToken(raw string) (mins int, parsed bool, inRange bool) {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return 0, false, false
	}
	if n, err := strconv.Atoi(s); err == nil {
		return n, true, n >= 1 && n <= 1440
	}
	s = strings.TrimSuffix(s, "mins")
	s = strings.TrimSuffix(s, "min")
	if n, err := strconv.Atoi(s); err == nil {
		return n, true, n >= 1 && n <= 1440
	}
	if d, err := time.ParseDuration(s); err == nil {
		mins = int(math.Round(d.Minutes()))
		return mins, true, mins >= 1 && mins <= 1440
	}
	return 0, false, false
}

// parseNaturalMinutes accepts plain integers ("30") or Go/natural durations ("30m", "1h", "1.5h", "1h30m").
func parseNaturalMinutes(raw string) (int, bool) {
	mins, _, ok := parseNaturalMinutesToken(raw)
	return mins, ok
}

// parseNaturalDate accepts "today", "yesterday", relative offsets ("-1", "-2"), or YYYY-MM-DD.
func parseNaturalDate(raw string, now time.Time) (string, bool) {
	s := strings.TrimSpace(strings.ToLower(raw))
	switch s {
	case "today", "0":
		return now.Format("2006-01-02"), true
	case "yesterday":
		return now.AddDate(0, 0, -1).Format("2006-01-02"), true
	}
	if strings.HasPrefix(s, "-") {
		if days, err := strconv.Atoi(s); err == nil && days < 0 && days >= -3650 {
			return now.AddDate(0, 0, days).Format("2006-01-02"), true
		}
	}
	if _, err := time.ParseInLocation("2006-01-02", s, time.Local); err == nil {
		return s, true
	}
	return "", false
}

// expandCommandAlias maps ergonomic top-level shortcuts to canonical subcommands.
func expandCommandAlias(args []string) []string {
	if len(args) == 0 {
		return args
	}
	rest := args[1:]
	switch args[0] {
	case "yesterday":
		return append([]string{"today", "yesterday"}, rest...)
	case "week":
		return append([]string{"report", "week"}, rest...)
	case "month":
		return append([]string{"report", "month"}, rest...)
	case "ui":
		return append([]string{"web"}, rest...)
	case "open":
		return append([]string{"report"}, rest...)
	default:
		return args
	}
}

// writeTodayMiniCoach prints a compact focus bar and 1-line actionable coaching hint in CLI `daylog today`.
func writeTodayMiniCoach(w io.Writer, view journal.PeriodReport) {
	if len(view.Categories) == 0 || view.EstimatedSeconds <= 0 {
		return
	}
	deepSet := map[string]bool{"写代码": true, "写文档": true, "写东西": true, "设计": true, "研究": true, "开发": true}
	var totalSec, deepSec int64
	for _, cat := range view.Categories {
		if cat.EstimatedSeconds <= 0 {
			continue
		}
		totalSec += cat.EstimatedSeconds
		if deepSet[cat.Name] {
			deepSec += cat.EstimatedSeconds
		}
	}
	if totalSec <= 0 {
		return
	}
	// Render 24-cell proportional bar
	const barWidth = 24
	catColors := []string{"34", "32", "33", "35", "36", "37"}
	var bar strings.Builder
	var legend []string
	used := 0
	for i, cat := range view.Categories {
		if cat.EstimatedSeconds <= 0 || i >= 4 {
			continue
		}
		pct := int(math.Round(float64(cat.EstimatedSeconds) * 100 / float64(totalSec)))
		cells := int(math.Round(float64(cat.EstimatedSeconds) * barWidth / float64(totalSec)))
		if cells == 0 && pct >= 3 && used < barWidth {
			cells = 1
		}
		if used+cells > barWidth {
			cells = barWidth - used
		}
		if cells > 0 {
			bar.WriteString(ansi(w, catColors[i%len(catColors)], strings.Repeat("█", cells)))
			used += cells
		}
		legend = append(legend, fmt.Sprintf("%s %d%%", cat.Name, pct))
	}
	if used < barWidth {
		bar.WriteString(cDim(w, strings.Repeat("░", barWidth-used)))
	}
	fmt.Fprintf(w, "%s  %s\n", bar.String(), strings.Join(legend, " · "))

	deepPct := int(math.Round(float64(deepSec) * 100 / float64(totalSec)))
	c := view.Continuity
	var metrics []string
	metrics = append(metrics, fmt.Sprintf("深度产出 %d%%", deepPct))
	if c.LongestSeconds > 0 {
		metrics = append(metrics, "最长连续 "+statusDuration(time.Duration(c.LongestSeconds)*time.Second))
	}
	if c.ComparablePairs > 0 {
		metrics = append(metrics, fmt.Sprintf("任务切换 %d 次", c.TaskSwitches))
	}
	if len(c.FragmentSources) > 0 {
		top := c.FragmentSources[0]
		metrics = append(metrics, fmt.Sprintf("主要干扰 %s（%d次）", readable(top.Name), top.Count))
	}
	fmt.Fprintln(w, cDim(w, "专注诊断  ")+strings.Join(metrics, " · "))

	// Single concrete tip
	var tip string
	if len(c.FragmentSources) > 0 && c.FragmentSources[0].Count >= 2 {
		name := readable(c.FragmentSources[0].Name)
		if isMessagingAppName(name) {
			tip = fmt.Sprintf("建议在深度块前集中处理「%s」消息并临时静音，减少上下文恢复损耗。", name)
		} else {
			tip = fmt.Sprintf("「%s」出现较多高频切屏，建议为每个深度块锁定单一主线窗口以减少恢复损耗。", name)
		}
	} else if c.TaskSwitches >= 6 && c.LongestSeconds < 900 {
		tip = "切换偏频繁，建议明天用 25–45 分钟单任务免打扰时间块保护核心推进。"
	} else if c.LongestSeconds >= 1800 {
		tip = "已进入高质量连续专注块，适合继续沿用当前分段节奏。"
	}
	if tip != "" {
		fmt.Fprintln(w, cCyan(w, "微调建议  ")+tip)
	}
	fmt.Fprintln(w)
}

func isMessagingAppName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	for _, kw := range []string{"微信", "wechat", "telegram", "slack", "discord", "飞书", "lark", "feishu", "钉钉", "dingtalk", "teams", "messages", "信息", "qq", "mail", "邮件", "outlook", "whatsapp", "line"} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func displayPadRight(s string, width int) string {
	w := 0
	for _, r := range s {
		if unicode.Is(unicode.Han, r) || (r >= 0xFF00 && r <= 0xFFEF) || (r >= 0x3000 && r <= 0x303F) {
			w += 2
		} else {
			w++
		}
	}
	if w >= width {
		return s + " "
	}
	return s + strings.Repeat(" ", width-w)
}

func runInteractiveMenu(ctx context.Context, root string, customRoot bool) error {
	// Read-only probe: never initialize ~/.daylog or run migration until the user
	// actually selects an action.
	running := false
	paused := false
	pendingCount := 0
	workText := "0 分钟"
	initialized := false
	if _, statErr := os.Stat(filepath.Join(root, "config.json")); statErr == nil {
		initialized = true
		if s, err := journal.Open(root); err == nil {
			if st, probeErr := journal.SendControl(s.Root, journal.Control{Op: "status"}); probeErr == nil {
				running = true
				paused = st.Paused
			}
			if pending, err := s.Pending(0); err == nil {
				pendingCount = len(pending)
			}
			if view, _, err := s.ExportDay(time.Now()); err == nil {
				workText = workEstimateLabel(view.WorkTime)
			}
		}
	}

	var badge string
	switch {
	case !initialized:
		badge = cDim(os.Stdout, "○ 未初始化")
	case !running:
		badge = cDim(os.Stdout, "○ 未运行")
	case paused:
		badge = cAmber(os.Stdout, "◐ 已暂停")
	default:
		badge = cGreen(os.Stdout, "● 运行中")
	}
	fmt.Fprintf(os.Stdout, "%s  %s · 今日 %s · 待整理 %d 段\n\n",
		cBold(os.Stdout, "Daylog "+version), badge, workText, pendingCount)

	type menuItem struct {
		key   string
		label string
		hint  string
		args  []string
	}
	var items []menuItem
	if !running {
		items = []menuItem{
			{"1", "启动后台记录", "daylog start", []string{"start"}},
			{"2", "打开 Web 可视化控制台", "daylog web", []string{"web"}},
			{"3", "打开今日复盘报告", "daylog report", []string{"report"}},
			{"4", "查看今天摘要", "daylog today", []string{"today"}},
			{"5", "检查环境与模型状态", "daylog doctor", []string{"doctor"}},
			{"6", "查看完整命令帮助", "daylog -h", []string{"-h"}},
		}
	} else {
		pauseLabel := "暂停记录 30 分钟"
		pauseArgs := []string{"pause", "30m"}
		if paused {
			pauseLabel = "恢复记录"
			pauseArgs = []string{"resume"}
		}
		items = []menuItem{
			{"1", "打开今日复盘报告", "daylog report", []string{"report"}},
			{"2", "打开 Web 可视化控制台", "daylog web", []string{"web"}},
			{"3", "查看今天摘要", "daylog today", []string{"today"}},
			{"4", pauseLabel, "daylog " + strings.Join(pauseArgs, " "), pauseArgs},
			{"5", "停止后台记录", "daylog stop", []string{"stop"}},
			{"6", "查看完整命令帮助", "daylog -h", []string{"-h"}},
		}
	}
	for _, it := range items {
		fmt.Fprintf(os.Stdout, "  %s  %s %s\n", cCyan(os.Stdout, "["+it.key+"]"), displayPadRight(it.label, 24), cDim(os.Stdout, it.hint))
	}
	fmt.Fprint(os.Stdout, "\n选择操作 [1-6，回车退出]：")

	type readRes struct {
		line string
		err  error
	}
	ch := make(chan readRes, 1)
	go func() {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		ch <- readRes{line: line, err: err}
	}()
	var line string
	select {
	case <-ctx.Done():
		fmt.Fprintln(os.Stdout)
		return nil
	case r := <-ch:
		if r.err != nil {
			if errors.Is(r.err, io.EOF) && strings.TrimSpace(r.line) == "" {
				fmt.Fprintln(os.Stdout)
				return nil
			}
			if !errors.Is(r.err, io.EOF) {
				return nil
			}
		}
		line = r.line
	}
	choice := strings.TrimSpace(line)
	if choice == "" || choice == "q" || choice == "0" {
		return nil
	}
	for _, it := range items {
		if choice == it.key {
			next := it.args
			if customRoot {
				next = append([]string{"--data", root}, next...)
			}
			return executeCommand(next)
		}
	}
	return fmt.Errorf("无效选择 %q；请输入 1–6 或运行 daylog -h 查看帮助", readable(choice))
}

const completionHelp = `Daylog — Shell 自动补全脚本

  daylog completion zsh          输出 Zsh 补全脚本
  daylog completion bash         输出 Bash 补全脚本
  daylog completion fish         输出 Fish 补全脚本
  daylog completion powershell   输出 PowerShell 补全脚本（别名：pwsh）

示例（Zsh）：
  daylog completion zsh > "${fpath[1]}/_daylog"
`

func completionCommand(args []string) error {
	if len(args) != 1 {
		return errors.New("用法：daylog completion zsh|bash|fish|powershell")
	}
	shell := strings.ToLower(strings.TrimSpace(args[0]))
	switch shell {
	case "zsh":
		fmt.Print(zshCompletionScript)
	case "bash":
		fmt.Print(bashCompletionScript)
	case "fish":
		fmt.Print(fishCompletionScript)
	case "powershell", "pwsh":
		fmt.Print(powershellCompletionScript)
	default:
		return fmt.Errorf("不支持的 shell %q；支持 zsh、bash、fish、powershell", readable(args[0]))
	}
	return nil
}

const zshCompletionScript = `#compdef daylog
# Install: daylog completion zsh > "${fpath[1]}/_daylog" && compinit

_daylog() {
  local -a commands
  commands=(
    'start:开始记录（默认开机自启，可选 --no-login）'
    'stop:停止记录'
    'restart:停止并重新启动后台'
    'pause:暂停记录（如 daylog pause 30m）'
    'resume:恢复记录'
    'forget:清理最近 N 分钟本地记录（如 daylog forget 15m）'
    'today:查看今天或指定日期活动'
    'yesterday:快捷查看昨天活动'
    'report:打开日/周/月复盘报告'
    'week:快捷打开本周报告'
    'month:快捷打开本月报告'
    'web:打开本地可视化配置控制台'
    'ui:打开本地可视化配置控制台（web 别名）'
    'status:查看运行状态和待整理记录'
    'config:查看或修改配置'
    'notion:配置、检查或执行 Notion 同步'
    'pending:查看待整理记录队列'
    'analyze:手动或批量整理待整理记录'
    'doctor:检查运行环境与模型状态'
    'agents:查看本机 Agent 适配状态'
    'update:检查或安装新版本'
    'completion:生成 Shell 自动补全脚本'
    'version:查看当前版本'
    'help:查看命令帮助'
  )
  if (( CURRENT == 2 )); then
    _describe -t commands 'daylog command' commands
    return
  fi
  case "$words[2]" in
    start) _values 'option' --login --no-login --json ;;
    report|week|month) _values 'period' day week month yesterday --period --date --from --to --no-open --no-images --json ;;
    today|yesterday) _values 'option' today yesterday -1 -2 --date --full --limit --explain --json ;;
    pause) _values 'duration' 15m 30m 1h 2h --minutes --json ;;
    forget) _values 'duration' 5m 15m 30m 1h --minutes --json ;;
    config) _values 'option' --profile --idle-minutes --ollama --lmstudio --delete-after-analysis --blocked-apps --blocked-titles --agent --agent-timeout --api-fallback --fallback-models --endpoint --model --api-key --key-env --api-key-stdin --notifications --file --show-secrets --json ;;
    notion) _values 'subcommand' setup status check sync schedule disable ;;
    pending) _values 'option' --limit --prepare --json ;;
    completion) _values 'shell' zsh bash fish powershell ;;
    update) _values 'option' --check --force --source --remember --json ;;
    status) _values 'option' --verbose --json ;;
    analyze) _values 'option' --all --limit --retries --retry --allow-battery --batch --agent --json ;;
    web|ui) _values 'option' --addr --no-open ;;
  esac
}
compdef _daylog daylog
`

const bashCompletionScript = `# Install: eval "$(daylog completion bash)"
_daylog_completions() {
  local cur="${COMP_WORDS[COMP_CWORD]}"
  local prev="${COMP_WORDS[1]}"
  local cmds="start stop restart pause resume forget today yesterday report week month web ui status config notion pending analyze doctor agents update completion version help"
  if [[ ${COMP_CWORD} -eq 1 ]]; then
    COMPREPLY=( $(compgen -W "${cmds}" -- "${cur}") )
    return 0
  fi
  case "${prev}" in
    start) COMPREPLY=( $(compgen -W "--login --no-login --json" -- "${cur}") ) ;;
    report|week|month) COMPREPLY=( $(compgen -W "day week month yesterday --period --date --from --to --no-open --no-images --json" -- "${cur}") ) ;;
    today|yesterday) COMPREPLY=( $(compgen -W "today yesterday -1 -2 --date --full --limit --explain --json" -- "${cur}") ) ;;
    pause) COMPREPLY=( $(compgen -W "15m 30m 1h 2h --minutes --json" -- "${cur}") ) ;;
    forget) COMPREPLY=( $(compgen -W "5m 15m 30m 1h --minutes --json" -- "${cur}") ) ;;
    config) COMPREPLY=( $(compgen -W "--profile --idle-minutes --ollama --lmstudio --delete-after-analysis --blocked-apps --blocked-titles --agent --agent-timeout --api-fallback --fallback-models --endpoint --model --api-key --key-env --api-key-stdin --notifications --file --show-secrets --json" -- "${cur}") ) ;;
    notion) COMPREPLY=( $(compgen -W "setup status check sync schedule disable" -- "${cur}") ) ;;
    pending) COMPREPLY=( $(compgen -W "--limit --prepare --json" -- "${cur}") ) ;;
    analyze) COMPREPLY=( $(compgen -W "--all --limit --retries --retry --allow-battery --batch --agent --json" -- "${cur}") ) ;;
    completion) COMPREPLY=( $(compgen -W "zsh bash fish powershell" -- "${cur}") ) ;;
    update) COMPREPLY=( $(compgen -W "--check --force --source --remember --json" -- "${cur}") ) ;;
    status) COMPREPLY=( $(compgen -W "--verbose --json" -- "${cur}") ) ;;
    web|ui) COMPREPLY=( $(compgen -W "--addr --no-open" -- "${cur}") ) ;;
  esac
}
complete -F _daylog_completions daylog
`

const fishCompletionScript = `# Install: daylog completion fish > ~/.config/fish/completions/daylog.fish
complete -c daylog -f
complete -c daylog -n "__fish_use_subcommand" -a "start" -d "开始记录"
complete -c daylog -n "__fish_use_subcommand" -a "stop" -d "停止记录"
complete -c daylog -n "__fish_use_subcommand" -a "restart" -d "停止并重启后台"
complete -c daylog -n "__fish_use_subcommand" -a "pause" -d "暂停记录（如 30m）"
complete -c daylog -n "__fish_use_subcommand" -a "resume" -d "恢复记录"
complete -c daylog -n "__fish_use_subcommand" -a "forget" -d "清理最近记录（如 15m）"
complete -c daylog -n "__fish_use_subcommand" -a "today" -d "查看今天活动"
complete -c daylog -n "__fish_use_subcommand" -a "yesterday" -d "查看昨天活动"
complete -c daylog -n "__fish_use_subcommand" -a "report" -d "打开日/周/月报告"
complete -c daylog -n "__fish_use_subcommand" -a "week" -d "打开本周报告"
complete -c daylog -n "__fish_use_subcommand" -a "month" -d "打开本月报告"
complete -c daylog -n "__fish_use_subcommand" -a "web" -d "打开本地可视化控制台"
complete -c daylog -n "__fish_use_subcommand" -a "ui" -d "打开本地可视化控制台"
complete -c daylog -n "__fish_use_subcommand" -a "status" -d "查看运行状态"
complete -c daylog -n "__fish_use_subcommand" -a "config" -d "查看或修改配置"
complete -c daylog -n "__fish_use_subcommand" -a "notion" -d "Notion 自动同步"
complete -c daylog -n "__fish_use_subcommand" -a "pending" -d "查看待整理队列"
complete -c daylog -n "__fish_use_subcommand" -a "analyze" -d "整理待处理记录"
complete -c daylog -n "__fish_use_subcommand" -a "doctor" -d "检查运行环境"
complete -c daylog -n "__fish_use_subcommand" -a "agents" -d "查看本机 Agent 状态"
complete -c daylog -n "__fish_use_subcommand" -a "update" -d "检查或安装更新"
complete -c daylog -n "__fish_use_subcommand" -a "completion" -d "生成补全脚本"
complete -c daylog -n "__fish_use_subcommand" -a "version" -d "查看当前版本"
complete -c daylog -n "__fish_use_subcommand" -a "help" -d "查看命令帮助"
complete -c daylog -n "__fish_seen_subcommand_from completion" -a "zsh bash fish powershell"
complete -c daylog -n "__fish_seen_subcommand_from report" -a "day week month yesterday --period --date --from --to --no-open --no-images --json"
complete -c daylog -n "__fish_seen_subcommand_from notion" -a "setup status check sync schedule disable"
complete -c daylog -n "__fish_seen_subcommand_from analyze" -a "--all --limit --retries --retry --allow-battery --batch --agent --json"
complete -c daylog -n "__fish_seen_subcommand_from pause" -a "15m 30m 1h 2h --minutes --json"
complete -c daylog -n "__fish_seen_subcommand_from forget" -a "5m 15m 30m 1h --minutes --json"
complete -c daylog -n "__fish_seen_subcommand_from update" -a "--check --force --source --remember --json"
`

const powershellCompletionScript = `# Install: daylog completion powershell | Out-String | Invoke-Expression
Register-ArgumentCompleter -Native -CommandName daylog -ScriptBlock {
  param($wordToComplete, $commandAst, $cursorPosition)
  $elements = @($commandAst.CommandElements | ForEach-Object { $_.Extent.Text })
  $cmds = @('start','stop','restart','pause','resume','forget','today','yesterday','report','week','month','web','ui','status','config','notion','pending','analyze','doctor','agents','update','completion','version','help')
  $subs = @{
    start = @('--login','--no-login','--json')
    report = @('day','week','month','yesterday','--period','--date','--from','--to','--no-open','--no-images','--json')
    today = @('today','yesterday','-1','-2','--date','--full','--limit','--explain','--json')
    pause = @('15m','30m','1h','2h','--minutes','--json')
    forget = @('5m','15m','30m','1h','--minutes','--json')
    config = @('--profile','--idle-minutes','--ollama','--lmstudio','--delete-after-analysis','--blocked-apps','--blocked-titles','--agent','--agent-timeout','--api-fallback','--fallback-models','--endpoint','--model','--api-key','--key-env','--api-key-stdin','--notifications','--file','--show-secrets','--json')
    notion = @('setup','status','check','sync','schedule','disable')
    pending = @('--limit','--prepare','--json')
    analyze = @('--all','--limit','--retries','--retry','--allow-battery','--batch','--agent','--json')
    completion = @('zsh','bash','fish','powershell')
    update = @('--check','--force','--source','--remember','--json')
    status = @('--verbose','--json')
    web = @('--addr','--no-open')
    ui = @('--addr','--no-open')
  }
  $candidates = $cmds
  if ($elements.Count -ge 2 -and ($elements.Count -gt 2 -or $wordToComplete -eq '')) {
    $sub = $elements[1]
    if ($subs.ContainsKey($sub)) { $candidates = $subs[$sub] } else { $candidates = @() }
  }
  $candidates | Where-Object { $_ -like "$wordToComplete*" } | ForEach-Object {
    [System.Management.Automation.CompletionResult]::new($_, $_, 'ParameterValue', $_)
  }
}
`
