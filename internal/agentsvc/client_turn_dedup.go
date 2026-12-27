//go:build !ios && !android

package agentsvc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
)

const (
	clientTurnReplayTTL = 24 * time.Hour
	clientTurnRecordCap = 4096
	clientMessageIDMax  = 128
)

type clientTurnFlight struct {
	done chan struct{}
	res  agentproto.EnqueueTurnResult
	err  error
}

type clientTurnRecord struct {
	TurnID  string
	QueueID string
	At      time.Time
}

// turnClientMessage names the client message that started one turn.
type turnClientMessage struct {
	ClientMessageID string
	At              time.Time
}

func clientTurnKey(sessionID, clientMessageID string) string {
	return strings.TrimSpace(sessionID) + "\x00" + strings.TrimSpace(clientMessageID)
}

// normalizeClientMessageID bounds a client-controlled idempotency key. Long
// keys are hashed so the replay map cannot grow without bound.
func normalizeClientMessageID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	if len(id) <= clientMessageIDMax {
		return id
	}
	sum := sha256.Sum256([]byte(id))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// ExistingClientTurn returns the outcome already produced for a repeated
// client_message_id. Interactive clients reuse the key when a weak network
// forces them to retry a send whose acknowledgement was lost.
func (s *Service) ExistingClientTurn(sessionID, clientMessageID string) (agentproto.EnqueueTurnResult, bool) {
	if s == nil {
		return agentproto.EnqueueTurnResult{}, false
	}
	sid := strings.TrimSpace(sessionID)
	cid := normalizeClientMessageID(clientMessageID)
	if sid == "" || cid == "" {
		return agentproto.EnqueueTurnResult{}, false
	}
	key := clientTurnKey(sid, cid)
	now := s.NowTime()

	sess, _, found := s.store.FindSession(sid)
	if !found {
		return agentproto.EnqueueTurnResult{}, false
	}
	var queued *agentproto.QueuedTurn
	var rec clientTurnRecord
	for attempt := 0; attempt < 2; attempt++ {
		var ok bool
		rec, ok = s.clientTurnRecord(key, now)
		if !ok {
			return agentproto.EnqueueTurnResult{}, false
		}
		if rec.TurnID != "" {
			break
		}
		if qt, ok := s.findQueuedTurn(sid, rec.QueueID); ok {
			qtCopy := agentproto.CloneQueuedTurn(qt)
			queued = &qtCopy
			break
		}
		if attempt == 0 {
			// The queue item may have started between reading the record and
			// scanning the queue, which upgrades the record to a turn id.
			continue
		}
		return agentproto.EnqueueTurnResult{}, false
	}
	return agentproto.EnqueueTurnResult{
		Session:     sess,
		Queued:      queued,
		TurnID:      rec.TurnID,
		QueuedTurns: s.QueuedTurns(sid),
		Dispatched:  rec.TurnID != "",
	}, true
}

func (s *Service) clientTurnRecord(key string, now time.Time) (clientTurnRecord, bool) {
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	return s.clientTurnRecordLocked(key, now)
}

// clientTurnRecordLocked reads and expires one replay record. Callers must
// hold turnRT.runtimeMu.
func (s *Service) clientTurnRecordLocked(key string, now time.Time) (clientTurnRecord, bool) {
	rec, ok := s.turnRT.clientTurnRecords[key]
	if ok && now.Sub(rec.At) > clientTurnReplayTTL {
		delete(s.turnRT.clientTurnRecords, key)
		return clientTurnRecord{}, false
	}
	return rec, ok
}

func (s *Service) findQueuedTurn(sessionID, queueID string) (agentproto.QueuedTurn, bool) {
	qid := strings.TrimSpace(queueID)
	if qid == "" {
		return agentproto.QueuedTurn{}, false
	}
	s.queue.queueMu.Lock()
	defer s.queue.queueMu.Unlock()
	for _, qt := range s.queue.queuedBySession[sessionID] {
		if qt.ID == qid {
			return qt, true
		}
	}
	return agentproto.QueuedTurn{}, false
}

// StartTurnWithClientMessageID starts an interactive turn request from a
// client. A repeated client_message_id returns the earlier outcome. When the
// session is already busy, the message joins the queue instead of surfacing a
// provider "active turn" error.
//
// The prompt goes out as written unless opts.Translation asks for a translation,
// also when it has to wait in the queue first.
func (s *Service) StartTurnWithClientMessageID(ctx context.Context, sessionID, prompt string, opts agentproto.TurnOptions) (agentproto.EnqueueTurnResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	sid := strings.TrimSpace(sessionID)
	cid := normalizeClientMessageID(opts.ClientMessageID)
	if cid == "" {
		// Older clients do not send a key. They still get the busy-to-queue
		// behavior so a weak-network retry can never tear down a live turn.
		s.noteBotUserMessage(ctx, sid, prompt, "", opts.Media)
		return s.startOrQueueClientTurn(ctx, sid, prompt, opts)
	}
	opts.ClientMessageID = cid

	key := clientTurnKey(sid, cid)
	return s.runClientTurnOnce(ctx, sid, cid, key, func() (agentproto.EnqueueTurnResult, error) {
		s.noteBotUserMessage(ctx, sid, prompt, cid, opts.Media)
		return s.startOrQueueClientTurn(ctx, sid, prompt, opts)
	})
}

// EnqueueTurnWithClientMessageID appends a follow-up turn and replays the
// earlier outcome when the client retries the same key.
func (s *Service) EnqueueTurnWithClientMessageID(ctx context.Context, opts agentproto.StartTurnOptions) (agentproto.EnqueueTurnResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	sid := strings.TrimSpace(opts.SessionID)
	cid := normalizeClientMessageID(opts.ClientMessageID)
	if cid == "" {
		s.noteBotUserMessage(ctx, sid, opts.Prompt, cid, opts.Media)
		return s.EnqueueTurn(ctx, opts)
	}
	opts.ClientMessageID = cid
	key := clientTurnKey(sid, cid)
	return s.runClientTurnOnce(ctx, sid, cid, key, func() (agentproto.EnqueueTurnResult, error) {
		s.noteBotUserMessage(ctx, sid, opts.Prompt, cid, opts.Media)
		return s.EnqueueTurn(ctx, opts)
	})
}

func (s *Service) runClientTurnOnce(ctx context.Context, sessionID, clientMessageID, key string, run func() (agentproto.EnqueueTurnResult, error)) (agentproto.EnqueueTurnResult, error) {
	if res, ok := s.replayedClientTurn(sessionID, clientMessageID); ok {
		return res, nil
	}

	// A completed run stores its replay record before removing its flight, so a
	// retry that sees no in-flight call must see that record under the same
	// lock. Reading the record outside the lock instead lets a retry slip
	// between the leader's record store and its flight removal, miss both, and
	// enqueue the same message a second time. A queue record can stop resolving
	// (its item was removed or steered away) while it is read, so at most two
	// such records are resolved outside the lock before this call sends anew.
	s.turnRT.runtimeMu.Lock()
	resolutions := 0
	needResolve := true
	for {
		if s.turnRT.clientTurnFlights == nil {
			s.turnRT.clientTurnFlights = make(map[string]*clientTurnFlight)
		}
		if flight := s.turnRT.clientTurnFlights[key]; flight != nil {
			s.turnRT.runtimeMu.Unlock()
			return waitClientTurnFlight(ctx, flight)
		}
		rec, hasRec := s.clientTurnRecordLocked(key, s.NowTime())
		if !hasRec || !needResolve || resolutions >= 2 {
			flight := &clientTurnFlight{done: make(chan struct{})}
			s.turnRT.clientTurnFlights[key] = flight
			s.turnRT.runtimeMu.Unlock()

			res, err := run()
			if err == nil && (res.TurnID != "" || res.Queued != nil) {
				s.storeClientTurnResult(key, res)
			}

			s.turnRT.runtimeMu.Lock()
			if s.turnRT.clientTurnFlights[key] == flight {
				delete(s.turnRT.clientTurnFlights, key)
			}
			flight.res, flight.err = res, err
			s.turnRT.runtimeMu.Unlock()
			close(flight.done)
			return res, err
		}
		s.turnRT.runtimeMu.Unlock()
		resolutions++
		if res, ok := s.replayedClientTurn(sessionID, clientMessageID); ok {
			return res, nil
		}
		s.turnRT.runtimeMu.Lock()
		latest, ok := s.clientTurnRecordLocked(key, s.NowTime())
		// Resolve again only when another call replaced the record while this
		// one read it. An unchanged record is the removed/steered-away case:
		// register on the next pass, which rechecks the flight under the lock.
		needResolve = ok && (latest.TurnID != "" || latest.QueueID != rec.QueueID)
	}
}

// replayedClientTurn returns the outcome an earlier request with the same
// client_message_id produced, marked as a replay.
func (s *Service) replayedClientTurn(sessionID, clientMessageID string) (agentproto.EnqueueTurnResult, bool) {
	res, ok := s.ExistingClientTurn(sessionID, clientMessageID)
	res.Replayed = ok
	return res, ok
}

// waitClientTurnFlight blocks until the call that owns key finishes, so a
// concurrent retry returns the leader's outcome, as a replay, instead of
// running again.
func waitClientTurnFlight(ctx context.Context, flight *clientTurnFlight) (agentproto.EnqueueTurnResult, error) {
	select {
	case <-flight.done:
		res := flight.res
		res.Replayed = flight.err == nil
		return res, flight.err
	case <-ctx.Done():
		return agentproto.EnqueueTurnResult{}, ctx.Err()
	}
}

func (s *Service) startOrQueueClientTurn(ctx context.Context, sessionID, prompt string, opts agentproto.TurnOptions) (agentproto.EnqueueTurnResult, error) {
	release, err := s.acquireTurnStartGate(ctx, sessionID)
	if err != nil {
		return agentproto.EnqueueTurnResult{}, err
	}
	defer release()

	if res, ok := s.replayedClientTurn(sessionID, opts.ClientMessageID); ok {
		return res, nil
	}
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return agentproto.EnqueueTurnResult{}, ErrSessionNotFound
	}
	if s.isSessionBusyForQueue(sessionID, sess) {
		if sess.IsBotChat() && s.activeTurn(sessionID) != "" && opts.Translation != agentproto.TranslationOnStart {
			// A device may not know yet that the bot started something on its
			// own. What the user writes joins that work instead of waiting.
			// A turn that is only starting takes nothing yet, so there it waits.
			if latest, turnID, _, err := s.steerTurn(ctx, opts.ToStartTurnOptions(sessionID, prompt), true); err == nil && turnID != "" {
				return startTurnResult(latest, turnID), nil
			}
		}
		return s.enqueueClientTurn(ctx, sessionID, prompt, opts)
	}

	first := s.answerFirst(sess, prompt, opts)
	if first != nil && first.settled {
		res := startTurnResult(sess, first.held.TurnID)
		res.Replayed = true // no turn started for it
		return res, nil
	}
	if first == nil {
		return s.startClientTurn(ctx, sess, prompt, opts)
	}
	opts.UserTurnContext = append(slices.Clone(opts.UserTurnContext), botAnsweredFirst+first.reply.Text)
	res, err := s.startClientTurn(ctx, sess, prompt, opts)
	if err == nil {
		s.sayFirst(sess, first, res.TurnID)
	}
	return res, err
}

// startClientTurn starts the turn for a message to a session that is free, or
// has the message wait.
func (s *Service) startClientTurn(ctx context.Context, sess agentproto.Session, prompt string, opts agentproto.TurnOptions) (agentproto.EnqueueTurnResult, error) {
	sessionID := sess.ID
	switch soon, err := s.FolderPrompt(ctx, sessionID, prompt, opts); {
	case err != nil:
		return agentproto.EnqueueTurnResult{}, err
	case !soon:
		return s.holdForFolder(ctx, sessionID, prompt, opts)
	}

	startedSess, turnID, startErr := s.StartTurnWithOptions(ctx, sessionID, prompt, opts)
	if startErr == nil {
		return startTurnResult(startedSess, turnID), nil
	}
	if IsTurnInProgressError(startErr) {
		return s.enqueueClientTurn(ctx, sessionID, prompt, opts)
	}
	if isFolderSilent(startErr) && waitsForFolder(sess) {
		return s.holdForFolder(ctx, sessionID, prompt, opts)
	}
	// A request that lost its reply may still have started the turn.
	if res, ok := s.ExistingClientTurn(sessionID, opts.ClientMessageID); ok {
		return res, nil
	}
	return agentproto.EnqueueTurnResult{}, startErr
}

func (s *Service) enqueueClientTurn(ctx context.Context, sessionID, prompt string, opts agentproto.TurnOptions) (agentproto.EnqueueTurnResult, error) {
	qopts := opts.ToStartTurnOptions(sessionID, prompt)
	qopts.SkipTranslation = opts.Translation != agentproto.TranslationOnStart
	return s.EnqueueTurn(ctx, qopts)
}

func startTurnResult(sess agentproto.Session, turnID string) agentproto.EnqueueTurnResult {
	turnID = strings.TrimSpace(turnID)
	return agentproto.EnqueueTurnResult{
		Session:    sess,
		Dispatched: turnID != "",
		TurnID:     turnID,
	}
}

// acquireTurnStartGate serializes RPC-driven starts for one session so a
// second request cannot race the first into the provider's active-turn check.
func (s *Service) acquireTurnStartGate(ctx context.Context, sessionID string) (func(), error) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return func() {}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.turnRT.runtimeMu.Lock()
	if s.turnRT.turnStartGates == nil {
		s.turnRT.turnStartGates = make(map[string]chan struct{})
	}
	gate := s.turnRT.turnStartGates[sid]
	if gate == nil {
		gate = make(chan struct{}, 1)
		s.turnRT.turnStartGates[sid] = gate
	}
	s.turnRT.runtimeMu.Unlock()

	select {
	case gate <- struct{}{}:
		return func() { <-gate }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *Service) storeClientTurnResult(key string, res agentproto.EnqueueTurnResult) {
	rec := clientTurnRecord{TurnID: strings.TrimSpace(res.TurnID), At: s.NowTime()}
	if rec.TurnID == "" {
		if res.Queued == nil || strings.TrimSpace(res.Queued.ID) == "" {
			return
		}
		rec.QueueID = strings.TrimSpace(res.Queued.ID)
	}
	s.turnRT.runtimeMu.Lock()
	if existing, ok := s.turnRT.clientTurnRecords[key]; ok && existing.TurnID != "" && rec.TurnID == "" {
		rec = existing
	}
	s.rememberClientTurnLocked(key, rec)
	s.turnRT.runtimeMu.Unlock()
}

// rememberClientTurnStartLocked records that clientMessageID started turnID.
// Callers must hold turnRT.runtimeMu.
func (s *Service) rememberClientTurnStartLocked(sessionID, clientMessageID, turnID string) {
	cid := normalizeClientMessageID(clientMessageID)
	tid := strings.TrimSpace(turnID)
	if cid == "" || tid == "" {
		return
	}
	s.rememberClientTurnLocked(clientTurnKey(sessionID, cid), clientTurnRecord{TurnID: tid, At: s.NowTime()})
}

// rememberClientTurnLocked stores one replay record and bounds the map size.
// Callers must hold turnRT.runtimeMu.
func (s *Service) rememberClientTurnLocked(key string, rec clientTurnRecord) {
	if s.turnRT.clientTurnRecords == nil {
		s.turnRT.clientTurnRecords = make(map[string]clientTurnRecord)
	}
	if rec.At.IsZero() {
		rec.At = s.NowTime()
	}
	s.turnRT.clientTurnRecords[key] = rec
	if len(s.turnRT.clientTurnRecords) <= clientTurnRecordCap {
		return
	}
	for k, r := range s.turnRT.clientTurnRecords {
		if rec.At.Sub(r.At) > clientTurnReplayTTL {
			delete(s.turnRT.clientTurnRecords, k)
		}
	}
	for k := range s.turnRT.clientTurnRecords {
		if len(s.turnRT.clientTurnRecords) <= clientTurnRecordCap {
			break
		}
		delete(s.turnRT.clientTurnRecords, k)
	}
}

// rememberTurnClientMessage records that clientMessageID started turnID. The
// send that starts a turn owns it; a message steered into the turn later
// keeps only its replay record.
func (s *Service) rememberTurnClientMessage(sessionID, turnID, clientMessageID string) {
	cid := normalizeClientMessageID(clientMessageID)
	tid := strings.TrimSpace(turnID)
	if s == nil || cid == "" || tid == "" {
		return
	}
	now := s.NowTime()
	key := clientTurnKey(sessionID, tid)
	s.turnRT.turnClientMu.Lock()
	defer s.turnRT.turnClientMu.Unlock()
	if s.turnRT.turnClientMessages == nil {
		s.turnRT.turnClientMessages = make(map[string]turnClientMessage)
	}
	if cur, ok := s.turnRT.turnClientMessages[key]; ok && now.Sub(cur.At) <= clientTurnReplayTTL {
		return
	}
	s.turnRT.turnClientMessages[key] = turnClientMessage{ClientMessageID: cid, At: now}
	if len(s.turnRT.turnClientMessages) <= clientTurnRecordCap {
		return
	}
	for k, r := range s.turnRT.turnClientMessages {
		if now.Sub(r.At) > clientTurnReplayTTL {
			delete(s.turnRT.turnClientMessages, k)
		}
	}
	for k := range s.turnRT.turnClientMessages {
		if len(s.turnRT.turnClientMessages) <= clientTurnRecordCap {
			break
		}
		delete(s.turnRT.turnClientMessages, k)
	}
}

// ClientMessageIDForTurn returns the client_message_id of the send that
// started turnID, or "" when no client send did or the record expired.
func (s *Service) ClientMessageIDForTurn(sessionID, turnID string) string {
	sid, tid := strings.TrimSpace(sessionID), strings.TrimSpace(turnID)
	if s == nil || sid == "" || tid == "" {
		return ""
	}
	s.turnRT.turnClientMu.Lock()
	defer s.turnRT.turnClientMu.Unlock()
	rec, ok := s.turnRT.turnClientMessages[clientTurnKey(sid, tid)]
	if !ok || s.NowTime().Sub(rec.At) > clientTurnReplayTTL {
		return ""
	}
	return rec.ClientMessageID
}

// setPendingTurnClientMessage attaches the idempotency key to the in-flight
// start so a later finishTurnStart can record which turn it produced.
func (s *Service) setPendingTurnClientMessage(sessionID string, p *pendingTurnStart, clientMessageID string) {
	cid := normalizeClientMessageID(clientMessageID)
	if s == nil || p == nil || cid == "" {
		return
	}
	s.turnRT.runtimeMu.Lock()
	if s.turnRT.startingTurnBySession[sessionID] == p {
		p.clientMessageID = cid
	}
	s.turnRT.runtimeMu.Unlock()
}
