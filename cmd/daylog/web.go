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
	"html"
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
	"daylog/internal/service"
	"daylog/internal/update"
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
	store            *journal.Store
	token            string
	setSecret        func(string) error
	getSecret        func() string
	deleteSecret     func() error
	setLogin         func(bool) error
	startsAtLogin    func() bool
	inspectUpdate    func(context.Context, string, string) (update.Check, error)
	applyUpdate      func(context.Context, string) (updateResult, error)
	analyzeBatch     func(context.Context, string, journal.Config) error
	analyzeRetryWait func(context.Context, int) error

	cacheMu     sync.Mutex
	reportStamp string
	reportHTML  []byte
	frameCache  map[string][]byte

	analyzeMu     sync.Mutex
	analyzeJob    webAnalyzeJob
	analyzeCancel context.CancelFunc
}

const (
	defaultAnalyzeLimit           = 100
	defaultAnalyzeMaxRetries      = 3
	maxAnalyzeRetriesCap          = 5
	maxConsecutiveAnalyzeFailures = 3
)

type webAnalyzeJob struct {
	Running        bool       `json:"running"`
	Total          int        `json:"total"`
	QueueTotal     int        `json:"queue_total,omitempty"`
	Limit          int        `json:"limit,omitempty"`
	MaxRetries     int        `json:"max_retries,omitempty"`
	Completed      int        `json:"completed"`
	Succeeded      int        `json:"succeeded"`
	Failed         int        `json:"failed"`
	Skipped        int        `json:"skipped"`
	CurrentID      string     `json:"current_id,omitempty"`
	CurrentSpan    string     `json:"current_span,omitempty"`
	CurrentAttempt int        `json:"current_attempt,omitempty"`
	LastError      string     `json:"last_error,omitempty"`
	Message        string     `json:"message,omitempty"`
	FinishedAt     *time.Time `json:"finished_at,omitempty"`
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
	StartAtLogin          bool              `json:"start_at_login"`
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
	Version               string              `json:"version"`
	DataDir               string              `json:"data_dir"`
	OS                    string              `json:"os"`
	KeychainSupported     bool                `json:"keychain_supported"`
	LoginStartupSupported bool                `json:"login_startup_supported"`
	Profile               string              `json:"profile"`
	Config            webConfigResponse   `json:"config"`
	Privacy           journal.PrivacyInfo `json:"privacy"`
	Agents            []journal.AgentInfo `json:"agents"`
	ProviderReady     bool                `json:"provider_ready"`
	ProviderWarning   string              `json:"provider_warning,omitempty"`
	Status            webStatusState      `json:"status"`
	AnalyzeJob        webAnalyzeJob       `json:"analyze_job"`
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
	Page      *string  `json:"page,omitempty"`
	Database  *string  `json:"database,omitempty"`
	Token     string   `json:"token"`
	Device    *string  `json:"device,omitempty"`
	Timezone  *string  `json:"timezone,omitempty"`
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
		store: s,
		token: token,
	}
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		ws.setSecret = native.SetSecret
		ws.getSecret = native.Secret
		ws.deleteSecret = native.DeleteSecret
	}
	defer ws.stopAnalyzeJob()
	srv := &http.Server{
		Handler:           ws.routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		ws.stopAnalyzeJob()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	urlStr := "http://" + ln.Addr().String()
	fmt.Println("Daylog 本地配置控制台已启动：" + urlStr)
	fmt.Println("仅限本机访问，按 Ctrl+C 退出。")
	if cfg, cfgErr := journal.ReadConfig(s.Root); cfgErr == nil {
		if ready, reason := journal.ProviderReadiness(cfg, ws.resolveAPIKey(cfg)); !ready {
			fmt.Println("⚠ 提示：" + reason + "；请在控制台「AI 与模型」中完成配置。")
		}
	}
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
	mux.HandleFunc("/api/theme", ws.withCSRF(ws.handleTheme))
	mux.HandleFunc("/api/daemon", ws.withCSRF(ws.handleDaemon))
	mux.HandleFunc("/api/analyze", ws.withCSRF(ws.handleAnalyze))
	mux.HandleFunc("/api/agent/test", ws.withCSRF(ws.handleTestAgent))
	mux.HandleFunc("/api/usage/reset", ws.withCSRF(ws.handleResetUsage))
	mux.HandleFunc("/api/forget", ws.withCSRF(ws.handleForget))
	mux.HandleFunc("/api/notion", ws.withCSRF(ws.handleSaveNotion))
	mux.HandleFunc("/api/notion/check", ws.withCSRF(ws.handleCheckNotion))
	mux.HandleFunc("/api/update", ws.withCSRF(ws.handleUpdate))
	return ws.securityHeaders(ws.requireLoopbackHost(mux))
}

func (ws *webServer) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

func (ws *webServer) requireLoopbackHost(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hostHeader := strings.TrimSpace(r.Host)
		if hostHeader == "" {
			writeJSONError(w, http.StatusForbidden, "拒绝无效的 Host 请求")
			return
		}
		host, _, err := net.SplitHostPort(hostHeader)
		if err != nil {
			host = strings.Trim(hostHeader, "[]")
		}
		if !isLoopbackHost(host) {
			writeJSONError(w, http.StatusForbidden, "仅允许通过本机回环地址访问 Daylog 控制台")
			return
		}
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
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || !isLoopbackHost(u.Hostname()) {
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
	page = strings.Replace(page, "__DAYLOG_VERSION__", html.EscapeString(version), 1)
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

const liveReportCSP = "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src 'self' data:; base-uri 'none'; form-action 'none'"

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
			w.Header().Set("Content-Security-Policy", liveReportCSP)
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
	overview.Live = true
	retentionDays := 3
	if cfg, cfgErr := journal.ReadConfig(ws.store.Root); cfgErr == nil && cfg.RawRetentionDays > retentionDays {
		retentionDays = cfg.RawRetentionDays
	}
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	_ = ws.store.AttachReportImageURLs(&overview, dayStart.AddDate(0, 0, -retentionDays), dayStart.AddDate(0, 0, 1), "/api/frame/")
	data, err := journal.RenderHTML(overview, "day")
	if err != nil {
		http.Error(w, "渲染报告失败："+err.Error(), http.StatusInternalServerError)
		return
	}
	// In live web mode, allow same-origin lazy-loaded /api/frame/ thumbnails while keeping strict CSP.
	renderedHTML := strings.Replace(
		string(data),
		`content="default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data:;`,
		`content="default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src 'self' data:;`,
		1,
	)
	rendered := []byte(renderedHTML)

	ws.cacheMu.Lock()
	ws.reportStamp = stamp
	ws.reportHTML = rendered
	ws.cacheMu.Unlock()

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", liveReportCSP)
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
			w.Header().Set("Cache-Control", "private, no-store")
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
	w.Header().Set("Cache-Control", "private, no-store")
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
	providerReady, providerWarning := journal.ProviderReadiness(cfg, ws.resolveAPIKey(cfg))

	return webStateResponse{
		Version:               version,
		DataDir:               ws.store.Root,
		OS:                    runtime.GOOS,
		KeychainSupported:     runtime.GOOS == "darwin" || runtime.GOOS == "windows",
		LoginStartupSupported: service.Supported() || ws.setLogin != nil,
		Profile:               detectProfile(cfg),
		Config: webConfigResponse{
			Config:       sanitized,
			APIKeySet:    keySet,
			APIKeySource: keySource,
		},
		Privacy:         journal.PrivacySummary(cfg),
		Agents:          journal.Agents(),
		ProviderReady:   providerReady,
		ProviderWarning: providerWarning,
		Status:          st,
		AnalyzeJob:      ws.currentAnalyzeJob(),
		Notion:          ns,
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
	startAtLogin := false
	if ws.startsAtLogin != nil {
		startAtLogin = ws.startsAtLogin()
	} else if service.Supported() {
		if home, hErr := os.UserHomeDir(); hErr == nil {
			startAtLogin = service.StartsAtLogin(home, ws.store.Root)
		}
	}
	out := webStatusState{
		Running:               running,
		State:                 state,
		StartAtLogin:          startAtLogin,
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
		if ws.deleteSecret != nil {
			if err := ws.deleteSecret(); err != nil && !strings.Contains(err.Error(), "Keychain unavailable") {
				writeJSONError(w, http.StatusInternalServerError, "清除系统凭据失败："+err.Error())
				return
			}
		}
	case "set_plain":
		key := strings.TrimSpace(req.APIKey)
		if key == "" {
			writeJSONError(w, http.StatusBadRequest, "API Key 不能为空")
			return
		}
		next.AI.APIKey = key
	case "set_keychain":
		key := strings.TrimSpace(req.APIKey)
		maxLen := 16384
		if runtime.GOOS == "windows" {
			maxLen = 2560
		}
		if key == "" || len(key) > maxLen || strings.ContainsAny(key, "\x00\r\n") {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("API Key 必须是非空单行文本，且不得超过 %d 字节", maxLen))
			return
		}
		if ws.setSecret == nil {
			writeJSONError(w, http.StatusBadRequest, "当前系统不支持系统凭据存储")
			return
		}
		if err := ws.setSecret(key); err != nil {
			writeJSONError(w, http.StatusInternalServerError, "写入系统凭据存储失败："+err.Error())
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
	// Never allow the local web UI to change the update feed URL.
	next.Update.Source = current.Update.Source
	if next.Theme == "" {
		next.Theme = current.Theme
	}

	if err := next.Validate(); err != nil {
		resp := map[string]any{"ok": false, "error": "配置校验未通过：" + explainError(err).Error()}
		if field := configValidationField(err); field != "" {
			resp["field"] = field
		}
		writeJSON(w, http.StatusBadRequest, resp)
		return
	}
	if err := journal.WriteJSON(filepath.Join(ws.store.Root, "config.json"), next); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "保存配置失败："+err.Error())
		return
	}
	ws.invalidateReportCache()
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
		Login   *bool  `json:"login"`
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
		login := true
		if req.Login != nil {
			login = *req.Login
		}
		err = startRecording(ctx, ws.store, login, false)
		msg = "后台记录已启动"
	case "set_login":
		if req.Login == nil {
			writeJSONError(w, http.StatusBadRequest, "缺少开机自启开关参数")
			return
		}
		if ws.setLogin != nil {
			err = ws.setLogin(*req.Login)
		} else {
			err = setLoginStartup(ws.store.Root, *req.Login)
		}
		if *req.Login {
			msg = "已开启开机自启"
		} else {
			msg = "已关闭开机自启"
		}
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

func (ws *webServer) handleResetUsage(w http.ResponseWriter, r *http.Request) {
	path := filepath.Join(ws.store.Root, "usage", time.Now().Format("2006-01-02")+".json")
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		writeJSONError(w, http.StatusInternalServerError, "重置今日预算计数失败："+err.Error())
		return
	}
	ws.analyzeMu.Lock()
	ws.analyzeJob.LastError = ""
	ws.analyzeJob.Message = ""
	ws.analyzeJob.Total = 0
	ws.analyzeMu.Unlock()
	state, _ := ws.buildState()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "已重置今日调用次数计数，可立即重新整理队列", "state": state})
}

func (ws *webServer) handleTestAgent(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Agent string `json:"agent"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "请求 JSON 无效")
		return
	}
	name := strings.TrimSpace(strings.ToLower(req.Agent))
	if !journal.IsSupportedAgent(name) {
		writeJSONError(w, http.StatusBadRequest, "仅支持测试 "+strings.Join(journal.SupportedAgents(), "、"))
		return
	}
	cfg, err := journal.ReadConfig(ws.store.Root)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	res := journal.TestAgent(r.Context(), name, cfg.Agent.InheritLoginEnv)
	writeJSON(w, http.StatusOK, res)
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
	ws.invalidateAllCaches()
	state, _ := ws.buildState()
	msg := fmt.Sprintf("已清理最近 %d 分钟：删除截图 %d 张、待整理批次 %d 段、日记 %d 份、诊断日志 %d 条。",
		req.Minutes, res.DeletedFrames, res.DeletedBatches, res.DeletedReports, res.ClearedLogs)
	if res.TrimmedBatches > 0 || res.TrimmedReports > 0 {
		msg = fmt.Sprintf("已清理最近 %d 分钟：删除截图 %d 张、待整理批次 %d 段（裁剪 %d 段）、日记 %d 份（裁剪 %d 份）、诊断日志 %d 条。",
			req.Minutes, res.DeletedFrames, res.DeletedBatches, res.TrimmedBatches, res.DeletedReports, res.TrimmedReports, res.ClearedLogs)
	}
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

	// Toggle-only shortcut when already configured and no setup fields provided.
	if req.Enabled != nil && hasExisting && strings.TrimSpace(req.Token) == "" && req.Page == nil && req.SyncTimes == nil && req.Device == nil && req.Database == nil && req.Timezone == nil {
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

	page := ""
	if req.Page != nil {
		page = strings.TrimSpace(*req.Page)
	} else if hasExisting {
		page = existing.ParentPage
	}
	if page == "" {
		writeJSONError(w, http.StatusBadRequest, "请填写 Notion 目标页面链接或页面 ID")
		return
	}
	zone := ""
	if req.Timezone != nil {
		zone = strings.TrimSpace(*req.Timezone)
	}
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
	if req.Device != nil {
		dev := strings.TrimSpace(*req.Device)
		if dev == "" {
			// Explicitly cleared: fall back to default hostname from NewSettings.
			if host, hErr := os.Hostname(); hErr == nil {
				proposed.DeviceName = strings.TrimSpace(host)
			} else {
				proposed.DeviceName = ""
			}
		} else {
			validated, err := notion.ValidateDeviceName(dev)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, err.Error())
				return
			}
			proposed.DeviceName = validated
		}
	}
	if req.Database != nil {
		db := strings.TrimSpace(*req.Database)
		if db == "" {
			// Explicitly cleared: let Setup create/adopt the database under ParentPage.
			proposed.DailyDatabase = ""
			proposed.DailySource = ""
		} else {
			parsedDB, err := notion.ParsePage(db)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "已有数据库链接格式无效："+err.Error())
				return
			}
			if !strings.EqualFold(strings.ReplaceAll(parsedDB, "-", ""), strings.ReplaceAll(proposed.DailyDatabase, "-", "")) {
				proposed.DailyDatabase = parsedDB
				proposed.DailySource = ""
			}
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
	activeToken := token
	if activeToken == "" {
		if hasExisting {
			if saved, sErr := newIntegrationSecrets(ws.store.Root).Get(existing.SecretName()); sErr == nil {
				activeToken = strings.TrimSpace(saved)
			}
		}
	}
	if activeToken == "" {
		writeJSONError(w, http.StatusBadRequest, "首次配置 Notion 请填写 Notion API Token")
		return
	}
	if len(activeToken) > 2560 || strings.ContainsAny(activeToken, "\x00\r\n") {
		writeJSONError(w, http.StatusBadRequest, "Notion API Token 须为不超过 2560 字节的单行文本")
		return
	}

	needsSetup := proposed.DailyDatabase == "" || proposed.DailySource == "" || token != "" || !hasExisting || existing.ParentPage != proposed.ParentPage
	if needsSetup {
		svc := &notion.Service{
			Root:     ws.store.Root,
			Settings: proposed,
			Client:   notion.NewClient(activeToken),
		}
		setupCtx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		setupErr := svc.Setup(setupCtx)
		cancel()
		if setupErr != nil {
			writeJSONError(w, http.StatusBadRequest, "Notion 校验或建库失败："+setupErr.Error())
			return
		}
		proposed = svc.Settings
		if req.Enabled != nil {
			proposed.Enabled = *req.Enabled
		}
		if token != "" {
			if err := newIntegrationSecrets(ws.store.Root).Set(proposed.SecretName(), token); err != nil {
				writeJSONError(w, http.StatusInternalServerError, "加密保存 Notion Token 失败："+err.Error())
				return
			}
		}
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
	if needsSetup {
		msg = "Notion 已校验通过并完成每日数据库初始化，自动同步已启用"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"message": msg,
		"state":   state,
	})
}

func (ws *webServer) resolveAPIKey(c journal.Config) string {
	if c.AI.APIKey != "" {
		return c.AI.APIKey
	}
	if c.AI.KeyEnv != "" {
		if v := os.Getenv(c.AI.KeyEnv); v != "" {
			return v
		}
	}
	if ws.getSecret != nil {
		return ws.getSecret()
	}
	return ""
}

func (ws *webServer) currentAnalyzeJob() webAnalyzeJob {
	ws.analyzeMu.Lock()
	defer ws.analyzeMu.Unlock()
	return ws.analyzeJob
}

func (ws *webServer) stopAnalyzeJob() {
	ws.analyzeMu.Lock()
	cancel := ws.analyzeCancel
	ws.analyzeMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (ws *webServer) waitAnalyzeRetry(ctx context.Context, attempt int) error {
	if ws.analyzeRetryWait != nil {
		return ws.analyzeRetryWait(ctx, attempt)
	}
	delay := time.Duration(attempt) * 2 * time.Second
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (ws *webServer) handleAnalyze(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action     string `json:"action"`      // start | stop
		Limit      *int   `json:"limit"`       // nil => default 100, 0 => unlimited
		MaxRetries *int   `json:"max_retries"` // nil => default 3, 0..5
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "请求 JSON 无效")
		return
	}
	switch req.Action {
	case "stop":
		ws.stopAnalyzeJob()
		state, _ := ws.buildState()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "正在停止批量整理…", "state": state})
		return
	case "", "start":
		limit := defaultAnalyzeLimit
		if req.Limit != nil {
			if *req.Limit < 0 || *req.Limit > 10000 {
				writeJSONError(w, http.StatusBadRequest, "单次整理上限须为 0（不限）或 1–10000")
				return
			}
			limit = *req.Limit
		}
		maxRetries := defaultAnalyzeMaxRetries
		if req.MaxRetries != nil {
			if *req.MaxRetries < 0 || *req.MaxRetries > maxAnalyzeRetriesCap {
				writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("单段重试次数须为 0–%d", maxAnalyzeRetriesCap))
				return
			}
			maxRetries = *req.MaxRetries
		}

		ws.analyzeMu.Lock()
		if ws.analyzeJob.Running {
			ws.analyzeMu.Unlock()
			state, _ := ws.buildState()
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "整理任务已在运行中", "state": state})
			return
		}
		pending, err := ws.store.Pending(0)
		if err != nil {
			ws.analyzeMu.Unlock()
			writeJSONError(w, http.StatusInternalServerError, "读取待整理队列失败："+err.Error())
			return
		}
		if len(pending) == 0 {
			ws.analyzeMu.Unlock()
			state, _ := ws.buildState()
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "当前没有待整理的记录", "state": state})
			return
		}
		queueTotal := len(pending)
		if limit > 0 && len(pending) > limit {
			pending = pending[:limit]
		}
		cfg, err := journal.ReadConfig(ws.store.Root)
		if err != nil {
			ws.analyzeMu.Unlock()
			writeJSONError(w, http.StatusInternalServerError, "读取配置失败："+err.Error())
			return
		}
		key := ws.resolveAPIKey(cfg)
		if ws.analyzeBatch == nil {
			if ready, reason := journal.ProviderReadiness(cfg, key); !ready {
				ws.analyzeMu.Unlock()
				writeJSONError(w, http.StatusBadRequest, reason+"；请先在「AI 与模型」完成配置后再整理。")
				return
			}
		}
		jobCtx, cancel := context.WithCancel(context.Background())
		ws.analyzeCancel = cancel
		ws.analyzeJob = webAnalyzeJob{
			Running:    true,
			Total:      len(pending),
			QueueTotal: queueTotal,
			Limit:      limit,
			MaxRetries: maxRetries,
			Message:    fmt.Sprintf("开始整理 %d 段待处理记录…", len(pending)),
		}
		ws.analyzeMu.Unlock()

		go func(batches []journal.Batch, retryLimit int) {
			defer cancel()
			stopped := false
			circuitReason := ""
			consecutiveFailures := 0
			for _, b := range batches {
				if jobCtx.Err() != nil {
					stopped = true
					break
				}
				span := b.Start.Local().Format("15:04") + "–" + b.End.Local().Format("15:04")
				var aErr error
				for attempt := 0; attempt <= retryLimit; attempt++ {
					if jobCtx.Err() != nil {
						stopped = true
						break
					}
					if attempt > 0 {
						ws.analyzeMu.Lock()
						ws.analyzeJob.CurrentID = b.ID
						ws.analyzeJob.CurrentSpan = span
						ws.analyzeJob.CurrentAttempt = attempt
						ws.analyzeJob.Message = fmt.Sprintf("正在整理第 %d / %d 段（%s · 重试 %d/%d）…", ws.analyzeJob.Completed+1, len(batches), span, attempt, retryLimit)
						ws.analyzeMu.Unlock()
						if wErr := ws.waitAnalyzeRetry(jobCtx, attempt); wErr != nil {
							stopped = true
							break
						}
						if rErr := ws.store.RequestRetry(b.ID); rErr != nil && errors.Is(rErr, os.ErrNotExist) {
							aErr = rErr
							break
						}
					} else {
						ws.analyzeMu.Lock()
						ws.analyzeJob.CurrentID = b.ID
						ws.analyzeJob.CurrentSpan = span
						ws.analyzeJob.CurrentAttempt = 0
						ws.analyzeJob.Message = fmt.Sprintf("正在整理第 %d / %d 段（%s）…", ws.analyzeJob.Completed+1, len(batches), span)
						ws.analyzeMu.Unlock()
						if b.LastError != "" {
							if rErr := ws.store.RequestRetry(b.ID); rErr != nil && errors.Is(rErr, os.ErrNotExist) {
								aErr = rErr
								break
							}
						}
					}
					if ws.analyzeBatch != nil {
						aErr = ws.analyzeBatch(jobCtx, b.ID, cfg)
					} else {
						aErr = ws.store.AnalyzeConfigured(jobCtx, b.ID, cfg, key, "", nil)
					}
					if aErr == nil || errors.Is(aErr, os.ErrNotExist) || jobCtx.Err() != nil || journal.IsSystemicFailure(aErr) {
						break
					}
				}
				if stopped || jobCtx.Err() != nil {
					stopped = true
					break
				}
				ws.analyzeMu.Lock()
				ws.analyzeJob.Completed++
				ws.analyzeJob.CurrentAttempt = 0
				if aErr == nil {
					ws.analyzeJob.Succeeded++
					consecutiveFailures = 0
					ws.invalidateReportCache()
				} else if errors.Is(aErr, os.ErrNotExist) {
					ws.analyzeJob.Skipped++
				} else {
					ws.analyzeJob.Failed++
					ws.analyzeJob.LastError = analysisReason(aErr.Error())
					consecutiveFailures++
					if journal.IsSystemicFailure(aErr) {
						circuitReason = "systemic"
					} else if consecutiveFailures >= maxConsecutiveAnalyzeFailures {
						circuitReason = "consecutive"
					}
				}
				ws.analyzeMu.Unlock()
				if circuitReason != "" {
					break
				}
			}
			now := time.Now()
			ws.analyzeMu.Lock()
			ws.analyzeJob.Running = false
			ws.analyzeJob.CurrentID = ""
			ws.analyzeJob.CurrentSpan = ""
			ws.analyzeJob.CurrentAttempt = 0
			ws.analyzeJob.FinishedAt = &now
			ws.analyzeCancel = nil
			remaining := max(0, ws.analyzeJob.Total-ws.analyzeJob.Completed)
			switch circuitReason {
			case "systemic":
				ws.analyzeJob.Message = fmt.Sprintf("已自动中止：配置或预算异常（%s），未继续无效重试剩余 %d 段；请前往「AI 与模型」检查配置", ws.analyzeJob.LastError, remaining)
			case "consecutive":
				ws.analyzeJob.Message = fmt.Sprintf("已自动中止：连续 %d 段均整理失败（每段已重试 %d 次，最近原因：%s），未继续处理剩余 %d 段", maxConsecutiveAnalyzeFailures, retryLimit, ws.analyzeJob.LastError, remaining)
			default:
				if stopped {
					ws.analyzeJob.Message = fmt.Sprintf("已停止整理：完成 %d / %d 段（成功 %d，失败 %d）", ws.analyzeJob.Completed, ws.analyzeJob.Total, ws.analyzeJob.Succeeded, ws.analyzeJob.Failed)
				} else if ws.analyzeJob.Failed > 0 {
					ws.analyzeJob.Message = fmt.Sprintf("本次整理结束：成功 %d 段，失败 %d 段", ws.analyzeJob.Succeeded, ws.analyzeJob.Failed)
				} else if ws.analyzeJob.QueueTotal > ws.analyzeJob.Total {
					ws.analyzeJob.Message = fmt.Sprintf("本次整理完成：成功 %d 段（队列中仍有剩余待整理记录，可继续点击）", ws.analyzeJob.Succeeded)
				} else {
					ws.analyzeJob.Message = fmt.Sprintf("全部整理完成：成功 %d 段", ws.analyzeJob.Succeeded)
				}
			}
			ws.analyzeMu.Unlock()
		}(pending, maxRetries)

		state, _ := ws.buildState()
		startMsg := fmt.Sprintf("已开始后台批量整理 %d 段记录", len(pending))
		if queueTotal > len(pending) {
			startMsg = fmt.Sprintf("已开始后台批量整理（本次上限 %d / 队列共 %d 段）", len(pending), queueTotal)
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": startMsg, "state": state})
		return
	default:
		writeJSONError(w, http.StatusBadRequest, "不支持的整理操作")
	}
}

func (ws *webServer) invalidateReportCache() {
	ws.cacheMu.Lock()
	ws.reportStamp = ""
	ws.reportHTML = nil
	ws.cacheMu.Unlock()
}

func (ws *webServer) invalidateAllCaches() {
	ws.cacheMu.Lock()
	ws.reportStamp = ""
	ws.reportHTML = nil
	ws.frameCache = nil
	ws.cacheMu.Unlock()
}

func (ws *webServer) handleTheme(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Theme string `json:"theme"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "请求 JSON 无效")
		return
	}
	theme := strings.TrimSpace(strings.ToLower(req.Theme))
	if theme != "dark" && theme != "light" {
		writeJSONError(w, http.StatusBadRequest, "主题必须为 dark 或 light")
		return
	}
	cfg, err := journal.ReadConfig(ws.store.Root)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	cfg.Theme = theme
	if err := journal.WriteJSON(filepath.Join(ws.store.Root, "config.json"), cfg); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "保存默认主题失败："+err.Error())
		return
	}
	ws.invalidateReportCache()
	_, _ = journal.SendControl(ws.store.Root, journal.Control{Op: "reload"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "theme": theme})
}

type webNotionCheckItem struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Status string `json:"status"` // ok | warn | error
	Detail string `json:"detail"`
}

func (ws *webServer) handleCheckNotion(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token    string `json:"token"`
		Page     string `json:"page"`
		Database string `json:"database"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16384)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeJSONError(w, http.StatusBadRequest, "请求 JSON 无效")
		return
	}
	existing, readErr := notion.ReadSettings(ws.store.Root)
	hasExisting := readErr == nil && existing.Layout == notion.DailyLayout

	token := strings.TrimSpace(req.Token)
	tokenSource := "当前输入"
	if token == "" {
		secretName := "notion_token"
		if hasExisting {
			secretName = existing.SecretName()
		}
		saved, sErr := newIntegrationSecrets(ws.store.Root).Get(secretName)
		if sErr == nil && strings.TrimSpace(saved) != "" {
			token = strings.TrimSpace(saved)
			tokenSource = "本机加密凭据"
		}
	}
	page := strings.TrimSpace(req.Page)
	if page == "" && hasExisting {
		page = existing.ParentPage
	}
	dbID := strings.TrimSpace(req.Database)
	if dbID == "" && hasExisting {
		dbID = existing.DailyDatabase
	}

	var items []webNotionCheckItem
	allOK := true
	if token == "" {
		allOK = false
		items = append(items,
			webNotionCheckItem{Key: "token", Label: "API Token 鉴权", Status: "error", Detail: "尚未填写或保存 Notion API Token"},
			webNotionCheckItem{Key: "parent_page", Label: "目标页面（Parent Page）", Status: "warn", Detail: "请先提供有效 Token 后再检查页面连通性"},
			webNotionCheckItem{Key: "database", Label: "每日数据库与字段结构", Status: "warn", Detail: "等待 Token 鉴权通过"},
		)
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "summary": "缺少 Notion API Token，无法连接 Notion", "items": items})
		return
	}

	client := notion.NewClient(token)
	checkCtx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	botName, tokenErr := client.CheckToken(checkCtx)
	if tokenErr != nil {
		allOK = false
		items = append(items,
			webNotionCheckItem{Key: "token", Label: "API Token 鉴权", Status: "error", Detail: "鉴权失败（" + tokenSource + "）：" + tokenErr.Error()},
			webNotionCheckItem{Key: "parent_page", Label: "目标页面（Parent Page）", Status: "warn", Detail: "Token 无效，未继续检查页面"},
			webNotionCheckItem{Key: "database", Label: "每日数据库与字段结构", Status: "warn", Detail: "Token 无效，未继续检查数据库"},
		)
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "summary": "Notion Token 鉴权未通过，请检查 Token 是否正确或已失效", "items": items})
		return
	}
	items = append(items, webNotionCheckItem{Key: "token", Label: "API Token 鉴权", Status: "ok", Detail: "已连通（" + tokenSource + " · " + botName + "）"})

	if page == "" {
		allOK = false
		items = append(items, webNotionCheckItem{Key: "parent_page", Label: "目标页面（Parent Page）", Status: "error", Detail: "尚未填写目标页面链接或 ID"})
	} else if pErr := client.CheckParent(checkCtx, page); pErr != nil {
		allOK = false
		items = append(items, webNotionCheckItem{Key: "parent_page", Label: "目标页面（Parent Page）", Status: "error", Detail: pErr.Error()})
	} else {
		items = append(items, webNotionCheckItem{Key: "parent_page", Label: "目标页面（Parent Page）", Status: "ok", Detail: "页面可正常访问且已授予 Integration 权限"})
	}

	needsSave := false
	if dbID == "" {
		needsSave = true
		items = append(items, webNotionCheckItem{Key: "database", Label: "每日数据库与字段结构", Status: "warn", Detail: "尚未创建或绑定每日数据库；点击左侧「保存 Notion 设置」将自动在目标页面下创建并初始化"})
	} else if dbErr := client.CheckDatabase(checkCtx, page, dbID); dbErr != nil {
		allOK = false
		items = append(items, webNotionCheckItem{Key: "database", Label: "每日数据库与字段结构", Status: "error", Detail: dbErr.Error()})
	} else {
		// Also verify whether the local saved settings actually match and have DailySource initialized,
		// so Web check and CLI `daylog notion check / sync` never disagree!
		parsedPage, _ := notion.ParsePage(page)
		parsedDB, _ := notion.ParsePage(dbID)
		savedMismatch := !hasExisting ||
			strings.TrimSpace(existing.DailySource) == "" ||
			!strings.EqualFold(strings.ReplaceAll(existing.ParentPage, "-", ""), strings.ReplaceAll(parsedPage, "-", "")) ||
			!strings.EqualFold(strings.ReplaceAll(existing.DailyDatabase, "-", ""), strings.ReplaceAll(parsedDB, "-", "")) ||
			strings.TrimSpace(req.Token) != ""
		if savedMismatch {
			needsSave = true
			items = append(items, webNotionCheckItem{Key: "database", Label: "每日数据库与字段结构", Status: "warn", Detail: "远端数据库与必需字段（名称 / 日期 / 状态）正常，但尚未保存到本机同步配置（或缺少数据源 ID）；请点击「保存 Notion 设置」完成初始化后再执行同步"})
		} else {
			items = append(items, webNotionCheckItem{Key: "database", Label: "每日数据库与字段结构", Status: "ok", Detail: "数据库连通正常，必需字段（名称 / 日期 / 状态）完整，且本机同步配置已就绪"})
		}
	}

	summary := "全部检查通过，Notion 自动同步可正常工作"
	if !allOK {
		summary = "检测到连接或权限问题，请按下方明细排查"
	} else if needsSave {
		summary = "远端连通性正常，请点击「保存 Notion 设置」将当前配置与数据库数据源写入本机"
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": allOK && !needsSave, "summary": summary, "items": items})
}

func (ws *webServer) handleUpdate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action string `json:"action"` // check | install
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "请求 JSON 无效")
		return
	}
	cfg, err := journal.ReadConfig(ws.store.Root)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	source := strings.TrimSpace(cfg.Update.Source)
	if source == "" {
		source = journal.DefaultUpdateSource
	}

	switch req.Action {
	case "check":
		checkCtx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		var check update.Check
		if ws.inspectUpdate != nil {
			check, err = ws.inspectUpdate(checkCtx, source, version)
		} else {
			_, check, err = update.Inspect(checkCtx, source, version)
		}
		if err != nil {
			writeJSONError(w, http.StatusBadGateway, "检查更新失败："+err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":                true,
			"current":           check.Current,
			"available":         check.Available,
			"platform":          check.Platform,
			"upgrade_available": check.Upgrade,
			"release_url":       "https://github.com/cosin2077/daylog/releases/tag/v" + check.Available,
		})
	case "install":
		installCtx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
		defer cancel()
		var res updateResult
		if ws.applyUpdate != nil {
			res, err = ws.applyUpdate(installCtx, source)
		} else {
			res, err = performAppUpdate(installCtx, ws.store, source, false)
		}
		if err != nil {
			writeJSONError(w, http.StatusBadGateway, "安装更新失败："+err.Error())
			return
		}
		msg := fmt.Sprintf("已更新至 v%s", res.Check.Available)
		if res.Restarted {
			msg += "，后台记录服务已自动重启就绪"
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":                    true,
			"version":               res.Check.Available,
			"restarted":             res.Restarted,
			"manual_restart_needed": res.WasRunning && !res.WasService,
			"message":               msg,
		})
	default:
		writeJSONError(w, http.StatusBadRequest, "不支持的更新操作")
	}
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

func configValidationField(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "invalid agent timeout or order"):
		return "agent-timeout"
	case strings.Contains(msg, "AI model is required"):
		return "ai-model"
	case strings.Contains(msg, "endpoint"):
		return "ai-endpoint"
	case strings.Contains(msg, "AI daily request budget"):
		return "ai-max-req"
	case strings.Contains(msg, "interval must be 10..600"):
		return "interval"
	case strings.Contains(msg, "idle threshold"):
		return "idle-min"
	case strings.Contains(msg, "invalid save interval"):
		return "min-save"
	case strings.Contains(msg, "invalid batch or storage bounds"):
		return "batch-min"
	case strings.Contains(msg, "target images"):
		return "max-img-day"
	case strings.Contains(msg, "report retention"):
		return "report-days"
	case strings.Contains(msg, "invalid power policy"):
		return "pause-pct"
	case strings.Contains(msg, "fallback"):
		return "ai-fallbacks"
	case strings.Contains(msg, "key environment variable"):
		return "ai-key-env"
	default:
		return ""
	}
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"ok": false, "error": msg})
}
