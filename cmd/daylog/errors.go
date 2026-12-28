package main

import (
	"context"
	"daylog/internal/journal"
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode"
)

type commandError struct {
	cause   error
	message string
	code    string
}

func (e *commandError) Error() string { return e.message }
func (e *commandError) Unwrap() error { return e.cause }

// Keep library errors available to callers while presenting a stable Chinese
// explanation. Provider responses stay in the private analysis log.
func explainError(err error) error {
	if err == nil {
		return nil
	}
	var explained *commandError
	if errors.As(err, &explained) {
		return err
	}
	message := err.Error()
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		message = "操作超时；请检查网络和 Agent 状态后重试"
	case errors.Is(err, context.Canceled):
		message = "操作已取消，已有记录仍保留"
	case strings.HasPrefix(message, "flag provided but not defined: "):
		message = "未知选项：" + readable(strings.TrimPrefix(message, "flag provided but not defined: ")) + "；使用 daylog help --advanced 查看用法"
	case strings.HasPrefix(message, "flag needs an argument: "):
		message = "选项缺少参数：" + readable(strings.TrimPrefix(message, "flag needs an argument: "))
	case strings.HasPrefix(message, "invalid value "):
		message = "选项的值无效；请检查数字、布尔值或使用 daylog help --advanced 查看用法"
	case message == "--data needs a directory":
		message = "--data 后需要指定数据目录"
	case message == "Daylog is not running":
		message = "Daylog 后台当前未运行，请先运行 daylog start"
	case strings.Contains(message, "analysis paused by power policy"):
		message = "当前电源策略暂缓自动整理（电池/低电量模式）；如需强制执行请加上 --allow-battery"
	case strings.Contains(message, "endpoint requires HTTPS"):
		message = "API 地址必须使用 HTTPS（本机回环地址 localhost / 127.0.0.1 除外）"
	case strings.Contains(message, "endpoint must be a full URL"):
		message = "API 地址格式无效：须为完整 URL，且不能包含用户名、查询参数或锚点"
	case strings.Contains(message, "update source requires HTTPS") || strings.Contains(message, "update source must be a clean URL"):
		message = "更新源地址无效：须为干净的 HTTPS URL（本机测试允许回环地址）"
	case strings.Contains(message, "theme must be dark or light"):
		message = "主题仅支持 dark 或 light"
	case strings.Contains(message, "interval must be 10..600 seconds"):
		message = "截图参数无效：采样间隔须为 10–600 秒，图像高度 360–1080 px，JPEG 质量 30–90"
	case strings.Contains(message, "idle threshold must be 0"):
		message = "空闲暂停阈值须为 0（关闭）或不少于 60 秒"
	case strings.Contains(message, "invalid save interval, heartbeat or change threshold"):
		message = "保存间隔、心跳间隔或变化阈值无效（最小保存间隔须 ≥ 采样间隔，心跳间隔须 ≥ 最小保存间隔，变化阈值须在 0–1 之间）"
	case strings.Contains(message, "invalid batch or storage bounds"):
		message = "分段或存储参数超出有效范围（分段 300–3600 秒，单段最多 1–12 张，原图保留 1–30 天，存储上限 ≥ 8 MB，待整理上限 1–256 段）"
	case strings.Contains(message, "target images must be 1..max_images"):
		message = "图片配额超出有效范围（单段目标图片须为 1–单段上限且 ≤ 12，观察间隔 30–600 秒，每日图片上限 1–3072 张）"
	case strings.Contains(message, "AI daily request budget must be 1..1024"):
		message = "每日 AI 请求额度须为 1–1024 次"
	case strings.Contains(message, "diagnostic retention must be 1..30 days"):
		message = "诊断日志保留天数须为 1–30 天，大小上限须为 1–256 MB"
	case strings.Contains(message, "report retention must be 7..3650 days"):
		message = "日记保留天数须为 7–3650 天"
	case strings.Contains(message, "agent effort must be inherit"):
		message = "Agent 思考强度仅支持 inherit、low、medium 或 high"
	case strings.Contains(message, "invalid power policy"):
		message = "电源策略无效（电池间隔须 ≥ 采样间隔，低电量间隔须 ≥ 电池间隔且 ≤ 1800 秒，低电暂停阈值须为 5–50%）"
	case strings.Contains(message, "at most four fallback API models allowed"):
		message = "备选 API 模型最多填写 4 个"
	case strings.Contains(message, "fallback model cannot be empty"):
		message = "备选 API 模型名称不能为空"
	case strings.Contains(message, "invalid key environment variable name"):
		message = "密钥环境变量名格式无效"
	case strings.Contains(message, "AI model is required"):
		message = "启用自定义 API 时必须填写模型名称（--model）"
	case strings.Contains(message, "unknown agent name"):
		message = "包含不支持的本机 Agent 名称；支持：" + strings.Join(journal.SupportedAgents(), ", ")
	case strings.Contains(message, "invalid agent timeout or order"):
		message = "Agent 超时或顺序配置无效（超时须为 10–600 秒）"
	case strings.Contains(message, "limit must be 1..256"):
		message = "--limit 须在 1–256 之间"
	case strings.Contains(message, "data directory must be user-only") || strings.Contains(message, "data directory must be a private directory (0700)"):
		message = "数据目录权限过宽；请限制为仅当前用户可读写（chmod 700）"
	default:
		for _, r := range message {
			if unicode.Is(unicode.Han, r) {
				return err
			}
		}
		var path *os.PathError
		if errors.As(err, &path) {
			message = "无法访问文件：" + readable(path.Path) + "；请检查路径和文件权限"
		} else if len(message) <= 180 && !strings.ContainsAny(message, "\r\n") {
			// Preserve concise, actionable library validation errors instead of erasing them.
			message = "操作未完成：" + readable(message)
		} else {
			message = "操作未完成；请检查命令参数与运行环境，使用 daylog help --advanced 查看用法"
		}
	}
	return &commandError{cause: err, message: message, code: "command_failed"}
}

var commands = []string{"start", "restart", "stop", "status", "today", "yesterday", "report", "week", "month", "web", "ui", "open", "config", "doctor", "permission", "windows", "agents", "pending", "analyze", "pause", "resume", "forget", "init", "run", "commit", "auth", "service", "update", "completion", "version", "prompt", "notion"}

func unknownCommand(name string) error {
	best, score := "", 3
	for _, command := range commands {
		if distance := editDistance(name, command); distance < score {
			best, score = command, distance
		}
	}
	if best != "" {
		return fmt.Errorf("未知命令 %q；是否想输入 daylog %s？用 daylog -h 查看帮助", readable(name), best)
	}
	return fmt.Errorf("未知命令 %q；用 daylog -h 查看帮助", readable(name))
}

func editDistance(a, b string) int {
	x, y := []rune(a), []rune(b)
	row := make([]int, len(y)+1)
	for j := range row {
		row[j] = j
	}
	for i, r := range x {
		previous := row[0]
		row[0] = i + 1
		for j, s := range y {
			old, cost := row[j+1], 0
			if r != s {
				cost = 1
			}
			row[j+1] = min(row[j+1]+1, row[j]+1, previous+cost)
			previous = old
		}
	}
	return row[len(y)]
}
