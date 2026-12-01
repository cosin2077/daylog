package journal

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func findAgentInDir(dir, name string) (string, error) {
	extensions := []string{""}
	if runtime.GOOS == "windows" {
		extensions = []string{".exe", ".cmd", ".bat"}
	}
	for _, ext := range extensions {
		p := filepath.Join(dir, name+ext)
		if i, e := os.Stat(p); e == nil && !i.IsDir() && (runtime.GOOS == "windows" || i.Mode()&0111 != 0) {
			return p, nil
		}
	}
	return "", exec.ErrNotFound
}

func imageAgentCommand(ctx context.Context, name, path string, args []string) (*exec.Cmd, error) {
	if runtime.GOOS != "windows" {
		return exec.CommandContext(ctx, path, args...), nil
	}
	exe, prefixArgs, err := resolveWindowsLauncher(name, path, exec.LookPath, os.Getenv)
	if err != nil {
		return nil, err
	}
	fullArgs := make([]string, 0, len(prefixArgs)+len(args))
	fullArgs = append(fullArgs, prefixArgs...)
	fullArgs = append(fullArgs, args...)
	return exec.CommandContext(ctx, exe, fullArgs...), nil
}

// resolveWindowsLauncher resolves a Windows agent path (.exe, npm/pnpm/yarn/scoop
// .cmd/.bat/.ps1 shim, or shell shim) into a direct native executable + prefix args.
// It never invokes cmd.exe or PowerShell so untrusted prompt/schema/path arguments
// cannot be interpolated into shell command text.
func resolveWindowsLauncher(name, path string, lookPath func(string) (string, error), getenv func(string) string) (string, []string, error) {
	if strings.EqualFold(filepath.Ext(path), ".exe") {
		return path, nil, nil
	}
	dir := filepath.Dir(path)

	// Fast path: standard global npm layout next to the .cmd shim.
	var knownEntry string
	switch name {
	case "claude":
		knownEntry = filepath.Join(dir, "node_modules", "@anthropic-ai", "claude-code", "cli.js")
	case "codex":
		knownEntry = filepath.Join(dir, "node_modules", "@openai", "codex", "bin", "codex.js")
	}
	if knownEntry != "" && isRegularFile(knownEntry) {
		rt, err := findWindowsJSRuntime(dir, "", lookPath)
		if err != nil {
			return "", nil, err
		}
		return rt, []string{knownEntry}, nil
	}

	// Static shim parser for pnpm, yarn, nvm, fnm, bun, scoop, custom .cmd/.bat/.ps1 wrappers.
	if exe, prefix, ok, err := resolveWindowsShim(path, lookPath, getenv, 0); ok || err != nil {
		return exe, prefix, err
	}

	// If a non-.exe wrapper couldn't be parsed, check if a sibling native .exe exists.
	if siblingExe := filepath.Join(dir, name+".exe"); isRegularFile(siblingExe) {
		return siblingExe, nil, nil
	}

	return "", nil, fmt.Errorf("unsupported Windows agent launcher (%s); use the official native .exe or npm/pnpm install", path)
}

func resolveWindowsShim(shimPath string, lookPath func(string) (string, error), getenv func(string) string, depth int) (string, []string, bool, error) {
	if depth >= 3 {
		return "", nil, false, nil
	}
	info, err := os.Stat(shimPath)
	if err != nil || info.IsDir() || info.Size() > 64<<10 {
		return "", nil, false, nil
	}
	raw, err := os.ReadFile(shimPath)
	if err != nil {
		return "", nil, false, nil
	}
	dir := filepath.Dir(shimPath)
	text := string(raw)

	var jsCandidate string
	var runtimeHint string
	var exeCandidate string
	var nestedShim string

	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "::") || strings.HasPrefix(strings.ToUpper(trimmed), "REM ") || strings.HasPrefix(trimmed, "#") {
			continue
		}
		for _, tok := range extractShimTokens(trimmed) {
			expanded := expandWindowsShimVars(tok, dir, getenv)
			if expanded == "" {
				continue
			}
			// Normalize Windows backslashes so filepath works cleanly on any OS (and in tests).
			cleaned := cleanShimPath(expanded, dir)
			if cleaned == "" || !isRegularFile(cleaned) {
				continue
			}
			ext := strings.ToLower(filepath.Ext(cleaned))
			base := strings.ToLower(filepath.Base(cleaned))
			switch ext {
			case ".js", ".mjs", ".cjs":
				if jsCandidate == "" || strings.Contains(strings.ToLower(cleaned), "cli.js") || strings.Contains(strings.ToLower(cleaned), "codex.js") {
					jsCandidate = cleaned
				}
			case ".exe":
				if base == "node.exe" || base == "bun.exe" {
					if runtimeHint == "" {
						runtimeHint = cleaned
					}
				} else if !isWindowsHelperExe(base) && exeCandidate == "" {
					exeCandidate = cleaned
				}
			case ".cmd", ".bat":
				if !samePath(cleaned, shimPath) && nestedShim == "" {
					nestedShim = cleaned
				}
			}
		}
	}

	if jsCandidate != "" {
		rt, err := findWindowsJSRuntime(dir, runtimeHint, lookPath)
		if err != nil {
			return "", nil, false, err
		}
		return rt, []string{jsCandidate}, true, nil
	}
	if exeCandidate != "" {
		return exeCandidate, nil, true, nil
	}
	if nestedShim != "" {
		return resolveWindowsShim(nestedShim, lookPath, getenv, depth+1)
	}
	return "", nil, false, nil
}

func findWindowsJSRuntime(dir, hint string, lookPath func(string) (string, error)) (string, error) {
	if hint != "" && isRegularFile(hint) {
		return hint, nil
	}
	for _, candidate := range []string{filepath.Join(dir, "node.exe"), filepath.Join(dir, "bun.exe")} {
		if isRegularFile(candidate) {
			return candidate, nil
		}
	}
	if node, err := lookPath("node.exe"); err == nil && node != "" {
		return node, nil
	}
	if bun, err := lookPath("bun.exe"); err == nil && bun != "" {
		return bun, nil
	}
	return "", errors.New("npm/pnpm agent requires installed Node.js (node.exe not found in PATH)")
}

func extractShimTokens(line string) []string {
	var out []string
	var cur strings.Builder
	var quote byte
	flush := func() {
		if cur.Len() > 0 {
			s := strings.TrimPrefix(cur.String(), "@")
			s = strings.TrimRight(s, ";,)")
			if s != "" {
				out = append(out, s)
			}
			cur.Reset()
		}
	}
	for i := 0; i < len(line); i++ {
		c := line[i]
		if quote != 0 {
			if c == quote {
				flush()
				quote = 0
			} else {
				cur.WriteByte(c)
			}
			continue
		}
		switch c {
		case '"', '\'':
			flush()
			quote = c
		case ' ', '\t':
			flush()
		default:
			cur.WriteByte(c)
		}
	}
	flush()
	return out
}

func expandWindowsShimVars(tok, dir string, getenv func(string) string) string {
	dirNoSlash := strings.TrimRight(dir, `/\`)
	replacer := strings.NewReplacer(
		"%~dp0\\", dirNoSlash+string(filepath.Separator),
		"%~dp0/", dirNoSlash+string(filepath.Separator),
		"%~dp0", dirNoSlash+string(filepath.Separator),
		"%dp0%\\", dirNoSlash+string(filepath.Separator),
		"%dp0%/", dirNoSlash+string(filepath.Separator),
		"%dp0%", dirNoSlash,
		"$PSScriptRoot", dirNoSlash,
		"$basedir", dirNoSlash,
		"${basedir}", dirNoSlash,
	)
	s := replacer.Replace(tok)
	// Expand %ENV_VAR% tokens when getenv returns a non-empty value.
	for i := 0; i < 8; i++ {
		start := strings.IndexByte(s, '%')
		if start < 0 {
			break
		}
		end := strings.IndexByte(s[start+1:], '%')
		if end <= 0 {
			break
		}
		varName := s[start+1 : start+1+end]
		if strings.ContainsAny(varName, " \t/\\:") {
			break
		}
		val := getenv(varName)
		if val == "" {
			break
		}
		s = s[:start] + val + s[start+1+end+1:]
	}
	return s
}

func cleanShimPath(raw, dir string) string {
	if raw == "" || strings.ContainsAny(raw, "*?<>|") {
		return ""
	}
	p := raw
	if runtime.GOOS != "windows" {
		p = strings.ReplaceAll(p, `\`, "/")
	}
	if !filepath.IsAbs(p) && !isWindowsDrivePath(p) {
		p = filepath.Join(dir, p)
	}
	return filepath.Clean(p)
}

func isWindowsDrivePath(p string) bool {
	return len(p) >= 3 && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) && p[1] == ':' && (p[2] == '\\' || p[2] == '/')
}

func isWindowsHelperExe(base string) bool {
	switch base {
	case "cmd.exe", "powershell.exe", "pwsh.exe", "sh.exe", "bash.exe", "cygpath.exe", "where.exe", "find.exe", "findstr.exe", "wscript.exe", "cscript.exe", "mshta.exe", "wsl.exe", "env.exe":
		return true
	}
	return false
}

func isRegularFile(path string) bool {
	i, err := os.Stat(path)
	return err == nil && !i.IsDir()
}

func samePath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}
