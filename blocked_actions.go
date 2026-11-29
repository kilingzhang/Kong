package main

import "strings"

// actionBlockedToast explains why an action cannot run right now. Controls stay
// clickable in that case, so an unavailable action never looks like a dead one.
func (a *app) actionBlockedToast(title, reason string) {
	if strings.TrimSpace(reason) == "" {
		return
	}
	if strings.TrimSpace(title) == "" {
		title = reason
		reason = ""
	}
	a.shell().QueueToast("blocked", title, reason)
}
