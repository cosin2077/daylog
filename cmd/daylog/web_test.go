package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"daylog/internal/journal"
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
		store:     s,
		token:     "test-csrf-token-1234",
		setSecret: func(k string) error { savedKeychain = k; return nil },
		getSecret: func() string { return savedKeychain },
	}
	h := ws.routes()

	// 1. Index renders HTML with CSP and CSRF token.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "test-csrf-token-1234") {
		t.Fatalf("GET / missing injected CSRF token")
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") {
		t.Fatalf("unexpected CSP: %q", csp)
	}

	// 2. GET /api/state never leaks raw API key.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/state", nil))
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
	req := httptest.NewRequest(http.MethodPost, "/api/config", bytes.NewReader(body))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF token, got %d", rec.Code)
	}

	// 4. POST /api/config from non-loopback Origin is rejected.
	req = httptest.NewRequest(http.MethodPost, "/api/config", bytes.NewReader(body))
	req.Header.Set("X-Daylog-Token", ws.token)
	req.Header.Set("Origin", "https://evil.example")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-site origin, got %d", rec.Code)
	}

	// 5. POST /api/config with valid token preserves secret and saves privacy/Ollama updates.
	nextCfg := cfg
	nextCfg.DeleteAfterAnalysis = true
	nextCfg.BlockedApps = []string{"com.1password.1password", "com.1password.1password"}
	nextCfg.BlockedTitleKeywords = []string{"无痕", "Incognito"}
	nextCfg.AI.APIKey = "" // UI never holds raw key
	body, _ = json.Marshal(webConfigSaveRequest{Config: nextCfg, APIKeyAction: "keep"})
	req = httptest.NewRequest(http.MethodPost, "/api/config", bytes.NewReader(body))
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
	if !reloaded.DeleteAfterAnalysis || len(reloaded.BlockedApps) != 1 || len(reloaded.BlockedTitleKeywords) != 2 {
		t.Fatalf("privacy fields not saved cleanly: %+v", reloaded)
	}

	// 6. POST /api/config set_keychain saves secret via callback and clears plain config key.
	body, _ = json.Marshal(webConfigSaveRequest{Config: reloaded, APIKeyAction: "set_keychain", APIKey: "sk-keychain-999"})
	req = httptest.NewRequest(http.MethodPost, "/api/config", bytes.NewReader(body))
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

	// 7. POST /api/forget works and validates bounds.
	req = httptest.NewRequest(http.MethodPost, "/api/forget", strings.NewReader(`{"minutes":15}`))
	req.Header.Set("X-Daylog-Token", ws.token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 forget, got %d: %s", rec.Code, rec.Body.String())
	}

	// 8. POST /api/notion requires token on initial setup and rejects invalid input cleanly.
	req = httptest.NewRequest(http.MethodPost, "/api/notion", strings.NewReader(`{"page":"https://www.notion.so/0123456789abcdef0123456789abcdef","timezone":"Asia/Shanghai"}`))
	req.Header.Set("X-Daylog-Token", ws.token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Notion API Token") {
		t.Fatalf("expected 400 requiring Notion API Token, got %d: %s", rec.Code, rec.Body.String())
	}

	// 9. GET /report returns lightweight HTML with lazy-frame CSP, and /api/frame/ rejects traversal.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/report", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "img-src 'self' data:") {
		t.Fatalf("GET /report failed or missing live CSP: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/frame/invalid-frame-id", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for invalid frame id, got %d", rec.Code)
	}

	// 10. POST /api/theme persists default theme to config.json and propagates to /report.
	req = httptest.NewRequest(http.MethodPost, "/api/theme", strings.NewReader(`{"theme":"light"}`))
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
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/report", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"theme":"light"`) {
		t.Fatalf("GET /report did not reflect saved light theme: %d", rec.Code)
	}

	// 11. POST /api/notion/check reports missing token cleanly as structured checklist items.
	req = httptest.NewRequest(http.MethodPost, "/api/notion/check", strings.NewReader(`{}`))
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
	req = httptest.NewRequest(http.MethodPost, "/api/update", strings.NewReader(`{"action":"check"}`))
	req.Header.Set("X-Daylog-Token", ws.token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"upgrade_available":true`) {
		t.Fatalf("unexpected update check response: %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodPost, "/api/update", strings.NewReader(`{"action":"install"}`))
	req.Header.Set("X-Daylog-Token", ws.token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"version":"0.99.0"`) {
		t.Fatalf("unexpected update install response: %d %s", rec.Code, rec.Body.String())
	}

	// 13. POST /api/analyze handles empty queue and stop cleanly.
	req = httptest.NewRequest(http.MethodPost, "/api/analyze", strings.NewReader(`{"action":"start"}`))
	req.Header.Set("X-Daylog-Token", ws.token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "没有待整理的记录") {
		t.Fatalf("unexpected empty analyze response: %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodPost, "/api/analyze", strings.NewReader(`{"action":"stop"}`))
	req.Header.Set("X-Daylog-Token", ws.token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected analyze stop response: %d %s", rec.Code, rec.Body.String())
	}

	// 14. POST /api/usage/reset and POST /api/agent/test validate inputs cleanly.
	req = httptest.NewRequest(http.MethodPost, "/api/usage/reset", strings.NewReader(`{}`))
	req.Header.Set("X-Daylog-Token", ws.token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected usage reset response: %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodPost, "/api/agent/test", strings.NewReader(`{"agent":"unknown"}`))
	req.Header.Set("X-Daylog-Token", ws.token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid agent test, got %d", rec.Code)
	}
}
