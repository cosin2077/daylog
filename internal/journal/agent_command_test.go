package journal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveWindowsLauncherNativeExe(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "claude.exe")
	if err := os.WriteFile(exe, []byte("exe"), 0600); err != nil {
		t.Fatal(err)
	}
	gotExe, gotPrefix, err := resolveWindowsLauncher("claude", exe, func(string) (string, error) {
		return "", os.ErrNotExist
	}, func(string) string { return "" })
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotExe != exe || len(gotPrefix) != 0 {
		t.Fatalf("got (%q, %v), want (%q, nil)", gotExe, gotPrefix, exe)
	}
}

func TestResolveWindowsLauncherStandardNPM(t *testing.T) {
	dir := t.TempDir()
	cmd := filepath.Join(dir, "claude.cmd")
	entry := filepath.Join(dir, "node_modules", "@anthropic-ai", "claude-code", "cli.js")
	if err := os.MkdirAll(filepath.Dir(entry), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(entry, []byte("console.log('ok')"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cmd, []byte("@ECHO off\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gotExe, gotPrefix, err := resolveWindowsLauncher("claude", cmd, func(name string) (string, error) {
		if name == "node.exe" {
			return `C:\Program Files\nodejs\node.exe`, nil
		}
		return "", os.ErrNotExist
	}, func(string) string { return "" })
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotExe != `C:\Program Files\nodejs\node.exe` || len(gotPrefix) != 1 || gotPrefix[0] != entry {
		t.Fatalf("got (%q, %v), want node + %q", gotExe, gotPrefix, entry)
	}
}

func TestResolveWindowsLauncherPnpmShim(t *testing.T) {
	dir := t.TempDir()
	cmd := filepath.Join(dir, "claude.cmd")
	entry := filepath.Join(dir, "global", "5", "node_modules", "@anthropic-ai", "claude-code", "cli.js")
	if err := os.MkdirAll(filepath.Dir(entry), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(entry, []byte("console.log('ok')"), 0600); err != nil {
		t.Fatal(err)
	}
	shim := "@SETLOCAL\r\n@IF EXIST \"%~dp0\\node.exe\" (\r\n  \"%~dp0\\node.exe\" \"%~dp0\\global\\5\\node_modules\\@anthropic-ai\\claude-code\\cli.js\" %*\r\n) ELSE (\r\n  node \"%~dp0\\global\\5\\node_modules\\@anthropic-ai\\claude-code\\cli.js\" %*\r\n)\r\n"
	if err := os.WriteFile(cmd, []byte(shim), 0600); err != nil {
		t.Fatal(err)
	}
	gotExe, gotPrefix, err := resolveWindowsLauncher("claude", cmd, func(name string) (string, error) {
		if name == "node.exe" {
			return `C:\nodejs\node.exe`, nil
		}
		return "", os.ErrNotExist
	}, func(string) string { return "" })
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotExe != `C:\nodejs\node.exe` || len(gotPrefix) != 1 || gotPrefix[0] != entry {
		t.Fatalf("got (%q, %v), want node + %q", gotExe, gotPrefix, entry)
	}
}

func TestResolveWindowsLauncherNestedYarnShim(t *testing.T) {
	dir := t.TempDir()
	outer := filepath.Join(dir, "bin", "claude.cmd")
	inner := filepath.Join(dir, "Data", "global", "node_modules", ".bin", "claude.cmd")
	entry := filepath.Join(dir, "Data", "global", "node_modules", "@anthropic-ai", "claude-code", "cli.js")
	for _, p := range []string{outer, inner, entry} {
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(entry, []byte("console.log('ok')"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inner, []byte("@node \"%~dp0\\..\\@anthropic-ai\\claude-code\\cli.js\" %*\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outer, []byte("@\"%~dp0\\..\\Data\\global\\node_modules\\.bin\\claude.cmd\" %*\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gotExe, gotPrefix, err := resolveWindowsLauncher("claude", outer, func(name string) (string, error) {
		if name == "node.exe" {
			return `C:\nodejs\node.exe`, nil
		}
		return "", os.ErrNotExist
	}, func(string) string { return "" })
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotExe != `C:\nodejs\node.exe` || len(gotPrefix) != 1 || gotPrefix[0] != entry {
		t.Fatalf("got (%q, %v), want node + %q", gotExe, gotPrefix, entry)
	}
}

func TestResolveWindowsLauncherScoopExeShim(t *testing.T) {
	dir := t.TempDir()
	cmd := filepath.Join(dir, "claude.cmd")
	target := filepath.Join(dir, "apps", "claude", "current", "claude.exe")
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("exe"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cmd, []byte("@echo off\r\n\""+target+"\" %*\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gotExe, gotPrefix, err := resolveWindowsLauncher("claude", cmd, func(string) (string, error) {
		return "", os.ErrNotExist
	}, func(string) string { return "" })
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotExe != target || len(gotPrefix) != 0 {
		t.Fatalf("got (%q, %v), want (%q, nil)", gotExe, gotPrefix, target)
	}
}

func TestResolveWindowsLauncherUnsupportedIncludesPath(t *testing.T) {
	dir := t.TempDir()
	cmd := filepath.Join(dir, "claude.cmd")
	if err := os.WriteFile(cmd, []byte("@echo off\r\necho unknown\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, _, err := resolveWindowsLauncher("claude", cmd, func(string) (string, error) {
		return "", os.ErrNotExist
	}, func(string) string { return "" })
	if err == nil || !strings.Contains(err.Error(), cmd) {
		t.Fatalf("expected error containing path %q, got %v", cmd, err)
	}
}

func TestFirstMeaningfulLineStripsANSI(t *testing.T) {
	raw := "\x1b[1;31mHermes 无法建立模型连接: invalid_params\x1b[0m\nsecond line"
	got := firstMeaningfulLine(raw)
	want := "Hermes 无法建立模型连接: invalid_params"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
