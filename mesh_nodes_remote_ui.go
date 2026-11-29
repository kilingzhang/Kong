package main

import (
	"context"
	"errors"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/transport/sshagent"
	"kong/internal/transport/sshconfig"
	"kong/locales"
	"slices"
	"strings"
	"time"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/internal/ui/remotedesktop"
)

const sshAgentCustomOption = "__custom__"

type remoteHostsUIState struct {
	scroll ui.ScrollState
	// On-demand OpenSSH & agent probe state (loaded when opening Remote settings or Host editor; zero idle polling)
	probeLoaded   bool
	probeLoading  bool
	probeServerID string
	sshCaps       sshconfig.ClientCapabilities
	agents        []sshagent.AgentInfo
	pageErr       string
	// Add / Edit Host modal
	editorOpen       bool
	editingID        string
	draftLabel       string
	draftEndpoints   []string
	draftToken       string
	draftAgentChoice string
	draftCustomSock  string
	draftDisabled    bool
	editorSaving     bool
	editorErr        string
	sshImport        remoteSSHImportModalState
	disc             remoteDiscoveryScanState
	pinCloud         remotePinCloudModalState
	// Remote shared desktop controller (Spec §16.3, §17).
	rd *remotedesktop.Controller
}

type remoteSSHImportModalState struct {
	// ~/.ssh/config Import modal
	importOpen     bool
	importLoading  bool
	importSaving   bool
	importFilter   string
	discoveredSSH  []sshconfig.DiscoveredHost
	importSelected map[string]bool
	importScroll   ui.ScrollState
	importErr      string
}

type remoteDiscoveryScanState struct {
	// Multi-network auto-discovery, 6-digit PIN pairing modal, and per-route health disclosure
	discoverLoading  bool
	discoverDone     bool
	discoverGen      uint64
	localDiscovered  []kongproto.DiscoveredHost
	discovered       []kongproto.DiscoveredHost
	discoverErr      string
	discoverTimedOut bool
	routesExpanded   map[string]bool
}

type remotePinCloudModalState struct {
	pinModalOpen          bool
	pinModalTarget        kongproto.DiscoveredHost
	pinModalInput         string
	pinModalSaving        bool
	pinModalErr           string
	cloudImportOpen       bool
	cloudImportTarget     kongproto.DiscoveredHost
	cloudImportChoices    []string
	cloudImportSelections map[string]bool
	cloudImportSaving     bool
	cloudImportErr        string
}

func (a *app) ensureRemoteSSHProbeLoaded(force bool) {
	targetSID := a.effectiveSettingsTarget()
	if !a.targetSupportsSSHOutbound(targetSID) || !a.hasControlBackendFor(targetSID) {
		return
	}
	st := &a.subsystems.remoteHostsUI
	if st.probeLoading || (st.probeLoaded && st.probeServerID == targetSID && !force) {
		return
	}
	st.probeLoading = true
	var extraSock []string
	if strings.TrimSpace(st.draftCustomSock) != "" {
		extraSock = append(extraSock, strings.TrimSpace(st.draftCustomSock))
	}
	gen := a.serverGenFor(targetSID)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		var caps sshconfig.ClientCapabilities
		_, _ = a.callServerNode(ctx, targetSID, "ssh.config.capabilities", kongrpc.SSHConfigCapabilitiesInput{}, &caps)
		var agOut kongrpc.SSHAgentsListOutput
		_, _ = a.callServerNode(ctx, targetSID, "ssh.agents.list", kongrpc.SSHAgentsListInput{CustomPaths: extraSock}, &agOut)
		apply := func() {
			if a.serverGenFor(targetSID) != gen {
				st.probeLoading = false
				return
			}
			st.probeLoading = false
			st.probeLoaded = true
			st.probeServerID = targetSID
			st.sshCaps = caps
			st.agents = agOut.Agents
			a.invalidateAllWindows()
		}
		if a.winLifecycle.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

func (a *app) openAddRemoteHostModal() {
	st := &a.subsystems.remoteHostsUI
	st.editorOpen = true
	st.editingID = ""
	st.draftLabel = ""
	if a.targetSupportsSSHOutbound(a.effectiveSettingsTarget()) {
		st.draftEndpoints = []string{"ssh://"}
	} else {
		st.draftEndpoints = []string{""}
	}
	st.draftToken = ""
	st.draftAgentChoice = ""
	st.draftCustomSock = ""
	st.draftDisabled = false
	st.editorSaving = false
	st.editorErr = ""
	a.ensureRemoteSSHProbeLoaded(true)
	a.invalidateAllWindows()
}

func (a *app) handleOpenURL(rawURL string) {
	if a.handleSessionDeepLink(rawURL) {
		return
	}
	if _, err := kongrpc.ParsePairingCode(rawURL); err != nil {
		return
	}
	if !a.winLifecycle.runtimeReady || (a.isDesktopPlatform() && a.remoteHostStore() == nil) {
		a.subsystems.pendingOpenURL = rawURL
		return
	}
	a.pairRemoteHostFromInput(rawURL)
}

func (a *app) pairRemoteHostFromInput(raw string) {
	bundle, err := kongrpc.ParsePairingCode(raw)
	if err != nil {
		st := &a.subsystems.remoteHostsUI
		msg := a.msg().RemoteClipboardNoPairing()
		if st.editorOpen {
			st.editorErr = msg
			a.invalidateAllWindows()
		} else {
			a.actionBlockedToast(a.msg().RemotePastePairing(), msg)
		}
		return
	}
	label := a.remoteClientLabel()
	store := a.remoteHostStore()
	if store == nil {
		if a.isDesktopPlatform() {
			a.subsystems.pendingOpenURL = raw
			return
		}
		// Mobile edge client not yet connected to any gateway: exchange the
		// pairing code directly, store the resulting BootstrapGateway, and dial.
		a.gw.mu.RLock()
		gwStore := a.gw.bootstrapStore
		a.gw.mu.RUnlock()
		if gwStore == nil {
			a.subsystems.pendingOpenURL = raw
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			rec, exErr := kongrpc.ExchangePairingBundle(ctx, bundle, label)
			if exErr != nil {
				a.runHubUIUpdate(func() {
					a.actionBlockedToast(a.msg().RemotePastePairing(), exErr.Error())
				})
				return
			}
			gwID := strings.TrimSpace(rec.ID)
			if gwID == "" {
				gwID = strings.TrimSpace(rec.HostID)
			}
			gw := gateway.BootstrapGateway{
				ID:              gwID,
				HostID:          strings.TrimSpace(rec.HostID),
				Label:           strings.TrimSpace(rec.Label),
				Endpoints:       append([]string(nil), rec.Endpoints...),
				TLSFingerprint:  strings.TrimSpace(rec.TLSFingerprint),
				IrohRelayURL:    strings.TrimSpace(rec.IrohRelayURL),
				IrohDirectAddrs: append([]string(nil), rec.IrohDirectAddrs...),
				Card:            rec.Card,
				Source:          "paired",
				Preferred:       true,
				Token:           strings.TrimSpace(rec.Token),
				RelayURL:        strings.TrimSpace(rec.RelayURL),
			}
			_ = gwStore.Put(gw)
			_ = gwStore.SetSelectedGatewayID(gw.ID)
			a.runHubUIUpdate(func() {
				a.switchIngressGatewayAsync(gw.ID)
			})
		}()
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		out, pErr := store.PairHost(ctx, kongproto.HostsPairInput{
			Code:  raw,
			Label: label,
		})
		a.runHubUIUpdate(func() {
			if pErr != nil {
				a.actionBlockedToast(a.msg().RemotePastePairing(), pErr.Error())
				return
			}
			a.applyHostsListOutput(kongproto.HostsListOutput{Hosts: out.Hosts, Hash: out.Hash})
		})
	}()
}

func (a *app) openEditRemoteHostModal(rec kongproto.HostRecord) {
	st := &a.subsystems.remoteHostsUI
	st.editorOpen = true
	st.editingID = rec.ID
	st.draftLabel = rec.Label
	if len(rec.Endpoints) > 0 {
		st.draftEndpoints = slices.Clone(rec.Endpoints)
	} else {
		st.draftEndpoints = []string{""}
	}
	st.draftToken = rec.Token
	st.draftDisabled = rec.Disabled
	st.editorSaving = false
	st.editorErr = ""

	agentSock := strings.TrimSpace(rec.SSHAgent)
	if agentSock == "" {
		st.draftAgentChoice = ""
		st.draftCustomSock = ""
	} else {
		matched := false
		for _, ag := range st.agents {
			if ag.SocketPath == agentSock {
				matched = true
				break
			}
		}
		if matched {
			st.draftAgentChoice = agentSock
			st.draftCustomSock = ""
		} else {
			st.draftAgentChoice = sshAgentCustomOption
			st.draftCustomSock = agentSock
		}
	}
	a.ensureRemoteSSHProbeLoaded(true)
	a.invalidateAllWindows()
}

func (a *app) saveRemoteHostDraft() {
	st := &a.subsystems.remoteHostsUI
	if st.editorSaving {
		return
	}
	store := a.remoteHostStore()
	if store == nil && a.isDesktopPlatform() {
		st.editorErr = a.msg().SidebarNotConnected()
		a.invalidateAllWindows()
		return
	}
	var endpoints []string
	for _, ep := range st.draftEndpoints {
		if trimmed := strings.TrimSpace(ep); trimmed != "" {
			endpoints = append(endpoints, trimmed)
		}
	}
	sshAgentVal := strings.TrimSpace(st.draftAgentChoice)
	if sshAgentVal == sshAgentCustomOption {
		sshAgentVal = strings.TrimSpace(st.draftCustomSock)
	}
	rec := kongproto.HostRecord{
		ID:        st.editingID,
		Label:     strings.TrimSpace(st.draftLabel),
		Endpoints: endpoints,
		SSHAgent:  sshAgentVal,
		Token:     strings.TrimSpace(st.draftToken),
		Disabled:  st.draftDisabled,
	}
	if store == nil {
		if len(rec.Endpoints) == 0 {
			st.editorErr = a.msg().RemoteMobileInvalidEndpoint()
			a.invalidateAllWindows()
			return
		}
		gwID := strings.TrimSpace(rec.ID)
		if gwID == "" {
			gwID = "manual:" + strings.TrimSpace(rec.Endpoints[0])
		}
		gwLabel := strings.TrimSpace(rec.Label)
		if gwLabel == "" {
			gwLabel = rec.Endpoints[0]
		}
		a.gw.mu.RLock()
		bStore := a.gw.bootstrapStore
		a.gw.mu.RUnlock()
		if bStore == nil {
			st.editorErr = a.msg().SidebarNotConnected()
			a.invalidateAllWindows()
			return
		}
		_ = bStore.Put(gateway.BootstrapGateway{
			ID:        gwID,
			Label:     gwLabel,
			Endpoints: append([]string(nil), rec.Endpoints...),
			Token:     rec.Token,
			Source:    "manual",
		})
		_ = bStore.SetSelectedGatewayID(gwID)
		st.editorOpen = false
		st.editorErr = ""
		a.switchIngressGatewayAsync(gwID)
		a.invalidateAllWindows()
		return
	}
	st.editorSaving = true
	st.editorErr = ""
	gen := a.server.gen
	a.invalidateAllWindows()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		out, err := store.PutHost(ctx, rec)
		apply := func() {
			if a.server.gen != gen {
				st.editorSaving = false
				return
			}
			st.editorSaving = false
			if err != nil {
				switch {
				case errors.Is(err, kongproto.ErrInvalidRemoteEndpoint):
					st.editorErr = a.msg().RemoteMobileInvalidEndpoint()
				case errors.Is(err, kongrpc.ErrPairingRejected):
					st.editorErr = a.msg().RemoteMobilePairingRejected()
				default:
					st.editorErr = err.Error()
				}
				a.invalidateAllWindows()
				return
			}
			st.editorOpen = false
			a.applyHostsListOutput(kongproto.HostsListOutput{
				Hosts: out.Hosts,
				Hash:  out.Hash,
			})
			a.invalidateAllWindows()
		}
		if a.winLifecycle.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

func (a *app) toggleRemoteHostDisabled(rec kongproto.HostRecord, disable bool) {
	store := a.remoteHostStore()
	if store == nil {
		return
	}
	updated := rec
	updated.Disabled = disable
	gen := a.server.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, err := store.PutHost(ctx, updated)
		apply := func() {
			if a.server.gen != gen {
				return
			}
			if err != nil {
				a.subsystems.remoteHostsUI.pageErr = err.Error()
				a.invalidateAllWindows()
				return
			}
			a.applyHostsListOutput(kongproto.HostsListOutput{
				Hosts: out.Hosts,
				Hash:  out.Hash,
			})
		}
		if a.winLifecycle.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

func (a *app) removeRemoteHostAsync(rec kongproto.HostRecord) {
	store := a.remoteHostStore()
	if store == nil {
		return
	}
	gen := a.server.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, err := store.RemoveHost(ctx, rec.ID, rec.Label)
		apply := func() {
			if a.server.gen != gen {
				return
			}
			if err != nil {
				a.subsystems.remoteHostsUI.pageErr = err.Error()
				a.invalidateAllWindows()
				return
			}
			a.applyHostsListOutput(kongproto.HostsListOutput{
				Hosts: out.Hosts,
				Hash:  out.Hash,
			})
		}
		if a.winLifecycle.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

func (a *app) openSSHConfigImportModal() {
	targetSID := a.effectiveSettingsTarget()
	if !a.targetSupportsSSHOutbound(targetSID) {
		return
	}
	st := &a.subsystems.remoteHostsUI
	st.sshImport.importOpen = true
	st.sshImport.importLoading = true
	st.sshImport.importSaving = false
	st.sshImport.importFilter = ""
	st.sshImport.discoveredSSH = nil
	st.sshImport.importSelected = make(map[string]bool)
	st.sshImport.importErr = ""
	a.invalidateAllWindows()

	if !a.hasControlBackendFor(targetSID) {
		st.sshImport.importLoading = false
		st.sshImport.importErr = a.msg().SidebarNotConnected()
		a.invalidateAllWindows()
		return
	}
	gen := a.serverGenFor(targetSID)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		var out kongrpc.SSHConfigHostsOutput
		_, err := a.callServerNode(ctx, targetSID, "ssh.config.hosts", kongrpc.SSHConfigHostsInput{}, &out)
		apply := func() {
			if a.serverGenFor(targetSID) != gen || !st.sshImport.importOpen {
				return
			}
			st.sshImport.importLoading = false
			if err != nil {
				st.sshImport.importErr = err.Error()
				a.invalidateAllWindows()
				return
			}
			st.sshImport.discoveredSSH = out.Hosts
			a.invalidateAllWindows()
		}
		if a.winLifecycle.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

func (a *app) importSelectedSSHHosts() {
	st := &a.subsystems.remoteHostsUI
	if st.sshImport.importSaving {
		return
	}
	targetSID := a.effectiveSettingsTarget()
	if !a.hasControlBackendFor(targetSID) {
		st.sshImport.importErr = a.msg().SidebarNotConnected()
		a.invalidateAllWindows()
		return
	}
	var chosen []sshconfig.DiscoveredHost
	for _, h := range st.sshImport.discoveredSSH {
		if st.sshImport.importSelected[h.Alias] {
			chosen = append(chosen, h)
		}
	}
	if len(chosen) == 0 {
		return
	}
	st.sshImport.importSaving = true
	st.sshImport.importErr = ""
	gen := a.serverGenFor(targetSID)
	a.invalidateAllWindows()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var lastOut kongproto.HostsPutOutput
		var firstErr error
		for _, h := range chosen {
			rec := kongproto.HostRecord{
				Label:     h.Alias,
				Endpoints: []string{h.Endpoint},
				SSHAgent:  h.IdentityAgent,
			}
			var out kongproto.HostsPutOutput
			if _, err := a.callServerNode(ctx, targetSID, "hosts.put", kongproto.HostsPutInput{Host: rec}, &out); err != nil {
				firstErr = err
				break
			}
			lastOut = out
		}
		apply := func() {
			if a.serverGenFor(targetSID) != gen {
				st.sshImport.importSaving = false
				return
			}
			st.sshImport.importSaving = false
			if firstErr != nil {
				st.sshImport.importErr = firstErr.Error()
				a.invalidateAllWindows()
				return
			}
			st.sshImport.importOpen = false
			if targetSID == localServerID && (len(lastOut.Hosts) > 0 || lastOut.Hash != "") {
				a.applyHostsListOutput(kongproto.HostsListOutput{
					Hosts: lastOut.Hosts,
					Hash:  lastOut.Hash,
				})
			} else {
				a.syncRemoteHostsFromLocalServer()
			}
			a.invalidateAllWindows()
		}
		if a.winLifecycle.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

func transportBadgeText(tx locales.Messages, kind string) string {
	switch kind {
	case "lan":
		return tx.RemoteTransportLAN()
	case "p2p":
		return tx.RemoteTransportP2P()
	case "relay":
		return tx.RemoteTransportRelay()
	case "tailscale":
		return "Tailscale"
	case "ssh":
		return "SSH"
	case "https":
		return "HTTPS"
	case "local":
		return tx.HostLocalLabel()
	default:
		return "TCP"
	}
}

type remoteStatusDotOpts struct {
	key           string
	p             kit.Palette
	color         ui.Color
	size          float32
	pulsing       bool
	disableMotion bool
	label         string
	tooltip       string
	onClick       func()
}

// remoteStatusDot renders the connectivity beacon as a clickable dot: green when
// the host is reachable, red when it is not. Clicking it pings the host.
func remoteStatusDot(c *ui.Context, o remoteStatusDotOpts) ui.Element {
	draw := func() {
		pulseOn := false
		if o.pulsing && !o.disableMotion {
			pulseOn = (c.Now().UnixMilli()/280)%2 == 0
			c.After(280 * time.Millisecond)
		}
		ui.Box(c).Size(o.size, o.size).Shrink(0).Draw(func(pt *ui.Painter, r ui.Rect) {
			if pulseOn {
				halo := o.size * 0.45
				pt.Fill(ui.Rect{X: r.X - halo, Y: r.Y - halo, W: r.W + halo*2, H: r.H + halo*2},
					o.color.Alpha(.22), (r.W+halo*2)/2)
			}
			pt.Fill(r, o.color, r.W/2)
		})
	}
	if o.onClick == nil {
		return ui.Box(c).Size(18, 18).Center().Shrink(0).Tooltip(o.tooltip).Children(draw)
	}
	btn := ui.ButtonBase(c.Key(o.key)).Size(18, 18).Radius(9).Center().Shrink(0).
		Label(o.label).Tooltip(o.tooltip)
	switch {
	case btn.Pressed():
		btn.Background(o.p.Text.Alpha(.10))
	case btn.Hovered():
		btn.Background(o.p.Text.Alpha(.06))
	}
	btn.Children(draw)
	btn.OnClick(o.onClick)
	return btn
}

func hostSourceBadgeText(tx locales.Messages, rec kongproto.HostRecord) string {
	return discoverySourceBadgeText(tx, rec.Source)
}

func discoverySourceBadgeText(tx locales.Messages, source string) string {
	switch strings.ToLower(strings.TrimSpace(source)) {
	case "icloud":
		return tx.RemoteSourceICloud()
	case "tailscale":
		return tx.DiscoverBadgeTailscale()
	case "lan":
		return tx.DiscoverBadgeLAN()
	default:
		return ""
	}
}

var (
	localDiscoveryTimeout     = 10 * time.Second
	discoverCloudGraceTimeout = 3 * time.Second
)

func (a *app) setDiscoverError(err error) {
	st := &a.subsystems.remoteHostsUI
	if err == nil {
		st.disc.discoverTimedOut = false
		st.disc.discoverErr = ""
		return
	}
	if errors.Is(err, context.DeadlineExceeded) {
		st.disc.discoverTimedOut = true
		st.disc.discoverErr = ""
		return
	}
	st.disc.discoverTimedOut = false
	st.disc.discoverErr = a.formatAppError(err)
}

func (a *app) discoverRemoteHostsAsync() {
	a.discoverRemoteHostsWithStore(a.remoteHostStore())
}

func (a *app) discoverRemoteHostsWithStore(store remoteHostStore) {
	if store == nil {
		return
	}
	st := &a.subsystems.remoteHostsUI
	if st.disc.discoverLoading {
		return
	}
	st.disc.discoverGen++
	gen := st.disc.discoverGen
	st.disc.discoverLoading = true
	st.disc.discoverErr = ""
	st.disc.discoverTimedOut = false
	a.syncLocalServerCloudMeshAsync()
	a.invalidateAllWindows()

	go func() {
		type discoveryResult struct {
			out kongproto.HostsDiscoverOutput
			err error
		}
		localCh := make(chan discoveryResult, 1)
		cloudCh := make(chan struct{}, 1)
		go func() {
			localCtx, cancel := context.WithTimeout(context.Background(), localDiscoveryTimeout)
			defer cancel()
			out, err := store.DiscoverHosts(localCtx)
			localCh <- discoveryResult{out: out, err: err}
		}()
		go func() {
			cloudCtx, cancel := context.WithTimeout(context.Background(), cloudSyncTimeout)
			defer cancel()
			_ = a.fetchICloudPeerHosts(cloudCtx)
			cloudCh <- struct{}{}
		}()

		applyMerged := func(finishLoading bool) {
			if st.disc.discoverGen != gen {
				return
			}
			hosts := kongproto.MergeDiscoveredHosts(
				strings.TrimSpace(a.server.status.HostID),
				a.remoteHostsSnapshot(),
				st.disc.localDiscovered,
				a.cloudRegistryDiscoveredHosts(),
			)
			st.disc.discovered = hosts
			st.disc.discoverDone = true
			if finishLoading {
				st.disc.discoverLoading = false
			}
		}

		graceTimer := time.NewTimer(discoverCloudGraceTimeout)
		defer graceTimer.Stop()

		var (
			localDone    bool
			cloudDone    bool
			graceExpired bool
		)

		for !localDone || (!cloudDone && !graceExpired) {
			select {
			case local := <-localCh:
				localDone = true
				finishLoading := cloudDone || graceExpired
				a.runHubUIUpdate(func() {
					if st.disc.discoverGen != gen {
						return
					}
					st.disc.localDiscovered = slices.Clone(local.out.Hosts)
					applyMerged(finishLoading)
					if len(st.disc.discovered) == 0 && local.err != nil {
						a.setDiscoverError(local.err)
					} else {
						a.setDiscoverError(nil)
					}
					a.invalidateAllWindows()
				})
			case <-cloudCh:
				cloudDone = true
				if !graceTimer.Stop() {
					select {
					case <-graceTimer.C:
					default:
					}
				}
				graceExpired = true
				finishLoading := localDone
				a.runHubUIUpdate(func() {
					if st.disc.discoverGen != gen {
						return
					}
					applyMerged(finishLoading)
					if len(st.disc.discovered) > 0 {
						st.disc.discoverTimedOut = false
						st.disc.discoverErr = ""
					}
					a.invalidateAllWindows()
				})
			case <-graceTimer.C:
				graceExpired = true
				if localDone {
					a.runHubUIUpdate(func() {
						if st.disc.discoverGen != gen {
							return
						}
						st.disc.discoverLoading = false
						a.invalidateAllWindows()
					})
				}
			}
		}

		// Keep waiting on a slow CloudKit refresh in the background up to
		// cloudSyncTimeout so newly fetched iCloud devices still appear once ready.
		if !cloudDone {
			<-cloudCh
			a.runHubUIUpdate(func() {
				if st.disc.discoverGen == gen {
					applyMerged(false)
					if len(st.disc.discovered) > 0 {
						st.disc.discoverTimedOut = false
						st.disc.discoverErr = ""
					}
				}
				a.invalidateAllWindows()
			})
		}
	}()
}

func (a *app) removeDiscoveredHost(d kongproto.DiscoveredHost) {
	st := &a.subsystems.remoteHostsUI
	matches := func(item kongproto.DiscoveredHost) bool {
		return (d.HostID != "" && item.HostID == d.HostID) ||
			(d.HostID == "" && item.HostID == "" && len(d.Endpoints) > 0 && len(item.Endpoints) > 0 && item.Endpoints[0] == d.Endpoints[0])
	}
	kept := st.disc.discovered[:0]
	for _, item := range st.disc.discovered {
		if matches(item) {
			continue
		}
		kept = append(kept, item)
	}
	st.disc.discovered = kept
	keptLocal := st.disc.localDiscovered[:0]
	for _, item := range st.disc.localDiscovered {
		if matches(item) {
			continue
		}
		keptLocal = append(keptLocal, item)
	}
	st.disc.localDiscovered = keptLocal
}

func (a *app) connectDiscoveredTailscaleHost(d kongproto.DiscoveredHost) {
	store := a.remoteHostStore()
	if store == nil || len(d.Endpoints) == 0 {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, err := store.PutHost(ctx, kongproto.HostRecord{
			HostID:              d.HostID,
			Label:               d.Label,
			Endpoints:           slices.Clone(d.Endpoints),
			TLSFingerprint:      d.TLSFingerprint,
			Source:              strings.ToLower(strings.TrimSpace(d.Source)),
			RelayURL:            d.RelayURL,
			RegistryManaged:     true,
			TransportSelections: cloudImportTransportChoices(d, nil),
		})
		a.runHubUIUpdate(func() {
			if err != nil {
				a.setDiscoverError(err)
				a.invalidateAllWindows()
				return
			}
			a.removeDiscoveredHost(d)
			a.applyHostsListOutput(kongproto.HostsListOutput{Hosts: out.Hosts, Hash: out.Hash})
		})
	}()
}

func (a *app) openPINPairModal(d kongproto.DiscoveredHost) {
	st := &a.subsystems.remoteHostsUI
	st.pinCloud.pinModalTarget = d
	st.pinCloud.pinModalInput = ""
	st.pinCloud.pinModalErr = ""
	st.pinCloud.pinModalSaving = false
	st.pinCloud.pinModalOpen = true
	a.invalidateAllWindows()
}
