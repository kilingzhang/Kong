//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"iter"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"kong/internal/applecloud"
)

type meshNetworkWatcher interface {
	WatchNetwork(context.Context) iter.Seq2[string, error]
}

type meshCredentialExchanger interface {
	IssuePeerCredentialGrant(
		ctx context.Context,
		hostID string,
		tlsFingerprint string,
		token string,
		relayURL string,
		requesterHostID string,
	) (string, error)
}

type meshPeerCredentialBackend interface {
	PendingPeerCredentialRequests(
		ctx context.Context,
		hostID string,
		tlsFingerprint string,
	) ([]applecloud.CloudCredentialRequest, error)
	SyncPeerCredentialGrants(
		ctx context.Context,
		hostID string,
		tlsFingerprint string,
		grants []applecloud.CloudPeerGrantInput,
	) error
}

type meshPeerRequestVerifier interface {
	VerifyPeerCredentialRequest(
		ctx context.Context,
		hostID string,
		tlsFingerprint string,
		requesterHostID string,
	) (applecloud.CloudCredentialRequest, error)
}

type meshPeerRequestRevoker interface {
	RevokePeerCredentialRequest(ctx context.Context, hostID string, targetHostID string) error
}

type meshRegistrarBackend interface {
	Status(context.Context) (applecloud.AccountStatus, error)
	DevicePublicKey(context.Context, string) (string, error)
	PushSelfHost(context.Context, applecloud.CloudHostCard) error
	PutSelfHostSecrets(context.Context, string, string, string, string) error
	RemoveSelfHost(context.Context, string, string) error
}

type meshPeerTokenEntry struct {
	ID    string `json:"id"`
	Token string `json:"token"`
}

type meshTokenCache struct {
	ID           string                        `json:"id,omitempty"`
	HostID       string                        `json:"host_id"`
	AccountScope string                        `json:"account_scope,omitempty"`
	Token        string                        `json:"token,omitempty"`
	Peers        map[string]meshPeerTokenEntry `json:"peers,omitempty"`
}

type meshRegistrar struct {
	backend          meshRegistrarBackend
	hostID           string
	instanceID       string
	tokenPath        string
	buildCard        func() applecloud.CloudHostCard
	ensureSecret     func(context.Context, string) (string, string, error)
	ensurePeerGrants func(context.Context, string, []applecloud.CloudCredentialRequest) ([]applecloud.CloudPeerGrantInput, error)
	revokeSecret     func(context.Context, string) error
	onNetworkChanged func()
	logf             func(string, ...any)
	now              func() time.Time
	heartbeat        time.Duration
	lease            time.Duration
	opTimeout        time.Duration
	retryBackoff     func(int) time.Duration
	wake             chan struct{}
	secretsWake      chan struct{}
	syncReq          chan chan error
	cancel           context.CancelFunc
	done             chan struct{}

	published        bool
	accountScope     string
	signedOutRevoked bool
	lastErr          string
	retryAttempt     int
	retryTimer       *time.Timer
	retryC           <-chan time.Time
}

const defaultMeshOpTimeout = 25 * time.Second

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
	instanceID string,
	tokenPath string,
	buildCard func() applecloud.CloudHostCard,
	ensureSecret func(context.Context, string) (string, string, error),
) *meshRegistrar {
	return &meshRegistrar{
		backend:      backend,
		hostID:       strings.TrimSpace(hostID),
		instanceID:   strings.TrimSpace(instanceID),
		tokenPath:    tokenPath,
		buildCard:    buildCard,
		ensureSecret: ensureSecret,
		now:          time.Now,
		heartbeat:    applecloud.HostHeartbeatInterval,
		lease:        applecloud.HostLeaseDuration,
		opTimeout:    defaultMeshOpTimeout,
		retryBackoff: defaultMeshRetryBackoff,
		wake:         make(chan struct{}, 1),
		secretsWake:  make(chan struct{}, 1),
		syncReq:      make(chan chan error, 4),
		done:         make(chan struct{}),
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
	var kvsDebounce *time.Timer
	defer func() {
		if netDebounce != nil {
			netDebounce.Stop()
		}
		if kvsDebounce != nil {
			kvsDebounce.Stop()
		}
	}()
	for sig, err := range watcher.WatchNetwork(ctx) {
		if ctx.Err() != nil || err != nil {
			return
		}
		if sig == "icloud-kvs-change" || sig == "icloud-ck-change" {
			// A peer (e.g. Kong Mobile) may have just posted a credential
			// request. Re-evaluate encrypted grants promptly without
			// republishing our own host card (which would bounce KVS/CloudKit writes).
			if kvsDebounce != nil {
				kvsDebounce.Stop()
			}
			kvsDebounce = time.AfterFunc(250*time.Millisecond, func() {
				if ctx.Err() != nil {
					return
				}
				r.wakeSecretsNow()
			})
			continue
		}
		if r.onNetworkChanged == nil {
			continue
		}
		if netDebounce != nil {
			netDebounce.Stop()
		}
		netDebounce = time.AfterFunc(500*time.Millisecond, func() {
			if ctx.Err() != nil {
				return
			}
			r.onNetworkChanged()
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

func (r *meshRegistrar) wakeSecretsNow() {
	if r == nil {
		return
	}
	select {
	case r.secretsWake <- struct{}{}:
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

	runPublish := func() error {
		opCtx, cancel := r.opContext(ctx)
		err, retryable := r.publish(opCtx)
		cancel()
		if retryable && ctx.Err() == nil {
			r.scheduleRetryLocked()
		} else {
			r.clearRetryLocked()
		}
		return err
	}
	runSecrets := func() {
		opCtx, cancel := r.opContext(ctx)
		retryable := r.syncPeerSecrets(opCtx)
		cancel()
		if retryable && ctx.Err() == nil {
			r.scheduleRetryLocked()
		} else if !retryable {
			r.clearRetryLocked()
		}
	}

	_ = runPublish()
	for {
		select {
		case <-ctx.Done():
			r.removeSelf()
			return
		case <-ticker.C:
			_ = runPublish()
		case <-r.retryC:
			r.retryTimer = nil
			r.retryC = nil
			_ = runPublish()
		case <-r.wake:
			_ = runPublish()
		case <-r.secretsWake:
			runSecrets()
		case reply := <-r.syncReq:
			waiters := []chan error{reply}
			for {
				select {
				case extra := <-r.syncReq:
					waiters = append(waiters, extra)
				default:
					goto publishNow
				}
			}
		publishNow:
			err := runPublish()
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

func (r *meshRegistrar) clearError() {
	r.lastErr = ""
}

func (r *meshRegistrar) syncPeerSecrets(ctx context.Context) (retryable bool) {
	if !r.published {
		_, retryable = r.publish(ctx)
		return retryable
	}
	status, err := r.backend.Status(ctx)
	if err != nil {
		r.reportError("status", err)
		return true
	}
	if status.State != "available" {
		if status.State == "signed_out" {
			r.revokeForSignedOut(ctx)
			return false
		}
		return status.State == "temporarily_unavailable"
	}
	accountScope := strings.TrimSpace(status.AccountScope)
	if accountScope == "" {
		return true
	}
	if r.accountScope != "" && r.accountScope != accountScope {
		_, retryable = r.publish(ctx)
		return retryable
	}
	card := r.buildCard()
	if peerBackend, ok := r.backend.(meshPeerCredentialBackend); ok && r.ensurePeerGrants != nil {
		reqs, err := peerBackend.PendingPeerCredentialRequests(ctx, r.hostID, card.TLSFingerprint)
		if err != nil {
			r.reportError("pendingPeerCredentialRequests", err)
			return true
		}
		grants, err := r.ensurePeerGrants(ctx, accountScope, reqs)
		if err != nil {
			r.reportError("ensurePeerGrants", err)
			return true
		}
		if err := peerBackend.SyncPeerCredentialGrants(ctx, r.hostID, card.TLSFingerprint, grants); err != nil {
			r.reportError("syncPeerCredentialGrants", err)
			return true
		}
		r.clearError()
		return false
	}
	token, relayURL, err := r.ensureSecret(ctx, accountScope)
	if err != nil {
		r.reportError("ensureSecret", err)
		return true
	}
	if err := r.backend.PutSelfHostSecrets(ctx, r.hostID, card.TLSFingerprint, token, relayURL); err != nil {
		r.reportError("putSelfHostSecrets", err)
		return true
	}
	r.clearError()
	return false
}

func (r *meshRegistrar) publish(ctx context.Context) (retErr error, retryable bool) {
	status, err := r.backend.Status(ctx)
	if err != nil {
		// A transient CloudKit or keychain failure says nothing about the
		// account lifecycle. Keep the last confirmed account and credential.
		r.reportError("status", err)
		return err, true
	}
	if status.State != "available" {
		if status.State == "signed_out" {
			r.revokeForSignedOut(ctx)
			return nil, false
		}
		return nil, status.State == "temporarily_unavailable"
	}
	accountScope := strings.TrimSpace(status.AccountScope)
	if accountScope == "" {
		return errors.New("iCloud account scope is unavailable"), true
	}
	r.signedOutRevoked = false
	if r.accountScope != "" && r.accountScope != accountScope {
		if err := r.revokeSecretForAccount(ctx, accountScope); err != nil {
			r.reportError("revokeSecret", err)
			return err, true
		}
		r.accountScope = ""
	}
	peerBackend, usePerPeer := r.backend.(meshPeerCredentialBackend)
	usePerPeer = usePerPeer && r.ensurePeerGrants != nil
	var legacyToken, relayURL string
	if !usePerPeer {
		legacyToken, relayURL, err = r.ensureSecret(ctx, accountScope)
		if err != nil {
			r.reportError("ensureSecret", err)
			return err, true
		}
	}
	r.accountScope = accountScope

	now := r.now().UTC()
	devicePublicKey, err := r.backend.DevicePublicKey(ctx, r.hostID)
	if err != nil || strings.TrimSpace(devicePublicKey) == "" {
		if err != nil {
			r.reportError("devicePublicKey", err)
			return err, true
		}
		return errors.New("iCloud device public key is unavailable"), true
	}
	card := r.buildCard()
	card.SchemaVersion = applecloud.CurrentHostCardSchemaVersion
	card.HostID = r.hostID
	card.InstanceID = r.instanceID
	card.DevicePublicKey = devicePublicKey
	card.UpdatedAtUnix = now.Unix()
	card.LeaseExpiresAtUnix = now.Add(r.lease).Unix()
	if !usePerPeer {
		card.SupportsRelay = strings.TrimSpace(relayURL) != ""
	}
	if card.SupportsRelay {
		relayEndpoint := FormatRelayEndpoint(r.hostID)
		if relayEndpoint != "" && !slices.Contains(card.Endpoints, relayEndpoint) {
			card.Endpoints = append(card.Endpoints, relayEndpoint)
		}
	}
	if err := r.backend.PushSelfHost(ctx, card); err != nil {
		r.reportError("pushSelfHost", err)
		return err, true
	}
	if usePerPeer {
		reqs, err := peerBackend.PendingPeerCredentialRequests(ctx, r.hostID, card.TLSFingerprint)
		if err != nil {
			r.reportError("pendingPeerCredentialRequests", err)
			return err, true
		}
		grants, err := r.ensurePeerGrants(ctx, accountScope, reqs)
		if err != nil {
			r.reportError("ensurePeerGrants", err)
			return err, true
		}
		if err := peerBackend.SyncPeerCredentialGrants(ctx, r.hostID, card.TLSFingerprint, grants); err != nil {
			r.reportError("syncPeerCredentialGrants", err)
			return err, true
		}
		r.clearError()
		r.published = true
		return nil, false
	}
	// The native implementation compares existing encrypted grants and only
	// writes KVS entries that are missing or changed. Re-evaluating this on
	// each heartbeat lets peers that appeared later receive their grant.
	if err := r.backend.PutSelfHostSecrets(ctx, r.hostID, card.TLSFingerprint, legacyToken, relayURL); err != nil {
		r.reportError("putSelfHostSecrets", err)
		return err, true
	}
	r.clearError()
	r.published = true
	return nil, false
}

func (r *meshRegistrar) revokeForSignedOut(ctx context.Context) {
	if r.signedOutRevoked {
		return
	}
	if err := r.revokeSecretForAccount(ctx, ""); err != nil {
		// revokeCurrentMeshCredential keeps its cache until the server revokes
		// the paired client. Retry on the next heartbeat.
		return
	}
	r.accountScope = ""
	r.signedOutRevoked = true
}

func (r *meshRegistrar) revokeSecretForAccount(ctx context.Context, accountScope string) error {
	if r.revokeSecret == nil {
		return nil
	}
	return r.revokeSecret(ctx, accountScope)
}

func (r *meshRegistrar) removeSelf() {
	if !r.published {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = r.backend.RemoveSelfHost(ctx, r.hostID, r.instanceID)
}

func (s *Server) startMeshRegistrar(ctx context.Context) {
	if s == nil {
		return
	}
	s.mu.Lock()
	backend := s.meshBackend
	s.mu.Unlock()
	if backend == nil {
		if isTestBinary() {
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
		s.instanceID,
		filepath.Join(s.cfg.StateDir, "icloud-mesh-token.json"),
		s.meshHostCard,
		s.ensureMeshSecret,
	)
	registrar.ensurePeerGrants = s.ensureICloudPeerGrants
	registrar.revokeSecret = s.revokeMeshCredentialForAccount
	registrar.onNetworkChanged = s.onOSNetworkChanged
	if s.logger != nil {
		registrar.logf = s.logger.Printf
	}
	s.mu.Lock()
	s.meshRegistrar = registrar
	s.mu.Unlock()
	registrar.start(ctx)
}

func (s *Server) revokeCurrentMeshCredential(ctx context.Context) error {
	return s.revokeMeshCredentialForAccount(ctx, "")
}

func (s *Server) revokeMeshCredentialForAccount(ctx context.Context, accountScope string) error {
	s.meshSecretMu.Lock()
	defer s.meshSecretMu.Unlock()

	tokenPath := filepath.Join(s.cfg.StateDir, "icloud-mesh-token.json")
	cached := readMeshTokenCache(tokenPath)
	accountScope = strings.TrimSpace(accountScope)
	if accountScope != "" && strings.TrimSpace(cached.AccountScope) == accountScope {
		return nil
	}
	return s.revokeMeshCredentialCacheLocked(ctx, tokenPath, cached)
}

func (s *Server) revokeMeshCredentialCacheLocked(
	ctx context.Context,
	tokenPath string,
	cached meshTokenCache,
) error {
	var ids []string
	if id := strings.TrimSpace(cached.ID); id != "" {
		ids = append(ids, id)
	}
	for _, entry := range cached.Peers {
		if id := strings.TrimSpace(entry.ID); id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	for _, id := range ids {
		removed, err := s.pairing.revoke(id)
		if err != nil {
			return err
		}
		if removed {
			if s.remoteHost != nil {
				s.remoteHost.RevokePairedClient(id)
			}
			s.disconnectPairedClient(id)
			s.mu.Lock()
			s.broadcastAllLocked("pairing_changed", map[string]any{"revoked_id": id})
			s.mu.Unlock()
		}
	}
	if err := os.Remove(tokenPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (s *Server) onPairedClientRevoked(cred pairedCredential) {
	if s == nil || strings.TrimSpace(cred.ID) == "" {
		return
	}
	tokenPath := filepath.Join(s.cfg.StateDir, "icloud-mesh-token.json")
	s.meshSecretMu.Lock()
	cached := readMeshTokenCache(tokenPath)
	modified := false
	if strings.TrimSpace(cached.ID) == cred.ID {
		cached.ID = ""
		cached.Token = ""
		modified = true
	}
	for peerID, entry := range cached.Peers {
		if strings.TrimSpace(entry.ID) == cred.ID || (cred.ICloudPeerID != "" && peerID == cred.ICloudPeerID) {
			delete(cached.Peers, peerID)
			modified = true
		}
	}
	if modified {
		if strings.TrimSpace(cached.ID) == "" && len(cached.Peers) == 0 {
			_ = os.Remove(tokenPath)
		} else {
			_ = writeMeshTokenCache(tokenPath, cached)
		}
	}
	s.meshSecretMu.Unlock()

	if peerID := strings.TrimSpace(cred.ICloudPeerID); peerID != "" {
		s.mu.Lock()
		reg := s.meshRegistrar
		backend := s.meshBackend
		hostID := strings.TrimSpace(s.hostID)
		s.mu.Unlock()
		if reg != nil && reg.backend != nil {
			backend = reg.backend
		}
		if revoker, ok := backend.(meshPeerRequestRevoker); ok && revoker != nil && hostID != "" {
			go func() {
				bgCtx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
				defer cancel()
				_ = revoker.RevokePeerCredentialRequest(bgCtx, peerID, hostID)
			}()
		}
	}
}

func (s *Server) stopMeshRegistrar() {
	if s == nil {
		return
	}
	s.mu.Lock()
	registrar := s.meshRegistrar
	s.meshRegistrar = nil
	s.mu.Unlock()
	if registrar != nil {
		registrar.stop()
	}
}

func (s *Server) meshHostCard() applecloud.CloudHostCard {
	s.mu.Lock()
	defer s.mu.Unlock()
	endpoints := make([]string, 0, len(s.network.LANAddresses)+len(s.network.TailscaleAddresses)+len(s.network.P2PAddresses))
	endpoints = append(endpoints, s.network.LANAddresses...)
	endpoints = append(endpoints, s.network.TailscaleAddresses...)
	endpoints = append(endpoints, s.network.P2PAddresses...)
	endpoints = SortEndpointsByPreference(uniqueTrimmedStrings(endpoints))
	capsJSON := ""
	if caps := s.nodeCapabilitiesLocked(); caps != nil {
		if raw, err := json.Marshal(caps); err == nil {
			capsJSON = string(raw)
		}
	}
	return applecloud.CloudHostCard{
		Label:            s.currentHostLabelLocked(),
		Endpoints:        endpoints,
		TLSFingerprint:   strings.TrimSpace(s.network.TLSFingerprint),
		Platform:         platformName(runtime.GOOS),
		SupportsRelay:    s.network.RelayState == "connected" && strings.TrimSpace(s.settings.RelayURL) != "",
		IrohRelayURL:     strings.TrimSpace(s.network.IrohRelayURL),
		IrohDirectAddrs:  FilterPublishableIrohDirectAddrs(s.network.IrohDirectAddrs),
		CapabilitiesJSON: capsJSON,
	}
}

func platformName(goos string) string {
	switch strings.TrimSpace(goos) {
	case "darwin":
		return "macos"
	case "ios":
		return "ios"
	default:
		return strings.TrimSpace(goos)
	}
}

func (s *Server) ensureMeshSecret(ctx context.Context, accountScope string) (string, string, error) {
	s.meshSecretMu.Lock()
	defer s.meshSecretMu.Unlock()

	token, _, _, err := s.ensureICloudMeshCredentialLocked(
		ctx,
		"iCloud Mesh",
		"",
		accountScope,
	)
	if err != nil {
		return "", "", err
	}
	return token, strings.TrimSpace(s.currentRelayURL()), nil
}

func (s *Server) ensureICloudPeerGrants(
	ctx context.Context,
	accountScope string,
	reqs []applecloud.CloudCredentialRequest,
) ([]applecloud.CloudPeerGrantInput, error) {
	if len(reqs) == 0 {
		return nil, nil
	}
	relayURL := strings.TrimSpace(s.currentRelayURL())
	out := make([]applecloud.CloudPeerGrantInput, 0, len(reqs))
	var changedSummaries []PairedClientSummary

	s.meshSecretMu.Lock()
	for _, req := range reqs {
		peerID := strings.TrimSpace(req.RequesterHostID)
		if peerID == "" {
			continue
		}
		token, summary, changed, err := s.ensureICloudPeerCredentialLocked(
			ctx,
			peerID,
			req.RequesterLabel,
			accountScope,
		)
		if err != nil {
			s.meshSecretMu.Unlock()
			return nil, err
		}
		out = append(out, applecloud.CloudPeerGrantInput{
			RequesterHostID: peerID,
			Token:           token,
			RelayURL:        relayURL,
		})
		if changed {
			changedSummaries = append(changedSummaries, summary)
		}
	}
	s.meshSecretMu.Unlock()

	for _, summary := range changedSummaries {
		s.applyDesktopPermissionChange(summary)
		s.mu.Lock()
		s.broadcastAllLocked("pairing_changed", map[string]any{"paired_client": summary})
		s.mu.Unlock()
	}
	return out, nil
}

func (s *Server) ensureICloudPeerSecret(
	ctx context.Context,
	peerID string,
	label string,
	accountScope string,
) (string, string, PairedClientSummary, bool, error) {
	s.meshSecretMu.Lock()
	token, summary, changed, err := s.ensureICloudPeerCredentialLocked(ctx, peerID, label, accountScope)
	s.meshSecretMu.Unlock()
	if err != nil {
		return "", "", PairedClientSummary{}, false, err
	}
	return token, strings.TrimSpace(s.currentRelayURL()), summary, changed, nil
}

func (s *Server) ensureICloudPeerCredentialLocked(
	ctx context.Context,
	peerID string,
	label string,
	accountScope string,
) (string, PairedClientSummary, bool, error) {
	peerID = strings.TrimSpace(peerID)
	if peerID == "" {
		return s.ensureICloudMeshCredentialLocked(ctx, label, "", accountScope)
	}
	tokenPath := filepath.Join(s.cfg.StateDir, "icloud-mesh-token.json")
	cached := readMeshTokenCache(tokenPath)
	currentScope, err := s.currentAppleCloudAccountScope(ctx)
	if err != nil {
		return "", PairedClientSummary{}, false, err
	}
	requestedScope := strings.TrimSpace(accountScope)
	if requestedScope != "" && requestedScope != currentScope {
		return "", PairedClientSummary{}, false, errors.New("requested iCloud account scope is stale")
	}
	accountScope = currentScope
	if accountScope == "" {
		return "", PairedClientSummary{}, false, errors.New("iCloud account scope is unavailable")
	}
	hasCached := strings.TrimSpace(cached.ID) != "" || len(cached.Peers) > 0
	if hasCached && strings.TrimSpace(cached.AccountScope) != accountScope {
		if err := s.revokeMeshCredentialCacheLocked(ctx, tokenPath, cached); err != nil {
			return "", PairedClientSummary{}, false, err
		}
		cached = meshTokenCache{}
	}
	if cached.Peers == nil {
		cached.Peers = map[string]meshPeerTokenEntry{}
	}

	// Reuse existing per-peer credential when still valid in paired-clients.json.
	if entry, ok := cached.Peers[peerID]; ok && entry.Token != "" {
		cred, valid := s.pairing.authenticateInfo(entry.Token)
		isGeneral := cred.Purpose == "" || cred.Purpose == PairingPurposeGeneral
		if valid && cred.ID == entry.ID && isGeneral {
			_, summary, changed, err := s.pairing.ensureICloudPeer(peerID, label, cred.ID)
			if err != nil {
				return "", PairedClientSummary{}, false, err
			}
			return entry.Token, summary, changed, nil
		}
		delete(cached.Peers, peerID)
	}

	// Adopt a legacy single shared "iCloud Mesh" credential in-place for the
	// first peer so existing clients keep working without losing view/control
	// permissions or leaving an orphaned "iCloud Mesh" row behind.
	if cached.Token != "" && strings.TrimSpace(cached.ID) != "" {
		cred, valid := s.pairing.authenticateInfo(cached.Token)
		isGeneral := cred.Purpose == "" || cred.Purpose == PairingPurposeGeneral
		if valid && cred.ID == cached.ID && isGeneral && (cred.ICloudPeerID == "" || cred.ICloudPeerID == peerID) {
			_, summary, changed, err := s.pairing.ensureICloudPeer(peerID, label, cred.ID)
			if err != nil {
				return "", PairedClientSummary{}, false, err
			}
			adoptedToken := cached.Token
			cached.Peers[peerID] = meshPeerTokenEntry{ID: summary.ID, Token: adoptedToken}
			cached.ID = ""
			cached.Token = ""
			cached.HostID = s.hostID
			cached.AccountScope = accountScope
			if err := writeMeshTokenCache(tokenPath, cached); err != nil {
				return "", PairedClientSummary{}, false, err
			}
			return adoptedToken, summary, changed, nil
		}
		cached.ID = ""
		cached.Token = ""
	}

	// Mint a dedicated credential for this iCloud peer device.
	token, summary, changed, err := s.pairing.ensureICloudPeer(peerID, label, "")
	if err != nil {
		return "", PairedClientSummary{}, false, err
	}
	if token == "" {
		// An orphaned paired-clients.json entry matched peerID without a cached
		// raw token; revoke and re-issue cleanly so we can seal it to the peer.
		if summary.ID != "" {
			_, _ = s.pairing.revoke(summary.ID)
		}
		token, summary, changed, err = s.pairing.ensureICloudPeer(peerID, label, "")
		if err != nil {
			return "", PairedClientSummary{}, false, err
		}
	}
	if token == "" {
		return "", summary, false, errors.New("iCloud Mesh credential token is unavailable")
	}
	cached.HostID = s.hostID
	cached.AccountScope = accountScope
	cached.Peers[peerID] = meshPeerTokenEntry{ID: summary.ID, Token: token}
	if err := writeMeshTokenCache(tokenPath, cached); err != nil {
		return "", PairedClientSummary{}, false, err
	}
	return token, summary, changed, nil
}

func (s *Server) ensureICloudMeshCredential(
	ctx context.Context,
	label string,
	existingID string,
	accountScope string,
) (string, PairedClientSummary, bool, error) {
	s.meshSecretMu.Lock()
	defer s.meshSecretMu.Unlock()
	return s.ensureICloudMeshCredentialLocked(ctx, label, existingID, accountScope)
}

func (s *Server) ensureICloudMeshCredentialLocked(
	ctx context.Context,
	label string,
	existingID string,
	accountScope string,
) (string, PairedClientSummary, bool, error) {
	tokenPath := filepath.Join(s.cfg.StateDir, "icloud-mesh-token.json")
	cached := readMeshTokenCache(tokenPath)
	currentScope, err := s.currentAppleCloudAccountScope(ctx)
	if err != nil {
		return "", PairedClientSummary{}, false, err
	}
	requestedScope := strings.TrimSpace(accountScope)
	if requestedScope != "" && requestedScope != currentScope {
		return "", PairedClientSummary{}, false, errors.New("requested iCloud account scope is stale")
	}
	accountScope = currentScope
	if accountScope == "" {
		return "", PairedClientSummary{}, false, errors.New("iCloud account scope is unavailable")
	}
	if strings.TrimSpace(cached.ID) != "" &&
		strings.TrimSpace(cached.AccountScope) != accountScope {
		if err := s.revokeMeshCredentialCacheLocked(ctx, tokenPath, cached); err != nil {
			return "", PairedClientSummary{}, false, err
		}
		cached = meshTokenCache{}
	}
	if cached.Token != "" {
		credential, ok := s.pairing.authenticateInfo(cached.Token)
		isGeneral := credential.Purpose == "" || credential.Purpose == PairingPurposeGeneral
		if ok && credential.ID == cached.ID && isGeneral &&
			(strings.TrimSpace(existingID) == "" || credential.ID == strings.TrimSpace(existingID)) {
			return cached.Token, summaryFromCredential(credential), false, nil
		}
		if err := s.revokeMeshCredentialCacheLocked(ctx, tokenPath, cached); err != nil {
			return "", PairedClientSummary{}, false, err
		}
	}

	token, summary, changed, err := s.pairing.ensureICloudMesh(label, existingID)
	if err != nil {
		return "", PairedClientSummary{}, false, err
	}
	if token == "" {
		return "", summary, false, errors.New("iCloud Mesh credential token is unavailable")
	}
	if err := writeMeshTokenCache(tokenPath, meshTokenCache{
		ID:           summary.ID,
		HostID:       s.hostID,
		AccountScope: accountScope,
		Token:        token,
	}); err != nil {
		return "", PairedClientSummary{}, false, err
	}
	return token, summary, changed, nil
}

func (s *Server) currentAppleCloudAccountScope(ctx context.Context) (string, error) {
	if s == nil {
		return "", errors.New("iCloud account status is unavailable")
	}
	if s.cfg.AppleCloudStatus != nil {
		return accountScopeFromStatus(s.cfg.AppleCloudStatus(ctx))
	}
	s.mu.Lock()
	backend := s.meshBackend
	s.mu.Unlock()
	if backend != nil {
		return accountScopeFromStatus(backend.Status(ctx))
	}
	service, err := applecloud.NewService()
	if err != nil {
		return "", err
	}
	return accountScopeFromStatus(service.Status(ctx))
}

func accountScopeFromStatus(status applecloud.AccountStatus, err error) (string, error) {
	if err != nil {
		return "", err
	}
	if status.State != "available" {
		if strings.TrimSpace(status.State) == "" {
			return "", errors.New("iCloud account status is unavailable")
		}
		return "", errors.New("iCloud account is " + status.State)
	}
	scope := strings.TrimSpace(status.AccountScope)
	if scope == "" {
		return "", errors.New("iCloud account scope is unavailable")
	}
	return scope, nil
}

func (s *Server) currentRelayURL() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.network.RelayState != "connected" {
		return ""
	}
	return strings.TrimSpace(s.settings.RelayURL)
}

func readMeshTokenCache(path string) meshTokenCache {
	data, err := os.ReadFile(path)
	if err != nil {
		return meshTokenCache{}
	}
	var cached meshTokenCache
	if json.Unmarshal(data, &cached) != nil {
		return meshTokenCache{}
	}
	return cached
}

func writeMeshTokenCache(path string, cached meshTokenCache) error {
	data, err := json.MarshalIndent(cached, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(data, '\n'), 0600)
}

// handleICloudExchange serves POST /api/icloud/exchange over LAN, Tailscale,
// and Iroh P2P. It never trusts the HTTP request alone: the server verifies
// the requester's signed credential request directly in its own CloudKit
// Private Database (same Apple ID) and returns only an HPKE-encrypted grant
// addressed to the requester's Keychain public key.
func (s *Server) handleICloudExchange(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		RequesterHostID string `json:"requester_host_id"`
		TargetHostID    string `json:"target_host_id"`
		RequesterLabel  string `json:"requester_label,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	requesterID := strings.TrimSpace(req.RequesterHostID)
	targetID := strings.TrimSpace(req.TargetHostID)
	requesterLabel := truncatePairedLabel(req.RequesterLabel)
	if requesterID == "" || (targetID != "" && targetID != strings.TrimSpace(s.hostID)) {
		http.Error(w, "invalid requester or target", http.StatusBadRequest)
		return
	}
	if !s.allowICloudExchangeRate(r.RemoteAddr) {
		http.Error(w, "rate limited", http.StatusTooManyRequests)
		return
	}
	grantJSON, err := s.exchangeICloudCredential(r.Context(), requesterID, requesterLabel)
	if err != nil {
		http.Error(w, "credential exchange unavailable", http.StatusServiceUnavailable)
		return
	}
	if strings.TrimSpace(grantJSON) == "" {
		http.Error(w, "no matching iCloud credential request", http.StatusNotFound)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"grant_json": grantJSON,
	})
}

func (s *Server) handleICloudSync(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		SecretsOnly bool `json:"secrets_only"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&req)
	}
	s.mu.Lock()
	reg := s.meshRegistrar
	s.mu.Unlock()
	if reg == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "published": false})
		return
	}
	if req.SecretsOnly {
		reg.wakeSecretsNow()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "published": false, "secrets_woken": true})
		return
	}
	if err := reg.syncNow(r.Context()); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "published": true})
}

func (s *Server) allowICloudExchangeRate(remoteAddr string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if s.icloudExchangeWindow.IsZero() || now.Sub(s.icloudExchangeWindow) >= time.Minute {
		s.icloudExchangeWindow = now
		s.icloudExchangeCount = 0
	}
	if s.icloudExchangeCount >= 30 {
		return false
	}
	s.icloudExchangeCount++
	_ = remoteAddr
	return true
}

func (s *Server) exchangeICloudCredential(ctx context.Context, requesterHostID, requesterLabel string) (string, error) {
	s.mu.Lock()
	reg := s.meshRegistrar
	backend := s.meshBackend
	tlsFP := strings.TrimSpace(s.network.TLSFingerprint)
	hostID := strings.TrimSpace(s.hostID)
	s.mu.Unlock()
	if reg != nil && reg.backend != nil {
		backend = reg.backend
	}
	exchanger, ok := backend.(meshCredentialExchanger)
	if !ok || exchanger == nil || hostID == "" || tlsFP == "" {
		return "", nil
	}
	scope, err := s.currentAppleCloudAccountScope(ctx)
	if err != nil {
		return "", err
	}
	if verifier, ok := backend.(meshPeerRequestVerifier); ok && verifier != nil {
		verifiedReq, err := verifier.VerifyPeerCredentialRequest(ctx, hostID, tlsFP, requesterHostID)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(verifiedReq.RequesterHostID) == "" {
			return "", nil
		}
		bestLabel := strings.TrimSpace(verifiedReq.RequesterLabel)
		if isGenericPairedClientLabel(bestLabel) && !isGenericPairedClientLabel(requesterLabel) {
			bestLabel = requesterLabel
		}
		token, relayURL, summary, changed, err := s.ensureICloudPeerSecret(ctx, requesterHostID, bestLabel, scope)
		if err != nil {
			return "", err
		}
		if changed {
			s.applyDesktopPermissionChange(summary)
			s.mu.Lock()
			s.broadcastAllLocked("pairing_changed", map[string]any{"paired_client": summary})
			s.mu.Unlock()
		}
		return exchanger.IssuePeerCredentialGrant(ctx, hostID, tlsFP, token, relayURL, requesterHostID)
	}
	token, relayURL, err := s.ensureMeshSecret(ctx, scope)
	if err != nil {
		return "", err
	}
	return exchanger.IssuePeerCredentialGrant(ctx, hostID, tlsFP, token, relayURL, requesterHostID)
}
