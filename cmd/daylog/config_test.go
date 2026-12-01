package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"daylog/internal/journal"
)

func TestHelpAliasesDoNotCreateData(t *testing.T) {
	for _, args := range [][]string{nil, {"-h"}, {"--help"}, {"help"}, {"config", "-h"}, {"report", "-h"}} {
		root := filepath.Join(t.TempDir(), "unused")
		old := os.Stdout
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		os.Stdout = w
		err = execute(append([]string{"--data", root}, args...))
		w.Close()
		os.Stdout = old
		out, _ := io.ReadAll(r)
		r.Close()
		if err != nil || !bytes.Contains(out, []byte("Daylog")) {
			t.Fatalf("help failed: %v", err)
		}
		if _, err = os.Stat(root); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("help created or migrated data")
		}
	}
}

func configStore(t *testing.T) *journal.Store {
	t.Helper()
	s, err := journal.Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Init(); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestAgentOrderWithAPIFallbackConfiguration(t *testing.T) {
	s := configStore(t)
	args := []string{"--agent", "claude,hermes", "--api-fallback", "--endpoint", "https://api.example.com/v1/chat/completions", "--model", "primary", "--fallback-models", "second"}
	if err := configure(s, args, strings.NewReader(""), io.Discard, func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	c, err := journal.ReadConfig(s.Root)
	if err != nil || strings.Join(c.Agent.Order, ",") != "claude,hermes" || !c.AI.Enabled || !c.AI.FallbackAfterAgents || len(c.AI.FallbackModels) != 1 {
		t.Fatal("fallback config lost priority")
	}
	if err = configure(s, []string{"--agent", "claude,hermes"}, strings.NewReader(""), io.Discard, func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	c, _ = journal.ReadConfig(s.Root)
	if c.AI.Enabled {
		t.Fatal("agent-only mode still sends to API")
	}
}

func TestLLMConfigPreservesPreferencesAndKeepsKeyOutOfFiles(t *testing.T) {
	s := configStore(t)
	c := journal.DefaultConfig()
	c.Quality = 73
	c.BlockedApps = []string{"private.fixture"}
	if err := journal.WriteJSON(filepath.Join(s.Root, "config.json"), c); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	stored := ""
	err := configure(s, []string{"--endpoint", "https://api.example.com/v1/chat/completions", "--model", "vision-fixture", "--api-key-stdin"}, strings.NewReader("fixture-only-secret\n"), &out, func(key string) error { stored = key; return nil })
	if err != nil {
		t.Fatal(err)
	}
	after, err := journal.ReadConfig(s.Root)
	if err != nil || !after.AI.Enabled || after.AI.Model != "vision-fixture" || after.Quality != 73 || len(after.BlockedApps) != 1 {
		t.Fatalf("preferences or model config lost: %v", err)
	}
	if stored != "fixture-only-secret" {
		t.Fatal("key did not reach credential store")
	}
	raw, _ := os.ReadFile(filepath.Join(s.Root, "config.json"))
	if bytes.Contains(raw, []byte(stored)) || strings.Contains(out.String(), stored) {
		t.Fatal("credential persisted to config or echoed")
	}
	if err = configure(s, []string{"--agent", "auto"}, strings.NewReader(""), &out, func(string) error { t.Fatal("unexpected credential write"); return nil }); err != nil {
		t.Fatal(err)
	}
	after, err = journal.ReadConfig(s.Root)
	if err != nil || after.AI.Enabled || !after.Agent.Enabled || len(after.Agent.Order) != len(journal.DefaultConfig().Agent.Order) || after.Quality != 73 {
		t.Fatal("switch back to agents did not preserve preferences")
	}
}

func TestInvalidLLMConfigDoesNotWriteConfigurationOrCredential(t *testing.T) {
	s := configStore(t)
	before, _ := os.ReadFile(filepath.Join(s.Root, "config.json"))
	for _, args := range [][]string{
		{"--endpoint", "http://public.example.com/v1/chat/completions", "--model", "fixture", "--api-key-stdin"},
		{"--agent", "auto", "--model", "fixture"},
		{"--file", "-", "--api-key-stdin"},
		{"--agent", "unknown-agent"},
	} {
		err := configure(s, args, strings.NewReader("fixture-only-secret"), io.Discard, func(string) error { t.Fatal("invalid config changed credential"); return nil })
		if err == nil {
			t.Fatal("invalid config accepted")
		}
		after, _ := os.ReadFile(filepath.Join(s.Root, "config.json"))
		if !bytes.Equal(before, after) {
			t.Fatal("invalid config changed file")
		}
	}
	for _, key := range []string{"", "line1\nline2", "prefix\x00suffix"} {
		if err := configure(s, []string{"--api-key-stdin"}, strings.NewReader(key), io.Discard, func(string) error { t.Fatal("invalid credential was saved"); return nil }); err == nil {
			t.Fatal("invalid credential accepted")
		}
	}
}

func TestFailureNotificationsTogglePreservesAnalysis(t *testing.T) {
	s := configStore(t)
	if err := configure(s, []string{"--notifications=false"}, strings.NewReader(""), io.Discard, func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	c, err := journal.ReadConfig(s.Root)
	if err != nil || c.Diagnostics.FailureNotifications || !c.Agent.Enabled || !c.Diagnostics.Enabled {
		t.Fatal("notification toggle changed analysis or diagnostics")
	}
}

func TestLocalModelPresetsAndPrivacyConfigOptions(t *testing.T) {
	s := configStore(t)
	var out bytes.Buffer
	if err := configure(s, []string{"--ollama", "qwen2.5vl:7b", "--delete-after-analysis=true", "--blocked-titles", "Incognito,银行"}, strings.NewReader(""), &out, func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	c, err := journal.ReadConfig(s.Root)
	if err != nil {
		t.Fatal(err)
	}
	if !c.AI.Enabled || c.AI.Endpoint != journal.OllamaDefaultEndpoint || c.AI.Model != "qwen2.5vl:7b" || c.Agent.Enabled || c.AI.FallbackAfterAgents {
		t.Fatalf("ollama preset did not configure strict local-only mode: %+v", c)
	}
	if !c.DeleteAfterAnalysis || len(c.BlockedTitleKeywords) != 2 {
		t.Fatalf("privacy flags not saved: %+v", c)
	}
	if err := configure(s, []string{"--lmstudio", "qwen2.5-vl", "--blocked-apps", "default"}, strings.NewReader(""), &out, func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	c, _ = journal.ReadConfig(s.Root)
	if c.AI.Endpoint != journal.LMStudioDefaultEndpoint || c.AI.Model != "qwen2.5-vl" || len(c.BlockedApps) == 0 {
		t.Fatalf("lmstudio preset or default blocked apps failed: %+v", c)
	}
	if err := configure(s, []string{"--ollama", "a", "--lmstudio", "b"}, strings.NewReader(""), &out, func(string) error { return nil }); err == nil {
		t.Fatal("accepted conflicting local presets")
	}
	if raw, err := commandOutput(t, "--data", s.Root, "forget", "--minutes", "15", "--json"); err != nil || !strings.Contains(string(raw), `"deleted_frames":0`) {
		t.Fatalf("forget command failed: %s %v", string(raw), err)
	}
}
