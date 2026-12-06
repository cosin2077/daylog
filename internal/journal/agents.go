package journal

import (
	"bytes"
	"context"
	"daylog/internal/platform"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var ansiEscapePattern = regexp.MustCompile(`\x1b(?:\[[0-9;?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[@-Z\\-_])`)

type AgentInfo struct {
	Name      string `json:"name"`
	Path      string `json:"path,omitempty"`
	Installed bool   `json:"installed"`
	Supported bool   `json:"supported"`
	OptIn     bool   `json:"opt_in,omitempty"`
	Reason    string `json:"reason"`
}

// defaultAgentOrder contains only tool-free / read-only sandboxed agents that
// are safe to run automatically on arbitrary screen captures.
var defaultAgentOrder = []string{"claude", "codex", "hermes", "pi"}

// supportedAgentNames includes both default auto-run agents and opt-in agents
// (grok, antigravity) that require a file-reading tool to inspect screenshots.
var supportedAgentNames = []string{"claude", "codex", "hermes", "pi", "grok", "antigravity"}

// DefaultAgentOrder returns a fresh slice of default auto-invoked agent names.
func DefaultAgentOrder() []string {
	out := make([]string, len(defaultAgentOrder))
	copy(out, defaultAgentOrder)
	return out
}

// SupportedAgents returns a fresh slice of all supported local CLI agent names.
func SupportedAgents() []string {
	out := make([]string, len(supportedAgentNames))
	copy(out, supportedAgentNames)
	return out
}

// IsOptInAgent reports whether name requires explicit user opt-in because it
// uses a file-read tool to inspect local screenshots.
func IsOptInAgent(name string) bool {
	return name == "grok" || name == "antigravity"
}

// IsSupportedAgent reports whether name is a supported local CLI agent.
func IsSupportedAgent(name string) bool {
	for _, candidate := range supportedAgentNames {
		if name == candidate {
			return true
		}
	}
	return false
}

func Agents() []AgentInfo {
	out := []AgentInfo{}
	for _, name := range supportedAgentNames {
		info := AgentInfo{Name: name, OptIn: IsOptInAgent(name), Reason: "not_installed"}
		path, err := agentPath(name)
		if err == nil {
			info.Path = path
			info.Installed = true
			info.Supported = true
			info.Reason = "CLI_detected_auth_and_vision_not_verified"
		}
		out = append(out, info)
	}
	return out
}

// AgentTestResult reports a live connectivity and auth probe for one local agent.
type AgentTestResult struct {
	OK               bool     `json:"ok"`
	Agent            string   `json:"agent"`
	Path             string   `json:"path,omitempty"`
	ElapsedMS        int64    `json:"elapsed_ms"`
	InheritedEnvKeys []string `json:"inherited_env_keys,omitempty"`
	Detail           string   `json:"detail"`
}

// TestAgent runs a fast, real headless probe against a single local agent using
// the exact same login-environment inheritance and command wrapper used during
// batch analysis, returning a sanitized status and error excerpt.
func TestAgent(ctx context.Context, name string, inheritLoginEnv bool) AgentTestResult {
	res := AgentTestResult{Agent: name}
	path, err := agentPath(name)
	if err != nil {
		res.Detail = "未检测到已安装的 " + name + " 命令"
		return res
	}
	res.Path = path
	if !IsSupportedAgent(name) {
		res.Detail = name + " 目前不受支持"
		return res
	}

	probeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	dir, err := os.MkdirTemp("", "daylog-agent-test-*")
	if err != nil {
		res.Detail = "创建临时测试目录失败：" + err.Error()
		return res
	}
	defer os.RemoveAll(dir)

	var args []string
	var input []byte
	switch name {
	case "claude":
		args = []string{"--print", "--tools", "", "--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`, "--disable-slash-commands", "--no-session-persistence", "--settings", `{"disableAllHooks":true}`, "--max-turns", "1", "Reply with OK"}
	case "codex":
		args = []string{"exec", "--ephemeral", "--skip-git-repo-check", "--sandbox", "read-only", "--color", "never", "-"}
		input = []byte("Reply with OK")
	case "hermes":
		args = []string{"chat", "--query-file", "-", "--oneshot", "--quiet", "--max-turns", "1", "--ignore-rules", "--source", "tool"}
		input = []byte("Reply with OK")
	case "grok":
		args = []string{"-p", "Reply with OK", "--output-format", "json", "--max-turns", "1", "--no-memory", "--no-subagents", "--no-plan", "--disable-web-search", "--tools", ""}
	case "antigravity":
		args = []string{"--output-format", "json", "--disable-slash-commands", "-p=Reply with OK"}
	case "pi":
		args = []string{"-p", "--mode", "json", "--no-tools", "--no-extensions", "--no-skills", "--no-prompt-templates", "--no-themes", "--no-context-files", "--no-mcp", "--no-session", "--thinking", "low"}
		input = []byte("Reply with OK\n")
	}
	cmd, cmdErr := imageAgentCommand(probeCtx, name, path, args)
	if cmdErr != nil {
		res.Detail = "构建启动命令失败：" + cmdErr.Error()
		return res
	}
	cmd.Dir = dir
	home, _ := os.UserHomeDir()
	baseEnv := os.Environ()
	env := baseEnv
	if inheritLoginEnv {
		env = loginAgentEnvironment(probeCtx, name, baseEnv)
		baseKeys := map[string]string{}
		for _, kv := range baseEnv {
			if k, v, ok := strings.Cut(kv, "="); ok {
				baseKeys[strings.ToUpper(k)] = v
			}
		}
		for _, kv := range env {
			if k, v, ok := strings.Cut(kv, "="); ok && v != "" && agentEnvironmentVariable(name, k) {
				if baseKeys[strings.ToUpper(k)] == "" {
					res.InheritedEnvKeys = append(res.InheritedEnvKeys, k)
				}
			}
		}
	}
	cmd.Env = mergeEnvPath(env, extraAgentPathDirs(home))
	if len(input) > 0 {
		cmd.Stdin = bytes.NewReader(input)
	}
	cmd.WaitDelay = 2 * time.Second
	stdout := &cappedBuffer{max: 64 << 10}
	stderr := &tailBuffer{max: 8 << 10}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	started := time.Now()
	callErr := platform.RunProcess(cmd)
	res.ElapsedMS = time.Since(started).Milliseconds()

	secrets := environmentSecrets(env)
	outText := strings.TrimSpace(string(stdout.Bytes()))
	errText := strings.TrimSpace(stderr.String())
	excerpt := firstMeaningfulLine(errText)
	if excerpt == "" {
		excerpt = firstMeaningfulLine(outText)
	}
	excerpt = redact(excerpt, secrets)
	if runes := []rune(excerpt); len(runes) > 180 {
		excerpt = string(runes[:180]) + "…"
	}
	if callErr != nil {
		if probeCtx.Err() == context.DeadlineExceeded {
			res.Detail = "调用超时（30s），请检查网络或代理设置"
			return res
		}
		if excerpt != "" {
			res.Detail = "执行失败：" + excerpt
		} else {
			res.Detail = "执行失败：" + callErr.Error()
		}
		return res
	}
	res.OK = true
	res.Detail = "响应正常"
	if len(res.InheritedEnvKeys) > 0 {
		res.Detail += " · 已继承环境变量：" + strings.Join(res.InheritedEnvKeys, ", ")
	}
	return res
}

func stripANSI(raw string) string {
	return ansiEscapePattern.ReplaceAllString(raw, "")
}

func firstMeaningfulLine(raw string) string {
	cleaned := stripANSI(raw)
	for _, line := range strings.Split(strings.ReplaceAll(cleaned, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			return line
		}
	}
	return ""
}

func agentBinaryCandidates(name string) []string {
	if name == "antigravity" {
		return []string{"agy", "antigravity"}
	}
	return []string{name}
}

func extraAgentPathDirs(home string) []string {
	var dirs []string
	if home != "" {
		dirs = append(dirs, filepath.Join(home, ".local", "bin"), filepath.Join(home, ".bun", "bin"))
	}
	if platform.IsWindows {
		if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
			dirs = append(dirs, filepath.Join(appData, "npm"))
		}
		if home != "" {
			dirs = append(dirs, filepath.Join(home, "scoop", "shims"))
		}
		if localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localAppData != "" {
			dirs = append(dirs, filepath.Join(localAppData, "Programs"), filepath.Join(localAppData, "Microsoft", "WinGet", "Links"))
		}
	} else {
		dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin")
	}
	return dirs
}

func mergeEnvPath(env []string, extra []string) []string {
	if len(extra) == 0 {
		return env
	}
	sep := string(os.PathListSeparator)
	suffix := strings.Join(extra, sep)
	out := make([]string, 0, len(env)+1)
	found := false
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if ok && strings.EqualFold(k, "PATH") {
			if !found {
				if v != "" {
					out = append(out, k+"="+v+sep+suffix)
				} else {
					out = append(out, k+"="+suffix)
				}
				found = true
			}
			continue
		}
		out = append(out, kv)
	}
	if !found {
		base := os.Getenv("PATH")
		if base != "" {
			out = append(out, "PATH="+base+sep+suffix)
		} else {
			out = append(out, "PATH="+suffix)
		}
	}
	return out
}

func agentPath(name string) (string, error) {
	candidates := agentBinaryCandidates(name)
	if override, ok := os.LookupEnv("DAYLOG_AGENT_SEARCH_PATH"); ok {
		for _, cand := range candidates {
			for _, dir := range filepath.SplitList(override) {
				if path, err := findAgentInDir(dir, cand); err == nil {
					return path, nil
				}
			}
		}
		return "", exec.ErrNotFound
	}
	for _, cand := range candidates {
		if path, err := exec.LookPath(cand); err == nil {
			return path, nil
		}
	}
	home, _ := os.UserHomeDir()
	for _, cand := range candidates {
		for _, dir := range extraAgentPathDirs(home) {
			if path, err := findAgentInDir(dir, cand); err == nil {
				return path, nil
			}
		}
	}
	return "", exec.ErrNotFound
}

const reportSchema = `{"type":"object","additionalProperties":false,"required":["batch_id","cards"],"properties":{"batch_id":{"type":"string"},"cards":{"type":"array","minItems":1,"maxItems":8,"items":{"type":"object","additionalProperties":false,"required":["start","end","title","summary","category","evidence"],"properties":{"start":{"type":"string"},"end":{"type":"string"},"title":{"type":"string"},"summary":{"type":"string"},"category":{"type":"string"},"evidence":{"type":"array","minItems":1,"items":{"type":"string"}}}}}}}`

type cappedBuffer struct {
	bytes.Buffer
	max      int
	overflow bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > b.max {
		b.overflow = true
		return 0, errors.New("CLI output limit exceeded")
	}
	return b.Buffer.Write(p)
}

type AgentTrace struct {
	Response, Stderr, Kind string
	ExitCode               *int
	UpstreamRetries        int
	secrets                []string
}
type tailBuffer struct {
	data []byte
	max  int
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	n := len(p)
	b.data = append(b.data, p...)
	if len(b.data) > b.max {
		b.data = append([]byte(nil), b.data[len(b.data)-b.max:]...)
	}
	return n, nil
}
func (b *tailBuffer) String() string { return string(b.data) }

func parseAnalysis(b Batch, data []byte) (any, error) {
	if b.SchemaVersion == 2 {
		return decodeInterpretation(b, data)
	}
	return parseAgentReport(data)
}

// Images and prompts are private temporary inputs. Agent arguments never go
// through a shell; process groups bound timeout/stop to all descendants.
func runAgent(ctx context.Context, name, path, dir string, b Batch, images []string, timeout int, inheritLoginEnv bool, effort string) (trace AgentTrace, err error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	defer cancel()
	trace.Kind = "setup_error"
	meta := inputMetadata(b)
	prompt := instructionsForBatch(b) + "\n" + string(meta)
	var args []string
	var input []byte
	switch name {
	case "codex":
		schema := filepath.Join(dir, "schema.json")
		if err := os.WriteFile(schema, []byte(codexSchemaForBatch(b)), 0600); err != nil {
			return trace, err
		}
		args = []string{"exec", "--ephemeral", "--skip-git-repo-check", "--sandbox", "read-only", "--disable", "shell_tool", "--disable", "unified_exec", "--disable", "apps", "--disable", "browser_use", "--disable", "computer_use", "--disable", "multi_agent", "--disable", "code_mode_host", "--disable", "hooks", "--disable", "plugins", "--disable", "memories", "--disable", "skill_search", "--disable", "code_mode", "--config", "mcp_servers={}", "--output-schema", schema, "--output-last-message", filepath.Join(dir, "result.json"), "--color", "never"}
		if effort != "" && effort != "inherit" {
			args = append(args, "--config", `model_reasoning_effort="`+effort+`"`)
		}
		for _, image := range images {
			args = append(args, "--image", image)
		}
		args = append(args, "-")
		input = []byte(prompt)
	case "claude":
		args = []string{"--print", "--safe-mode", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--tools", "", "--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`, "--disable-slash-commands", "--no-session-persistence", "--settings", `{"disableAllHooks":true}`, "--max-turns", "1", "--system-prompt", "你是屏幕活动证据整理器。只根据附带截图和元数据返回指定结构的 JSON，不调用工具。"}
		if effort != "" && effort != "inherit" {
			args = append(args, "--effort", effort)
		}
		parts := []map[string]any{{"type": "text", "text": prompt}}
		for _, path := range images {
			data, err := os.ReadFile(path)
			if err != nil {
				return trace, err
			}
			parts = append(parts, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/jpeg", "data": base64.StdEncoding.EncodeToString(data)}})
		}
		event := map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": parts}}
		input, _ = json.Marshal(event)
		input = append(input, '\n')
	case "hermes":
		collage := filepath.Join(dir, "collage.jpg")
		if err := contactSheet(images, collage); err != nil {
			return trace, err
		}
		prompt += "\n附图按行排列，每行最多两张：第 i 张对应 frames[i]。拼图只用于本批次视觉输入。"
		args = []string{"chat", "--query-file", "-", "--oneshot", "--quiet", "--format", "stream-json", "--image", collage, "--max-turns", "1", "--run-budget", fmt.Sprint(timeout), "--ignore-rules", "--source", "tool"}
		if effort != "" && effort != "inherit" {
			args = append(args, "--reasoning", effort)
		}
		input = []byte(prompt)
	case "grok":
		collage := filepath.Join(dir, "collage.jpg")
		if err := contactSheet(images, collage); err != nil {
			return trace, err
		}
		grokPrompt := prompt + "\n请先读取以下本地拼图文件：" + collage + "\n附图按行排列，每行最多两张：第 i 张对应 frames[i]。拼图只用于本批次视觉输入。只输出最终 JSON。"
		promptFile := filepath.Join(dir, "prompt.txt")
		if err := os.WriteFile(promptFile, []byte(grokPrompt), 0600); err != nil {
			return trace, err
		}
		args = []string{"--prompt-file", promptFile, "--output-format", "json", "--cwd", dir, "--always-approve", "--max-turns", "4", "--no-memory", "--no-subagents", "--no-plan", "--disable-web-search", "--tools", "read_file", "--system-prompt-override", "你是屏幕活动证据整理器。先读取指定路径的截图拼图，再只根据截图和元数据返回指定结构的 JSON。"}
		if effort != "" && effort != "inherit" {
			args = append(args, "--reasoning-effort", effort)
		}
	case "antigravity":
		collage := filepath.Join(dir, "collage.jpg")
		if err := contactSheet(images, collage); err != nil {
			return trace, err
		}
		agyPrompt := prompt + "\n请先查看以下本地拼图文件：" + collage + "\n附图按行排列，每行最多两张：第 i 张对应 frames[i]。拼图只用于本批次视觉输入。只输出最终 JSON。"
		args = []string{"--input-format", "stream-json", "--output-format", "stream-json", "--disable-slash-commands", "--sandbox", "--dangerously-skip-permissions", "--add-dir", dir}
		if effort != "" && effort != "inherit" {
			args = append(args, "--effort", effort)
		}
		args = append(args, "-p=")
		event := map[string]any{
			"event": "user",
			"message": map[string]any{
				"role": "user",
				"content": []map[string]any{
					{"type": "text", "text": agyPrompt},
				},
			},
		}
		input, _ = json.Marshal(event)
		input = append(input, '\n')
	case "pi":
		args = []string{"-p", "--mode", "json", "--no-tools", "--no-extensions", "--no-skills", "--no-prompt-templates", "--no-themes", "--no-context-files", "--no-mcp", "--no-session", "--system-prompt", "你是屏幕活动证据整理器。只根据附带截图和元数据返回指定结构的 JSON，不调用工具。"}
		if effort != "" && effort != "inherit" {
			args = append(args, "--thinking", effort)
		}
		for _, imagePath := range images {
			args = append(args, "@"+imagePath)
		}
		input = []byte(prompt)
	default:
		return trace, errors.New("agent has no verified image adapter")
	}
	cmd, commandErr := imageAgentCommand(ctx, name, path, args)
	if commandErr != nil {
		return trace, commandErr
	}
	cmd.Dir = dir
	home, _ := os.UserHomeDir()
	env := os.Environ()
	if inheritLoginEnv {
		env = loginAgentEnvironment(ctx, name, env)
	}
	trace.secrets = environmentSecrets(env)
	if name == "codex" {
		credentialNames := codexCredentialNames(env)
		for _, pair := range env {
			k, v, ok := strings.Cut(pair, "=")
			if ok && (credentialNames[k] || credentialNames[strings.ToUpper(k)]) {
				trace.secrets = append(trace.secrets, v)
			}
		}
	}
	cmd.Env = mergeEnvPath(env, extraAgentPathDirs(home))
	cmd.Stdin = bytes.NewReader(input)
	cmd.WaitDelay = 2 * time.Second
	stdout := &cappedBuffer{max: 2 << 20}
	cmd.Stdout = stdout
	stderr := &tailBuffer{max: 16 << 10}
	cmd.Stderr = stderr
	callErr := platform.RunProcess(cmd)
	trace.Stderr = stderr.String()
	trace.Response = string(stdout.Bytes())
	result, resultKind, retries := "", "", 0
	if name != "codex" {
		result, resultKind, retries = agentEvents(name, stdout.Bytes())
	}
	trace.UpstreamRetries = retries
	if callErr != nil {
		trace.Kind = "cli_exit"
		var exit *exec.ExitError
		if errors.As(callErr, &exit) {
			code := exit.ExitCode()
			trace.ExitCode = &code
		}
		if stdout.overflow {
			trace.Kind = "output_limit"
		} else if ctx.Err() == context.DeadlineExceeded {
			trace.Kind = "timeout"
			if retries > 0 {
				trace.Kind = "upstream_timeout"
			}
		} else if ctx.Err() != nil {
			trace.Kind = "canceled"
		} else if resultKind == "agent_error" {
			trace.Kind = "agent_error"
		}
		return trace, fmt.Errorf("%s: %s", name, trace.Kind)
	}
	code := 0
	trace.ExitCode = &code
	trace.Kind = "missing_result"

	if name == "codex" {
		data, err := os.ReadFile(filepath.Join(dir, "result.json"))
		if err != nil || len(data) > 1<<20 {
			return trace, errors.New("agent result unavailable")
		}
		trace.Response = string(data)
		trace.Kind = ""
		return trace, nil
	}
	trace.Kind = resultKind
	if resultKind != "" {
		return trace, fmt.Errorf("%s: %s", name, resultKind)
	}
	trace.Response = result
	return trace, nil
}

func (s *Store) analyzeAgent(ctx context.Context, id string, c Config, selected string) error {
	if !c.Agent.Enabled && selected == "" {
		return errors.New("automatic agent analysis disabled")
	}
	b, err := s.PreviewAnalysis(id)
	if err != nil {
		return err
	}
	if !RetryReady(b, time.Now()) {
		return ErrRetryCooling
	}
	for _, f := range b.Frames {
		if MatchesBlockedApp(f.App, c.BlockedApps) {
			return &preparationError{"blocked_by_privacy_policy"}
		}
	}
	parent := filepath.Join(s.Root, "jobs")
	if err = os.MkdirAll(parent, 0700); err != nil {
		return &preparationError{"preparation_storage_failed"}
	}
	dir, err := os.MkdirTemp(parent, "analysis-")
	if err != nil {
		return &preparationError{"preparation_storage_failed"}
	}
	defer os.RemoveAll(dir)
	images := []string{}
	var total int
	for _, f := range b.Frames {
		data, err := s.analysisImage(ctx, f)
		if err != nil {
			return err
		}
		total += len(data)
		if total > 12<<20 {
			return &preparationError{"evidence_size_limit"}
		}
		copyPath := filepath.Join(dir, f.ID+".jpg")
		if err = s.saveJobImage(copyPath, data); err != nil {
			return &preparationError{"preparation_storage_failed"}
		}
		images = append(images, copyPath)
	}
	order := c.Agent.Order
	if selected != "" {
		order = []string{selected}
	}
	infos := map[string]AgentInfo{}
	for _, info := range Agents() {
		infos[info.Name] = info
	}
	attempted := false
	lastReason := "no_compatible_local_agent"
	for _, name := range order {
		info := infos[name]
		if !info.Installed || !info.Supported {
			continue
		}
		if !attempted {
			b, err = s.PrepareAnalysis(id)
			if err != nil {
				return err
			}
		}
		reserved, reserveErr := s.reserveAttempt(id, c, time.Now(), attempted)
		if reserveErr != nil {
			return reserveErr
		}
		attempted = true
		started := time.Now()
		requestID := ID(started)
		event := AnalysisLog{Event: "request", RequestID: requestID, BatchID: id, Source: "agent:" + name, Attempt: reserved.Attempts, Payload: map[string]any{"input": logPayload(b), "effort": c.Agent.Effort, "timeout_seconds": c.Agent.TimeoutSeconds}}
		secrets := environmentSecrets(os.Environ())
		s.LogAnalysis(c, event, secrets)
		trace, callErr := runAgent(ctx, name, info.Path, dir, b, images, c.Agent.TimeoutSeconds, c.Agent.InheritLoginEnv, c.Agent.Effort)
		event.Event = "response"
		event.Payload = nil
		event.ElapsedMS = time.Since(started).Milliseconds()
		event.Response = trace.Response
		event.Stderr = trace.Stderr
		event.ExitCode = trace.ExitCode
		event.ErrorKind = trace.Kind
		event.UpstreamRetries = trace.UpstreamRetries
		if callErr == nil {
			if _, parseErr := parseAnalysis(b, []byte(trace.Response)); parseErr != nil {
				callErr = parseErr
				event.ErrorKind = "invalid_json"
			} else if err = s.CommitAnalysis(id, []byte(trace.Response), "agent:"+name, ""); err != nil {
				callErr = err
				event.ErrorKind = "validation_failed"
			}
		}
		if callErr != nil {
			event.Error = callErr.Error()
		}
		s.LogAnalysis(c, event, append(secrets, trace.secrets...))
		if callErr == nil {
			return nil
		}
		lastReason = name + ":" + event.ErrorKind
		_ = s.Failed(id, lastReason)
		if ctx.Err() != nil {
			return ctx.Err()
		}

	}
	if !attempted {
		_ = s.Failed(id, lastReason)
		return errors.New("no compatible local image agent found")
	}
	return fmt.Errorf("%s; batch queued for retry", lastReason)

}

func parseAgentReport(data []byte) (Report, error) {
	var report Report
	text := strings.TrimSpace(string(data))
	if strings.HasPrefix(text, "```json\n") && strings.HasSuffix(text, "```") {
		text = strings.TrimSuffix(strings.TrimPrefix(text, "```json\n"), "```")
	}
	d := json.NewDecoder(strings.NewReader(text))
	d.DisallowUnknownFields()
	if err := d.Decode(&report); err != nil {
		return report, err
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return report, errors.New("trailing agent output")
	}
	return report, nil
}

func contactSheet(paths []string, target string) error {
	if len(paths) == 0 {
		return errors.New("no images")
	}
	const width = 960
	images := []image.Image{}
	maxHeight := 0
	for _, path := range paths {
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		im, _, err := image.Decode(file)
		file.Close()
		if err != nil {
			return err
		}
		bounds := im.Bounds()
		if bounds.Dx() <= 0 || bounds.Dy() <= 0 {
			return errors.New("invalid empty image")
		}
		height := max(1, bounds.Dy()*width/bounds.Dx())
		if height > maxHeight {
			maxHeight = height
		}
		images = append(images, im)
	}
	if maxHeight <= 0 {
		maxHeight = 1
	}
	if maxHeight > 960 {
		maxHeight = 960
	}
	cols := 2
	if len(images) == 1 {
		cols = 1
	}
	rows := (len(images) + cols - 1) / cols
	out := image.NewRGBA(image.Rect(0, 0, width*cols, maxHeight*rows))
	for y := 0; y < out.Bounds().Dy(); y++ {
		for x := 0; x < out.Bounds().Dx(); x++ {
			out.SetRGBA(x, y, color.RGBA{24, 24, 24, 255})
		}
	}
	for i, im := range images {
		bounds := im.Bounds()
		h := max(1, bounds.Dy()*width/bounds.Dx())
		w := width
		if h > maxHeight {
			h = maxHeight
			w = max(1, bounds.Dx()*h/bounds.Dy())
		}
		x0 := (i % cols) * width
		y0 := (i / cols) * maxHeight
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				out.Set(x0+x, y0+y, im.At(bounds.Min.X+x*bounds.Dx()/w, bounds.Min.Y+y*bounds.Dy()/h))
			}
		}
	}
	f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	return jpeg.Encode(f, out, &jpeg.Options{Quality: 70})
}
