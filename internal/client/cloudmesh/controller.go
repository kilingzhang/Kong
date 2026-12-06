package cloudmesh

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"kong/internal/applecloud"
	"kong/internal/client/gateway"
	"kong/internal/irohp2p"
	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"kong/internal/transport/meshconn"
)

// diagnosticRecorder is optionally implemented by hosts that append structured client diagnostics.
type diagnosticRecorder interface {
	RecordDiag(category, event string, fields map[string]any)
}

// Controller manages iCloud mesh peer discovery, account-status probing, and relay selection syncing.
type Controller struct {
	host            Host
	Mu              sync.Mutex
	backendInitOnce sync.Once
	Backend         PeerDiscoveryBackend
	started         bool
	watchCancel     context.CancelFunc
	activeOff       func()
	lastActiveWake  time.Time
	retryTimer      *time.Timer
	retrySeq        int
	Status          applecloud.AccountStatus
	accountScope    string
	Syncing         bool
	LastSyncAt      time.Time
	LastErr         string
	LastRawEntries  int
	Registry        []CloudRegistryHost
}

// NewController constructs a cloudmesh Controller backed by host.
func NewController(host Host) *Controller {
	return &Controller{host: host}
}

// ShouldDisableRealAppleCloud reports whether real CloudKit must stay disabled in this process.
func (c *Controller) ShouldDisableRealAppleCloud() bool {
	if c == nil || c.host == nil {
		return true
	}
	return ShouldDisableRealAppleCloudFor(IsGoTestProcess(), c.host.WithE2E(), c.host.IsDesktopBuild(), c.host.StateDir())
}

// EnsureService lazily initializes and returns the PeerDiscoveryBackend when permitted.
func (c *Controller) EnsureService() PeerDiscoveryBackend {
	if c == nil {
		return nil
	}
	c.Mu.Lock()
	svc := c.Backend
	c.Mu.Unlock()
	if svc != nil {
		return svc
	}
	c.backendInitOnce.Do(func() {
		if c.ShouldDisableRealAppleCloud() {
			c.Mu.Lock()
			c.Status = applecloud.AccountStatus{State: "unsupported", ContainerID: "iCloud.app.kong"}
			c.Mu.Unlock()
			return
		}
		created, err := applecloud.NewService()
		c.Mu.Lock()
		defer c.Mu.Unlock()
		if err != nil {
			detail := err.Error()
			if errors.Is(err, errors.ErrUnsupported) {
				detail = ""
			}
			c.Status = applecloud.AccountStatus{State: "unsupported", ContainerID: "iCloud.app.kong", Detail: detail}
			return
		}
		c.Backend = created
	})
	c.Mu.Lock()
	defer c.Mu.Unlock()
	return c.Backend
}

// FetchPeerHosts reads KongMeshZone NodeCard entries and updates mobile bootstrap gateways.
// On desktop, kongd itself manages KongMeshZone publishing and peer_nodes synchronization in kong.db.
func (c *Controller) FetchPeerHosts(ctx context.Context) []applecloud.CloudNodeEntry {
	svc := c.EnsureService()
	if svc == nil || c.host == nil {
		return nil
	}
	st, err := svc.Status(ctx)
	c.Mu.Lock()
	if err != nil {
		c.LastErr = err.Error()
		c.Mu.Unlock()
		return nil
	}
	prevScope := c.accountScope
	c.Status = st
	nextScope := strings.TrimSpace(st.AccountScope)
	legacyScope := strings.TrimSpace(st.LegacyAccountScope)
	switch {
	case st.State == "available" && nextScope != "":
		c.accountScope = nextScope
	case st.State == "signed_out":
		c.accountScope = ""
	}
	c.Mu.Unlock()

	store := c.host.BootstrapStore()
	if st.State != "available" {
		if st.State == "signed_out" && store != nil {
			store.RemoveBySource("icloud")
		}
		c.Mu.Lock()
		c.Registry = nil
		c.Mu.Unlock()
		return nil
	}
	if prevScope != "" && prevScope != nextScope && (legacyScope == "" || prevScope != legacyScope) && store != nil {
		store.RemoveBySource("icloud")
	}

	localHID := ""
	var localSelfCard *kongproto.NodeCard
	if c.host.IsDesktopPlatform() {
		localHID, localSelfCard = c.host.LocalHostNodeCard()
	}
	entries, err := svc.FetchNodeCards(ctx, localHID, false)
	if err != nil {
		c.Mu.Lock()
		c.LastErr = err.Error()
		if len(c.Registry) == 0 {
			if fallback := cloudRegistryFromBootstrapStore(store, localHID); len(fallback) > 0 {
				c.Registry = fallback
			}
		}
		c.Mu.Unlock()
		return nil
	}
	c.Mu.Lock()
	c.LastRawEntries = len(entries)
	c.Mu.Unlock()

	reg, validEntries := c.ingestPeerEntries(store, localSelfCard, entries)
	c.Mu.Lock()
	c.LastErr = ""
	c.LastSyncAt = time.Now()
	c.Registry = reg
	c.Mu.Unlock()
	return validEntries
}

func cloudRegistryFromBootstrapStore(store *gateway.BootstrapGatewayStore, localHID string) []CloudRegistryHost {
	if store == nil {
		return nil
	}
	entries := store.List()
	out := make([]CloudRegistryHost, 0, len(entries))
	for _, gw := range entries {
		if !strings.EqualFold(gw.Source, "icloud") && !strings.HasPrefix(strings.ToLower(gw.ID), "icloud:") {
			continue
		}
		hid := strings.TrimSpace(gw.HostID)
		if hid == "" {
			hid = strings.TrimPrefix(strings.TrimSpace(gw.ID), "icloud:")
		}
		if hid == "" || (localHID != "" && strings.EqualFold(hid, localHID)) {
			continue
		}
		var card kongproto.NodeCard
		if gw.Card != nil {
			card = *gw.Card
		} else {
			card = kongproto.NodeCard{
				HostID: hid,
				Label:  pathfmt.DisplayHostLabel(gw.Label),
				TLSFP:  gw.TLSFingerprint,
			}
		}
		out = append(out, CloudRegistryHost{
			HostID:          hid,
			Label:           pathfmt.DisplayHostLabel(gw.Label),
			Endpoints:       slices.Clone(gw.Endpoints),
			TLSFingerprint:  strings.TrimSpace(gw.TLSFingerprint),
			IrohRelayURL:    strings.TrimSpace(gw.IrohRelayURL),
			IrohDirectAddrs: slices.Clone(gw.IrohDirectAddrs),
			Token:           gw.Token,
			RelayURL:        gw.RelayURL,
			Card:            card,
		})
	}
	return out
}

func (c *Controller) ingestPeerEntries(
	store *gateway.BootstrapGatewayStore, localSelfCard *kongproto.NodeCard, entries []applecloud.CloudNodeEntry,
) ([]CloudRegistryHost, []applecloud.CloudNodeEntry) {
	reg := make([]CloudRegistryHost, 0, len(entries))
	validEntries := make([]applecloud.CloudNodeEntry, 0, len(entries))
	for _, entry := range entries {
		var card kongproto.NodeCard
		if err := json.Unmarshal([]byte(entry.NodeCardJSON), &card); err != nil {
			continue
		}
		if card.HostID == "" {
			card.HostID = strings.TrimSpace(entry.HostID)
		}
		card = card.Normalized()
		if card.HostID == "" || card.TLSFP == "" {
			continue
		}
		if localSelfCard != nil && kongproto.IsSupersededSelfNodeCard(*localSelfCard, card, entry.UpdatedAtMs) {
			continue
		}
		if card.Channels.P2P.Enabled && kongproto.IsIrohEndpointID(card.Channels.P2P.EndpointID) && len(card.Channels.P2P.DirectAddrs) > 0 {
			meshconn.AddSharedIrohPeerAddr(irohp2p.PeerAddr{
				EndpointID:  card.Channels.P2P.EndpointID,
				RelayURL:    card.Channels.P2P.RelayURL,
				DirectAddrs: slices.Clone(card.Channels.P2P.DirectAddrs),
			})
		}
		eps := card.AllEndpoints()
		tok := strings.TrimSpace(entry.AccessToken)
		relaySecret := strings.TrimSpace(entry.RelaySecret)
		if store != nil && tok != "" && len(eps) > 0 {
			cardCopy := card
			_ = store.Put(gateway.BootstrapGateway{
				ID:              "icloud:" + card.HostID,
				HostID:          card.HostID,
				Label:           pathfmt.DisplayHostLabel(card.Label),
				Endpoints:       eps,
				TLSFingerprint:  card.TLSFP,
				IrohRelayURL:    card.Channels.P2P.RelayURL,
				IrohDirectAddrs: slices.Clone(card.Channels.P2P.DirectAddrs),
				RelayURL:        relaySecret,
				Card:            &cardCopy,
				Source:          "icloud",
				Token:           tok,
			})
		}
		reg = append(reg, CloudRegistryHost{
			HostID:          card.HostID,
			Label:           pathfmt.DisplayHostLabel(card.Label),
			Endpoints:       eps,
			TLSFingerprint:  card.TLSFP,
			IrohRelayURL:    card.Channels.P2P.RelayURL,
			IrohDirectAddrs: slices.Clone(card.Channels.P2P.DirectAddrs),
			Token:           tok,
			RelayURL:        relaySecret,
			Card:            card,
		})
		validEntries = append(validEntries, entry)
	}
	return reg, validEntries
}

// RefreshStatus probes lightweight iCloud account status from the backend.
func (c *Controller) RefreshStatus(ctx context.Context) applecloud.AccountStatus {
	svc := c.EnsureService()
	if svc == nil {
		return applecloud.AccountStatus{}
	}
	st, err := svc.Status(ctx)
	c.Mu.Lock()
	if err != nil {
		c.LastErr = err.Error()
		st = c.Status
	} else {
		c.Status = st
		switch {
		case st.State == "available" && strings.TrimSpace(st.AccountScope) != "":
			c.accountScope = strings.TrimSpace(st.AccountScope)
		case st.State == "signed_out":
			c.accountScope = ""
		}
		c.LastErr = ""
		c.LastSyncAt = time.Now()
	}
	c.Mu.Unlock()
	return st
}

// StartRuntime begins active lifecycle hooks and CloudKit network watching (when enabled).
func (c *Controller) StartRuntime() {
	if c == nil || c.host == nil {
		return
	}
	if c.ShouldDisableRealAppleCloud() {
		_ = c.EnsureService()
		return
	}
	c.Mu.Lock()
	c.started = true
	prevOff := c.activeOff
	c.activeOff = nil
	c.lastActiveWake = time.Now()
	c.Mu.Unlock()
	if prevOff != nil {
		prevOff()
	}

	activeOff := c.host.OnDidBecomeActive(func() {
		if c.host.AllowQuit() {
			return
		}
		c.Mu.Lock()
		if !c.started || time.Since(c.lastActiveWake) < 1500*time.Millisecond {
			c.Mu.Unlock()
			return
		}
		c.lastActiveWake = time.Now()
		c.Mu.Unlock()
		c.TriggerSyncAndPublish()
		if !c.host.IsDesktopPlatform() {
			c.host.OnConnectionWake("did_become_active")
		}
	})
	c.Mu.Lock()
	if c.started {
		c.activeOff = activeOff
	} else {
		c.Mu.Unlock()
		if activeOff != nil {
			activeOff()
		}
		return
	}
	c.Mu.Unlock()

	if c.host.IsDesktopPlatform() {
		c.TriggerSync()
		return
	}

	if svc := c.EnsureService(); svc != nil {
		watchCtx, cancel := context.WithCancel(context.Background())
		c.Mu.Lock()
		if c.watchCancel != nil {
			c.watchCancel()
		}
		c.watchCancel = cancel
		c.Mu.Unlock()
		go func() {
			for sig, err := range svc.WatchNetwork(watchCtx) {
				if watchCtx.Err() != nil || err != nil {
					return
				}
				if sig == "os-will-sleep" || sig == "os-did-wake" || sig == "os-will-poweroff" {
					continue
				}
				if sig != "icloud-ck-change" {
					c.host.NotifyNetworkPathChanged()
				}
				c.TriggerSyncAndPublish()
			}
		}()
	}
	c.TriggerSync()
}

// StopRuntime tears down active lifecycle hooks and CloudKit watch goroutines.
func (c *Controller) StopRuntime() {
	if c == nil {
		return
	}
	c.Mu.Lock()
	c.started = false
	cancel := c.watchCancel
	c.watchCancel = nil
	activeOff := c.activeOff
	c.activeOff = nil
	if c.retryTimer != nil {
		c.retryTimer.Stop()
		c.retryTimer = nil
	}
	c.retrySeq++
	c.Mu.Unlock()
	if activeOff != nil {
		activeOff()
	}
	if cancel != nil {
		cancel()
	}
}

// StatusSnapshot returns the current iCloud status, syncing state, last sync time, and last error.
func (c *Controller) StatusSnapshot() (applecloud.AccountStatus, bool, time.Time, string) {
	if c == nil {
		return applecloud.AccountStatus{}, false, time.Time{}, ""
	}
	c.Mu.Lock()
	defer c.Mu.Unlock()
	return c.Status, c.Syncing, c.LastSyncAt, c.LastErr
}

// SyncLocalServerAsync asks the connected local server to sync its iCloud mesh registry.
func (c *Controller) SyncLocalServerAsync() {
	if c == nil || c.host == nil || c.host.AllowQuit() || !c.host.HasLocalControlBackend() {
		return
	}
	cli := c.host.ActiveKongdClient()
	if cli == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), CloudSyncTimeout)
		defer cancel()
		_ = cli.SyncICloudMesh(ctx)
	}()
}

// TriggerSyncAndPublish nudges both local server publication and client iCloud sync.
func (c *Controller) TriggerSyncAndPublish() {
	c.SyncLocalServerAsync()
	c.TriggerSync()
}

// TriggerSync runs a single-flight asynchronous iCloud status/peer refresh cycle.
func (c *Controller) TriggerSync() {
	c.triggerSync(0)
}

// triggerSync runs one refresh cycle and schedules a bounded retry after a failed
// cycle. CloudKit reports networkUnavailable while cloudd is still starting, and a
// launch-time failure would otherwise leave discovery idle until the next external
// event (a push or another foreground transition) even though the device is online.
func (c *Controller) triggerSync(attempt int) {
	if c == nil || c.host == nil || c.host.AllowQuit() {
		return
	}
	c.Mu.Lock()
	if c.Syncing {
		c.Mu.Unlock()
		return
	}
	c.Syncing = true
	c.Mu.Unlock()
	desktop := c.host.IsDesktopPlatform()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), CloudSyncTimeout)
		hasReadyPeer := false
		entryCount := 0
		if desktop {
			_ = c.RefreshStatus(ctx)
		} else {
			entries := c.FetchPeerHosts(ctx)
			entryCount = len(entries)
			for _, entry := range entries {
				if strings.TrimSpace(entry.AccessToken) != "" {
					hasReadyPeer = true
					break
				}
			}
		}
		cancel()
		st, _, _, lastErr := c.StatusSnapshot()
		c.Mu.Lock()
		rawEntries := c.LastRawEntries
		c.Mu.Unlock()
		if rec, ok := c.host.(diagnosticRecorder); ok {
			rec.RecordDiag("icloud", "mesh_sync", map[string]any{
				"desktop":       desktop,
				"state":         st.State,
				"account_scope": st.AccountScope,
				"detail":        st.Detail,
				"raw_entries":   rawEntries,
				"entries":       entryCount,
				"ready_peer":    hasReadyPeer,
				"error":         lastErr,
			})
		}
		c.Mu.Lock()
		c.Syncing = false
		c.Mu.Unlock()
		if lastErr != "" {
			c.scheduleSyncRetry(attempt + 1)
		} else {
			c.clearSyncRetry()
		}
		c.host.PostUIUpdate(func() {
			if !desktop {
				c.host.UpdateMobileConnectorFromBootstrapStore()
			}
			if hasReadyPeer {
				c.host.TriggerMobileAutoConnectIfNeeded()
			}
			c.host.InvalidateAllWindows()
		})
	}()
}

// maxSyncRetries bounds the automatic retries after a failed refresh cycle.
// The first three attempts use the fast backoff below; the tail keeps retrying at
// the last interval. CloudKit reports networkUnavailable for minutes while cloudd
// sets up a freshly installed app, and discovery must recover on its own instead
// of waiting for an unrelated push or foreground transition, so the chain covers
// roughly ten minutes and stops; a successful cycle clears it immediately.
const maxSyncRetries = 12

// syncRetryBackoff spaces out the bounded retries after a failed refresh cycle.
var syncRetryBackoff = [...]time.Duration{5 * time.Second, 20 * time.Second, 60 * time.Second}

// scheduleSyncRetry arms one bounded retry timer, replacing any pending retry.
func (c *Controller) scheduleSyncRetry(attempt int) {
	if attempt > maxSyncRetries {
		return
	}
	c.Mu.Lock()
	if !c.started || c.host == nil || c.host.AllowQuit() {
		c.Mu.Unlock()
		return
	}
	if c.retryTimer != nil {
		c.retryTimer.Stop()
	}
	delay := syncRetryBackoff[min(attempt, len(syncRetryBackoff))-1]
	c.retrySeq++
	seq := c.retrySeq
	c.retryTimer = time.AfterFunc(delay, func() {
		c.Mu.Lock()
		if c.retrySeq != seq || !c.started {
			c.Mu.Unlock()
			return
		}
		c.retryTimer = nil
		c.Mu.Unlock()
		c.triggerSync(attempt)
	})
	c.Mu.Unlock()
}

// clearSyncRetry cancels any pending retry timer.
func (c *Controller) clearSyncRetry() {
	c.Mu.Lock()
	if c.retryTimer != nil {
		c.retryTimer.Stop()
		c.retryTimer = nil
	}
	c.retrySeq++
	c.Mu.Unlock()
}

// RegistrySnapshot clones the current list of iCloud-discovered hosts.
func (c *Controller) RegistrySnapshot() []CloudRegistryHost {
	if c == nil {
		return nil
	}
	c.Mu.Lock()
	defer c.Mu.Unlock()
	return slices.Clone(c.Registry)
}

// DiscoveredHosts maps the iCloud registry into DiscoveredHost descriptors for device UI.
func (c *Controller) DiscoveredHosts() []kongproto.DiscoveredHost {
	reg := c.RegistrySnapshot()
	out := make([]kongproto.DiscoveredHost, 0, len(reg))
	for _, h := range reg {
		out = append(out, kongproto.DiscoveredHost{
			Label:          pathfmt.DisplayHostLabel(h.Label),
			HostID:         h.HostID,
			Endpoints:      append([]string(nil), h.Endpoints...),
			TLSFingerprint: h.TLSFingerprint,
			IrohRelayURL:   h.IrohRelayURL,
			Source:         "icloud",
		})
	}
	return out
}

// SyncRelaySelectionIfNeeded synchronizes preferred custom relay URL onto the local desktop server.
func (c *Controller) SyncRelaySelectionIfNeeded() {
	if c == nil || c.host == nil || !c.host.IsDesktopBuild() {
		return
	}
	draftReady, connected, busy, draftRelay, serverRelay := c.host.RelaySyncSnapshot()
	if !draftReady {
		return
	}
	want := strings.TrimSpace(c.host.EffectiveRelayURL())
	if strings.TrimSpace(draftRelay) != want {
		c.host.SetDraftRelayURL(want)
	}
	if !connected || busy {
		return
	}
	if strings.TrimSpace(serverRelay) == want {
		return
	}
	c.host.ApplyServerSettings()
}
