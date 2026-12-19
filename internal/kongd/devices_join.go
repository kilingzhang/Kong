//go:build !ios && !android

package kongd

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// Joining with a link (docs/specs/devices.md 2.3). One of the user's devices
// makes a one-time link, also shown as a QR code; the new device presents its
// secret over its link. Making the link is the consent of one side, opening
// it the consent of the other. A device holds at most one open link.

const (
	joinLinkTTL = 10 * time.Minute
	// joinBodyMax bounds a join or ask request: a few cards and short
	// fields.
	joinBodyMax = 256 << 10
)

var errJoinNoLink = errors.New("no open link")

// openJoinLink is an open link: the hash of its secret. A link made for a
// computer reached over SSH names that computer's device key and works for
// it alone.
type openJoinLink struct {
	secretHash [32]byte
	expires    time.Time
	device     string
}

func newJoinSecret() (string, [32]byte, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", [32]byte{}, err
	}
	secret := hex.EncodeToString(raw)
	return secret, sha256.Sum256([]byte(secret)), nil
}

// openLink replaces the open link with a new one.
func (m *devicesModule) openLink() (secret string, expires time.Time, err error) {
	secret, hash, err := newJoinSecret()
	if err != nil {
		return "", time.Time{}, err
	}
	expires = m.now().Add(joinLinkTTL)
	m.linkMu.Lock()
	m.link = &openJoinLink{secretHash: hash, expires: expires}
	m.linkMu.Unlock()
	return secret, expires, nil
}

func (m *devicesModule) cancelLink() {
	m.linkMu.Lock()
	m.link = nil
	m.linkMu.Unlock()
}

// sshJoinTTL is how long a link made for a computer reached over SSH stays
// open: the join that uses it follows at once.
const sshJoinTTL = 2 * time.Minute

// openSSHLink opens a link for the computer with device key, beside the
// open link the user may be showing.
func (m *devicesModule) openSSHLink(device string) (string, error) {
	secret, hash, err := newJoinSecret()
	if err != nil {
		return "", err
	}
	now := m.now()
	m.linkMu.Lock()
	defer m.linkMu.Unlock()
	kept := m.sshLinks[:0]
	for _, l := range m.sshLinks {
		if now.Before(l.expires) && l.device != device {
			kept = append(kept, l)
		}
	}
	m.sshLinks = append(kept, &openJoinLink{secretHash: hash, expires: now.Add(sshJoinTTL), device: device})
	return secret, nil
}

// redeem checks a link secret presented by the device with key against the
// open links; a match closes that link. via is how the device came in.
func (m *devicesModule) redeem(secret, key string) (via string, err error) {
	h := sha256.Sum256([]byte(secret))
	now := m.now()
	m.linkMu.Lock()
	defer m.linkMu.Unlock()
	if l := m.link; l != nil {
		switch {
		case !now.Before(l.expires):
			m.link = nil
		case subtle.ConstantTimeCompare(h[:], l.secretHash[:]) == 1:
			m.link = nil
			return kongproto.DeviceAddedLink, nil
		}
	}
	for i, l := range m.sshLinks {
		if l.device == key && now.Before(l.expires) && subtle.ConstantTimeCompare(h[:], l.secretHash[:]) == 1 {
			m.sshLinks = append(m.sshLinks[:i], m.sshLinks[i+1:]...)
			return kongproto.DeviceAddedSSH, nil
		}
	}
	return "", errJoinNoLink
}

// add adds a device the user just added on purpose: its change is stamped
// now, so it also brings back a device that was removed.
func (m *devicesModule) add(key, name, kind, via string) kongproto.DeviceEntry {
	key = strings.ToLower(strings.TrimSpace(key))
	m.mu.Lock()
	m.ensureLoadedLocked()
	prev := m.entries[key]
	e := kongproto.DeviceEntry{
		Key: key, Name: prev.Name, Kind: prev.Kind, InfoAtMs: prev.InfoAtMs,
		AddedVia: via, StateAtMs: m.stampMs(prev.StateAtMs), ChangedBy: m.self,
	}
	if name = kongproto.TruncateDeviceName(name); name != "" && name != prev.Name {
		e.Name = name
		e.InfoAtMs = m.stampMs(prev.InfoAtMs)
	}
	if kind = strings.TrimSpace(kind); kind != "" && kind != prev.Kind {
		e.Kind = kind
		e.InfoAtMs = m.stampMs(e.InfoAtMs)
	}
	e = e.Normalized()
	m.mu.Unlock()
	changed := m.merge([]kongproto.DeviceEntry{e})
	if len(changed) == 0 {
		return e
	}
	return changed[0]
}

// joinedDeviceRecord is the host record this device dials a device of the
// user's devices by. Phones dial the computers; nothing dials a phone.
func joinedDeviceRecord(card kongproto.NodeCard, source string) (kongproto.HostRecord, bool) {
	card = card.Normalized()
	key := card.DeviceKey()
	if key == "" || card.HostID == "" || kongproto.IsPhoneDeviceKind(card.Platform) {
		return kongproto.HostRecord{}, false
	}
	return kongproto.HostRecord{
		Card:            &card,
		HostID:          card.HostID,
		Label:           card.Label,
		Endpoints:       []string{kongproto.FormatIrohP2PEndpoint(key)},
		IrohRelayURLs:   append([]string(nil), card.Channels.P2P.RelayURLs...),
		IrohDirectAddrs: append([]string(nil), card.Channels.P2P.DirectAddrs...),
		Source:          source,
	}, true
}

// saveDeviceCards keeps a host record for every computer a join introduced,
// so the peer hub reaches it.
func (s *Server) saveDeviceCards(cards []kongproto.NodeCard) {
	if s.transports.hosts == nil {
		return
	}
	self := s.devicesList().snapshot().Self
	var last kongproto.HostsListOutput
	changed := false
	for _, card := range cards {
		rec, ok := joinedDeviceRecord(card, "user")
		if !ok || strings.EqualFold(rec.HostID, s.hostID) || card.DeviceKey() == self {
			continue
		}
		if _, out, ch, err := s.transports.hosts.put(rec); err == nil && ch {
			last, changed = out, true
		}
	}
	if changed {
		s.broadcastHostsChanged(last)
	}
}

// keepListedCards keeps a host record for every computer in the list that
// this device has none for, from the cards another of the user's devices
// sent with its list, so a device that joined elsewhere is reachable here
// too (docs/specs/devices.md 2.2). A record this device already holds is
// left alone: it dials that device itself, so its copy is as fresh as any.
func (s *Server) keepListedCards(cards []kongproto.NodeCard) {
	if len(cards) == 0 || s.transports.hosts == nil {
		return
	}
	held := make(map[string]bool)
	if hosts, err := s.transports.hosts.list(); err == nil {
		for _, rec := range hosts.Hosts {
			if key := kongproto.NodeCardFromHostRecord(rec).DeviceKey(); key != "" {
				held[key] = true
			}
		}
	}
	list := s.devicesList()
	var keep []kongproto.NodeCard
	for _, card := range cards {
		key := card.Normalized().DeviceKey()
		if key == "" || held[key] {
			continue
		}
		if _, member := list.member(key); !member {
			continue
		}
		held[key] = true
		keep = append(keep, card)
	}
	s.saveDeviceCards(keep)
}

// deviceCards returns this device's card and the cards of the user's devices
// it has host records for.
func (s *Server) deviceCards() []kongproto.NodeCard {
	list := s.devicesList()
	s.mu.Lock()
	self := s.currentNodeCardLocked()
	s.mu.Unlock()
	var out []kongproto.NodeCard
	if self.DeviceKey() != "" {
		out = append(out, self)
	}
	if s.transports.hosts == nil {
		return out
	}
	hosts, err := s.transports.hosts.list()
	if err != nil {
		return out
	}
	for _, rec := range hosts.Hosts {
		card := kongproto.NodeCardFromHostRecord(rec)
		if _, ok := list.member(card.DeviceKey()); ok {
			out = append(out, card)
		}
	}
	return out
}

func joinRefusal(status int, msg string) *kongproto.APIError {
	return kongproto.NewAPIError(kongproto.ErrCodeRefused, status, msg)
}

// handleDevicesJoin answers a device that presents a link secret over its
// link. p is the link's principal: its device key is the key the link
// verified, so a device can only ever join as itself.
func (s *Server) handleDevicesJoin(w http.ResponseWriter, r *http.Request, p kongproto.Principal) {
	w.Header().Set("Cache-Control", "no-store")
	key := strings.ToLower(strings.TrimSpace(p.DeviceKey))
	if p.Transport != "link" || !kongproto.IsIrohEndpointID(key) {
		writeJSON(w, http.StatusForbidden, joinRefusal(http.StatusForbidden, "Join over a Kong link."))
		return
	}
	var req kongproto.DevicesJoinRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, joinBodyMax)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, http.StatusBadRequest, "invalid join request"))
		return
	}
	req.Secret = strings.TrimSpace(req.Secret)
	if !kongproto.ValidJoinSecret(req.Secret) {
		writeJSON(w, http.StatusBadRequest, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, http.StatusBadRequest, kongproto.ErrInvalidJoinLink.Error()))
		return
	}
	list := s.devicesList()
	s.mu.Lock()
	selfName := s.currentHostLabelLocked()
	s.mu.Unlock()
	via, err := list.redeem(req.Secret, key)
	if err != nil {
		writeJSON(w, http.StatusForbidden, joinRefusal(http.StatusForbidden,
			fmt.Sprintf("This link was used or ran out. Choose Add Device on %s for a new one.", selfName)))
		return
	}
	entry := s.addJoinedDevice(key, req.Name, req.Kind, req.Cards, via)
	if s.logger != nil {
		s.logger.Printf("devices: %s (%s) joined (%s)", entry.Name, shortDeviceKey(key), via)
	}
	writeJSON(w, http.StatusOK, kongproto.DevicesJoinResult{List: list.snapshot(), Cards: s.deviceCards()})
}

// addJoinedDevice adds a device that joined by a person's consent, keeps
// the cards it brought, and tells the app.
func (s *Server) addJoinedDevice(key, name, kind string, cards []kongproto.NodeCard, via string) kongproto.DeviceEntry {
	kind = strings.TrimSpace(kind)
	for _, c := range cards {
		if c.Normalized().DeviceKey() == key && kind == "" {
			kind = c.Normalized().Platform
		}
	}
	entry := s.devicesList().add(key, name, kind, via)
	s.saveDeviceCards(cards)
	// Adding it sent the list on before its card was kept here; send it
	// again with the card, so the user's other devices reach it at once.
	s.transports.peerHub.broadcastDevices(s.devicesList().snapshot().Devices)
	s.mu.Lock()
	s.broadcastAllLocked(kongproto.DevicesJoinedEvent, entry)
	s.mu.Unlock()
	return entry
}

// joinDevices makes this device join the user's devices of another device
// with a link, over this server's own link, and keeps what the answer
// brought.
func (s *Server) joinDevices(ctx context.Context, in kongproto.DevicesJoinInput) (kongproto.DevicesListOutput, error) {
	l, err := kongproto.ParseJoinLink(in.Link)
	if err != nil {
		return kongproto.DevicesListOutput{}, err
	}
	target, req := l.Card.Normalized(), kongproto.DevicesJoinRequest{Secret: l.Secret}
	list := s.devicesList()
	if target.DeviceKey() == list.snapshot().Self {
		return kongproto.DevicesListOutput{}, errors.New("this link is this device's own; open it on the other device")
	}
	s.mu.Lock()
	req.Name = s.currentHostLabelLocked()
	s.mu.Unlock()
	req.Kind = selfDeviceKind()
	req.Cards = s.deviceCards()
	res, err := kongrpc.JoinDevices(ctx, target, req, s.joinLink)
	if err != nil {
		return kongproto.DevicesListOutput{}, err
	}
	s.noteJoinedDevice(target, res.List, l.AddedVia())
	list.merge(res.List.Devices)
	s.saveDeviceCards(append([]kongproto.NodeCard{target}, res.Cards...))
	return list.snapshot(), nil
}

// noteJoinedDevice records the device this one joined, as the person here
// chose it, when nothing tells yet how it came in: its list holds only its
// own entry, which carries no change time. A device another one added
// already keeps that entry, and so does one already in this list.
func (s *Server) noteJoinedDevice(card kongproto.NodeCard, theirs kongproto.DevicesListOutput, via string) {
	key := card.Normalized().DeviceKey()
	list := s.devicesList()
	if key == "" || key == list.snapshot().Self || list.listed(key) {
		return
	}
	name, kind := card.Label, card.Platform
	for _, e := range theirs.Devices {
		if e.Key != key {
			continue
		}
		if e.StateAtMs > 0 {
			return
		}
		name, kind = e.Name, e.Kind
	}
	list.add(key, name, kind, via)
}

// sshJoinTimeout bounds the join of a computer reached over SSH: it dials
// this device back over its own link.
const sshJoinTimeout = 45 * time.Second

// joinOverSSH has a computer reached over SSH for the first time join the
// user's devices; the SSH login is the consent (docs/specs/devices.md 2.3).
// This device makes a link for that computer's key alone and asks it, as
// its local user over the SSH session, to join with it, so the cards travel
// both ways as with any link. A computer that cannot dial this device back
// is added here all the same and learns the list from the sync that
// follows. A device that was ever in the list, removed included, is left
// alone: removing a computer is not undone by its SSH settings.
func (s *Server) joinOverSSH(ctx context.Context, cli *kongrpc.Client, card kongproto.NodeCard, label string) {
	card = card.Normalized()
	key := card.DeviceKey()
	list := s.devicesList()
	if cli == nil || key == "" || key == list.snapshot().Self || list.known(key) {
		return
	}
	s.mu.Lock()
	self := s.currentNodeCardLocked()
	s.mu.Unlock()
	err := errors.New("this device has no card yet")
	if self.DeviceKey() != "" {
		var secret, link string
		if secret, err = list.openSSHLink(key); err == nil {
			if link, err = kongproto.EncodeJoinLink(kongproto.JoinLink{Card: &self, Secret: secret, Via: kongproto.DeviceAddedSSH}); err == nil {
				callCtx, cancel := context.WithTimeout(ctx, sshJoinTimeout)
				err = cli.Call(callCtx, kongproto.DevicesJoinMethod, kongproto.DevicesJoinInput{Link: link}, nil)
				cancel()
			}
		}
	}
	if list.known(key) {
		return
	}
	if s.logger != nil {
		s.logger.Printf("devices: %s (%s) did not join over SSH, adding it here: %v", label, shortDeviceKey(key), err)
	}
	if label == "" {
		label = card.Label
	}
	s.addJoinedDevice(key, label, card.Platform, []kongproto.NodeCard{card}, kongproto.DeviceAddedSSH)
}

func (s *Server) registerDevicesJoinMethods() {
	s.RegisterMethod(kongproto.DevicesLinkMethod, func(_ context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
		if apiErr := yourDeviceRequired(p); apiErr != nil {
			return nil, apiErr
		}
		s.mu.Lock()
		card := s.currentNodeCardLocked()
		s.mu.Unlock()
		if card.DeviceKey() == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 503, "This device isn't connected yet. Try again in a moment.")
		}
		secret, expires, err := s.devicesList().openLink()
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
		}
		link, err := kongproto.EncodeJoinLink(kongproto.JoinLink{Card: &card, Secret: secret})
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
		}
		return kongproto.DevicesLink{Link: link, ExpiresAt: expires}, nil
	})
	s.RegisterMethod(kongproto.DevicesLinkCancelMethod, func(_ context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
		if apiErr := yourDeviceRequired(p); apiErr != nil {
			return nil, apiErr
		}
		s.devicesList().cancelLink()
		return map[string]bool{"ok": true}, nil
	})
	s.RegisterMethod(kongproto.DevicesJoinMethod, func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !isPrincipalLocal(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeLocalActionRequired, 403, "Join from the device that joins.")
		}
		var in kongproto.DevicesJoinInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid devices.join input: "+err.Error())
		}
		out, err := s.joinDevices(ctx, in)
		if err != nil {
			if apiErr, ok := kongproto.AsAPIError(err); ok {
				return nil, apiErr
			}
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		return out, nil
	})
}
