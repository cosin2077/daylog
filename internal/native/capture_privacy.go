package native

import (
	"image"
	"strings"
)

func blockedApplication(app string, blocked []string) bool {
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

type privacyWindow struct {
	App         string
	Bounds      image.Rectangle
	BoundsKnown bool
}

// GDI reads screen pixels, including other applications covering the target.
// If exclusions cannot be guaranteed, discard the entire capture. Occluded
// windows may cause conservative skips; no excluded pixels are intentionally kept.
func checkCapturePrivacy(region image.Rectangle, windows []privacyWindow, blocked []string) error {
	if len(blocked) == 0 {
		return nil
	}
	for _, window := range windows {
		if !window.BoundsKnown {
			return ErrBlocked
		}
		if !window.Bounds.Overlaps(region) {
			continue
		}
		if window.App == "" || blockedApplication(window.App, blocked) {
			return ErrBlocked
		}
	}
	return nil
}
