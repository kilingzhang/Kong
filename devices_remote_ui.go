package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongd"
	"kong/internal/kongd/sshagent"
	"kong/internal/kongd/sshconfig"
	"kong/locales"
)

const sshAgentCustomOption = "__custom__"

type remoteHostsUIState struct {
	scroll ui.ScrollState

	// On-demand OpenSSH & agent probe state (loaded when opening Remote settings or Host editor; zero idle polling)
	probeLoaded  bool
	probeLoading bool
	sshCaps      sshconfig.ClientCapabilities
	agents       []sshagent.AgentInfo
	pageErr      string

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

	// ~/.ssh/config Import modal
	importOpen     bool
	importLoading  bool
	importSaving   bool
	importFilter   string
	discoveredSSH  []sshconfig.DiscoveredHost
	importSelected map[string]bool
	importScroll   ui.ScrollState
	importErr      string

	// Multi-network auto-discovery, 6-digit PIN pairing modal, and per-route health disclosure
	discoverLoading       bool
	discoverDone          bool
	discoverGen           uint64
	localDiscovered       []kongd.DiscoveredHost
	discovered            []kongd.DiscoveredHost
	discoverErr           string
	discoverTimedOut      bool
	routesExpanded        map[string]bool
	pinModalOpen          bool
	pinModalTarget        kongd.DiscoveredHost
	pinModalInput         string
	pinModalSaving        bool
	pinModalErr           string
	cloudImportOpen       bool
	cloudImportTarget     kongd.DiscoveredHost
	cloudImportChoices    []string
	cloudImportSelections map[string]bool
	cloudImportSaving     bool
	cloudImportErr        string

	// Remote shared desktop panel (Spec §16.3, §17).
	desktop remoteDesktopState
}

func (a *app) ensureRemoteSSHProbeLoaded(force bool) {
	if !a.isDesktopPlatform() {
		return
	}
	st := &a.remoteHostsUI
	if st.probeLoading || (st.probeLoaded && !force) {
		return
	}
	client := a.server.client
	if !a.server.connected || client == nil {
		return
	}
	st.probeLoading = true
	var extraSock []string
	if strings.TrimSpace(st.draftCustomSock) != "" {
		extraSock = append(extraSock, strings.TrimSpace(st.draftCustomSock))
	}
	gen := a.server.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		caps, _ := client.SSHClientCapabilities(ctx, "")
		agents, _ := client.ListSSHAgents(ctx, extraSock...)
		apply := func() {
			if a.server.gen != gen {
				st.probeLoading = false
				return
			}
			st.probeLoading = false
			st.probeLoaded = true
			st.sshCaps = caps
			st.agents = agents
			a.invalidateAllWindows()
		}
		if a.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

func (a *app) openAddRemoteHostModal() {
	st := &a.remoteHostsUI
	st.editorOpen = true
	st.editingID = ""
	st.draftLabel = ""
	if a.isDesktopPlatform() {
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
	if _, err := kongd.ParsePairingCode(rawURL); err != nil {
		return
	}
	if a.remoteHostStore() == nil {
		a.pendingOpenURL = rawURL
		return
	}
	a.pairRemoteHostFromInput(rawURL)
}

func (a *app) pairRemoteHostFromInput(raw string) {
	if _, err := kongd.ParsePairingCode(raw); err != nil {
		st := &a.remoteHostsUI
		msg := a.msg().RemoteClipboardNoPairing()
		if st.editorOpen {
			st.editorErr = msg
			a.invalidateAllWindows()
		} else {
			a.actionBlockedToast(a.msg().RemotePastePairing(), msg)
		}
		return
	}
	store := a.remoteHostStore()
	if store == nil {
		a.pendingOpenURL = raw
		return
	}
	label := a.remoteClientLabel()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		out, pErr := store.PairHost(ctx, kongd.HostsPairInput{
			Code:  raw,
			Label: label,
		})
		a.runHubUIUpdate(func() {
			if pErr != nil {
				a.actionBlockedToast(a.msg().RemotePastePairing(), pErr.Error())
				return
			}
			a.clearCloudAutoEnrollOptOut(out.Host.HostID)
			a.applyHostsListOutput(kongd.HostsListOutput{Hosts: out.Hosts, Hash: out.Hash})
		})
	}()
}

func (a *app) openEditRemoteHostModal(rec kongd.HostRecord) {
	st := &a.remoteHostsUI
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
	st := &a.remoteHostsUI
	if st.editorSaving {
		return
	}
	store := a.remoteHostStore()
	if store == nil {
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
	rec := kongd.HostRecord{
		ID:        st.editingID,
		Label:     strings.TrimSpace(st.draftLabel),
		Endpoints: endpoints,
		SSHAgent:  sshAgentVal,
		Token:     strings.TrimSpace(st.draftToken),
		Disabled:  st.draftDisabled,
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
				case errors.Is(err, kongd.ErrInvalidRemoteEndpoint):
					st.editorErr = a.msg().RemoteMobileInvalidEndpoint()
				case errors.Is(err, kongd.ErrPairingRejected):
					st.editorErr = a.msg().RemoteMobilePairingRejected()
				default:
					st.editorErr = err.Error()
				}
				a.invalidateAllWindows()
				return
			}
			st.editorOpen = false
			if out.Host.ID != "" && !out.Host.Disabled {
				a.hub.mu.Lock()
				if cur := a.hub.conns[out.Host.ID]; cur != nil {
					cur.retryAttempt = 0
				}
				a.hub.mu.Unlock()
			}
			a.applyHostsListOutput(kongd.HostsListOutput{
				Hosts: out.Hosts,
				Hash:  out.Hash,
			})
			a.invalidateAllWindows()
		}
		if a.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

func (a *app) toggleRemoteHostDisabled(rec kongd.HostRecord, disable bool) {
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
				a.remoteHostsUI.pageErr = err.Error()
				a.invalidateAllWindows()
				return
			}
			a.applyHostsListOutput(kongd.HostsListOutput{
				Hosts: out.Hosts,
				Hash:  out.Hash,
			})
		}
		if a.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

func (a *app) removeRemoteHostAsync(rec kongd.HostRecord) {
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
				a.remoteHostsUI.pageErr = err.Error()
				a.invalidateAllWindows()
				return
			}
			// Keep the same-account HPKE credential request/grant in iCloud KVS when
			// removing a host from this device's local list: un-imported hosts are never
			// fetched with credentials, actual access revocation happens on the host's
			// Paired Clients list or on iCloud sign-out, and preserving the grant lets
			// delete-and-reimport reconnect immediately without a 15-minute KVS round-trip.
			// Record an auto-enroll opt-out so background iCloud sync does not silently
			// re-add the device, while keeping it visible in Nearby & Same-Account Devices.
			if strings.TrimSpace(rec.HostID) != "" {
				a.markCloudAutoEnrollOptOut(rec.HostID)
			}
			a.applyHostsListOutput(kongd.HostsListOutput{
				Hosts: out.Hosts,
				Hash:  out.Hash,
			})
		}
		if a.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

func (a *app) openSSHConfigImportModal() {
	st := &a.remoteHostsUI
	st.importOpen = true
	st.importLoading = true
	st.importSaving = false
	st.importFilter = ""
	st.discoveredSSH = nil
	st.importSelected = make(map[string]bool)
	st.importErr = ""
	a.invalidateAllWindows()

	client := a.server.client
	if !a.server.connected || client == nil {
		st.importLoading = false
		st.importErr = a.msg().SidebarNotConnected()
		a.invalidateAllWindows()
		return
	}
	gen := a.server.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		hosts, err := client.DiscoverSSHConfigHosts(ctx, "")
		apply := func() {
			if a.server.gen != gen || !st.importOpen {
				return
			}
			st.importLoading = false
			if err != nil {
				st.importErr = err.Error()
				a.invalidateAllWindows()
				return
			}
			st.discoveredSSH = hosts
			a.invalidateAllWindows()
		}
		if a.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

func (a *app) importSelectedSSHHosts() {
	st := &a.remoteHostsUI
	if st.importSaving {
		return
	}
	client := a.server.client
	if !a.server.connected || client == nil {
		st.importErr = a.msg().SidebarNotConnected()
		a.invalidateAllWindows()
		return
	}
	var chosen []sshconfig.DiscoveredHost
	for _, h := range st.discoveredSSH {
		if st.importSelected[h.Alias] {
			chosen = append(chosen, h)
		}
	}
	if len(chosen) == 0 {
		return
	}
	st.importSaving = true
	st.importErr = ""
	gen := a.server.gen
	a.invalidateAllWindows()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var lastOut kongd.HostsPutOutput
		var firstErr error
		for _, h := range chosen {
			rec := kongd.HostRecord{
				Label:     h.Alias,
				Endpoints: []string{h.Endpoint},
				SSHAgent:  h.IdentityAgent,
			}
			out, err := client.PutHost(ctx, rec)
			if err != nil {
				firstErr = err
				break
			}
			lastOut = out
		}
		apply := func() {
			if a.server.gen != gen {
				st.importSaving = false
				return
			}
			st.importSaving = false
			if firstErr != nil {
				st.importErr = firstErr.Error()
				a.invalidateAllWindows()
				return
			}
			st.importOpen = false
			if len(lastOut.Hosts) > 0 || lastOut.Hash != "" {
				a.applyHostsListOutput(kongd.HostsListOutput{
					Hosts: lastOut.Hosts,
					Hash:  lastOut.Hash,
				})
			} else {
				a.syncRemoteHostsFromLocalServer()
			}
			a.invalidateAllWindows()
		}
		if a.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

func (a *app) setSSHTermGuardAsync(enabled bool) {
	client := a.server.client
	if !a.server.connected || client == nil {
		return
	}
	st := &a.remoteHostsUI
	st.pageErr = ""
	gen := a.server.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		caps, err := client.SetSSHTermGuard(ctx, enabled, "")
		apply := func() {
			if a.server.gen != gen {
				return
			}
			if err != nil {
				st.pageErr = err.Error()
			} else {
				st.sshCaps = caps
			}
			a.invalidateAllWindows()
		}
		if a.runtimeReady {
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

// remoteStatusDot renders the connectivity beacon as a clickable dot: green when
// the host is reachable, red when it is not. Clicking it pings the host.
func remoteStatusDot(c *ui.Context, key string, p uiPalette, color ui.Color, size float32, pulsing, disableMotion bool, label, tooltip string, onClick func()) ui.Element {
	draw := func() {
		pulseOn := false
		if pulsing && !disableMotion {
			pulseOn = (c.Now().UnixMilli()/280)%2 == 0
			c.After(280 * time.Millisecond)
		}
		ui.Box(c).Size(size, size).Shrink(0).Draw(func(pt *ui.Painter, r ui.Rect) {
			if pulseOn {
				halo := size * 0.45
				pt.Fill(ui.Rect{X: r.X - halo, Y: r.Y - halo, W: r.W + halo*2, H: r.H + halo*2},
					color.Alpha(.22), (r.W+halo*2)/2)
			}
			pt.Fill(r, color, r.W/2)
		})
	}
	if onClick == nil {
		return ui.Box(c).Size(18, 18).Center().Shrink(0).Tooltip(tooltip).Children(draw)
	}
	btn := ui.ButtonBase(c.Key(key)).Size(18, 18).Radius(9).Center().Shrink(0).
		Label(label).Tooltip(tooltip)
	switch {
	case btn.Pressed():
		btn.Background(p.Text.Alpha(.10))
	case btn.Hovered():
		btn.Background(p.Text.Alpha(.06))
	}
	btn.Children(draw)
	btn.OnClick(onClick)
	return btn
}

func hostSourceBadgeText(tx locales.Messages, rec kongd.HostRecord) string {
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
	case "declarative":
		return "hosts.toml"
	default:
		return ""
	}
}

var (
	localDiscoveryTimeout     = 10 * time.Second
	discoverCloudGraceTimeout = 3 * time.Second
)

func (a *app) setDiscoverError(err error) {
	st := &a.remoteHostsUI
	if err == nil {
		st.discoverTimedOut = false
		st.discoverErr = ""
		return
	}
	if errors.Is(err, context.DeadlineExceeded) {
		st.discoverTimedOut = true
		st.discoverErr = ""
		return
	}
	st.discoverTimedOut = false
	st.discoverErr = a.formatAppError(err)
}

func (a *app) discoverRemoteHostsAsync() {
	a.discoverRemoteHostsWithStore(a.remoteHostStore())
}

func (a *app) discoverRemoteHostsWithStore(store remoteHostStore) {
	if store == nil {
		return
	}
	st := &a.remoteHostsUI
	if st.discoverLoading {
		return
	}
	st.discoverGen++
	gen := st.discoverGen
	st.discoverLoading = true
	st.discoverErr = ""
	st.discoverTimedOut = false
	a.syncLocalServerCloudMeshAsync()
	a.invalidateAllWindows()

	go func() {
		type discoveryResult struct {
			out kongd.HostsDiscoverOutput
			err error
		}
		type cloudResult struct {
			latest  kongd.HostsListOutput
			changed bool
			err     error
		}
		localCh := make(chan discoveryResult, 1)
		cloudCh := make(chan cloudResult, 1)
		go func() {
			localCtx, cancel := context.WithTimeout(context.Background(), localDiscoveryTimeout)
			defer cancel()
			out, err := store.DiscoverHosts(localCtx)
			localCh <- discoveryResult{out: out, err: err}
		}()
		go func() {
			cloudCtx, cancel := context.WithTimeout(context.Background(), cloudSyncTimeout)
			defer cancel()
			latest, changed, err := a.refreshCloudRegistryForDiscovery(cloudCtx, store)
			cloudCh <- cloudResult{latest: latest, changed: changed, err: err}
		}()

		applyMerged := func(finishLoading bool) {
			if st.discoverGen != gen {
				return
			}
			hosts := kongd.MergeDiscoveredHosts(
				strings.TrimSpace(a.server.status.HostID),
				a.remoteHostsSnapshot(),
				st.localDiscovered,
				a.cloudRegistryDiscoveredHosts(),
			)
			st.discovered = hosts
			st.discoverDone = true
			if finishLoading {
				st.discoverLoading = false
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
					if st.discoverGen != gen {
						return
					}
					st.localDiscovered = slices.Clone(local.out.Hosts)
					applyMerged(finishLoading)
					if len(st.discovered) == 0 && local.err != nil {
						a.setDiscoverError(local.err)
					} else {
						a.setDiscoverError(nil)
					}
					a.invalidateAllWindows()
				})
			case cloud := <-cloudCh:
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
					if cloud.changed {
						a.applyHostsListOutput(cloud.latest)
					}
					if st.discoverGen != gen {
						return
					}
					applyMerged(finishLoading)
					if len(st.discovered) > 0 {
						st.discoverTimedOut = false
						st.discoverErr = ""
					}
					a.invalidateAllWindows()
				})
			case <-graceTimer.C:
				graceExpired = true
				if localDone {
					a.runHubUIUpdate(func() {
						if st.discoverGen != gen {
							return
						}
						st.discoverLoading = false
						a.invalidateAllWindows()
					})
				}
			}
		}

		// Keep waiting on a slow CloudKit refresh in the background up to
		// cloudSyncTimeout so newly fetched iCloud devices still appear once ready.
		if !cloudDone {
			cloud := <-cloudCh
			a.runHubUIUpdate(func() {
				if cloud.changed {
					a.applyHostsListOutput(cloud.latest)
				}
				if st.discoverGen == gen {
					applyMerged(false)
					if len(st.discovered) > 0 {
						st.discoverTimedOut = false
						st.discoverErr = ""
					}
				}
				a.invalidateAllWindows()
			})
		}
	}()
}

func (a *app) removeDiscoveredHost(d kongd.DiscoveredHost) {
	st := &a.remoteHostsUI
	matches := func(item kongd.DiscoveredHost) bool {
		return (d.HostID != "" && item.HostID == d.HostID) ||
			(d.HostID == "" && item.HostID == "" && len(d.Endpoints) > 0 && len(item.Endpoints) > 0 && item.Endpoints[0] == d.Endpoints[0])
	}
	kept := st.discovered[:0]
	for _, item := range st.discovered {
		if matches(item) {
			continue
		}
		kept = append(kept, item)
	}
	st.discovered = kept
	keptLocal := st.localDiscovered[:0]
	for _, item := range st.localDiscovered {
		if matches(item) {
			continue
		}
		keptLocal = append(keptLocal, item)
	}
	st.localDiscovered = keptLocal
}

func (a *app) connectDiscoveredTailscaleHost(d kongd.DiscoveredHost) {
	store := a.remoteHostStore()
	if store == nil || len(d.Endpoints) == 0 {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, err := store.PutHost(ctx, kongd.HostRecord{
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
			a.clearCloudAutoEnrollOptOut(d.HostID)
			a.requestCloudCredential(d.HostID, d.TLSFingerprint)
			a.removeDiscoveredHost(d)
			a.applyHostsListOutput(kongd.HostsListOutput{Hosts: out.Hosts, Hash: out.Hash})
		})
	}()
}

func (a *app) openPINPairModal(d kongd.DiscoveredHost) {
	st := &a.remoteHostsUI
	st.pinModalTarget = d
	st.pinModalInput = ""
	st.pinModalErr = ""
	st.pinModalSaving = false
	st.pinModalOpen = true
	a.invalidateAllWindows()
}

func (a *app) submitPINPairing() {
	st := &a.remoteHostsUI
	store := a.remoteHostStore()
	if store == nil || st.pinModalSaving || len(st.pinModalTarget.Endpoints) == 0 {
		return
	}
	digits := strings.TrimSpace(strings.ReplaceAll(st.pinModalInput, " ", ""))
	if len(digits) != 6 {
		return
	}
	st.pinModalSaving = true
	st.pinModalErr = ""
	a.invalidateAllWindows()
	target := st.pinModalTarget
	label := a.remoteClientLabel()
	source := strings.ToLower(strings.TrimSpace(target.Source))
	registryManaged := source == "lan"
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		out, err := store.PairHost(ctx, kongd.HostsPairInput{
			Endpoint:            target.Endpoints[0],
			TLSFingerprint:      target.TLSFingerprint,
			PIN:                 digits,
			Label:               label,
			HostID:              target.HostID,
			Source:              source,
			TransportSelections: nil, // Auto mode: adopt all advertised routes (LAN + P2P + Tailscale)
			RegistryManaged:     registryManaged,
		})
		a.runHubUIUpdate(func() {
			st.pinModalSaving = false
			if err != nil {
				st.pinModalErr = err.Error()
				a.invalidateAllWindows()
				return
			}
			st.pinModalOpen = false
			st.pinModalInput = ""
			st.pinModalErr = ""
			a.clearCloudAutoEnrollOptOut(target.HostID)
			a.removeDiscoveredHost(target)
			a.applyHostsListOutput(kongd.HostsListOutput{Hosts: out.Hosts, Hash: out.Hash})
		})
	}()
}

func cloudImportTransportChoices(target kongd.DiscoveredHost, selected []string) []string {
	transports := make([]string, 0, len(target.Endpoints)+len(selected))
	for _, endpoint := range target.Endpoints {
		transport := kongd.TransportForEndpoint(endpoint)
		if !slices.Contains(transports, transport) {
			transports = append(transports, transport)
		}
	}
	for _, transport := range kongd.NormalizeTransportSelections(selected) {
		if !slices.Contains(transports, transport) {
			transports = append(transports, transport)
		}
	}
	return transports
}

func (a *app) openCloudImportDialog(target kongd.DiscoveredHost) {
	st := &a.remoteHostsUI
	st.cloudImportTarget = target
	st.cloudImportChoices = cloudImportTransportChoices(target, nil)
	st.cloudImportSelections = make(map[string]bool)
	for _, transport := range st.cloudImportChoices {
		st.cloudImportSelections[transport] = true
	}
	st.cloudImportErr = ""
	st.cloudImportSaving = false
	st.cloudImportOpen = true
	a.invalidateAllWindows()
}

func (a *app) openCloudMethodEditor(rec kongd.HostRecord) {
	target := kongd.DiscoveredHost{
		HostID:         rec.HostID,
		Label:          rec.Label,
		Endpoints:      slices.Clone(rec.Endpoints),
		TLSFingerprint: rec.TLSFingerprint,
		IrohRelayURL:   rec.IrohRelayURL,
		Token:          rec.Token,
		RelayURL:       rec.RelayURL,
		Source:         "icloud",
		RecordID:       rec.ID,
	}
	for _, host := range a.cloudRegistrySnapshot() {
		if host.HostID != rec.HostID {
			continue
		}
		target.Endpoints = normalizeCloudEndpoints(append(target.Endpoints, host.Endpoints...))
		if target.TLSFingerprint == "" {
			target.TLSFingerprint = host.TLSFingerprint
		}
		if host.IrohRelayURL != "" {
			target.IrohRelayURL = host.IrohRelayURL
		}
		if target.Token == "" {
			target.Token = host.Token
		}
		if target.RelayURL == "" {
			target.RelayURL = host.RelayURL
		}
		break
	}
	a.openCloudImportDialog(target)
	a.remoteHostsUI.cloudImportSelections = make(map[string]bool)
	selected := kongd.NormalizeTransportSelections(rec.TransportSelections)
	a.remoteHostsUI.cloudImportChoices = cloudImportTransportChoices(target, selected)
	if len(selected) == 0 {
		for _, transport := range a.remoteHostsUI.cloudImportChoices {
			a.remoteHostsUI.cloudImportSelections[transport] = true
		}
	} else {
		for _, transport := range selected {
			a.remoteHostsUI.cloudImportSelections[transport] = true
		}
	}
}

func (a *app) submitCloudImport() {
	st := &a.remoteHostsUI
	store := a.remoteHostStore()
	if store == nil || st.cloudImportSaving {
		return
	}
	selected := make([]string, 0, len(st.cloudImportSelections))
	for transport, enabled := range st.cloudImportSelections {
		if enabled {
			selected = append(selected, transport)
		}
	}
	slices.Sort(selected)
	if len(selected) == 0 {
		st.cloudImportErr = a.msg().DiscoverImportNoTransport()
		a.invalidateAllWindows()
		return
	}
	endpoints := kongd.EndpointsForTransports(st.cloudImportTarget.Endpoints, selected)
	editing := strings.TrimSpace(st.cloudImportTarget.RecordID) != ""
	if len(endpoints) == 0 && !editing {
		st.cloudImportErr = a.msg().DiscoverImportNoTransport()
		a.invalidateAllWindows()
		return
	}
	rec := kongd.HostRecord{}
	if editing {
		for _, existing := range a.remoteHostsSnapshot() {
			if existing.ID == st.cloudImportTarget.RecordID {
				rec = existing
				break
			}
		}
		if rec.ID == "" {
			st.cloudImportErr = a.msg().RemoteEmptyTitle()
			a.invalidateAllWindows()
			return
		}
	} else {
		rec = kongd.HostRecord{
			Label:           st.cloudImportTarget.Label,
			HostID:          st.cloudImportTarget.HostID,
			TLSFingerprint:  st.cloudImportTarget.TLSFingerprint,
			IrohRelayURL:    st.cloudImportTarget.IrohRelayURL,
			Token:           st.cloudImportTarget.Token,
			RelayURL:        st.cloudImportTarget.RelayURL,
			Source:          "icloud",
			RegistryManaged: true,
		}
	}
	rec.Endpoints = kongd.SortEndpointsByPreference(endpoints)
	rec.TransportSelections = selected
	if rec.Source == "" {
		rec.Source = "icloud"
	}
	st.cloudImportSaving = true
	st.cloudImportErr = ""
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		out, err := store.PutHost(ctx, rec)
		a.runHubUIUpdate(func() {
			st.cloudImportSaving = false
			if err != nil {
				st.cloudImportErr = err.Error()
				a.invalidateAllWindows()
				return
			}
			if rec.RegistryManaged {
				a.clearCloudAutoEnrollOptOut(rec.HostID)
				a.requestCloudCredential(rec.HostID, rec.TLSFingerprint)
			}
			st.cloudImportOpen = false
			if !editing {
				a.removeDiscoveredHost(st.cloudImportTarget)
			}
			a.applyHostsListOutput(kongd.HostsListOutput{Hosts: out.Hosts, Hash: out.Hash})
		})
	}()
}

func (a *app) cloudImportDialog(c *ui.Context, p uiPalette) {
	st := &a.remoteHostsUI
	if !st.cloudImportOpen {
		return
	}
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := settingsSurfacesFor(t)
	closeDialog := func() {
		st.cloudImportOpen = false
		st.cloudImportErr = ""
		a.invalidateAllWindows()
	}
	ui.DialogBase(c.Key("cloud-import-modal"), &st.cloudImportOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.13)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .18
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 380)
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(12).Clip()
		a.styleAdaptiveDialogPanel(c, panel, sheet, t.Text.Alpha(borderAlpha), 14, 18, 18, 18)
		if a.bindAdaptiveSheetGesture(c, "cloud-import-modal", sheet, &st.cloudImportOpen, closeDialog, backdrop, panel, scrimAlpha, t.Text.Alpha(borderAlpha)) {
			return
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, closeDialog)
			if st.cloudImportTarget.RecordID != "" {
				ui.Text(c, tx.DiscoverEditMethodsTitle()).FontSize(15).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.DiscoverEditMethodsDetail(displayHostLabel(st.cloudImportTarget.Label))).FontSize(12).TextColor(p.Muted)
			} else {
				ui.Text(c, tx.DiscoverImportTitle()).FontSize(15).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.DiscoverImportDetail(displayHostLabel(st.cloudImportTarget.Label))).FontSize(12).TextColor(p.Muted)
			}
			for _, transport := range st.cloudImportChoices {
				selected := st.cloudImportSelections[transport]
				settingsRow(c, p, transportBadgeText(tx, transport), "", func() {
					settingsSwitchKeyed(c.Key("cloud-import-"+transport), &selected).
						Label(transportBadgeText(tx, transport)).
						OnChange(func() {
							st.cloudImportSelections[transport] = selected
							a.invalidateAllWindows()
						})
				})
			}
			if st.cloudImportErr != "" {
				serverErrorRow(c, "cloud-import-error", p, tx, st.cloudImportErr, func() {
					st.cloudImportErr = ""
					a.invalidateAllWindows()
				})
			}
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
				settingsButton(c, "cloud-import-cancel", p, tx.ServerCancel()).OnClick(closeDialog)
				actionLabel := tx.DiscoverImportAction()
				if st.cloudImportTarget.RecordID != "" {
					actionLabel = tx.DiscoverEditMethodsAction()
				}
				settingsPrimaryButton(c, "cloud-import-submit", p, actionLabel).
					Disabled(st.cloudImportSaving).
					OnClick(a.submitCloudImport)
			})
		})
	})
}

func (a *app) moveHostEndpoint(rec kongd.HostRecord, idx, delta int) {
	store := a.remoteHostStore()
	target := idx + delta
	if store == nil || rec.Source == "declarative" || idx < 0 || idx >= len(rec.Endpoints) || target < 0 || target >= len(rec.Endpoints) {
		return
	}
	updated := rec
	updated.Endpoints = slices.Clone(rec.Endpoints)
	updated.Endpoints[idx], updated.Endpoints[target] = updated.Endpoints[target], updated.Endpoints[idx]
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		out, err := store.PutHost(ctx, updated)
		a.runHubUIUpdate(func() {
			if err != nil {
				a.remoteHostsUI.pageErr = err.Error()
				a.invalidateAllWindows()
				return
			}
			a.applyHostsListOutput(kongd.HostsListOutput{Hosts: out.Hosts, Hash: out.Hash})
		})
	}()
}

func (a *app) pinPairingDialog(c *ui.Context, p uiPalette) {
	st := &a.remoteHostsUI
	if !st.pinModalOpen {
		return
	}
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := settingsSurfacesFor(t)
	closePIN := func() {
		st.pinModalOpen = false
		st.pinModalErr = ""
		st.pinModalInput = ""
		a.invalidateAllWindows()
	}
	ui.DialogBase(c.Key("pin-pairing-modal"), &st.pinModalOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.13)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .18
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 360)
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(12).Clip()
		a.styleAdaptiveDialogPanel(c, panel, sheet, t.Text.Alpha(borderAlpha), 14, 18, 18, 18)
		if a.bindAdaptiveSheetGesture(c, "pin-pairing-modal", sheet, &st.pinModalOpen, closePIN, backdrop, panel, scrimAlpha, t.Text.Alpha(borderAlpha)) {
			return
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, closePIN)
			hostLabel := displayHostLabel(st.pinModalTarget.Label)
			if hostLabel == "" && len(st.pinModalTarget.Endpoints) > 0 {
				hostLabel = st.pinModalTarget.Endpoints[0]
			}
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Text(c, tx.PinModalTitle()).FontSize(15).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.PinModalPrompt(hostLabel)).FontSize(12).TextColor(p.Muted)
			})
			settingsTextField(c, "pin-pairing-input", &st.pinModalInput, tx.PinModalTitle(), tx.PinModalPlaceholder(), 0).
				FillWidth().AutoFocus().FontSize(20).FontWeight(600).Font(a.monoFontFamily()).
				OnSubmit(a.submitPINPairing)
			if st.pinModalErr != "" {
				serverErrorRow(c, "pin-modal-err", p, tx, st.pinModalErr, func() {
					st.pinModalErr = ""
					a.invalidateAllWindows()
				})
			}
			cleanLen := len(strings.TrimSpace(strings.ReplaceAll(st.pinModalInput, " ", "")))
			pinBtnH := a.touchControlSize(c, 30)
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
				settingsButton(c, "pin-modal-cancel", p, tx.ServerCancel()).Height(pinBtnH).OnClick(closePIN)
				settingsPrimaryButton(c, "pin-modal-submit", p, tx.PinModalSubmit()).
					Height(pinBtnH).
					Disabled(st.pinModalSaving || cleanLen != 6).
					OnClick(a.submitPINPairing)
			})
		})
	})
}

func (a *app) discoveredHostsSection(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, _ := settingsSurfacesFor(t)
	st := &a.remoteHostsUI

	settingsHeadingRow(c, p, tx.DiscoverHeading(), func() {
		ui.Box(c).Grow(1)
		scanLabel := tx.DiscoverRefresh()
		if st.discoverLoading {
			scanLabel = tx.DiscoverScanning()
		}
		settingsButton(c, "discover-scan-btn", p, scanLabel).
			MinHeight(workspaceControlSize(c, 28)).
			Disabled(st.discoverLoading || a.remoteHostStore() == nil).
			OnClick(a.discoverRemoteHostsAsync)
	}, false)

	settingsCard(c, card, func() {
		if len(st.discovered) == 0 {
			msg := tx.DiscoverEmpty()
			if st.discoverLoading {
				msg = tx.DiscoverScanning()
			}
			ui.Row(c).FillWidth().Padding(10, 0).Children(func() {
				ui.Text(c, msg).FontSize(12).TextColor(p.Muted)
			})
		} else {
			for i, d := range st.discovered {
				item := d
				if i > 0 {
					settingsRule(c, p)
				}
				epText := ""
				if len(item.Endpoints) > 0 {
					epText = item.Endpoints[0]
				}
				badgeLabel := discoverySourceBadgeText(tx, item.Source)
				transports := cloudImportTransportChoices(item, nil)
				methodLabels := make([]string, 0, len(transports))
				for _, transport := range transports {
					methodLabels = append(methodLabels, transportBadgeText(tx, transport))
				}
				keySuffix := item.HostID
				if keySuffix == "" {
					keySuffix = fmt.Sprint(i)
				}
				ui.Row(c.Key("discovered-row-"+keySuffix)).FillWidth().Padding(9, 0).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, displayHostLabel(item.Label)).FontSize(13).FontWeight(600).TextColor(p.Text).SingleLine()
							ui.Box(c).Height(18).Padding(0, 6).Radius(5).Background(trackColor).Border(1, t.Text.Alpha(.09)).Center().Children(func() {
								ui.Text(c, badgeLabel).FontSize(10.5).FontWeight(500).TextColor(p.Muted).SingleLine()
							})
						})
						if len(methodLabels) > 0 {
							ui.Text(c, strings.Join(methodLabels, " · ")).
								FontSize(10.5).FontWeight(500).TextColor(p.Muted).SingleLine().Ellipsis("…")
						}
						if epText != "" {
							ui.Text(c, epText).FontSize(11.5).Font(a.monoFontFamily()).TextColor(p.Muted).SingleLine().Ellipsis("…")
						}
					})
					if item.RequiresPairing {
						settingsPrimaryButton(c, "discover-pair-"+keySuffix, p, tx.DiscoverPairWithPIN()).
							MinHeight(workspaceControlSize(c, 28)).
							OnClick(func() { a.openPINPairModal(item) })
					} else if item.Source == "icloud" {
						settingsPrimaryButton(c, "discover-import-"+keySuffix, p, tx.DiscoverImportAction()).
							MinHeight(workspaceControlSize(c, 28)).
							OnClick(func() { a.openCloudImportDialog(item) })
					} else {
						settingsPrimaryButton(c, "discover-connect-"+keySuffix, p, tx.DiscoverConnectDirect()).
							MinHeight(workspaceControlSize(c, 28)).
							OnClick(func() { a.connectDiscoveredTailscaleHost(item) })
					}
				})
			}
		}
		if errMsg := func() string {
			if st.discoverTimedOut {
				return tx.DiscoverTimedOut()
			}
			return st.discoverErr
		}(); errMsg != "" {
			serverErrorRow(c, "discover-err-row", p, tx, errMsg, func() {
				st.discoverErr = ""
				st.discoverTimedOut = false
				a.invalidateAllWindows()
			})
		}
	})
}

func (a *app) remoteHostsSettings(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, _ := settingsSurfacesFor(t)
	st := &a.remoteHostsUI

	hosts := a.remoteHostsSnapshot()
	a.hub.mu.RLock()
	diags := slices.Clone(a.hub.hostsDiags)
	a.hub.mu.RUnlock()

	renderMyDevicesActions := func() {
		services := c.Services()
		settingsButton(c, "remote-paste-pairing-hdr", p, tx.RemotePastePairing()).
			MinHeight(workspaceControlSize(c, 30)).
			Disabled(a.remoteHostStore() == nil).
			OnClick(func() {
				a.pairRemoteHostFromInput(services.ReadClipboard())
			})
		if !a.isDesktopPlatform() {
			settingsButton(c, "remote-scan-qr-hdr", p, tx.RemoteScanQR()).
				MinHeight(workspaceControlSize(c, 30)).
				Disabled(a.remoteHostStore() == nil).
				OnClick(a.openMobileQRScanner)
		}
		settingsPrimaryButton(c, "remote-add-host-btn", p, tx.RemoteAddHost()).
			MinHeight(workspaceControlSize(c, 30)).
			Disabled(a.remoteHostStore() == nil).
			OnClick(a.openAddRemoteHostModal)
	}
	if a.isDesktopPlatform() {
		settingsHeadingRow(c, p, tx.MyDevicesHeading(), func() {
			ui.Box(c).Grow(1)
			renderMyDevicesActions()
		})
	} else {
		settingsHeading(c, p, tx.MyDevicesHeading())
		if len(hosts) > 0 {
			ui.Row(c).FillWidth().Wrap().Gap(8).Margin(0, 0, 8, 0).Children(renderMyDevicesActions)
		}
	}

	settingsCard(c, card, func() {
		if len(hosts) == 0 {
			ui.Column(c).FillWidth().Padding(16, 4).Gap(10).AlignItems(ui.Start).Children(func() {
				ui.Text(c, tx.RemoteEmptyTitle()).FontSize(13).FontWeight(500).TextColor(p.Text)
				if a.isDesktopPlatform() {
					ui.Text(c, tx.RemoteEmptyDetail()).FontSize(12).TextColor(p.Muted)
				}
				services := c.Services()
				if !a.isDesktopPlatform() {
					btnH := a.touchControlSize(c, 40)
					ui.Column(c).FillWidth().Gap(8).Children(func() {
						settingsPrimaryButton(c, "remote-empty-scan", p, tx.RemoteScanQR()).
							FillWidth().MinHeight(btnH).
							Disabled(a.remoteHostStore() == nil).OnClick(a.openMobileQRScanner)
						ui.Row(c).FillWidth().Gap(8).Children(func() {
							settingsButton(c, "remote-empty-paste", p, tx.RemotePastePairing()).
								Grow(1).MinWidth(0).MinHeight(btnH).
								Disabled(a.remoteHostStore() == nil).OnClick(func() {
								a.pairRemoteHostFromInput(services.ReadClipboard())
							})
							settingsButton(c, "remote-empty-add", p, tx.RemoteAddHost()).
								Grow(1).MinWidth(0).MinHeight(btnH).
								Disabled(a.remoteHostStore() == nil).OnClick(a.openAddRemoteHostModal)
						})
					})
				} else {
					ui.Row(c).Wrap().Gap(8).Children(func() {
						settingsPrimaryButton(c, "remote-empty-add", p, tx.RemoteAddHost()).
							MinHeight(workspaceControlSize(c, 30)).
							Disabled(a.remoteHostStore() == nil).OnClick(a.openAddRemoteHostModal)
						settingsButton(c, "remote-empty-paste", p, tx.RemotePastePairing()).
							MinHeight(workspaceControlSize(c, 30)).
							Disabled(a.remoteHostStore() == nil).OnClick(func() {
							a.pairRemoteHostFromInput(services.ReadClipboard())
						})
						settingsButton(c, "remote-empty-import", p, tx.RemoteImportConfig()).
							Disabled(!a.server.connected).OnClick(a.openSSHConfigImportModal)
					})
				}
			})
		} else {
			for i, rec := range hosts {
				hostRec := rec
				if i > 0 {
					settingsRule(c, p)
				}
				conn, _ := a.remoteConnSnapshot(hostRec.ID)
				ui.Column(c.Key("remote-host-row-"+hostRec.ID)).FillWidth().Padding(10, 0).Gap(6).Children(func() {
					var hostRow ui.Element
					if a.isDesktopPlatform() {
						hostRow = ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center)
					} else {
						hostRow = ui.Column(c).FillWidth().Gap(10).AlignItems(ui.Start)
					}
					hostRow.Children(func() {
						dotColor := p.Danger
						pulsing := false
						statusLabel := tx.RemoteStatusOffline()
						switch {
						case hostRec.RegistryManaged && len(hostRec.Endpoints) == 0:
							dotColor = p.Warning
							statusLabel = tx.RemoteStatusNoRoute()
						case hostRec.Disabled:
							dotColor = p.Muted.Alpha(.55)
							statusLabel = tx.RemoteStatusDisabled()
						case conn.installing:
							dotColor = p.Warning
							pulsing = true
							statusLabel = tx.RemoteStatusInstalling()
						case conn.connecting:
							dotColor = p.Warning
							pulsing = true
							statusLabel = tx.SidebarConnecting()
						case conn.connected:
							dotColor = p.Success
							switch {
							case conn.pingErr != "":
								dotColor = p.Danger
								statusLabel = tx.RemotePingFailed()
							case conn.rttMs > 0:
								statusLabel = fmt.Sprintf("%d ms", conn.rttMs)
							default:
								statusLabel = ""
							}
						case conn.needsInstall:
							dotColor = p.Warning
							statusLabel = tx.RemoteStatusMissingServer()
						case hostRec.Source == "icloud" && strings.TrimSpace(hostRec.Token) == "":
							dotColor = p.Warning
							statusLabel = tx.RemoteStatusWaitingKeychain()
						case conn.lastErr != "":
							dotColor = p.Danger
						}
						if conn.pinging {
							pulsing = true
						}

						dotTip := tx.RemotePingLatency()
						dotClick := func() { a.pingRemoteHost(hostRec.ID) }
						switch {
						case hostRec.RegistryManaged && len(hostRec.Endpoints) == 0:
							dotTip = tx.RemoteStatusNoRoute()
							dotClick = nil
						case hostRec.Disabled:
							dotTip = tx.RemoteConnect()
							dotClick = func() { a.toggleRemoteHostDisabled(hostRec, false) }
						case conn.installing:
							dotTip = tx.RemoteStatusInstalling()
							dotClick = nil
						case !conn.connected:
							dotTip = tx.RemoteRetry()
							dotClick = func() { a.retryRemoteHostAsync(hostRec.ID) }
						}
						summary := ui.Column(c).MinWidth(0).Gap(2)
						if a.isDesktopPlatform() {
							summary.Grow(1)
						} else {
							summary.FillWidth()
						}
						summary.Children(func() {
							hostDisplay := displayHostLabel(hostRec.Label)
							ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Text(c, hostDisplay).FontSize(13).FontWeight(600).TextColor(p.Text).SingleLine()
								if a.isCurrentSettingsDevice(hostRec) {
									ui.Box(c).Height(18).Padding(0, 6).Radius(5).Background(p.Accent.Alpha(.16)).Center().Shrink(0).Children(func() {
										ui.Text(c, tx.RemoteHostCurrentNodeBadge()).FontSize(10.5).FontWeight(600).TextColor(p.Accent).SingleLine()
									})
								}
								srcLabel := hostSourceBadgeText(tx, hostRec)
								if srcLabel != "" {
									ui.Box(c).Height(18).Padding(0, 6).Radius(5).Background(trackColor).Border(1, t.Text.Alpha(.09)).Center().Children(func() {
										ui.Text(c, srcLabel).FontSize(10.5).FontWeight(500).TextColor(p.Muted).SingleLine()
									})
								}
								tk := a.hostTransportKind(hostRec, conn)
								if tk != "" && !strings.EqualFold(tk, hostRec.Source) {
									tkBadge := transportBadgeText(tx, tk)
									if tk == "p2p" && conn.connected && conn.irohPathKind == "relay" {
										tkBadge = tx.RemoteTransportP2PRelay()
									}
									if tk == "p2p" {
										btn := ui.ButtonBase(c.Key("remote-p2p-diag-"+hostRec.ID)).
											Height(18).Padding(0, 6).Radius(5).
											Background(trackColor).Border(1, t.Text.Alpha(.09)).Center().
											Label(tkBadge + " · " + tx.ServerP2PDiagnose()).
											Tooltip(tx.ServerP2PDiagTitle()).
											OnClick(a.openP2PDiagnostics)
										if btn.Hovered() {
											btn.Background(t.Text.Alpha(.10))
										}
										btn.Children(func() {
											ui.Text(c, tkBadge).FontSize(10.5).FontWeight(500).TextColor(p.Muted).SingleLine()
										})
									} else {
										ui.Box(c).Height(18).Padding(0, 6).Radius(5).Background(trackColor).Border(1, t.Text.Alpha(.09)).Center().Children(func() {
											ui.Text(c, tkBadge).FontSize(10.5).FontWeight(500).TextColor(p.Muted).SingleLine()
										})
									}
								}
							})

							epText := conn.activeEndpoint
							if epText == "" && len(hostRec.Endpoints) > 0 {
								epText = hostRec.Endpoints[0]
								if len(hostRec.Endpoints) > 1 {
									epText = fmt.Sprintf("%s (+%d)", epText, len(hostRec.Endpoints)-1)
								}
							}
							metaParts := make([]string, 0, 2)
							if statusLabel != "" {
								metaParts = append(metaParts, statusLabel)
							}
							if epText != "" {
								metaParts = append(metaParts, epText)
							}
							ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
								remoteStatusDot(c, "remote-status-dot-"+hostRec.ID, p, dotColor, 7,
									pulsing, a.agentMotionDisabled(c), displayHostLabel(hostRec.Label)+" · "+dotTip, dotTip, dotClick)
								ui.Text(c, strings.Join(metaParts, " · ")).
									FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…")
							})
						})

						// Action controls
						actions := ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0)
						if !a.isDesktopPlatform() {
							actions.FillWidth().Wrap()
						}
						actions.Children(func() {
							if conn.needsInstall || conn.installing {
								settingsPrimaryButton(c, "remote-install-"+hostRec.ID, p, tx.RemoteInstallServer()).
									Disabled(conn.installing).
									OnClick(func() { a.installRemoteServerOverSSH(hostRec.ID, nil) })
							}
							if conn.connected {
								settingsButton(c, "remote-configure-"+hostRec.ID, p, tx.SettingsRemoteConfigureAction()).
									Tooltip(tx.SettingsRemoteConfigureAction()).
									OnClick(func() {
										a.openDeviceSettingsForHost(hostRec.ID, "devices")
									})
								settingsIconButton(c, "remote-open-folder-"+hostRec.ID, p, tx.RemoteOpenFolder(), folderIcon).
									Tooltip(tx.RemoteOpenFolder()).
									OnClick(func() {
										a.openRemoteFolderPicker(hostRec.ID, func(sid, chosenPath string) {
											a.addRemoteProjectAndOpen(sid, chosenPath)
										})
									})
								settingsButton(c, "remote-desktop-"+hostRec.ID, p, tx.RemoteDesktopOpen()).
									Tooltip(tx.RemoteDesktopOpen()).
									OnClick(func() {
										a.openRemoteDesktopHost(hostRec)
									})
							}
							if hostRec.Disabled {
								settingsButton(c, "remote-enable-"+hostRec.ID, p, tx.RemoteConnect()).
									OnClick(func() { a.toggleRemoteHostDisabled(hostRec, false) })
							} else if conn.connected || conn.connecting {
								settingsButton(c, "remote-disconnect-"+hostRec.ID, p, tx.RemoteDisconnect()).
									OnClick(func() { a.toggleRemoteHostDisabled(hostRec, true) })
							} else {
								settingsButton(c, "remote-retry-"+hostRec.ID, p, tx.RemoteRetry()).
									OnClick(func() { a.retryRemoteHostAsync(hostRec.ID) })
							}
							if hostRec.RegistryManaged {
								settingsButton(c, "remote-methods-"+hostRec.ID, p, tx.RemoteConnectionMethods()).
									OnClick(func() { a.openCloudMethodEditor(hostRec) })
							} else {
								settingsButton(c, "remote-edit-"+hostRec.ID, p, tx.RemoteEdit()).
									OnClick(func() { a.openEditRemoteHostModal(hostRec) })
							}
							settingsDangerButton(c, "remote-remove-"+hostRec.ID, p, tx.RemoteRemove()).
								OnClick(func() {
									a.server.confirmTitle = tx.RemoteRemoveConfirmTitle(displayHostLabel(hostRec.Label))
									a.server.confirmDetail = tx.RemoteRemoveConfirmDetail()
									a.server.confirmLabel = tx.RemoteRemove()
									a.server.confirmAction = func() { a.removeRemoteHostAsync(hostRec) }
									a.server.confirmOpen = true
									a.invalidateAllWindows()
								})
						})
					})

					if len(hostRec.Endpoints) > 0 {
						expanded := st.routesExpanded != nil && st.routesExpanded[hostRec.ID]
						toggleLbl := tx.RemoteRoutesToggle(len(hostRec.Endpoints))
						routeBtn := ui.ButtonBase(c.Key("remote-routes-toggle-"+hostRec.ID)).
							Height(22).Padding(0, 6).Radius(5).
							Label(toggleLbl).Expanded(expanded).
							OnClick(func() {
								if st.routesExpanded == nil {
									st.routesExpanded = make(map[string]bool)
								}
								st.routesExpanded[hostRec.ID] = !st.routesExpanded[hostRec.ID]
								a.invalidateAllWindows()
							})
						if routeBtn.Hovered() {
							routeBtn.Background(p.Hover)
						}
						routeBtn.Children(func() {
							arrow := ">"
							if expanded {
								arrow = "v"
							}
							ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
								ui.Text(c, arrow).FontSize(10).Font(a.monoFontFamily()).TextColor(p.Muted)
								ui.Text(c, toggleLbl).FontSize(11).FontWeight(500).TextColor(p.Muted)
							})
						})

						if expanded {
							localNet := a.server.status.Network
							routeList := conn.routes
							if len(routeList) != len(hostRec.Endpoints) {
								routeList = buildInitialRouteStates(hostRec.Endpoints, localNet)
							}
							ui.Column(c.Key("remote-routes-list-"+hostRec.ID)).FillWidth().Padding(8, 10).Radius(8).
								Background(trackColor).Border(1, t.Text.Alpha(.08)).Gap(6).Children(func() {
								for rIdx, rState := range routeList {
									idxCopy := rIdx
									route := rState
									ui.Row(c.Key(fmt.Sprintf("remote-route-%s-%d", hostRec.ID, idxCopy))).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
										ui.Text(c, fmt.Sprintf("#%d", idxCopy+1)).FontSize(11).Font(a.monoFontFamily()).TextColor(p.Muted).Width(20).Shrink(0)
										routeBadge := transportBadgeText(tx, route.Transport)
										if route.Transport == "p2p" && route.Active && route.IrohPathKind == "relay" {
											routeBadge = tx.RemoteTransportP2PRelay()
										}
										ui.Box(c).Height(18).Padding(0, 5).Radius(4).Background(card).Border(1, t.Text.Alpha(.08)).Center().Shrink(0).Children(func() {
											ui.Text(c, routeBadge).FontSize(10).FontWeight(500).TextColor(p.Text).SingleLine()
										})
										ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
											ui.Text(c, route.Endpoint).FontSize(11.5).Font(a.monoFontFamily()).TextColor(p.Text).SingleLine().Ellipsis("…")
											switch {
											case route.LastErr != "":
												ui.Text(c, route.LastErr).FontSize(10.5).TextColor(p.Danger).SingleLine().Ellipsis("…").Selectable()
											case route.Active && route.RTTMs > 0:
												ui.Text(c, fmt.Sprintf("%s · %d ms", tx.RemoteRouteActive(), route.RTTMs)).FontSize(10.5).TextColor(p.Success).SingleLine()
											case route.Active:
												ui.Text(c, tx.RemoteRouteActive()).FontSize(10.5).TextColor(p.Success).SingleLine()
											case route.RTTMs > 0:
												ui.Text(c, fmt.Sprintf("%d ms", route.RTTMs)).FontSize(10.5).TextColor(p.Muted).SingleLine()
											}
										})
										if hostRec.Source != "declarative" && !hostRec.RegistryManaged && len(routeList) > 1 {
											settingsButton(c, fmt.Sprintf("remote-route-up-%s-%d", hostRec.ID, idxCopy), p, "↑").
												Tooltip(tx.RemoteRouteMoveUp()).Height(24).Padding(0, 6).
												Disabled(idxCopy == 0).
												OnClick(func() { a.moveHostEndpoint(hostRec, idxCopy, -1) })
											settingsButton(c, fmt.Sprintf("remote-route-down-%s-%d", hostRec.ID, idxCopy), p, "↓").
												Tooltip(tx.RemoteRouteMoveDown()).Height(24).Padding(0, 6).
												Disabled(idxCopy == len(routeList)-1).
												OnClick(func() { a.moveHostEndpoint(hostRec, idxCopy, +1) })
										}
										testLbl := tx.RemoteRouteTest()
										if route.Probing {
											testLbl = tx.RemoteRouteTesting()
										}
										settingsButton(c, fmt.Sprintf("remote-route-test-%s-%d", hostRec.ID, idxCopy), p, testLbl).
											Height(24).Padding(0, 8).
											Disabled(route.Probing).
											OnClick(func() { a.pingSingleEndpointAsync(hostRec.ID, idxCopy) })
									})
								}
							})
						}
					}

					if conn.lastErr != "" && !hostRec.Disabled {
						serverErrorRow(c, "remote-host-err-"+hostRec.ID, p, tx, conn.lastErr, func() {
							a.hub.mu.Lock()
							if cur := a.hub.conns[hostRec.ID]; cur != nil {
								cur.lastErr = ""
							}
							a.hub.mu.Unlock()
							a.invalidateAllWindows()
						})
					}
				})
			}
		}

		for idx, diag := range diags {
			serverErrorRow(c, fmt.Sprintf("remote-toml-diag-%d", idx), p, tx, diag, nil)
		}
		if st.pageErr != "" {
			serverErrorRow(c, "remote-page-err", p, tx, st.pageErr, func() {
				st.pageErr = ""
				a.invalidateAllWindows()
			})
		}
	})
}

func (a *app) remoteHostEditorDialog(c *ui.Context, p uiPalette) {
	st := &a.remoteHostsUI
	if !st.editorOpen {
		return
	}
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, popupColor := settingsSurfacesFor(t)

	closeEditor := func() {
		st.editorOpen = false
		st.editorErr = ""
		a.invalidateAllWindows()
	}

	ui.DialogBase(c.Key("remote-host-editor"), &st.editorOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.13)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .18
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, bodyMaxH := a.configureAdaptiveDialog(c, backdrop, panel, 490)
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(12).Clip()
		a.styleAdaptiveDialogPanel(c, panel, sheet, t.Text.Alpha(borderAlpha), 12, 18, 18, 18)
		if a.bindAdaptiveSheetGesture(c, "remote-host-editor", sheet, &st.editorOpen, closeEditor, backdrop, panel, scrimAlpha, t.Text.Alpha(borderAlpha)) {
			return
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, closeEditor)

			title := tx.RemoteAddHostTitle()
			if st.editingID != "" {
				title = tx.RemoteEditHostTitle()
			}
			ui.Text(c, title).FontSize(14.5).FontWeight(600).TextColor(p.Text).Shrink(0)
			if !a.isDesktopPlatform() && st.editingID == "" {
				services := c.Services()
				ui.Row(c).FillWidth().Gap(8).Shrink(0).Children(func() {
					settingsButton(c, "remote-editor-scan-qr", p, tx.RemoteScanQR()).
						Grow(1).MinWidth(0).MinHeight(a.touchControlSize(c, 38)).OnClick(func() {
						st.editorOpen = false
						a.openMobileQRScanner()
					})
					settingsButton(c, "remote-editor-paste-pair", p, tx.RemotePastePairing()).
						Grow(1).MinWidth(0).MinHeight(a.touchControlSize(c, 38)).OnClick(func() {
						a.pairRemoteHostFromInput(services.ReadClipboard())
					})
				})
			}

			formMaxH := bodyMaxH
			if !a.isDesktopPlatform() && st.editingID == "" {
				formMaxH = max(float32(100), bodyMaxH-56)
			}
			ui.Scroll(c.Key("remote-editor-form-scroll")).FillWidth().Grow(1).MinHeight(0).MaxHeight(formMaxH).Children(func() {
				ui.Column(c).FillWidth().Gap(12).Children(func() {
					// Label
					ui.Column(c).FillWidth().Gap(5).Children(func() {
						ui.Text(c, tx.RemoteFieldLabel()).FontSize(12).FontWeight(500).TextColor(p.Text)
						settingsTextField(c, "remote-editor-label", &st.draftLabel, tx.RemoteFieldLabel(), "gpu-box", 0).
							FillWidth().AutoFocus()
					})

					// Priority-ordered Endpoints (Ladder Dialer)
					ui.Column(c).FillWidth().Gap(6).Children(func() {
						ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
							ui.Column(c).Grow(1).Gap(2).Children(func() {
								ui.Text(c, tx.RemoteFieldEndpoints()).FontSize(12).FontWeight(500).TextColor(p.Text)
								hint := tx.RemoteFieldEndpointsHint()
								if !a.isDesktopPlatform() {
									hint = tx.RemoteMobileEndpointsHint()
								}
								ui.Text(c, hint).FontSize(11).TextColor(p.Muted)
							})
							settingsButton(c, "remote-editor-add-ep", p, tx.RemoteAddEndpoint()).
								MinHeight(a.touchControlSize(c, 24)).Disabled(len(st.draftEndpoints) >= 8).
								OnClick(func() {
									st.draftEndpoints = append(st.draftEndpoints, "")
								})
						})

						endpointExample := "https://host.ts.net"
						if a.isDesktopPlatform() {
							endpointExample = "ssh://user@host or https://host.ts.net"
						}
						hasInsecure := false
						epBtnSize := a.touchControlSize(c, 24)
						for idx := range st.draftEndpoints {
							epIdx := idx
							if isInsecureRemoteEndpoint(st.draftEndpoints[epIdx]) {
								hasInsecure = true
							}
							ui.Row(c.Key(fmt.Sprintf("remote-ep-row-%d", epIdx))).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Text(c, fmt.Sprintf("%d.", epIdx+1)).Width(18).FontSize(11.5).TextColor(p.Muted).Shrink(0)
								settingsTextField(c, fmt.Sprintf("remote-ep-input-%d", epIdx), &st.draftEndpoints[epIdx],
									tx.RemoteFieldEndpoints(), endpointExample, 0).
									Grow(1).MinWidth(0).Font(a.monoFontFamily())

								if epIdx > 0 {
									upBtn := ui.ButtonBase(c.Key(fmt.Sprintf("remote-ep-up-%d", epIdx))).Size(epBtnSize, epBtnSize).Radius(6).Center().
										Label(tx.RemoteMoveUp()).Tooltip(tx.RemoteMoveUp())
									if upBtn.Hovered() {
										upBtn.Background(p.Hover)
									}
									upBtn.Children(func() { ui.Text(c, "↑").FontSize(12).TextColor(p.Muted) })
									upBtn.OnClick(func() {
										st.draftEndpoints[epIdx-1], st.draftEndpoints[epIdx] = st.draftEndpoints[epIdx], st.draftEndpoints[epIdx-1]
									})
								}
								if len(st.draftEndpoints) > 1 {
									delBtn := ui.ButtonBase(c.Key(fmt.Sprintf("remote-ep-del-%d", epIdx))).Size(epBtnSize, epBtnSize).Radius(6).Center().
										Label(tx.RemoteRemove())
									if delBtn.Hovered() {
										delBtn.Background(p.Hover)
									}
									delBtn.Children(func() { closeIcon.standardView(c, p.Muted) })
									delBtn.OnClick(func() {
										st.draftEndpoints = append(st.draftEndpoints[:epIdx], st.draftEndpoints[epIdx+1:]...)
									})
								}
							})
						}

						if hasInsecure {
							ui.Row(c.Key("remote-ep-insecure-warn")).FillWidth().Padding(8, 10).Radius(8).Gap(8).
								Background(p.Warning.Alpha(.12)).Border(1, p.Warning.Alpha(.34)).AlignItems(ui.Center).Children(func() {
								statusErrorIcon.standardView(c, p.Warning)
								warning := tx.RemoteInsecureEndpointWarning()
								if !a.isDesktopPlatform() {
									warning = tx.RemoteMobileInsecureEndpointWarning()
								}
								ui.Text(c, warning).FontSize(11.5).TextColor(p.Text).Grow(1).MinWidth(0).Selectable()
							})
						}
					})

					if a.isDesktopPlatform() {
						// SSH Agent Picker
						ui.Column(c).FillWidth().Gap(6).Children(func() {
							ui.Text(c, tx.RemoteFieldSSHAgent()).FontSize(12).FontWeight(500).TextColor(p.Text)
							opts := []selectOption{
								{Value: "", Label: tx.RemoteSSHAgentDefault()},
							}
							for _, ag := range st.agents {
								if !ag.Available && ag.SocketPath != st.draftAgentChoice {
									continue
								}
								lbl := ag.Label
								if ag.KeyCount > 0 {
									lbl = fmt.Sprintf("%s (%d)", ag.Label, ag.KeyCount)
								}
								opts = append(opts, selectOption{Value: ag.SocketPath, Label: lbl})
							}
							opts = append(opts, selectOption{Value: sshAgentCustomOption, Label: tx.RemoteSSHAgentCustom()})
							settingsSelect(c.Key("remote-editor-agent"), &st.draftAgentChoice, opts).FillWidth()

							if st.draftAgentChoice == sshAgentCustomOption {
								settingsTextField(c, "remote-editor-custom-sock", &st.draftCustomSock, tx.RemoteSSHAgentCustom(), "~/.1password/agent.sock", 0).
									FillWidth().Font(a.monoFontFamily())
							}
						})
					}

					// Bearer Token (optional)
					ui.Column(c).FillWidth().Gap(5).Children(func() {
						ui.Text(c, tx.RemoteFieldToken()).FontSize(12).FontWeight(500).TextColor(p.Text)
						settingsTextField(c, "remote-editor-token", &st.draftToken, tx.RemoteFieldToken(), tx.RemoteFieldTokenPlaceholder(), 0).
							FillWidth().Password()
					})

					if st.editorErr != "" {
						serverErrorRow(c, "remote-editor-error", p, tx, st.editorErr, func() {
							st.editorErr = ""
							a.invalidateAllWindows()
						})
					}
				})
			})

			_ = trackColor
			btnH := a.touchControlSize(c, 30)
			footerRow := ui.Row(c).FillWidth().Gap(8).Shrink(0)
			if !sheet {
				footerRow.Justify(ui.End)
			}
			footerRow.Children(func() {
				cancelBtn := settingsButton(c, "remote-editor-cancel", p, tx.ServerCancel()).MinHeight(btnH).OnClick(closeEditor)
				saveBtn := settingsPrimaryButton(c, "remote-editor-save", p, tx.RemoteSaveHost()).
					MinHeight(btnH).Disabled(st.editorSaving || strings.TrimSpace(st.draftLabel) == "").
					OnClick(a.saveRemoteHostDraft)
				if sheet {
					cancelBtn.Grow(1).MinWidth(0)
					saveBtn.Grow(1).MinWidth(0)
				}
			})
		})
	})
}

func (a *app) remoteSSHImportDialog(c *ui.Context, p uiPalette) {
	st := &a.remoteHostsUI
	if !st.importOpen {
		return
	}
	tx := a.tx(c)
	t := c.Theme()
	_, _, cardColor, _, selectedColor, trackColor, _, popupColor := settingsSurfacesFor(t)

	existingEndpoints := make(map[string]bool)
	for _, h := range a.remoteHostsSnapshot() {
		for _, ep := range h.Endpoints {
			existingEndpoints[strings.TrimSpace(ep)] = true
		}
	}

	closeImport := func() {
		st.importOpen = false
		st.importErr = ""
		a.invalidateAllWindows()
	}

	ui.DialogBase(c.Key("remote-ssh-import-dialog"), &st.importOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.13)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .18
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, bodyMaxH := a.configureAdaptiveDialog(c, backdrop, panel, 520)
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(12).Clip()
		a.styleAdaptiveDialogPanel(c, panel, sheet, t.Text.Alpha(borderAlpha), 12, 18, 18, 18)
		if a.bindAdaptiveSheetGesture(c, "remote-ssh-import-dialog", sheet, &st.importOpen, closeImport, backdrop, panel, scrimAlpha, t.Text.Alpha(borderAlpha)) {
			return
		}
		listH := min(float32(250), max(float32(140), bodyMaxH-70))
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, closeImport)

			ui.Column(c).Gap(4).Shrink(0).Children(func() {
				ui.Text(c, tx.RemoteSSHImportTitle()).FontSize(14.5).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.RemoteSSHImportDetail()).FontSize(12).TextColor(p.Muted)
			})

			ui.Row(c).FillWidth().Height(a.touchControlSize(c, 28)).Padding(0, 9).Gap(6).AlignItems(ui.Center).Radius(7).Shrink(0).
				Background(cardColor).Border(1, t.Text.Alpha(.10)).Children(func() {
				searchIcon.standardView(c, p.Muted)
				ui.TextInput(c.Key("remote-ssh-import-filter"), &st.importFilter).
					Label(tx.SettingsSearchPlaceholder()).Placeholder(tx.SettingsSearchPlaceholder()).
					Grow(1).MinWidth(0).Background(ui.Color{}).Border(0, ui.Color{}).Padding(0).FontSize(12.5)
			})

			filterLower := strings.ToLower(strings.TrimSpace(st.importFilter))
			ui.Box(c).FillWidth().Height(listH).Shrink(1).Radius(8).Background(cardColor).Border(1, t.Text.Alpha(.09)).Clip().Children(func() {
				if st.importLoading {
					ui.Box(c).Fill().Center().Children(func() {
						ui.Text(c, tx.RemotePickerLoading()).FontSize(12.5).TextColor(p.Muted)
					})
					return
				}
				var visible []sshconfig.DiscoveredHost
				for _, h := range st.discoveredSSH {
					if filterLower != "" &&
						!strings.Contains(strings.ToLower(h.Alias), filterLower) &&
						!strings.Contains(strings.ToLower(h.HostName), filterLower) {
						continue
					}
					visible = append(visible, h)
				}
				if len(visible) == 0 {
					ui.Box(c).Fill().Center().Children(func() {
						ui.Text(c, tx.RemoteSSHImportEmpty()).FontSize(12.5).TextColor(p.Muted)
					})
					return
				}
				ui.Scroll(c.Key("remote-ssh-import-scroll")).Fill().TrackScroll(&st.importScroll).Children(func() {
					ui.Column(c).FillWidth().Padding(4).Gap(2).Children(func() {
						for _, item := range visible {
							h := item
							alreadyAdded := existingEndpoints[h.Endpoint]
							checked := st.importSelected[h.Alias]
							row := ui.ButtonBase(c.Key("ssh-import-item-"+h.Alias)).FillWidth().MinHeight(36).
								Padding(6, 10).Radius(6).Gap(10).AlignItems(ui.Center).Justify(ui.Start).
								Label(h.Alias).Disabled(alreadyAdded)
							if checked {
								row.Background(selectedColor)
							} else if row.Hovered() && !alreadyAdded {
								row.Background(p.Hover)
							}
							row.Children(func() {
								box := ui.Box(c).Size(16, 16).Radius(4).Shrink(0).Center().Border(1, t.Text.Alpha(.22))
								if checked || alreadyAdded {
									box.Background(p.Accent).Border(1, p.Accent)
									box.Children(func() { checkIcon.standardView(c, p.AccentOnSolid) })
								}
								ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
									ui.Text(c, h.Alias).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine()
									target := h.HostName
									if h.User != "" && target != "" {
										target = h.User + "@" + target
									}
									if h.Port > 0 && h.Port != 22 {
										target = fmt.Sprintf("%s:%d", target, h.Port)
									}
									if h.ProxyJump != "" {
										target += " · via " + h.ProxyJump
									}
									if target != "" {
										ui.Text(c, target).FontSize(11).Font(a.monoFontFamily()).TextColor(p.Muted).SingleLine().Ellipsis("…")
									}
								})
								if alreadyAdded {
									ui.Box(c).Height(20).Padding(0, 7).Radius(5).Background(trackColor).Center().Children(func() {
										ui.Text(c, tx.RemoteAlreadyAdded()).FontSize(10.5).TextColor(p.Muted)
									})
								}
							})
							row.OnClick(func() {
								if !alreadyAdded {
									st.importSelected[h.Alias] = !st.importSelected[h.Alias]
								}
							})
						}
					})
				})
			})

			if st.importErr != "" {
				serverErrorRow(c, "remote-ssh-import-err", p, tx, st.importErr, func() {
					st.importErr = ""
					a.invalidateAllWindows()
				})
			}

			selectedCount := 0
			for _, v := range st.importSelected {
				if v {
					selectedCount++
				}
			}
			btnH := a.touchControlSize(c, 30)
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Shrink(0).Children(func() {
				settingsButton(c, "remote-ssh-import-cancel", p, tx.ServerCancel()).MinHeight(btnH).OnClick(closeImport)
				settingsPrimaryButton(c, "remote-ssh-import-confirm", p, tx.RemoteImportSelected(selectedCount)).
					MinHeight(btnH).Disabled(selectedCount == 0 || st.importSaving).
					OnClick(a.importSelectedSSHHosts)
			})
		})
	})
}

func (a *app) openRemoteProjectPicker(serverID, bindBlockID string) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		a.agentOpenProjectPicker(bindBlockID)
		return
	}
	a.openRemoteFolderPicker(sid, func(chosenSID, chosenPath string) {
		a.addRemoteProjectForBlock(chosenSID, chosenPath, bindBlockID)
	})
}

func (a *app) addRemoteProjectAndOpen(serverID, remotePath string) {
	a.addRemoteProjectForBlock(serverID, remotePath, "")
}

func (a *app) addRemoteProjectForBlock(serverID, remotePath, bindBlockID string) {
	sid := normalizeServerID(serverID)
	cleanPath := strings.TrimSpace(remotePath)
	if cleanPath == "" {
		return
	}
	client := a.serverClientFor(sid)
	if client == nil {
		return
	}
	baseName := remotePathBase(cleanPath)
	if baseName == "" || baseName == "." || baseName == "/" {
		baseName = cleanPath
	}
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		raw, err := client.CallRaw(ctx, "agent.project.add", map[string]any{
			"name":      baseName,
			"root_path": cleanPath,
		})
		apply := func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err != nil {
				a.remoteHostsUI.pageErr = err.Error()
				a.queueErrorToast(err)
				a.invalidateAllWindows()
				return
			}
			qualified := qualifyAgentRawPayload(sid, raw)
			a.onRemoteProjectAddedForBlock(sid, qualified, bindBlockID)
		}
		if a.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}
