package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"daylog/internal/credentials"
	"daylog/internal/exports"
	"daylog/internal/journal"
	"daylog/internal/native"
	"daylog/internal/notion"
)

//go:embed web.html
var webHTMLTemplate string

const webHelp = `Daylog — 本地可视化配置控制台

  daylog web                     启动本地配置页面并自动打开浏览器
  daylog web --no-open           仅启动服务并输出访问地址，不自动打开浏览器
  daylog web --addr 127.0.0.1:17420
                                 指定本机监听地址（仅允许 loopback 地址）

页面仅监听本机回环地址，使用会话令牌防跨站请求，且不会在页面中回显已保存的明文 API Key。
按 Ctrl+C 停止服务。
`

type webServer struct {
	store     *journal.Store
	token     string
	setSecret func(string) error
	getSecret func() string

	cacheMu     sync.Mutex
	reportStamp string
	reportHTML  []byte
	frameCache  map[string][]byte
}

type webConfigResponse struct {
	journal.Config
	APIKeySet    bool   `json:"api_key_set"`
	APIKeySource string `json:"api_key_source"`
}

type webNotionState struct {
	Configured     bool     `json:"configured"`
	Enabled        bool     `json:"enabled"`
	Layout         string   `json:"layout,omitempty"`
	ParentPage     string   `json:"parent_page,omitempty"`
	Device         string   `json:"device,omitempty"`
	Timezone       string   `json:"timezone,omitempty"`
	SystemTimezone string   `json:"system_timezone"`
	Since          string   `json:"since,omitempty"`
	SyncTimes      []string `json:"sync_times,omitempty"`
	DatabaseID     string   `json:"database_id,omitempty"`
	TokenSet       bool     `json:"token_set"`
}

type webStatusState struct {
	Running               bool              `json:"running"`
	State                 string            `json:"state"`
	Paused                bool              `json:"paused"`
	PauseUntil            *time.Time        `json:"pause_until,omitempty"`
	PID                   int               `json:"pid,omitempty"`
	StartedAt             *time.Time        `json:"started_at,omitempty"`
	Error                 string            `json:"error,omitempty"`
	Pending               int               `json:"pending"`
	FailedBatches         int               `json:"failed_batches"`
	StorageBytes          int64             `json:"storage_bytes"`
	TodayEstimatedSeconds int64             `json:"today_estimated_seconds"`
	TodayWorkTime         journal.WorkTime  `json:"today_work_time"`
}

type webStateResponse struct {
	Version           string              `json:"version"`
	DataDir           string              `json:"data_dir"`
	OS                string              `json:"os"`
	KeychainSupported bool                `json:"keychain_supported"`
	Profile           string              `json:"profile"`
	Config            webConfigResponse   `json:"config"`
	Privacy           journal.PrivacyInfo `json:"privacy"`
	Agents            []journal.AgentInfo `json:"agents"`
	Status            webStatusState      `json:"status"`
	Notion            webNotionState      `json:"notion"`
	Defaults          webDefaults         `json:"defaults"`
}

type webDefaults struct {
	BlockedApps          []string `json:"blocked_apps"`
	BlockedTitleKeywords []string `json:"blocked_title_keywords"`
	OllamaEndpoint       string   `json:"ollama_endpoint"`
	LMStudioEndpoint     string   `json:"lmstudio_endpoint"`
}

type webConfigSaveRequest struct {
	Config       journal.Config `json:"config"`
	APIKeyAction string         `json:"api_key_action"` // keep | set_plain | set_keychain | clear
	APIKey       string         `json:"api_key"`
}

type webNotionSaveRequest struct {
	Page      string   `json:"page"`
	Database  string   `json:"database"`
	Token     string   `json:"token"`
	Device    string   `json:"device"`
	Timezone  string   `json:"timezone"`
	Since     string   `json:"since"`
	SyncTimes []string `json:"sync_times"`
	Enabled   *bool    `json:"enabled,omitempty"`
}

func webCommand(ctx context.Context, s *journal.Store, args []string) error {
	f := flags("web")
	addr := f.String("addr", "127.0.0.1:17420", "loopback listen address")
	noOpen := f.Bool("no-open", false, "do not open browser automatically")
	if err := f.Parse(args); err != nil {
		return err
	}
	explicitAddr := false
	f.Visit(func(fl *flag.Flag) {
		if fl.Name == "addr" {
			explicitAddr = true
		}
	})
	if err := validateLoopbackAddr(*addr); err != nil {
		return err
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil && !explicitAddr {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		return fmt.Errorf("无法启动本地配置服务：%w", err)
	}
	defer ln.Close()

	token, err := randomHexToken(32)
	if err != nil {
		return err
	}
	ws := &webServer{
		store:     s,
		token:     token,
		setSecret: native.SetSecret,
		getSecret: native.Secret,
	}
	srv := &http.Server{
		Handler:           ws.routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	urlStr := "http://" + ln.Addr().String()
	fmt.Println("Daylog 本地配置控制台已启动：" + urlStr)
	fmt.Println("仅限本机访问，按 Ctrl+C 退出。")
	if !*noOpen {
		if openErr := openReport(ctx, urlStr); openErr != nil {
			fmt.Println("未能自动打开浏览器，请手动访问上述地址。")
		}
	}
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func validateLoopbackAddr(raw string) error {
	host, _, err := net.SplitHostPort(strings.TrimSpace(raw))
	if err != nil {
		return errors.New("--addr 须为 host:port 格式，例如 127.0.0.1:17420")
	}
	if host == "localhost" {
		return nil
	}
	ip := net.ParseIP(host)
	if ip != nil && ip.IsLoopback() {
		return nil
	}
	return errors.New("出于隐私安全，daylog web 仅允许监听本机回环地址（127.0.0.1 / localhost / ::1）")
}

func randomHexToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (ws *webServer) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", ws.handleIndex)
	mux.HandleFunc("/report", ws.handleLiveReport)
	mux.HandleFunc("/api/frame/", ws.handleFrame)
	mux.HandleFunc("/api/state", ws.handleState)
	mux.HandleFunc("/api/config", ws.withCSRF(ws.handleSaveConfig))
	mux.HandleFunc("/api/daemon", ws.withCSRF(ws.handleDaemon))
	mux.HandleFunc("/api/forget", ws.withCSRF(ws.handleForget))
	mux.HandleFunc("/api/notion", ws.withCSRF(ws.handleSaveNotion))
	return ws.securityHeaders(mux)
}

func (ws *webServer) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

func (ws *webServer) withCSRF(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSONError(w, http.StatusMethodNotAllowed, "仅支持 POST 请求")
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			u, err := url.Parse(origin)
			if err != nil || !isLoopbackHost(u.Hostname()) {
				writeJSONError(w, http.StatusForbidden, "拒绝跨站来源请求")
				return
			}
		}
		got := r.Header.Get("X-Daylog-Token")
		if len(got) != len(ws.token) || subtle.ConstantTimeCompare([]byte(got), []byte(ws.token)) != 1 {
			writeJSONError(w, http.StatusForbidden, "会话令牌无效，请刷新页面重试")
			return
		}
		next(w, r)
	}
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (ws *webServer) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; base-uri 'none'; form-action 'self'")
	page := strings.Replace(webHTMLTemplate, "__DAYLOG_CSRF__", ws.token, 1)
	page = strings.Replace(page, "__DAYLOG_VERSION__", version, 1)
	_, _ = io.WriteString(w, page)
}

func (ws *webServer) reportCacheStamp(now time.Time) string {
	day := now.Format("2006-01-02")
	var newest int64
	var count int
	scan := func(dir string) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			if e.Name() == "report.html" {
				continue
			}
			count++
			if info, err := e.Info(); err == nil {
				if t := info.ModTime().UnixNano(); t > newest {
					newest = t
				}
			}
		}
	}
	scan(filepath.Join(ws.store.Root, "reports"))
	scan(filepath.Join(ws.store.Root, "observations"))
	scan(filepath.Join(ws.store.Root, "batches"))
	scan(filepath.Join(ws.store.Root, "frames", day))
	if info, err := os.Stat(filepath.Join(ws.store.Root, "draft.json")); err == nil {
		if t := info.ModTime().UnixNano(); t > newest {
			newest = t
		}
	}
	return fmt.Sprintf("%s:%d:%d", day, count, newest)
}

func (ws *webServer) handleLiveReport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	now := time.Now()
	stamp := ws.reportCacheStamp(now)
	if r.URL.Query().Get("refresh") != "1" {
		ws.cacheMu.Lock()
		if ws.reportStamp == stamp && len(ws.reportHTML) > 0 {
			cached := ws.reportHTML
			ws.cacheMu.Unlock()
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write(cached)
			return
		}
		ws.cacheMu.Unlock()
	}

	overview, err := ws.store.Overview(now)
	if err != nil {
		http.Error(w, "生成报告失败："+err.Error(), http.StatusInternalServerError)
		return
	}
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	_ = ws.store.AttachReportImageURLs(&overview, dayStart, dayStart.AddDate(0, 0, 1), "/api/frame/")
	data, err := journal.RenderHTML(overview, "day")
	if err != nil {
		http.Error(w, "渲染报告失败："+err.Error(), http.StatusInternalServerError)
		return
	}
	// In live web mode, allow same-origin lazy-loaded /api/frame/ thumbnails while keeping strict CSP.
	html := strings.Replace(string(data), "img-src data:", "img-src 'self' data:", 1)
	rendered := []byte(html)

	ws.cacheMu.Lock()
	ws.reportStamp = stamp
	ws.reportHTML = rendered
	ws.cacheMu.Unlock()

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(rendered)
}

func (ws *webServer) handleFrame(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/frame/")
	size := r.URL.Query().Get("size")
	width, quality := 320, 55
	if size == "full" {
		width, quality = 960, 68
	} else {
		size = "thumb"
	}
	cacheKey := id + ":" + size
	ws.cacheMu.Lock()
	if ws.frameCache != nil {
		if cached, ok := ws.frameCache[cacheKey]; ok {
			ws.cacheMu.Unlock()
			w.Header().Set("Content-Type", "image/jpeg")
			w.Header().Set("Cache-Control", "private, max-age=86400, immutable")
			_, _ = w.Write(cached)
			return
		}
	}
	ws.cacheMu.Unlock()

	jpegBytes, err := ws.store.EncodeFrameJPEG(id, width, quality)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ws.cacheMu.Lock()
	if ws.frameCache == nil {
		ws.frameCache = make(map[string][]byte, 64)
	}
	if len(ws.frameCache) >= 160 {
		// Simple bounded reset to keep memory tiny.
		ws.frameCache = make(map[string][]byte, 64)
	}
	ws.frameCache[cacheKey] = jpegBytes
	ws.cacheMu.Unlock()

	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=86400, immutable")
	_, _ = w.Write(jpegBytes)
}

func (ws *webServer) handleState(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "仅支持 GET 请求")
		return
	}
	state, err := ws.buildState()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, state)
}

func (ws *webServer) buildState() (webStateResponse, error) {
	cfg, err := journal.ReadConfig(ws.store.Root)
	if err != nil {
		return webStateResponse{}, err
	}
	keySource := "none"
	keySet := false
	if cfg.AI.APIKey != "" {
		keySource = "config"
		keySet = true
	} else if cfg.AI.KeyEnv != "" && os.Getenv(cfg.AI.KeyEnv) != "" {
		keySource = "env"
		keySet = true
	} else if ws.getSecret != nil && ws.getSecret() != "" {
		keySource = "keychain"
		keySet = true
	}
	sanitized := cfg
	sanitized.AI.APIKey = ""

	st := ws.readDaemonStatus()
	ns := ws.readNotionState()

	return webStateResponse{
		Version:           version,
		DataDir:           ws.store.Root,
		OS:                runtime.GOOS,
		KeychainSupported: runtime.GOOS == "darwin",
		Profile:           detectProfile(cfg),
		Config: webConfigResponse{
			Config:       sanitized,
			APIKeySet:    keySet,
			APIKeySource: keySource,
		},
		Privacy: journal.PrivacySummary(cfg),
		Agents:  journal.Agents(),
		Status:  st,
		Notion:  ns,
		Defaults: webDefaults{
			BlockedApps:          journal.DefaultBlockedApps(),
			BlockedTitleKeywords: journal.DefaultBlockedTitleKeywords(),
			OllamaEndpoint:       journal.OllamaDefaultEndpoint,
			LMStudioEndpoint:     journal.LMStudioDefaultEndpoint,
		},
	}, nil
}

func (ws *webServer) readDaemonStatus() webStatusState {
	status, err := journal.SendControl(ws.store.Root, journal.Control{Op: "status"})
	running := err == nil
	state := "stopped"
	if running {
		state = "running"
		if status.Paused {
			state = "paused"
		}
	} else {
		if rawBytes, bErr := ws.store.RawBytes(); bErr == nil {
			status.StorageBytes = rawBytes
		}
	}
	if pending, pErr := ws.store.Pending(0); pErr == nil {
		status.Pending = len(pending)
		for _, batch := range pending {
			if journal.PreparationState(batch) == "failed" {
				status.FailedBatches++
			}
		}
	}
	if view, _, rErr := ws.store.ExportDay(time.Now()); rErr == nil {
		status.TodayEstimatedSeconds = view.EstimatedSeconds
		status.TodayWorkTime = view.WorkTime
	}
	out := webStatusState{
		Running:               running,
		State:                 state,
		Paused:                status.Paused,
		PauseUntil:            status.PauseUntil,
		PID:                   status.PID,
		Error:                 status.Error,
		Pending:               status.Pending,
		FailedBatches:         status.FailedBatches,
		StorageBytes:          status.StorageBytes,
		TodayEstimatedSeconds: status.TodayEstimatedSeconds,
		TodayWorkTime:         status.TodayWorkTime,
	}
	if !status.StartedAt.IsZero() {
		t := status.StartedAt
		out.StartedAt = &t
	}
	return out
}

func (ws *webServer) readNotionState() webNotionState {
	sysTZ := notion.SystemTimezone()
	if sysTZ == "" {
		sysTZ = "Asia/Shanghai"
	}
	settings, err := notion.ReadSettings(ws.store.Root)
	if err != nil {
		return webNotionState{Configured: false, SystemTimezone: sysTZ}
	}
	tokenSet, _ := (credentials.Store{Root: ws.store.Root}).Exists(settings.SecretName())
	return webNotionState{
		Configured:     true,
		Enabled:        settings.Enabled,
		Layout:         settings.Layout,
		ParentPage:     settings.ParentPage,
		Device:         settings.DeviceName,
		Timezone:       settings.Timezone,
		SystemTimezone: sysTZ,
		Since:          settings.Since,
		SyncTimes:      settings.SyncTimes,
		DatabaseID:     settings.DailyDatabase,
		TokenSet:       tokenSet,
	}
}

func detectProfile(c journal.Config) string {
	for _, name := range []string{"balanced", "battery", "detailed"} {
		probe := c
		if probe.ApplyProfile(name) == nil &&
			probe.IntervalSeconds == c.IntervalSeconds &&
			probe.MinSaveSeconds == c.MinSaveSeconds &&
			probe.BatchSeconds == c.BatchSeconds &&
			probe.TargetImages == c.TargetImages &&
			probe.MaxImages == c.MaxImages &&
			probe.MaxImagesPerDay == c.MaxImagesPerDay &&
			probe.AI.MaxRequestsPerDay == c.AI.MaxRequestsPerDay &&
			probe.Power.BatteryIntervalSeconds == c.Power.BatteryIntervalSeconds &&
			probe.Power.LowPowerIntervalSeconds == c.Power.LowPowerIntervalSeconds {
			return name
		}
	}
	return "custom"
}

func (ws *webServer) handleSaveConfig(w http.ResponseWriter, r *http.Request) {
	var req webConfigSaveRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, 128*1024))
	if err := dec.Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "请求 JSON 无效")
		return
	}
	current, err := journal.ReadConfig(ws.store.Root)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	next := req.Config
	// Preserve existing secret unless explicitly changed.
	switch req.APIKeyAction {
	case "", "keep":
		next.AI.APIKey = current.AI.APIKey
	case "clear":
		next.AI.APIKey = ""
	case "set_plain":
		key := strings.TrimSpace(req.APIKey)
		if key == "" {
			writeJSONError(w, http.StatusBadRequest, "API Key 不能为空")
			return
		}
		next.AI.APIKey = key
	case "set_keychain":
		key := strings.TrimSpace(req.APIKey)
		if key == "" || len(key) > 16384 || strings.ContainsAny(key, "\x00\r\n") {
			writeJSONError(w, http.StatusBadRequest, "API Key 必须是非空单行文本，且不得超过 16 KiB")
			return
		}
		if ws.setSecret == nil {
			writeJSONError(w, http.StatusBadRequest, "当前系统不支持钥匙串存储")
			return
		}
		if err := ws.setSecret(key); err != nil {
			writeJSONError(w, http.StatusInternalServerError, "写入系统钥匙串失败："+err.Error())
			return
		}
		next.AI.APIKey = ""
		next.AI.KeyEnv = ""
	default:
		writeJSONError(w, http.StatusBadRequest, "不支持的密钥操作")
		return
	}

	next.BlockedApps = cleanStringList(next.BlockedApps)
	next.BlockedTitleKeywords = cleanStringList(next.BlockedTitleKeywords)
	next.AI.FallbackModels = cleanStringList(next.AI.FallbackModels)
	if next.Update.Source == "" {
		next.Update.Source = current.Update.Source
	}

	if err := next.Validate(); err != nil {
		writeJSONError(w, http.StatusBadRequest, "配置校验未通过："+err.Error())
		return
	}
	if err := journal.WriteJSON(filepath.Join(ws.store.Root, "config.json"), next); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "保存配置失败："+err.Error())
		return
	}
	reloaded := false
	if _, ctrlErr := journal.SendControl(ws.store.Root, journal.Control{Op: "reload"}); ctrlErr == nil {
		reloaded = true
	}
	state, err := ws.buildState()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"reloaded":       reloaded,
		"restart_needed": !reloaded && state.Status.Running,
		"state":          state,
	})
}

func (ws *webServer) handleDaemon(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action  string `json:"action"`
		Minutes int    `json:"minutes"`
		Login   bool   `json:"login"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "请求 JSON 无效")
		return
	}
	ctx := r.Context()
	var msg string
	var err error
	switch req.Action {
	case "pause":
		mins := req.Minutes
		if mins <= 0 {
			mins = 30
		}
		if mins > 1440 {
			writeJSONError(w, http.StatusBadRequest, "暂停时长须为 1–1440 分钟")
			return
		}
		_, err = journal.SendControl(ws.store.Root, journal.Control{Op: "pause", Minutes: mins})
		msg = fmt.Sprintf("已暂停记录 %d 分钟", mins)
	case "resume":
		_, err = journal.SendControl(ws.store.Root, journal.Control{Op: "resume"})
		msg = "已恢复记录"
	case "restart":
		err = restartRecording(ctx, ws.store, false)
		msg = "后台已重启，新配置已生效"
	case "stop":
		err = stopRuntime(ctx, ws.store.Root)
		if err == nil {
			if home, hErr := os.UserHomeDir(); hErr == nil {
				_ = removeServiceFile(home, ws.store.Root)
			}
		}
		msg = "已停止后台记录"
	case "start":
		err = startRecording(ctx, ws.store, req.Login, false)
		msg = "后台记录已启动"
	default:
		writeJSONError(w, http.StatusBadRequest, "不支持的操作")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	state, err := ws.buildState()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"message": msg,
		"state":   state,
	})
}

func (ws *webServer) handleForget(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Minutes int `json:"minutes"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "请求 JSON 无效")
		return
	}
	if req.Minutes < 1 || req.Minutes > 1440 {
		writeJSONError(w, http.StatusBadRequest, "清理时长须为 1–1440 分钟")
		return
	}
	var res journal.ForgetResult
	if status, ctrlErr := journal.SendControl(ws.store.Root, journal.Control{Op: "forget", Minutes: req.Minutes}); ctrlErr == nil && status.LastForget != nil {
		res = *status.LastForget
	} else {
		var err error
		res, err = ws.store.Forget(time.Now().UTC().Add(-time.Duration(req.Minutes) * time.Minute))
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	state, _ := ws.buildState()
	msg := fmt.Sprintf("已清理最近 %d 分钟：删除截图 %d 张、待整理批次 %d 段、日记 %d 份、诊断日志 %d 条。",
		req.Minutes, res.DeletedFrames, res.DeletedBatches, res.DeletedReports, res.ClearedLogs)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"message": msg,
		"result":  res,
		"state":   state,
	})
}

func (ws *webServer) handleSaveNotion(w http.ResponseWriter, r *http.Request) {
	var req webNotionSaveRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 32768)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "请求 JSON 无效")
		return
	}
	existing, readErr := notion.ReadSettings(ws.store.Root)
	hasExisting := readErr == nil && existing.Layout == notion.DailyLayout

	// Toggle-only shortcut when already configured and no setup fields changed.
	if req.Enabled != nil && hasExisting && strings.TrimSpace(req.Token) == "" && strings.TrimSpace(req.Page) == "" && req.SyncTimes == nil && strings.TrimSpace(req.Device) == "" && strings.TrimSpace(req.Database) == "" {
		existing.Enabled = *req.Enabled
		if err := notion.SaveSettings(ws.store.Root, existing); err != nil {
			writeJSONError(w, http.StatusInternalServerError, "更新 Notion 状态失败："+err.Error())
			return
		}
		state, _ := ws.buildState()
		msg := "已重新启用 Notion 自动同步"
		if !existing.Enabled {
			msg = "已停用 Notion 自动同步（配置与凭据已保留）"
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": msg, "state": state})
		return
	}

	page := strings.TrimSpace(req.Page)
	if page == "" && hasExisting {
		page = existing.ParentPage
	}
	if page == "" {
		writeJSONError(w, http.StatusBadRequest, "请填写 Notion 目标页面链接或页面 ID")
		return
	}
	zone := strings.TrimSpace(req.Timezone)
	if zone == "" {
		if hasExisting && existing.Timezone != "" {
			zone = existing.Timezone
		} else {
			zone = notion.SystemTimezone()
		}
	}
	location, err := time.LoadLocation(zone)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "时区无效，请使用 IANA 时区名称，例如 Asia/Shanghai")
		return
	}
	now := time.Now().In(location)
	since := strings.TrimSpace(req.Since)
	if since == "" {
		if hasExisting && existing.Since != "" {
			since = existing.Since
		} else {
			since = now.AddDate(0, 0, -1).Format("2006-01-02")
		}
	}
	start, err := exports.ValidateDay(since, location)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if start.After(now) {
		writeJSONError(w, http.StatusBadRequest, "开始日期不能晚于今天")
		return
	}
	proposed, err := notion.NewSettings(page, zone, since)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if hasExisting && existing.ParentPage == proposed.ParentPage {
		proposed.SourceID = existing.SourceID
		proposed.DailyDatabase = existing.DailyDatabase
		proposed.DailySource = existing.DailySource
		proposed.Enabled = existing.Enabled
		proposed.DeviceName = existing.DeviceName
		proposed.SyncTimes = existing.SyncTimes
	}
	if req.Enabled != nil {
		proposed.Enabled = *req.Enabled
	}
	if dev := strings.TrimSpace(req.Device); dev != "" {
		validated, err := notion.ValidateDeviceName(dev)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		proposed.DeviceName = validated
	}
	if db := strings.TrimSpace(req.Database); db != "" {
		if db != proposed.DailyDatabase {
			parsedDB, err := notion.ParsePage(db)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "已有数据库链接格式无效："+err.Error())
				return
			}
			proposed.DailyDatabase = parsedDB
			proposed.DailySource = ""
		}
	}
	if req.SyncTimes != nil {
		times, err := notion.ParseSyncTimes(strings.Join(req.SyncTimes, ","))
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		proposed.SyncTimes = times
	}

	token := strings.TrimSpace(req.Token)
	if token != "" {
		if len(token) > 2560 || strings.ContainsAny(token, "\x00\r\n") {
			writeJSONError(w, http.StatusBadRequest, "Notion API Token 须为不超过 2560 字节的单行文本")
			return
		}
		client := notion.NewClient(token)
		checkCtx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		checkErr := client.CheckParent(checkCtx, proposed.ParentPage)
		cancel()
		if checkErr != nil {
			writeJSONError(w, http.StatusBadRequest, "Notion Token 或目标页面校验失败："+checkErr.Error())
			return
		}
		if err := newIntegrationSecrets(ws.store.Root).Set(proposed.SecretName(), token); err != nil {
			writeJSONError(w, http.StatusInternalServerError, "加密保存 Notion Token 失败："+err.Error())
			return
		}
		proposed.Enabled = true
	} else if !hasExisting {
		writeJSONError(w, http.StatusBadRequest, "首次配置 Notion 请填写 Notion API Token")
		return
	}

	if err := notion.SaveSettings(ws.store.Root, proposed); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "保存 Notion 配置失败："+err.Error())
		return
	}
	state, err := ws.buildState()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	msg := "Notion 同步设置已保存并实时生效"
	if token != "" {
		msg = "Notion API Token 已校验并加密保存，自动同步已启用"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"message": msg,
		"state":   state,
	})
}

func cleanStringList(items []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		key := strings.ToLower(item)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, item)
	}
	return out
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"ok": false, "error": msg})
}
