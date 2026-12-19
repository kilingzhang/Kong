package kongproto

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"sort"
	"strings"
	"time"
)

// How a device came into the user's devices list. See docs/specs/devices.md.
const (
	DeviceAddedSelf      = "self"
	DeviceAddedICloud    = "icloud"
	DeviceAddedTailscale = "tailscale"
	DeviceAddedNearby    = "nearby"
	DeviceAddedLink      = "link"
	DeviceAddedSSH       = "ssh"
	DeviceAddedUpgrade   = "upgrade"
)

// Devices list methods and events.
const (
	DevicesListMethod    = "devices.list"
	DevicesAddMethod     = "devices.add"
	DevicesSyncMethod    = "devices.sync"
	DevicesRemoveMethod  = "devices.remove"
	DevicesRenameMethod  = "devices.rename"
	DevicesChangedEvent  = "devices_changed"
	ErrCodeNotInDevices  = "not_in_devices"
	DeviceNameMaxRunes   = 128
	devicesListMaxLength = 4096
)

// DeviceEntry is one device of the user's devices list, as every one of the
// user's devices keeps it. Two copies of an entry merge field group by field
// group: the state (added or removed) by StateAtMs, the name and kind by
// InfoAtMs. The newest change of each group wins, so a rename made on a
// device that missed a removal does not bring the device back.
type DeviceEntry struct {
	// Key is the device key: the Ed25519 key that is the device's Iroh
	// endpoint ID, lower-case hex.
	Key string `json:"key"`

	Name     string `json:"name,omitempty"`
	Kind     string `json:"kind,omitempty"`
	InfoAtMs int64  `json:"info_at_ms,omitempty"`

	Removed   bool   `json:"removed,omitempty"`
	AddedVia  string `json:"added_via,omitempty"`
	StateAtMs int64  `json:"state_at_ms"`
	// ChangedBy is the key of the device that made the state change.
	ChangedBy string `json:"changed_by,omitempty"`
}

// Normalized returns e with its key lower-cased and its text trimmed.
func (e DeviceEntry) Normalized() DeviceEntry {
	e.Key = strings.ToLower(strings.TrimSpace(e.Key))
	e.Name = TruncateDeviceName(e.Name)
	e.Kind = strings.ToLower(strings.TrimSpace(e.Kind))
	e.AddedVia = strings.ToLower(strings.TrimSpace(e.AddedVia))
	e.ChangedBy = strings.ToLower(strings.TrimSpace(e.ChangedBy))
	if e.Removed {
		e.AddedVia = ""
	}
	return e
}

// Valid reports whether e names a device by a well-formed key.
func (e DeviceEntry) Valid() bool {
	return IsIrohEndpointID(strings.ToLower(strings.TrimSpace(e.Key)))
}

// TruncateDeviceName trims a device name and limits it to DeviceNameMaxRunes.
func TruncateDeviceName(name string) string {
	name = strings.TrimSpace(name)
	if r := []rune(name); len(r) > DeviceNameMaxRunes {
		name = strings.TrimSpace(string(r[:DeviceNameMaxRunes]))
	}
	return name
}

// stateWins reports whether a's state change wins over b's. On equal times
// a removal wins, and then the larger device key that made the change, so
// every device reaches the same result in any order.
func stateWins(a, b DeviceEntry) bool {
	if a.StateAtMs != b.StateAtMs {
		return a.StateAtMs > b.StateAtMs
	}
	if a.Removed != b.Removed {
		return a.Removed
	}
	if a.ChangedBy != b.ChangedBy {
		return a.ChangedBy > b.ChangedBy
	}
	return a.AddedVia > b.AddedVia
}

// infoWins reports whether a's name and kind win over b's.
func infoWins(a, b DeviceEntry) bool {
	if a.InfoAtMs != b.InfoAtMs {
		return a.InfoAtMs > b.InfoAtMs
	}
	if a.Name != b.Name {
		return a.Name > b.Name
	}
	return a.Kind > b.Kind
}

// MergeDeviceEntry merges two copies of one device's entry. It is
// commutative, associative, and idempotent.
func MergeDeviceEntry(a, b DeviceEntry) DeviceEntry {
	a, b = a.Normalized(), b.Normalized()
	out := a
	if stateWins(b, a) {
		out.Removed, out.AddedVia, out.StateAtMs, out.ChangedBy = b.Removed, b.AddedVia, b.StateAtMs, b.ChangedBy
	}
	if infoWins(b, a) {
		out.Name, out.Kind, out.InfoAtMs = b.Name, b.Kind, b.InfoAtMs
	}
	return out
}

// MergeDeviceLists merges incoming into current, keyed by device key, and
// returns the merged list sorted by key and the entries that changed. Invalid
// entries are dropped.
func MergeDeviceLists(current, incoming []DeviceEntry) (merged []DeviceEntry, changed []DeviceEntry) {
	byKey := make(map[string]DeviceEntry, len(current)+len(incoming))
	for _, e := range current {
		if !e.Valid() {
			continue
		}
		e = e.Normalized()
		if prev, ok := byKey[e.Key]; ok {
			e = MergeDeviceEntry(prev, e)
		}
		byKey[e.Key] = e
	}
	for i, e := range incoming {
		if i >= devicesListMaxLength {
			break
		}
		if !e.Valid() {
			continue
		}
		e = e.Normalized()
		prev, ok := byKey[e.Key]
		next := e
		if ok {
			next = MergeDeviceEntry(prev, e)
		}
		if !ok || next != prev {
			byKey[e.Key] = next
			changed = append(changed, next)
		}
	}
	merged = make([]DeviceEntry, 0, len(byKey))
	for _, e := range byKey {
		merged = append(merged, e)
	}
	sort.Slice(merged, func(i, j int) bool { return merged[i].Key < merged[j].Key })
	sort.Slice(changed, func(i, j int) bool { return changed[i].Key < changed[j].Key })
	return merged, changed
}

// DevicesListOutput is this device's copy of the user's devices list.
type DevicesListOutput struct {
	// Self is this device's key.
	Self    string        `json:"self"`
	Devices []DeviceEntry `json:"devices"`
}

// DevicesSyncInput carries a device's copy of the list to another device,
// with the cards of the computers in it that the sender holds, so a device
// can reach one it learns of from the list (docs/specs/devices.md 2.2).
type DevicesSyncInput struct {
	Devices []DeviceEntry `json:"devices"`
	Cards   []NodeCard    `json:"cards,omitempty"`
}

// DevicesSyncOutput is the receiver's list after the merge and the cards it
// holds, so the sender learns in the same round trip what it did not know.
type DevicesSyncOutput struct {
	DevicesListOutput
	Cards []NodeCard `json:"cards,omitempty"`
}

// DevicesAddInput adds back a device the user's iCloud or Tailscale account
// vouches for; it needs no code (docs/specs/devices.md 2.4). Device is its
// device key.
type DevicesAddInput struct {
	Device string `json:"device"`
}

// DevicesRemoveInput removes one device from the user's devices. Device is a
// device key or a name.
type DevicesRemoveInput struct {
	Device string `json:"device"`
}

// DevicesRenameInput renames one device of the user's devices.
type DevicesRenameInput struct {
	Device string `json:"device"`
	Name   string `json:"name"`
}

// DevicesChangeOutput is the entry a change wrote and the list after it.
type DevicesChangeOutput struct {
	Device DeviceEntry       `json:"device"`
	List   DevicesListOutput `json:"list"`
}

// Joining the user's devices with a link (docs/specs/devices.md 2.3).
const (
	DevicesLinkMethod       = "devices.link"
	DevicesLinkCancelMethod = "devices.link.cancel"
	DevicesJoinMethod       = "devices.join"
	// DevicesJoinPath is where a device that is not yet one of the user's
	// devices presents a link secret, over its link.
	DevicesJoinPath = "/api/devices/join"
	// JoinLinkVersion is the format of a kong://join link.
	JoinLinkVersion = 2
)

// JoinLink is what a kong://join?b=... link and its QR code carry: the card
// of the device that made it (its key and roads) and a one-time secret.
type JoinLink struct {
	Card   *NodeCard
	Secret string
	// Via is set on a link a device made for a computer it reached over
	// SSH (DeviceAddedSSH); the device that joins records it so.
	Via string
}

// joinLinkWire is the payload of a kong://join link: only what reaching
// the device and joining need, so the QR code stays easy to scan.
type joinLinkWire struct {
	Version  int                   `json:"v"`
	Key      string                `json:"k"`
	HostID   string                `json:"h,omitempty"`
	Label    string                `json:"n,omitempty"`
	Platform string                `json:"p,omitempty"`
	Relays   []string              `json:"r,omitempty"`
	Addrs    []string              `json:"a,omitempty"`
	Tailnet  *TailscaleChannelInfo `json:"t,omitempty"`
	Secret   string                `json:"s"`
	Via      string                `json:"via,omitempty"`
}

// AddedVia is how the device that made the link came into the user's
// devices, as the device that joins with it records it.
func (l JoinLink) AddedVia() string {
	if l.Via == DeviceAddedSSH {
		return DeviceAddedSSH
	}
	return DeviceAddedLink
}

// DevicesLink is an open invitation to join the user's devices: a one-time
// link, also shown as a QR code.
type DevicesLink struct {
	Link      string    `json:"link"`
	ExpiresAt time.Time `json:"expires_at"`
}

// DevicesJoinRequest is the body a joining device posts to DevicesJoinPath.
// Cards holds the joining device's own card and the cards of the computers
// in its list, so the device it joins reaches them; a phone sends its own
// card only.
type DevicesJoinRequest struct {
	Secret string     `json:"secret"`
	Name   string     `json:"name,omitempty"`
	Kind   string     `json:"kind,omitempty"`
	Cards  []NodeCard `json:"cards,omitempty"`
}

// DevicesJoinResult is the answer to a join: the list with the new device in
// it, and the cards of the user's devices the answering device knows, so the
// new one can reach them.
type DevicesJoinResult struct {
	List  DevicesListOutput `json:"list"`
	Cards []NodeCard        `json:"cards,omitempty"`
}

// DevicesJoinInput asks this device to join the user's devices of another
// one with a link that device made.
type DevicesJoinInput struct {
	Link string `json:"link"`
}

// IsPhoneDeviceKind reports whether a device kind is a phone or tablet: such
// a device reaches the computers, and nothing dials it.
func IsPhoneDeviceKind(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "ios", "ipados", "android":
		return true
	default:
		return false
	}
}

// ValidJoinSecret reports whether s is a link secret: 64 lower-case hex
// characters.
func ValidJoinSecret(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// joinLinkCard keeps the part of a card a link carries: identity and roads.
func joinLinkCard(c NodeCard) (NodeCard, bool) {
	nc := c.Normalized()
	if nc.DeviceKey() == "" {
		return NodeCard{}, false
	}
	return NodeCard{Version: nc.Version, HostID: nc.HostID, Label: nc.Label, Platform: nc.Platform, Channels: nc.Channels}, true
}

// EncodeJoinLink writes a join link as kong://join?b=<base64url JSON>.
func EncodeJoinLink(l JoinLink) (string, error) {
	if l.Card == nil || !ValidJoinSecret(l.Secret) {
		return "", ErrInvalidJoinLink
	}
	card, ok := joinLinkCard(*l.Card)
	if !ok {
		return "", ErrInvalidJoinLink
	}
	w := joinLinkWire{
		Version: JoinLinkVersion, Key: card.DeviceKey(), HostID: card.HostID, Label: card.Label, Platform: card.Platform,
		Relays: card.Channels.P2P.RelayURLs, Addrs: card.Channels.P2P.DirectAddrs, Secret: l.Secret, Via: l.Via,
	}
	if t := card.Channels.Tailscale; t.DNSName != "" || len(t.Addrs) > 0 {
		w.Tailnet = &t
	}
	raw, err := json.Marshal(w)
	if err != nil {
		return "", err
	}
	return "kong://join?b=" + base64.RawURLEncoding.EncodeToString(raw), nil
}

// ErrInvalidJoinLink is returned for text that is not a join link.
var ErrInvalidJoinLink = errors.New("that is not a Kong link to add a device")

// ParseJoinLink reads a kong://join link, or the bare payload after b=.
func ParseJoinLink(raw string) (JoinLink, error) {
	s := strings.TrimSpace(raw)
	payload := s
	if strings.HasPrefix(strings.ToLower(s), "kong://") {
		u, err := url.Parse(s)
		if err != nil || !strings.EqualFold(u.Host, "join") {
			return JoinLink{}, ErrInvalidJoinLink
		}
		payload = strings.TrimSpace(u.Query().Get("b"))
	}
	if payload == "" {
		return JoinLink{}, ErrInvalidJoinLink
	}
	data, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(payload, "="))
	if err != nil {
		return JoinLink{}, ErrInvalidJoinLink
	}
	var w joinLinkWire
	if err := json.Unmarshal(data, &w); err != nil || w.Version != JoinLinkVersion || !ValidJoinSecret(w.Secret) {
		return JoinLink{}, ErrInvalidJoinLink
	}
	in := NodeCard{Version: NodeCardVersion, HostID: w.HostID, Label: w.Label, Platform: w.Platform}
	in.Channels.P2P = P2PChannelInfo{EndpointID: w.Key, RelayURLs: w.Relays, DirectAddrs: w.Addrs}
	if w.Tailnet != nil {
		in.Channels.Tailscale = *w.Tailnet
	}
	card, ok := joinLinkCard(in)
	if !ok {
		return JoinLink{}, ErrInvalidJoinLink
	}
	return JoinLink{Card: &card, Secret: w.Secret, Via: w.Via}, nil
}

// DevicesJoinedEvent tells the app that a device joined by asking this
// device or with its link; its payload is the new device's DeviceEntry.
const DevicesJoinedEvent = "devices_joined"

// Resolve returns the device to join and the request to send it.
func (in DevicesJoinInput) Resolve() (NodeCard, DevicesJoinRequest, error) {
	l, err := ParseJoinLink(in.Link)
	if err != nil {
		return NodeCard{}, DevicesJoinRequest{}, err
	}
	return *l.Card, DevicesJoinRequest{Secret: l.Secret}, nil
}

// IsGenericDeviceName reports whether name is a placeholder rather than a
// device's own name: empty, the app's name, or the name of one of Kong's
// command-line clients.
func IsGenericDeviceName(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "kong", "kong.app", "kong desktop", "kong mobile", "localhost",
		"kong-cli", "kong-update", "kong-stop", "kong-activation", "kongd-remote-driver":
		return true
	default:
		return false
	}
}

// DeviceKeyFromSecretHex returns the device key of an Iroh secret key: the
// Ed25519 public key of its seed, lower-case hex. It is "" for a malformed
// secret.
func DeviceKeyFromSecretHex(secretHex string) string {
	seed, err := hex.DecodeString(strings.TrimSpace(secretHex))
	if err != nil || len(seed) != ed25519.SeedSize {
		return ""
	}
	return hex.EncodeToString(ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey))
}
