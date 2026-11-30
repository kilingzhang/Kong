//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"os"
	"sort"
	"strings"
	"time"

	"kong/internal/applecloud"
	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"kong/internal/transport/meshconn"
)

type meshNetworkWatcher interface {
	WatchNetwork(context.Context) iter.Seq2[string, error]
}

type meshRegistrarBackend interface {
	Status(context.Context) (applecloud.AccountStatus, error)
	PutNodeCard(context.Context, applecloud.CloudNodeEntry) error
	DeleteNodeCard(context.Context, string) error
	FetchNodeCards(context.Context, string, bool) ([]applecloud.CloudNodeEntry, error)
}

type meshRegistrar struct {
	backend          meshRegistrarBackend
	hostID           string
	buildEntry       func(context.Context, string) (applecloud.CloudNodeEntry, string, error)
	applyRemotePeers func([]applecloud.CloudNodeEntry)
	revokeForAccount func(context.Context, string) error
	onNetworkChanged func()
	onSystemSleep    func()
	onSystemWake     func()
	onSystemPowerOff func()
	logf             func(string, ...any)
	now              func() time.Time
	heartbeat        time.Duration
	opTimeout        time.Duration
	retryBackoff     func(int) time.Duration

	wake       chan struct{}
	syncReq    chan chan error
	publishReq chan chan error
	cancel     context.CancelFunc
	done       chan struct{}

	published        bool
	lastPublishedSig string
	lastPublishedAt  time.Time
	accountScope     string
	signedOutRevoked bool
	lastErr          string
	retryAttempt     int
	retryTimer       *time.Timer
	retryC           <-chan time.Time
}

// defaultMeshOpTimeout bounds one registrar cycle. A cold CloudKit cache replays
// the zone's retained history (mostly empty time-slice pages) before peer cards
// appear, so one cycle must be allowed to walk that history to the head.
const defaultMeshOpTimeout = 300 * time.Second

func defaultMeshRetryBackoff(attempt int) time.Duration {
	schedule := [...]time.Duration{
		10 * time.Second,
		30 * time.Second,
		60 * time.Second,
		2 * time.Minute,
		5 * time.Minute,
	}
	if attempt <= 1 {
		return schedule[0]
	}
	idx := attempt - 1
	if idx >= len(schedule) {
		return schedule[len(schedule)-1]
	}
	return schedule[idx]
}

func newMeshRegistrar(
	backend meshRegistrarBackend,
	hostID string,
	buildEntry func(context.Context, string) (applecloud.CloudNodeEntry, string, error),
	applyRemotePeers func([]applecloud.CloudNodeEntry),
	revokeForAccount func(context.Context, string) error,
) *meshRegistrar {
	return &meshRegistrar{
		backend:          backend,
		hostID:           strings.TrimSpace(hostID),
		buildEntry:       buildEntry,
		applyRemotePeers: applyRemotePeers,
		revokeForAccount: revokeForAccount,
		now:              time.Now,
		heartbeat:        applecloud.HostHeartbeatInterval,
		opTimeout:        defaultMeshOpTimeout,
		retryBackoff:     defaultMeshRetryBackoff,
		wake:             make(chan struct{}, 1),
		syncReq:          make(chan chan error, 4),
		publishReq:       make(chan chan error, 2),
		done:             make(chan struct{}),
	}
}

func (r *meshRegistrar) start(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	r.cancel = cancel
	if watcher, ok := r.backend.(meshNetworkWatcher); ok {
		go r.watchNetwork(ctx, watcher)
	}
	go r.run(ctx)
}

func (r *meshRegistrar) watchNetwork(ctx context.Context, watcher meshNetworkWatcher) {
	var netDebounce *time.Timer
	var ckDebounce *time.Timer
	var wakeDebounce *time.Timer
	defer func() {
		if netDebounce != nil {
			netDebounce.Stop()
		}
		if ckDebounce != nil {
			ckDebounce.Stop()
		}
		if wakeDebounce != nil {
			wakeDebounce.Stop()
		}
	}()
	for sig, err := range watcher.WatchNetwork(ctx) {
		if ctx.Err() != nil || err != nil {
			return
		}
		switch sig {
		case "os-will-sleep":
			if r.onSystemSleep != nil {
				go r.onSystemSleep()
			}
			continue
		case "os-will-poweroff":
			if r.onSystemPowerOff != nil {
				go r.onSystemPowerOff()
			}
			continue
		case "os-did-wake":
			if wakeDebounce != nil {
				wakeDebounce.Stop()
			}
			wakeDebounce = time.AfterFunc(300*time.Millisecond, func() {
				if ctx.Err() == nil && r.onSystemWake != nil {
					r.onSystemWake()
				}
			})
			continue
		case "icloud-ck-change":
			if ckDebounce != nil {
				ckDebounce.Stop()
			}
			ckDebounce = time.AfterFunc(250*time.Millisecond, func() {
				if ctx.Err() == nil {
					r.wakeNow()
				}
			})
			continue
		}
		if netDebounce != nil {
			netDebounce.Stop()
		}
		netDebounce = time.AfterFunc(500*time.Millisecond, func() {
			if ctx.Err() != nil {
				return
			}
			if r.onNetworkChanged != nil {
				r.onNetworkChanged()
			}
			r.wakeNow()
		})
	}
}

func (r *meshRegistrar) stop() {
	if r == nil {
		return
	}
	if r.cancel != nil {
		r.cancel()
	}
	<-r.done
}

func (r *meshRegistrar) wakeNow() {
	if r == nil {
		return
	}
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *meshRegistrar) syncNow(ctx context.Context) error {
	if r == nil {
		return nil
	}
	reply := make(chan error, 1)
	select {
	case <-r.done:
		return errors.New("iCloud mesh registrar stopped")
	case <-ctx.Done():
		return ctx.Err()
	case r.syncReq <- reply:
	}
	select {
	case err := <-reply:
		return err
	case <-r.done:
		return errors.New("iCloud mesh registrar stopped")
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *meshRegistrar) opContext(parent context.Context) (context.Context, context.CancelFunc) {
	timeout := r.opTimeout
	if timeout <= 0 {
		timeout = defaultMeshOpTimeout
	}
	return context.WithTimeout(parent, timeout)
}

func (r *meshRegistrar) clearRetryLocked() {
	r.retryAttempt = 0
	if r.retryTimer != nil {
		r.retryTimer.Stop()
		r.retryTimer = nil
	}
	r.retryC = nil
}

func (r *meshRegistrar) scheduleRetryLocked() {
	r.retryAttempt++
	backoffFn := r.retryBackoff
	if backoffFn == nil {
		backoffFn = defaultMeshRetryBackoff
	}
	delay := backoffFn(r.retryAttempt)
	if delay <= 0 {
		delay = time.Millisecond
	}
	if r.heartbeat > 0 && delay > r.heartbeat {
		delay = r.heartbeat
	}
	if r.retryTimer != nil {
		r.retryTimer.Stop()
	}
	r.retryTimer = time.NewTimer(delay)
	r.retryC = r.retryTimer.C
}

func (r *meshRegistrar) run(ctx context.Context) {
	defer func() {
		r.clearRetryLocked()
		close(r.done)
	}()
	ticker := time.NewTicker(r.heartbeat)
	defer ticker.Stop()

	runCycle := func(forceFetch bool) error {
		opCtx, cancel := r.opContext(ctx)
		err, retryable := r.syncOnce(opCtx, forceFetch)
		cancel()
		if retryable && ctx.Err() == nil {
			r.scheduleRetryLocked()
		} else {
			r.clearRetryLocked()
		}
		return err
	}

	_ = runCycle(true)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = runCycle(false)
		case <-r.retryC:
			r.retryTimer = nil
			r.retryC = nil
			_ = runCycle(true)
		case <-r.wake:
			_ = runCycle(true)
		case reply := <-r.publishReq:
			opCtx, cancel := r.opContext(ctx)
			err := r.publishOnly(opCtx)
			cancel()
			reply <- err
		case reply := <-r.syncReq:
			waiters := []chan error{reply}
			for {
				select {
				case extra := <-r.syncReq:
					waiters = append(waiters, extra)
				default:
					goto executeSync
				}
			}
		executeSync:
			err := runCycle(true)
			for _, ch := range waiters {
				ch <- err
			}
		}
	}
}

func (r *meshRegistrar) reportError(op string, err error) {
	if err == nil {
		return
	}
	msg := op + ": " + err.Error()
	if r.lastErr == msg {
		return
	}
	r.lastErr = msg
	if r.logf != nil {
		r.logf("iCloud mesh %s", msg)
	}
}

func (r *meshRegistrar) syncOnce(ctx context.Context, forceFetch bool) (error, bool) {
	status, err := r.backend.Status(ctx)
	if err != nil {
		r.reportError("status", err)
		return err, true
	}
	if status.State != "available" {
		if status.State == "signed_out" {
			if !r.signedOutRevoked {
				if r.revokeForAccount != nil {
					if rErr := r.revokeForAccount(ctx, ""); rErr != nil {
						r.reportError("revokeSignedOut", rErr)
						return rErr, true
					}
				}
				r.accountScope = ""
				r.lastPublishedSig = ""
				r.published = false
				r.signedOutRevoked = true
			}
			return nil, false
		}
		return nil, status.State == "temporarily_unavailable"
	}

	scope := strings.TrimSpace(status.AccountScope)
	legacyScope := strings.TrimSpace(status.LegacyAccountScope)
	if scope == "" {
		return errors.New("iCloud account scope is unavailable"), true
	}
	r.signedOutRevoked = false
	if r.accountScope != "" && !isSameAppleCloudAccount(r.accountScope, scope, legacyScope) {
		if r.revokeForAccount != nil {
			if rErr := r.revokeForAccount(ctx, scope); rErr != nil {
				r.reportError("revokeAccountSwitch", rErr)
				return rErr, true
			}
		}
		r.accountScope = ""
		r.lastPublishedSig = ""
		r.published = false
	}

	entry, publishSig, err := r.buildEntry(ctx, scope)
	if err != nil {
		r.reportError("buildEntry", err)
		return err, true
	}
	r.accountScope = scope

	now := r.now()
	needPut := !r.published || publishSig != r.lastPublishedSig || (r.heartbeat > 0 && now.Sub(r.lastPublishedAt) >= r.heartbeat)
	if needPut {
		if err := r.backend.PutNodeCard(ctx, entry); err != nil {
			r.reportError("putNodeCard", err)
			return err, true
		}
		r.published = true
		r.lastPublishedSig = publishSig
		r.lastPublishedAt = now
	}

	peers, err := r.backend.FetchNodeCards(ctx, r.hostID, forceFetch)
	if err != nil {
		r.reportError("fetchNodeCards", err)
		return err, true
	}
	filteredPeers := r.pruneSupersededSelfEntries(ctx, entry, peers)
	if r.applyRemotePeers != nil {
		r.applyRemotePeers(filteredPeers)
	}
	r.lastErr = ""
	return nil, false
}

func (r *meshRegistrar) pruneSupersededSelfEntries(
	ctx context.Context,
	selfEntry applecloud.CloudNodeEntry,
	peers []applecloud.CloudNodeEntry,
) []applecloud.CloudNodeEntry {
	if len(peers) == 0 {
		return peers
	}
	var selfCard kongproto.NodeCard
	if err := json.Unmarshal([]byte(selfEntry.NodeCardJSON), &selfCard); err != nil {
		return peers
	}
	if selfCard.HostID == "" {
		selfCard.HostID = strings.TrimSpace(selfEntry.HostID)
	}
	selfCard = selfCard.Normalized()
	if selfCard.UpdatedAtMs == 0 {
		selfCard.UpdatedAtMs = selfEntry.UpdatedAtMs
	}
	if selfCard.HostID == "" {
		return peers
	}

	filtered := make([]applecloud.CloudNodeEntry, 0, len(peers))
	for _, peer := range peers {
		var peerCard kongproto.NodeCard
		if err := json.Unmarshal([]byte(peer.NodeCardJSON), &peerCard); err == nil {
			if peerCard.HostID == "" {
				peerCard.HostID = strings.TrimSpace(peer.HostID)
			}
			if kongproto.IsSupersededSelfNodeCard(selfCard, peerCard, peer.UpdatedAtMs) {
				targetID := strings.TrimSpace(peer.HostID)
				if targetID == "" {
					targetID = strings.TrimSpace(peerCard.HostID)
				}
				if r.logf != nil {
					r.logf("iCloud mesh pruning superseded self node card %s", targetID)
				}
				if targetID != "" {
					if dErr := r.backend.DeleteNodeCard(ctx, targetID); dErr != nil && r.logf != nil {
						r.logf("iCloud mesh delete superseded self card %s: %v", targetID, dErr)
					}
				}
				continue
			}
		}
		filtered = append(filtered, peer)
	}
	return filtered
}

const envAllowIsolatedICloud = "KONG_ALLOW_ISOLATED_ICLOUD"

func shouldDisableRealAppleCloudFor(testBinary, exitEmpty bool, stateDir string) bool {
	if testBinary {
		return true
	}
	if strings.TrimSpace(os.Getenv(envAllowIsolatedICloud)) == "1" {
		return false
	}
	return exitEmpty ||
		pathfmt.IsIsolatedStateDir(stateDir) ||
		strings.TrimSpace(os.Getenv("MYGO_AUTOMATION")) != ""
}

func (s *Server) shouldDisableRealAppleCloud() bool {
	if s == nil {
		return shouldDisableRealAppleCloudFor(meshconn.IsTestBinary(), false, "")
	}
	return shouldDisableRealAppleCloudFor(meshconn.IsTestBinary(), s.cfg.ExitEmpty, s.cfg.StateDir)
}

func (s *Server) startMeshRegistrar(ctx context.Context) {
	if s == nil {
		return
	}
	s.mu.Lock()
	backend := s.meshSync.meshBackend
	s.mu.Unlock()
	if backend == nil {
		if s.shouldDisableRealAppleCloud() {
			return
		}
		service, err := applecloud.NewService()
		if err != nil {
			s.logger.Printf("iCloud host registry unavailable: %v", err)
			return
		}
		backend = service
	}

	registrar := newMeshRegistrar(
		backend,
		s.hostID,
		s.buildCloudNodeEntry,
		s.applyICloudRemotePeers,
		s.revokeMeshCredentialForAccount,
	)
	registrar.onNetworkChanged = s.onOSNetworkChanged
	registrar.onSystemSleep = func() { s.SetPowerSleeping(true) }
	registrar.onSystemWake = func() { s.SetPowerSleeping(false) }
	registrar.onSystemPowerOff = func() { s.ShutdownWithReason(kongproto.StopReasonShutdown) }
	if s.logger != nil {
		registrar.logf = s.logger.Printf
	}
	s.mu.Lock()
	s.meshSync.meshRegistrar = registrar
	s.mu.Unlock()
	registrar.start(ctx)
}

func (s *Server) stopMeshRegistrar() {
	if s == nil {
		return
	}
	s.mu.Lock()
	registrar := s.meshSync.meshRegistrar
	s.meshSync.meshRegistrar = nil
	s.mu.Unlock()
	if registrar != nil {
		registrar.stopWithPresence()
	}
}

func (s *Server) buildCloudNodeEntry(ctx context.Context, accountScope string) (applecloud.CloudNodeEntry, string, error) {
	token, _, changed, err := s.ensureICloudMeshCredential(ctx, "iCloud Mesh", "", accountScope)
	if err != nil {
		return applecloud.CloudNodeEntry{}, "", err
	}
	if changed {
		s.mu.Lock()
		s.broadcastAllLocked("pairing_changed", nil)
		s.mu.Unlock()
	}
	s.mu.Lock()
	card := s.currentNodeCardLocked()
	relaySecret := strings.TrimSpace(s.settings.RelayURL)
	s.mu.Unlock()

	if card.Presence.State == kongproto.NodePresenceOnline {
		card.Presence.HeartbeatAtMs = time.Now().UnixMilli()
	}
	cardBytes, err := json.Marshal(card)
	if err != nil {
		return applecloud.CloudNodeEntry{}, "", err
	}
	updatedMs := max(card.UpdatedAtMs, max(card.Presence.HeartbeatAtMs, card.Presence.StateChangedMs))
	entry := applecloud.CloudNodeEntry{
		HostID:       s.hostID,
		NodeCardJSON: string(cardBytes),
		AccessToken:  token,
		RelaySecret:  relaySecret,
		UpdatedAtMs:  updatedMs,
	}
	sig := card.ContentDigest() + "|" + secretHash(token) + "|" + secretHash(relaySecret)
	return entry, sig, nil
}

const icloudAutoMeshConfigKey = "icloud_mesh_opt_out"

func (s *Server) applyICloudRemotePeers(entries []applecloud.CloudNodeEntry) {
	if s == nil || s.transports.hosts == nil {
		return
	}
	optedOut := s.icloudOptOutSet()
	changed, listOut := s.transports.hosts.reconcileICloudPeers(entries, s.hostID, optedOut)
	if changed {
		s.broadcastHostsChanged(listOut)
	} else if len(entries) > 0 && s.transports.peerHub != nil {
		go s.transports.peerHub.Reconcile()
	}
}

func (s *Server) loadICloudOptOutsLocked() {
	if s.meshOptOut.icloudOptOutLoaded {
		return
	}
	s.meshOptOut.icloudOptOutLoaded = true
	if s.meshOptOut.icloudOptOut == nil {
		s.meshOptOut.icloudOptOut = make(map[string]bool)
	}
	if s.db == nil {
		return
	}
	var ids []string
	if _, ok, err := s.db.GetConfigJSON(icloudAutoMeshConfigKey, &ids); err == nil && ok {
		for _, id := range ids {
			if norm := strings.ToLower(strings.TrimSpace(id)); norm != "" {
				s.meshOptOut.icloudOptOut[norm] = true
			}
		}
	}
}

func (s *Server) persistICloudOptOutsLocked() {
	if s.db == nil {
		return
	}
	if len(s.meshOptOut.icloudOptOut) == 0 {
		_ = s.db.DeleteConfig(icloudAutoMeshConfigKey)
		return
	}
	ids := make([]string, 0, len(s.meshOptOut.icloudOptOut))
	for id := range s.meshOptOut.icloudOptOut {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	_ = s.db.PutConfigJSON(icloudAutoMeshConfigKey, 1, s.hostID, time.Now().UnixMilli(), ids)
}

