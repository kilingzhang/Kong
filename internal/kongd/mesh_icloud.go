//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"kong/internal/applecloud"
	"kong/internal/kongproto"
)

// icloudEntryCards returns the cards the account's devices published in its
// zone, each with a device key.
func icloudEntryCards(entries []applecloud.CloudNodeEntry) []kongproto.NodeCard {
	out := make([]kongproto.NodeCard, 0, len(entries))
	for _, entry := range entries {
		var card kongproto.NodeCard
		if err := json.Unmarshal([]byte(entry.NodeCardJSON), &card); err != nil {
			continue
		}
		if card.HostID == "" {
			card.HostID = strings.TrimSpace(entry.HostID)
		}
		card = card.Normalized()
		if card.DeviceKey() == "" {
			continue
		}
		out = append(out, card)
	}
	return out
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

// isSameAppleCloudAccount reports whether a remembered account scope names
// the account the status reports, in its current or its legacy form.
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
