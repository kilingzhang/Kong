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
	"math/big"
	"net/http"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// Joining with a code (docs/specs/devices.md 2.3). One of the user's devices
// shows a 6-digit code and a link; the new device presents either over its
// link. Showing the code is the consent of one side, entering it the consent
// of the other. A device holds at most one open code.

const (
	joinCodeTTL       = 10 * time.Minute
	joinCodeMaxMisses = 5
	// joinBodyMax bounds a join request: a card and a few short fields.
	joinBodyMax = 64 << 10
)

var (
	errJoinNoCode    = errors.New("no open code")
	errJoinWrongCode = errors.New("wrong code")
)

// joinCode is the open code: hashes of the 6 digits and of the link secret.
type joinCode struct {
	pinHash    [32]byte
	secretHash [32]byte
	expires    time.Time
	misses     int
}

// randomJoinPIN returns 6 random digits.
func randomJoinPIN() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

// openCode replaces the open code with a new one.
func (m *devicesModule) openCode() (pin, secret string, expires time.Time, err error) {
	pin, err = randomJoinPIN()
	if err != nil {
		return "", "", time.Time{}, err
	}
	raw := make([]byte, 32)
	if _, err = rand.Read(raw); err != nil {
		return "", "", time.Time{}, err
	}
	secret = hex.EncodeToString(raw)
	expires = m.now().Add(joinCodeTTL)
	m.codeMu.Lock()
	m.code = &joinCode{
		pinHash:    sha256.Sum256([]byte(pin)),
		secretHash: sha256.Sum256([]byte(secret)),
		expires:    expires,
	}
	m.codeMu.Unlock()
	return pin, secret, expires, nil
}

func (m *devicesModule) cancelCode() {
	m.codeMu.Lock()
	m.code = nil
	m.codeMu.Unlock()
}

// redeem checks a 6-digit code or a link secret against the open code. A
// match closes the code; five misses close it too.
func (m *devicesModule) redeem(pin, secret string) error {
	m.codeMu.Lock()
	defer m.codeMu.Unlock()
	c := m.code
	if c == nil || !m.now().Before(c.expires) {
		m.code = nil
		return errJoinNoCode
	}
	var ok bool
	if secret != "" {
		h := sha256.Sum256([]byte(secret))
		ok = subtle.ConstantTimeCompare(h[:], c.secretHash[:]) == 1
	} else {
		h := sha256.Sum256([]byte(pin))
		ok = subtle.ConstantTimeCompare(h[:], c.pinHash[:]) == 1
	}
	if !ok {
		c.misses++
		if c.misses >= joinCodeMaxMisses {
			m.code = nil
		}
		return errJoinWrongCode
	}
	m.code = nil
	return nil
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

// handleDevicesJoin answers a device that presents a code or link secret
// over its link. p is the link's principal: its device key is the key the
// link verified, so a device can only ever join as itself.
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
	req.Code = strings.TrimSpace(req.Code)
	req.Secret = strings.TrimSpace(req.Secret)
	switch {
	case req.Secret != "":
		if !kongproto.ValidJoinSecret(req.Secret) {
			writeJSON(w, http.StatusBadRequest, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, http.StatusBadRequest, kongproto.ErrInvalidJoinLink.Error()))
			return
		}
	case kongproto.ValidJoinCode(req.Code):
		if !joinCodeRoadAllowed(p) {
			writeJSON(w, http.StatusForbidden, joinRefusal(http.StatusForbidden,
				"The 6-digit code works only on the same network. Scan the QR code or use the link instead."))
			return
		}
	default:
		writeJSON(w, http.StatusBadRequest, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, http.StatusBadRequest, "enter the 6-digit code shown on the other device"))
		return
	}
	list := s.devicesList()
	s.mu.Lock()
	selfName := s.currentHostLabelLocked()
	s.mu.Unlock()
	if err := list.redeem(req.Code, req.Secret); err != nil {
		msg := "That code isn't right."
		if errors.Is(err, errJoinNoCode) {
			msg = fmt.Sprintf("%s has no open code. Choose Add device there for a new one.", selfName)
		}
		writeJSON(w, http.StatusForbidden, joinRefusal(http.StatusForbidden, msg))
		return
	}
	kind := strings.TrimSpace(req.Kind)
	if kind == "" && req.Card != nil {
		kind = req.Card.Normalized().Platform
	}
	entry := list.add(key, req.Name, kind, kongproto.DeviceAddedCode)
	if req.Card != nil && req.Card.Normalized().DeviceKey() == key {
		s.saveDeviceCards([]kongproto.NodeCard{*req.Card})
	}
	if s.logger != nil {
		s.logger.Printf("devices: %s joined with a code", shortDeviceKey(key))
	}
	s.mu.Lock()
	s.broadcastAllLocked(kongproto.DevicesJoinedEvent, entry)
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, kongproto.DevicesJoinResult{List: list.snapshot(), Cards: s.deviceCards()})
}

// joinDevices makes this device join the user's devices of another device,
// over this server's own link, and keeps what the answer brought.
func (s *Server) joinDevices(ctx context.Context, in kongproto.DevicesJoinInput) (kongproto.DevicesListOutput, error) {
	target, req, err := in.Resolve()
	if err != nil {
		return kongproto.DevicesListOutput{}, err
	}
	list := s.devicesList()
	if target.DeviceKey() == list.snapshot().Self {
		return kongproto.DevicesListOutput{}, errors.New("this is this device's own code; enter it on the other device")
	}
	s.mu.Lock()
	self := s.currentNodeCardLocked()
	req.Name = s.currentHostLabelLocked()
	s.mu.Unlock()
	req.Kind = selfDeviceKind()
	if self.DeviceKey() != "" {
		req.Card = &self
	}
	res, err := kongrpc.JoinDevices(ctx, target, req, s.joinLink)
	if err != nil {
		return kongproto.DevicesListOutput{}, err
	}
	list.merge(res.List.Devices)
	s.saveDeviceCards(append([]kongproto.NodeCard{target}, res.Cards...))
	return list.snapshot(), nil
}

func (s *Server) registerDevicesJoinMethods() {
	s.RegisterMethod(kongproto.DevicesCodeMethod, func(_ context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
		if apiErr := yourDeviceRequired(p); apiErr != nil {
			return nil, apiErr
		}
		s.mu.Lock()
		card := s.currentNodeCardLocked()
		s.mu.Unlock()
		if card.DeviceKey() == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 503, "This device isn't connected yet. Try again in a moment.")
		}
		pin, secret, expires, err := s.devicesList().openCode()
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
		}
		link, err := kongproto.EncodeJoinLink(kongproto.JoinLink{Card: &card, Secret: secret})
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
		}
		return kongproto.DevicesCode{Code: pin, Link: link, ExpiresAt: expires}, nil
	})
	s.RegisterMethod(kongproto.DevicesCodeCancelMethod, func(_ context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
		if apiErr := yourDeviceRequired(p); apiErr != nil {
			return nil, apiErr
		}
		s.devicesList().cancelCode()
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
