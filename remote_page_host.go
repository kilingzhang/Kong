package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/egoist/mygo"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/remoteview"
	browserui "kong/internal/ui/browser"
	"kong/internal/ui/kit"
	"kong/internal/ui/remotedesktop"
)

// remotePageHost lets browser tabs of sessions on another Mac run there, with
// that Mac's sign-ins, streamed over the same connection as remote desktop.
type remotePageHost struct {
	a *app
}

func (h *remotePageHost) PostUIUpdate(fn func()) { h.a.postHubUIUpdate(fn) }
func (h *remotePageHost) InvalidateAllWindows()  { h.a.invalidateAllWindows() }
func (h *remotePageHost) IsDesktopPlatform() bool {
	return h.a.wsCtrl().IsDesktopPlatform()
}

func (h *remotePageHost) HostForServer(serverID string) (kongproto.HostRecord, string, bool) {
	gw := h.a.gwMgr()
	if gw.IsSameLocalHost(serverID) || (h.IsDesktopPlatform() && gw.TargetNodeID(serverID) == "" && gw.IsSameLocalHost(kit.LocalServerID)) {
		return kongproto.HostRecord{}, "", false
	}
	rec, ok := h.a.remoteDesktop().HostForServer(serverID)
	if !ok {
		sid := kit.NormalizeServerID(serverID)
		if h.IsDesktopPlatform() && (sid == "" || sid == kit.LocalServerID) {
			return kongproto.HostRecord{}, "", false
		}
		return kongproto.HostRecord{ID: sid, HostID: sid, Label: sid}, sid, true
	}
	if !hostMayRunMacOS(rec) {
		return kongproto.HostRecord{}, "", false
	}
	return rec, remotedesktop.HostLabel(rec), true
}

func (h *remotePageHost) DialHost(ctx context.Context, rec kongproto.HostRecord) (*kongrpc.Client, error) {
	client, err := h.a.remoteDesktop().DialHost(ctx, rec)
	switch {
	case err == nil:
		return client, nil
	case errors.Is(err, remotedesktop.ErrHostNeedsPairing):
		return nil, fmt.Errorf("%w: %w", browserui.ErrRemoteNeedsPairing, err)
	case errors.Is(err, remotedesktop.ErrHostNoEncryptedRoute):
		return nil, fmt.Errorf("%w: %w", browserui.ErrRemoteNoRoute, err)
	}
	return nil, err
}

func (h *remotePageHost) NewService() (remoteview.Service, error) { return remoteview.New() }
func (h *remotePageHost) ReadClipboard() string                   { return mygo.Clipboard.ReadText() }
func (h *remotePageHost) WriteClipboard(text string)              { mygo.Clipboard.WriteText(text) }

// hostMayRunMacOS reports whether rec can open pages for this device: only
// Kong on macOS does. A host that has not said which system it runs is tried,
// and the tab says so if it cannot.
func hostMayRunMacOS(rec kongproto.HostRecord) bool {
	if rec.Card == nil {
		return true
	}
	platform := kongproto.PlatformSlugForGOOS(kit.FirstNonEmptyString(rec.Card.Platform, rec.Card.Capabilities.OS))
	return platform == "" || platform == "macos"
}
