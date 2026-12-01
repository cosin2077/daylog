//go:build !windows

package notion

func platformSystemTimezone() string {
	return ""
}
