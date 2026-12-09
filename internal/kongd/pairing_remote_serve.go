//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/portfwd"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
)

// setDesktopPermissions updates one paired device's remote-host permissions and
// returns the new summary. Turning view off also clears control.
func (p *pairingService) setDesktopPermissions(deviceID string, screenView, desktopControl bool) (kongproto.PairedClientSummary, bool, error) {
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return kongproto.PairedClientSummary{}, false, errors.New("client_id is required")
	}
	if desktopControl && !screenView {
		screenView = true
	}
	if !screenView {
		desktopControl = false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.loadErr != nil {
		return kongproto.PairedClientSummary{}, false, p.loadErr
	}
	targetHash := ""
	var updated kongproto.PairedClientSummary
	for h, c := range p.credentials {
		if c.ID == deviceID || (c.DesktopDeviceID != "" && c.DesktopDeviceID == deviceID) {
			targetHash = h
			c.HostScreenView = screenView
			c.HostDesktopControl = desktopControl
			if c.AuthzVersion == 0 {
				c.AuthzVersion = 1
			}
			c.AuthzVersion++
			p.credentials[h] = c
			updated = summaryFromCredential(c)
			break
		}
	}
	if targetHash == "" {
		return kongproto.PairedClientSummary{}, false, nil
	}
	if err := p.persistCredentialsLocked(nil); err != nil {
		return kongproto.PairedClientSummary{}, false, err
	}
	return updated, true, nil
}

func (p *pairingService) revoke(id string) (bool, error) {
	removed, _, err := p.revokeWithInfo(id)
	return removed, err
}

func (p *pairingService) revokeWithInfo(id string) (bool, pairedCredential, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return false, pairedCredential{}, errors.New("client id is required")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.loadErr != nil {
		return false, pairedCredential{}, p.loadErr
	}
	targetHash := ""
	for h, c := range p.credentials {
		if c.ID == id {
			targetHash = h
			break
		}
	}
	if targetHash == "" {
		return false, pairedCredential{}, nil
	}
	removed := p.credentials[targetHash]
	delete(p.credentials, targetHash)
	if err := p.persistCredentialsLocked(nil); err != nil {
		p.credentials[targetHash] = removed
		return false, pairedCredential{}, err
	}
	return true, removed, nil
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
	m.HandleFunc("/api/icloud/sync", s.localManagement(s.handleICloudSync))
}

func (s *Server) currentHostCardLocked() kongproto.HostCard {
	var endpoints []string
	for _, a := range s.network.LANAddresses {
		if a = strings.TrimSpace(a); a != "" {
			endpoints = kongproto.AppendUniqueString(endpoints, a)
		}
	}
	for _, a := range s.network.TailscaleAddresses {
		if a = strings.TrimSpace(a); a != "" {
			endpoints = kongproto.AppendUniqueString(endpoints, a)
		}
	}
	for _, a := range s.network.P2PAddresses {
		if a = strings.TrimSpace(a); a != "" {
			endpoints = kongproto.AppendUniqueString(endpoints, a)
		}
	}
	if a := strings.TrimSpace(s.network.Address); a != "" {
		endpoints = kongproto.AppendUniqueString(endpoints, a)
	}
	endpoints = kongproto.SortEndpointsByPreference(endpoints)
	return kongproto.HostCard{
		HostID:          s.hostID,
		Label:           s.currentHostLabelLocked(),
		Endpoints:       endpoints,
		TLSFingerprint:  s.network.TLSFingerprint,
		IrohRelayURL:    strings.TrimSpace(s.network.IrohRelayURL),
		IrohDirectAddrs: kongproto.FilterPublishableIrohDirectAddrs(s.network.IrohDirectAddrs),
	}
}

func (s *Server) handlePairing(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodDelete:
		s.transports.pairing.cancel()
		w.WriteHeader(204)
	case http.MethodPost:
		s.mu.Lock()
		card := s.currentHostCardLocked()
		nodeCard := s.currentNodeCardLocked()
		s.mu.Unlock()
		info, err := s.transports.pairing.createWithNodeCard(card, &nodeCard)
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
		list, err := s.listPairedClients()
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"clients": list})
	case http.MethodPost:
		var req struct {
			Label        string `json:"label"`
			Purpose      string `json:"purpose"`
			ExistingID   string `json:"existing_id"`
			AccountScope string `json:"account_scope"`
		}
		if r.Body != nil && r.ContentLength != 0 {
			if !decodeManagement(w, r, &req) {
				return
			}
		}
		var tok string
		var summary kongproto.PairedClientSummary
		var err error
		if strings.EqualFold(strings.TrimSpace(req.Purpose), kongproto.PairingPurposeICloud) {
			var changed bool
			tok, summary, changed, err = s.ensureICloudMeshCredential(
				r.Context(),
				req.Label,
				req.ExistingID,
				req.AccountScope,
			)
			if err != nil {
				writeJSON(w, 400, map[string]string{"error": err.Error()})
				return
			}
			if changed {
				s.applyDesktopPermissionChange(summary)
				s.mu.Lock()
				s.broadcastAllLocked("pairing_changed", map[string]any{"paired_client": summary})
				s.mu.Unlock()
			}
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, 200, map[string]any{"token": tok, "client": summary})
			return
		}
		tok, summary, err = s.transports.pairing.mint(req.Label)
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		s.mu.Lock()
		s.broadcastAllLocked("pairing_changed", map[string]any{"paired_client": summary})
		s.mu.Unlock()
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, map[string]any{"token": tok, "client": summary})
	case http.MethodPatch:
		var req struct {
			ClientID           string `json:"client_id"`
			DesktopDeviceID    string `json:"desktop_device_id"`
			HostScreenView     bool   `json:"host_screen_view"`
			HostDesktopControl bool   `json:"host_desktop_control"`
		}
		if !decodeManagement(w, r, &req) {
			return
		}
		id := strings.TrimSpace(req.ClientID)
		if id == "" {
			id = strings.TrimSpace(req.DesktopDeviceID)
		}
		summary, apiErr := s.setDesktopDevicePermissions(principalFromContext(r.Context()), id, req.HostScreenView, req.HostDesktopControl)
		if apiErr != nil {
			status := apiErr.Status
			if status == 0 {
				status = 400
			}
			writeJSON(w, status, map[string]string{"code": apiErr.Code, "error": apiErr.Message})
			return
		}
		list, _ := s.listPairedClients()
		writeJSON(w, 200, map[string]any{"client": summary, "clients": list})
	case http.MethodDelete:
		var req struct {
			ID string `json:"id"`
		}
		if !decodeManagement(w, r, &req) {
			return
		}
		removed, revokedCred, err := s.transports.pairing.revokeWithInfo(req.ID)
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		if removed {
			s.onPairedClientRevoked(revokedCred)
			s.deactivatePairedClient(revokedCred.ID)
			s.mu.Lock()
			s.broadcastAllLocked("pairing_changed", map[string]any{"revoked_id": req.ID})
			s.mu.Unlock()
		}
		list, _ := s.listPairedClients()
		writeJSON(w, 200, map[string]any{"revoked": removed, "clients": list})
	default:
		http.Error(w, "method not allowed", 405)
	}
}

func (s *Server) listPairedClients() ([]kongproto.PairedClientSummary, error) {
	list, err := s.transports.pairing.list()
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range list {
		if hasSharedICloudRoster(list[i]) {
			list[i].ConnectedDevices = s.pairedDeviceConnectionsLocked(list[i].ID)
		}
	}
	return list, nil
}

func hasSharedICloudRoster(summary kongproto.PairedClientSummary) bool {
	// The label fallback in IsSharedICloud is for clients reading older responses.
	return summary.Kind == "icloud" && summary.IsSharedICloud()
}

func pairedDeviceCredentialID(p kongproto.Principal, info *kongproto.ClientSelfInfo) string {
	if p.PairedClientID == "" || !isPrincipalExternal(p) || info == nil {
		return ""
	}
	switch strings.ToLower(strings.TrimSpace(info.Kind)) {
	case "app", "browser":
		return p.PairedClientID
	default:
		return ""
	}
}

func boundedAppInstanceID(id string) string {
	const maxAppInstanceIDBytes = 128
	if len(id) > maxAppInstanceIDBytes || strings.ContainsFunc(id, unicode.IsControl) {
		return ""
	}
	return strings.TrimSpace(id)
}

func pairedDeviceConnection(cl *clientState) kongproto.PairedDeviceConnection {
	id := cl.ID
	if cl.Info.AppInstanceID != "" {
		id = "app:" + cl.Info.AppInstanceID
	}
	label := strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.IsControl(r):
			return -1
		default:
			return r
		}
	}, cl.Info.Label)
	platform := kongproto.PlatformSlugForGOOS(cl.Info.Platform)
	switch platform {
	case "macos", "ios", "android", "windows", "linux", "web":
	default:
		platform = ""
	}
	return kongproto.PairedDeviceConnection{ID: id, Label: visiblePairedDeviceLabel(label), Platform: platform}
}

func (s *Server) pairedDeviceConnectionsLocked(pairedID string) []kongproto.PairedDeviceConnection {
	if pairedID == "" {
		return nil
	}
	devices := make(map[string]kongproto.PairedDeviceConnection)
	for _, cl := range s.clients {
		if cl.ActiveConn == nil || pairedDeviceCredentialID(cl.Principal, cl.Info) != pairedID {
			continue
		}
		device := pairedDeviceConnection(cl)
		// Prefer nonempty metadata and break conflicts consistently across scans.
		entry := devices[device.ID]
		entry.ID = device.ID
		if device.Label != "" && (entry.Label == "" || device.Label < entry.Label) {
			entry.Label = device.Label
		}
		if device.Platform != "" && (entry.Platform == "" || device.Platform < entry.Platform) {
			entry.Platform = device.Platform
		}
		devices[device.ID] = entry
	}
	list := make([]kongproto.PairedDeviceConnection, 0, len(devices))
	for _, device := range devices {
		list = append(list, device)
	}
	slices.SortFunc(list, func(a, b kongproto.PairedDeviceConnection) int {
		return strings.Compare(a.ID, b.ID)
	})
	return list
}

func (s *Server) sharedICloudRosterIDLocked(pairedID string) string {
	if pairedID == "" || s.transports.pairing == nil {
		return ""
	}
	// Keep the server-to-pairing lock order used by management.
	cred, ok := s.transports.pairing.pairedCredentialByID(pairedID)
	if ok && cred.ID == pairedID && hasSharedICloudRoster(cred) {
		return pairedID
	}
	return ""
}

func (s *Server) broadcastPairedDeviceConnectionsChangeLocked(pairedID string, before []kongproto.PairedDeviceConnection) {
	if pairedID != "" && !slices.Equal(before, s.pairedDeviceConnectionsLocked(pairedID)) {
		s.broadcastAllLocked("paired_device_connections_changed", nil)
	}
}

func (s *Server) recordPairedDeviceHello(r *http.Request, pairedID string, hello kongproto.HelloMessage) {
	if pairedID == "" || s.transports.pairing == nil || hello.ClientInfo == nil {
		return
	}
	var key string
	if hello.PairingDevice != nil && hello.ClientInfo.Kind == "app" {
		if bearer, fromCookie := extractBearerOrSessionCookie(r); !fromCookie {
			key = hello.PairingDevice.VerifiedKey(kongproto.PairingProofConnection, bearer)
		}
	}
	label := observedPairedDeviceLabel(hello.ClientInfo)
	if updated, labelChanged, err := s.transports.pairing.updatePairedDevice(pairedID, label, key); err == nil && labelChanged {
		s.mu.Lock()
		s.broadcastAllLocked("pairing_changed", map[string]any{"paired_client": updated})
		s.mu.Unlock()
	}
}

func (s *Server) deactivatePairedClient(id string) {
	s.disconnectPairedClient(id)
	if s.remoteHost != nil {
		s.remoteHost.RevokePairedClient(id)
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
		_ = cc.ws.CloseWithStatus(kongproto.WSClosePolicyViolation, "paired client revoked")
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
	if _, _, err := s.saveNetworkSettings(v); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	s.mu.Lock()
	s.settings = v
	s.broadcastAllLocked("server_settings_changed", nil)
	s.mu.Unlock()
	if err := s.transports.tailnet.Apply(r.Context(), v); err != nil {
		s.setNetworkError(err)
		writeJSON(w, 503, map[string]string{"error": err.Error()})
		return
	}
	authURL, err := s.transports.tailnet.Login(r.Context())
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
	if err := s.transports.tailnet.Logout(r.Context()); err != nil {
		writeJSON(w, 503, map[string]string{"error": err.Error()})
		return
	}
	s.mu.Lock()
	v := s.settings
	v.TailscaleEnabled = false
	s.settings = v
	s.broadcastAllLocked("server_settings_changed", nil)
	s.mu.Unlock()
	if _, _, err := s.saveNetworkSettings(v); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	s.transports.pairing.cancel()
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
	if _, _, err := s.saveNetworkSettings(v); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	s.mu.Lock()
	s.settings = v
	s.broadcastAllLocked("server_settings_changed", nil)
	s.mu.Unlock()
	if err := s.transports.tailnet.Rename(r.Context(), v.Hostname); err != nil {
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
	var req kongproto.PairExchangeInput
	if !decodeManagement(w, r, &req) {
		return
	}
	secret := strings.TrimSpace(req.Token)
	usedPIN := false
	if secret == "" {
		secret = strings.TrimSpace(req.PIN)
		usedPIN = true
	}
	if baseP, ok := r.Context().Value(ctxKeyPrincipal{}).(kongproto.Principal); ok {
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
	proofValue := r.Header.Get(kongproto.PairingDeviceHeader)
	device := kongproto.ParsePairingDeviceHeader(proofValue)
	if proofValue != "" && device == nil {
		writeJSON(w, 400, map[string]string{"error": "Invalid pairing request."})
		return
	}
	token, summary, replaced, err := s.transports.pairing.exchangeSummary(secret, req.Label, device)
	if err != nil {
		writeJSON(w, 403, map[string]string{"error": err.Error()})
		return
	}
	for _, id := range replaced {
		s.deactivatePairedClient(id)
	}
	s.mu.Lock()
	card := s.currentHostCardLocked()
	nodeCard := s.currentNodeCardLocked()
	relaySecret := strings.TrimSpace(s.settings.RelayURL)
	s.broadcastAllLocked("pairing_changed", map[string]any{"paired_client": summary})
	s.mu.Unlock()
	setPairedSessionCookie(w, r, token)
	writeJSON(w, 200, kongproto.PairExchangeResult{
		Card:        nodeCard,
		AccessToken: token,
		RelaySecret: relaySecret,
		Token:       token,
		Host:        card,
	})
}

func (s *Server) remoteHandler() http.Handler {
	return s.remoteServeHandler(func(r *http.Request) (kongproto.Principal, error) {
		return s.transports.tailnet.Authorize(r.Context(), r.RemoteAddr)
	})
}

func (s *Server) remoteServeHandler(authFn func(r *http.Request) (kongproto.Principal, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")

		// Pairing exchange and same-Apple-ID CloudKit HPKE credential exchange
		// present their own cryptographic proof and must remain reachable across
		// Tailscale, LAN, and Iroh P2P even before a bearer token is issued.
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
		if s.transports.pairing != nil {
			if tok, fromCookie := extractBearerOrSessionCookie(r); tok != "" {
				if fromCookie && r.Method != http.MethodGet && r.Method != http.MethodHead && !kongrpc.CheckWebSocketOrigin(r, s.cfg.WebSocketOriginPatterns) {
					http.Error(w, "forbidden origin", 403)
					return
				}
				if cred, ok := s.transports.pairing.markAuthenticated(tok); ok {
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
					if authErr == nil && p.Admission == kongproto.AdmissionTailscale {
						p.Kind = kongproto.PrincipalKindExternal
						p.PairedClientID = cred.ID
					} else {
						p = kongproto.Principal{
							Kind:           kongproto.PrincipalKindExternal,
							Admission:      kongproto.AdmissionPairedBearer,
							Transport:      transport,
							Path:           pathName,
							Display:        disp,
							RemoteAddr:     r.RemoteAddr,
							PairedClientID: cred.ID,
						}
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
		case "/api/ping":
			if r.Method != http.MethodGet {
				http.Error(w, "method not allowed", 405)
				return
			}
			writeJSON(w, 200, map[string]any{
				"ok":      true,
				"host_id": s.hostID,
				"ts":      time.Now().UnixMilli(),
			})
		case "/api/control":
			s.handleControlWS(w, r)
		case "/api/data":
			s.handleDataWS(w, r)
		case "/api/host/stream":
			s.handleHostStream(w, r)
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
		case "/api/fs/upload":
			s.handleFSUploadBinary(w, r)
		case "/api/fs/download":
			s.handleFSDownloadBinary(w, r)
		case "/api/fs/image":
			s.handleFSImagePreview(w, r)
		default:
			if strings.HasPrefix(r.URL.Path, "/api/device-hub/") {
				s.handleDeviceHubHTTP(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/node/loopback/") {
				s.handleNodeLoopbackHTTP(w, r)
				return
			}
			if r.URL.Path == "/api/portfwd/tunnel" {
				s.handlePortfwdTunnelHTTP(w, r)
				return
			}
			if r.URL.Path == portfwd.BrowsePath {
				s.handleBrowseTunnelHTTP(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/mesh/node/") {
				s.handleMeshNodeProxyHTTP(w, r)
				return
			}
			http.NotFound(w, r)
		}
	})
}
