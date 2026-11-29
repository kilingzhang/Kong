package main

import (
	"context"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongrpc"
	"kong/internal/nodebridge"
	"kong/internal/ui/kit"
	"kong/internal/ui/simdevices"
	"kong/locales"
)

type simDeviceHost struct {
	a *app
}

func (h *simDeviceHost) RuntimeReady() bool       { return h.a.winLifecycle.runtimeReady }
func (h *simDeviceHost) MainWindow() *mygo.Window { return h.a.win }
func (h *simDeviceHost) DesktopPlatform() bool    { return h.a.isDesktopPlatform() }
func (h *simDeviceHost) AutoShowFloatingPreview() bool {
	if h.a.prefs.Interface.AutoShowFloatingDevicePreview == nil {
		return true
	}
	return *h.a.prefs.Interface.AutoShowFloatingDevicePreview
}
func (h *simDeviceHost) MotionDisabled(c *ui.Context) bool { return h.a.agentMotionDisabled(c) }
func (h *simDeviceHost) MonoFontFamily() string            { return h.a.monoFontFamily() }
func (h *simDeviceHost) Tx(c *ui.Context) locales.Messages { return h.a.tx(c) }
func (h *simDeviceHost) Msg() locales.Messages             { return h.a.msg() }
func (h *simDeviceHost) ChatTones(t *ui.Theme, p kit.Palette) simdevices.ChatTones {
	tones := h.a.agentChatTones(t, p)
	return simdevices.ChatTones{Secondary: tones.Secondary, Tertiary: tones.Tertiary}
}
func (h *simDeviceHost) Surfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return h.a.agentSurfaces(t, p)
}
func (h *simDeviceHost) InvalidateAllWindows() { h.a.invalidateAllWindows() }
func (h *simDeviceHost) PostUIUpdate(fn func()) {
	h.a.postHubUIUpdate(fn)
}
func (h *simDeviceHost) QueueToast(kind, title, body string) {
	h.a.shell().QueueToast(kind, title, body)
}
func (h *simDeviceHost) HasControlBackendFor(serverID string) bool {
	return h.a.hasControlBackendFor(serverID)
}
func (h *simDeviceHost) CallServerNode(ctx context.Context, serverID, method string, params, out any) (uint64, error) {
	return h.a.callServerNode(ctx, serverID, method, params, out)
}
func (h *simDeviceHost) ConfigureDeviceViewerBridge(pageHTML string, onEvent func(nodeID string, ev nodebridge.DeviceViewerEvent)) {
	h.a.nodeBridge.ConfigureDeviceViewer(pageHTML, onEvent)
}
func (h *simDeviceHost) EnsureDeviceViewerURL(params nodebridge.DeviceViewerParams) (string, error) {
	return h.a.nodeBridge.EnsureDeviceViewerURL(func() *kongrpc.Client {
		return h.a.activeKongdClient()
	}, params)
}
func (h *simDeviceHost) TargetNodeID(serverID string) string { return h.a.targetNodeID(serverID) }

func (h *simDeviceHost) FindChatBlockIDForSession(serverID, sessionID string) string {
	if h.a.layout == nil || strings.TrimSpace(sessionID) == "" {
		return ""
	}
	wantSID := normalizeServerID(serverID)
	for id, blk := range h.a.layout.Blocks {
		if blk == nil || blk.Kind != blockKindAgentChat {
			continue
		}
		blkServer := normalizeServerID(blk.ServerID)
		if blkServer == wantSID && (blk.SessionID == sessionID || strings.HasSuffix(blk.SessionID, "::"+sessionID)) {
			return id
		}
	}
	if win := h.a.layout.activeWindow(); win != nil && win.FocusedBlockID != "" {
		return win.FocusedBlockID
	}
	return ""
}

func (h *simDeviceHost) ActiveWindowFocusedBlockID() string {
	if h.a.layout == nil {
		return ""
	}
	if win := h.a.layout.activeWindow(); win != nil {
		return win.FocusedBlockID
	}
	return ""
}

func (h *simDeviceHost) OpenRightPanelDeviceTarget(anchorBlockID string, target simdevices.TargetRef) string {
	return h.a.openRightPanelDeviceTarget(anchorBlockID, target)
}

func (h *simDeviceHost) CloseRightPanelSurface(rpID, surfID string, closeEmptyBlock bool) {
	rp := h.a.paneMaps.rightPanels[rpID]
	if rp != nil {
		h.a.closeRightPanelSurface(rpID, rp, surfID)
		if closeEmptyBlock && len(rp.surfaces) == 0 && h.a.layout != nil {
			h.a.layout.closeBlockWithReplacement(rpID, true)
		}
	}
}

func (h *simDeviceHost) ReconcileClosedSession(
	serverID, threadID, hostID, deviceID string, deviceRemaining bool, detach func(*simdevices.SurfaceViewerState),
) {
	if h.a.paneMaps.rightPanels == nil {
		return
	}
	sid := normalizeServerID(serverID)
	for rpID, rp := range h.a.paneMaps.rightPanels {
		if rp == nil {
			continue
		}
		ownerThread := ""
		if h.a.layout != nil {
			if rpBlk := h.a.layout.Blocks[rpID]; rpBlk != nil {
				if owner := h.a.resolveRightPanelOwnerChat(h.a.layout, rpBlk); owner != nil {
					ownerThread = strings.TrimSpace(owner.SessionID)
				}
			}
		}
		for _, surf := range rp.surfaces {
			if surf == nil || surf.Kind != rpKindDevice || surf.devView.DeviceTarget == nil {
				continue
			}
			if normalizeServerID(surf.devView.DeviceTarget.ServerID) != sid ||
				surf.devView.DeviceTarget.HostID != hostID ||
				surf.devView.DeviceTarget.DeviceID != deviceID {
				continue
			}
			if ownerThread == threadID || !deviceRemaining {
				detach(&surf.devView)
				surf.devView.DeviceTarget = nil
				surf.Title = h.a.msg().RpSurfaceDevice()
			}
		}
	}
}

func (h *simDeviceHost) SettingsPreviewServerID() string {
	return h.a.settingsPreviewServerID()
}

func (h *simDeviceHost) NavigateSettingsSubpage(subpage string) {
	h.a.settings.NavigateSubpage(subpage)
}

func (h *simDeviceHost) OpenSettingsCategory(catID string) {
	h.a.openSettingsCategory(catID)
}

func (h *simDeviceHost) SettingsDeviceTargets(tx locales.Messages) []simdevices.SettingsDeviceTarget {
	raw := h.a.settingsDeviceTargets(tx)
	out := make([]simdevices.SettingsDeviceTarget, 0, len(raw))
	for _, t := range raw {
		out = append(out, simdevices.SettingsDeviceTarget{
			ID:       t.ID,
			Label:    t.Label,
			Subtitle: t.Subtitle,
		})
	}
	return out
}

func (h *simDeviceHost) SelectSettingsTargetDevice(targetID string) {
	h.a.selectSettingsTargetDevice(targetID)
}
