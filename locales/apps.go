package locales

import "strings"

// AppAbout says what an app does. The apps of Kong's own list are translated
// by ID. For any other app, it is what its maker wrote.
func (msgs Messages) AppAbout(id, written string) string {
	if about := strings.TrimSpace(msgs.BotsAppsAbout(strings.ReplaceAll(id, "-", "_"))); about != "" {
		return about
	}
	return written
}
