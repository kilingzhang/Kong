package devices

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/sshconfig"
	"kong/internal/ui/kit"
	"kong/locales"
)

const sshAgentCustomOption = "__custom__"
const cloudSyncTimeout = 25 * time.Second

func (d *Controller) ensureRemoteSSHProbeLoaded(force bool) {
	targetSID := d.host.EffectiveSettingsTarget()
	if !d.host.TargetSupportsSSHOutbound(targetSID) || !d.host.HasControlBackendFor(targetSID) {
		return
	}
	st := &d.RemoteHosts
	if st.ProbeLoading || (st.ProbeLoaded && st.ProbeServerID == targetSID && !force) {
		return
	}
	st.ProbeLoading = true
	var extraSock []string
	if strings.TrimSpace(st.DraftCustomSock) != "" {
		extraSock = append(extraSock, strings.TrimSpace(st.DraftCustomSock))
	}
	gen := d.host.ServerGenFor(targetSID)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		var caps sshconfig.ClientCapabilities
		_, _ = d.host.CallServerNode(ctx, targetSID, "ssh.config.capabilities", kongrpc.SSHConfigCapabilitiesInput{}, &caps)
		var agOut kongrpc.SSHAgentsListOutput
		_, _ = d.host.CallServerNode(ctx, targetSID, "ssh.agents.list", kongrpc.SSHAgentsListInput{CustomPaths: extraSock}, &agOut)
		apply := func() {
			if d.host.ServerGenFor(targetSID) != gen {
				st.ProbeLoading = false
				return
			}
			st.ProbeLoading = false
			st.ProbeLoaded = true
			st.ProbeServerID = targetSID
			st.SSHCaps = caps
			st.Agents = agOut.Agents
			d.host.InvalidateAllWindows()
		}
		if d.host.RuntimeReady() {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

// OpenAddRemoteHostModal initializes and opens the host addition dialog.
func (d *Controller) OpenAddRemoteHostModal() {
	st := &d.RemoteHosts
	st.EditorOpen = true
	st.EditingID = ""
	st.DraftLabel = ""
	if d.host.TargetSupportsSSHOutbound(d.host.EffectiveSettingsTarget()) {
		st.DraftEndpoints = []string{"ssh://", "https://"}
	} else {
		st.DraftEndpoints = []string{"https://"}
	}
	st.DraftToken = ""
	st.DraftAgentChoice = ""
	st.DraftCustomSock = ""
	st.DraftDisabled = false
	st.AppleShare = RemoteHostAppleShareDraft{Mode: kongproto.RemoteDesktopModeAuto}
	st.EditorSaving = false
	st.EditorErr = ""
	d.ensureRemoteSSHProbeLoaded(true)
	d.host.InvalidateAllWindows()
}

// PairRemoteHostFromInput parses a pairing URL or code and pairs the target host.
func (d *Controller) PairRemoteHostFromInput(raw string) {
	bundle, err := kongrpc.ParsePairingCode(raw)
	if err != nil {
		st := &d.RemoteHosts
		msg := d.host.Msg().RemoteClipboardNoPairing()
		if st.EditorOpen {
			st.EditorErr = msg
			d.host.InvalidateAllWindows()
		} else {
			d.host.ActionBlockedToast(d.host.Msg().RemotePastePairing(), msg)
		}
		return
	}
	if !d.host.IsDesktopPlatform() {
		// A code scanned by the phone pairs the phone, not its current gateway.
		if store := d.host.BootstrapStore(); store != nil {
			d.pairMobileGateway(store, bundle)
		} else {
			d.host.SetPendingOpenURL(raw)
		}
		return
	}
	store := d.host.RemoteHostStore()
	if store == nil {
		d.host.SetPendingOpenURL(raw)
		return
	}
	clientLabel := d.host.RemoteClientLabelLookup()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		proof, err := gateway.PairingDeviceProof(kongproto.PairingProofExchange, bundle.Token)
		var out kongproto.HostsPutOutput
		if err == nil {
			out, err = store.PairHost(ctx, kongproto.HostsPairInput{Code: raw, Label: clientLabel(ctx), Device: proof})
		}
		d.host.RunHubUIUpdate(func() {
			if err != nil {
				d.host.ActionBlockedToast(d.host.Msg().RemotePastePairing(), err.Error())
				return
			}
			d.host.ApplyHostsListOutput(kongproto.HostsListOutput{Hosts: out.Hosts, Hash: out.Hash})
		})
	}()
}

func (d *Controller) pairMobileGateway(store *gateway.BootstrapGatewayStore, bundle kongproto.PairingBundle) {
	clientLabel := d.host.RemoteClientLabelLookup()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		proof, err := gateway.PairingDeviceProof(kongproto.PairingProofExchange, bundle.Token)
		var gwID string
		if err == nil {
			var rec kongproto.HostRecord
			rec, err = kongrpc.ExchangePairingBundle(ctx, bundle, clientLabel(ctx), proof)
			if err == nil {
				gwID, err = saveMobilePairedGateway(store, rec)
			}
		}
		d.host.RunHubUIUpdate(func() {
			if err != nil {
				d.host.ActionBlockedToast(d.host.Msg().RemotePastePairing(), err.Error())
				return
			}
			d.host.SwitchIngressGatewayAsync(gwID)
		})
	}()
}

func saveMobilePairedGateway(store *gateway.BootstrapGatewayStore, rec kongproto.HostRecord) (string, error) {
	gwID := kit.FirstNonEmptyString(rec.ID, rec.HostID)
	return gwID, store.Put(gateway.BootstrapGateway{
		ID: gwID, HostID: rec.HostID, Label: kit.HostRecordDisplayLabel(rec), Endpoints: rec.Endpoints,
		TLSFingerprint: rec.TLSFingerprint, IrohRelayURL: rec.IrohRelayURL,
		IrohDirectAddrs: rec.IrohDirectAddrs, Card: rec.Card, Source: "paired", Preferred: true,
		Token: rec.Token, RelayURL: rec.RelayURL,
	})
}

// OpenEditRemoteHostModal populates and opens the host editor dialog for rec.
func (d *Controller) OpenEditRemoteHostModal(rec kongproto.HostRecord) {
	st := &d.RemoteHosts
	st.EditorOpen = true
	st.EditingID = rec.ID
	st.DraftLabel = kit.HostRecordDisplayLabel(rec)
	if len(rec.Endpoints) > 0 {
		st.DraftEndpoints = slices.Clone(rec.Endpoints)
	} else {
		st.DraftEndpoints = []string{""}
	}
	st.DraftToken = rec.Token
	st.DraftDisabled = rec.Disabled
	st.AppleShare = RemoteHostAppleShareDraft{
		Mode: kongproto.NormalizeRemoteDesktopMode(rec.RemoteDesktopMode),
		Addr: rec.AppleShareAddr,
		User: rec.AppleShareUser,
	}
	st.EditorSaving = false
	st.EditorErr = ""

	agentSock := strings.TrimSpace(rec.SSHAgent)
	if agentSock == "" {
		st.DraftAgentChoice = ""
		st.DraftCustomSock = ""
	} else {
		matched := false
		for _, ag := range st.Agents {
			if ag.SocketPath == agentSock {
				matched = true
				break
			}
		}
		if matched {
			st.DraftAgentChoice = agentSock
			st.DraftCustomSock = ""
		} else {
			st.DraftAgentChoice = sshAgentCustomOption
			st.DraftCustomSock = agentSock
		}
	}
	d.ensureRemoteSSHProbeLoaded(true)
	d.host.InvalidateAllWindows()
}

// SaveRemoteHostDraft validates and persists the host editor draft.
func (d *Controller) SaveRemoteHostDraft() {
	st := &d.RemoteHosts
	if st.EditorSaving {
		return
	}
	store := d.host.RemoteHostStore()
	if store == nil && d.host.IsDesktopPlatform() {
		st.EditorErr = d.host.Msg().SidebarNotConnected()
		d.host.InvalidateAllWindows()
		return
	}
	var endpoints []string
	for _, ep := range st.DraftEndpoints {
		if trimmed := strings.TrimSpace(ep); trimmed != "" {
			endpoints = append(endpoints, trimmed)
		}
	}
	sshAgentVal := strings.TrimSpace(st.DraftAgentChoice)
	if sshAgentVal == sshAgentCustomOption {
		sshAgentVal = strings.TrimSpace(st.DraftCustomSock)
	}
	rec := kongproto.HostRecord{
		ID:                st.EditingID,
		Label:             strings.TrimSpace(st.DraftLabel),
		Endpoints:         endpoints,
		SSHAgent:          sshAgentVal,
		Token:             strings.TrimSpace(st.DraftToken),
		Disabled:          st.DraftDisabled,
		RemoteDesktopMode: kongproto.NormalizeRemoteDesktopMode(st.AppleShare.Mode),
		AppleShareAddr:    strings.TrimSpace(st.AppleShare.Addr),
		AppleShareUser:    strings.TrimSpace(st.AppleShare.User),
	}
	if store == nil {
		if len(rec.Endpoints) == 0 && (rec.AppleShareAddr == "" || (rec.RemoteDesktopMode != kongproto.RemoteDesktopModeAppleShare && rec.RemoteDesktopMode != kongproto.RemoteDesktopModeAuto)) {
			st.EditorErr = d.host.Msg().RemoteMobileInvalidEndpoint()
			d.host.InvalidateAllWindows()
			return
		}
		gwID := strings.TrimSpace(rec.ID)
		if gwID == "" {
			if len(rec.Endpoints) > 0 {
				gwID = "manual:" + strings.TrimSpace(rec.Endpoints[0])
			} else {
				gwID = "manual:appleshare:" + rec.AppleShareAddr
			}
		}
		gwLabel := kit.HostRecordDisplayLabel(rec)
		bStore := d.host.BootstrapStore()
		if bStore == nil {
			st.EditorErr = d.host.Msg().SidebarNotConnected()
			d.host.InvalidateAllWindows()
			return
		}
		_ = bStore.Put(gateway.BootstrapGateway{
			ID:                gwID,
			Label:             gwLabel,
			Endpoints:         append([]string(nil), rec.Endpoints...),
			Token:             rec.Token,
			Source:            "manual",
			RemoteDesktopMode: rec.RemoteDesktopMode,
			AppleShareAddr:    rec.AppleShareAddr,
			AppleShareUser:    rec.AppleShareUser,
		})
		_ = bStore.SetSelectedGatewayID(gwID)
		st.EditorOpen = false
		st.EditorErr = ""
		d.host.SwitchIngressGatewayAsync(gwID)
		d.host.InvalidateAllWindows()
		return
	}
	st.EditorSaving = true
	st.EditorErr = ""
	gen := d.host.LocalServerSnapshot().Gen
	d.host.InvalidateAllWindows()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		out, err := store.PutHost(ctx, rec)
		apply := func() {
			if d.host.LocalServerSnapshot().Gen != gen {
				st.EditorSaving = false
				return
			}
			st.EditorSaving = false
			if err != nil {
				switch {
				case errors.Is(err, kongproto.ErrInvalidRemoteEndpoint):
					st.EditorErr = d.host.Msg().RemoteMobileInvalidEndpoint()
				case errors.Is(err, kongrpc.ErrPairingRejected):
					st.EditorErr = d.host.Msg().RemoteMobilePairingRejected()
				default:
					st.EditorErr = err.Error()
				}
				d.host.InvalidateAllWindows()
				return
			}
			st.EditorOpen = false
			d.host.ApplyHostsListOutput(kongproto.HostsListOutput{
				Hosts: out.Hosts,
				Hash:  out.Hash,
			})
			d.host.InvalidateAllWindows()
		}
		if d.host.RuntimeReady() {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

// OpenSSHConfigImportModal opens and populates the ~/.ssh/config import dialog.
func (d *Controller) OpenSSHConfigImportModal() {
	targetSID := d.host.EffectiveSettingsTarget()
	if !d.host.TargetSupportsSSHOutbound(targetSID) {
		return
	}
	st := &d.RemoteHosts
	st.SSHImport.ImportOpen = true
	st.SSHImport.ImportLoading = true
	st.SSHImport.ImportSaving = false
	st.SSHImport.ImportFilter = ""
	st.SSHImport.DiscoveredSSH = nil
	st.SSHImport.ImportSelected = make(map[string]bool)
	st.SSHImport.ImportErr = ""
	d.host.InvalidateAllWindows()

	if !d.host.HasControlBackendFor(targetSID) {
		st.SSHImport.ImportLoading = false
		st.SSHImport.ImportErr = d.host.Msg().SidebarNotConnected()
		d.host.InvalidateAllWindows()
		return
	}
	gen := d.host.ServerGenFor(targetSID)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		var out kongrpc.SSHConfigHostsOutput
		_, err := d.host.CallServerNode(ctx, targetSID, "ssh.config.hosts", kongrpc.SSHConfigHostsInput{}, &out)
		apply := func() {
			if d.host.ServerGenFor(targetSID) != gen || !st.SSHImport.ImportOpen {
				return
			}
			st.SSHImport.ImportLoading = false
			if err != nil {
				st.SSHImport.ImportErr = err.Error()
				d.host.InvalidateAllWindows()
				return
			}
			st.SSHImport.DiscoveredSSH = out.Hosts
			d.host.InvalidateAllWindows()
		}
		if d.host.RuntimeReady() {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

// ImportSelectedSSHHosts saves the selected SSH config entries into the host list.
func (d *Controller) ImportSelectedSSHHosts() {
	st := &d.RemoteHosts
	if st.SSHImport.ImportSaving {
		return
	}
	targetSID := d.host.EffectiveSettingsTarget()
	if !d.host.HasControlBackendFor(targetSID) {
		st.SSHImport.ImportErr = d.host.Msg().SidebarNotConnected()
		d.host.InvalidateAllWindows()
		return
	}
	var chosen []sshconfig.DiscoveredHost
	for _, h := range st.SSHImport.DiscoveredSSH {
		if st.SSHImport.ImportSelected[h.Alias] {
			chosen = append(chosen, h)
		}
	}
	if len(chosen) == 0 {
		return
	}
	st.SSHImport.ImportSaving = true
	st.SSHImport.ImportErr = ""
	gen := d.host.ServerGenFor(targetSID)
	d.host.InvalidateAllWindows()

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
			if _, err := d.host.CallServerNode(ctx, targetSID, "hosts.put", kongproto.HostsPutInput{Host: rec}, &out); err != nil {
				firstErr = err
				break
			}
			lastOut = out
		}
		apply := func() {
			if d.host.ServerGenFor(targetSID) != gen {
				st.SSHImport.ImportSaving = false
				return
			}
			st.SSHImport.ImportSaving = false
			if firstErr != nil {
				st.SSHImport.ImportErr = firstErr.Error()
				d.host.InvalidateAllWindows()
				return
			}
			st.SSHImport.ImportOpen = false
			if targetSID == localServerID && (len(lastOut.Hosts) > 0 || lastOut.Hash != "") {
				d.host.ApplyHostsListOutput(kongproto.HostsListOutput{
					Hosts: lastOut.Hosts,
					Hash:  lastOut.Hash,
				})
			} else {
				d.host.SyncRemoteHostsFromLocalServer()
			}
			d.host.InvalidateAllWindows()
		}
		if d.host.RuntimeReady() {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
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

// SetDiscoverError translates discovery scan failures into UI state.
func (d *Controller) SetDiscoverError(err error) {
	st := &d.RemoteHosts
	if err == nil {
		st.Disc.DiscoverTimedOut = false
		st.Disc.DiscoverErr = ""
		return
	}
	if errors.Is(err, context.DeadlineExceeded) {
		st.Disc.DiscoverTimedOut = true
		st.Disc.DiscoverErr = ""
		return
	}
	st.Disc.DiscoverTimedOut = false
	st.Disc.DiscoverErr = d.host.FormatAppError(err)
}

// DiscoverRemoteHostsAsync kicks off LAN/tailnet/iCloud host discovery using the current store.
func (d *Controller) DiscoverRemoteHostsAsync() {
	d.DiscoverRemoteHostsWithStore(d.host.RemoteHostStore())
}

// DiscoverRemoteHostsWithStore runs LAN/tailnet/iCloud discovery against store.
func (d *Controller) DiscoverRemoteHostsWithStore(store RemoteHostStore) {
	if store == nil {
		return
	}
	st := &d.RemoteHosts
	if st.Disc.DiscoverLoading {
		return
	}
	st.Disc.DiscoverGen++
	gen := st.Disc.DiscoverGen
	st.Disc.DiscoverLoading = true
	st.Disc.DiscoverErr = ""
	st.Disc.DiscoverTimedOut = false
	d.host.SyncLocalServerCloudMeshAsync()
	d.host.InvalidateAllWindows()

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
			d.host.FetchICloudPeerHosts(cloudCtx)
			cloudCh <- struct{}{}
		}()

		applyMerged := func(finishLoading bool) {
			if st.Disc.DiscoverGen != gen {
				return
			}
			selfHostID := strings.TrimSpace(d.host.LocalServerSnapshot().Status.HostID)
			hosts := kongproto.MergeDiscoveredHosts(
				selfHostID,
				d.host.RemoteHostsSnapshot(),
				st.Disc.LocalDiscovered,
				d.host.CloudRegistryDiscoveredHosts(),
			)
			st.Disc.Discovered = hosts
			st.Disc.DiscoverDone = true
			if finishLoading {
				st.Disc.DiscoverLoading = false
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
				d.host.RunHubUIUpdate(func() {
					if st.Disc.DiscoverGen != gen {
						return
					}
					st.Disc.LocalDiscovered = slices.Clone(local.out.Hosts)
					applyMerged(finishLoading)
					if len(st.Disc.Discovered) == 0 && local.err != nil {
						d.SetDiscoverError(local.err)
					} else {
						d.SetDiscoverError(nil)
					}
					d.host.InvalidateAllWindows()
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
				d.host.RunHubUIUpdate(func() {
					if st.Disc.DiscoverGen != gen {
						return
					}
					applyMerged(finishLoading)
					if len(st.Disc.Discovered) > 0 {
						st.Disc.DiscoverTimedOut = false
						st.Disc.DiscoverErr = ""
					}
					d.host.InvalidateAllWindows()
				})
			case <-graceTimer.C:
				graceExpired = true
				if localDone {
					d.host.RunHubUIUpdate(func() {
						if st.Disc.DiscoverGen != gen {
							return
						}
						st.Disc.DiscoverLoading = false
						d.host.InvalidateAllWindows()
					})
				}
			}
		}

		if !cloudDone {
			<-cloudCh
			d.host.RunHubUIUpdate(func() {
				if st.Disc.DiscoverGen == gen {
					applyMerged(false)
					if len(st.Disc.Discovered) > 0 {
						st.Disc.DiscoverTimedOut = false
						st.Disc.DiscoverErr = ""
					}
				}
				d.host.InvalidateAllWindows()
			})
		}
	}()
}

func (d *Controller) removeDiscoveredHost(item kongproto.DiscoveredHost) {
	st := &d.RemoteHosts
	matches := func(cand kongproto.DiscoveredHost) bool {
		return (item.HostID != "" && cand.HostID == item.HostID) ||
			(item.HostID == "" && cand.HostID == "" && len(item.Endpoints) > 0 && len(cand.Endpoints) > 0 && cand.Endpoints[0] == item.Endpoints[0])
	}
	kept := st.Disc.Discovered[:0]
	for _, cand := range st.Disc.Discovered {
		if matches(cand) {
			continue
		}
		kept = append(kept, cand)
	}
	st.Disc.Discovered = kept
	keptLocal := st.Disc.LocalDiscovered[:0]
	for _, cand := range st.Disc.LocalDiscovered {
		if matches(cand) {
			continue
		}
		keptLocal = append(keptLocal, cand)
	}
	st.Disc.LocalDiscovered = keptLocal
}

// ConnectDiscoveredTailscaleHost saves a discovered Tailscale host record immediately.
func (d *Controller) ConnectDiscoveredTailscaleHost(item kongproto.DiscoveredHost) {
	store := d.host.RemoteHostStore()
	if store == nil || len(item.Endpoints) == 0 {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, err := store.PutHost(ctx, kongproto.HostRecord{
			HostID:              item.HostID,
			Label:               kit.FirstDisplayHostLabel(item.Label),
			Endpoints:           slices.Clone(item.Endpoints),
			TLSFingerprint:      item.TLSFingerprint,
			Source:              strings.ToLower(strings.TrimSpace(item.Source)),
			RelayURL:            item.RelayURL,
			RegistryManaged:     true,
			TransportSelections: cloudImportTransportChoices(item, nil),
		})
		d.host.RunHubUIUpdate(func() {
			if err != nil {
				d.SetDiscoverError(err)
				d.host.InvalidateAllWindows()
				return
			}
			d.removeDiscoveredHost(item)
			d.host.ApplyHostsListOutput(kongproto.HostsListOutput{Hosts: out.Hosts, Hash: out.Hash})
		})
	}()
}

// OpenPINPairModal opens the 6-digit PIN pairing dialog for target.
func (d *Controller) OpenPINPairModal(target kongproto.DiscoveredHost) {
	st := &d.RemoteHosts
	st.PinCloud.PinModalTarget = target
	st.PinCloud.PinModalInput = ""
	st.PinCloud.PinModalErr = ""
	st.PinCloud.PinModalSaving = false
	st.PinCloud.PinModalOpen = true
	d.host.InvalidateAllWindows()
}
