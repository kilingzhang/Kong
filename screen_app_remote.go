//go:build !ios && !android

package main

import (
	"os"

	"kong/internal/client/hostsys"
	"kong/internal/client/screenapp"
	"kong/internal/kongproto"
	"kong/internal/ui/remotedesktop"
)

// screenAppHost is the Remote Desktop feature's view of a screen app. What it
// reads comes from the main app's context; what would be saved or shown in the
// main window is sent there.
type screenAppHost struct {
	*remoteDesktopHost
	s *screenApp
}

func (h *screenAppHost) ScreenAppsAvailable() bool    { return false }
func (h *screenAppHost) OpensInPanel(string) bool     { return false }
func (h *screenAppHost) SetOpensInPanel(string, bool) {}

// There is no workspace here to embed a screen in.
func (h *screenAppHost) WorkspaceAnchorBlockID() string { return "" }
func (h *screenAppHost) BlockServerID(string) string    { return "" }
func (h *screenAppHost) EnsureEmbeddedTab(string, string) (string, string, bool) {
	return "", "", false
}
func (h *screenAppHost) MarkVisibleActiveSessionRead() {}
func (h *screenAppHost) ChatBehind() (bool, bool)      { return false, false }

func (h *screenAppHost) HostConnSnapshot(hostID string) (remotedesktop.HostConnInfo, bool) {
	l, ok := h.s.hostLink(hostID)
	return remotedesktop.HostConnInfo{LinkPath: l.Path, Connected: l.Connected, Connecting: l.Connecting, LastSeenMs: l.LastSeenMs, Wake: l.Wake}, ok
}

func (h *screenAppHost) WakeHost(hostID string) {
	h.s.link.Send(screenapp.Event{Kind: screenapp.EventWake, Host: &kongproto.HostRecord{ID: hostID}})
}

// toMainApp brings the main app forward, then sends it e.
func (h *screenAppHost) toMainApp(e screenapp.Event) {
	hostsys.ActivateProcess(os.Getppid())
	h.s.link.Send(e)
}

func (h *screenAppHost) MainAppDock() func() {
	return func() { h.toMainApp(screenapp.Event{Kind: screenapp.EventDock}) }
}

func (h *screenAppHost) OpenSettingsCategory(id string) {
	h.toMainApp(screenapp.Event{Kind: screenapp.EventSettings, Section: id})
}

func (h *screenAppHost) SendSnapshotToActiveSession(png []byte, windowTitle string) bool {
	if len(png) == 0 {
		return false
	}
	h.s.link.Send(screenapp.Event{Kind: screenapp.EventSnapshot, Snapshot: &screenapp.Snapshot{PNG: png, Title: windowTitle}})
	return true
}

func (h *screenAppHost) SaveHostRemoteDesktopPrefs(rec kongproto.HostRecord) {
	h.remoteDesktopHost.SaveHostRemoteDesktopPrefs(rec)
	h.s.link.Send(screenapp.Event{Kind: screenapp.EventHostPrefs, Host: &rec})
}

func (h *screenAppHost) RecordDiagnostic(category, event string, fields map[string]any) {
	sent := make(map[string]any, len(fields))
	for k, v := range fields {
		if err, ok := v.(error); ok {
			v = err.Error()
		}
		sent[k] = v
	}
	h.s.link.Send(screenapp.Event{Kind: screenapp.EventDiagnostic, Diagnostic: &screenapp.Diagnostic{Category: category, Event: event, Fields: sent}})
}

func (h *screenAppHost) sendOptions() {
	options := h.a.prefs.RemoteDesktop
	h.s.link.Send(screenapp.Event{Kind: screenapp.EventPrefs, Prefs: &options})
	h.a.invalidateAllWindows()
}

func (h *screenAppHost) SetMaxFPS(fps int) {
	h.a.prefs.RemoteDesktop.MaxFPS = fps
	h.sendOptions()
}

func (h *screenAppHost) AddQuickInput(label, text string) {
	if h.a.prefs.RemoteDesktop.AddQuickInput(label, text) {
		h.sendOptions()
	}
}

func (h *screenAppHost) RemoveQuickInput(id string) {
	h.a.prefs.RemoteDesktop.RemoveQuickInput(id)
	h.sendOptions()
}

func (h *screenAppHost) ToggleToolbarItemHidden(id string) {
	if h.a.prefs.RemoteDesktop.ToggleToolbarItemHidden(id) {
		h.sendOptions()
	}
}

func (h *screenAppHost) SetAutoCover(enabled bool) {
	h.a.prefs.RemoteDesktop.NoAutoCover = !enabled
	h.sendOptions()
}

func (h *screenAppHost) SetKeepBackgroundFullFPS(enabled bool) {
	h.a.prefs.RemoteDesktop.KeepBackgroundFullFPS = enabled
	h.sendOptions()
}
