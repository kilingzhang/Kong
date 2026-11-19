//go:build !ios && !android

package kongd

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type principalKey struct{}

const (
	sessionCookieHost = "__Host-kong_session"
	sessionCookieHTTP = "kong_session"
)

func requestPrincipal(r *http.Request) string {
	if v, _ := r.Context().Value(principalKey{}).(string); v != "" {
		return v
	}
	p := principalFromContext(r.Context())
	switch p.Kind {
	case "paired_bearer":
		return p.PairedClientID
	case "tailscale_owner", "tailscale_identified":
		if p.TailnetLogin != "" {
			return "ts:" + p.TailnetLogin
		}
		if p.TailnetNode != "" {
			return "ts-node:" + p.TailnetNode
		}
		return "ts:" + p.Display
	case "login_server":
		return "login:" + p.LoginUser
	default:
		return ""
	}
}

func requestOwnsClient(r *http.Request, c *clientState) bool {
	p := requestPrincipal(r)
	return p == "" && sameUserManagement(principalFromContext(r.Context())) && c.Principal.UID != nil && *c.Principal.UID == os.Getuid()
}

type pairedCredential struct {
	ID        string    `json:"id"`
	Label     string    `json:"label"`
	CreatedAt time.Time `json:"created_at"`
}

type pairingService struct {
	mu          sync.Mutex
	path        string
	nonceHash   string
	pinHash     string
	pinFailures int
	expires     time.Time
	credentials map[string]pairedCredential
	loadErr     error
}

func newPairingService(dir string) *pairingService {
	p := &pairingService{path: filepath.Join(dir, "paired-clients.json"), credentials: map[string]pairedCredential{}}
	data, err := os.ReadFile(p.path)
	if err == nil {
		p.loadErr = json.Unmarshal(data, &p.credentials)
		if p.credentials == nil {
			p.credentials = map[string]pairedCredential{}
		}
	} else if !os.IsNotExist(err) {
		p.loadErr = err
	}
	return p
}

func secretHash(v string) string { h := sha256.Sum256([]byte(v)); return hex.EncodeToString(h[:]) }

func randomPIN6() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

func (p *pairingService) clearChallengeLocked() {
	p.nonceHash = ""
	p.pinHash = ""
	p.pinFailures = 0
	p.expires = time.Time{}
}

func (p *pairingService) create(card HostCard) (PairingInfo, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.loadErr != nil {
		return PairingInfo{}, p.loadErr
	}
	var clean []string
	for _, ep := range card.Endpoints {
		ep = strings.TrimSpace(ep)
		u, err := url.Parse(ep)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			continue
		}
		if ValidateRemoteEndpoint(ep) != nil {
			continue
		}
		clean = appendUniqueString(clean, ep)
	}
	if len(clean) == 0 {
		return PairingInfo{}, errors.New("A secure remote address is not available yet.")
	}
	pin, err := randomPIN6()
	if err != nil {
		return PairingInfo{}, err
	}
	nonce := randomHex(32)
	fp, _ := NormalizeTLSFingerprint(card.TLSFingerprint)
	bundle := PairingBundle{
		Version:   2,
		HostID:    strings.TrimSpace(card.HostID),
		Label:     strings.TrimSpace(card.Label),
		Endpoints: clean,
		TLSFP:     fp,
		Token:     nonce,
	}
	code, err := EncodePairingCode(bundle)
	if err != nil {
		return PairingInfo{}, err
	}
	p.nonceHash = secretHash(nonce)
	p.pinHash = secretHash(pin)
	p.pinFailures = 0
	p.expires = time.Now().Add(10 * time.Minute)
	return PairingInfo{
		Code:      code,
		PIN:       pin,
		Bundle:    bundle,
		ExpiresAt: p.expires,
	}, nil
}

func (p *pairingService) cancel() {
	p.mu.Lock()
	p.clearChallengeLocked()
	p.mu.Unlock()
}

func (p *pairingService) exchange(secret, label string) (string, error) {
	tok, _, err := p.exchangeSummary(secret, label)
	return tok, err
}

func (p *pairingService) issueCredentialLocked(label string) (string, PairedClientSummary, error) {
	if len(label) > 128 {
		return "", PairedClientSummary{}, errors.New("Client label is too long.")
	}
	token := randomHex(32)
	hash := secretHash(token)
	if len(p.credentials) >= 128 {
		return "", PairedClientSummary{}, errors.New("Too many paired clients.")
	}
	cred := pairedCredential{ID: randomHex(16), Label: strings.TrimSpace(label), CreatedAt: time.Now()}
	p.credentials[hash] = cred
	data, err := json.MarshalIndent(p.credentials, "", "  ")
	if err == nil {
		err = writeFileAtomic(p.path, data, 0600)
	}
	if err != nil {
		delete(p.credentials, hash)
		return "", PairedClientSummary{}, err
	}
	return token, PairedClientSummary{ID: cred.ID, Label: cred.Label, CreatedAt: cred.CreatedAt}, nil
}

func (p *pairingService) mint(label string) (string, PairedClientSummary, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.loadErr != nil {
		return "", PairedClientSummary{}, p.loadErr
	}
	return p.issueCredentialLocked(label)
}

func (p *pairingService) exchangeSummary(secret, label string) (string, PairedClientSummary, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.loadErr != nil {
		return "", PairedClientSummary{}, p.loadErr
	}
	secret = strings.TrimSpace(secret)
	if (p.nonceHash == "" && p.pinHash == "") || time.Now().After(p.expires) {
		p.clearChallengeLocked()
		return "", PairedClientSummary{}, errors.New("The pairing code is invalid or expired.")
	}
	h := secretHash(secret)
	nonceMatch := p.nonceHash != "" && validPairingSecret(secret) && h == p.nonceHash
	pinMatch := p.pinHash != "" && validPairingPIN(secret) && h == p.pinHash
	if !nonceMatch && !pinMatch {
		if p.pinHash != "" {
			p.pinFailures++
			if p.pinFailures >= 5 {
				p.clearChallengeLocked()
			}
		}
		return "", PairedClientSummary{}, errors.New("The pairing code is invalid or expired.")
	}
	token, summary, err := p.issueCredentialLocked(label)
	if err != nil {
		return "", PairedClientSummary{}, err
	}
	p.clearChallengeLocked()
	return token, summary, nil
}

func (p *pairingService) authenticate(token string) string {
	cred, ok := p.authenticateInfo(token)
	if !ok {
		return ""
	}
	return cred.ID
}

func (p *pairingService) authenticateInfo(token string) (pairedCredential, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if token == "" || p.loadErr != nil {
		return pairedCredential{}, false
	}
	cred, ok := p.credentials[secretHash(token)]
	return cred, ok && cred.ID != ""
}

func (p *pairingService) list() ([]PairedClientSummary, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.loadErr != nil {
		return nil, p.loadErr
	}
	out := make([]PairedClientSummary, 0, len(p.credentials))
	for _, c := range p.credentials {
		out = append(out, PairedClientSummary{
			ID:        c.ID,
			Label:     c.Label,
			CreatedAt: c.CreatedAt,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (p *pairingService) revoke(id string) (bool, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return false, errors.New("client id is required")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.loadErr != nil {
		return false, p.loadErr
	}
	targetHash := ""
	for h, c := range p.credentials {
		if c.ID == id {
			targetHash = h
			break
		}
	}
	if targetHash == "" {
		return false, nil
	}
	removed := p.credentials[targetHash]
	delete(p.credentials, targetHash)
	data, err := json.MarshalIndent(p.credentials, "", "  ")
	if err == nil {
		err = writeFileAtomic(p.path, data, 0600)
	}
	if err != nil {
		p.credentials[targetHash] = removed
		return false, err
	}
	return true, nil
}

func extractBearerOrSessionCookie(r *http.Request) (token string, fromCookie bool) {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		if tok := strings.TrimSpace(auth[7:]); tok != "" {
			return tok, false
		}
	}
	if c, err := r.Cookie(sessionCookieHost); err == nil && strings.TrimSpace(c.Value) != "" {
		return strings.TrimSpace(c.Value), true
	}
	if c, err := r.Cookie(sessionCookieHTTP); err == nil && strings.TrimSpace(c.Value) != "" {
		return strings.TrimSpace(c.Value), true
	}
	return "", false
}

func setPairedSessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	isHTTPS := r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	name := sessionCookieHTTP
	if isHTTPS {
		name = sessionCookieHost
	}
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPS,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   365 * 24 * 3600,
	})
}

func (s *Server) registerManagementRoutes(m *http.ServeMux) {
	m.HandleFunc("/api/settings", s.localManagement(s.handleSettings))
	m.HandleFunc("/api/client/preferences", s.localManagement(s.handleClientPreferences))
	m.HandleFunc("/api/clients/command", s.localManagement(s.handleClientCommand))
	m.HandleFunc("/api/clients/command/result", s.localManagement(s.handleCommandResult))
	m.HandleFunc("/api/network/login", s.localManagement(s.handleNetworkLogin))
	m.HandleFunc("/api/network/logout", s.localManagement(s.handleNetworkLogout))
	m.HandleFunc("/api/network/rename", s.localManagement(s.handleNetworkRename))
	m.HandleFunc("/api/pairing", s.localManagement(s.handlePairing))
	m.HandleFunc("/api/pairing/clients", s.localManagement(s.handlePairedClients))
}

func (s *Server) currentHostCardLocked() HostCard {
	var endpoints []string
	for _, a := range s.network.LANAddresses {
		if a = strings.TrimSpace(a); a != "" {
			endpoints = appendUniqueString(endpoints, a)
		}
	}
	for _, a := range s.network.PublicAddresses {
		if a = strings.TrimSpace(a); a != "" {
			endpoints = appendUniqueString(endpoints, a)
		}
	}
	for _, a := range s.network.TailscaleAddresses {
		if a = strings.TrimSpace(a); a != "" {
			endpoints = appendUniqueString(endpoints, a)
		}
	}
	for _, a := range s.network.P2PAddresses {
		if a = strings.TrimSpace(a); a != "" {
			endpoints = appendUniqueString(endpoints, a)
		}
	}
	if a := strings.TrimSpace(s.network.Address); a != "" {
		endpoints = appendUniqueString(endpoints, a)
	}
	return HostCard{
		HostID:         s.hostID,
		Label:          s.currentHostLabelLocked(),
		Endpoints:      endpoints,
		TLSFingerprint: s.network.TLSFingerprint,
	}
}

func (s *Server) handlePairing(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodDelete:
		s.pairing.cancel()
		w.WriteHeader(204)
	case http.MethodPost:
		s.mu.Lock()
		card := s.currentHostCardLocked()
		s.mu.Unlock()
		info, err := s.pairing.create(card)
		if err != nil {
			writeJSON(w, 409, map[string]string{"error": err.Error()})
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, info)
	default:
		http.Error(w, "method not allowed", 405)
	}
}

func (s *Server) handlePairedClients(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		list, err := s.pairing.list()
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"clients": list})
	case http.MethodPost:
		var req struct {
			Label string `json:"label"`
		}
		if r.Body != nil && r.ContentLength != 0 {
			if !decodeManagement(w, r, &req) {
				return
			}
		}
		tok, summary, err := s.pairing.mint(req.Label)
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		s.mu.Lock()
		s.broadcastAllLocked("pairing_changed", map[string]any{"paired_client": summary})
		s.mu.Unlock()
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, map[string]any{"token": tok, "client": summary})
	case http.MethodDelete:
		var req struct {
			ID string `json:"id"`
		}
		if !decodeManagement(w, r, &req) {
			return
		}
		removed, err := s.pairing.revoke(req.ID)
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		if removed {
			s.disconnectPairedClient(req.ID)
			s.mu.Lock()
			s.broadcastAllLocked("pairing_changed", map[string]any{"revoked_id": req.ID})
			s.mu.Unlock()
		}
		list, _ := s.pairing.list()
		writeJSON(w, 200, map[string]any{"revoked": removed, "clients": list})
	default:
		http.Error(w, "method not allowed", 405)
	}
}

func (s *Server) disconnectPairedClient(pairedID string) {
	pairedID = strings.TrimSpace(pairedID)
	if pairedID == "" {
		return
	}
	var toClose []*controlConn
	s.mu.Lock()
	for _, cl := range s.clients {
		if cl.Principal.PairedClientID == pairedID {
			if cl.ActiveConn != nil {
				toClose = append(toClose, cl.ActiveConn)
			}
			delete(s.tokens, cl.ReconnectToken)
			delete(s.clients, cl.ID)
		}
	}
	s.mu.Unlock()
	for _, cc := range toClose {
		_ = cc.ws.CloseWithStatus(WSClosePolicyViolation, "paired client revoked")
	}
}

func (s *Server) handleNetworkLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		http.Error(w, "method not allowed", 405)
		return
	}
	s.managementMu.Lock()
	defer s.managementMu.Unlock()
	s.mu.Lock()
	v := s.settings
	s.mu.Unlock()
	v.TailscaleEnabled = true
	if v.TailscaleMode == "off" {
		v.TailscaleMode = "tsnet"
	}
	data, _ := json.MarshalIndent(v, "", "  ")
	if err := writeFileAtomic(filepath.Join(s.cfg.ServerDir(), "settings.json"), data, 0600); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	s.mu.Lock()
	s.settings = v
	s.broadcastAllLocked("server_settings_changed", nil)
	s.mu.Unlock()
	if err := s.tailnet.Apply(r.Context(), v); err != nil {
		s.setNetworkError(err)
		writeJSON(w, 503, map[string]string{"error": err.Error()})
		return
	}
	authURL, err := s.tailnet.Login(r.Context())
	if err != nil {
		s.setNetworkError(err)
		writeJSON(w, 503, map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]string{"url": authURL})
}

func (s *Server) handleNetworkLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		http.Error(w, "method not allowed", 405)
		return
	}
	s.managementMu.Lock()
	defer s.managementMu.Unlock()
	if err := s.tailnet.Logout(r.Context()); err != nil {
		writeJSON(w, 503, map[string]string{"error": err.Error()})
		return
	}
	s.mu.Lock()
	v := s.settings
	v.TailscaleEnabled = false
	s.settings = v
	s.broadcastAllLocked("server_settings_changed", nil)
	s.mu.Unlock()
	data, _ := json.MarshalIndent(v, "", "  ")
	if err := writeFileAtomic(filepath.Join(s.cfg.ServerDir(), "settings.json"), data, 0600); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	s.pairing.cancel()
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleNetworkRename(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		http.Error(w, "method not allowed", 405)
		return
	}
	var req struct {
		Hostname string `json:"hostname"`
	}
	if !decodeManagement(w, r, &req) {
		return
	}
	s.managementMu.Lock()
	defer s.managementMu.Unlock()
	s.mu.Lock()
	v := s.settings
	s.mu.Unlock()
	v.Hostname = strings.TrimSpace(req.Hostname)
	if err := validateServerSettings(v); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	data, _ := json.MarshalIndent(v, "", "  ")
	if err := writeFileAtomic(filepath.Join(s.cfg.ServerDir(), "settings.json"), data, 0600); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	s.mu.Lock()
	s.settings = v
	s.broadcastAllLocked("server_settings_changed", nil)
	s.mu.Unlock()
	if err := s.tailnet.Rename(r.Context(), v.Hostname); err != nil {
		s.setNetworkError(err)
		writeJSON(w, 503, map[string]string{"error": err.Error()})
		return
	}
	s.mu.Lock()
	st := s.statusLocked(nil)
	s.mu.Unlock()
	writeJSON(w, 200, st)
}

func (s *Server) handlePairExchange(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	var req struct {
		Token string `json:"token"`
		PIN   string `json:"pin"`
		Label string `json:"label"`
	}
	if !decodeManagement(w, r, &req) {
		return
	}
	secret := strings.TrimSpace(req.Token)
	usedPIN := false
	if secret == "" {
		secret = strings.TrimSpace(req.PIN)
		usedPIN = true
	}
	if baseP, ok := r.Context().Value(ctxKeyPrincipal{}).(Principal); ok {
		if baseP.Transport == "p2p" || baseP.Transport == "relay" {
			// Disallow short 6-digit PIN redemption over public P2P/relay transports
			// (whether passed in "pin" or smuggled in "token").
			if usedPIN || len(secret) < 32 {
				writeJSON(w, 403, map[string]string{
					"error": "6-digit PIN pairing is restricted to local networks; use a full pairing token or iCloud Auto-Mesh over P2P/relay.",
				})
				return
			}
		}
	}
	token, summary, err := s.pairing.exchangeSummary(secret, req.Label)
	if err != nil {
		writeJSON(w, 403, map[string]string{"error": err.Error()})
		return
	}
	s.mu.Lock()
	card := s.currentHostCardLocked()
	s.broadcastAllLocked("pairing_changed", map[string]any{"paired_client": summary})
	s.mu.Unlock()
	setPairedSessionCookie(w, r, token)
	writeJSON(w, 200, PairExchangeResult{Token: token, Host: card})
}

func (s *Server) remoteHandler() http.Handler {
	return s.remoteServeHandler(func(r *http.Request) (Principal, error) {
		return s.tailnet.Authorize(r.Context(), r.RemoteAddr)
	})
}

func (s *Server) remoteServeHandler(authFn func(r *http.Request) (Principal, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")

		// Pairing exchange presents its own single-use secret and must remain
		// reachable across Tailscale accounts and over LAN even when RestrictAccount is on.
		if r.URL.Path == "/api/pair/exchange" && r.Method == http.MethodPost {
			if baseP, err := authFn(r); err == nil && baseP.Transport != "" {
				r = r.WithContext(context.WithValue(r.Context(), ctxKeyPrincipal{}, baseP))
			}
			s.handlePairExchange(w, r)
			return
		}

		baseP, authErr := authFn(r)
		p := baseP
		pairedOK := false
		// Never downgrade an authenticated tailscale_owner to paired_bearer.
		if (authErr != nil || baseP.Kind != "tailscale_owner") && s.pairing != nil {
			if tok, fromCookie := extractBearerOrSessionCookie(r); tok != "" {
				if fromCookie && r.Method != http.MethodGet && r.Method != http.MethodHead && !checkWebSocketOrigin(r, s.cfg.WebSocketOriginPatterns) {
					http.Error(w, "forbidden origin", 403)
					return
				}
				if cred, ok := s.pairing.authenticateInfo(tok); ok {
					disp := cred.Label
					if disp == "" {
						disp = "paired:" + cred.ID[:8]
					}
					transport := "tsnet"
					pathName := "tailscale"
					if authErr == nil {
						if baseP.Transport != "" {
							transport = baseP.Transport
						}
						if baseP.Path != "" {
							pathName = baseP.Path
						}
					}
					p = Principal{
						Kind:           "paired_bearer",
						Admission:      AdmissionPairedBearer,
						Transport:      transport,
						Path:           pathName,
						Display:        disp,
						RemoteAddr:     r.RemoteAddr,
						PairedClientID: cred.ID,
					}
					r = r.WithContext(context.WithValue(r.Context(), principalKey{}, cred.ID))
					pairedOK = true
				}
			}
		}
		if authErr != nil && !pairedOK {
			http.Error(w, authErr.Error(), 403)
			return
		}

		// Allow single-use data_ticket on /api/data without requiring headers on cross-origin/mobile WebSocket dialers.
		hasDataTicket := r.URL.Path == "/api/data" && strings.TrimSpace(r.URL.Query().Get("ticket")) != ""
		if !s.checkAdmission(p) && !hasDataTicket {
			http.Error(w, "Pair this client before connecting.", 401)
			return
		}

		r = r.WithContext(context.WithValue(r.Context(), ctxKeyPrincipal{}, p))
		switch r.URL.Path {
		case "/api/control":
			s.handleControlWS(w, r)
		case "/api/data":
			s.handleDataWS(w, r)
		case "/api/status":
			if r.Method != "GET" {
				http.Error(w, "method not allowed", 405)
				return
			}
			s.mu.Lock()
			st := s.statusForRequestLocked(r)
			s.mu.Unlock()
			st.Network.AuthURL = ""
			st.SocketPath = ""
			if st.Network.Address != "" {
				st.Endpoint = st.Network.Address
			}
			writeJSON(w, 200, st)
		case "/api/help":
			s.handleHTTPHelp(w, r)
		case "/llms.txt":
			s.handleHTTPLLMsTxt(w, r)
		case "/api/clients/command":
			s.handleClientCommand(w, r)
		case "/api/clients/command/result":
			s.handleCommandResult(w, r)
		default:
			http.NotFound(w, r)
		}
	})
}
