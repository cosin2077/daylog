package journal

import (
	"net"
	"net/url"
	"strings"
)

const (
	OllamaDefaultEndpoint   = "http://127.0.0.1:11434/v1/chat/completions"
	LMStudioDefaultEndpoint = "http://127.0.0.1:1234/v1/chat/completions"
)

// DefaultBlockedApps excludes common password managers and OS credential vaults
// out of the box so sensitive credentials are not captured by default.
func DefaultBlockedApps() []string {
	return []string{
		"com.1password.1password",
		"com.agilebits.onepassword7",
		"com.bitwarden.desktop",
		"org.keepassxc.keepassxc",
		"com.apple.keychainaccess",
		"com.apple.Passwords",
		"1password.exe",
		"bitwarden.exe",
		"keepassxc.exe",
		"keepass.exe",
	}
}

// DefaultBlockedTitleKeywords skips private browsing windows and common password
// manager titles even when embedded in a browser tab.
func DefaultBlockedTitleKeywords() []string {
	return []string{
		"Incognito",
		"InPrivate",
		"Private Browsing",
		"无痕",
		"隐私浏览",
		"1Password",
		"Bitwarden",
		"KeePass",
	}
}

func MatchesBlockedApp(app string, blocked []string) bool {
	trimmedApp := strings.TrimSpace(app)
	if trimmedApp == "" {
		return false
	}
	normApp := strings.TrimSuffix(strings.ToLower(trimmedApp), ".exe")
	for _, candidate := range blocked {
		c := strings.TrimSpace(candidate)
		if c == "" {
			continue
		}
		if strings.EqualFold(c, trimmedApp) {
			return true
		}
		if normApp != "" && normApp == strings.TrimSuffix(strings.ToLower(c), ".exe") {
			return true
		}
	}
	return false
}

func MatchesBlockedTitle(title string, keywords []string) bool {
	if strings.TrimSpace(title) == "" {
		return false
	}
	lower := strings.ToLower(title)
	for _, keyword := range keywords {
		if k := strings.ToLower(strings.TrimSpace(keyword)); k != "" && strings.Contains(lower, k) {
			return true
		}
	}
	return false
}

func IsLocalEndpoint(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

type PrivacyInfo struct {
	Mode                 string `json:"mode"`
	Destination          string `json:"destination"`
	LocalOnly            bool   `json:"local_only"`
	DeleteAfterAnalysis  bool   `json:"delete_after_analysis"`
	RawRetentionDays     int    `json:"raw_retention_days"`
	BlockedApps          int    `json:"blocked_apps"`
	BlockedTitleKeywords int    `json:"blocked_title_keywords"`
}

func PrivacySummary(c Config) PrivacyInfo {
	info := PrivacyInfo{
		DeleteAfterAnalysis:  c.DeleteAfterAnalysis,
		RawRetentionDays:     c.RawRetentionDays,
		BlockedApps:          len(c.BlockedApps),
		BlockedTitleKeywords: len(c.BlockedTitleKeywords),
	}
	switch {
	case c.AI.Enabled && !c.AI.FallbackAfterAgents:
		if IsLocalEndpoint(c.AI.Endpoint) {
			info.Mode = "local_model"
			info.Destination = "本地模型（截图不出本机 · " + c.AI.Model + "）"
			info.LocalOnly = true
		} else {
			info.Mode = "cloud_api"
			info.Destination = "自定义远程 API（" + c.AI.Model + "）"
		}
	case c.Agent.Enabled:
		info.Mode = "local_agent"
		info.Destination = "本机 Agent（" + strings.Join(c.Agent.Order, " → ") + "，可能使用云端服务）"
	default:
		info.Mode = "capture_only"
		info.Destination = "仅本地采集（不上传截图）"
		info.LocalOnly = true
	}
	return info
}
