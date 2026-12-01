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
	case strings.Contains(message, "AI model is required"):
		message = "启用自定义 API 时必须填写模型名称（--model）"
	case strings.Contains(message, "unknown agent name"):
		message = "包含不支持的本机 Agent 名称；支持：" + strings.Join(journal.SupportedAgents(), ", ")
	case strings.Contains(message, "invalid agent timeout or order"):
		message = "Agent 超时或顺序配置无效（超时须为 10–600 秒）"
	case strings.Contains(message, "limit must be 1..256"):
		message = "--limit 须在 1–256 之间"
	case strings.Contains(message, "data directory must be user-only"):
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
