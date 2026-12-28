package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"daylog/internal/journal"
	"daylog/internal/service"
)

func TestStartPreparesOnceAndRecoversPermissionOrPause(t *testing.T) {
	for _, tc := range []struct {
		name                                               string
		running, paused, permissionLost, deny, failInstall bool
		want                                               string
	}{
		{name: "first_run", want: "permission,install,clear_pause,launch"},
		{name: "already_running", running: true},
		{name: "resume", running: true, paused: true, want: "resume"},
		{name: "permission_refresh", running: true, permissionLost: true, want: "permission,stop,install,clear_pause,launch"},
		{name: "denied", deny: true, want: "permission"},
		{name: "install_failed", failInstall: true, want: "permission,install"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			running, paused, permissionLost := tc.running, tc.paused, tc.permissionLost
			var calls []string
			a := startActions{
				clearPause: func() error { calls = append(calls, "clear_pause"); paused = false; return nil },
				permission: func(context.Context, string) error {
					calls = append(calls, "permission")
					if tc.deny {
						return errors.New("denied")
					}
					return nil
				},
				install: func() error {
					calls = append(calls, "install")
					if tc.failInstall {
						return errors.New("install failed")
					}
					return nil
				},
				launch: func() error { calls = append(calls, "launch"); running = true; permissionLost = false; return nil },
				resume: func() error { calls = append(calls, "resume"); paused = false; return nil },
				stop:   func() error { calls = append(calls, "stop"); running = false; return nil },
				status: func() (journal.Status, error) {
					if !running {
						return journal.Status{}, errors.New("not running")
					}
					s := journal.Status{UpdatedAt: time.Now(), Paused: paused}
					if permissionLost {
						s.Error = "screen_permission_required"
					}
					return s, nil
				},
			}
			status, err := startWith(context.Background(), "fixture", a)
			if (err != nil) != (tc.deny || tc.failInstall) {
				t.Fatalf("unexpected result: %v", err)
			}
			if got := strings.Join(calls, ","); got != tc.want {
				t.Fatalf("calls %q; want %q", got, tc.want)
			}
			if err == nil && (status.Paused || status.Error != "") {
				t.Fatalf("start did not recover state: %+v", status)
			}
		})
	}
}

func TestTodayInitializesAndExplainsHowToStart(t *testing.T) {
	root := filepath.Join(t.TempDir(), "data")
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	defer func() { os.Stdout = old; r.Close(); w.Close() }()
	err = execute([]string{"--data", root, "today"})
	w.Close()
	os.Stdout = old
	out, _ := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "daylog start") {
		t.Fatalf("missing first-run guidance: %s", out)
	}
	if _, err = journal.ReadConfig(root); err != nil {
		t.Fatal("query still requires manual init", err)
	}
	if _, err = os.Stat(filepath.Join(root, "run.sock")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("query started recording")
	}
}

func TestRuntimeReadyWaitsForPublishedStatus(t *testing.T) {
	calls := 0
	status, err := waitRuntimeReady(context.Background(), func() (journal.Status, error) {
		calls++
		if calls < 3 {
			return journal.Status{}, nil
		}
		return journal.Status{PID: 42, UpdatedAt: time.Now()}, nil
	}, false)
	if err != nil || calls != 3 || status.PID != 42 {
		t.Fatal("accepted launch acknowledgement before daemon readiness")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err = waitRuntimeReady(ctx, func() (journal.Status, error) { return journal.Status{}, errors.New("not started") }, false); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("failed launch was reported as restarted")
	}
}

func TestRuntimeReadyAcceptsPreservedPause(t *testing.T) {
	status, err := waitRuntimeReady(context.Background(), func() (journal.Status, error) { return journal.Status{Paused: true, UpdatedAt: time.Now()}, nil }, true)
	if err != nil || !status.Paused {
		t.Fatal(status, err)
	}
}

func TestStartRejectsConflictingLoginFlags(t *testing.T) {
	root := filepath.Join(t.TempDir(), "data")
	err := execute([]string{"--data", root, "start", "--login", "--no-login"})
	if err == nil || !strings.Contains(err.Error(), "不能同时使用") {
		t.Fatalf("expected conflict error for --login --no-login, got %v", err)
	}
}

func TestStatusReportsLoginStartupState(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := filepath.Join(t.TempDir(), "data")
	if err := execute([]string{"--data", root, "init"}); err != nil {
		t.Fatal(err)
	}
	if !service.Supported() {
		if err := setLoginStartup(root, true); err == nil || !strings.Contains(err.Error(), "不支持开机自启") {
			t.Fatalf("expected unsupported login startup error on non-darwin/windows, got %v", err)
		}
		if _, err := os.Stat(filepath.Join(home, "Library", "LaunchAgents")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected LaunchAgents dir created on unsupported OS: %v", err)
		}
		out, err := commandOutput(t, "--data", root, "status", "--json")
		if err != nil {
			t.Fatal(err)
		}
		var res statusResult
		if err := json.Unmarshal(out, &res); err != nil {
			t.Fatal(err)
		}
		if res.StartAtLogin {
			t.Fatalf("expected start_at_login=false on unsupported OS, got %+v", res)
		}
		return
	}
	if err := setLoginStartup(root, true); err != nil {
		t.Fatal(err)
	}
	out, err := commandOutput(t, "--data", root, "status", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var res statusResult
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatal(err)
	}
	if !res.StartAtLogin {
		t.Fatalf("expected start_at_login=true, got %+v", res)
	}
	textOut, err := commandOutput(t, "--data", root, "status")
	if err != nil || !strings.Contains(string(textOut), "开机自启  已开启") {
		t.Fatalf("expected compact status to show enabled login startup, got %q %v", textOut, err)
	}
	if err := setLoginStartup(root, false); err != nil {
		t.Fatal(err)
	}
	out, err = commandOutput(t, "--data", root, "status", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatal(err)
	}
	if res.StartAtLogin {
		t.Fatalf("expected start_at_login=false after disable, got %+v", res)
	}
}
