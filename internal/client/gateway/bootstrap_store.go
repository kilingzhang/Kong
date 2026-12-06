package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"

	"kong/internal/applecloud"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/transport/meshconn"
)

const (
	BootstrapGatewaysFileName  = "bootstrap_gateways.json"
	BootstrapSecretServiceName = "app.kong.bootstrap.gateway"
)

// BootstrapSecretStore abstracts OS Keychain storage for paired gateway bearer tokens.
type BootstrapSecretStore interface {
	Get(account string) ([]byte, error)
	Set(account string, value []byte) error
	Delete(account string) error
}

// BootstrapGateway holds minimal dial coordinates + NodeCard for one mobile ingress Kong Server.
type BootstrapGateway struct {
	ID                string                      `json:"id"`
	HostID            string                      `json:"host_id,omitempty"`
	Label             string                      `json:"label,omitempty"`
	Endpoints         []string                    `json:"endpoints,omitempty"`
	TLSFingerprint    string                      `json:"tls_fingerprint,omitempty"`
	IrohRelayURL      string                      `json:"iroh_relay_url,omitempty"`
	IrohDirectAddrs   []string                    `json:"iroh_direct_addrs,omitempty"`
	Card              *kongproto.NodeCard         `json:"card,omitempty"`
	Source            string                      `json:"source,omitempty"` // "paired" | "icloud" | "manual"
	Preferred         bool                        `json:"preferred,omitempty"`
	RoutePolicy       kongproto.HostRoutePolicy   `json:"route_policy,omitempty"`
	P2PPolicy         kongproto.HostP2PPolicy     `json:"p2p_policy,omitempty"`
	AuthFailed        bool                        `json:"auth_failed,omitempty"`
	AuthError         string                      `json:"auth_error,omitempty"`
	LastConnected     int64                       `json:"last_connected_ms,omitempty"`
	RemoteDesktopMode kongproto.RemoteDesktopMode `json:"remote_desktop_mode,omitempty"`
	AppleShareAddr    string                      `json:"apple_share_addr,omitempty"`
	AppleShareUser    string                      `json:"apple_share_user,omitempty"`
	Token             string                      `json:"-"` // stored in OS Keychain
	RelayURL          string                      `json:"-"` // stored in OS Keychain alongside Token
}

type bootstrapGatewaysFile struct {
	Version             int                `json:"version"`
	SelectedGatewayID   string             `json:"selected_gateway_id,omitempty"`
	ActiveID            string             `json:"active_id,omitempty"` // read fallback for pre-refactor files
	OnboardingDismissed bool               `json:"onboarding_dismissed,omitempty"`
	BackgroundKeepAlive *bool              `json:"background_keep_alive,omitempty"`
	Gateways            []BootstrapGateway `json:"gateways,omitempty"`
}

// BootstrapGatewayStore persists mobile ingress gateway coordinates to
// bootstrap_gateways.json and bearer/relay secrets to the OS Keychain.
type BootstrapGatewayStore struct {
	mu                  sync.Mutex
	path                string
	secrets             BootstrapSecretStore
	selectedID          string
	onboardingDismissed bool
	backgroundKeepAlive *bool
	entries             []BootstrapGateway
}

// NewBootstrapGatewayStore constructs a BootstrapGatewayStore backed by path and secrets.
func NewBootstrapGatewayStore(path string, secrets BootstrapSecretStore) *BootstrapGatewayStore {
	if secrets == nil {
		secrets = mygo.Secrets.Service(BootstrapSecretServiceName)
	}
	return &BootstrapGatewayStore{
		path:    strings.TrimSpace(path),
		secrets: secrets,
	}
}

func (s *BootstrapGatewayStore) Load() error {
	if s == nil || s.path == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var doc bootstrapGatewaysFile
	if err := json.Unmarshal(raw, &doc); err != nil {
		return err
	}
	sel := strings.TrimSpace(doc.SelectedGatewayID)
	if sel == "" {
		sel = strings.TrimSpace(doc.ActiveID)
	}
	s.selectedID = sel
	s.onboardingDismissed = doc.OnboardingDismissed
	if doc.BackgroundKeepAlive != nil {
		v := *doc.BackgroundKeepAlive
		s.backgroundKeepAlive = &v
	} else {
		s.backgroundKeepAlive = nil
	}
	s.entries = make([]BootstrapGateway, 0, len(doc.Gateways))
	for _, g := range doc.Gateways {
		g.ID = strings.TrimSpace(g.ID)
		if g.ID == "" {
			continue
		}
		g.RoutePolicy = kongproto.NormalizeHostRoutePolicy(g.RoutePolicy)
		g.P2PPolicy = kongproto.NormalizeHostP2PPolicy(g.P2PPolicy)
		if s.secrets != nil {
			if tok, err := s.secrets.Get(g.ID); err == nil && len(tok) > 0 {
				g.Token = strings.TrimSpace(string(tok))
			}
			if rel, err := s.secrets.Get(g.ID + ":relay"); err == nil && len(rel) > 0 {
				g.RelayURL = strings.TrimSpace(string(rel))
			}
		}
		s.entries = append(s.entries, g)
	}
	return nil
}

func (s *BootstrapGatewayStore) List() []BootstrapGateway {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]BootstrapGateway, len(s.entries))
	copy(out, s.entries)
	return out
}

func (s *BootstrapGatewayStore) SelectedGatewayID() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.selectedID
}

func (s *BootstrapGatewayStore) SetSelectedGatewayID(id string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	s.selectedID = strings.TrimSpace(id)
	err := s.saveLocked()
	s.mu.Unlock()
	return err
}

func (s *BootstrapGatewayStore) OnboardingDismissed() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.onboardingDismissed
}

func (s *BootstrapGatewayStore) SetOnboardingDismissed(dismissed bool) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.onboardingDismissed == dismissed {
		s.mu.Unlock()
		return nil
	}
	s.onboardingDismissed = dismissed
	err := s.saveLocked()
	s.mu.Unlock()
	return err
}

func (s *BootstrapGatewayStore) BackgroundKeepAlive() bool {
	if s == nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.backgroundKeepAlive == nil {
		return true
	}
	return *s.backgroundKeepAlive
}

func (s *BootstrapGatewayStore) SetBackgroundKeepAlive(enabled bool) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.backgroundKeepAlive != nil && *s.backgroundKeepAlive == enabled {
		s.mu.Unlock()
		return nil
	}
	v := enabled
	s.backgroundKeepAlive = &v
	err := s.saveLocked()
	s.mu.Unlock()
	return err
}

func (s *BootstrapGatewayStore) SetAuthFailure(id string, authFailed bool, authErr string) {
	if s == nil {
		return
	}
	id = strings.TrimSpace(id)
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.entries {
		if s.entries[i].ID == id || (s.entries[i].HostID != "" && strings.EqualFold(s.entries[i].HostID, id)) {
			s.entries[i].AuthFailed = authFailed
			s.entries[i].AuthError = authErr
			_ = s.saveLocked()
			return
		}
	}
}

func (s *BootstrapGatewayStore) Put(gw BootstrapGateway) error {
	if s == nil {
		return nil
	}
	gw.ID = strings.TrimSpace(gw.ID)
	if gw.ID == "" {
		return errors.New("bootstrap gateway id is required")
	}
	// Unspecified policies inherit the stored choice; an explicit "auto"
	// (Mode auto) replaces it. Capture this before normalization fills Mode in.
	routeUnset := strings.TrimSpace(string(gw.RoutePolicy.Mode)) == ""
	p2pUnset := strings.TrimSpace(string(gw.P2PPolicy.Mode)) == ""
	gw.RoutePolicy = kongproto.NormalizeHostRoutePolicy(gw.RoutePolicy)
	gw.P2PPolicy = kongproto.NormalizeHostP2PPolicy(gw.P2PPolicy)
	if gw.P2PPolicy.RelayURL != "" {
		normalized, err := meshconn.ValidateIrohRelayURL(gw.P2PPolicy.RelayURL)
		if err != nil {
			return err
		}
		gw.P2PPolicy.RelayURL = normalized
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if gw.Token != "" && s.secrets != nil {
		_ = s.secrets.Set(gw.ID, []byte(strings.TrimSpace(gw.Token)))
	}
	if gw.RelayURL != "" && s.secrets != nil {
		_ = s.secrets.Set(gw.ID+":relay", []byte(strings.TrimSpace(gw.RelayURL)))
	}
	replaced := false
	for i := range s.entries {
		if s.entries[i].ID == gw.ID || (gw.HostID != "" && strings.EqualFold(s.entries[i].HostID, gw.HostID)) {
			if gw.Token == "" {
				gw.Token = s.entries[i].Token
			}
			if gw.RelayURL == "" {
				gw.RelayURL = s.entries[i].RelayURL
			}
			if gw.HostID == "" {
				gw.HostID = s.entries[i].HostID
			}
			if gw.Label == "" {
				gw.Label = s.entries[i].Label
			} else if strings.EqualFold(strings.TrimSpace(gw.Source), "icloud") && strings.TrimSpace(s.entries[i].Label) != "" {
				prevCardLabel := ""
				if s.entries[i].Card != nil {
					prevCardLabel = pathfmt.DisplayHostLabel(s.entries[i].Card.Label)
				}
				remoteRenamed := prevCardLabel != "" &&
					strings.EqualFold(strings.TrimSpace(s.entries[i].Label), strings.TrimSpace(prevCardLabel)) &&
					!strings.EqualFold(strings.TrimSpace(gw.Label), strings.TrimSpace(prevCardLabel))
				if !remoteRenamed {
					gw.Label = s.entries[i].Label
				}
			}
			if !gw.Preferred {
				gw.Preferred = s.entries[i].Preferred
			}
			if gw.LastConnected == 0 {
				gw.LastConnected = s.entries[i].LastConnected
			}
			if gw.TLSFingerprint == "" {
				gw.TLSFingerprint = s.entries[i].TLSFingerprint
			}
			if gw.IrohRelayURL == "" {
				gw.IrohRelayURL = s.entries[i].IrohRelayURL
			}
			if len(gw.Endpoints) == 0 {
				gw.Endpoints = s.entries[i].Endpoints
			}
			if len(gw.IrohDirectAddrs) == 0 {
				gw.IrohDirectAddrs = s.entries[i].IrohDirectAddrs
			}
			if routeUnset {
				gw.RoutePolicy = s.entries[i].RoutePolicy
			}
			if p2pUnset {
				gw.P2PPolicy = s.entries[i].P2PPolicy
			}
			if gw.RemoteDesktopMode == "" {
				gw.RemoteDesktopMode = s.entries[i].RemoteDesktopMode
			}
			if gw.AppleShareAddr == "" {
				gw.AppleShareAddr = s.entries[i].AppleShareAddr
			}
			if gw.AppleShareUser == "" {
				gw.AppleShareUser = s.entries[i].AppleShareUser
			}
			if gw.Card == nil && s.entries[i].Card != nil {
				cp := *s.entries[i].Card
				gw.Card = &cp
			}
			if s.entries[i].ID != gw.ID && s.secrets != nil {
				if gw.Token != "" {
					_ = s.secrets.Set(gw.ID, []byte(strings.TrimSpace(gw.Token)))
				}
				if gw.RelayURL != "" {
					_ = s.secrets.Set(gw.ID+":relay", []byte(strings.TrimSpace(gw.RelayURL)))
				}
			}
			if strings.EqualFold(s.selectedID, s.entries[i].ID) || (gw.HostID != "" && strings.EqualFold(s.selectedID, gw.HostID)) {
				s.selectedID = gw.ID
			}
			s.entries[i] = gw
			replaced = true
			break
		}
	}
	if !replaced {
		s.entries = append(s.entries, gw)
	}
	if s.selectedID == "" && len(s.entries) == 1 {
		s.selectedID = gw.ID
	}
	return s.saveLocked()
}

func (s *BootstrapGatewayStore) Remove(id string) error {
	if s == nil {
		return nil
	}
	id = strings.TrimSpace(id)
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.entries[:0]
	for _, g := range s.entries {
		if g.ID != id {
			next = append(next, g)
		}
	}
	s.entries = next
	if s.selectedID == id {
		s.selectedID = ""
		if len(s.entries) > 0 {
			s.selectedID = s.entries[0].ID
		}
	}
	if s.secrets != nil {
		_ = s.secrets.Delete(id)
		_ = s.secrets.Delete(id + ":relay")
	}
	return s.saveLocked()
}

func (s *BootstrapGatewayStore) RemoveBySource(source string) {
	if s == nil {
		return
	}
	want := strings.ToLower(strings.TrimSpace(source))
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.entries[:0]
	for _, g := range s.entries {
		if strings.ToLower(strings.TrimSpace(g.Source)) == want {
			if s.secrets != nil {
				_ = s.secrets.Delete(g.ID)
				_ = s.secrets.Delete(g.ID + ":relay")
			}
			if s.selectedID == g.ID {
				s.selectedID = ""
			}
			continue
		}
		next = append(next, g)
	}
	s.entries = next
	if s.selectedID == "" && len(s.entries) > 0 {
		s.selectedID = s.entries[0].ID
	}
	_ = s.saveLocked()
}

func (s *BootstrapGatewayStore) saveLocked() error {
	if s.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0700); err != nil {
		return err
	}
	var keepAlivePtr *bool
	if s.backgroundKeepAlive != nil {
		v := *s.backgroundKeepAlive
		keepAlivePtr = &v
	}
	doc := bootstrapGatewaysFile{
		Version:             2,
		SelectedGatewayID:   s.selectedID,
		OnboardingDismissed: s.onboardingDismissed,
		BackgroundKeepAlive: keepAlivePtr,
		Gateways:            make([]BootstrapGateway, len(s.entries)),
	}
	for i, g := range s.entries {
		g.Token = ""
		g.RelayURL = ""
		doc.Gateways[i] = g
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// MigrateLegacyMobileFiles migrates pre-refactor mobile files into bootstrap_gateways.json + Keychain.
func MigrateLegacyMobileFiles(userDataDir string, store *BootstrapGatewayStore) (int, error) {
	dir := strings.TrimSpace(userDataDir)
	if dir == "" {
		return 0, nil
	}
	migrated := 0
	legacyHostsPath := filepath.Join(dir, "hosts.json")
	if raw, err := os.ReadFile(legacyHostsPath); err == nil {
		var legacy struct {
			Records []kongproto.HostRecord `json:"records"`
			Hosts   []kongproto.HostRecord `json:"hosts"`
		}
		if err := json.Unmarshal(raw, &legacy); err == nil && store != nil {
			all := append(append([]kongproto.HostRecord(nil), legacy.Records...), legacy.Hosts...)
			dialable := 0
			for _, h := range all {
				if h.Disabled {
					continue
				}
				id := firstNonEmpty(h.ID, h.HostID)
				if id == "" || len(h.Endpoints) == 0 {
					continue
				}
				dialable++
				if err := store.Put(BootstrapGateway{
					ID:              id,
					HostID:          strings.TrimSpace(h.HostID),
					Label:           strings.TrimSpace(h.Label),
					Endpoints:       slices.Clone(h.Endpoints),
					TLSFingerprint:  strings.TrimSpace(h.TLSFingerprint),
					IrohRelayURL:    strings.TrimSpace(h.IrohRelayURL),
					IrohDirectAddrs: slices.Clone(h.IrohDirectAddrs),
					RelayURL:        strings.TrimSpace(h.RelayURL),
					Source:          "paired",
					Token:           strings.TrimSpace(h.Token),
				}); err == nil {
					migrated++
				}
			}
			if dialable == 0 || migrated > 0 {
				_ = os.Remove(legacyHostsPath)
			}
		}
	}
	legacyPrefsPath := filepath.Join(dir, "preferences.json")
	if raw, err := os.ReadFile(legacyPrefsPath); err == nil && store != nil && !store.OnboardingDismissed() {
		var legacyPrefs struct {
			Interface struct {
				OnboardingCompleted bool `json:"onboardingCompleted"`
			} `json:"interface"`
		}
		if json.Unmarshal(raw, &legacyPrefs) == nil && legacyPrefs.Interface.OnboardingCompleted {
			_ = store.SetOnboardingDismissed(true)
		}
	}
	for _, obsolete := range []string{
		"preferences.json",
		"composer_drafts.json",
		"remote_hosts_cache.json",
		"cloud_registry_cache.json",
	} {
		_ = os.Remove(filepath.Join(dir, obsolete))
	}
	_ = os.RemoveAll(filepath.Join(dir, "session_cache"))
	return migrated, nil
}

// DialInputForBootstrapGateway builds HostDialInput for one BootstrapGateway.
func DialInputForBootstrapGateway(gw BootstrapGateway) meshconn.HostDialInput {
	var card kongproto.NodeCard
	if gw.Card != nil {
		card = gw.Card.Normalized()
	} else {
		card = kongproto.NodeCardFromHostRecord(kongproto.HostRecord{
			ID:              gw.ID,
			HostID:          gw.HostID,
			Label:           gw.Label,
			TLSFingerprint:  gw.TLSFingerprint,
			Endpoints:       slices.Clone(gw.Endpoints),
			IrohRelayURL:    gw.IrohRelayURL,
			IrohDirectAddrs: slices.Clone(gw.IrohDirectAddrs),
			RelayURL:        gw.RelayURL,
		})
	}
	return meshconn.HostDialInput{
		Card:         card,
		RawEndpoints: slices.Clone(gw.Endpoints),
		RelaySecret:  strings.TrimSpace(gw.RelayURL),
		AllowSSH:     false, // Mobile never runs OpenSSH ControlMaster
		RoutePolicy:  gw.RoutePolicy,
		P2PPolicy:    gw.P2PPolicy,
	}
}

// ResolveSelectedBootstrapGateway merges stored gateways with optional iCloud NodeCards
// and returns ONLY the single user-selected gateway (or pins the initial default if unset).
// It NEVER fails over or switches to a different machine on disconnect.
func ResolveSelectedBootstrapGateway(
	ctx context.Context,
	store *BootstrapGatewayStore,
	icloudPeers func(ctx context.Context) []applecloud.CloudNodeEntry,
) (BootstrapGateway, bool) {
	if icloudPeers != nil {
		for _, entry := range icloudPeers(ctx) {
			tok := strings.TrimSpace(entry.AccessToken)
			if tok == "" {
				continue
			}
			var card kongproto.NodeCard
			if json.Unmarshal([]byte(entry.NodeCardJSON), &card) != nil {
				continue
			}
			if card.HostID == "" {
				card.HostID = strings.TrimSpace(entry.HostID)
			}
			card = card.Normalized()
			eps := card.AllEndpoints()
			if card.HostID == "" || len(eps) == 0 {
				continue
			}
			cardCopy := card
			gw := BootstrapGateway{
				ID:              "icloud:" + card.HostID,
				HostID:          card.HostID,
				Label:           card.Label,
				Endpoints:       eps,
				TLSFingerprint:  card.TLSFP,
				IrohRelayURL:    card.Channels.P2P.RelayURL,
				IrohDirectAddrs: slices.Clone(card.Channels.P2P.DirectAddrs),
				Card:            &cardCopy,
				Source:          "icloud",
				Token:           tok,
				RelayURL:        strings.TrimSpace(entry.RelaySecret),
			}
			if store != nil {
				_ = store.Put(gw)
			}
		}
	}
	if store == nil {
		return BootstrapGateway{}, false
	}
	all := store.List()
	var valid []BootstrapGateway
	for _, g := range all {
		if len(g.Endpoints) == 0 {
			continue
		}
		if g.Source == "icloud" && strings.TrimSpace(g.Token) == "" {
			continue
		}
		valid = append(valid, g)
	}
	if len(valid) == 0 {
		return BootstrapGateway{}, false
	}
	wantID := strings.TrimSpace(store.SelectedGatewayID())
	if wantID != "" {
		for _, g := range valid {
			if strings.EqualFold(g.ID, wantID) || (g.HostID != "" && strings.EqualFold(g.HostID, wantID)) {
				return g, true
			}
		}
	}
	chosen := valid[0]
	for _, g := range valid[1:] {
		if g.Preferred && !chosen.Preferred {
			chosen = g
		} else if g.Preferred == chosen.Preferred && g.LastConnected > chosen.LastConnected {
			chosen = g
		}
	}
	_ = store.SetSelectedGatewayID(chosen.ID)
	return chosen, true
}

// DialSingleBootstrapGateway dials ONLY the specified gateway across its own eligible
// channels via HostConnector, never racing or jumping to any other host.
func DialSingleBootstrapGateway(
	ctx context.Context,
	gw BootstrapGateway,
	store *BootstrapGatewayStore,
	localNet func(ctx context.Context) meshconn.LocalNetSnapshot,
	dialFn func(ctx context.Context, gw BootstrapGateway, channel, endpoint string) (Client, error),
) (Client, string, int64, error) {
	if dialFn == nil {
		dialFn = func(dCtx context.Context, g BootstrapGateway, _, ep string) (Client, error) {
			cli, err := kongrpc.ConnectControl(dCtx, kongrpc.ClientOptions{
				Endpoint:        ep,
				BearerToken:     g.Token,
				RelayURL:        g.RelayURL,
				TLSFingerprint:  g.TLSFingerprint,
				IrohRelayURL:    g.IrohRelayURL,
				IrohDirectAddrs: slices.Clone(g.IrohDirectAddrs),
				ClientLabel:     "Kong",
				ClientKind:      "app",
			})
			if err != nil {
				return nil, err
			}
			return WrapKongdClient(cli), nil
		}
	}
	hc := meshconn.NewHostConnector(meshconn.HostConnectorConfig[Client]{
		InitialInput: DialInputForBootstrapGateway(gw),
		Source:       gw.Source,
		LocalNet:     localNet,
		MeasureRTT: func(c Client) (int, bool) {
			if c == nil {
				return 0, false
			}
			if raw := c.RawClient(); raw != nil {
				return raw.LatestRTTMs(), true
			}
			return 0, false
		},
		IsRelayedConn: func(c Client) bool {
			if c == nil {
				return false
			}
			raw := c.RawClient()
			if raw == nil {
				return false
			}
			pi, ok := raw.IrohPathInfo()
			return ok && strings.EqualFold(strings.TrimSpace(pi.PathKind), "relay")
		},
		DialEndpoint: func(dCtx context.Context, channel, endpoint string) (Client, error) {
			return dialFn(dCtx, gw, channel, endpoint)
		},
		CloseConn: func(c Client) {
			if c != nil {
				_ = c.Close(context.Background())
			}
		},
	})
	out, hardAuth, err := hc.DialOnce(ctx)
	if err != nil {
		if hardAuth && store != nil {
			store.SetAuthFailure(gw.ID, true, err.Error())
		}
		return nil, "", 0, err
	}
	if store != nil {
		gw.AuthFailed = false
		gw.AuthError = ""
		gw.LastConnected = time.Now().UnixMilli()
		_ = store.Put(gw)
	}
	return out.Conn, out.Endpoint, int64(out.RTTMs), nil
}

func bootstrapGatewayDisplayLabel(gw BootstrapGateway) string {
	values := []string{gw.Label}
	if gw.Card != nil {
		values = append(values, gw.Card.Label, gw.Card.Capabilities.Hostname)
	}
	return hostDisplayName(values...)
}

func (g *Manager) selectedBootstrapGateway() (BootstrapGateway, bool) {
	if g == nil {
		return BootstrapGateway{}, false
	}
	g.rt.Mu.RLock()
	store := g.rt.BootstrapStore
	connID := strings.TrimSpace(g.rt.ConnectorGatewayID)
	activeID := strings.TrimSpace(g.rt.ActiveGatewayID)
	g.rt.Mu.RUnlock()
	if store == nil {
		return BootstrapGateway{}, false
	}
	entries := store.List()
	if len(entries) == 0 {
		return BootstrapGateway{}, false
	}
	selectedID := strings.TrimSpace(store.SelectedGatewayID())
	for _, want := range []string{connID, selectedID, activeID} {
		if want == "" {
			continue
		}
		for _, entry := range entries {
			if strings.EqualFold(entry.ID, want) || (entry.HostID != "" && strings.EqualFold(entry.HostID, want)) {
				return entry, true
			}
		}
	}
	return BootstrapGateway{}, false
}
