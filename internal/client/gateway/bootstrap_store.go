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

// BootstrapSecretStore is the OS Keychain service where older builds kept
// a bearer token per gateway. The upgrade to version 4 deletes them.
type BootstrapSecretStore interface {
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
	Source            string                      `json:"source,omitempty"` // "icloud" | "join" | "manual"
	LastConnected     int64                       `json:"last_connected_ms,omitempty"`
	RemoteDesktopMode kongproto.RemoteDesktopMode `json:"remote_desktop_mode,omitempty"`
	AppleShareAddr    string                      `json:"apple_share_addr,omitempty"`
	AppleShareUser    string                      `json:"apple_share_user,omitempty"`
}

// bootstrapGatewaysVersion is the file format: version 3 keeps only device
// endpoints and no relay secret; version 4 keeps no bearer token, since a
// computer lets the phone in by its device key (docs/specs/devices.md 2.5).
const bootstrapGatewaysVersion = 4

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
	PinnedGatewayID     string             `json:"pinned_gateway_id,omitempty"`
	ActiveID            string             `json:"active_id,omitempty"` // read fallback for pre-refactor files
	OnboardingDismissed bool               `json:"onboarding_dismissed,omitempty"`
	BackgroundKeepAlive *bool              `json:"background_keep_alive,omitempty"`
	Gateways            []BootstrapGateway `json:"gateways,omitempty"`
}

// BootstrapGatewayStore persists mobile ingress gateways to
// bootstrap_gateways.json.
type BootstrapGatewayStore struct {
	mu                  sync.Mutex
	path                string
	secrets             BootstrapSecretStore
	deleteLegacyKey     func()
	selectedID          string
	pinnedID            string
	onboardingDismissed bool
	backgroundKeepAlive *bool
	entries             []BootstrapGateway
}

// NewBootstrapGatewayStore constructs a BootstrapGatewayStore backed by path and secrets.
// A nil secrets uses the OS Keychain, where the upgrade also deletes the
// older builds' pairing key.
func NewBootstrapGatewayStore(path string, secrets BootstrapSecretStore) *BootstrapGatewayStore {
	s := &BootstrapGatewayStore{path: strings.TrimSpace(path), secrets: secrets}
	if secrets == nil {
		s.secrets = mygo.Secrets.Service(BootstrapSecretServiceName)
		s.deleteLegacyKey = deleteLegacyPairingKey
	}
	return s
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
	s.pinnedID = strings.TrimSpace(doc.PinnedGatewayID)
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
			// secret and the bearer token have nothing left to serve.
			g.Endpoints = nil
			if key, ok := bootstrapGatewayKey(g); ok {
				g.Endpoints = []string{kongproto.FormatIrohP2PEndpoint(key)}
			}
			if s.secrets != nil {
				_ = s.secrets.Delete(g.ID + ":relay")
				_ = s.secrets.Delete(g.ID)
			}
		}
		s.entries = append(s.entries, g)
	}
	if migrate {
		if s.deleteLegacyKey != nil {
			s.deleteLegacyKey()
		}
		return s.saveLocked()
	}
	return nil
}

// deleteLegacyPairingKey deletes the key older builds signed pairing
// requests with; joining the user's devices uses the device key.
func deleteLegacyPairingKey() {
	account := "manual-pairing-device"
	if path := os.Getenv("KONG_PREFERENCES_PATH"); path != "" {
		account += "-" + kongproto.Sha256Hex(path)
	}
	_ = mygo.Secrets.Delete(account)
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

// PinnedGatewayID is the computer the user pinned the phone to, or "" when
// the phone goes through whichever computer is online (docs/specs/devices.md
// 3.10).
func (s *BootstrapGatewayStore) PinnedGatewayID() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pinnedID
}

// SetPinnedGatewayID pins the phone to a computer; "" lets it pick.
func (s *BootstrapGatewayStore) SetPinnedGatewayID(id string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	s.pinnedID = strings.TrimSpace(id)
	err := s.saveLocked()
	s.mu.Unlock()
	return err
}

// gatewayIs reports whether id names gw, by its id or its host id.
func gatewayIs(gw BootstrapGateway, id string) bool {
	id = strings.TrimSpace(id)
	return id != "" && (strings.EqualFold(gw.ID, id) || (gw.HostID != "" && strings.EqualFold(gw.HostID, id)))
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

	replaced := false
	for i := range s.entries {
		if s.entries[i].ID == gw.ID || (gw.HostID != "" && strings.EqualFold(s.entries[i].HostID, gw.HostID)) {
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
			if strings.EqualFold(s.selectedID, s.entries[i].ID) || (gw.HostID != "" && strings.EqualFold(s.selectedID, gw.HostID)) {
				s.selectedID = gw.ID
			}
			if strings.EqualFold(s.pinnedID, s.entries[i].ID) || (gw.HostID != "" && strings.EqualFold(s.pinnedID, gw.HostID)) {
				s.pinnedID = gw.ID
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
	if s.pinnedID == id {
		s.pinnedID = ""
	}
	if s.selectedID == id {
		s.selectedID = ""
		if len(s.entries) > 0 {
			s.selectedID = s.entries[0].ID
		}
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
			if s.selectedID == g.ID {
				s.selectedID = ""
			}
			if gatewayIs(g, s.pinnedID) {
				s.pinnedID = ""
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
// longer present in a live, non-empty CloudKit snapshot. Code-joined and manual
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
				if strings.EqualFold(s.selectedID, g.ID) || (g.HostID != "" && strings.EqualFold(s.selectedID, g.HostID)) {
					s.selectedID = ""
				}
				if gatewayIs(g, s.pinnedID) {
					s.pinnedID = ""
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
		PinnedGatewayID:     s.pinnedID,
		OnboardingDismissed: s.onboardingDismissed,
		BackgroundKeepAlive: keepAlivePtr,
		Gateways:            make([]BootstrapGateway, len(s.entries)),
	}
	copy(doc.Gateways, s.entries)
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

// MigrateLegacyMobileFiles migrates pre-refactor mobile files into bootstrap_gateways.json.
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
					Source:          "join",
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

// ResolveSelectedBootstrapGateway merges stored gateways with the computers
// of the account's iCloud zone and returns the one the phone goes through:
// the pinned computer, else the selected one (the one it went through
// last, or was just sent to), else the one it last had a session with. It
// makes the pick the selected one. Moving to another computer when this one
// cannot be reached is the ingress's (ingress_move.go).
func ResolveSelectedBootstrapGateway(
	ctx context.Context,
	store *BootstrapGatewayStore,
	icloudPeers func(ctx context.Context) []applecloud.CloudNodeEntry,
) (BootstrapGateway, bool) {
	if icloudPeers != nil {
		liveHostIDs := make(map[string]bool)
		for _, entry := range icloudPeers(ctx) {
			gw, ok := ICloudBootstrapGateway(entry)
			if !ok {
				continue
			}
			liveHostIDs[strings.ToLower(gw.HostID)] = true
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
		valid = append(valid, g)
	}
	if len(valid) == 0 {
		return BootstrapGateway{}, false
	}
	for _, wantID := range []string{store.PinnedGatewayID(), store.SelectedGatewayID()} {
		for _, g := range valid {
			if gatewayIs(g, wantID) {
				if !strings.EqualFold(store.SelectedGatewayID(), g.ID) {
					_ = store.SetSelectedGatewayID(g.ID)
				}
				return g, true
			}
		}
	}
	chosen := valid[0]
	for _, g := range valid[1:] {
		if g.LastConnected > chosen.LastConnected {
			chosen = g
		}
	}
	_ = store.SetSelectedGatewayID(chosen.ID)
	return chosen, true
}

// ICloudBootstrapGateway is the gateway an entry of the account's iCloud
// zone names: a computer of the account, reached by its device key. Phones
// and tablets in the zone are not gateways.
func ICloudBootstrapGateway(entry applecloud.CloudNodeEntry) (BootstrapGateway, bool) {
	var card kongproto.NodeCard
	if json.Unmarshal([]byte(entry.NodeCardJSON), &card) != nil {
		return BootstrapGateway{}, false
	}
	if card.HostID == "" {
		card.HostID = strings.TrimSpace(entry.HostID)
	}
	card = card.Normalized()
	key := card.DeviceKey()
	if card.HostID == "" || key == "" || kongproto.IsPhoneDeviceKind(card.Platform) {
		return BootstrapGateway{}, false
	}
	return BootstrapGateway{
		ID:              "icloud:" + card.HostID,
		HostID:          card.HostID,
		Label:           pathfmt.DisplayHostLabel(card.Label),
		Endpoints:       []string{kongproto.FormatIrohP2PEndpoint(key)},
		IrohRelayURLs:   slices.Clone(card.Channels.P2P.RelayURLs),
		IrohDirectAddrs: slices.Clone(card.Channels.P2P.DirectAddrs),
		Card:            &card,
		Source:          "icloud",
	}, true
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
