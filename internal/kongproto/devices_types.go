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
	DeviceAddedCode      = "code"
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

// DevicesSyncInput carries a device's copy of the list to another device.
// The reply is the receiver's list after the merge.
type DevicesSyncInput struct {
	Devices []DeviceEntry `json:"devices"`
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

// Joining the user's devices (docs/specs/devices.md 2.3).
const (
	DevicesCodeMethod       = "devices.code"
	DevicesCodeCancelMethod = "devices.code.cancel"
	DevicesJoinMethod       = "devices.join"
	// DevicesJoinPath is where a device that is not yet one of the user's
	// devices presents a code or a link secret, over its link.
	DevicesJoinPath = "/api/devices/join"
	// JoinLinkVersion is the format of a kong://join link.
	JoinLinkVersion = 1
)

// JoinLink is what a kong://join?b=... link and its QR code carry: the card
// of the device that made it (its key and roads) and a one-time secret.
type JoinLink struct {
	Version int       `json:"v"`
	Card    *NodeCard `json:"card"`
	Secret  string    `json:"sec"`
}

// DevicesCode is an open invitation to join the user's devices: a 6-digit
// code for nearby devices and a link for any other.
type DevicesCode struct {
	Code      string    `json:"code"`
	Link      string    `json:"link"`
	ExpiresAt time.Time `json:"expires_at"`
}

// DevicesJoinRequest is the body a joining device posts to DevicesJoinPath.
// Exactly one of Code and Secret is set. Card names the joining device's
// roads so the user's devices can reach it; a phone sends its key only.
type DevicesJoinRequest struct {
	Code   string    `json:"code,omitempty"`
	Secret string    `json:"secret,omitempty"`
	Name   string    `json:"name,omitempty"`
	Kind   string    `json:"kind,omitempty"`
	Card   *NodeCard `json:"card,omitempty"`
}

// DevicesJoinResult is the answer to a join: the list with the new device in
// it, and the cards of the user's devices the answering device knows, so the
// new one can reach them.
type DevicesJoinResult struct {
	List  DevicesListOutput `json:"list"`
	Cards []NodeCard        `json:"cards,omitempty"`
}

// DevicesJoinInput asks this device to join the user's devices of another
// one: with a link, or with the card of a nearby device and its code.
type DevicesJoinInput struct {
	Link string    `json:"link,omitempty"`
	Card *NodeCard `json:"card,omitempty"`
	Code string    `json:"code,omitempty"`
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

// ValidJoinCode reports whether s is a 6-digit code.
func ValidJoinCode(s string) bool {
	if len(s) != 6 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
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
	l.Version = JoinLinkVersion
	l.Card = &card
	raw, err := json.Marshal(l)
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
	var l JoinLink
	if err := json.Unmarshal(data, &l); err != nil || l.Version != JoinLinkVersion || l.Card == nil || !ValidJoinSecret(l.Secret) {
		return JoinLink{}, ErrInvalidJoinLink
	}
	card, ok := joinLinkCard(*l.Card)
	if !ok {
		return JoinLink{}, ErrInvalidJoinLink
	}
	l.Card = &card
	return l, nil
}

// DevicesJoinedEvent tells the app that a device joined with this device's
// code; its payload is the new device's DeviceEntry.
const DevicesJoinedEvent = "devices_joined"

// Resolve returns the device to ask and the request to send it: from a link,
// or from a nearby device's card and its 6-digit code.
func (in DevicesJoinInput) Resolve() (NodeCard, DevicesJoinRequest, error) {
	if link := strings.TrimSpace(in.Link); link != "" {
		l, err := ParseJoinLink(link)
		if err != nil {
			return NodeCard{}, DevicesJoinRequest{}, err
		}
		return *l.Card, DevicesJoinRequest{Secret: l.Secret}, nil
	}
	code := strings.TrimSpace(in.Code)
	if in.Card == nil || in.Card.Normalized().DeviceKey() == "" {
		return NodeCard{}, DevicesJoinRequest{}, errors.New("choose the device to join")
	}
	if !ValidJoinCode(code) {
		return NodeCard{}, DevicesJoinRequest{}, errors.New("enter the 6-digit code shown on the other device")
	}
	return in.Card.Normalized(), DevicesJoinRequest{Code: code}, nil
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
