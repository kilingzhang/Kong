package main

import (
	"time"
)

// resetAllSettings puts every preferences page back to its defaults and
// applies the result to the running app. Custom themes are the user's own
// content, and the welcome guide and update checks are one-time state rather
// than settings, so they survive the reset.
func (a *app) resetAllSettings(now time.Time) {
	a.settingsCtrl().ResetAllSettingsForTarget(localServerID, now)
}
