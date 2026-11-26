//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"sort"
	"strings"
	"time"
)

func defaultServerSettings() ServerSettings {
	host, _ := os.Hostname()
	return defaultServerSettingsForHostname(host)
}

func defaultServerSettingsForHostname(rawHost string) ServerSettings {
	host := strings.ToLower(strings.Split(rawHost, ".")[0])
	host = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' {
			return r
		}
		return '-'
	}, host)
	host = strings.Trim(host, "-")
	if host == "" {
		host = "mac"
	}
	hostname := "kong-" + host
	if len(hostname) > 63 {
		hostname = strings.TrimRight(hostname[:63], "-")
	}
	if hostname == "" || hostname == "kong" {
		hostname = "kong-mac"
	}
	return ServerSettings{
		LANEnabled:       true,
		P2PEnabled:       true,
		TailscaleEnabled: true,
		TailscaleMode:    "auto",
		Serve:            true,
		RestrictAccount:  true,
		Hostname:         hostname,
		ControlURL:       "https://controlplane.tailscale.com",
	}
}

func validateServerSettings(v ServerSettings) error {
	if v.DirectPort < 0 || v.DirectPort > 65535 {
		return errors.New("direct_port must be between 0 and 65535")
	}
	switch v.TailscaleMode {
	case "", "auto", "tsnet", "tailscaled", "off":
	default:
		return errors.New("tailscale_mode must be auto, tsnet, tailscaled, or off")
	}
	if len(v.Hostname) == 0 || len(v.Hostname) > 63 || strings.Trim(v.Hostname, "-") != v.Hostname {
		return errors.New("hostname must contain 1–63 letters, digits or internal hyphens")
	}
	for _, r := range v.Hostname {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
			return errors.New("hostname must use lowercase letters, digits and hyphens")
		}
	}
	u, err := url.Parse(v.ControlURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("control server must be an HTTP or HTTPS URL without credentials, query or fragment")
	}
	if v.AdvertiseTags != "" {
		for _, rawTag := range strings.Split(v.AdvertiseTags, ",") {
			tag := strings.TrimSpace(rawTag)
			if tag == "" {
				continue
			}
			if !isValidTailscaleTag(tag) {
				return errors.New("advertise_tags entries must look like tag:name")
			}
		}
	}
	if v.RelayURL != "" {
		ru, rErr := url.Parse(strings.TrimSpace(v.RelayURL))
		if rErr != nil || ru.Hostname() == "" {
			return errors.New("relay_url must be a valid kong-relay://, https://, or http:// URL")
		}
		switch strings.ToLower(ru.Scheme) {
		case "kong-relay", "https", "http":
		default:
			return errors.New("relay_url scheme must be kong-relay, https, or http")
		}
	}
	if v.APNSRelayURL != "" {
		au, aErr := url.Parse(strings.TrimSpace(v.APNSRelayURL))
		if aErr != nil || au.Hostname() == "" || au.Fragment != "" {
			return errors.New("apns_relay_url must be a valid https:// or http:// URL")
		}
		switch strings.ToLower(au.Scheme) {
		case "https", "http":
		default:
			return errors.New("apns_relay_url scheme must be https or http")
		}
	}
	if len(v.IrohRelays) > 0 {
		if _, _, err := NormalizeCustomIrohRelays(v.IrohRelays, ""); err != nil {
			return err
		}
	} else if v.IrohRelayURL != "" {
		if _, err := ParseLegacyIrohRelayCSV(v.IrohRelayURL); err != nil {
			return errors.New("iroh_relay_url must contain valid https:// or http:// URLs")
		}
	}
	return nil
}

func isValidTailscaleTag(tag string) bool {
	if !strings.HasPrefix(tag, "tag:") || len(tag) <= 4 {
		return false
	}
	name := tag[4:]
	first := name[0]
	if !((first >= 'a' && first <= 'z') || (first >= 'A' && first <= 'Z')) {
		return false
	}
	for _, r := range name {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-') {
			return false
		}
	}
	return true
}

func splitAdvertiseTags(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n'
	})
	out := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, p := range parts {
		tag := strings.TrimSpace(p)
		if tag == "" {
			continue
		}
		if _, dup := seen[tag]; dup {
			continue
		}
		seen[tag] = struct{}{}
		out = append(out, tag)
	}
	return out
}

func (s *Server) loadServerSettings() error {
	s.settings = defaultServerSettings()
	if s.db == nil {
		return nil
	}
	var nc NodeConfig
	_, ok, err := s.db.GetConfigJSON(nodeConfigKey, &nc)
	if err != nil {
		return fmt.Errorf("read node config: %w", err)
	}
	if ok && strings.TrimSpace(nc.Network.Hostname) != "" {
		nc.Network.AuthKey = ""
		if err := validateServerSettings(nc.Network); err != nil {
			return err
		}
		if relays, csv, err := NormalizeCustomIrohRelays(nc.Network.IrohRelays, nc.Network.IrohRelayURL); err == nil {
			nc.Network.IrohRelays = relays
			nc.Network.IrohRelayURL = csv
		}
		s.settings = nc.Network
	}
	return nil
}

func (s *Server) clientInfosLocked() []ClientInfo {
	out := make([]ClientInfo, 0, len(s.clients))
	for _, c := range s.clients {
		out = append(out, ClientInfo{ID: c.ID, Label: clientLabel(c), Connected: c.ActiveConn != nil, RemoteControl: c.RemoteControl})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func decodeManagement(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return false
	}
	if err := d.Decode(new(any)); err != io.EOF {
		writeJSON(w, 400, map[string]string{"error": "Expected one JSON object."})
		return false
	}
	return true
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		http.Error(w, "method not allowed", 405)
		return
	}
	var v ServerSettings
	if !decodeManagement(w, r, &v) {
		return
	}
	v.Hostname = strings.TrimSpace(v.Hostname)
	v.ControlURL = strings.TrimRight(strings.TrimSpace(v.ControlURL), "/")
	if v.ControlURL == "" {
		v.ControlURL = "https://controlplane.tailscale.com"
	}
	v.TailscaleMode = strings.TrimSpace(v.TailscaleMode)
	v.RelayURL = strings.TrimSpace(v.RelayURL)
	v.APNSRelayURL = strings.TrimSpace(v.APNSRelayURL)
	v.APNSRelayToken = strings.TrimSpace(v.APNSRelayToken)
	v.AdvertiseTags = strings.Join(splitAdvertiseTags(v.AdvertiseTags), ",")
	authKey := strings.TrimSpace(v.AuthKey)
	v.AuthKey = "" // never persist one-time auth_key to disk or status
	if err := validateServerSettings(v); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	if relays, csv, err := NormalizeCustomIrohRelays(v.IrohRelays, v.IrohRelayURL); err == nil {
		v.IrohRelays = relays
		v.IrohRelayURL = csv
	}
	s.managementMu.Lock()
	defer s.managementMu.Unlock()
	s.mu.Lock()
	old := s.settings
	network := s.network
	s.mu.Unlock()
	if network.SignedIn && v.ControlURL != old.ControlURL {
		writeJSON(w, 409, map[string]string{"error": "Sign out before changing the control server."})
		return
	}
	if len(network.Tags) > 0 || v.AdvertiseTags != "" {
		if v.RestrictAccount && !v.AllowTailnetMembers {
			v.AllowTailnetMembers = true
		}
		v.RestrictAccount = false
	}
	if v.RestrictAccount {
		v.AllowTailnetMembers = false
	}
	savedNC, ncChanged, err := s.saveNetworkSettings(v)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	s.mu.Lock()
	s.settings = v
	s.mu.Unlock()
	s.reconcileDirectAndAddresses()
	applySettings := v
	applySettings.AuthKey = authKey
	if err := s.tailnet.Apply(r.Context(), applySettings); err != nil {
		s.setNetworkError(err)
		writeJSON(w, 503, map[string]string{"error": err.Error()})
		return
	}
	s.reconcileDirectAndAddresses()
	s.mu.Lock()
	if !v.LANEnabled && len(s.network.TailscaleAddresses) == 0 && s.network.Address == "" {
		s.pairing.cancel()
	}
	if ncChanged {
		s.broadcastAllLocked("node_config_changed", savedNC)
	}
	s.broadcastAllLocked("server_settings_changed", s.statusLocked(nil))
	callerP := principalFromContext(r.Context())
	st := s.statusLocked(&callerP)
	s.mu.Unlock()
	if !slicesEqualRelays(old.IrohRelays, v.IrohRelays) || old.IrohDisableDefaultRelays != v.IrohDisableDefaultRelays {
		s.syncNetworkRelaysToMeshProfile(v.IrohRelays, v.IrohDisableDefaultRelays)
	}
	writeJSON(w, 200, st)
}
func (s *Server) handleClientPreferences(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		http.Error(w, "method not allowed", 405)
		return
	}
	var v ClientPreferences
	if !decodeManagement(w, r, &v) {
		return
	}
	v.Label = strings.TrimSpace(v.Label)
	if len(v.Label) > 128 {
		writeJSON(w, 400, map[string]string{"error": "Client label is too long."})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.clients[v.ClientID]
	if !ok || !requestOwnsClient(r, c) {
		writeJSON(w, 404, map[string]string{"error": "Client not found."})
		return
	}
	if c.Info == nil {
		c.Info = &ClientSelfInfo{}
	}
	info := *c.Info
	info.Label = v.Label
	info.RemoteControl = v.RemoteControl
	c.Info = &info
	c.RemoteControl = v.RemoteControl
	s.broadcastAllLocked("client_changed", nil)
	writeJSON(w, 200, s.statusForRequestLocked(r))
}
func validClientAction(action, arg string) bool {
	switch action {
	case "app.show", "settings.show", "sidebar.toggle":
		return arg == ""
	case "workspace.navigate":
		return arg == "workspace" || arg == "appearance"
	default:
		return false
	}
}
func (s *Server) handleClientCommand(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	var cmd ClientCommand
	if !decodeManagement(w, r, &cmd) {
		return
	}
	if !validClientAction(cmd.Action, cmd.Argument) {
		writeJSON(w, 400, map[string]string{"error": "Unsupported client action."})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.clients[cmd.TargetID]
	if c == nil || c.ActiveConn == nil {
		writeJSON(w, 409, map[string]string{"error": "The target client is not connected."})
		return
	}
	if !c.RemoteControl {
		writeJSON(w, 403, map[string]string{"error": "Remote Control is disabled in the target client."})
		return
	}
	for id, res := range s.commandResults {
		if time.Since(res.CreatedAt) > 2*time.Minute {
			delete(s.commandResults, id)
		}
	}
	if len(s.commandResults) >= 128 {
		writeJSON(w, 429, map[string]string{"error": "Too many pending commands."})
		return
	}
	cmd.ID = randomHex(16)
	result := CommandResult{ID: cmd.ID, TargetID: c.ID, State: "pending", CreatedAt: time.Now(), requester: requestPrincipal(r)}
	s.commandResults[cmd.ID] = result
	raw, _ := json.Marshal(cmd)
	c.ActiveConn.enqueueEvent("remote_command", raw)
	writeJSON(w, 202, result)
}
func (s *Server) handleCommandResult(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Method == http.MethodGet {
		result, ok := s.commandResults[r.URL.Query().Get("id")]
		if !ok || (requestPrincipal(r) != "" && result.requester != requestPrincipal(r)) {
			http.Error(w, "command not found", 404)
			return
		}
		writeJSON(w, 200, result)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	var ack struct {
		ID       string `json:"id"`
		ClientID string `json:"client_id"`
		Error    string `json:"error"`
	}
	if !decodeManagement(w, r, &ack) {
		return
	}
	result, ok := s.commandResults[ack.ID]
	c := s.clients[ack.ClientID]
	if !ok || c == nil || result.TargetID != c.ID || !requestOwnsClient(r, c) {
		http.Error(w, "command not found", 404)
		return
	}
	if result.State != "pending" {
		writeJSON(w, 409, map[string]string{"error": "Command already acknowledged."})
		return
	}
	if len(ack.Error) > 4096 {
		writeJSON(w, 400, map[string]string{"error": "Command error is too long."})
		return
	}
	result.State = "completed"
	result.Error = ack.Error
	if ack.Error != "" {
		result.State = "failed"
	}
	s.commandResults[ack.ID] = result
	writeJSON(w, 200, result)
}
func (s *Server) currentHostLabelLocked() string {
	if lbl := strings.TrimSpace(s.settings.Hostname); lbl != "" {
		return lbl
	}
	if host, err := os.Hostname(); err == nil {
		host = strings.TrimSpace(strings.TrimSuffix(host, ".local"))
		if host != "" {
			return host
		}
	}
	return "Kong"
}

func (s *Server) closeMDNS() {
	s.mu.Lock()
	r := s.mdns
	s.mdns = nil
	s.mu.Unlock()
	if r != nil {
		r.Close()
	}
}

func (s *Server) reconcileDirectAndAddresses() {
	if s.direct == nil {
		return
	}
	s.mu.Lock()
	wantLAN := s.settings.LANEnabled
	wantP2P := s.settings.P2PEnabled
	irohRelayURL := EffectiveIrohRelayDialCSV(s.settings.IrohRelays, s.settings.IrohRelayURL)
	irohDisableDiscovery := s.settings.IrohDisablePublicDiscovery
	irohDisableDefaultRelays := s.settings.IrohDisableDefaultRelays
	relayURL := strings.TrimSpace(s.settings.RelayURL)
	wantTailscaled := s.network.ActiveTailscaleMode == "tailscaled" || (s.network.ActiveTailscaleMode == "tsnet" && s.settings.Serve)
	explicitAddr := strings.TrimSpace(s.cfg.DirectListenAddr)
	hostID := s.hostID
	hostLabel := s.currentHostLabelLocked()
	s.mu.Unlock()

	port, err := s.direct.Reconcile(wantLAN, wantTailscaled)
	if err != nil {
		s.logger.Printf("reconcile direct TLS listener: %v", err)
	}

	kickInitialProbe := false
	if s.p2p != nil {
		if pErr := s.p2p.Reconcile(wantP2P, irohRelayURL, irohDisableDiscovery, irohDisableDefaultRelays); pErr != nil {
			s.logger.Printf("reconcile P2P Iroh listener: %v", pErr)
		}
		if wantP2P && strings.TrimSpace(s.p2p.IrohInfo().EndpointID) != "" && !isTestBinary() && s.p2p.LastProbe().ProbedAt.IsZero() {
			kickInitialProbe = true
		}
	}

	var saveSettings *ServerSettings
	s.mu.Lock()
	if port > 0 && s.settings.DirectPort == 0 && explicitAddr == "" && !isTestBinary() {
		s.settings.DirectPort = port
		cp := s.settings
		saveSettings = &cp
	}
	s.direct.mu.Lock()
	bindHost := s.direct.bindHost
	fp := s.direct.fp
	s.direct.mu.Unlock()

	next := s.network
	next.TLSFingerprint = fp
	if wantLAN && port > 0 {
		next.LANAddresses = enumerateLANAddresses(port, bindHost)
	} else {
		next.LANAddresses = nil
	}
	next.P2PEnabled = wantP2P
	if wantP2P {
		var irohID, activeRelay, relayErr string
		var directAddrs []string
		var relayConnected bool
		if s.p2p != nil {
			info := s.p2p.IrohInfo()
			irohID = strings.TrimSpace(info.EndpointID)
			activeRelay = strings.TrimSpace(info.RelayURL)
			directAddrs = uniqueTrimmedStrings(info.DirectAddrs)
			relayConnected = info.RelayConnected
			relayErr = strings.TrimSpace(info.RelayError)
		}
		pubAddrs, fakeIPTUN := ClassifyIrohDirectAddrs(directAddrs)
		next.IrohEndpointID = irohID
		next.IrohRelayURL = activeRelay
		next.IrohDirectAddrs = directAddrs
		next.IrohHasPublicAddr = len(pubAddrs) > 0
		next.IrohFakeIPTUN = fakeIPTUN
		next.IrohRelayConnected = relayConnected
		next.IrohRelayError = relayErr
		if irohID != "" {
			if ep := FormatIrohP2PEndpoint(irohID); ep != "" {
				next.P2PAddresses = []string{ep}
			}
		} else {
			next.P2PAddresses = nil
		}
	} else {
		next.P2PAddresses = nil
		next.IrohEndpointID = ""
		next.IrohRelayURL = ""
		next.IrohDirectAddrs = nil
		next.IrohHasPublicAddr = false
		next.IrohFakeIPTUN = false
		next.IrohRelayConnected = false
		next.IrohRelayError = ""
	}
	next.Address = primaryRemoteAddress(next)
	changed := !reflect.DeepEqual(s.network, next)
	s.network = next
	if changed {
		s.broadcastAllLocked("network_changed", nil)
	}
	mdnsCur := s.mdns
	registrar := s.meshRegistrar
	s.mu.Unlock()
	if changed && registrar != nil {
		registrar.wakeNow()
	}

	wantMDNS := wantLAN && port > 0 && (!isTestBinary() || strings.TrimSpace(s.cfg.MDNSListenAddr) != "")
	if !wantMDNS {
		if mdnsCur != nil {
			s.closeMDNS()
		}
	} else {
		if mdnsCur == nil {
			created, mErr := newMDNSResponder(s.cfg.MDNSListenAddr)
			if mErr != nil {
				s.logger.Printf("start mdns responder: %v", mErr)
			} else {
				s.mu.Lock()
				if s.mdns == nil {
					s.mdns = created
					mdnsCur = created
				} else {
					mdnsCur = s.mdns
				}
				s.mu.Unlock()
				if mdnsCur != created {
					created.Close()
				}
			}
		}
		if mdnsCur != nil {
			var ips []net.IP
			if bindHost != "" {
				if ip := net.ParseIP(bindHost).To4(); ip != nil {
					ips = []net.IP{ip}
				}
			}
			mdnsCur.Update(MDNSAdvertisement{
				HostID:          hostID,
				Label:           hostLabel,
				TLSFingerprint:  fp,
				IrohEndpointID:  next.IrohEndpointID,
				IrohDirectAddrs: append([]string(nil), next.IrohDirectAddrs...),
				Port:            port,
				IPv4s:           ips,
			})
		}
	}

	if saveSettings != nil {
		_, _, _ = s.saveNetworkSettings(*saveSettings)
	}
	if s.relay != nil {
		s.relay.Reconcile(relayURL)
	}
	if kickInitialProbe && s.p2p != nil {
		go func() {
			pCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			_ = s.p2p.Probe(pCtx, false)
		}()
	}
}

func (s *Server) onOSNetworkChanged() {
	if s == nil {
		return
	}
	if s.p2p != nil {
		s.p2p.NotifyNetworkChanged()
	}
	if s.peerHub != nil {
		s.peerHub.NotifyNetworkChanged()
	}
	s.reconcileDirectAndAddresses()
	s.wakeTailscaleAutoMesh()
}

func primaryRemoteAddress(n NetworkStatus) string {
	for _, a := range n.TailscaleAddresses {
		if strings.TrimSpace(a) != "" {
			return a
		}
	}
	if strings.TrimSpace(n.Address) != "" && (len(n.LANAddresses) == 0 || n.Address != n.LANAddresses[0]) && n.ActiveTailscaleMode == "tsnet" {
		return n.Address
	}
	for _, a := range n.LANAddresses {
		if strings.TrimSpace(a) != "" {
			return a
		}
	}
	return ""
}

func (s *Server) setNetworkError(err error) {
	s.mu.Lock()
	s.network.Error = err.Error()
	s.network.State = "error"
	s.network.TailscaleAddresses = nil
	s.network.Address = ""
	s.network.Address = primaryRemoteAddress(s.network)
	s.broadcastAllLocked("network_changed", nil)
	s.mu.Unlock()
}

func (s *Server) statusForRequestLocked(r *http.Request) ServerStatus {
	st := s.statusLocked(nil)
	if requestPrincipal(r) != "" {
		st.PID = 0
		st.InstanceID = ""
		st.SocketPath = ""
		st.Endpoint = st.Network.Address
		st.Network.AuthURL = ""
		st.ResponsiblePath = ""
		st.Listeners = nil
		st.You = nil
	}
	return st
}

func (s *Server) failClientCommandsLocked(clientID string) {
	for id, result := range s.commandResults {
		if result.TargetID == clientID && result.State == "pending" {
			result.State = "failed"
			result.Error = "The target client disconnected before acknowledging the action."
			s.commandResults[id] = result
		}
	}
}

func clientLabel(c *clientState) string {
	if c.Info != nil {
		return c.Info.Label
	}
	return ""
}
func sameUserManagement(p Principal) bool {
	return (p.Kind == "peer" || p.Kind == PrincipalKindLocal) && p.Transport == "unix" && p.UID != nil && *p.UID == os.Getuid()
}

func isPrincipalLocal(p Principal) bool {
	return sameUserManagement(p) || p.Transport == "internal"
}

func isPrincipalExternal(p Principal) bool {
	switch p.Kind {
	case PrincipalKindExternal:
		return p.PairedClientID != "" || p.Admission == AdmissionTailscale
	case "paired_bearer":
		return p.PairedClientID != ""
	case "tailscale_owner", "tailscale_identified":
		return true
	default:
		return false
	}
}

// canManageDevice reports whether p is an authenticated PrincipalLocal or PrincipalExternal caller.
func canManageDevice(p Principal) bool {
	return isPrincipalLocal(p) || isPrincipalExternal(p)
}

func (s *Server) networkForCallerLocked(p *Principal) NetworkStatus {
	n := s.network
	if p == nil || !canManageDevice(*p) {
		n.AuthURL = ""
	}
	return n
}
func (s *Server) localManagement(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !sameUserManagement(principalFromContext(r.Context())) {
			http.Error(w, "Management requires a same-user Unix peer.", 403)
			return
		}
		h(w, r)
	}
}
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// Management RPC and local HTTP share validation and durable mutations.
type managementResponse struct {
	header http.Header
	body   bytes.Buffer
	code   int
}

func (w *managementResponse) Header() http.Header { return w.header }
func (w *managementResponse) WriteHeader(code int) {
	if w.code == 0 {
		w.code = code
	}
}
func (w *managementResponse) Write(b []byte) (int, error) {
	if w.code == 0 {
		w.code = 200
	}
	return w.body.Write(b)
}
func (s *Server) dispatchManagement(ctx context.Context, cc *controlConn, p Principal, method string, payload json.RawMessage) (json.RawMessage, *APIError) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	if cc == nil || cc.client == nil {
		return nil, NewAPIError(ErrCodeRefused, 403, "Management requires an active control session.")
	}
	localOnly := method == "management.pairing.mint" ||
		method == "management.client.preferences" ||
		method == "management.command.ack"
	if localOnly {
		if !sameUserManagement(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Management requires a same-user Unix peer.")
		}
	} else if !canManageDevice(p) {
		return nil, NewAPIError(ErrCodeRefused, 403, "Device management requires a local owner or paired device.")
	}
	var handler http.HandlerFunc
	verb := "POST"
	switch method {
	case "management.status":
		s.mu.Lock()
		st := s.statusLocked(&p)
		s.mu.Unlock()
		return marshalResp(st)
	case "management.settings.update":
		handler = s.handleSettings
		verb = "PUT"
	case "management.network.login":
		handler = s.handleNetworkLogin
	case "management.network.logout":
		handler = s.handleNetworkLogout
	case "management.network.rename":
		handler = s.handleNetworkRename
	case "management.pairing.create":
		handler = s.handlePairing
	case "management.pairing.cancel":
		handler = s.handlePairing
		verb = "DELETE"
	case "management.pairing.list":
		handler = s.handlePairedClients
		verb = "GET"
	case "management.pairing.mint":
		handler = s.handlePairedClients
	case "management.pairing.revoke":
		handler = s.handlePairedClients
		verb = "DELETE"
	case "management.client.preferences":
		handler = s.handleClientPreferences
		verb = "PUT"
	case "management.command.ack":
		handler = s.handleCommandResult
	case "management.icloud.sync":
		handler = s.handleICloudSync
	default:
		return nil, NewAPIError(ErrCodeMethodNotFound, 404, "Unknown management method.")
	}
	if method == "management.client.preferences" || method == "management.command.ack" {
		var in struct {
			ClientID string `json:"client_id"`
		}
		if json.Unmarshal(payload, &in) != nil || in.ClientID != cc.client.ID {
			return nil, NewAPIError(ErrCodeRefused, 403, "Cannot manage another client.")
		}
	}
	r, _ := http.NewRequestWithContext(context.WithValue(ctx, ctxKeyPrincipal{}, p), verb, "http://localhost/", bytes.NewReader(payload))
	w := &managementResponse{header: make(http.Header)}
	handler(w, r)
	if w.code >= 400 {
		var out struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(w.body.Bytes(), &out)
		if out.Error == "" {
			out.Error = strings.TrimSpace(w.body.String())
		}
		return nil, NewAPIError(ErrCodeRefused, w.code, out.Error)
	}
	if w.body.Len() == 0 {
		return json.RawMessage(`{"ok":true}`), nil
	}
	return json.RawMessage(w.body.Bytes()), nil
}

func (s *Server) dispatchTailscaleMethod(ctx context.Context, cc *controlConn, p Principal, method string, payload json.RawMessage) (json.RawMessage, *APIError) {
	if !canManageDevice(p) {
		return nil, NewAPIError(ErrCodeRefused, 403, "Tailscale management requires a local owner or paired device.")
	}
	switch method {
	case "server.tailscale.login":
		return s.dispatchManagement(ctx, cc, p, "management.network.login", payload)
	case "server.tailscale.logout":
		return s.dispatchManagement(ctx, cc, p, "management.network.logout", payload)
	case "server.tailscale.rename":
		return s.dispatchManagement(ctx, cc, p, "management.network.rename", payload)
	case "server.tailscale.enable", "server.tailscale.disable":
		var patch struct {
			TailscaleMode       *string `json:"tailscale_mode"`
			Serve               *bool   `json:"serve"`
			RestrictAccount     *bool   `json:"restrict_account"`
			AllowTailnetMembers *bool   `json:"allow_tailnet_members"`
			Hostname            *string `json:"hostname"`
			ControlURL          *string `json:"control_url"`
			AdvertiseTags       *string `json:"advertise_tags"`
			AuthKey             *string `json:"auth_key"`
		}
		if len(payload) > 0 && string(payload) != "null" {
			if err := json.Unmarshal(payload, &patch); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, err.Error())
			}
		}
		s.mu.Lock()
		next := s.settings
		s.mu.Unlock()
		if method == "server.tailscale.enable" {
			next.TailscaleEnabled = true
			if next.TailscaleMode == "off" {
				next.TailscaleMode = "tsnet"
			}
		} else {
			next.TailscaleEnabled = false
		}
		if patch.TailscaleMode != nil {
			next.TailscaleMode = strings.TrimSpace(*patch.TailscaleMode)
		}
		if patch.Serve != nil {
			next.Serve = *patch.Serve
		}
		if patch.RestrictAccount != nil {
			next.RestrictAccount = *patch.RestrictAccount
		}
		if patch.AllowTailnetMembers != nil {
			next.AllowTailnetMembers = *patch.AllowTailnetMembers
		}
		if patch.Hostname != nil {
			next.Hostname = strings.TrimSpace(*patch.Hostname)
		}
		if patch.ControlURL != nil {
			next.ControlURL = strings.TrimSpace(*patch.ControlURL)
		}
		if patch.AdvertiseTags != nil {
			next.AdvertiseTags = strings.TrimSpace(*patch.AdvertiseTags)
		}
		if patch.AuthKey != nil {
			next.AuthKey = strings.TrimSpace(*patch.AuthKey)
		}
		merged, _ := json.Marshal(next)
		return s.dispatchManagement(ctx, cc, p, "management.settings.update", merged)
	default:
		return nil, NewAPIError(ErrCodeMethodNotFound, 404, fmt.Sprintf("unknown tailscale method %q", method))
	}
}
