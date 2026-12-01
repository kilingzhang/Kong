package main

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"time"

	"github.com/egoist/mygo"

	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/kongrpc"
)

// Extensions / Artideck

func (h *settingsHost) ConfigureTargetExtensionSetting(pluginID, key, value string) {
	h.a.subsystems.extUI.ConfigureTargetSetting(pluginID, key, value)
}

func (h *settingsHost) ArtideckLANActionPending(serverID string) bool {
	return h.artideckLANPending[serverID]
}

func (h *settingsHost) artideckLANExtensionsFor(serverID string) []kongrpc.ExtensionStatusInfo {
	if serverID == localServerID {
		return h.a.subsystems.extUI.InstalledExtensions()
	}
	return h.a.settingsCtrl().RemoteDeviceSettings(serverID).ExtCatalogState.Extensions
}

func (h *settingsHost) artideckLANStatusFor(serverID string) *kongrpc.ArtideckLANStatus {
	for _, ext := range h.artideckLANExtensionsFor(serverID) {
		if ext.Record.ID == agentproto.ArtideckPluginID {
			return ext.ArtideckLAN
		}
	}
	return nil
}

func (h *settingsHost) ConfigureTargetArtideckLAN(enabled bool, network string) {
	serverID := h.a.settingsCtrl().SettingsPreviewServerID()
	before := h.artideckLANStatusFor(serverID)
	if before == nil {
		return
	}
	in := kongrpc.PluginConfigureInput{
		ID:          agentproto.ArtideckPluginID,
		ArtideckLAN: &kongrpc.ArtideckLANConfig{Enabled: enabled, Network: network},
	}
	var out kongrpc.ExtensionStatusInfo
	h.runArtideckLANRPC(serverID, "plugin.configure", in, &out, func(err error) {
		if err != nil || out.Record.ID != in.ID || out.ArtideckLAN == nil {
			h.reportArtideckLANError(h.Msg().ExtArtideckLANConfigureFailed(), err)
			return
		}
		// Update only LAN state. A catalog push may already have delivered a
		// newer LAN state or changes to other settings while the RPC was in flight.
		installed := h.artideckLANExtensionsFor(serverID)
		for i, ext := range installed {
			if ext.Record.ID != in.ID {
				continue
			}
			if !reflect.DeepEqual(ext.ArtideckLAN, before) || reflect.DeepEqual(ext.ArtideckLAN, out.ArtideckLAN) {
				return
			}
			next := slices.Clone(installed)
			next[i].ArtideckLAN = out.ArtideckLAN
			if serverID == localServerID {
				h.ApplyLocalExtensionSnapshot(next, nil)
			} else {
				(&extHost{a: h.a}).ApplyRemoteExtensionCatalog(serverID, next, nil)
			}
			return
		}
	})
}

func (h *settingsHost) CopyTargetArtideckLANLink() {
	h.IssueTargetArtideckLANLink(func(url string, err error) {
		if err != nil || url == "" {
			return
		}
		mygo.Clipboard.WriteText(url)
		tx := h.Msg()
		h.QueueToast("success", tx.ExtArtideckLANLinkCopied(), tx.ExtArtideckLANLinkExpires())
	})
}

func (h *settingsHost) IssueTargetArtideckLANLink(onDone func(url string, err error)) {
	serverID := h.a.settingsCtrl().SettingsPreviewServerID()
	before := h.artideckLANStatusFor(serverID)
	if before == nil || !before.Enabled || before.State != kongrpc.ArtideckLANReady || before.URL == "" {
		h.reportArtideckLANError(h.Msg().ExtArtideckLANCopyFailed(), nil)
		if onDone != nil {
			onDone("", errors.New(h.Msg().ExtArtideckLANNotReady()))
		}
		return
	}
	var out kongrpc.ArtideckLANLinkOutput
	h.runArtideckLANRPC(serverID, "plugin.artideck_lan_link", nil, &out, func(err error) {
		if err != nil || out.URL == "" {
			h.reportArtideckLANError(h.Msg().ExtArtideckLANCopyFailed(), err)
			if onDone != nil {
				if err == nil {
					err = errors.New(h.Msg().ExtArtideckLANNotReady())
				}
				onDone("", err)
			}
			return
		}
		current := h.artideckLANStatusFor(serverID)
		if current == nil || !current.Enabled || current.State != kongrpc.ArtideckLANReady || current.URL != before.URL || current.Selection != before.Selection {
			if onDone != nil {
				onDone("", errors.New(h.Msg().ExtArtideckLANNotReady()))
			}
			return
		}
		if onDone != nil {
			onDone(out.URL, nil)
		}
	})
}

func (h *settingsHost) reportArtideckLANError(title string, err error) {
	body := h.Msg().ExtArtideckLANNotReady()
	if err != nil {
		body = h.GWMgr().FormatAppError(err)
	}
	h.QueueToast("error", title, body)
}

func (h *settingsHost) runArtideckLANRPC(serverID, method string, params, result any, onDone func(error)) {
	if h.ArtideckLANActionPending(serverID) {
		return
	}
	gw := h.GWMgr()
	if !gw.HasControlBackendFor(serverID) {
		onDone(gateway.HostNotConnectedError{ServerID: serverID})
		return
	}
	// Capture the connection and wire target before leaving the main thread.
	// On mobile, the local ID can stand for different ingress hosts over time.
	var call func(context.Context, string, any, any) (uint64, error)
	if cli := gw.Gateway(); cli != nil {
		nodeID := gw.TargetNodeID(serverID)
		call = func(ctx context.Context, method string, params, out any) (uint64, error) {
			return cli.CallNode(ctx, nodeID, method, params, out)
		}
	} else if cli := gw.ServerClientFor(serverID); cli != nil {
		call = cli.Call
	} else {
		onDone(gateway.HostNotConnectedError{ServerID: serverID})
		return
	}
	ctrl := h.a.settingsCtrl()
	generation, targetRevision := gw.ServerGenFor(serverID), ctrl.Scope.TargetRevision
	window, inWindow := h.a.winLifecycle.settingsWin, ctrl.Window.InWindowOpen
	if h.artideckLANPending == nil {
		h.artideckLANPending = make(map[string]bool)
	}
	h.artideckLANPending[serverID] = true
	h.InvalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := call(ctx, method, params, result)
		h.PostHubUIUpdate(func() {
			delete(h.artideckLANPending, serverID)
			if ctrl.SettingsPreviewServerID() != serverID || (inWindow && !ctrl.Window.InWindowOpen) ||
				(window != nil && (window != h.a.winLifecycle.settingsWin || window.IsDestroyed())) {
				return
			}
			defer h.InvalidateAllWindows()
			if ctrl.Scope.TargetRevision == targetRevision && gw.ServerGenFor(serverID) == generation {
				onDone(err)
			}
		})
	}()
}
