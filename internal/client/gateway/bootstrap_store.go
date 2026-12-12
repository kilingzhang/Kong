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

	"github.com/egoist/mygo"

	"kong/internal/applecloud"
	"kong/internal/kongproto"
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

// BootstrapGateway is one computer the phone can use as its ingress: its
// device endpoint (p2p://<device key>), the roads to it, and its card.
type BootstrapGateway struct {
	ID                string                      `json:"id"`
	HostID            string                      `json:"host_id,omitempty"`
	Label             string                      `json:"label,omitempty"`
	Endpoints         []string                    `json:"endpoints,omitempty"`
	IrohRelayURLs     []string                    `json:"iroh_relay_urls,omitempty"`
	IrohDirectAddrs   []string                    `json:"iroh_direct_addrs,omitempty"`
	Card              *kongproto.NodeCard         `json:"card,omitempty"`
	Source            string                      `json:"source,omitempty"` // "paired" | "icloud" | "manual"
	Preferred         bool                        `json:"preferred,omitempty"`
	AuthFailed        bool                        `json:"auth_failed,omitempty"`
	AuthError         string                      `json:"auth_error,omitempty"`
	LastConnected     int64                       `json:"last_connected_ms,omitempty"`
	RemoteDesktopMode kongproto.RemoteDesktopMode `json:"remote_desktop_mode,omitempty"`
	AppleShareAddr    string                      `json:"apple_share_addr,omitempty"`
	AppleShareUser    string                      `json:"apple_share_user,omitempty"`
	Token             string                      `json:"-"` // stored in OS Keychain
}

// bootstrapGatewaysVersion is the file format: version 3 keeps only device
// endpoints and no relay secret.
const bootstrapGatewaysVersion = 3

// bootstrapGatewayCard is the card to reach a gateway by: its own, or one
// made from its device endpoint and roads.
func bootstrapGatewayCard(gw BootstrapGateway) kongproto.NodeCard {
	return kongproto.NodeCardFromHostRecord(kongproto.HostRecord{
		Card:            gw.Card,
		HostID:          gw.HostID,
		Label:           gw.Label,
		Endpoints:       gw.Endpoints,
		IrohRelayURLs:   gw.IrohRelayURLs,
		IrohDirectAddrs: gw.IrohDirectAddrs,
	})
}

// bootstrapGatewayKey is the gateway's device key.
func bootstrapGatewayKey(gw BootstrapGateway) (string, bool) {
	key := bootstrapGatewayCard(gw).DeviceKey()
	return key, key != ""
}

// bootstrapGatewayDevice is the device a gateway is reached as.
func bootstrapGatewayDevice(gw BootstrapGateway) (meshconn.Device, bool) {
	return meshconn.DeviceFromCard(bootstrapGatewayCard(gw))
}

type bootstrapGatewaysFile struct {
	Version             int                `json:"version"`
	SelectedGatewayID   string             `json:"selected_gateway_id,omitempty"`
	ActiveID            string             `json:"active_id,omitempty"` // read fallback for pre-refactor files
	OnboardingDismissed bool               `json:"onboarding_dismissed,omitempty"`
	BackgroundKeepAlive *bool              `json:"background_keep_alive,omitempty"`
	Gateways            []BootstrapGateway `json:"gateways,omitempty"`
}

// BootstrapGatewayStore persists mobile ingress gateways to
// bootstrap_gateways.json and their bearer tokens to the OS Keychain.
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
	migrate := doc.Version < bootstrapGatewaysVersion
	s.entries = make([]BootstrapGateway, 0, len(doc.Gateways))
	for _, g := range doc.Gateways {
		g.ID = strings.TrimSpace(g.ID)
		if g.ID == "" {
			continue
		}
		if migrate {
			// Gateways are reached by device key alone; the Kong relay
			// secret has nothing left to serve.
			g.Endpoints = nil
			if key, ok := bootstrapGatewayKey(g); ok {
				g.Endpoints = []string{kongproto.FormatIrohP2PEndpoint(key)}
			}
			if s.secrets != nil {
				_ = s.secrets.Delete(g.ID + ":relay")
			}
		}
		if s.secrets != nil {
			if tok, err := s.secrets.Get(g.ID); err == nil && len(tok) > 0 {
				g.Token = strings.TrimSpace(string(tok))
			}
		}
		s.entries = append(s.entries, g)
	}
	if migrate {
		return s.saveLocked()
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
	s.mu.Lock()
	defer s.mu.Unlock()

	if gw.Token != "" && s.secrets != nil {
		_ = s.secrets.Set(gw.ID, []byte(strings.TrimSpace(gw.Token)))
	}
	replaced := false
	for i := range s.entries {
		if s.entries[i].ID == gw.ID || (gw.HostID != "" && strings.EqualFold(s.entries[i].HostID, gw.HostID)) {
			if gw.Token == "" {
				gw.Token = s.entries[i].Token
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
			if len(gw.IrohRelayURLs) == 0 {
				gw.IrohRelayURLs = s.entries[i].IrohRelayURLs
			}
			if len(gw.Endpoints) == 0 {
				gw.Endpoints = s.entries[i].Endpoints
			}
			if len(gw.IrohDirectAddrs) == 0 {
				gw.IrohDirectAddrs = s.entries[i].IrohDirectAddrs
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
			if oldID := s.entries[i].ID; oldID != gw.ID && s.secrets != nil {
				// The host ID changed: move the bearer token to the new
				// account and drop the old one so it does not linger in the
				// Keychain.
				if gw.Token == "" {
					if raw, err := s.secrets.Get(oldID); err == nil && len(raw) > 0 {
						gw.Token = string(raw)
					}
				}
				if gw.Token != "" {
					if err := s.secrets.Set(gw.ID, []byte(strings.TrimSpace(gw.Token))); err == nil {
						_ = s.secrets.Delete(oldID)
					}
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

// PruneStaleICloud removes cached source=="icloud" entries whose HostID is no
// longer present in a live, non-empty CloudKit snapshot. Paired and manual
// gateways are never removed.
func (s *BootstrapGatewayStore) PruneStaleICloud(liveHostIDs map[string]bool) int {
	if s == nil || len(liveHostIDs) == 0 {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	removed := 0
	next := s.entries[:0]
	for _, g := range s.entries {
		if strings.EqualFold(strings.TrimSpace(g.Source), "icloud") {
			hid := strings.ToLower(strings.TrimSpace(g.HostID))
			if hid == "" {
				hid = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(g.ID), "icloud:"))
			}
			if !liveHostIDs[hid] {
				if s.secrets != nil {
					_ = s.secrets.Delete(g.ID)
				}
				if strings.EqualFold(s.selectedID, g.ID) || (g.HostID != "" && strings.EqualFold(s.selectedID, g.HostID)) {
					s.selectedID = ""
				}
				removed++
				continue
			}
		}
		next = append(next, g)
	}
	if removed == 0 {
		return 0
	}
	s.entries = next
	if s.selectedID == "" && len(s.entries) > 0 {
		s.selectedID = s.entries[0].ID
	}
	_ = s.saveLocked()
	return removed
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
		Version:             bootstrapGatewaysVersion,
		SelectedGatewayID:   s.selectedID,
		OnboardingDismissed: s.onboardingDismissed,
		BackgroundKeepAlive: keepAlivePtr,
		Gateways:            make([]BootstrapGateway, len(s.entries)),
	}
	for i, g := range s.entries {
		g.Token = ""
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
				key := kongproto.NodeCardFromHostRecord(h).DeviceKey()
				if id == "" || key == "" {
					continue
				}
				dialable++
				if err := store.Put(BootstrapGateway{
					ID:              id,
					HostID:          strings.TrimSpace(h.HostID),
					Label:           strings.TrimSpace(h.Label),
					Endpoints:       []string{kongproto.FormatIrohP2PEndpoint(key)},
					IrohRelayURLs:   kongproto.UniqueTrimmedStrings(h.IrohRelayURLs),
					IrohDirectAddrs: slices.Clone(h.IrohDirectAddrs),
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
		"icloud-registry.json",
	} {
		_ = os.Remove(filepath.Join(dir, obsolete))
	}
	_ = os.RemoveAll(filepath.Join(dir, "session_cache"))
	return migrated, nil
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
		liveHostIDs := make(map[string]bool)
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
			key := card.DeviceKey()
			if card.HostID == "" || key == "" {
				continue
			}
			liveHostIDs[strings.ToLower(card.HostID)] = true
			cardCopy := card
			gw := BootstrapGateway{
				ID:              "icloud:" + card.HostID,
				HostID:          card.HostID,
				Label:           card.Label,
				Endpoints:       []string{kongproto.FormatIrohP2PEndpoint(key)},
				IrohRelayURLs:   slices.Clone(card.Channels.P2P.RelayURLs),
				IrohDirectAddrs: slices.Clone(card.Channels.P2P.DirectAddrs),
				Card:            &cardCopy,
				Source:          "icloud",
				Token:           tok,
			}
			if store != nil {
				_ = store.Put(gw)
			}
		}
		if store != nil && len(liveHostIDs) > 0 {
			store.PruneStaleICloud(liveHostIDs)
		}
	}
	if store == nil {
		return BootstrapGateway{}, false
	}
	all := store.List()
	var valid []BootstrapGateway
	for _, g := range all {
		if _, ok := bootstrapGatewayKey(g); !ok {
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
	connID := strings.TrimSpace(g.rt.IngressGatewayID)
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
