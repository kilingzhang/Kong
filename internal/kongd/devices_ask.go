//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// Asking a nearby device and confirming one number (docs/specs/devices.md
// 2.3). The asking device commits to a nonce, the asked device answers with
// its own, then the asking device reveals its nonce: both derive the number
// from both device keys and both nonces, so neither side could pick it. The
// asked device shows the question to its person, and nothing is added until
// they click Add or Join.

const (
	// askRevealWindow is how long an ask may wait between its first step
	// and its reveal; the question shows only after the reveal.
	askRevealWindow = 20 * time.Second
	askCooldown     = 30 * time.Second
	askRateWindow   = time.Minute
	askRateMax      = 6
	// askWaitWindow bounds one wait step; the asking device waits again.
	askWaitWindow = 25 * time.Second
	// askDoneKeep is how long a closed question still answers a wait.
	askDoneKeep = 3 * time.Minute
	// askOutgoingKeep is how long a finished ask this device sent stays in
	// the list, so the app shows how it ended.
	askOutgoingKeep = 5 * time.Minute
	// askCardsMax bounds the cards an ask brings.
	askCardsMax = 64
)

// askBook holds the open question on this device, the questions closed a
// moment ago, the limits on askers, and the asks this device sent.
type askBook struct {
	mu       sync.Mutex
	open     *incomingAsk
	closed   []*incomingAsk
	cooldown map[string]time.Time
	recent   []time.Time
	out      []*outgoingAsk
}

// incomingAsk is a question another device asked this one.
type incomingAsk struct {
	id, key, name, kind string
	cards               []kongproto.NodeCard
	commit, nonce       string
	// number is set once the asking device revealed its nonce; only then
	// does the person see the question.
	number   string
	expires  time.Time
	closedAt time.Time
	reply    kongproto.DevicesAskReply
	done     chan struct{}
	timer    *time.Timer
}

func (a *incomingAsk) isOpen() bool { return a.reply.State == "" }

// outgoingAsk is an ask this device sent.
type outgoingAsk struct {
	info         kongproto.DevicesAskOutgoing
	cancel       context.CancelFunc
	userCanceled bool
	numbered     chan struct{}
	done         chan struct{}
	finishedAt   time.Time
}

// pruneLocked drops what has run out.
func (b *askBook) pruneLocked(now time.Time) {
	kept := b.recent[:0]
	for _, t := range b.recent {
		if now.Sub(t) < askRateWindow {
			kept = append(kept, t)
		}
	}
	b.recent = kept
	for k, until := range b.cooldown {
		if !now.Before(until) {
			delete(b.cooldown, k)
		}
	}
	closed := b.closed[:0]
	for _, a := range b.closed {
		if now.Sub(a.closedAt) < askDoneKeep {
			closed = append(closed, a)
		}
	}
	b.closed = closed
	out := b.out[:0]
	for _, o := range b.out {
		if o.finishedAt.IsZero() || now.Sub(o.finishedAt) < askOutgoingKeep {
			out = append(out, o)
		}
	}
	b.out = out
	if a := b.open; a != nil && !now.Before(a.expires) {
		state := kongproto.AskExpired
		if a.number == "" {
			// Never revealed: nobody saw it.
			state = kongproto.AskCanceled
		}
		b.closeLocked(a, kongproto.DevicesAskReply{ID: a.id, State: state}, now)
	}
}

// closeLocked gives the open question its final reply. A question turned
// away or left to run out keeps its asker waiting before it asks again.
func (b *askBook) closeLocked(a *incomingAsk, reply kongproto.DevicesAskReply, now time.Time) {
	if !a.isOpen() {
		return
	}
	a.reply = reply
	a.closedAt = now
	if a.timer != nil {
		a.timer.Stop()
	}
	close(a.done)
	if b.open == a {
		b.open = nil
	}
	b.closed = append(b.closed, a)
	if reply.State == kongproto.AskDeclined || reply.State == kongproto.AskExpired {
		if b.cooldown == nil {
			b.cooldown = map[string]time.Time{}
		}
		b.cooldown[a.key] = now.Add(askCooldown)
	}
}

// findLocked returns the question with id that key asked, open or closed.
func (b *askBook) findLocked(id, key string) *incomingAsk {
	if a := b.open; a != nil && a.id == id && a.key == key {
		return a
	}
	for _, a := range b.closed {
		if a.id == id && a.key == key {
			return a
		}
	}
	return nil
}

func askRefusal(code string, status int, msg string) *kongproto.APIError {
	return kongproto.NewAPIError(code, status, msg)
}

// handleDevicesAsk answers one step of an ask from a device that is not yet
// one of the user's devices. p is the link's principal: the key the link
// verified is the device that asks.
func (s *Server) handleDevicesAsk(w http.ResponseWriter, r *http.Request, p kongproto.Principal) {
	w.Header().Set("Cache-Control", "no-store")
	key := strings.ToLower(strings.TrimSpace(p.DeviceKey))
	if p.Transport != "link" || !kongproto.IsIrohEndpointID(key) {
		writeJSON(w, http.StatusForbidden, joinRefusal(http.StatusForbidden, "Ask over a Kong link."))
		return
	}
	var req kongproto.DevicesAskRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, joinBodyMax)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, http.StatusBadRequest, "invalid ask"))
		return
	}
	var reply kongproto.DevicesAskReply
	var apiErr *kongproto.APIError
	switch req.Step {
	case kongproto.AskStepAsk:
		reply, apiErr = s.askArrived(p, key, req)
	case kongproto.AskStepReveal:
		reply, apiErr = s.askRevealed(key, req)
	case kongproto.AskStepWait:
		reply = s.askWait(r.Context(), key, req.ID)
	case kongproto.AskStepCancel:
		reply = s.askCanceledByAsker(key, req.ID)
	default:
		apiErr = kongproto.NewAPIError(kongproto.ErrCodeBadRequest, http.StatusBadRequest, "invalid ask step")
	}
	if apiErr != nil {
		writeJSON(w, apiErr.Status, apiErr)
		return
	}
	writeJSON(w, http.StatusOK, reply)
}

// askArrived opens a question for a device on the same network.
func (s *Server) askArrived(p kongproto.Principal, key string, req kongproto.DevicesAskRequest) (kongproto.DevicesAskReply, *kongproto.APIError) {
	s.mu.Lock()
	selfName := s.currentHostLabelLocked()
	s.mu.Unlock()
	if !askRoadAllowed(p) {
		return kongproto.DevicesAskReply{}, askRefusal(kongproto.ErrCodeNotNearby, http.StatusForbidden,
			fmt.Sprintf("%s can only be asked from the same network. Use a link from Add Device instead.", selfName))
	}
	list := s.devicesList()
	if _, member := list.member(key); member {
		return kongproto.DevicesAskReply{Name: selfName, State: kongproto.AskAdded, List: list.snapshot(), Cards: s.deviceCards()}, nil
	}
	if !kongproto.ValidAskNonce(req.Commit) {
		return kongproto.DevicesAskReply{}, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, http.StatusBadRequest, "invalid ask")
	}
	nonce, err := kongproto.NewAskNonce()
	if err != nil {
		return kongproto.DevicesAskReply{}, kongproto.NewAPIError(kongproto.ErrCodeInternal, http.StatusInternalServerError, err.Error())
	}
	cards := req.Cards
	if len(cards) > askCardsMax {
		cards = cards[:askCardsMax]
	}
	name := kongproto.TruncateDeviceName(req.Name)
	if kongproto.IsGenericDeviceName(name) {
		name = ""
		for _, c := range cards {
			if c = c.Normalized(); c.DeviceKey() == key && !kongproto.IsGenericDeviceName(c.Label) {
				name = kongproto.TruncateDeviceName(c.Label)
			}
		}
	}
	if name == "" {
		name = shortDeviceKey(key)
	}

	now := list.now()
	b := &list.asks
	b.mu.Lock()
	b.pruneLocked(now)
	if until, ok := b.cooldown[key]; ok && now.Before(until) {
		b.mu.Unlock()
		return kongproto.DevicesAskReply{}, askRefusal(kongproto.ErrCodeAskBusy, http.StatusTooManyRequests,
			fmt.Sprintf("%s said Not Now. Try again in a moment.", selfName))
	}
	if len(b.recent) >= askRateMax {
		b.mu.Unlock()
		return kongproto.DevicesAskReply{}, askRefusal(kongproto.ErrCodeAskBusy, http.StatusTooManyRequests,
			fmt.Sprintf("%s was asked too often. Try again in a minute.", selfName))
	}
	var replaced bool
	if a := b.open; a != nil {
		if a.key != key {
			b.mu.Unlock()
			return kongproto.DevicesAskReply{}, askRefusal(kongproto.ErrCodeAskBusy, http.StatusConflict,
				fmt.Sprintf("%s is answering another device. Try again in a moment.", selfName))
		}
		// The same device asks again: the new ask takes over.
		replaced = a.number != ""
		b.closeLocked(a, kongproto.DevicesAskReply{ID: a.id, State: kongproto.AskCanceled}, now)
	}
	a := &incomingAsk{
		id:      randomHex(12),
		key:     key,
		name:    name,
		kind:    strings.TrimSpace(req.Kind),
		cards:   cards,
		commit:  strings.ToLower(req.Commit),
		nonce:   nonce,
		expires: now.Add(askRevealWindow),
		done:    make(chan struct{}),
	}
	b.open = a
	b.recent = append(b.recent, now)
	b.mu.Unlock()
	if replaced {
		s.broadcastAsks()
	}
	return kongproto.DevicesAskReply{ID: a.id, Nonce: nonce, Name: selfName, Joining: !s.hasOtherDevices(), State: kongproto.AskWaiting}, nil
}

// askRevealed checks the asking device's nonce against its commitment and
// shows the question with the number.
func (s *Server) askRevealed(key string, req kongproto.DevicesAskRequest) (kongproto.DevicesAskReply, *kongproto.APIError) {
	list := s.devicesList()
	self := list.snapshot().Self
	now := list.now()
	b := &list.asks
	b.mu.Lock()
	b.pruneLocked(now)
	a := b.open
	if a == nil || a.id != req.ID || a.key != key || a.number != "" {
		b.mu.Unlock()
		return kongproto.DevicesAskReply{}, askRefusal(kongproto.ErrCodeRefused, http.StatusGone, "That ask is no longer open. Try again.")
	}
	if !kongproto.ValidAskNonce(req.Nonce) || kongproto.AskCommit(req.Nonce) != a.commit {
		b.closeLocked(a, kongproto.DevicesAskReply{ID: a.id, State: kongproto.AskCanceled}, now)
		b.mu.Unlock()
		return kongproto.DevicesAskReply{}, askRefusal(kongproto.ErrCodeRefused, http.StatusForbidden, "That ask didn't check out. Try again.")
	}
	a.number = kongproto.AskNumber(key, self, req.Nonce, a.nonce)
	a.expires = now.Add(kongproto.AskTTL)
	id := a.id
	a.timer = time.AfterFunc(kongproto.AskTTL, func() { s.expireAsk(id) })
	name := a.name
	b.mu.Unlock()
	if s.logger != nil {
		s.logger.Printf("devices: %s (%s) asks to be added", name, shortDeviceKey(key))
	}
	s.broadcastAsks()
	return kongproto.DevicesAskReply{ID: id, State: kongproto.AskWaiting}, nil
}

// askWait answers once the person answered, or after askWaitWindow.
func (s *Server) askWait(ctx context.Context, key, id string) kongproto.DevicesAskReply {
	b := &s.devicesList().asks
	b.mu.Lock()
	a := b.findLocked(id, key)
	if a == nil {
		b.mu.Unlock()
		return kongproto.DevicesAskReply{ID: id, State: kongproto.AskCanceled}
	}
	done := a.done
	b.mu.Unlock()
	t := time.NewTimer(askWaitWindow)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
	case <-ctx.Done():
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if a.isOpen() {
		return kongproto.DevicesAskReply{ID: id, State: kongproto.AskWaiting}
	}
	return a.reply
}

// askCanceledByAsker closes a question the asking device stopped.
func (s *Server) askCanceledByAsker(key, id string) kongproto.DevicesAskReply {
	list := s.devicesList()
	b := &list.asks
	b.mu.Lock()
	a := b.open
	shown := false
	if a != nil && a.id == id && a.key == key {
		shown = a.number != ""
		b.closeLocked(a, kongproto.DevicesAskReply{ID: id, State: kongproto.AskCanceled}, list.now())
	}
	b.mu.Unlock()
	if shown {
		s.broadcastAsks()
	}
	return kongproto.DevicesAskReply{ID: id, State: kongproto.AskCanceled}
}

// expireAsk closes a question nobody answered in time.
func (s *Server) expireAsk(id string) {
	list := s.devicesList()
	b := &list.asks
	b.mu.Lock()
	a := b.open
	expired := a != nil && a.id == id
	if expired {
		b.closeLocked(a, kongproto.DevicesAskReply{ID: id, State: kongproto.AskExpired}, list.now())
	}
	b.mu.Unlock()
	if expired {
		s.broadcastAsks()
	}
}

// answerAsk adds the device that asks, or turns it away.
func (s *Server) answerAsk(in kongproto.DevicesAskAnswerInput) (kongproto.DevicesAsks, *kongproto.APIError) {
	list := s.devicesList()
	now := list.now()
	b := &list.asks
	b.mu.Lock()
	b.pruneLocked(now)
	a := b.open
	number := kongproto.NormalizeAskNumber(in.Number)
	if a == nil || a.number == "" || (in.ID != "" && in.ID != a.id) {
		b.mu.Unlock()
		return kongproto.DevicesAsks{}, askRefusal(kongproto.ErrCodeRefused, http.StatusGone, "That question is no longer open.")
	}
	if number != "" && number != a.number {
		b.mu.Unlock()
		return kongproto.DevicesAsks{}, askRefusal(kongproto.ErrCodeRefused, http.StatusConflict,
			fmt.Sprintf("%s isn't the number of this question. Check the number %s shows.", kongproto.FormatAskNumber(number), a.name))
	}
	if !in.Accept {
		b.closeLocked(a, kongproto.DevicesAskReply{ID: a.id, State: kongproto.AskDeclined}, now)
		b.mu.Unlock()
		if s.logger != nil {
			s.logger.Printf("devices: turned away %s", shortDeviceKey(a.key))
		}
		s.broadcastAsks()
		return s.asksSnapshot(), nil
	}
	key, name, kind, cards := a.key, a.name, a.kind, a.cards
	b.mu.Unlock()

	s.addJoinedDevice(key, name, kind, cards, kongproto.DeviceAddedNearby)
	s.mu.Lock()
	selfName := s.currentHostLabelLocked()
	s.mu.Unlock()
	reply := kongproto.DevicesAskReply{ID: a.id, Name: selfName, State: kongproto.AskAdded, List: list.snapshot(), Cards: s.deviceCards()}
	b.mu.Lock()
	if a.isOpen() {
		b.closeLocked(a, reply, list.now())
	}
	b.mu.Unlock()
	if s.logger != nil {
		s.logger.Printf("devices: added %s (%s) after its ask", name, shortDeviceKey(key))
	}
	s.broadcastAsks()
	return s.asksSnapshot(), nil
}

// hasOtherDevices reports whether this device's list holds another device:
// a device without one is asked to join, a device with one to add.
func (s *Server) hasOtherDevices() bool {
	snap := s.devicesList().snapshot()
	for _, e := range snap.Devices {
		if !e.Removed && e.Key != snap.Self {
			return true
		}
	}
	return false
}

// asksSnapshot is what the asks event and devices.ask.list carry.
func (s *Server) asksSnapshot() kongproto.DevicesAsks {
	list := s.devicesList()
	joining := !s.hasOtherDevices()
	b := &list.asks
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pruneLocked(list.now())
	var out kongproto.DevicesAsks
	if a := b.open; a != nil && a.number != "" {
		out.Questions = append(out.Questions, kongproto.DevicesAskQuestion{
			ID: a.id, Device: a.key, Name: a.name, Kind: a.kind, Number: a.number,
			Joining: joining, ExpiresAt: a.expires,
		})
	}
	for _, o := range b.out {
		out.Asks = append(out.Asks, o.info)
	}
	return out
}

func (s *Server) broadcastAsks() {
	snap := s.asksSnapshot()
	s.mu.Lock()
	s.broadcastAllLocked(kongproto.DevicesAsksEvent, snap)
	s.mu.Unlock()
}

// startAsk asks a nearby device to add this one. It returns once the number
// is known, or the ask ended before that; the ask goes on in the background.
func (s *Server) startAsk(ctx context.Context, in kongproto.DevicesAskStartInput) (kongproto.DevicesAskOutgoing, error) {
	card := in.Card.Normalized()
	key := card.DeviceKey()
	if key == "" {
		return kongproto.DevicesAskOutgoing{}, errors.New("choose a nearby device")
	}
	list := s.devicesList()
	if key == list.snapshot().Self {
		return kongproto.DevicesAskOutgoing{}, errors.New("that is this device")
	}
	if kongproto.IsPhoneDeviceKind(card.Platform) {
		return kongproto.DevicesAskOutgoing{}, fmt.Errorf("ask from %s instead: a phone asks a computer", card.Label)
	}
	actx, cancel := context.WithTimeout(context.Background(), kongproto.AskTTL+time.Minute)
	o := &outgoingAsk{
		info: kongproto.DevicesAskOutgoing{
			ID: randomHex(12), Device: key, Name: card.Label, State: kongproto.AskWaiting,
		},
		cancel:   cancel,
		numbered: make(chan struct{}),
		done:     make(chan struct{}),
	}
	b := &list.asks
	b.mu.Lock()
	b.pruneLocked(list.now())
	for _, prev := range b.out {
		if prev.info.Device == key && !prev.info.Done() {
			prev.userCanceled = true
			prev.cancel()
		}
	}
	b.out = append(b.out, o)
	b.mu.Unlock()
	s.broadcastAsks()
	go s.runAsk(actx, o, card)
	select {
	case <-o.numbered:
	case <-o.done:
	case <-ctx.Done():
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return o.info, nil
}

// runAsk carries one ask through to its answer.
func (s *Server) runAsk(ctx context.Context, o *outgoingAsk, card kongproto.NodeCard) {
	defer o.cancel()
	list := s.devicesList()
	b := &list.asks
	s.mu.Lock()
	name := s.currentHostLabelLocked()
	s.mu.Unlock()
	req := kongproto.DevicesAskRequest{Name: name, Kind: selfDeviceKind(), Cards: s.deviceCards()}
	reply, err := kongrpc.AskDevice(ctx, card, list.snapshot().Self, req, s.joinLink, func(number string, first kongproto.DevicesAskReply) {
		b.mu.Lock()
		o.info.Number = number
		o.info.Joining = first.Joining
		if first.Name != "" {
			o.info.Name = first.Name
		}
		o.info.ExpiresAt = list.now().Add(kongproto.AskTTL)
		close(o.numbered)
		b.mu.Unlock()
		s.broadcastAsks()
	})
	if err == nil && reply.State == kongproto.AskAdded {
		s.noteJoinedDevice(card, reply.List, kongproto.DeviceAddedNearby)
		list.merge(reply.List.Devices)
		s.saveDeviceCards(append([]kongproto.NodeCard{card}, reply.Cards...))
	}
	b.mu.Lock()
	switch {
	case o.userCanceled:
		o.info.State = kongproto.AskCanceled
	case err != nil:
		o.info.State = kongproto.AskFailed
		o.info.Reason, o.info.Error = askFailure(err, o.info.Name)
	default:
		o.info.State = reply.State
		if reply.Name != "" {
			o.info.Name = reply.Name
		}
	}
	o.finishedAt = list.now()
	close(o.done)
	state, reason := o.info.State, o.info.Reason
	b.mu.Unlock()
	if s.logger != nil {
		s.logger.Printf("devices: ask to %s ended: %s %s", shortDeviceKey(card.DeviceKey()), state, reason)
	}
	s.broadcastAsks()
}

// askFailure names why an ask never reached a person, and says it for the
// command line.
func askFailure(err error, device string) (reason, text string) {
	reason = kongproto.AskFailureReason(err)
	if apiErr, ok := kongproto.AsAPIError(err); ok {
		return reason, apiErr.Message
	}
	return reason, fmt.Sprintf("%s didn't answer. Is Kong open on it?", device)
}

// outgoingLocked returns the ask this device sent with id.
func (b *askBook) outgoingLocked(id string) *outgoingAsk {
	for _, o := range b.out {
		if o.info.ID == id {
			return o
		}
	}
	return nil
}

func (s *Server) registerDevicesAskMethods() {
	localOnly := func(p kongproto.Principal) *kongproto.APIError {
		if isPrincipalLocal(p) {
			return nil
		}
		return kongproto.NewAPIError(kongproto.ErrCodeLocalActionRequired, http.StatusForbidden, "Ask from the device that joins.")
	}
	s.RegisterMethod(kongproto.DevicesAskStartMethod, func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if apiErr := localOnly(p); apiErr != nil {
			return nil, apiErr
		}
		var in kongproto.DevicesAskStartInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, http.StatusBadRequest, "invalid devices.ask.start input: "+err.Error())
		}
		out, err := s.startAsk(ctx, in)
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, http.StatusBadRequest, err.Error())
		}
		return out, nil
	})
	s.RegisterMethod(kongproto.DevicesAskWaitMethod, func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if apiErr := localOnly(p); apiErr != nil {
			return nil, apiErr
		}
		var in kongproto.DevicesAskIDInput
		_ = json.Unmarshal(payload, &in)
		b := &s.devicesList().asks
		b.mu.Lock()
		o := b.outgoingLocked(in.ID)
		b.mu.Unlock()
		if o == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, http.StatusGone, "That ask is no longer open.")
		}
		t := time.NewTimer(askWaitWindow)
		defer t.Stop()
		select {
		case <-o.done:
		case <-t.C:
		case <-ctx.Done():
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		return o.info, nil
	})
	s.RegisterMethod(kongproto.DevicesAskCancelMethod, func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if apiErr := localOnly(p); apiErr != nil {
			return nil, apiErr
		}
		var in kongproto.DevicesAskIDInput
		_ = json.Unmarshal(payload, &in)
		b := &s.devicesList().asks
		b.mu.Lock()
		o := b.outgoingLocked(in.ID)
		if o != nil && !o.info.Done() {
			o.userCanceled = true
			o.cancel()
		}
		b.mu.Unlock()
		if o == nil {
			return s.asksSnapshot(), nil
		}
		// Let the cancel reach the other device so its question closes.
		select {
		case <-o.done:
		case <-time.After(6 * time.Second):
		case <-ctx.Done():
		}
		return s.asksSnapshot(), nil
	})
	s.RegisterMethod(kongproto.DevicesAskListMethod, func(_ context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
		if apiErr := yourDeviceRequired(p); apiErr != nil {
			return nil, apiErr
		}
		return s.asksSnapshot(), nil
	})
	s.RegisterMethod(kongproto.DevicesAskAnswerMethod, func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if apiErr := yourDeviceRequired(p); apiErr != nil {
			return nil, apiErr
		}
		var in kongproto.DevicesAskAnswerInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, http.StatusBadRequest, "invalid devices.ask.answer input: "+err.Error())
		}
		out, apiErr := s.answerAsk(in)
		if apiErr != nil {
			return nil, apiErr
		}
		return out, nil
	})
}
