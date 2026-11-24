package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"iter"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"

	"kong/internal/applecloud"
	"kong/internal/irohp2p"
	"kong/internal/kongd"
)

type cloudMeshBackend interface {
	Status(ctx context.Context) (applecloud.AccountStatus, error)
	FetchPeerHosts(ctx context.Context, hostID string, requestedPeerIDs []string) ([]applecloud.CloudPeerHost, error)
	RequestPeerCredential(ctx context.Context, hostID string, targetHostID string, targetTLSFingerprint string, requesterLabel string) error
	RevokePeerCredentialRequest(ctx context.Context, hostID string, targetHostID string) error
	WatchNetwork(ctx context.Context) iter.Seq2[string, error]
}

type cloudMeshGrantOpener interface {
	OpenPeerCredentialGrant(
		ctx context.Context,
		hostID string,
		senderHostID string,
		senderPublicKey string,
		expectedTLSFingerprint string,
		grantJSON string,
	) (applecloud.PeerCredential, error)
}

type cloudMeshDeviceNamer interface {
	DeviceName(ctx context.Context) (string, error)
}

type cloudPersonalRelaysStore interface {
	PutPersonalRelaysJSON(ctx context.Context, payloadJSON string) error
	FetchPersonalRelaysJSON(ctx context.Context) (string, error)
}

const cloudPersonalRelaysSchemaVersion = 1

type cloudPersonalRelaysPayload struct {
	SchemaVersion        int                     `json:"schema_version"`
	UpdatedAtUnix        int64                   `json:"updated_at_unix"`
	DisableDefaultRelays bool                    `json:"disable_default_relays,omitempty"`
	Relays               []kongd.CustomIrohRelay `json:"relays"`
}

type cloudRegistryHost struct {
	SchemaVersion          int      `json:"schema_version"`
	HostID                 string   `json:"host_id"`
	Label                  string   `json:"label"`
	Endpoints              []string `json:"endpoints"`
	TLSFingerprint         string   `json:"tls_fingerprint,omitempty"`
	DevicePublicKey        string   `json:"device_public_key,omitempty"`
	CredentialVersion      string   `json:"-"`
	CredentialIssuedAtUnix int64    `json:"-"`
	SSHAgent               string   `json:"ssh_agent,omitempty"`
	Platform               string   `json:"platform,omitempty"`
	UpdatedAtUnix          int64    `json:"updated_at_unix,omitempty"`
	LeaseExpiresAtUnix     int64    `json:"lease_expires_at_unix,omitempty"`
	SupportsRelay          bool     `json:"supports_relay,omitempty"`
	IrohRelayURL           string   `json:"iroh_relay_url,omitempty"`
	IrohDirectAddrs        []string `json:"iroh_direct_addrs,omitempty"`
	CapabilitiesJSON       string   `json:"capabilities_json,omitempty"`
	Token                  string   `json:"-"`
	RelayURL               string   `json:"-"`
}

const cloudRegistryCacheVersion = 4
const cloudAccountSignedOut = "signed-out"

type cloudRegistryCacheFile struct {
	Version       int                 `json:"version"`
	AccountScope  string              `json:"account_scope,omitempty"`
	Hosts         []cloudRegistryHost `json:"hosts"`
	OptOutHostIDs []string            `json:"opt_out_host_ids,omitempty"`
}

type appleCloudState struct {
	mu                  sync.Mutex
	backendInitOnce     sync.Once
	backend             cloudMeshBackend
	started             bool
	autoEnroll          bool
	autoEnrollOptOut    map[string]struct{}
	watchCancel         context.CancelFunc
	activeOff           func()
	lastActiveWake      time.Time
	pendingCredTimer    *time.Timer
	pendingCredAttempts int
	pendingCredBackoff  func(int) time.Duration
	directExchanging    map[string]bool
	status              applecloud.AccountStatus
	accountScope        string
	meshIdentity        string
	localDeviceName     string
	cacheLoaded         bool
	syncing             bool
	syncQueued          bool
	consecutiveErrs     int
	errorBackoff        func(int) time.Duration
	lastSyncAt          time.Time
	lastErr             string
	registry            []cloudRegistryHost
	credRequestSentAt   map[string]time.Time
}

const (
	cloudSyncTimeout                  = 30 * time.Second
	cloudLocalStoreTimeout            = 5 * time.Second
	cloudCredentialRequestMinInterval = 15 * time.Minute
	cloudSyncErrorRequeueDelay        = 2 * time.Second
)

func cloudSyncErrorBackoff(consecutive int) time.Duration {
	schedule := [...]time.Duration{
		2 * time.Second,
		5 * time.Second,
		10 * time.Second,
		20 * time.Second,
		30 * time.Second,
	}
	if consecutive <= 1 {
		return schedule[0]
	}
	idx := consecutive - 1
	if idx >= len(schedule) {
		return schedule[len(schedule)-1]
	}
	return schedule[idx]
}

const maxPendingCloudCredentialRetries = 26

func pendingCloudCredentialBackoff(attempt int) time.Duration {
	schedule := [...]time.Duration{
		3 * time.Second,
		5 * time.Second,
		8 * time.Second,
		12 * time.Second,
		15 * time.Second,
		20 * time.Second,
		30 * time.Second,
		45 * time.Second,
		60 * time.Second,
	}
	if attempt < 0 {
		attempt = 0
	}
	if attempt >= len(schedule) {
		return schedule[len(schedule)-1]
	}
	return schedule[attempt]
}

type deviceRelayState struct {
	mu     sync.Mutex
	url    string
	loaded bool
	err    string
	draft  string
}

func (a *app) ensureAppleCloudBackend() cloudMeshBackend {
	a.cloudMesh.mu.Lock()
	b := a.cloudMesh.backend
	a.cloudMesh.mu.Unlock()
	if b != nil {
		return b
	}
	a.cloudMesh.backendInitOnce.Do(func() {
		svc, err := applecloud.NewService()
		a.cloudMesh.mu.Lock()
		defer a.cloudMesh.mu.Unlock()
		if a.cloudMesh.backend != nil {
			return
		}
		if err != nil {
			state := "unsupported"
			detail := err.Error()
			if errors.Is(err, errors.ErrUnsupported) {
				detail = ""
			}
			a.cloudMesh.status = applecloud.AccountStatus{State: state, ContainerID: "iCloud.app.kong", Detail: detail}
			return
		}
		a.cloudMesh.backend = svc
	})
	a.cloudMesh.mu.Lock()
	defer a.cloudMesh.mu.Unlock()
	return a.cloudMesh.backend
}

func (a *app) startAppleCloudRuntime() {
	a.cloudMesh.mu.Lock()
	a.cloudMesh.started = true
	a.cloudMesh.autoEnroll = true
	prevActiveOff := a.cloudMesh.activeOff
	a.cloudMesh.activeOff = nil
	a.cloudMesh.lastActiveWake = time.Now()
	a.cloudMesh.mu.Unlock()
	if prevActiveOff != nil {
		prevActiveOff()
	}
	if !platformDesktop {
		a.loadDeviceRelayURLAsync()
	}
	// On iOS (and macOS), returning from background or lock screen can leave
	// suspended QUIC/WebSocket sockets stale while iCloud KVS updates wait to
	// be pulled. Refresh cloud mesh state and trigger mobile path recovery on
	// foreground activation with a lightweight debounce.
	activeOff := mygo.App.OnDidBecomeActive(func() {
		if a == nil || a.allowQuit {
			return
		}
		a.cloudMesh.mu.Lock()
		if !a.cloudMesh.started || time.Since(a.cloudMesh.lastActiveWake) < 1500*time.Millisecond {
			a.cloudMesh.mu.Unlock()
			return
		}
		a.cloudMesh.lastActiveWake = time.Now()
		a.cloudMesh.mu.Unlock()
		a.triggerCloudMeshSyncAndPublish()
		if !platformDesktop {
			a.onMobileConnectionWake("did_become_active")
		}
	})
	a.cloudMesh.mu.Lock()
	if a.cloudMesh.started {
		a.cloudMesh.activeOff = activeOff
	} else {
		a.cloudMesh.mu.Unlock()
		activeOff()
		return
	}
	a.cloudMesh.mu.Unlock()

	svc := a.ensureAppleCloudBackend()
	if svc != nil {
		watchCtx, cancel := context.WithCancel(context.Background())
		a.cloudMesh.mu.Lock()
		if a.cloudMesh.watchCancel != nil {
			a.cloudMesh.watchCancel()
		}
		a.cloudMesh.watchCancel = cancel
		a.cloudMesh.mu.Unlock()

		go func() {
			for sig, err := range svc.WatchNetwork(watchCtx) {
				if watchCtx.Err() != nil {
					return
				}
				if err != nil {
					return
				}
				if sig != "icloud-kvs-change" && sig != "icloud-ck-change" {
					a.notifyNetworkPathChanged()
				}
				if sig == "icloud-ck-change" {
					a.syncLocalServerCloudMeshSecretsAsync()
				}
				a.triggerCloudMeshSync()
			}
		}()
	}
	a.triggerCloudMeshSync()
}

func (a *app) stopAppleCloudRuntime() {
	a.cloudMesh.mu.Lock()
	a.cloudMesh.started = false
	cancel := a.cloudMesh.watchCancel
	a.cloudMesh.watchCancel = nil
	activeOff := a.cloudMesh.activeOff
	a.cloudMesh.activeOff = nil
	pendingTimer := a.cloudMesh.pendingCredTimer
	a.cloudMesh.pendingCredTimer = nil
	a.cloudMesh.pendingCredAttempts = 0
	a.cloudMesh.mu.Unlock()
	if pendingTimer != nil {
		pendingTimer.Stop()
	}
	if activeOff != nil {
		activeOff()
	}
	if cancel != nil {
		cancel()
	}
}

func (a *app) appleCloudStatusSnapshot() (applecloud.AccountStatus, bool, time.Time, string) {
	a.cloudMesh.mu.Lock()
	defer a.cloudMesh.mu.Unlock()
	return a.cloudMesh.status, a.cloudMesh.syncing, a.cloudMesh.lastSyncAt, a.cloudMesh.lastErr
}

func (a *app) hasPendingICloudCredentials() bool {
	for _, rec := range a.remoteHostsSnapshot() {
		if !rec.Disabled && waitingForICloudCredential(rec) {
			return true
		}
	}
	return false
}

// reconcilePendingCloudCredentialRetry runs a bounded backoff sync ONLY while
// at least one enabled iCloud-imported host is still waiting for its encrypted
// pairing grant (e.g. if iOS NSUbiquitousKeyValueStore coalesces or delays
// didChangeExternallyNotification). When no host is waiting, zero timers run.
func (a *app) reconcilePendingCloudCredentialRetry() {
	if a == nil {
		return
	}
	waiting := !a.allowQuit && a.hasPendingICloudCredentials()
	a.cloudMesh.mu.Lock()
	if !waiting || !a.cloudMesh.started || a.cloudMesh.status.State != "available" {
		timer := a.cloudMesh.pendingCredTimer
		a.cloudMesh.pendingCredTimer = nil
		if !waiting {
			a.cloudMesh.pendingCredAttempts = 0
		}
		a.cloudMesh.mu.Unlock()
		if timer != nil {
			timer.Stop()
		}
		return
	}
	if a.cloudMesh.pendingCredTimer != nil || a.cloudMesh.pendingCredAttempts >= maxPendingCloudCredentialRetries {
		a.cloudMesh.mu.Unlock()
		return
	}
	attempt := a.cloudMesh.pendingCredAttempts
	a.cloudMesh.pendingCredAttempts++
	backoffFn := a.cloudMesh.pendingCredBackoff
	if backoffFn == nil {
		backoffFn = pendingCloudCredentialBackoff
	}
	delay := backoffFn(attempt)
	if delay <= 0 {
		delay = time.Millisecond
	}
	var timer *time.Timer
	timer = time.AfterFunc(delay, func() {
		a.cloudMesh.mu.Lock()
		if a.cloudMesh.pendingCredTimer == timer {
			a.cloudMesh.pendingCredTimer = nil
		}
		a.cloudMesh.mu.Unlock()
		a.triggerCloudMeshSyncInternal(false)
	})
	a.cloudMesh.pendingCredTimer = timer
	a.cloudMesh.mu.Unlock()
}

func (a *app) triggerCloudMeshSync() {
	a.triggerCloudMeshSyncInternal(true)
}

func (a *app) syncLocalServerCloudMeshAsync() {
	if a == nil || a.allowQuit || !platformDesktop || !a.server.connected || a.server.client == nil {
		return
	}
	cli := a.server.client
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = cli.SyncICloudMesh(ctx)
	}()
}

func (a *app) syncLocalServerCloudMeshSecretsAsync() {
	if a == nil || a.allowQuit || !platformDesktop || !a.server.connected || a.server.client == nil {
		return
	}
	cli := a.server.client
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = cli.SyncICloudMeshSecrets(ctx)
	}()
}

// triggerCloudMeshSyncAndPublish wakes the local kongd registrar to republish
// this Mac's host card and pending grants right away while also pulling peer
// updates in the UI.
func (a *app) triggerCloudMeshSyncAndPublish() {
	a.syncLocalServerCloudMeshAsync()
	a.triggerCloudMeshSync()
}

func (a *app) triggerCloudMeshSyncInternal(resetPendingRetry bool) {
	if a == nil || a.allowQuit {
		return
	}
	a.cloudMesh.mu.Lock()
	var oldTimer *time.Timer
	if resetPendingRetry {
		a.cloudMesh.pendingCredAttempts = 0
		oldTimer = a.cloudMesh.pendingCredTimer
		a.cloudMesh.pendingCredTimer = nil
	}
	if a.cloudMesh.syncing {
		a.cloudMesh.syncQueued = true
		a.cloudMesh.mu.Unlock()
		if oldTimer != nil {
			oldTimer.Stop()
		}
		return
	}
	a.cloudMesh.syncing = true
	a.cloudMesh.syncQueued = false
	a.cloudMesh.mu.Unlock()
	if oldTimer != nil {
		oldTimer.Stop()
	}

	go func() {
		for {
			ctx, cancel := context.WithTimeout(context.Background(), cloudSyncTimeout)
			a.syncAppleCloudOnce(ctx)
			cancel()

			a.cloudMesh.mu.Lock()
			again := a.cloudMesh.syncQueued && !a.allowQuit
			hadErr := a.cloudMesh.lastErr != ""
			var backoff time.Duration
			if hadErr {
				a.cloudMesh.consecutiveErrs++
				backoffFn := a.cloudMesh.errorBackoff
				if backoffFn == nil {
					backoffFn = cloudSyncErrorBackoff
				}
				backoff = backoffFn(a.cloudMesh.consecutiveErrs)
			} else {
				a.cloudMesh.consecutiveErrs = 0
			}
			a.cloudMesh.syncQueued = false
			if !again {
				a.cloudMesh.syncing = false
				a.cloudMesh.mu.Unlock()
				break
			}
			a.cloudMesh.mu.Unlock()
			if hadErr && backoff > 0 {
				time.Sleep(backoff)
			}
		}
		a.reconcilePendingCloudCredentialRetry()
		a.postHubUIUpdate(func() {
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) refreshHubPairedClients(ctx context.Context, cli *kongd.Client) {
	if cli == nil {
		return
	}
	list, err := cli.ListPairedClients(ctx)
	if err != nil {
		return
	}
	a.postHubUIUpdate(func() {
		a.hub.mu.Lock()
		a.hub.pairedClients = list
		a.hub.mu.Unlock()
	})
}

func (a *app) ensureICloudMeshToken(ctx context.Context, cli *kongd.Client) (string, bool, error) {
	if cli == nil {
		return "", false, errors.New("local server client unavailable")
	}
	tok, _, err := cli.EnsureICloudMeshClient(ctx, "")
	if err != nil {
		return "", false, err
	}
	if tok == "" {
		return "", false, errors.New("iCloud Mesh credential token is unavailable")
	}
	a.refreshHubPairedClients(ctx, cli)
	return tok, false, nil
}

func (a *app) resolveCloudDeviceName(ctx context.Context, svc cloudMeshBackend) string {
	a.cloudMesh.mu.Lock()
	cached := strings.TrimSpace(a.cloudMesh.localDeviceName)
	a.cloudMesh.mu.Unlock()
	if cached == "" {
		if namer, ok := svc.(cloudMeshDeviceNamer); ok && namer != nil {
			if name, err := namer.DeviceName(ctx); err == nil {
				name = strings.TrimSpace(name)
				if name != "" {
					a.cloudMesh.mu.Lock()
					a.cloudMesh.localDeviceName = name
					a.cloudMesh.mu.Unlock()
				}
			}
		}
	}
	return a.remoteClientLabel()
}

func (a *app) formatCloudMeshError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return a.msg().ServerICloudTemporarilyUnavailable()
	}
	return err.Error()
}

func (a *app) syncAppleCloudOnce(ctx context.Context) {
	a.syncAppleCloudOnceWithStore(ctx, a.remoteHostStore())
}

func (a *app) syncAppleCloudOnceWithStore(ctx context.Context, store remoteHostStore) {
	svc := a.ensureAppleCloudBackend()
	if svc == nil {
		return
	}
	_ = a.resolveCloudDeviceName(ctx, svc)
	acct, err := svc.Status(ctx)
	a.cloudMesh.mu.Lock()
	if err != nil {
		a.cloudMesh.lastErr = a.formatCloudMeshError(err)
		if a.cloudMesh.status.State == "" {
			a.cloudMesh.status = applecloud.AccountStatus{State: "unsupported", ContainerID: "iCloud.app.kong"}
		}
		a.cloudMesh.mu.Unlock()
		return
	}
	a.cloudMesh.status = acct
	a.cloudMesh.mu.Unlock()
	if acct.State != "available" {
		if acct.State == "signed_out" {
			a.clearCloudAccountAccess(ctx, store)
		}
		a.cloudMesh.mu.Lock()
		a.cloudMesh.lastErr = ""
		a.cloudMesh.mu.Unlock()
		return
	}
	scope := strings.TrimSpace(acct.AccountScope)
	if scope == "" {
		a.cloudMesh.mu.Lock()
		a.cloudMesh.lastErr = "iCloud account scope is unavailable"
		a.cloudMesh.mu.Unlock()
		return
	}
	if latest, changed, clearErr := a.clearStaleCloudAccountCredentials(ctx, store, scope); clearErr != nil {
		a.cloudMesh.mu.Lock()
		a.cloudMesh.lastErr = a.formatCloudMeshError(clearErr)
		a.cloudMesh.mu.Unlock()
		return
	} else if changed {
		a.postHubUIUpdate(func() {
			a.applyHostsListOutput(latest)
		})
	}
	a.setCloudAccountScope(scope)
	a.cloudMesh.mu.Lock()
	needCacheLoad := !a.cloudMesh.cacheLoaded
	a.cloudMesh.mu.Unlock()
	if needCacheLoad {
		a.loadCloudRegistryCache(scope)
	}

	var opErr error
	var latestHosts kongd.HostsListOutput
	hasLatestHosts := false
	meshIdentity := a.ensureCloudMeshIdentity()
	if meshIdentity == "" {
		a.cloudMesh.mu.Lock()
		a.cloudMesh.lastErr = "local mesh identity is unavailable"
		a.cloudMesh.mu.Unlock()
		return
	}
	// Refresh public cards first. Credentials are only requested for hosts this
	// device has explicitly imported and after the current card fingerprint is
	// known.
	publicPeers, fetchErr := svc.FetchPeerHosts(ctx, meshIdentity, nil)
	if fetchErr != nil {
		if opErr == nil {
			opErr = fetchErr
		}
	} else {
		a.replaceCloudRegistry(publicPeers)
		if store != nil {
			localCtx, localCancel := cloudLocalStoreContext(ctx)
			latest, changed, syncErr := a.applyCloudRegistryToImportedHosts(localCtx, store)
			localCancel()
			if syncErr == nil {
				latestHosts = latest
				hasLatestHosts = true
			} else if opErr == nil {
				opErr = syncErr
			}
			if changed {
				a.postHubUIUpdate(func() {
					a.applyHostsListOutput(latest)
				})
			}
		}
	}

	if store != nil && opErr == nil && ctx.Err() == nil {
		localCtx, localCancel := cloudLocalStoreContext(ctx)
		requestedIDs := a.cloudCredentialRequestIDsFromHosts(localCtx, store, latestHosts, hasLatestHosts)
		localCancel()
		if len(requestedIDs) > 0 {
			toRequest := a.filterCloudCredentialRequestsNeeded(requestedIDs, latestHosts.Hosts)
			if len(toRequest) > 0 && ctx.Err() == nil {
				deviceLabel := a.resolveCloudDeviceName(ctx, svc)
				var reqMu sync.Mutex
				var wg sync.WaitGroup
				for _, target := range toRequest {
					wg.Add(1)
					go func(t cloudCredentialTarget) {
						defer wg.Done()
						if err := svc.RequestPeerCredential(
							ctx,
							meshIdentity,
							t.HostID,
							t.TLSFingerprint,
							deviceLabel,
						); err != nil {
							reqMu.Lock()
							if opErr == nil {
								opErr = err
							}
							reqMu.Unlock()
							return
						}
						a.markCloudCredentialRequested(t.HostID, t.TLSFingerprint)
					}(target)
				}
				wg.Wait()
			}
			if ctx.Err() == nil {
				ids := make([]string, 0, len(requestedIDs))
				for _, target := range requestedIDs {
					ids = append(ids, target.HostID)
				}
				if peers, fErr := svc.FetchPeerHosts(ctx, meshIdentity, ids); fErr != nil {
					if opErr == nil {
						opErr = fErr
					}
				} else {
					a.replaceCloudRegistry(peers)
					localCtx, localCancel := cloudLocalStoreContext(ctx)
					latest, changed, syncErr := a.applyCloudRegistryToImportedHosts(localCtx, store)
					localCancel()
					if syncErr != nil {
						if opErr == nil {
							opErr = syncErr
						}
					} else {
						latestHosts = latest
						hasLatestHosts = true
						if changed {
							a.postHubUIUpdate(func() {
								a.applyHostsListOutput(latest)
							})
						}
					}
				}
			}
			// For any imported iCloud host still waiting for a bearer token, ask the
			// peer directly over LAN / Tailscale / Iroh P2P to verify our CloudKit
			// credential request and return the HPKE-encrypted grant immediately.
			if hasLatestHosts {
				for _, target := range requestedIDs {
					if hostRecordNeedsICloudCredential(latestHosts.Hosts, target.HostID) {
						a.startDirectICloudCredentialExchangeAsync(store, svc, meshIdentity, target.HostID)
					}
				}
			}
		}
	}

	a.cloudMesh.mu.Lock()
	a.cloudMesh.lastSyncAt = time.Now()
	if opErr != nil {
		a.cloudMesh.lastErr = a.formatCloudMeshError(opErr)
	} else {
		a.cloudMesh.lastErr = ""
	}
	a.cloudMesh.mu.Unlock()
	a.syncPersonalIrohRelaysWithCloud(ctx, svc)
	a.syncDiscoveredHostsWithCloudRegistry()
	a.reconcilePendingCloudCredentialRetry()
}

type cloudCredentialTarget struct {
	HostID         string
	TLSFingerprint string
}

func cloudLocalStoreContext(parent context.Context) (context.Context, context.CancelFunc) {
	if parent != nil && errors.Is(parent.Err(), context.Canceled) {
		return parent, func() {}
	}
	return context.WithTimeout(context.Background(), cloudLocalStoreTimeout)
}

func (a *app) cloudCredentialRequestIDs(
	ctx context.Context,
	store remoteHostStore,
) []cloudCredentialTarget {
	return a.cloudCredentialRequestIDsFromHosts(ctx, store, kongd.HostsListOutput{}, false)
}

func (a *app) cloudCredentialRequestIDsFromHosts(
	ctx context.Context,
	store remoteHostStore,
	cached kongd.HostsListOutput,
	hasCached bool,
) []cloudCredentialTarget {
	if store == nil && !hasCached {
		return nil
	}
	listed := cached
	if !hasCached {
		var err error
		listed, err = store.ListHosts(ctx)
		if err != nil {
			return nil
		}
	}
	current := make(map[string]cloudRegistryHost)
	for _, host := range activeCloudRegistryHosts(a.cloudRegistrySnapshot(), time.Now()) {
		current[host.HostID] = host
	}
	var out []cloudCredentialTarget
	for _, rec := range listed.Hosts {
		if !rec.RegistryManaged {
			continue
		}
		host, ok := current[strings.TrimSpace(rec.HostID)]
		if !ok {
			continue
		}
		fingerprint, ok := kongd.NormalizeTLSFingerprint(host.TLSFingerprint)
		if !ok || fingerprint == "" {
			continue
		}
		out = append(out, cloudCredentialTarget{
			HostID:         host.HostID,
			TLSFingerprint: fingerprint,
		})
	}
	return out
}

func cloudCredentialRequestKey(hostID, fingerprint string) string {
	return strings.TrimSpace(hostID) + "|" + strings.TrimSpace(fingerprint)
}

func (a *app) filterCloudCredentialRequestsNeeded(
	targets []cloudCredentialTarget,
	hosts []kongd.HostRecord,
) []cloudCredentialTarget {
	if len(targets) == 0 {
		return nil
	}
	byID := make(map[string]kongd.HostRecord, len(hosts))
	for _, rec := range hosts {
		if hid := strings.TrimSpace(rec.HostID); hid != "" {
			byID[hid] = rec
		}
	}
	now := time.Now()
	a.cloudMesh.mu.Lock()
	defer a.cloudMesh.mu.Unlock()
	var needed []cloudCredentialTarget
	for _, target := range targets {
		rec, hasRec := byID[strings.TrimSpace(target.HostID)]
		// Always submit a credential request if the host still has no token, or if
		// its TLS fingerprint changed, or if we haven't refreshed the request recently.
		needsCred := !hasRec || waitingForICloudCredential(rec) ||
			strings.TrimSpace(rec.TLSFingerprint) != strings.TrimSpace(target.TLSFingerprint)
		if !needsCred && a.cloudMesh.credRequestSentAt != nil {
			if last, ok := a.cloudMesh.credRequestSentAt[cloudCredentialRequestKey(target.HostID, target.TLSFingerprint)]; ok &&
				now.Sub(last) < cloudCredentialRequestMinInterval {
				continue
			}
		}
		needed = append(needed, target)
	}
	return needed
}

func (a *app) markCloudCredentialRequested(hostID, fingerprint string) {
	key := cloudCredentialRequestKey(hostID, fingerprint)
	a.cloudMesh.mu.Lock()
	if a.cloudMesh.credRequestSentAt == nil {
		a.cloudMesh.credRequestSentAt = make(map[string]time.Time)
	}
	a.cloudMesh.credRequestSentAt[key] = time.Now()
	a.cloudMesh.mu.Unlock()
}

func hostRecordNeedsICloudCredential(hosts []kongd.HostRecord, targetHostID string) bool {
	targetHostID = strings.TrimSpace(targetHostID)
	if targetHostID == "" {
		return false
	}
	for _, rec := range hosts {
		if strings.TrimSpace(rec.HostID) == targetHostID &&
			!rec.Disabled && waitingForICloudCredential(rec) {
			return true
		}
	}
	return false
}

func (a *app) requestCloudCredential(targetHostID, fingerprint string) {
	svc := a.ensureAppleCloudBackend()
	meshIdentity := a.ensureCloudMeshIdentity()
	targetHostID = strings.TrimSpace(targetHostID)
	fingerprint = strings.TrimSpace(fingerprint)
	if svc == nil || meshIdentity == "" || targetHostID == "" || fingerprint == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		deviceLabel := a.resolveCloudDeviceName(ctx, svc)
		if err := svc.RequestPeerCredential(
			ctx,
			meshIdentity,
			targetHostID,
			fingerprint,
			deviceLabel,
		); err != nil {
			a.cloudMesh.mu.Lock()
			a.cloudMesh.lastErr = err.Error()
			a.cloudMesh.mu.Unlock()
			a.postHubUIUpdate(func() {
				a.invalidateAllWindows()
			})
			return
		}
		if store := a.remoteHostStore(); store != nil {
			a.startDirectICloudCredentialExchangeAsync(store, svc, meshIdentity, targetHostID)
		}
		a.triggerCloudMeshSync()
	}()
}

func (a *app) startDirectICloudCredentialExchangeAsync(
	store remoteHostStore,
	svc cloudMeshBackend,
	meshIdentity string,
	targetHostID string,
) {
	targetHostID = strings.TrimSpace(targetHostID)
	if a == nil || a.allowQuit || store == nil || svc == nil || targetHostID == "" {
		return
	}
	if _, ok := svc.(cloudMeshGrantOpener); !ok {
		return
	}
	a.cloudMesh.mu.Lock()
	if a.cloudMesh.directExchanging == nil {
		a.cloudMesh.directExchanging = make(map[string]bool)
	}
	if a.cloudMesh.directExchanging[targetHostID] {
		a.cloudMesh.mu.Unlock()
		return
	}
	a.cloudMesh.directExchanging[targetHostID] = true
	a.cloudMesh.mu.Unlock()

	go func() {
		defer func() {
			a.cloudMesh.mu.Lock()
			delete(a.cloudMesh.directExchanging, targetHostID)
			a.cloudMesh.mu.Unlock()
		}()
		exCtx, cancel := context.WithTimeout(context.Background(), kongd.IrohP2PDialTimeout+5*time.Second)
		defer cancel()
		_ = a.tryDirectICloudCredentialExchange(exCtx, store, svc, meshIdentity, targetHostID)
	}()
}

func (a *app) hostNeedsICloudCredential(ctx context.Context, store remoteHostStore, targetHostID string) bool {
	if store == nil || strings.TrimSpace(targetHostID) == "" {
		return false
	}
	listed, err := store.ListHosts(ctx)
	if err != nil {
		return false
	}
	for _, rec := range listed.Hosts {
		if strings.TrimSpace(rec.HostID) == strings.TrimSpace(targetHostID) &&
			!rec.Disabled && waitingForICloudCredential(rec) {
			return true
		}
	}
	return false
}

// tryDirectICloudCredentialExchange asks the peer directly over LAN, Tailscale,
// or Iroh P2P to verify this device's signed CloudKit Private DB request and
// return the HPKE-encrypted grant in the HTTP response (1-2s first-time pairing).
func (a *app) tryDirectICloudCredentialExchange(
	ctx context.Context,
	store remoteHostStore,
	svc cloudMeshBackend,
	meshIdentity string,
	targetHostID string,
) bool {
	opener, ok := svc.(cloudMeshGrantOpener)
	if !ok || opener == nil || store == nil {
		return false
	}
	targetHostID = strings.TrimSpace(targetHostID)
	var host cloudRegistryHost
	found := false
	for _, h := range activeCloudRegistryHosts(a.cloudRegistrySnapshot(), time.Now()) {
		if h.HostID == targetHostID {
			host = h
			found = true
			break
		}
	}
	if !found || len(host.Endpoints) == 0 || host.TLSFingerprint == "" || host.DevicePublicKey == "" {
		return false
	}
	a.cloudMesh.mu.Lock()
	accountScope := strings.TrimSpace(a.cloudMesh.accountScope)
	a.cloudMesh.mu.Unlock()
	if accountScope == "" {
		return false
	}

	exCtx, cancel := context.WithTimeout(ctx, kongd.IrohP2PDialTimeout)
	defer cancel()
	deviceLabel := a.resolveCloudDeviceName(exCtx, svc)
	grantJSON, err := kongd.ExchangeICloudCredentialGrant(
		exCtx,
		host.Endpoints,
		host.TLSFingerprint,
		host.IrohRelayURL,
		meshIdentity,
		host.HostID,
		deviceLabel,
	)
	if err != nil || strings.TrimSpace(grantJSON) == "" {
		return false
	}
	cred, err := opener.OpenPeerCredentialGrant(
		exCtx,
		meshIdentity,
		host.HostID,
		host.DevicePublicKey,
		host.TLSFingerprint,
		grantJSON,
	)
	if err != nil || strings.TrimSpace(cred.Token) == "" {
		return false
	}

	listed, err := store.ListHosts(exCtx)
	if err != nil {
		return false
	}
	applied := false
	latest := listed
	for _, rec := range listed.Hosts {
		if !rec.RegistryManaged || strings.TrimSpace(rec.HostID) != host.HostID {
			continue
		}
		updated := kongd.HostRecord{
			ID:                             rec.ID,
			Label:                          rec.Label,
			Endpoints:                      slices.Clone(host.Endpoints),
			HostID:                         rec.HostID,
			TLSFingerprint:                 host.TLSFingerprint,
			IrohRelayURL:                   host.IrohRelayURL,
			IrohDirectAddrs:                slices.Clone(host.IrohDirectAddrs),
			Icon:                           rec.Icon,
			SSHAgent:                       host.SSHAgent,
			Disabled:                       rec.Disabled,
			Source:                         "icloud",
			RegistryManaged:                true,
			RegistryAccount:                accountScope,
			TransportSelections:            slices.Clone(rec.TransportSelections),
			Token:                          strings.TrimSpace(cred.Token),
			RelayURL:                       strings.TrimSpace(cred.RelayURL),
			RegistryCredentialVersion:      strings.TrimSpace(cred.CredentialVersion),
			RegistryCredentialIssuedAtUnix: cred.CredentialIssuedAtUnix,
		}
		out, putErr := store.ApplyRegistryHost(exCtx, updated, host.SupportsRelay)
		if putErr == nil && out.Changed {
			latest = kongd.HostsListOutput{Hosts: out.Hosts, Hash: out.Hash}
			applied = true
		}
	}
	if applied {
		a.postHubUIUpdate(func() {
			a.applyHostsListOutput(latest)
		})
	}
	return applied
}

func (a *app) revokeCloudCredentialRequest(targetHostID string) {
	svc := a.ensureAppleCloudBackend()
	meshIdentity := a.ensureCloudMeshIdentity()
	targetHostID = strings.TrimSpace(targetHostID)
	if svc == nil || meshIdentity == "" || targetHostID == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		_ = svc.RevokePeerCredentialRequest(ctx, meshIdentity, targetHostID)
	}()
}

func (a *app) cloudMeshIdentityPath() string {
	if dir := strings.TrimSpace(a.server.cfg.StateDir); dir != "" {
		return filepath.Join(dir, "icloud-mesh-identity")
	}
	if prefs := strings.TrimSpace(preferencesPath()); prefs != "" {
		return filepath.Join(filepath.Dir(prefs), "icloud-mesh-identity")
	}
	return ""
}

func (a *app) ensureCloudMeshIdentity() string {
	a.cloudMesh.mu.Lock()
	defer a.cloudMesh.mu.Unlock()
	if identity := strings.TrimSpace(a.cloudMesh.meshIdentity); identity != "" {
		return identity
	}
	path := a.cloudMeshIdentityPath()
	if path != "" {
		if data, err := os.ReadFile(path); err == nil {
			if identity := validCloudMeshIdentity(string(data)); identity != "" {
				a.cloudMesh.meshIdentity = identity
				return identity
			}
		}
		var raw [16]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return ""
		}
		identity := "client:" + hex.EncodeToString(raw[:])
		if err := os.MkdirAll(filepath.Dir(path), 0700); err == nil {
			tmp := path + ".tmp"
			if os.WriteFile(tmp, []byte(identity+"\n"), 0600) == nil &&
				os.Rename(tmp, path) == nil {
				a.cloudMesh.meshIdentity = identity
				return identity
			}
		}
		return ""
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return ""
	}
	identity := "client:" + hex.EncodeToString(raw[:])
	a.cloudMesh.meshIdentity = identity
	return identity
}

func validCloudMeshIdentity(raw string) string {
	identity := strings.TrimSpace(raw)
	const prefix = "client:"
	if !strings.HasPrefix(identity, prefix) {
		return ""
	}
	digest := strings.TrimPrefix(identity, prefix)
	if len(digest) != 32 {
		return ""
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return ""
	}
	return identity
}

func (a *app) cloudRegistryCachePath() string {
	if dir := strings.TrimSpace(a.server.cfg.StateDir); dir != "" {
		return filepath.Join(dir, "icloud-registry.json")
	}
	if prefs := strings.TrimSpace(preferencesPath()); prefs != "" {
		return filepath.Join(filepath.Dir(prefs), "icloud-registry.json")
	}
	return ""
}

func (a *app) setCloudAccountScope(scope string) {
	scope = strings.TrimSpace(scope)
	a.cloudMesh.mu.Lock()
	if a.cloudMesh.accountScope == scope {
		a.cloudMesh.mu.Unlock()
		return
	}
	a.cloudMesh.accountScope = scope
	a.cloudMesh.registry = nil
	a.cloudMesh.autoEnrollOptOut = nil
	a.cloudMesh.cacheLoaded = false
	a.cloudMesh.credRequestSentAt = nil
	a.cloudMesh.mu.Unlock()
}

func (a *app) markCloudAutoEnrollOptOut(hostID string) {
	hid := strings.TrimSpace(hostID)
	if a == nil || hid == "" {
		return
	}
	a.cloudMesh.mu.Lock()
	if a.cloudMesh.autoEnrollOptOut == nil {
		a.cloudMesh.autoEnrollOptOut = make(map[string]struct{})
	}
	if _, exists := a.cloudMesh.autoEnrollOptOut[hid]; exists {
		a.cloudMesh.mu.Unlock()
		return
	}
	a.cloudMesh.autoEnrollOptOut[hid] = struct{}{}
	hosts := slices.Clone(a.cloudMesh.registry)
	scope := a.cloudMesh.accountScope
	a.cloudMesh.mu.Unlock()
	if strings.TrimSpace(scope) != "" {
		a.persistCloudRegistry(hosts)
	}
}

func (a *app) clearCloudAutoEnrollOptOut(hostID string) {
	hid := strings.TrimSpace(hostID)
	if a == nil || hid == "" {
		return
	}
	a.cloudMesh.mu.Lock()
	if a.cloudMesh.autoEnrollOptOut == nil {
		a.cloudMesh.mu.Unlock()
		return
	}
	if _, exists := a.cloudMesh.autoEnrollOptOut[hid]; !exists {
		a.cloudMesh.mu.Unlock()
		return
	}
	delete(a.cloudMesh.autoEnrollOptOut, hid)
	hosts := slices.Clone(a.cloudMesh.registry)
	scope := a.cloudMesh.accountScope
	a.cloudMesh.mu.Unlock()
	if strings.TrimSpace(scope) != "" {
		a.persistCloudRegistry(hosts)
	}
}

func (a *app) isCloudAutoEnrollOptOut(hostID string) bool {
	hid := strings.TrimSpace(hostID)
	if a == nil || hid == "" {
		return false
	}
	a.cloudMesh.mu.Lock()
	_, optedOut := a.cloudMesh.autoEnrollOptOut[hid]
	a.cloudMesh.mu.Unlock()
	return optedOut
}

func (a *app) clearCloudAccountAccess(ctx context.Context, store remoteHostStore) {
	a.setCloudAccountScope("")
	a.cloudMesh.mu.Lock()
	a.cloudMesh.registry = nil
	a.cloudMesh.autoEnrollOptOut = nil
	a.cloudMesh.cacheLoaded = false
	a.cloudMesh.mu.Unlock()
	a.persistCloudRegistry(nil)
	a.syncDiscoveredHostsWithCloudRegistry()
	if store == nil {
		return
	}
	latest, changed, err := a.clearImportedCloudCredentials(ctx, store, cloudAccountSignedOut)
	if err == nil && changed {
		a.postHubUIUpdate(func() {
			a.applyHostsListOutput(latest)
		})
	}
}

func (a *app) clearImportedCloudCredentials(
	ctx context.Context,
	store remoteHostStore,
	registryAccount string,
) (kongd.HostsListOutput, bool, error) {
	listed, err := store.ListHosts(ctx)
	if err != nil {
		return kongd.HostsListOutput{}, false, err
	}
	latest := listed
	changed := false
	for _, rec := range listed.Hosts {
		if !rec.RegistryManaged {
			continue
		}
		updated := rec
		updated.RegistryAccount = strings.TrimSpace(registryAccount)
		updated.Token = ""
		updated.RelayURL = ""
		updated.RegistryCredentialVersion = ""
		updated.RegistryCredentialIssuedAtUnix = 0
		out, putErr := store.ApplyRegistryHost(ctx, updated, false)
		if putErr != nil {
			return latest, changed, putErr
		}
		if out.Changed {
			latest = kongd.HostsListOutput{Hosts: out.Hosts, Hash: out.Hash}
			changed = true
		}
	}
	return latest, changed, nil
}

func (a *app) clearStaleCloudAccountCredentials(
	ctx context.Context,
	store remoteHostStore,
	registryAccount string,
) (kongd.HostsListOutput, bool, error) {
	if store == nil {
		return kongd.HostsListOutput{}, false, nil
	}
	listed, err := store.ListHosts(ctx)
	if err != nil {
		return kongd.HostsListOutput{}, false, err
	}
	registryAccount = strings.TrimSpace(registryAccount)
	latest := listed
	changed := false
	for _, rec := range listed.Hosts {
		if !rec.RegistryManaged || strings.TrimSpace(rec.RegistryAccount) == registryAccount {
			continue
		}
		updated := rec
		updated.RegistryAccount = registryAccount
		updated.Token = ""
		updated.RelayURL = ""
		updated.RegistryCredentialVersion = ""
		updated.RegistryCredentialIssuedAtUnix = 0
		out, putErr := store.ApplyRegistryHost(ctx, updated, false)
		if putErr != nil {
			return latest, changed, putErr
		}
		if out.Changed {
			latest = kongd.HostsListOutput{Hosts: out.Hosts, Hash: out.Hash}
			changed = true
		}
	}
	return latest, changed, nil
}

func (a *app) loadCloudRegistryCache(scope string) {
	path := a.cloudRegistryCachePath()
	if path == "" {
		return
	}
	scope = strings.TrimSpace(scope)
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var cached cloudRegistryCacheFile
	if json.Unmarshal(data, &cached) != nil ||
		cached.Version != cloudRegistryCacheVersion ||
		cached.AccountScope != scope {
		return
	}
	hosts := normalizeCloudRegistry(cached.Hosts, "")
	a.cloudMesh.mu.Lock()
	if a.cloudMesh.accountScope != scope || a.cloudMesh.cacheLoaded {
		a.cloudMesh.mu.Unlock()
		return
	}
	if len(a.cloudMesh.registry) == 0 {
		a.cloudMesh.registry = hosts
	}
	if len(cached.OptOutHostIDs) > 0 {
		if a.cloudMesh.autoEnrollOptOut == nil {
			a.cloudMesh.autoEnrollOptOut = make(map[string]struct{}, len(cached.OptOutHostIDs))
		}
		for _, hid := range cached.OptOutHostIDs {
			if trimmed := strings.TrimSpace(hid); trimmed != "" {
				a.cloudMesh.autoEnrollOptOut[trimmed] = struct{}{}
			}
		}
	}
	a.cloudMesh.cacheLoaded = true
	a.cloudMesh.mu.Unlock()
}

func (a *app) replaceCloudRegistry(peers []applecloud.CloudPeerHost) {
	localHID := strings.TrimSpace(a.server.status.HostID)
	hosts := make([]cloudRegistryHost, 0, len(peers))
	for _, peer := range peers {
		if peer.Card.SchemaVersion != applecloud.CurrentHostCardSchemaVersion {
			continue
		}
		host := cloudRegistryHost{
			SchemaVersion:          peer.Card.SchemaVersion,
			HostID:                 strings.TrimSpace(peer.Card.HostID),
			Label:                  strings.TrimSpace(peer.Card.Label),
			Endpoints:              normalizeCloudEndpoints(peer.Card.Endpoints),
			TLSFingerprint:         strings.TrimSpace(peer.Card.TLSFingerprint),
			DevicePublicKey:        strings.TrimSpace(peer.Card.DevicePublicKey),
			SSHAgent:               strings.TrimSpace(peer.Card.SSHAgent),
			Platform:               strings.TrimSpace(peer.Card.Platform),
			UpdatedAtUnix:          peer.Card.UpdatedAtUnix,
			LeaseExpiresAtUnix:     peer.Card.LeaseExpiresAtUnix,
			SupportsRelay:          peer.Card.SupportsRelay,
			IrohRelayURL:           strings.TrimSpace(peer.Card.IrohRelayURL),
			IrohDirectAddrs:        normalizeCloudEndpoints(peer.Card.IrohDirectAddrs),
			CapabilitiesJSON:       strings.TrimSpace(peer.Card.CapabilitiesJSON),
			Token:                  strings.TrimSpace(peer.Token),
			RelayURL:               strings.TrimSpace(peer.RelayURL),
			CredentialVersion:      strings.TrimSpace(peer.CredentialVersion),
			CredentialIssuedAtUnix: peer.CredentialIssuedAtUnix,
		}
		if host.HostID == "" {
			continue
		}
		hosts = append(hosts, host)
	}
	hosts = normalizeCloudRegistry(hosts, localHID)
	a.cloudMesh.mu.Lock()
	a.cloudMesh.registry = hosts
	a.cloudMesh.cacheLoaded = true
	a.cloudMesh.mu.Unlock()
	for _, host := range hosts {
		if len(host.IrohDirectAddrs) == 0 {
			continue
		}
		for _, ep := range host.Endpoints {
			if irohID, _, ok := kongd.ParseP2PTarget(ep); ok && irohID != "" {
				kongd.AddSharedIrohPeerAddr(irohp2p.PeerAddr{
					EndpointID:  irohID,
					RelayURL:    host.IrohRelayURL,
					DirectAddrs: slices.Clone(host.IrohDirectAddrs),
				})
				break
			}
		}
	}
	a.persistCloudRegistry(hosts)
}

func normalizeCloudRegistry(hosts []cloudRegistryHost, localHID string) []cloudRegistryHost {
	byID := make(map[string]cloudRegistryHost, len(hosts))
	for _, host := range hosts {
		host.HostID = strings.TrimSpace(host.HostID)
		if host.SchemaVersion != applecloud.CurrentHostCardSchemaVersion ||
			host.HostID == "" ||
			(localHID != "" && host.HostID == localHID) {
			continue
		}
		host.Label = strings.TrimSpace(host.Label)
		if host.Label == "" {
			host.Label = host.HostID
		}
		if fp, ok := kongd.NormalizeTLSFingerprint(host.TLSFingerprint); ok && fp != "" {
			host.TLSFingerprint = fp
		} else {
			host.TLSFingerprint = ""
			host.Token = ""
			host.RelayURL = ""
		}
		host.DevicePublicKey = strings.TrimSpace(host.DevicePublicKey)
		host.IrohRelayURL = strings.TrimSpace(host.IrohRelayURL)
		host.IrohDirectAddrs = normalizeCloudEndpoints(host.IrohDirectAddrs)
		host.Endpoints = normalizeCloudEndpoints(host.Endpoints)
		if host.SupportsRelay {
			host.Endpoints = normalizeCloudEndpoints(append(host.Endpoints, kongd.FormatRelayEndpoint(host.HostID)))
		}
		byID[host.HostID] = host
	}
	out := make([]cloudRegistryHost, 0, len(byID))
	for _, host := range byID {
		out = append(out, host)
	}
	slices.SortFunc(out, func(left, right cloudRegistryHost) int {
		if cmp := strings.Compare(strings.ToLower(left.Label), strings.ToLower(right.Label)); cmp != 0 {
			return cmp
		}
		return strings.Compare(left.HostID, right.HostID)
	})
	return out
}

func (a *app) persistCloudRegistry(hosts []cloudRegistryHost) {
	path := a.cloudRegistryCachePath()
	if path == "" {
		return
	}
	public := make([]cloudRegistryHost, len(hosts))
	copy(public, hosts)
	for i := range public {
		public[i].Token = ""
		public[i].RelayURL = ""
		public[i].CredentialVersion = ""
		public[i].CredentialIssuedAtUnix = 0
	}
	a.cloudMesh.mu.Lock()
	scope := a.cloudMesh.accountScope
	var optOuts []string
	if len(a.cloudMesh.autoEnrollOptOut) > 0 {
		optOuts = make([]string, 0, len(a.cloudMesh.autoEnrollOptOut))
		for hid := range a.cloudMesh.autoEnrollOptOut {
			optOuts = append(optOuts, hid)
		}
		slices.Sort(optOuts)
	}
	a.cloudMesh.mu.Unlock()
	data, err := json.MarshalIndent(cloudRegistryCacheFile{
		Version:       cloudRegistryCacheVersion,
		AccountScope:  scope,
		Hosts:         public,
		OptOutHostIDs: optOuts,
	}, "", "  ")
	if err != nil {
		return
	}
	data = append(data, '\n')
	_ = os.MkdirAll(filepath.Dir(path), 0700)
	tmp := path + ".tmp"
	if os.WriteFile(tmp, data, 0600) == nil {
		_ = os.Rename(tmp, path)
	}
}

func (a *app) applyCloudRegistryToImportedHosts(
	ctx context.Context,
	store remoteHostStore,
) (kongd.HostsListOutput, bool, error) {
	listed, err := store.ListHosts(ctx)
	if err != nil {
		return kongd.HostsListOutput{}, false, err
	}
	byID := make(map[string]cloudRegistryHost)
	for _, host := range activeCloudRegistryHosts(a.cloudRegistrySnapshot(), time.Now()) {
		byID[host.HostID] = host
	}
	a.cloudMesh.mu.Lock()
	accountScope := strings.TrimSpace(a.cloudMesh.accountScope)
	autoEnroll := a.cloudMesh.autoEnroll
	a.cloudMesh.mu.Unlock()
	if accountScope == "" {
		return listed, false, errors.New("iCloud account scope is unavailable")
	}
	latest := listed
	changed := false
	presentHostIDs := make(map[string]struct{}, len(listed.Hosts))
	for _, rec := range listed.Hosts {
		if hid := strings.TrimSpace(rec.HostID); hid != "" {
			presentHostIDs[hid] = struct{}{}
		}
	}
	if autoEnroll {
		localHID := strings.TrimSpace(a.server.status.HostID)
		for hid, host := range byID {
			if hid == "" || (localHID != "" && hid == localHID) {
				continue
			}
			if _, exists := presentHostIDs[hid]; exists {
				continue
			}
			if a.isCloudAutoEnrollOptOut(hid) {
				continue
			}
			if len(host.Endpoints) == 0 || strings.TrimSpace(host.TLSFingerprint) == "" {
				continue
			}
			enrolled := kongd.HostRecord{
				Label:           host.Label,
				Endpoints:       slices.Clone(host.Endpoints),
				HostID:          host.HostID,
				TLSFingerprint:  host.TLSFingerprint,
				IrohRelayURL:    host.IrohRelayURL,
				IrohDirectAddrs: slices.Clone(host.IrohDirectAddrs),
				SSHAgent:        host.SSHAgent,
				Source:          "icloud",
				RegistryManaged: true,
				RegistryAccount: accountScope,
			}
			if strings.TrimSpace(host.Token) != "" {
				enrolled.Token = host.Token
				enrolled.RelayURL = host.RelayURL
				enrolled.RegistryCredentialVersion = host.CredentialVersion
				enrolled.RegistryCredentialIssuedAtUnix = host.CredentialIssuedAtUnix
			}
			if out, putErr := store.PutHost(ctx, enrolled); putErr == nil {
				presentHostIDs[hid] = struct{}{}
				latest = kongd.HostsListOutput{Hosts: out.Hosts, Hash: out.Hash}
				if out.Changed {
					changed = true
				}
			}
		}
	}
	for _, rec := range latest.Hosts {
		if !rec.RegistryManaged {
			continue
		}
		host, ok := byID[strings.TrimSpace(rec.HostID)]
		if !ok {
			continue
		}
		updated := kongd.HostRecord{
			ID:                  rec.ID,
			Label:               rec.Label,
			Endpoints:           slices.Clone(host.Endpoints),
			HostID:              rec.HostID,
			TLSFingerprint:      host.TLSFingerprint,
			IrohRelayURL:        host.IrohRelayURL,
			IrohDirectAddrs:     slices.Clone(host.IrohDirectAddrs),
			Icon:                rec.Icon,
			SSHAgent:            host.SSHAgent,
			Disabled:            rec.Disabled,
			Source:              "icloud",
			RegistryManaged:     true,
			RegistryAccount:     accountScope,
			TransportSelections: slices.Clone(rec.TransportSelections),
		}
		if strings.TrimSpace(host.Token) != "" {
			updated.Token = host.Token
			updated.RelayURL = host.RelayURL
			updated.RegistryCredentialVersion = host.CredentialVersion
			updated.RegistryCredentialIssuedAtUnix = host.CredentialIssuedAtUnix
		}
		out, putErr := store.ApplyRegistryHost(ctx, updated, host.SupportsRelay)
		if putErr != nil {
			return latest, changed, putErr
		}
		if out.Changed {
			latest = kongd.HostsListOutput{Hosts: out.Hosts, Hash: out.Hash}
			changed = true
		}
	}
	return latest, changed, nil
}

func (a *app) cloudRegistrySnapshot() []cloudRegistryHost {
	a.cloudMesh.mu.Lock()
	defer a.cloudMesh.mu.Unlock()
	return slices.Clone(a.cloudMesh.registry)
}

func activeCloudRegistryHosts(hosts []cloudRegistryHost, now time.Time) []cloudRegistryHost {
	out := make([]cloudRegistryHost, 0, len(hosts))
	for _, host := range hosts {
		if host.LeaseExpiresAtUnix > now.Unix() {
			out = append(out, host)
		}
	}
	return out
}

func (a *app) refreshCloudRegistryForDiscovery(
	ctx context.Context,
	store remoteHostStore,
) (kongd.HostsListOutput, bool, error) {
	svc := a.ensureAppleCloudBackend()
	if svc == nil {
		return kongd.HostsListOutput{}, false, nil
	}
	status, err := svc.Status(ctx)
	if err != nil {
		a.cloudMesh.mu.Lock()
		a.cloudMesh.lastErr = a.formatCloudMeshError(err)
		if a.cloudMesh.status.State == "" {
			a.cloudMesh.status = applecloud.AccountStatus{State: "unsupported", ContainerID: "iCloud.app.kong"}
		}
		a.cloudMesh.mu.Unlock()
		return kongd.HostsListOutput{}, false, err
	}
	a.cloudMesh.mu.Lock()
	a.cloudMesh.status = status
	a.cloudMesh.mu.Unlock()
	if status.State != "available" {
		if status.State == "signed_out" {
			a.clearCloudAccountAccess(ctx, store)
		}
		a.cloudMesh.mu.Lock()
		a.cloudMesh.lastErr = ""
		a.cloudMesh.mu.Unlock()
		return kongd.HostsListOutput{}, false, nil
	}
	scope := strings.TrimSpace(status.AccountScope)
	if scope == "" {
		a.cloudMesh.mu.Lock()
		a.cloudMesh.lastErr = "iCloud account scope is unavailable"
		a.cloudMesh.mu.Unlock()
		return kongd.HostsListOutput{}, false, errors.New("iCloud account scope is unavailable")
	}
	if store != nil {
		localCtx, localCancel := cloudLocalStoreContext(ctx)
		latest, changed, clearErr := a.clearStaleCloudAccountCredentials(localCtx, store, scope)
		localCancel()
		if clearErr != nil {
			return latest, changed, clearErr
		} else if changed {
			a.postHubUIUpdate(func() {
				a.applyHostsListOutput(latest)
			})
		}
	}
	a.setCloudAccountScope(scope)
	a.cloudMesh.mu.Lock()
	needCacheLoad := !a.cloudMesh.cacheLoaded
	a.cloudMesh.mu.Unlock()
	if needCacheLoad {
		a.loadCloudRegistryCache(scope)
	}
	meshIdentity := a.ensureCloudMeshIdentity()
	if meshIdentity == "" {
		return kongd.HostsListOutput{}, false, errors.New("local mesh identity is unavailable")
	}
	peers, err := svc.FetchPeerHosts(ctx, meshIdentity, nil)
	if err != nil {
		a.cloudMesh.mu.Lock()
		a.cloudMesh.lastErr = a.formatCloudMeshError(err)
		a.cloudMesh.mu.Unlock()
		return kongd.HostsListOutput{}, false, err
	}
	a.replaceCloudRegistry(peers)
	if store == nil {
		a.cloudMesh.mu.Lock()
		a.cloudMesh.lastSyncAt = time.Now()
		a.cloudMesh.lastErr = ""
		a.cloudMesh.mu.Unlock()
		return kongd.HostsListOutput{}, false, nil
	}

	localCtx, localCancel := cloudLocalStoreContext(ctx)
	latest, changed, syncErr := a.applyCloudRegistryToImportedHosts(localCtx, store)
	localCancel()
	if syncErr != nil {
		a.cloudMesh.mu.Lock()
		a.cloudMesh.lastErr = a.formatCloudMeshError(syncErr)
		a.cloudMesh.mu.Unlock()
		return latest, changed, syncErr
	}

	localCtx, localCancel = cloudLocalStoreContext(ctx)
	requestedTargets := a.cloudCredentialRequestIDsFromHosts(localCtx, store, latest, true)
	localCancel()
	if len(requestedTargets) > 0 {
		toRequest := a.filterCloudCredentialRequestsNeeded(requestedTargets, latest.Hosts)
		if len(toRequest) > 0 && ctx.Err() == nil {
			deviceLabel := a.resolveCloudDeviceName(ctx, svc)
			var wg sync.WaitGroup
			for _, target := range toRequest {
				wg.Add(1)
				go func(t cloudCredentialTarget) {
					defer wg.Done()
					if reqErr := svc.RequestPeerCredential(
						ctx,
						meshIdentity,
						t.HostID,
						t.TLSFingerprint,
						deviceLabel,
					); reqErr == nil {
						a.markCloudCredentialRequested(t.HostID, t.TLSFingerprint)
					}
				}(target)
			}
			wg.Wait()
		}
		if ctx.Err() == nil {
			ids := make([]string, 0, len(requestedTargets))
			for _, target := range requestedTargets {
				ids = append(ids, target.HostID)
			}
			if withCreds, cErr := svc.FetchPeerHosts(ctx, meshIdentity, ids); cErr == nil {
				a.replaceCloudRegistry(withCreds)
				localCtx, localCancel = cloudLocalStoreContext(ctx)
				latest2, changed2, syncErr2 := a.applyCloudRegistryToImportedHosts(localCtx, store)
				localCancel()
				if syncErr2 == nil {
					latest = latest2
					changed = changed || changed2
				}
			}
		}
	}

	a.cloudMesh.mu.Lock()
	a.cloudMesh.lastSyncAt = time.Now()
	a.cloudMesh.lastErr = ""
	a.cloudMesh.mu.Unlock()
	return latest, changed, nil
}

func (a *app) syncDiscoveredHostsWithCloudRegistry() {
	if a == nil {
		return
	}
	cloudHosts := a.cloudRegistryDiscoveredHosts()
	a.postHubUIUpdate(func() {
		st := &a.remoteHostsUI
		local := st.localDiscovered
		if len(local) == 0 && len(st.discovered) > 0 {
			for _, item := range st.discovered {
				if !strings.EqualFold(strings.TrimSpace(item.Source), "icloud") {
					local = append(local, item)
				}
			}
		}
		merged := kongd.MergeDiscoveredHosts(
			strings.TrimSpace(a.server.status.HostID),
			a.remoteHostsSnapshot(),
			local,
			cloudHosts,
		)
		if discoveredHostsEqual(st.discovered, merged) {
			return
		}
		st.discovered = merged
		if len(merged) > 0 {
			st.discoverDone = true
			st.discoverErr = ""
		}
		a.invalidateAllWindows()
	})
}

func discoveredHostsEqual(left, right []kongd.DiscoveredHost) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		a, b := left[i], right[i]
		if a.HostID != b.HostID ||
			a.Label != b.Label ||
			a.TLSFingerprint != b.TLSFingerprint ||
			a.IrohRelayURL != b.IrohRelayURL ||
			a.Source != b.Source ||
			a.RequiresPairing != b.RequiresPairing ||
			!slices.Equal(a.Endpoints, b.Endpoints) {
			return false
		}
	}
	return true
}

func (a *app) cloudRegistryDiscoveredHosts() []kongd.DiscoveredHost {
	hosts := activeCloudRegistryHosts(a.cloudRegistrySnapshot(), time.Now())
	out := make([]kongd.DiscoveredHost, 0, len(hosts))
	for _, host := range hosts {
		out = append(out, kongd.DiscoveredHost{
			HostID:          host.HostID,
			Label:           host.Label,
			Endpoints:       slices.Clone(host.Endpoints),
			TLSFingerprint:  host.TLSFingerprint,
			IrohRelayURL:    host.IrohRelayURL,
			IrohDirectAddrs: slices.Clone(host.IrohDirectAddrs),
			Source:          "icloud",
			Token:           host.Token,
			RelayURL:        host.RelayURL,
		})
	}
	return out
}

func normalizeCloudEndpoints(raw []string) []string {
	out := make([]string, 0, len(raw))
	for _, ep := range raw {
		ep = strings.TrimSpace(ep)
		if ep == "" || slices.Contains(out, ep) {
			continue
		}
		out = append(out, ep)
	}
	return out
}

func (a *app) effectiveRelayURL() string {
	return a.effectiveRelayURLFor(platformDesktop)
}

func (a *app) effectiveRelayURLFor(_ bool) string {
	switch a.prefs.Network.RelaySource {
	case relaySourceOff:
		return ""
	case relaySourceCustom:
		if relayURL := strings.TrimSpace(a.prefs.Network.RelayURL); relayURL != "" {
			return relayURL
		}
		return a.deviceRelayValue()
	default:
		return ""
	}
}

func (a *app) setRelaySource(source string) {
	switch source {
	case relaySourceOff, relaySourceCustom:
	default:
		return
	}
	if source == relaySourceCustom && strings.TrimSpace(a.prefs.Network.RelayURL) == "" && !platformDesktop {
		a.prefs.Network.RelayURL = a.deviceRelayValue()
	}
	if source == relaySourceCustom {
		a.server.customRelayInput = a.prefs.Network.RelayURL
		a.server.customRelayInputFor = a.prefs.Network.RelayURL
	}
	if a.prefs.Network.RelaySource == source {
		a.syncRelaySelectionIfNeeded()
		return
	}
	a.prefs.Network.RelaySource = source
	a.preferencesChanged()
	a.syncRelaySelectionIfNeeded()
}

func (a *app) saveCustomRelayURL(raw string) {
	trimmed := strings.TrimSpace(raw)
	a.server.customRelayInput = trimmed
	a.server.customRelayInputFor = trimmed
	a.prefs.Network.RelayURL = trimmed
	if trimmed == "" {
		a.prefs.Network.RelaySource = relaySourceOff
	} else {
		a.prefs.Network.RelaySource = relaySourceCustom
	}
	a.preferencesChanged()
	if !platformDesktop {
		a.saveDeviceRelayURLAsync(trimmed)
	}
	a.syncRelaySelectionIfNeeded()
}

// syncRelaySelectionIfNeeded applies this device's resolved relay to its own
// kongd on desktop. Remote servers are never written.
func (a *app) syncRelaySelectionIfNeeded() {
	if !platformDesktop || !a.server.draftReady {
		return
	}
	want := strings.TrimSpace(a.effectiveRelayURL())
	if strings.TrimSpace(a.server.draft.RelayURL) != want {
		a.server.draft.RelayURL = want
	}
	if !a.server.connected || a.server.client == nil ||
		a.server.connecting || a.server.stopping || a.server.stopRequested {
		return
	}
	if strings.TrimSpace(a.server.status.Settings.RelayURL) == want {
		return
	}
	a.applyServerSettings()
}

const (
	deviceRelaySecretService = "app.kong.network.device"
	deviceRelaySecretKey     = "relay-url"
)

type deviceRelaySecretStore interface {
	Get(key string) ([]byte, error)
	Set(key string, value []byte) error
	Delete(key string) error
}

var deviceRelaySecrets deviceRelaySecretStore = mygo.Secrets.Service(deviceRelaySecretService)

func (a *app) deviceRelayValue() string {
	a.deviceRelay.mu.Lock()
	defer a.deviceRelay.mu.Unlock()
	return a.deviceRelay.url
}

func (a *app) deviceRelayErr() string {
	a.deviceRelay.mu.Lock()
	defer a.deviceRelay.mu.Unlock()
	return a.deviceRelay.err
}

// applyDeviceRelayURL records the device-local relay value and refreshes the UI.
// It must run on the main thread because the draft feeds a text field.
func (a *app) applyDeviceRelayURL(url, errText string) {
	a.deviceRelay.mu.Lock()
	a.deviceRelay.url = url
	a.deviceRelay.draft = url
	a.deviceRelay.loaded = true
	a.deviceRelay.err = errText
	a.deviceRelay.mu.Unlock()
	if errText == "" && a.prefs.Network.RelaySource == "" {
		if trimmed := strings.TrimSpace(url); trimmed != "" {
			a.prefs.Network.RelayURL = trimmed
			a.prefs.Network.RelaySource = relaySourceCustom
		} else {
			a.prefs.Network.RelaySource = relaySourceOff
		}
		a.preferencesChanged()
	}
	a.invalidateAllWindows()
}

// persistDeviceRelayURL writes (or deletes, when empty) this device's relay in
// the local system keychain. It never touches shared iCloud storage.
func (a *app) persistDeviceRelayURL(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return deviceRelaySecrets.Delete(deviceRelaySecretKey)
	}
	return deviceRelaySecrets.Set(deviceRelaySecretKey, []byte(trimmed))
}

// readDeviceRelayURL returns this device's stored relay along with a user-facing
// error text. A missing secret is not an error.
func (a *app) readDeviceRelayURL() (string, string) {
	raw, err := deviceRelaySecrets.Get(deviceRelaySecretKey)
	if err != nil && !errors.Is(err, mygo.ErrSecretNotFound) {
		return "", err.Error()
	}
	return strings.TrimSpace(string(raw)), ""
}

func (a *app) loadDeviceRelayURLAsync() {
	go func() {
		url, errText := a.readDeviceRelayURL()
		mygo.RunOnMain(func() { a.applyDeviceRelayURL(url, errText) })
	}()
}

func (a *app) saveDeviceRelayURLAsync(relayURL string) {
	trimmed := strings.TrimSpace(relayURL)
	a.deviceRelay.mu.Lock()
	a.deviceRelay.url = trimmed
	a.deviceRelay.draft = trimmed
	a.deviceRelay.err = ""
	a.deviceRelay.mu.Unlock()
	go func() {
		err := a.persistDeviceRelayURL(trimmed)
		mygo.RunOnMain(func() {
			a.deviceRelay.mu.Lock()
			if err != nil {
				a.deviceRelay.err = err.Error()
			}
			a.deviceRelay.mu.Unlock()
			a.invalidateAllWindows()
		})
	}()
}

// syncPersonalIrohRelaysWithCloud reconciles the user's personal self-hosted
// Iroh relay list with their private iCloud store using last-write-wins by
// UpdatedAtUnix. Never writes to any official/public service.
func (a *app) syncPersonalIrohRelaysWithCloud(ctx context.Context, svc cloudMeshBackend) {
	store, ok := svc.(cloudPersonalRelaysStore)
	if !ok || ctx.Err() != nil {
		return
	}
	raw, err := store.FetchPersonalRelaysJSON(ctx)
	if err != nil {
		return
	}
	var remote cloudPersonalRelaysPayload
	hasRemote := false
	if strings.TrimSpace(raw) != "" {
		if json.Unmarshal([]byte(raw), &remote) == nil && remote.SchemaVersion >= 1 {
			if norm, _, nErr := kongd.NormalizeCustomIrohRelays(remote.Relays, ""); nErr == nil {
				remote.Relays = norm
				hasRemote = true
			}
		}
	}

	type localSnap struct {
		relays               []kongd.CustomIrohRelay
		disableDefaultRelays bool
		updatedAtUnix        int64
	}
	readLocal := func() localSnap {
		return localSnap{
			relays:               append([]kongd.CustomIrohRelay(nil), a.prefs.Network.IrohRelays...),
			disableDefaultRelays: a.prefs.Network.IrohDisableDefaultRelays,
			updatedAtUnix:        a.prefs.Network.IrohRelaysUpdatedAtUnix,
		}
	}
	var loc localSnap
	if a.runtimeReady {
		done := make(chan localSnap, 1)
		mygo.RunOnMain(func() { done <- readLocal() })
		select {
		case loc = <-done:
		case <-ctx.Done():
			return
		}
	} else {
		loc = readLocal()
	}

	if hasRemote && remote.UpdatedAtUnix > loc.updatedAtUnix {
		apply := func() {
			// Guard against a concurrent local edit that raced ahead while fetching.
			if a.prefs.Network.IrohRelaysUpdatedAtUnix >= remote.UpdatedAtUnix {
				return
			}
			changed := !slices.Equal(a.prefs.Network.IrohRelays, remote.Relays) ||
				a.prefs.Network.IrohDisableDefaultRelays != remote.DisableDefaultRelays
			a.prefs.Network.IrohRelays = append([]kongd.CustomIrohRelay(nil), remote.Relays...)
			a.prefs.Network.IrohDisableDefaultRelays = remote.DisableDefaultRelays
			a.prefs.Network.IrohRelaysUpdatedAtUnix = remote.UpdatedAtUnix
			a.preferencesChanged()
			a.applyPersonalIrohRelaysToClient()
			a.syncPersonalIrohRelaysToServer()
			if changed {
				a.invalidateAllWindows()
			}
		}
		if a.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
		return
	}

	if loc.updatedAtUnix > 0 && (!hasRemote || loc.updatedAtUnix > remote.UpdatedAtUnix) {
		payload := cloudPersonalRelaysPayload{
			SchemaVersion:        cloudPersonalRelaysSchemaVersion,
			UpdatedAtUnix:        loc.updatedAtUnix,
			DisableDefaultRelays: loc.disableDefaultRelays,
			Relays:               loc.relays,
		}
		if data, mErr := json.Marshal(payload); mErr == nil {
			_ = store.PutPersonalRelaysJSON(ctx, string(data))
		}
	}
}

func (a *app) pushPersonalIrohRelaysToCloudAsync() {
	svc := a.ensureAppleCloudBackend()
	store, ok := svc.(cloudPersonalRelaysStore)
	if !ok {
		return
	}
	a.cloudMesh.mu.Lock()
	state := a.cloudMesh.status.State
	a.cloudMesh.mu.Unlock()
	if state != "available" && state != "" {
		return
	}
	payload := cloudPersonalRelaysPayload{
		SchemaVersion:        cloudPersonalRelaysSchemaVersion,
		UpdatedAtUnix:        a.prefs.Network.IrohRelaysUpdatedAtUnix,
		DisableDefaultRelays: a.prefs.Network.IrohDisableDefaultRelays,
		Relays:               append([]kongd.CustomIrohRelay(nil), a.prefs.Network.IrohRelays...),
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = store.PutPersonalRelaysJSON(ctx, string(data))
	}()
}
