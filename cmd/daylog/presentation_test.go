package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"runtime"
	"strings"
	"testing"

	"daylog/internal/journal"
	"daylog/internal/native"
)

func commandOutput(t *testing.T, args ...string) ([]byte, error) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	previous := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = previous; r.Close(); w.Close() }()
	// Complete JSON diaries can exceed the OS pipe capacity. Drain concurrently
	// so the harness does not deadlock before execute returns.
	type captured struct {
		data []byte
		err  error
	}
	done := make(chan captured, 1)
	go func() { data, err := io.ReadAll(r); done <- captured{data, err} }()
	err = execute(args)
	w.Close()
	os.Stdout = previous
	result := <-done
	if result.err != nil {
		t.Fatal(result.err)
	}
	return result.data, err
}

func TestQueryCommandsRequireExplicitJSON(t *testing.T) {
	s := configStore(t)
	t.Setenv("DAYLOG_AGENT_SEARCH_PATH", t.TempDir())
	for _, command := range []string{"version", "--version", "init", "config", "agents", "pending", "today"} {
		t.Run(command, func(t *testing.T) {
			data, err := commandOutput(t, "--data", s.Root, command)
			if err != nil || len(bytes.TrimSpace(data)) == 0 || json.Valid(data) {
				t.Fatalf("default output is not readable: %s (%v)", data, err)
			}
			data, err = commandOutput(t, "--data", s.Root, command, "--json")
			if err != nil || !json.Valid(data) {
				t.Fatalf("JSON contract broken: %s (%v)", data, err)
			}
		})
	}
}

func TestConfigDisplayHidesKeyButExplicitExportPreservesIt(t *testing.T) {
	s := configStore(t)
	var out bytes.Buffer
	key := "fixture-only-key"
	if err := configure(s, []string{"--api-key", key}, strings.NewReader(""), &out, func(string) error { t.Fatal("unexpected keychain access"); return nil }); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := configure(s, nil, strings.NewReader(""), &out, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), key) || !strings.Contains(out.String(), "内容隐藏") {
		t.Fatal("default display leaked a key or lost its configured state")
	}
	out.Reset()
	if err := configure(s, []string{"--json"}, strings.NewReader(""), &out, nil); err != nil {
		t.Fatal(err)
	}
	var config journal.Config
	if err := json.Unmarshal(out.Bytes(), &config); err != nil || config.AI.APIKey != "<REDACTED>" || strings.Contains(out.String(), key) {
		t.Fatal("default JSON exposed a key")
	}
	out.Reset()
	if err := configure(s, []string{"--json", "--show-secrets"}, strings.NewReader(""), &out, nil); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out.Bytes(), &config); err != nil || config.AI.APIKey != key {
		t.Fatal("explicit JSON is no longer a complete config")
	}
}

func TestDoctorDisplayDistinguishesPolicyAndConfiguration(t *testing.T) {
	var out bytes.Buffer
	writeDoctor(&out, "/fixture", native.Environment{OnBattery: true, BatteryPercent: 70}, journal.DefaultConfig(), true)
	permissionText := "未授权"
	if runtime.GOOS == "windows" {
		permissionText = "当前用户桌面"
	}
	for _, want := range []string{"电池供电", "接通电源后再处理", permissionText} {
		if !strings.Contains(out.String(), want) {
			t.Fatal("diagnostic state not explained")
		}
	}
	out.Reset()
	writeDoctor(&out, "/fixture", native.Environment{}, journal.DefaultConfig(), false)
	if !strings.Contains(out.String(), "暂不能判断整理策略") || strings.Contains(out.String(), "允许整理") {
		t.Fatal("invalid config produced reassuring policy")
	}
}

func TestWindowDisplayRemovesTerminalControlCharacters(t *testing.T) {
	var out bytes.Buffer
	writeWindows(&out, []native.Window{{ID: 42, App: "fixture", Title: "title\x1b[2J\nnext"}})
	if strings.Contains(out.String(), "\x1b") || !strings.Contains(out.String(), "42") {
		t.Fatal("window title can control terminal output")
	}
}

func TestDoctorDegradesGracefullyWithoutDesktopCaptureAndExplains0700(t *testing.T) {
	var out bytes.Buffer
	writeDoctorWithEnvError(&out, "/fixture", native.Environment{}, errors.New("desktop capture requires macOS or Windows"), journal.DefaultConfig(), true)
	if !strings.Contains(out.String(), "当前系统不支持桌面截屏探测") || !strings.Contains(out.String(), "配置检查") || !strings.Contains(out.String(), "数据目录") {
		t.Fatalf("unexpected degraded doctor output:\n%s", out.String())
	}

	s := configStore(t)
	t.Setenv("DAYLOG_AGENT_SEARCH_PATH", t.TempDir())
	data, err := commandOutput(t, "--data", s.Root, "doctor", "--json")
	if err != nil {
		t.Fatalf("doctor --json failed: %v (%s)", err, data)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("doctor --json invalid JSON: %v", err)
	}
	if doc["config_valid"] != true {
		t.Fatalf("expected config_valid=true, got %+v", doc)
	}

	explained := explainError(errors.New("data directory must be a private directory (0700)")).Error()
	if !strings.Contains(explained, "chmod 700") {
		t.Fatalf("expected chmod 700 hint, got %q", explained)
	}
}
