package journal

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"daylog/internal/native"
)

type staticSource struct{}

func (staticSource) Environment(context.Context) (native.Environment, error) {
	return native.Environment{Permission: true, BatteryPercent: 100, App: "com.test.app"}, nil
}
func (staticSource) Capture(context.Context, native.CaptureOptions) ([]byte, error) {
	return nil, native.ErrBlocked
}

func TestRunnerReloadControlHotAppliesConfig(t *testing.T) {
	parent := ""
	if runtime.GOOS != "windows" {
		parent = "/tmp"
	}
	base, err := os.MkdirTemp(parent, "dlrel-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	s, err := Open(filepath.Join(base, "d"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	cfg, err := ReadConfig(s.Root)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Agent.Enabled = false
	cfg.AI.Enabled = false
	cfg.IdleSeconds = 1200
	if err := WriteJSON(filepath.Join(s.Root, "config.json"), cfg); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &Runner{Store: s, Config: cfg, Source: staticSource{}}
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()

	// Wait for IPC listener to come up.
	var st Status
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st, err = SendControl(s.Root, Control{Op: "status"})
		if err == nil {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("daemon never became ready: %v", err)
	}
	if st.IdleAfterSeconds != 1200 {
		t.Fatalf("initial idle = %d, want 1200", st.IdleAfterSeconds)
	}

	// Update config on disk and send reload control.
	cfg.IdleSeconds = 480
	cfg.DeleteAfterAnalysis = true
	cfg.BlockedApps = append(cfg.BlockedApps, "com.example.secret")
	if err := WriteJSON(filepath.Join(s.Root, "config.json"), cfg); err != nil {
		t.Fatal(err)
	}

	st, err = SendControl(s.Root, Control{Op: "reload"})
	if err != nil {
		t.Fatalf("reload control failed: %v", err)
	}
	if st.IdleAfterSeconds != 480 {
		t.Fatalf("reloaded idle = %d, want 480", st.IdleAfterSeconds)
	}
	live := r.CurrentConfig()
	if !live.DeleteAfterAnalysis || live.IdleSeconds != 480 || !MatchesBlockedApp("com.example.secret", live.BlockedApps) {
		t.Fatalf("runner config not updated live: %+v", live)
	}

	_, _ = SendControl(s.Root, Control{Op: "stop"})
	cancel()
	select {
	case runErr := <-done:
		if runErr != nil {
			t.Fatalf("runner returned error: %v", runErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("runner did not exit cleanly")
	}
}
