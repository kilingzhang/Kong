//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"kong/internal/applecloud"
	"kong/internal/kongdb"
	"kong/internal/kongproto"
	"net/http"
	"strings"
	"time"
)

func (s *Server) icloudOptOutSet() map[string]bool {
	if s == nil {
		return nil
	}
	s.meshOptOut.icloudOptOutMu.Lock()
	defer s.meshOptOut.icloudOptOutMu.Unlock()
	s.loadICloudOptOutsLocked()
	if len(s.meshOptOut.icloudOptOut) == 0 {
		return nil
	}
	cp := make(map[string]bool, len(s.meshOptOut.icloudOptOut))
	for k, v := range s.meshOptOut.icloudOptOut {
		cp[k] = v
	}
	return cp
}

func (s *Server) addICloudOptOut(hostID string) {
	if s == nil {
		return
	}
	norm := strings.ToLower(strings.TrimSpace(hostID))
	if norm == "" {
		return
	}
	s.meshOptOut.icloudOptOutMu.Lock()
	defer s.meshOptOut.icloudOptOutMu.Unlock()
	s.loadICloudOptOutsLocked()
	if s.meshOptOut.icloudOptOut[norm] {
		return
	}
	s.meshOptOut.icloudOptOut[norm] = true
	s.persistICloudOptOutsLocked()
}

func (s *Server) clearICloudOptOut(hostID string) bool {
	if s == nil {
		return false
	}
	norm := strings.ToLower(strings.TrimSpace(hostID))
	if norm == "" {
		return false
	}
	s.meshOptOut.icloudOptOutMu.Lock()
	defer s.meshOptOut.icloudOptOutMu.Unlock()
	s.loadICloudOptOutsLocked()
	if !s.meshOptOut.icloudOptOut[norm] {
		return false
	}
	delete(s.meshOptOut.icloudOptOut, norm)
	s.persistICloudOptOutsLocked()
	return true
}

func (s *Server) resetICloudOptOuts() {
	if s == nil {
		return
	}
	s.meshOptOut.icloudOptOutMu.Lock()
	defer s.meshOptOut.icloudOptOutMu.Unlock()
	s.meshOptOut.icloudOptOutLoaded = true
	s.meshOptOut.icloudOptOut = make(map[string]bool)
	s.persistICloudOptOutsLocked()
}

func (s *Server) wakeICloudMesh() {
	if s == nil {
		return
	}
	s.mu.Lock()
	reg := s.meshSync.meshRegistrar
	s.mu.Unlock()
	if reg != nil {
		reg.wakeNow()
	}
}

func (s *Server) deleteICloudNodeCardAsync(hostID string) {
	if s == nil {
		return
	}
	cleanID := strings.TrimSpace(hostID)
	if cleanID == "" || strings.EqualFold(cleanID, strings.TrimSpace(s.hostID)) {
		return
	}
	s.mu.Lock()
	var backend meshRegistrarBackend
	if s.meshSync.meshRegistrar != nil {
		backend = s.meshSync.meshRegistrar.backend
	}
	if backend == nil {
		backend = s.meshSync.meshBackend
	}
	logger := s.logger
	s.mu.Unlock()
	if backend == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := backend.DeleteNodeCard(ctx, cleanID); err != nil && logger != nil {
			logger.Printf("iCloud mesh delete removed peer card %s: %v", cleanID, err)
		}
	}()
}

func (s *Server) ensureICloudMeshCredential(
	ctx context.Context,
	label string,
	existingID string,
	accountScope string,
) (string, kongproto.PairedClientSummary, bool, error) {
	s.meshSync.meshSecretMu.Lock()
	defer s.meshSync.meshSecretMu.Unlock()

	currentScope, legacyScope, err := s.currentAppleCloudAccountScopes(ctx)
	if err != nil {
		return "", kongproto.PairedClientSummary{}, false, err
	}
	requestedScope := strings.TrimSpace(accountScope)
	if requestedScope != "" && !isSameAppleCloudAccount(requestedScope, currentScope, legacyScope) {
		return "", kongproto.PairedClientSummary{}, false, errors.New("requested iCloud account scope is stale")
	}
	accountScope = currentScope
	if accountScope == "" {
		return "", kongproto.PairedClientSummary{}, false, errors.New("iCloud account scope is unavailable")
	}

	var idRow, hasIDRow = s.loadNodeIdentityRow()
	if hasIDRow && strings.TrimSpace(idRow.ICloudAccountScope) != "" && !isSameAppleCloudAccount(idRow.ICloudAccountScope, accountScope, legacyScope) {
		if err := s.revokeStoredICloudTokenLocked(idRow.ICloudTokenID); err != nil {
			return "", kongproto.PairedClientSummary{}, false, err
		}
		if err := s.revokeAllICloudTokensLocked(); err != nil {
			return "", kongproto.PairedClientSummary{}, false, err
		}
		idRow.ICloudAccountScope = ""
		idRow.ICloudTokenID = ""
		s.resetICloudOptOuts()
		if s.transports.hosts != nil {
			if changed, listOut := s.transports.hosts.clearICloudPeers(); changed {
				s.broadcastHostsChanged(listOut)
			}
		}
	}

	lookupID := strings.TrimSpace(existingID)
	if lookupID == "" && hasIDRow {
		lookupID = strings.TrimSpace(idRow.ICloudTokenID)
	}
	token, summary, changed, err := s.transports.pairing.ensureSharedICloudToken(label, lookupID)
	if err != nil {
		return "", kongproto.PairedClientSummary{}, false, err
	}
	if token == "" {
		return "", summary, false, errors.New("iCloud Mesh credential token is unavailable")
	}

	if hasIDRow && (idRow.ICloudAccountScope != accountScope || idRow.ICloudTokenID != summary.ID) {
		idRow.ICloudAccountScope = accountScope
		idRow.ICloudTokenID = summary.ID
		idRow.UpdatedAtMs = time.Now().UnixMilli()
		_ = s.db.UpsertNodeIdentity(idRow)
	}
	return token, summary, changed, nil
}

func (s *Server) loadNodeIdentityRow() (idRow kongdb.NodeIdentity, ok bool) {
	if s == nil || s.db == nil {
		return kongdb.NodeIdentity{}, false
	}
	r, exists, err := s.db.GetNodeIdentity()
	if err != nil || !exists {
		return kongdb.NodeIdentity{}, false
	}
	return r, true
}

func (s *Server) revokeStoredICloudTokenLocked(tokenID string) error {
	id := strings.TrimSpace(tokenID)
	if id == "" || s.transports.pairing == nil {
		return nil
	}
	removed, err := s.transports.pairing.revoke(id)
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
	return nil
}

func (s *Server) revokeAllICloudTokensLocked() error {
	if s == nil || s.transports.pairing == nil {
		return nil
	}
	ids, err := s.transports.pairing.revokeAllICloud()
	if err != nil {
		return err
	}
	for _, id := range ids {
		if s.remoteHost != nil {
			s.remoteHost.RevokePairedClient(id)
		}
		s.disconnectPairedClient(id)
		s.mu.Lock()
		s.broadcastAllLocked("pairing_changed", map[string]any{"revoked_id": id})
		s.mu.Unlock()
	}
	return nil
}

func (s *Server) revokeMeshCredentialForAccount(_ context.Context, nextAccountScope string) error {
	s.meshSync.meshSecretMu.Lock()
	idRow, ok := s.loadNodeIdentityRow()
	nextScope := strings.TrimSpace(nextAccountScope)
	if ok && nextScope != "" && strings.TrimSpace(idRow.ICloudAccountScope) == nextScope {
		s.meshSync.meshSecretMu.Unlock()
		return nil
	}
	var revokeErr error
	if ok && strings.TrimSpace(idRow.ICloudTokenID) != "" {
		revokeErr = s.revokeStoredICloudTokenLocked(idRow.ICloudTokenID)
	}
	if revokeErr == nil {
		revokeErr = s.revokeAllICloudTokensLocked()
	}
	if revokeErr == nil && ok && (idRow.ICloudAccountScope != "" || idRow.ICloudTokenID != "") {
		idRow.ICloudAccountScope = ""
		idRow.ICloudTokenID = ""
		idRow.UpdatedAtMs = time.Now().UnixMilli()
		_ = s.db.UpsertNodeIdentity(idRow)
	}
	s.meshSync.meshSecretMu.Unlock()

	if revokeErr != nil {
		return revokeErr
	}
	s.resetICloudOptOuts()
	if s.transports.hosts != nil {
		if changed, listOut := s.transports.hosts.clearICloudPeers(); changed {
			s.broadcastHostsChanged(listOut)
		}
	}
	return nil
}

func (s *Server) onPairedClientRevoked(cred pairedCredential) {
	if s == nil || strings.TrimSpace(cred.ID) == "" {
		return
	}
	if cred.Kind == remoteExecTailscaleKind {
		peer := normalizeRemoteExecHost(strings.TrimPrefix(cred.PairingDeviceKey, remoteExecMeshKeyPrefix))
		if peer != "" {
			s.remoteExecState().setTrusted(peer, false)
		}
	}
	s.meshSync.meshSecretMu.Lock()
	idRow, ok := s.loadNodeIdentityRow()
	matched := ok && strings.TrimSpace(idRow.ICloudTokenID) == strings.TrimSpace(cred.ID)
	if matched {
		idRow.ICloudTokenID = ""
		idRow.UpdatedAtMs = time.Now().UnixMilli()
		_ = s.db.UpsertNodeIdentity(idRow)
	}
	s.meshSync.meshSecretMu.Unlock()

	if matched {
		s.mu.Lock()
		reg := s.meshSync.meshRegistrar
		s.mu.Unlock()
		if reg != nil {
			reg.wakeNow()
		}
	}
}

func isSameAppleCloudAccount(storedScope, currentScope, legacyScope string) bool {
	stored := strings.TrimSpace(storedScope)
	if stored == "" {
		return true
	}
	if cur := strings.TrimSpace(currentScope); cur != "" && stored == cur {
		return true
	}
	if leg := strings.TrimSpace(legacyScope); leg != "" && stored == leg {
		return true
	}
	return false
}

func (s *Server) currentAppleCloudAccountScopes(ctx context.Context) (string, string, error) {
	if s == nil {
		return "", "", errors.New("iCloud account status is unavailable")
	}
	if s.cfg.AppleCloudStatus != nil {
		return accountScopesFromStatus(s.cfg.AppleCloudStatus(ctx))
	}
	s.mu.Lock()
	backend := s.meshSync.meshBackend
	s.mu.Unlock()
	if backend != nil {
		return accountScopesFromStatus(backend.Status(ctx))
	}
	if s.shouldDisableRealAppleCloud() {
		return "", "", errors.New("iCloud account status is unavailable")
	}
	service, err := applecloud.NewService()
	if err != nil {
		return "", "", err
	}
	return accountScopesFromStatus(service.Status(ctx))
}

func accountScopesFromStatus(status applecloud.AccountStatus, err error) (string, string, error) {
	if err != nil {
		return "", "", err
	}
	if status.State != "available" {
		if strings.TrimSpace(status.State) == "" {
			return "", "", errors.New("iCloud account status is unavailable")
		}
		return "", "", errors.New("iCloud account is " + status.State)
	}
	scope := strings.TrimSpace(status.AccountScope)
	if scope == "" {
		return "", "", errors.New("iCloud account scope is unavailable")
	}
	return scope, strings.TrimSpace(status.LegacyAccountScope), nil
}

func (s *Server) handleICloudSync(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.mu.Lock()
	reg := s.meshSync.meshRegistrar
	s.mu.Unlock()
	if reg == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "published": false})
		return
	}
	if err := reg.syncNow(r.Context()); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "published": true})
}
