package journal

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"daylog/internal/native"
)

type privacyStubSource struct {
	env native.Environment
	img []byte
}

func (p *privacyStubSource) Environment(context.Context) (native.Environment, error) {
	return p.env, nil
}
func (p *privacyStubSource) Capture(context.Context, native.CaptureOptions) ([]byte, error) {
	return p.img, nil
}

func privacyTestJPEG(t *testing.T, shade uint8) []byte {
	t.Helper()
	im := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			im.Set(x, y, color.RGBA{R: shade, G: shade, B: shade, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, im, &jpeg.Options{Quality: 70}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDefaultPrivacyConfigAndHelpers(t *testing.T) {
	c := DefaultConfig()
	if len(c.BlockedApps) == 0 || len(c.BlockedTitleKeywords) == 0 {
		t.Fatal("default config should ship with privacy defaults")
	}
	if !MatchesBlockedApp("com.1password.1password", c.BlockedApps) || !MatchesBlockedApp("1PASSWORD.EXE", c.BlockedApps) || !MatchesBlockedApp("1password.exe", []string{"1Password"}) {
		t.Fatal("password manager not blocked by default")
	}
	if !MatchesBlockedTitle("Bank Login — Google Chrome (Incognito)", c.BlockedTitleKeywords) || !MatchesBlockedTitle("隐私浏览 - Safari", c.BlockedTitleKeywords) {
		t.Fatal("private browsing title not blocked by default")
	}
	if MatchesBlockedTitle("main.go - Visual Studio Code", c.BlockedTitleKeywords) {
		t.Fatal("normal editor title falsely blocked")
	}
	if !IsLocalEndpoint(OllamaDefaultEndpoint) || !IsLocalEndpoint(LMStudioDefaultEndpoint) || !IsLocalEndpoint("http://localhost:8080/v1/chat/completions") {
		t.Fatal("loopback endpoints not recognized as local")
	}
	if IsLocalEndpoint("https://api.example.com/v1/chat/completions") {
		t.Fatal("remote endpoint misclassified as local")
	}
}

func TestReadConfigUpgradesLegacyEmptyPrivacyDefaultsAndPreservesExplicitClear(t *testing.T) {
	dir := t.TempDir()
	// Legacy pre-v0.17 config: had `"blocked_apps": []` and no `"blocked_title_keywords"`.
	legacy := `{"interval_seconds":30,"height":720,"jpeg_quality":60,"idle_after_seconds":1200,"min_save_seconds":90,"heartbeat_seconds":300,"change_threshold":0.005,"batch_seconds":900,"target_images_per_batch":4,"max_observation_gap_seconds":300,"max_images_per_day":1536,"max_images_per_batch":8,"raw_retention_days":3,"report_retention_days":90,"max_storage_bytes":268435456,"max_pending_batches":96,"blocked_apps":[]}`
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	upgraded, err := ReadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(upgraded.BlockedApps) != len(DefaultBlockedApps()) || len(upgraded.BlockedTitleKeywords) != len(DefaultBlockedTitleKeywords()) {
		t.Fatalf("legacy config did not receive privacy defaults: apps=%d titles=%d", len(upgraded.BlockedApps), len(upgraded.BlockedTitleKeywords))
	}

	// Explicit clear in v0.17+: both fields are serialized as [] and must stay empty on reload.
	upgraded.BlockedApps = []string{}
	upgraded.BlockedTitleKeywords = []string{}
	if err := WriteJSON(filepath.Join(dir, "config.json"), upgraded); err != nil {
		t.Fatal(err)
	}
	reloaded, err := ReadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.BlockedApps) != 0 || len(reloaded.BlockedTitleKeywords) != 0 {
		t.Fatalf("explicitly cleared privacy lists were not preserved: apps=%v titles=%v", reloaded.BlockedApps, reloaded.BlockedTitleKeywords)
	}
}

func TestRunnerBlocksSensitiveWindowTitle(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	c := DefaultConfig()
	c.MinSaveSeconds = 10
	c.IntervalSeconds = 10
	src := &privacyStubSource{
		env: native.Environment{
			Permission:     true,
			BatteryPercent: 100,
			App:            "com.google.Chrome",
			WindowTitle:    "New Incognito Tab - Google Chrome",
		},
		img: privacyTestJPEG(t, 10),
	}
	r := &Runner{Store: s, Config: c, Source: src}
	r.step(context.Background(), time.Now())
	if r.status.SkippedBlocked != 1 || r.status.Saved != 0 {
		t.Fatalf("incognito window was not blocked: skipped=%d saved=%d", r.status.SkippedBlocked, r.status.Saved)
	}
}

func TestDeleteAfterAnalysisRemovesRawFramesImmediately(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	c := DefaultConfig()
	c.DeleteAfterAnalysis = true
	if err := WriteJSON(filepath.Join(s.Root, "config.json"), c); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Add(-20 * time.Minute)
	f, err := s.SaveFrame(now, "com.apple.Terminal", privacyTestJPEG(t, 42), c)
	if err != nil {
		t.Fatal(err)
	}
	b := Batch{
		SchemaVersion: 2,
		ID:            ID(now),
		Start:         now,
		End:           now.Add(2 * time.Minute),
		MaxGapSeconds: 300,
		Frames:        []Frame{f},
		Observations:  []Observation{{At: now, App: f.App, FrameID: f.ID, State: "sampled"}},
	}
	if err := s.SaveDraft(b); err != nil {
		t.Fatal(err)
	}
	if err := s.SealDraft(b, c); err != nil {
		t.Fatal(err)
	}
	framePath, err := s.FramePath(f)
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(map[string]any{
		"schema_version": 2,
		"batch_id":       b.ID,
		"segments": []map[string]any{{
			"title":      "编写测试",
			"summary":    "在终端运行测试。",
			"category":   "写代码",
			"confidence": "high",
			"evidence":   []string{f.ID},
		}},
	})
	if err := s.CommitAnalysis(b.ID, payload, "api", "local-vl"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(framePath); !os.IsNotExist(err) {
		t.Fatalf("raw frame was not deleted after analysis: %v", err)
	}
}

func TestCloudAPIRefusesBlockedAppAndRedactsContext(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	c := DefaultConfig()
	c.AI.Enabled = true
	c.AI.Endpoint = "https://api.example.com/v1/chat/completions"
	c.AI.Model = "vision-test"
	c.BlockedApps = []string{"com.1password.1password"}
	now := time.Now().UTC().Add(-10 * time.Minute)
	f, err := s.SaveFrame(now, "com.1password.1password", privacyTestJPEG(t, 15), c)
	if err != nil {
		t.Fatal(err)
	}
	b := Batch{
		SchemaVersion: 2,
		ID:            ID(now),
		Start:         now,
		End:           now.Add(2 * time.Minute),
		MaxGapSeconds: 300,
		Frames:        []Frame{f},
		Observations:  []Observation{{At: now, App: f.App, FrameID: f.ID, State: "sampled"}},
		Context:       []TaskContext{{TaskID: "t1", Title: "check sk-secret12345678", Summary: "token=abc123456"}},
	}
	if err := s.SaveDraft(b); err != nil {
		t.Fatal(err)
	}
	if err := s.SealDraft(b, c); err != nil {
		t.Fatal(err)
	}
	meta := string(inputMetadata(b))
	if strings.Contains(meta, "sk-secret12345678") || strings.Contains(meta, "abc123456") {
		t.Fatalf("inputMetadata leaked credential from prior context: %s", meta)
	}
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(500)
	}))
	defer srv.Close()
	if err := s.analyzeAPI(context.Background(), b.ID, c, "key", srv.Client(), false); err == nil || !strings.Contains(err.Error(), "隐私策略拒绝上传") {
		t.Fatalf("cloud API did not reject blocked app batch: %v", err)
	}
	if called {
		t.Fatal("cloud endpoint was called for a blocked-app batch")
	}
}

func TestStoreForgetRemovesRecentDataAndPreservesEarlierHistory(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	c := DefaultConfig()
	now := time.Now().UTC()
	oldTime := now.Add(-2 * time.Hour)
	recentTime := now.Add(-5 * time.Minute)

	// Old batch (must survive)
	oldFrame, err := s.SaveFrame(oldTime, "com.apple.Terminal", privacyTestJPEG(t, 1), c)
	if err != nil {
		t.Fatal(err)
	}
	oldBatch := Batch{
		SchemaVersion: 2,
		ID:            ID(oldTime),
		Start:         oldTime,
		End:           oldTime.Add(5 * time.Minute),
		MaxGapSeconds: 300,
		Frames:        []Frame{oldFrame},
		Observations:  []Observation{{At: oldTime, App: oldFrame.App, FrameID: oldFrame.ID, State: "sampled"}},
	}
	if err := s.SaveDraft(oldBatch); err != nil {
		t.Fatal(err)
	}
	if err := s.SealDraft(oldBatch, c); err != nil {
		t.Fatal(err)
	}

	// Recent pending batch (must be deleted)
	recentFrame, err := s.SaveFrame(recentTime, "com.google.Chrome", privacyTestJPEG(t, 2), c)
	if err != nil {
		t.Fatal(err)
	}
	recentBatch := Batch{
		SchemaVersion: 2,
		ID:            ID(recentTime),
		Start:         recentTime,
		End:           recentTime.Add(2 * time.Minute),
		MaxGapSeconds: 300,
		Frames:        []Frame{recentFrame},
		Observations:  []Observation{{At: recentTime, App: recentFrame.App, FrameID: recentFrame.ID, State: "sampled"}},
	}
	if err := s.SaveDraft(recentBatch); err != nil {
		t.Fatal(err)
	}
	if err := s.SealDraft(recentBatch, c); err != nil {
		t.Fatal(err)
	}

	// Recent draft frame (must be deleted)
	draftTime := now.Add(-1 * time.Minute)
	draftFrame, err := s.SaveFrame(draftTime, "com.google.Chrome", privacyTestJPEG(t, 3), c)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveDraft(Batch{
		SchemaVersion: 2,
		ID:            ID(draftTime),
		Start:         draftTime,
		End:           draftTime.Add(time.Minute),
		MaxGapSeconds: 300,
		Frames:        []Frame{draftFrame},
		Observations:  []Observation{{At: draftTime, App: draftFrame.App, FrameID: draftFrame.ID, State: "sampled"}},
	}); err != nil {
		t.Fatal(err)
	}

	res, err := s.Forget(now.Add(-15 * time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if res.DeletedFrames != 2 || res.DeletedBatches != 1 {
		t.Fatalf("unexpected forget counts: %+v", res)
	}
	pending, err := s.Pending(0)
	if err != nil || len(pending) != 1 || pending[0].ID != oldBatch.ID {
		t.Fatalf("old batch was not preserved or recent batch survived: %+v %v", pending, err)
	}
	if _, err := os.Stat(filepath.Join(s.Root, "draft.json")); !os.IsNotExist(err) {
		t.Fatal("recent draft.json was not removed")
	}
	if _, err := s.FramePath(oldFrame); err != nil {
		t.Fatalf("old frame was deleted: %v", err)
	}
}
