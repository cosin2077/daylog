package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"daylog/internal/journal"
)

const configHelp = `Daylog — 配置

默认自动使用本机 Agent，不需要额外配置。

  daylog config --notifications=false
      关闭系统失败通知；status、报告和日志仍显示失败信息
  daylog config --profile balanced|battery|detailed
      选择均衡、省电或精细档；不改变模型和隐私设置
  daylog config --idle-minutes 20
      连续无键鼠输入满20分钟后按离开处理；0 表示不启用此判断
  daylog config --delete-after-analysis=true
      分析完成后立即删除本地原始截图（分析完即焚）
  daylog config --blocked-apps default|应用1,应用2
      设置不截屏的应用列表（default 恢复默认密码管理器黑名单，空字符串清空）
  daylog config --blocked-titles default|词1,词2
      设置不截屏的窗口标题关键词（default 恢复默认无痕/密码词表，空字符串清空）
  daylog config --ollama qwen2.5vl:7b
      一键接入本机 Ollama 视觉模型（100% 本地分析，截图不出本机）
  daylog config --lmstudio MODEL
      一键接入本机 LM Studio 视觉模型（100% 本地分析，截图不出本机）
  daylog config
      查看中文配置概览（隐藏密钥内容）
  daylog config --json
      查看 JSON 配置（密钥打码）
  daylog config --json --show-secrets
      显式导出完整配置，包含密钥；仅在确需迁移或诊断时使用
  daylog config --endpoint https://api.example.com/v1/chat/completions --model MODEL --api-key KEY
      使用支持图片的 OpenAI-compatible Chat Completions API
  daylog config --api-key KEY
      将明文 API Key 保存到 config.json 的 ai.api_key
  daylog config --api-key-stdin
      从标准输入接收 API Key，保存到系统凭据存储（macOS 钥匙串 / Windows 凭据管理器），不回显
  daylog config --key-env MY_API_KEY
      改用指定环境变量中的密钥
  daylog config --agent auto
      切回默认本机 Agent（claude,codex,hermes,pi）；可用 --agent 指定优先顺序（含 grok,antigravity）
  daylog config --agent-timeout 240
      设置单次 Agent 调用时限（10–600 秒，默认 180 秒）；不改变模型或顺序
  daylog config --api-fallback --fallback-models MODEL2
      本机 Agent 全部失败后才使用已配置 API，主模型失败再试备用模型

也可直接编辑 ~/.daylog/config.json，或用 --file FILE 导入完整配置。
JSON 支持 ai.api_key 明文密钥；环境变量和系统凭据存储也可选。
密钥读取顺序：ai.api_key → key_env 指定的环境变量 → 系统凭据存储。
--file - 与 --api-key-stdin 不能同时使用。
正在记录时，修改配置会自动热重载生效；若热重载未连接，可用 daylog restart 应用。
`

func configure(s *journal.Store, args []string, stdin io.Reader, stdout io.Writer, setSecret func(string) error) error {
	f := flags("config")
	notifications := f.Bool("notifications", true, "enable system notifications for persistent analysis failures")
	deleteAfterAnalysis := f.Bool("delete-after-analysis", false, "immediately delete raw screenshots after a batch is analyzed")
	blockedApps := f.String("blocked-apps", "", "comma-separated blocked apps, default, or empty to clear")
	blockedTitles := f.String("blocked-titles", "", "comma-separated blocked window title keywords, default, or empty to clear")
	ollamaModel := f.String("ollama", "", "use local Ollama vision model (screenshots never leave this machine)")
	lmStudioModel := f.String("lmstudio", "", "use local LM Studio vision model (screenshots never leave this machine)")
	profile := f.String("profile", "", "balanced, battery or detailed")
	idleMinutes := f.Int("idle-minutes", 20, "minutes without input before away, 0 disables, 1..1440")
	file := f.String("file", "", "complete JSON config file or stdin")
	endpoint := f.String("endpoint", "", "full Chat Completions endpoint")
	model := f.String("model", "", "vision model name")
	plainKey := f.String("api-key", "", "plain API key saved in config.json")
	keyEnv := f.String("key-env", "", "API key environment variable name")
	keyStdin := f.Bool("api-key-stdin", false, "read API key from stdin into Keychain")
	agent := f.String("agent", "", "auto or comma-separated agent order")
	agentTimeout := f.Int("agent-timeout", 0, "per-agent timeout in seconds, 10..600")
	apiFallback := f.Bool("api-fallback", false, "try configured API after local agents fail")
	fallbackModels := f.String("fallback-models", "", "comma-separated fallback API models")
	asJSON := f.Bool("json", false, "JSON output after editing")
	showSecrets := f.Bool("show-secrets", false, "explicitly include secrets in JSON export")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("用法：daylog config -h")
	}
	if *showSecrets && !*asJSON {
		return errors.New("完整配置导出请同时使用 --json --show-secrets")
	}
	changed := map[string]bool{}
	f.Visit(func(v *flag.Flag) { changed[v.Name] = true })
	customAPI := changed["endpoint"] || changed["model"]
	localPreset := changed["ollama"] || changed["lmstudio"]
	if changed["ollama"] && changed["lmstudio"] {
		return errors.New("--ollama 和 --lmstudio 不能同时指定")
	}
	if localPreset && (changed["agent"] || customAPI || *apiFallback) {
		return errors.New("本地模型预设不能与 --agent、--endpoint、--model 或 --api-fallback 同时使用")
	}
	if changed["agent"] && !*apiFallback && (customAPI || *keyStdin || changed["key-env"] || changed["api-key"]) {
		return errors.New("请分别配置自定义 API 或选择本机 Agent，不要同时指定两者")
	}
	if *file == "-" && *keyStdin {
		return errors.New("配置 JSON 和 API Key 不能共用标准输入")
	}
	if *keyStdin && (changed["api-key"] || changed["key-env"]) {
		return errors.New("--api-key-stdin 不能与 --api-key 或 --key-env 同时使用")
	}
	c := journal.DefaultConfig()
	if *file != "" {
		input := stdin
		if *file != "-" {
			opened, err := os.Open(*file)
			if err != nil {
				return err
			}
			defer opened.Close()
			input = opened
		}
		d := json.NewDecoder(io.LimitReader(input, 65536))
		d.DisallowUnknownFields()
		if err := d.Decode(&c); err != nil {
			return errors.New("配置 JSON 无效，请检查字段和语法")
		}
		var extra any
		if d.Decode(&extra) != io.EOF {
			return errors.New("配置 JSON 含多余内容")
		}
	} else {
		var err error
		c, err = journal.ReadConfig(s.Root)
		if err != nil {
			return err
		}
	}
	if changed["notifications"] {
		c.Diagnostics.FailureNotifications = *notifications
	}
	if changed["delete-after-analysis"] {
		c.DeleteAfterAnalysis = *deleteAfterAnalysis
	}
	if changed["blocked-apps"] {
		c.BlockedApps = parsePrivacyList(*blockedApps, journal.DefaultBlockedApps())
	}
	if changed["blocked-titles"] {
		c.BlockedTitleKeywords = parsePrivacyList(*blockedTitles, journal.DefaultBlockedTitleKeywords())
	}
	if changed["ollama"] {
		modelName := strings.TrimSpace(*ollamaModel)
		if modelName == "" {
			return errors.New("--ollama 需要指定本地视觉模型名称，例如 qwen2.5vl:7b")
		}
		c.AI.Enabled = true
		c.AI.Endpoint = journal.OllamaDefaultEndpoint
		c.AI.Model = modelName
		c.AI.FallbackAfterAgents = false
		c.Agent.Enabled = false
	}
	if changed["lmstudio"] {
		modelName := strings.TrimSpace(*lmStudioModel)
		if modelName == "" {
			return errors.New("--lmstudio 需要指定本地视觉模型名称")
		}
		c.AI.Enabled = true
		c.AI.Endpoint = journal.LMStudioDefaultEndpoint
		c.AI.Model = modelName
		c.AI.FallbackAfterAgents = false
		c.Agent.Enabled = false
	}
	if changed["idle-minutes"] {
		if *idleMinutes < 0 || *idleMinutes > 1440 {
			return errors.New("无输入阈值必须为 0–1440 分钟；0 表示关闭")
		}
		c.IdleSeconds = *idleMinutes * 60
	}
	if changed["agent-timeout"] {
		if *agentTimeout < 10 || *agentTimeout > 600 {
			return errors.New("Agent 调用时限必须为 10–600 秒")
		}
		c.Agent.TimeoutSeconds = *agentTimeout
	}
	if changed["profile"] {
		if err := c.ApplyProfile(*profile); err != nil {
			return err
		}
	}
	if changed["endpoint"] {
		c.AI.Endpoint = strings.TrimSpace(*endpoint)
	}
	if changed["model"] {
		c.AI.Model = strings.TrimSpace(*model)
	}
	if changed["key-env"] {
		c.AI.KeyEnv = strings.TrimSpace(*keyEnv)
		c.AI.APIKey = ""
	}
	if changed["api-key"] {
		c.AI.APIKey = strings.TrimSpace(*plainKey)
	}
	if customAPI {
		c.AI.Enabled = true
	}
	if changed["agent"] {
		if *agent == "auto" {
			c.Agent.Order = journal.DefaultConfig().Agent.Order
		} else {
			c.Agent.Order = nil
			for _, name := range strings.Split(*agent, ",") {
				name = strings.TrimSpace(name)
				if !journal.IsSupportedAgent(name) {
					return errors.New("agent 只能为 auto 或 " + strings.Join(journal.SupportedAgents(), ",") + " 的顺序列表")
				}
				c.Agent.Order = append(c.Agent.Order, name)
			}
		}
		c.Agent.Enabled = true
		c.AI.Enabled = false
	}
	if changed["api-fallback"] {
		c.AI.FallbackAfterAgents = *apiFallback
		if *apiFallback {
			c.AI.Enabled = true
			c.Agent.Enabled = true
		}
	}
	if changed["fallback-models"] {
		c.AI.FallbackModels = nil
		if strings.TrimSpace(*fallbackModels) != "" {
			for _, model := range strings.Split(*fallbackModels, ",") {
				c.AI.FallbackModels = append(c.AI.FallbackModels, strings.TrimSpace(model))
			}
		}
	}
	if c.AI.APIKey == "<REDACTED>" {
		if *file == "" {
			return errors.New("不能将打码占位符保存为密钥")
		}
		current, err := journal.ReadConfig(s.Root)
		if err != nil {
			return err
		}
		c.AI.APIKey = current.AI.APIKey
	}
	if err := c.Validate(); err != nil {
		return err
	}
	if *keyStdin {
		data, err := io.ReadAll(io.LimitReader(stdin, 16385))
		if err != nil {
			return err
		}
		key := strings.TrimSpace(string(data))
		if key == "" || len(key) > 16384 || strings.ContainsAny(key, "\x00\r\n") {
			return errors.New("API Key 必须是非空单行文本，且不得超过 16 KiB")
		}
		if err = setSecret(key); err != nil {
			return err
		}
		c.AI.APIKey = ""
		c.AI.KeyEnv = ""
	}
	edited := changed["idle-minutes"] || changed["notifications"] || changed["delete-after-analysis"] || changed["blocked-apps"] || changed["blocked-titles"] || localPreset || changed["agent-timeout"] || changed["api-fallback"] || changed["fallback-models"] || changed["profile"] || *file != "" || customAPI || changed["key-env"] || changed["agent"] || changed["api-key"] || *keyStdin
	if edited {
		if err := journal.WriteJSON(filepath.Join(s.Root, "config.json"), c); err != nil {
			return err
		}
	}
	if *asJSON {
		if !*showSecrets && c.AI.APIKey != "" {
			c.AI.APIKey = "<REDACTED>"
		}
		return json.NewEncoder(stdout).Encode(c)
	}
	if !edited {
		writeConfig(stdout, s.Root, c)
		return nil
	}
	if edited {
		fmt.Fprintln(stdout, "已保存配置："+filepath.Join(s.Root, "config.json"))
	}
	if *keyStdin {
		fmt.Fprintln(stdout, "API Key 已保存到系统凭据存储。")
	}
	if _, err := journal.SendControl(s.Root, journal.Control{Op: "reload"}); err == nil {
		fmt.Fprintln(stdout, "已热重载配置并实时生效。")
	} else if _, err := journal.SendControl(s.Root, journal.Control{Op: "status"}); err == nil {
		fmt.Fprintln(stdout, "执行 daylog restart 应用配置；保留暂停与登录自启设置。")
	}
	return nil
}

func parsePrivacyList(raw string, defaults []string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return []string{}
	}
	if strings.EqualFold(trimmed, "default") {
		return append([]string{}, defaults...)
	}
	out := []string{}
	seen := map[string]bool{}
	for _, item := range strings.Split(trimmed, ",") {
		item = strings.TrimSpace(item)
		if item == "" || seen[strings.ToLower(item)] {
			continue
		}
		seen[strings.ToLower(item)] = true
		out = append(out, item)
	}
	return out
}
