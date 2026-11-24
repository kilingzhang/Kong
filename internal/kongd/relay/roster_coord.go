package relay

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"

	"kong/internal/kongnet/mesh"
)

// rosterCoordinator stores monotonically versioned Ed25519-signed mesh rosters
// per NetworkID inside `kong relay serve` so Linux/Windows/macOS/iOS devices
// can coordinate membership with zero external services (Decision #4).
type rosterCoordinator struct {
	mu      sync.RWMutex
	rosters map[string]mesh.SignedRoster
}

func newRosterCoordinator() *rosterCoordinator {
	return &rosterCoordinator{
		rosters: make(map[string]mesh.SignedRoster),
	}
}

func VerifySignedRoster(r mesh.SignedRoster) error {
	if r.Version != 1 || strings.TrimSpace(r.NetworkID) == "" {
		return errors.New("invalid signed roster metadata")
	}
	if strings.TrimSpace(r.SignerPubKey) == "" || strings.TrimSpace(r.Signature) == "" {
		return errors.New("signed roster missing signer or signature")
	}
	pubRaw, err := hex.DecodeString(strings.ToLower(strings.TrimSpace(r.SignerPubKey)))
	if err != nil || len(pubRaw) != ed25519.PublicKeySize {
		return errors.New("invalid roster signer public key")
	}
	sig, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(r.Signature))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return errors.New("invalid roster signature encoding")
	}
	payload, err := canonicalRosterBytes(r)
	if err != nil {
		return err
	}
	if !ed25519.Verify(ed25519.PublicKey(pubRaw), payload, sig) {
		return errors.New("roster signature verification failed")
	}
	return nil
}

// SignRoster signs a mesh.SignedRoster with the coordinator/primary-Mac Ed25519 key.
func SignRoster(priv ed25519.PrivateKey, r mesh.SignedRoster) (mesh.SignedRoster, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return mesh.SignedRoster{}, errors.New("invalid ed25519 private key")
	}
	r.Version = 1
	r.NetworkID = strings.TrimSpace(r.NetworkID)
	pub := priv.Public().(ed25519.PublicKey)
	r.SignerPubKey = hex.EncodeToString(pub)
	r.Signature = ""
	payload, err := canonicalRosterBytes(r)
	if err != nil {
		return mesh.SignedRoster{}, err
	}
	r.Signature = base64.RawURLEncoding.EncodeToString(ed25519.Sign(priv, payload))
	return r, nil
}

func canonicalRosterBytes(r mesh.SignedRoster) ([]byte, error) {
	cp := r
	cp.Signature = ""
	raw, err := json.Marshal(cp)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len("kong.mesh.roster.v1\n")+len(raw))
	out = append(out, "kong.mesh.roster.v1\n"...)
	out = append(out, raw...)
	return out, nil
}

func (s *Server) handleMeshRoster(w http.ResponseWriter, r *http.Request) {
	if !s.authorize(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	switch r.Method {
	case http.MethodGet:
		netID := strings.TrimSpace(r.URL.Query().Get("net"))
		if netID == "" {
			http.Error(w, "missing net parameter", http.StatusBadRequest)
			return
		}
		s.roster.mu.RLock()
		snap, ok := s.roster.rosters[netID]
		s.roster.mu.RUnlock()
		if !ok {
			http.Error(w, "roster not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(snap)

	case http.MethodPost, http.MethodPut:
		body, err := io.ReadAll(io.LimitReader(r.Body, 512*1024))
		if err != nil {
			http.Error(w, "read body failed", http.StatusBadRequest)
			return
		}
		var incoming mesh.SignedRoster
		if err := json.Unmarshal(body, &incoming); err != nil {
			http.Error(w, "invalid roster json", http.StatusBadRequest)
			return
		}
		if err := VerifySignedRoster(incoming); err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		netID := strings.TrimSpace(incoming.NetworkID)
		s.roster.mu.Lock()
		existing, exists := s.roster.rosters[netID]
		if exists && incoming.Revision < existing.Revision {
			s.roster.mu.Unlock()
			http.Error(w, "stale roster revision", http.StatusConflict)
			return
		}
		s.roster.rosters[netID] = incoming
		s.roster.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "rev": incoming.Revision})

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}
