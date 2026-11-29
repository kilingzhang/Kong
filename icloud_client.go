package main

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"kong/internal/client/prefs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"

	"kong/internal/applecloud"
	"kong/internal/irohp2p"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"kong/internal/transport/meshconn"
	creationui "kong/internal/ui/creation"
	"kong/internal/ui/kit"
)

type cloudPeerDiscoveryBackend interface {
	Status(ctx context.Context) (applecloud.AccountStatus, error)
	DeviceName(ctx context.Context) (string, error)
	FetchNodeCards(ctx context.Context, excludeHostID string, forceRefresh bool) ([]applecloud.CloudNodeEntry, error)
	WatchNetwork(ctx context.Context) iter.Seq2[string, error]
}

type cloudNetSnapshotProvider interface {
	CurrentNetwork(ctx context.Context) (applecloud.LocalNetSnapshot, error)
}

type cloudRegistryHost struct {
	HostID          string
	Label           string
	Endpoints       []string
	TLSFingerprint  string
	IrohRelayURL    string
	IrohDirectAddrs []string
	Token           string
	RelayURL        string
	Card            kongproto.NodeCard
}

type appleCloudState struct {
	mu              sync.Mutex
	backendInitOnce sync.Once
	backend         cloudPeerDiscoveryBackend
	started         bool
	watchCancel     context.CancelFunc
	activeOff       func()
	lastActiveWake  time.Time
	status          applecloud.AccountStatus
	accountScope    string
	syncing         bool
	lastSyncAt      time.Time
	lastErr         string
	registry        []cloudRegistryHost
}

const (
	cloudSyncTimeout       = 25 * time.Second
	envAllowIsolatedICloud = "KONG_ALLOW_ISOLATED_ICLOUD"
)

func isGoTestProcess() bool {
	if len(os.Args) == 0 {
		return false
	}
	base := filepath.Base(os.Args[0])
	return strings.HasSuffix(base, ".test") || strings.HasSuffix(base, ".test.exe")
}

func shouldDisableRealAppleCloudFor(testBinary, e2eBuild, desktop bool, stateDir string) bool {
	if testBinary {
		return true
	}
	if strings.TrimSpace(os.Getenv(envAllowIsolatedICloud)) == "1" {
		return false
	}
	if e2eBuild || strings.TrimSpace(os.Getenv("MYGO_AUTOMATION")) != "" {
		return true
	}
	if !desktop {
		return false
	}
	if pathfmt.IsIsolatedStateDir(stateDir) {
		return true
	}
	if pref := strings.TrimSpace(os.Getenv("KONG_PREFERENCES_PATH")); pref != "" &&
		pathfmt.IsIsolatedStateDir(filepath.Dir(pref)) {
		return true
	}
	return false
}

func (a *app) shouldDisableRealAppleCloud() bool {
	stateDir := ""
	if a != nil {
		stateDir = a.server.cfg.StateDir
	}
	return shouldDisableRealAppleCloudFor(isGoTestProcess(), creationui.WithE2E, kit.PlatformDesktop, stateDir)
}

func (a *app) ensureAppleCloudService() cloudPeerDiscoveryBackend {
	a.subsystems.cloudMesh.mu.Lock()
	svc := a.subsystems.cloudMesh.backend
	a.subsystems.cloudMesh.mu.Unlock()
	if svc != nil {
		return svc
	}
	a.subsystems.cloudMesh.backendInitOnce.Do(func() {
		if a.shouldDisableRealAppleCloud() {
			a.subsystems.cloudMesh.mu.Lock()
			a.subsystems.cloudMesh.status = applecloud.AccountStatus{State: "unsupported", ContainerID: "iCloud.app.kong"}
			a.subsystems.cloudMesh.mu.Unlock()
			return
		}
		created, err := applecloud.NewService()
		a.subsystems.cloudMesh.mu.Lock()
		defer a.subsystems.cloudMesh.mu.Unlock()
		if err != nil {
			detail := err.Error()
			if errors.Is(err, errors.ErrUnsupported) {
				detail = ""
			}
			a.subsystems.cloudMesh.status = applecloud.AccountStatus{State: "unsupported", ContainerID: "iCloud.app.kong", Detail: detail}
			return
		}
		a.subsystems.cloudMesh.backend = created
	})
	a.subsystems.cloudMesh.mu.Lock()
	defer a.subsystems.cloudMesh.mu.Unlock()
	return a.subsystems.cloudMesh.backend
}

// fetchICloudPeerHosts reads KongMeshZone NodeCard entries and updates mobile bootstrap gateways.
// On desktop, kongd itself manages KongMeshZone publishing and peer_nodes synchronization in kong.db.
func (a *app) fetchICloudPeerHosts(ctx context.Context) []applecloud.CloudNodeEntry {
	svc := a.ensureAppleCloudService()
	if svc == nil {
		return nil
	}
	st, err := svc.Status(ctx)
	a.subsystems.cloudMesh.mu.Lock()
	if err != nil {
		a.subsystems.cloudMesh.lastErr = err.Error()
		a.subsystems.cloudMesh.mu.Unlock()
		return nil
	}
	prevScope := a.subsystems.cloudMesh.accountScope
	a.subsystems.cloudMesh.status = st
	a.subsystems.cloudMesh.accountScope = strings.TrimSpace(st.AccountScope)
	a.subsystems.cloudMesh.mu.Unlock()

	a.gw.mu.RLock()
	store := a.gw.bootstrapStore
	a.gw.mu.RUnlock()

	if st.State != "available" {
		if st.State == "signed_out" && store != nil {
			store.RemoveBySource("icloud")
		}
		a.subsystems.cloudMesh.mu.Lock()
		a.subsystems.cloudMesh.registry = nil
		a.subsystems.cloudMesh.mu.Unlock()
		return nil
	}
	if prevScope != "" && prevScope != strings.TrimSpace(st.AccountScope) && store != nil {
		store.RemoveBySource("icloud")
	}

	localHID := ""
	var localSelfCard *kongproto.NodeCard
	if a.isDesktopPlatform() {
		localHID = strings.TrimSpace(a.server.status.HostID)
		if a.server.status.NodeCard != nil {
			cp := a.server.status.NodeCard.Normalized()
			localSelfCard = &cp
		}
	}
	entries, err := svc.FetchNodeCards(ctx, localHID, false)
	if err != nil {
		a.subsystems.cloudMesh.mu.Lock()
		a.subsystems.cloudMesh.lastErr = err.Error()
		a.subsystems.cloudMesh.mu.Unlock()
		return nil
	}

	reg := make([]cloudRegistryHost, 0, len(entries))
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
				Label:           card.Label,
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
		reg = append(reg, cloudRegistryHost{
			HostID:          card.HostID,
			Label:           card.Label,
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

	a.subsystems.cloudMesh.mu.Lock()
	a.subsystems.cloudMesh.lastErr = ""
	a.subsystems.cloudMesh.lastSyncAt = time.Now()
	a.subsystems.cloudMesh.registry = reg
	a.subsystems.cloudMesh.mu.Unlock()
	return validEntries
}

func (a *app) refreshAppleCloudStatus(ctx context.Context) applecloud.AccountStatus {
	svc := a.ensureAppleCloudService()
	if svc == nil {
		return applecloud.AccountStatus{}
	}
	st, err := svc.Status(ctx)
	a.subsystems.cloudMesh.mu.Lock()
	if err != nil {
		a.subsystems.cloudMesh.lastErr = err.Error()
		st = a.subsystems.cloudMesh.status
	} else {
		a.subsystems.cloudMesh.status = st
		a.subsystems.cloudMesh.accountScope = strings.TrimSpace(st.AccountScope)
		a.subsystems.cloudMesh.lastErr = ""
		a.subsystems.cloudMesh.lastSyncAt = time.Now()
	}
	a.subsystems.cloudMesh.mu.Unlock()
	return st
}

func (a *app) startAppleCloudRuntime() {
	if a.shouldDisableRealAppleCloud() {
		_ = a.ensureAppleCloudService()
		return
	}
	a.subsystems.cloudMesh.mu.Lock()
	a.subsystems.cloudMesh.started = true
	prevOff := a.subsystems.cloudMesh.activeOff
	a.subsystems.cloudMesh.activeOff = nil
	a.subsystems.cloudMesh.lastActiveWake = time.Now()
	a.subsystems.cloudMesh.mu.Unlock()
	if prevOff != nil {
		prevOff()
	}

	activeOff := mygo.App.OnDidBecomeActive(func() {
		if a == nil || a.allowQuit {
			return
		}
		a.subsystems.cloudMesh.mu.Lock()
		if !a.subsystems.cloudMesh.started || time.Since(a.subsystems.cloudMesh.lastActiveWake) < 1500*time.Millisecond {
			a.subsystems.cloudMesh.mu.Unlock()
			return
		}
		a.subsystems.cloudMesh.lastActiveWake = time.Now()
		a.subsystems.cloudMesh.mu.Unlock()
		a.triggerCloudMeshSyncAndPublish()
		if !a.isDesktopPlatform() {
			a.mobileRuntime().OnConnectionWake("did_become_active")
		}
	})
	a.subsystems.cloudMesh.mu.Lock()
	if a.subsystems.cloudMesh.started {
		a.subsystems.cloudMesh.activeOff = activeOff
	} else {
		a.subsystems.cloudMesh.mu.Unlock()
		activeOff()
		return
	}
	a.subsystems.cloudMesh.mu.Unlock()

	// On desktop, kongd's meshRegistrar already watches OS network and CloudKit
	// changes, publishes this host's NodeCard, and reconciles peer_nodes. Only
	// mobile needs a client-side CloudKit watcher to bootstrap its ingress gateway.
	if a.isDesktopPlatform() {
		a.triggerCloudMeshSync()
		return
	}

	if svc := a.ensureAppleCloudService(); svc != nil {
		watchCtx, cancel := context.WithCancel(context.Background())
		a.subsystems.cloudMesh.mu.Lock()
		if a.subsystems.cloudMesh.watchCancel != nil {
			a.subsystems.cloudMesh.watchCancel()
		}
		a.subsystems.cloudMesh.watchCancel = cancel
		a.subsystems.cloudMesh.mu.Unlock()
		go func() {
			for sig, err := range svc.WatchNetwork(watchCtx) {
				if watchCtx.Err() != nil || err != nil {
					return
				}
				if sig == "os-will-sleep" || sig == "os-did-wake" || sig == "os-will-poweroff" {
					continue
				}
				if sig != "icloud-ck-change" {
					a.notifyNetworkPathChanged()
				}
				a.triggerCloudMeshSyncAndPublish()
			}
		}()
	}
	a.triggerCloudMeshSync()
}

func (a *app) stopAppleCloudRuntime() {
	a.subsystems.cloudMesh.mu.Lock()
	a.subsystems.cloudMesh.started = false
	cancel := a.subsystems.cloudMesh.watchCancel
	a.subsystems.cloudMesh.watchCancel = nil
	activeOff := a.subsystems.cloudMesh.activeOff
	a.subsystems.cloudMesh.activeOff = nil
	a.subsystems.cloudMesh.mu.Unlock()
	if activeOff != nil {
		activeOff()
	}
	if cancel != nil {
		cancel()
	}
}

func (a *app) appleCloudStatusSnapshot() (applecloud.AccountStatus, bool, time.Time, string) {
	a.subsystems.cloudMesh.mu.Lock()
	defer a.subsystems.cloudMesh.mu.Unlock()
	return a.subsystems.cloudMesh.status, a.subsystems.cloudMesh.syncing, a.subsystems.cloudMesh.lastSyncAt, a.subsystems.cloudMesh.lastErr
}

func (a *app) syncLocalServerCloudMeshAsync() {
	if a == nil || a.allowQuit || !a.hasControlBackendFor(localServerID) {
		return
	}
	cli := a.activeKongdClient()
	if cli == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = cli.SyncICloudMesh(ctx)
	}()
}

func (a *app) triggerCloudMeshSyncAndPublish() {
	a.syncLocalServerCloudMeshAsync()
	a.triggerCloudMeshSync()
}

func (a *app) triggerCloudMeshSync() {
	if a == nil || a.allowQuit {
		return
	}
	a.subsystems.cloudMesh.mu.Lock()
	if a.subsystems.cloudMesh.syncing {
		a.subsystems.cloudMesh.mu.Unlock()
		return
	}
	a.subsystems.cloudMesh.syncing = true
	a.subsystems.cloudMesh.mu.Unlock()
	desktop := a.isDesktopPlatform()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), cloudSyncTimeout)
		hasReadyPeer := false
		if desktop {
			// On desktop, kongd owns NodeCard publishing and peer sync; the UI
			// only probes lightweight iCloud account status for Settings display.
			_ = a.refreshAppleCloudStatus(ctx)
		} else {
			entries := a.fetchICloudPeerHosts(ctx)
			for _, entry := range entries {
				if strings.TrimSpace(entry.AccessToken) != "" {
					hasReadyPeer = true
					break
				}
			}
		}
		cancel()
		a.subsystems.cloudMesh.mu.Lock()
		a.subsystems.cloudMesh.syncing = false
		a.subsystems.cloudMesh.mu.Unlock()
		a.postHubUIUpdate(func() {
			if !desktop {
				a.updateMobileConnectorFromBootstrapStore()
			}
			if hasReadyPeer {
				a.triggerMobileAutoConnectIfNeeded()
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) cloudRegistrySnapshot() []cloudRegistryHost {
	a.subsystems.cloudMesh.mu.Lock()
	defer a.subsystems.cloudMesh.mu.Unlock()
	return slices.Clone(a.subsystems.cloudMesh.registry)
}

func (a *app) cloudRegistryDiscoveredHosts() []kongproto.DiscoveredHost {
	reg := a.cloudRegistrySnapshot()
	out := make([]kongproto.DiscoveredHost, 0, len(reg))
	for _, h := range reg {
		out = append(out, kongproto.DiscoveredHost{
			Label:          h.Label,
			HostID:         h.HostID,
			Endpoints:      append([]string(nil), h.Endpoints...),
			TLSFingerprint: h.TLSFingerprint,
			IrohRelayURL:   h.IrohRelayURL,
			Source:         "icloud",
		})
	}
	return out
}

func normalizeCloudEndpoints(endpoints []string) []string {
	seen := make(map[string]struct{}, len(endpoints))
	out := make([]string, 0, len(endpoints))
	for _, ep := range endpoints {
		clean := strings.TrimSpace(ep)
		if clean == "" {
			continue
		}
		if _, dup := seen[clean]; !dup {
			seen[clean] = struct{}{}
			out = append(out, clean)
		}
	}
	return kongproto.SortEndpointsByPreference(out)
}

func (a *app) effectiveRelayURL() string {
	if a.prefs.Network.RelaySource == prefs.RelaySourceCustom {
		return strings.TrimSpace(a.prefs.Network.RelayURL)
	}
	return ""
}

func (a *app) syncRelaySelectionIfNeeded() {
	if !kit.PlatformDesktop || !a.server.prefsSync.draftReady {
		return
	}
	want := strings.TrimSpace(a.effectiveRelayURL())
	if strings.TrimSpace(a.server.prefsSync.draft.RelayURL) != want {
		a.server.prefsSync.draft.RelayURL = want
	}
	if !a.server.connected || a.gateway() == nil ||
		a.server.connecting || a.server.ops.stopping || a.server.connLife.stopRequested {
		return
	}
	if strings.TrimSpace(a.server.status.Settings.RelayURL) == want {
		return
	}
	a.applyServerSettings()
}
