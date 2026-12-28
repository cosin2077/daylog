package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"daylog/internal/journal"
	"daylog/internal/service"
	"daylog/internal/update"
)

func TestValidateLoopbackAddr(t *testing.T) {
	allowed := []string{"127.0.0.1:17420", "localhost:8080", "[::1]:17420", "127.0.0.1:0"}
	for _, addr := range allowed {
		if err := validateLoopbackAddr(addr); err != nil {
			t.Fatalf("expected %q to be allowed, got %v", addr, err)
		}
	}
	rejected := []string{"0.0.0.0:17420", "192.168.1.5:17420", ":17420", "example.com:80", "badaddr"}
	for _, addr := range rejected {
		if err := validateLoopbackAddr(addr); err == nil {
			t.Fatalf("expected %q to be rejected", addr)
		}
	}
}

func localReq(method, path string, body io.Reader) *http.Request {
	return httptest.NewRequest(method, "http://127.0.0.1:17420"+path, body)
}

func TestWebServerStateRedactsSecretAndEnforcesCSRF(t *testing.T) {
	s, err := journal.Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	cfg := journal.DefaultConfig()
	cfg.AI.Enabled = true
	cfg.AI.Endpoint = "https://api.example.com/v1/chat/completions"
	cfg.AI.Model = "gpt-4.1-mini"
	cfg.AI.APIKey = "sk-super-secret-value"
	if err := journal.WriteJSON(filepath.Join(s.Root, "config.json"), cfg); err != nil {
		t.Fatal(err)
	}

	var savedKeychain string
	ws := &webServer{
		store:        s,
		token:        "test-csrf-token-1234",
		setSecret:    func(k string) error { savedKeychain = k; return nil },
		getSecret:    func() string { return savedKeychain },
		deleteSecret: func() error { savedKeychain = ""; return nil },
	}
	h := ws.routes()

	// 0. DNS rebinding / non-loopback Host header is rejected on GET endpoints.
	for _, target := range []string{"http://evil.example:17420/", "http://evil.example:17420/api/state", "http://evil.example:17420/report"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for disallowed host %s, got %d", target, rec.Code)
		}
	}
	// Loopback port forwarding / reverse proxy Host is allowed.
	for _, target := range []string{"http://127.0.0.1:9999/api/state", "http://localhost/api/state"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 for loopback forwarded host %s, got %d", target, rec.Code)
		}
	}

	// 1. Index renders HTML with CSP, CORP, and CSRF token.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, localReq(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "test-csrf-token-1234") {
		t.Fatalf("GET / missing injected CSRF token")
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") {
		t.Fatalf("unexpected CSP: %q", csp)
	}
	if corp := rec.Header().Get("Cross-Origin-Resource-Policy"); corp != "same-origin" {
		t.Fatalf("expected CORP same-origin, got %q", corp)
	}

	// 2. GET /api/state never leaks raw API key.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, localReq(http.MethodGet, "/api/state", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/state status = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "sk-super-secret-value") {
		t.Fatalf("GET /api/state leaked raw API key")
	}
	var st webStateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if !st.Config.APIKeySet || st.Config.APIKeySource != "config" {
		t.Fatalf("unexpected key metadata: set=%v source=%q", st.Config.APIKeySet, st.Config.APIKeySource)
	}

	// 3. POST /api/config without CSRF token is rejected.
	body, _ := json.Marshal(webConfigSaveRequest{Config: cfg, APIKeyAction: "keep"})
	req := localReq(http.MethodPost, "/api/config", bytes.NewReader(body))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF token, got %d", rec.Code)
	}

	// 4. POST /api/config from non-loopback Origin is rejected.
	req = localReq(http.MethodPost, "/api/config", bytes.NewReader(body))
	req.Header.Set("X-Daylog-Token", ws.token)
	req.Header.Set("Origin", "https://evil.example")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-site origin, got %d", rec.Code)
	}

	// 4b. POST from a loopback proxied Origin with valid CSRF token is allowed.
	req = localReq(http.MethodPost, "/api/config", bytes.NewReader(body))
	req.Header.Set("X-Daylog-Token", ws.token)
	req.Header.Set("Origin", "http://localhost:8080")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for loopback proxied origin with valid token, got %d: %s", rec.Code, rec.Body.String())
	}

	// 5. POST /api/config preserves secret, locks Update.Source, and saves privacy updates.
	nextCfg := cfg
	nextCfg.DeleteAfterAnalysis = true
	nextCfg.BlockedApps = []string{"com.1password.1password", "com.1password.1password"}
	nextCfg.BlockedTitleKeywords = []string{"无痕", "Incognito"}
	nextCfg.AI.APIKey = "" // UI never holds raw key
	nextCfg.Update.Source = "/etc/passwd"
	body, _ = json.Marshal(webConfigSaveRequest{Config: nextCfg, APIKeyAction: "keep"})
	req = localReq(http.MethodPost, "/api/config", bytes.NewReader(body))
	req.Header.Set("X-Daylog-Token", ws.token)
	req.Header.Set("Origin", "http://127.0.0.1:17420")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 saving config, got %d: %s", rec.Code, rec.Body.String())
	}
	reloaded, err := journal.ReadConfig(s.Root)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.AI.APIKey != "sk-super-secret-value" {
		t.Fatalf("expected existing API key preserved, got %q", reloaded.AI.APIKey)
	}
	if reloaded.Update.Source != journal.DefaultUpdateSource {
		t.Fatalf("Web API mutated update.source to %q", reloaded.Update.Source)
	}
	if !reloaded.DeleteAfterAnalysis || len(reloaded.BlockedApps) != 1 || len(reloaded.BlockedTitleKeywords) != 2 {
		t.Fatalf("privacy fields not saved cleanly: %+v", reloaded)
	}

	// 6. POST /api/config set_keychain saves secret via callback and clears plain config key.
	body, _ = json.Marshal(webConfigSaveRequest{Config: reloaded, APIKeyAction: "set_keychain", APIKey: "sk-keychain-999"})
	req = localReq(http.MethodPost, "/api/config", bytes.NewReader(body))
	req.Header.Set("X-Daylog-Token", ws.token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 set_keychain, got %d: %s", rec.Code, rec.Body.String())
	}
	if savedKeychain != "sk-keychain-999" {
		t.Fatalf("keychain callback got %q", savedKeychain)
	}
	reloaded, _ = journal.ReadConfig(s.Root)
	if reloaded.AI.APIKey != "" {
		t.Fatalf("expected plain api_key cleared after keychain save, got %q", reloaded.AI.APIKey)
	}

	// 6b. POST /api/config clear also clears system credential store.
	body, _ = json.Marshal(webConfigSaveRequest{Config: reloaded, APIKeyAction: "clear"})
	req = localReq(http.MethodPost, "/api/config", bytes.NewReader(body))
	req.Header.Set("X-Daylog-Token", ws.token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 clear secret, got %d: %s", rec.Code, rec.Body.String())
	}
	if savedKeychain != "" {
		t.Fatalf("expected keychain secret cleared on clear action, got %q", savedKeychain)
	}

	// 7. POST /api/forget works, validates bounds, and evicts in-memory frameCache & reportHTML.
	ws.cacheMu.Lock()
	ws.frameCache = map[string][]byte{"cached-frame:thumb": []byte("jpeg-bytes")}
	ws.reportStamp = "stale-stamp"
	ws.reportHTML = []byte("<html>stale</html>")
	ws.cacheMu.Unlock()

	req = localReq(http.MethodPost, "/api/forget", strings.NewReader(`{"minutes":15}`))
	req.Header.Set("X-Daylog-Token", ws.token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 forget, got %d: %s", rec.Code, rec.Body.String())
	}
	ws.cacheMu.Lock()
	leakedFrameCache := len(ws.frameCache)
	leakedReportHTML := len(ws.reportHTML)
	ws.cacheMu.Unlock()
	if leakedFrameCache != 0 || leakedReportHTML != 0 {
		t.Fatalf("forget did not evict in-memory caches: frames=%d report=%d", leakedFrameCache, leakedReportHTML)
	}

	// 8. POST /api/notion requires token on initial setup and rejects invalid input cleanly.
	req = localReq(http.MethodPost, "/api/notion", strings.NewReader(`{"page":"https://www.notion.so/0123456789abcdef0123456789abcdef","timezone":"Asia/Shanghai"}`))
	req.Header.Set("X-Daylog-Token", ws.token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Notion API Token") {
		t.Fatalf("expected 400 requiring Notion API Token, got %d: %s", rec.Code, rec.Body.String())
	}

	// 9. GET /report returns lightweight HTML with HTTP CSP header, and /api/frame/ rejects traversal.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, localReq(http.MethodGet, "/report", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "img-src 'self' data:") || !strings.Contains(rec.Header().Get("Content-Security-Policy"), "img-src 'self' data:") {
		t.Fatalf("GET /report failed or missing live CSP: %d %q", rec.Code, rec.Header().Get("Content-Security-Policy"))
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, localReq(http.MethodGet, "/api/frame/invalid-frame-id", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for invalid frame id, got %d", rec.Code)
	}

	// 10. POST /api/theme persists default theme to config.json and propagates to /report.
	req = localReq(http.MethodPost, "/api/theme", strings.NewReader(`{"theme":"light"}`))
	req.Header.Set("X-Daylog-Token", ws.token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 theme save, got %d: %s", rec.Code, rec.Body.String())
	}
	cfgAfterTheme, err := journal.ReadConfig(s.Root)
	if err != nil || cfgAfterTheme.Theme != "light" {
		t.Fatalf("theme was not persisted to config.json: %+v %v", cfgAfterTheme.Theme, err)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, localReq(http.MethodGet, "/report", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"theme":"light"`) {
		t.Fatalf("GET /report did not reflect saved light theme: %d", rec.Code)
	}

	// 11. POST /api/notion/check reports missing token cleanly as structured checklist items.
	req = localReq(http.MethodPost, "/api/notion/check", strings.NewReader(`{}`))
	req.Header.Set("X-Daylog-Token", ws.token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"key":"token"`) || !strings.Contains(rec.Body.String(), `"status":"error"`) {
		t.Fatalf("unexpected notion check response: %d %s", rec.Code, rec.Body.String())
	}

	// 12. POST /api/update supports check and install with friendly status responses.
	ws.inspectUpdate = func(_ context.Context, _, cur string) (update.Check, error) {
		return update.Check{Current: cur, Available: "0.99.0", Platform: "darwin-arm64", Upgrade: true}, nil
	}
	ws.applyUpdate = func(_ context.Context, _ string) (updateResult, error) {
		return updateResult{Check: update.Check{Current: version, Available: "0.99.0", Upgrade: true}, Restarted: true}, nil
	}
	req = localReq(http.MethodPost, "/api/update", strings.NewReader(`{"action":"check"}`))
	req.Header.Set("X-Daylog-Token", ws.token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"upgrade_available":true`) {
		t.Fatalf("unexpected update check response: %d %s", rec.Code, rec.Body.String())
	}
	req = localReq(http.MethodPost, "/api/update", strings.NewReader(`{"action":"install"}`))
	req.Header.Set("X-Daylog-Token", ws.token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"version":"0.99.0"`) {
		t.Fatalf("unexpected update install response: %d %s", rec.Code, rec.Body.String())
	}

	// 13. POST /api/analyze handles empty queue and stop cleanly.
	req = localReq(http.MethodPost, "/api/analyze", strings.NewReader(`{"action":"start"}`))
	req.Header.Set("X-Daylog-Token", ws.token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "没有待整理的记录") {
		t.Fatalf("unexpected empty analyze response: %d %s", rec.Code, rec.Body.String())
	}
	req = localReq(http.MethodPost, "/api/analyze", strings.NewReader(`{"action":"stop"}`))
	req.Header.Set("X-Daylog-Token", ws.token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected analyze stop response: %d %s", rec.Code, rec.Body.String())
	}

	// 14. POST /api/usage/reset and POST /api/agent/test validate inputs cleanly.
	req = localReq(http.MethodPost, "/api/usage/reset", strings.NewReader(`{}`))
	req.Header.Set("X-Daylog-Token", ws.token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected usage reset response: %d %s", rec.Code, rec.Body.String())
	}
	req = localReq(http.MethodPost, "/api/agent/test", strings.NewReader(`{"agent":"unknown"}`))
	req.Header.Set("X-Daylog-Token", ws.token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid agent test, got %d", rec.Code)
	}
}

func seedPendingBatches(t *testing.T, s *journal.Store, n int) []string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(s.Root, "batches"), 0700); err != nil {
		t.Fatal(err)
	}
	base := time.Now().UTC().Add(-time.Duration(n+1) * 15 * time.Minute)
	ids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		at := base.Add(time.Duration(i) * 15 * time.Minute)
		b := journal.Batch{
			ID:    journal.ID(at),
			Start: at,
			End:   at.Add(15 * time.Minute),
			Frames: []journal.Frame{{
				ID:   journal.ID(at),
				At:   at,
				App:  "Code",
				File: "dummy.jpg",
			}},
		}
		if err := journal.WriteJSON(filepath.Join(s.Root, "batches", b.ID+".json"), b); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, b.ID)
	}
	return ids
}

func waitAnalyzeDone(t *testing.T, ws *webServer) webAnalyzeJob {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		job := ws.currentAnalyzeJob()
		if !job.Running && job.FinishedAt != nil {
			return job
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("analyze job did not finish: %+v", ws.currentAnalyzeJob())
	return webAnalyzeJob{}
}

func TestWebAnalyzeLimitRetryAndCircuitBreaker(t *testing.T) {
	// 1. Respects custom limit (e.g. 2 out of 5) and retries transient agent_error up to 3 times.
	s := configStore(t)
	seedPendingBatches(t, s, 5)

	attemptsByID := map[string]int{}
	ws := &webServer{
		store:            s,
		token:            "tok",
		analyzeRetryWait: func(context.Context, int) error { return nil },
		analyzeBatch: func(_ context.Context, id string, _ journal.Config) error {
			attemptsByID[id]++
			// First batch fails twice transiently, succeeds on 3rd attempt (retry 2/3).
			if len(attemptsByID) == 1 && attemptsByID[id] < 3 {
				return errors.New("claude: agent_error")
			}
			return nil
		},
	}
	h := ws.routes()
	req := localReq(http.MethodPost, "/api/analyze", strings.NewReader(`{"action":"start","limit":2,"max_retries":3}`))
	req.Header.Set("X-Daylog-Token", ws.token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("start analyze failed: %d %s", rec.Code, rec.Body.String())
	}
	job := waitAnalyzeDone(t, ws)
	if job.Total != 2 || job.QueueTotal != 5 || job.Succeeded != 2 || job.Failed != 0 {
		t.Fatalf("unexpected limit/retry result: %+v", job)
	}

	// 2. Circuit-breaks after 3 consecutive batches exhaust retries (does not touch batch 4 or 5).
	calls := 0
	ws2 := &webServer{
		store:            s,
		token:            "tok",
		analyzeRetryWait: func(context.Context, int) error { return nil },
		analyzeBatch: func(_ context.Context, _ string, _ journal.Config) error {
			calls++
			return errors.New("claude: agent_error")
		},
	}
	h2 := ws2.routes()
	req = localReq(http.MethodPost, "/api/analyze", strings.NewReader(`{"action":"start","limit":5,"max_retries":3}`))
	req.Header.Set("X-Daylog-Token", ws2.token)
	rec = httptest.NewRecorder()
	h2.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("start analyze 2 failed: %d %s", rec.Code, rec.Body.String())
	}
	job2 := waitAnalyzeDone(t, ws2)
	if job2.Completed != 3 || job2.Failed != 3 || calls != 3*4 {
		t.Fatalf("expected 3 consecutive failed batches (12 total calls with 3 retries each), got job=%+v calls=%d", job2, calls)
	}
	if !strings.Contains(job2.Message, "连续 3 段") {
		t.Fatalf("expected consecutive circuit-break message, got %q", job2.Message)
	}

	// 3. Hard systemic failure (daily analysis budget) aborts immediately without retrying.
	hardCalls := 0
	ws3 := &webServer{
		store:            s,
		token:            "tok",
		analyzeRetryWait: func(context.Context, int) error { return nil },
		analyzeBatch: func(_ context.Context, _ string, _ journal.Config) error {
			hardCalls++
			return errors.New("daily analysis budget exhausted")
		},
	}
	h3 := ws3.routes()
	req = localReq(http.MethodPost, "/api/analyze", strings.NewReader(`{"action":"start","limit":5,"max_retries":3}`))
	req.Header.Set("X-Daylog-Token", ws3.token)
	rec = httptest.NewRecorder()
	h3.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("start analyze 3 failed: %d %s", rec.Code, rec.Body.String())
	}
	job3 := waitAnalyzeDone(t, ws3)
	if job3.Completed != 1 || job3.Failed != 1 || hardCalls != 1 {
		t.Fatalf("expected immediate systemic abort on 1st call, got job=%+v calls=%d", job3, hardCalls)
	}
}

func TestExplainErrorPreservesActionableMessages(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"Daylog is not running", "未运行"},
		{"analysis paused by power policy; --allow-battery explicitly overrides it", "--allow-battery"},
		{"endpoint requires HTTPS, except loopback local models", "HTTPS"},
		{"limit must be 1..256", "1–256"},
	}
	for _, tc := range cases {
		got := explainError(errors.New(tc.in)).Error()
		if !strings.Contains(got, tc.want) {
			t.Fatalf("explainError(%q) = %q, want substring %q", tc.in, got, tc.want)
		}
	}
}

func TestWebDaemonSetLoginTogglesStartupState(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	s, err := journal.Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}

	// Verify real unsupported-OS rejection creates no plist.
	if !service.Supported() {
		rawWS := &webServer{store: s, token: "tok-raw"}
		rawH := rawWS.routes()
		req := localReq(http.MethodPost, "/api/daemon", strings.NewReader(`{"action":"set_login","login":true}`))
		req.Header.Set("X-Daylog-Token", rawWS.token)
		rec := httptest.NewRecorder()
		rawH.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "不支持开机自启") {
			t.Fatalf("expected 400 unsupported login startup on Linux, got %d %s", rec.Code, rec.Body.String())
		}
		if _, err := os.Stat(filepath.Join(home, "Library", "LaunchAgents")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected LaunchAgents dir created: %v", err)
		}
		stateRec := httptest.NewRecorder()
		rawH.ServeHTTP(stateRec, localReq(http.MethodGet, "/api/state", nil))
		var st webStateResponse
		if err := json.Unmarshal(stateRec.Body.Bytes(), &st); err != nil {
			t.Fatal(err)
		}
		if st.LoginStartupSupported {
			t.Fatalf("expected login_startup_supported=false on unsupported OS")
		}
	}

	loginEnabled := false
	ws := &webServer{
		store:         s,
		token:         "tok-login",
		setLogin:      func(v bool) error { loginEnabled = v; return nil },
		startsAtLogin: func() bool { return loginEnabled },
	}
	h := ws.routes()

	// Missing login flag is rejected.
	req := localReq(http.MethodPost, "/api/daemon", strings.NewReader(`{"action":"set_login"}`))
	req.Header.Set("X-Daylog-Token", ws.token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when login field missing, got %d %s", rec.Code, rec.Body.String())
	}

	// Enable login startup.
	req = localReq(http.MethodPost, "/api/daemon", strings.NewReader(`{"action":"set_login","login":true}`))
	req.Header.Set("X-Daylog-Token", ws.token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("enable set_login failed: %d %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		OK      bool             `json:"ok"`
		Message string           `json:"message"`
		State   webStateResponse `json:"state"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || !resp.State.Status.StartAtLogin {
		t.Fatalf("expected start_at_login=true after enable, got %+v", resp.State.Status)
	}

	// Disable login startup.
	req = localReq(http.MethodPost, "/api/daemon", strings.NewReader(`{"action":"set_login","login":false}`))
	req.Header.Set("X-Daylog-Token", ws.token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("disable set_login failed: %d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || resp.State.Status.StartAtLogin {
		t.Fatalf("expected start_at_login=false after disable, got %+v", resp.State.Status)
	}
}

func TestWebClearKeychainUnavailableAndValidationField(t *testing.T) {
	s, err := journal.Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	cfg, err := journal.ReadConfig(s.Root)
	if err != nil {
		t.Fatal(err)
	}
	cfg.AI.APIKey = "sk-local-plain"
	if err := journal.WriteJSON(filepath.Join(s.Root, "config.json"), cfg); err != nil {
		t.Fatal(err)
	}

	// Clear succeeds even if deleteSecret returns Keychain unavailable (Linux fallback).
	ws := &webServer{
		store:        s,
		token:        "tok-clear",
		deleteSecret: func() error { return errors.New("Keychain unavailable outside macOS") },
	}
	h := ws.routes()
	body, _ := json.Marshal(webConfigSaveRequest{Config: cfg, APIKeyAction: "clear"})
	req := localReq(http.MethodPost, "/api/config", bytes.NewReader(body))
	req.Header.Set("X-Daylog-Token", ws.token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on clear when keychain unavailable, got %d %s", rec.Code, rec.Body.String())
	}
	reloaded, err := journal.ReadConfig(s.Root)
	if err != nil || reloaded.AI.APIKey != "" {
		t.Fatalf("expected plain api_key cleared, got %q %v", reloaded.AI.APIKey, err)
	}

	// Invalid agent timeout returns localized Chinese error and field hint.
	bad := reloaded
	bad.Agent.TimeoutSeconds = 5
	body, _ = json.Marshal(webConfigSaveRequest{Config: bad, APIKeyAction: "keep"})
	req = localReq(http.MethodPost, "/api/config", bytes.NewReader(body))
	req.Header.Set("X-Daylog-Token", ws.token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid timeout, got %d %s", rec.Code, rec.Body.String())
	}
	var errResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
		t.Fatal(err)
	}
	if errResp["field"] != "agent-timeout" || !strings.Contains(errResp["error"].(string), "10–600") {
		t.Fatalf("expected localized timeout error with field hint, got %+v", errResp)
	}
}
