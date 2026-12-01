package journal

import (
	"bytes"
	"context"
	"daylog/internal/platform"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// LaunchAgents do not read shell profiles. Query the existing login profile
// only when analyzing, then retain relevant provider variables in memory.
// Neither screenshot text nor CLI arguments are interpolated into this shell.
func loginAgentEnvironment(ctx context.Context, agent string, base []string) []string {
	shell := "/bin/zsh"
	shellArgs := []string{"-ilc", "printf '\\000DAYLOG_ENV_BEGIN\\000'; /usr/bin/env -0"}
	cmdEnv := base
	if platform.IsWindows {
		shell = findWindowsGitBash()
		if shell == "" {
			return base
		}
		// Non-interactive login shell on Git Bash avoids TTY hangs; explicitly
		// source .profile / .bash_profile / .bashrc with HOME set to UserHomeDir.
		shellArgs = []string{"-lc", `for f in "$HOME/.profile" "$HOME/.bash_profile" "$HOME/.bashrc"; do [ -f "$f" ] && . "$f" >/dev/null 2>&1; done; printf '\000DAYLOG_ENV_BEGIN\000'; env -0`}
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			hasHome := false
			for _, kv := range base {
				if k, v, ok := strings.Cut(kv, "="); ok && strings.EqualFold(k, "HOME") && v != "" {
					hasHome = true
					break
				}
			}
			if !hasHome {
				cmdEnv = append(append([]string(nil), base...), "HOME="+filepath.ToSlash(home))
			}
		}
	} else {
		for _, entry := range base {
			if value, ok := strings.CutPrefix(entry, "SHELL="); ok && filepath.IsAbs(value) {
				name := filepath.Base(value)
				if name == "zsh" || name == "bash" {
					shell = value
				}
			}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, shell, shellArgs...)
	cmd.Env = cmdEnv
	cmd.Dir, _ = os.UserHomeDir()
	cmd.Stdin = nil
	cmd.Stderr = io.Discard
	cmd.WaitDelay = time.Second
	out := &cappedBuffer{max: 256 << 10}
	cmd.Stdout = out
	if platform.RunProcess(cmd) != nil {
		return base // File-based auth can still work without a shell profile.
	}
	marker := []byte("\x00DAYLOG_ENV_BEGIN\x00")
	index := bytes.Index(out.Bytes(), marker)
	if index < 0 {
		return base
	}
	return mergeLoginEnv(agent, base, out.Bytes()[index+len(marker):])
}

func mergeLoginEnv(agent string, base []string, payload []byte) []string {
	env := append([]string(nil), base...)
	normKey := func(k string) string {
		if platform.IsWindows {
			return strings.ToUpper(k)
		}
		return k
	}
	indices := make(map[string]int, len(env))
	for i, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		indices[normKey(name)] = i
	}
	for _, entry := range strings.Split(string(payload), "\x00") {
		name, value, ok := strings.Cut(entry, "=")
		if !ok || value == "" || !agentEnvironmentVariable(agent, name) {
			continue
		}
		nk := normKey(name)
		if i, exists := indices[nk]; exists {
			_, current, _ := strings.Cut(env[i], "=")
			if current == "" {
				env[i] = entry
			}
			continue // Explicit caller configuration takes precedence.
		}
		indices[nk] = len(env)
		env = append(env, entry)
	}
	if agent == "codex" {
		names := codexCredentialNames(env)
		for _, entry := range strings.Split(string(payload), "\x00") {
			name, value, ok := strings.Cut(entry, "=")
			if !ok || value == "" || !names[name] {
				continue
			}
			nk := normKey(name)
			if i, exists := indices[nk]; exists {
				_, current, _ := strings.Cut(env[i], "=")
				if current == "" {
					env[i] = entry
				}
			} else {
				indices[nk] = len(env)
				env = append(env, entry)
			}
		}
	}
	return env
}

// findWindowsGitBash locates Git for Windows bash.exe (avoiding System32 WSL bash)
// so Windows users who export ANTHROPIC_* / OPENAI_* / proxies in ~/.bashrc work
// seamlessly when Daylog runs from CMD, Task Scheduler, or daylog web.
func findWindowsGitBash() string {
	var candidates []string
	for _, root := range []string{
		os.Getenv("ProgramFiles"),
		os.Getenv("ProgramW6432"),
		os.Getenv("ProgramFiles(x86)"),
	} {
		if root != "" {
			candidates = append(candidates,
				filepath.Join(root, "Git", "bin", "bash.exe"),
				filepath.Join(root, "Git", "usr", "bin", "bash.exe"),
			)
		}
	}
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		candidates = append(candidates, filepath.Join(local, "Programs", "Git", "bin", "bash.exe"))
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates, filepath.Join(home, "scoop", "apps", "git", "current", "bin", "bash.exe"))
	}
	if gitPath, err := exec.LookPath("git.exe"); err == nil {
		// git.exe usually lives in <Git>/cmd/git.exe or <Git>/bin/git.exe.
		gitRoot := filepath.Dir(filepath.Dir(gitPath))
		candidates = append(candidates,
			filepath.Join(gitRoot, "bin", "bash.exe"),
			filepath.Join(gitRoot, "usr", "bin", "bash.exe"),
		)
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	return ""
}

var providerEnvKey = regexp.MustCompile(`^\s*env_key\s*=\s*["']([A-Za-z_][A-Za-z0-9_]*)["']\s*(?:#.*)?$`)

// Read only declared credential variable names; values remain in process memory.
func codexCredentialNames(env []string) map[string]bool {
	names := map[string]bool{}
	home, _ := os.UserHomeDir()
	root := filepath.Join(home, ".codex")
	for _, pair := range env {
		if k, value, ok := strings.Cut(pair, "="); ok && strings.EqualFold(k, "CODEX_HOME") && value != "" {
			root = value
		}
	}
	f, err := os.Open(filepath.Join(root, "config.toml"))
	if err != nil {
		return names
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err != nil {
		return names
	}
	provider := false
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			provider = strings.HasPrefix(line, "[model_providers.")
		}
		if !provider {
			continue
		}
		if match := providerEnvKey.FindStringSubmatch(line); match != nil {
			names[match[1]] = true
			names[strings.ToUpper(match[1])] = true
		}
	}
	return names
}

func agentEnvironmentVariable(agent, name string) bool {
	upper := strings.ToUpper(name)
	switch upper {
	case "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "SSL_CERT_FILE", "SSL_CERT_DIR", "NODE_EXTRA_CA_CERTS":
		return true
	}
	switch agent {
	case "claude":
		return strings.HasPrefix(upper, "ANTHROPIC_") || upper == "CLAUDE_CONFIG_DIR" || upper == "CLAUDE_CODE_OAUTH_TOKEN" || upper == "CLAUDE_CODE_MAX_CONTEXT_TOKENS" || upper == "CLAUDE_CODE_EFFORT_LEVEL"
	case "codex":
		return strings.HasPrefix(upper, "OPENAI_") || upper == "CODEX_HOME"
	case "hermes":
		return strings.HasPrefix(upper, "HERMES_") || strings.HasPrefix(upper, "OPENAI_") || strings.HasPrefix(upper, "ANTHROPIC_") || upper == "OPENROUTER_API_KEY" || upper == "GROQ_API_KEY" || upper == "GEMINI_API_KEY"
	case "grok":
		return strings.HasPrefix(upper, "XAI_") || strings.HasPrefix(upper, "GROK_")
	case "antigravity":
		return strings.HasPrefix(upper, "GEMINI_") || strings.HasPrefix(upper, "GOOGLE_") || strings.HasPrefix(upper, "ANTIGRAVITY_") || strings.HasPrefix(upper, "AGY_")
	case "pi":
		return strings.HasPrefix(upper, "PI_") || strings.HasPrefix(upper, "OPENAI_") || strings.HasPrefix(upper, "ANTHROPIC_") || strings.HasPrefix(upper, "GEMINI_") || strings.HasPrefix(upper, "GOOGLE_") || strings.HasPrefix(upper, "XAI_") || upper == "OPENROUTER_API_KEY" || upper == "GROQ_API_KEY"
	}
	return false
}
