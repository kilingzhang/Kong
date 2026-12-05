package kongrpc

import (
	"encoding/json"
	"errors"
	"kong/internal/kongproto"
	"kong/internal/transport/remotertp"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

type RemoteHostInputSender struct {
	inputMu          sync.Mutex
	inputWake        chan struct{}
	inputQueue       []RemoteHostInputBatch
	pendingMove      *kongproto.RemoteHostInputEvent
	pendingMoveLease string
	inputSeq         atomic.Uint32
}

type RemoteHostInputBatch struct {
	leaseID       string
	events        []kongproto.RemoteHostInputEvent
	clipboardText *string
	clipboardPNG  []byte
}

// SendInputAsync enqueues one control batch onto this stream's single ordered
// input sender without ever blocking the UI thread with FFI/network I/O.
// Pure mouse_move events coalesce to the newest coordinate and flush via
// zero-HOL 25-byte QUIC datagrams on Iroh (or reliable WS fallback otherwise).
func (s *RemoteHostStream) SendInputAsync(leaseID string, events []kongproto.RemoteHostInputEvent) {
	if s == nil || leaseID == "" || len(events) == 0 {
		return
	}
	if len(events) == 1 && events[0].Kind == "mouse_move" {
		evCopy := events[0]
		s.inputSender.inputMu.Lock()
		s.inputSender.pendingMove = &evCopy
		s.inputSender.pendingMoveLease = leaseID
		s.inputSender.inputMu.Unlock()
		s.wakeInputLoop()
		return
	}
	batchEvents := append([]kongproto.RemoteHostInputEvent(nil), events...)
	s.inputSender.inputMu.Lock()
	if s.inputSender.pendingMove != nil && s.inputSender.pendingMoveLease == leaseID {
		// Flush latest coalesced pointer position immediately ahead of clicks/scrolls.
		batchEvents = append([]kongproto.RemoteHostInputEvent{*s.inputSender.pendingMove}, batchEvents...)
		s.inputSender.pendingMove = nil
	}
	candidate := RemoteHostInputBatch{leaseID: leaseID, events: batchEvents}
	if !s.coalesceTrailingScrollLocked(leaseID, batchEvents) {
		const maxInputQueue = 64
		if len(s.inputSender.inputQueue) < maxInputQueue {
			s.inputSender.inputQueue = append(s.inputSender.inputQueue, candidate)
		} else if evIdx := findReplaceableInputBatchIndex(s.inputSender.inputQueue); evIdx >= 0 {
			copy(s.inputSender.inputQueue[evIdx:], s.inputSender.inputQueue[evIdx+1:])
			s.inputSender.inputQueue[len(s.inputSender.inputQueue)-1] = candidate
		} else if !isReplaceableInputBatch(candidate) && len(s.inputSender.inputQueue) < maxInputQueue+32 {
			// Never silently drop key_up/mouse_up/clicks when no replaceable scroll exists.
			s.inputSender.inputQueue = append(s.inputSender.inputQueue, candidate)
		}
	}
	s.inputSender.inputMu.Unlock()
	s.wakeInputLoop()
}

func isReplaceableInputBatch(b RemoteHostInputBatch) bool {
	if b.clipboardText != nil || len(b.clipboardPNG) > 0 || len(b.events) != 1 {
		return false
	}
	ev := b.events[0]
	switch ev.Kind {
	case "mouse_move":
		return true
	case "scroll":
		return ev.ScrollPhase != "ended" && ev.ScrollPhase != "cancelled" && ev.ScrollPhase != "momentum_ended"
	default:
		return false
	}
}

func findReplaceableInputBatchIndex(q []RemoteHostInputBatch) int {
	for i := range q {
		if isReplaceableInputBatch(q[i]) {
			return i
		}
	}
	return -1
}

func (s *RemoteHostStream) coalesceTrailingScrollLocked(leaseID string, incoming []kongproto.RemoteHostInputEvent) bool {
	if len(incoming) != 1 || len(s.inputSender.inputQueue) == 0 {
		return false
	}
	ev := incoming[0]
	if !isReplaceableInputBatch(RemoteHostInputBatch{leaseID: leaseID, events: incoming}) || ev.Kind != "scroll" {
		return false
	}
	tail := &s.inputSender.inputQueue[len(s.inputSender.inputQueue)-1]
	if tail.leaseID != leaseID || tail.clipboardText != nil || len(tail.clipboardPNG) > 0 || len(tail.events) != 1 {
		return false
	}
	prev := &tail.events[0]
	if prev.Kind != "scroll" || prev.DisplayID != ev.DisplayID || prev.Precise != ev.Precise ||
		prev.ScrollPhase != ev.ScrollPhase || !slices.Equal(prev.Modifiers, ev.Modifiers) {
		return false
	}
	prev.DeltaX += ev.DeltaX
	prev.DeltaY += ev.DeltaY
	if ev.X != 0 || ev.Y != 0 {
		prev.X = ev.X
		prev.Y = ev.Y
	}
	return true
}

// SendClipboardAsync enqueues a clipboard update onto the same ordered input
// queue as keyboard/pointer events so Cmd+V never races ahead of clipboard.set.
func (s *RemoteHostStream) SendClipboardAsync(leaseID string, text *string, png []byte) {
	if s == nil || leaseID == "" || (text == nil && len(png) == 0) {
		return
	}
	var textCopy *string
	if text != nil {
		v := *text
		textCopy = &v
	}
	var pngCopy []byte
	if len(png) > 0 && len(png) <= RemoteHostMaxClipboardImageBytes {
		pngCopy = append([]byte(nil), png...)
	}
	if textCopy == nil && len(pngCopy) == 0 {
		return
	}
	s.inputSender.inputMu.Lock()
	if len(s.inputSender.inputQueue) < 64 {
		s.inputSender.inputQueue = append(s.inputSender.inputQueue, RemoteHostInputBatch{
			leaseID:       leaseID,
			clipboardText: textCopy,
			clipboardPNG:  pngCopy,
		})
	}
	s.inputSender.inputMu.Unlock()
	s.wakeInputLoop()
}

func (s *RemoteHostStream) wakeInputLoop() {
	if s.inputSender.inputWake == nil {
		return
	}
	select {
	case s.inputSender.inputWake <- struct{}{}:
	default:
	}
}

func (s *RemoteHostStream) inputLoop() {
	for {
		select {
		case <-s.done:
			return
		case <-s.inputSender.inputWake:
		}
		for {
			select {
			case <-s.done:
				return
			default:
			}
			s.inputSender.inputMu.Lock()
			var batch RemoteHostInputBatch
			hasBatch := false
			isPureMove := false
			if len(s.inputSender.inputQueue) > 0 {
				batch = s.inputSender.inputQueue[0]
				s.inputSender.inputQueue[0] = RemoteHostInputBatch{}
				s.inputSender.inputQueue = s.inputSender.inputQueue[1:]
				if batch.clipboardText == nil && len(batch.clipboardPNG) == 0 && len(batch.events) > 0 {
					for len(s.inputSender.inputQueue) > 0 && len(batch.events) < 16 {
						next := s.inputSender.inputQueue[0]
						if next.leaseID != batch.leaseID || next.clipboardText != nil || len(next.clipboardPNG) > 0 || len(next.events) == 0 || len(batch.events)+len(next.events) > 16 {
							break
						}
						batch.events = append(batch.events, next.events...)
						s.inputSender.inputQueue[0] = RemoteHostInputBatch{}
						s.inputSender.inputQueue = s.inputSender.inputQueue[1:]
					}
				}
				if len(s.inputSender.inputQueue) == 0 {
					s.inputSender.inputQueue = s.inputSender.inputQueue[:0]
				}
				hasBatch = true
			} else if s.inputSender.pendingMove != nil {
				batch = RemoteHostInputBatch{
					leaseID: s.inputSender.pendingMoveLease,
					events:  []kongproto.RemoteHostInputEvent{*s.inputSender.pendingMove},
				}
				s.inputSender.pendingMove = nil
				hasBatch = true
				isPureMove = true
			}
			s.inputSender.inputMu.Unlock()
			if !hasBatch {
				break
			}
			if batch.clipboardText != nil {
				_ = s.SetClipboard(batch.leaseID, *batch.clipboardText)
			}
			if len(batch.clipboardPNG) > 0 {
				_ = s.SetClipboardImage(batch.leaseID, batch.clipboardPNG)
			}
			if len(batch.events) == 0 {
				continue
			}
			var seq uint32
			if isPureMove && len(batch.events) == 1 {
				seq = s.inputSender.inputSeq.Add(1)
				s.mu.Lock()
				hub := s.hub
				rtpRecv := s.rtp
				tag := s.config.SessionTag
				s.mu.Unlock()
				if hub != nil && rtpRecv != nil && tag != 0 {
					ev := batch.events[0]
					pkt := remotertp.EncodeFastMouseMoveDatagram(seq, ev.DisplayID, ev.X, ev.Y, ev.Modifiers)
					if hub.Send(tag, kongproto.IrohDgramKindInput, pkt) == nil {
						continue
					}
				}
			} else if remoteHostEventsHavePointerPosition(batch.events) {
				seq = s.inputSender.inputSeq.Add(1)
			}
			if err := s.sendInputWithSeq(batch.leaseID, batch.events, seq); err != nil {
				select {
				case <-s.done:
					return
				default:
				}
			}
		}
	}
}

func remoteHostEventsHavePointerPosition(events []kongproto.RemoteHostInputEvent) bool {
	for i := range events {
		switch events[i].Kind {
		case "mouse_move", "mouse_down", "mouse_up":
			return true
		}
	}
	return false
}

// SendInput forwards one control batch over this media connection's isolated
// reliable control stream.
func (s *RemoteHostStream) SendInput(leaseID string, events []kongproto.RemoteHostInputEvent) error {
	var seq uint32
	if s != nil && remoteHostEventsHavePointerPosition(events) {
		seq = s.inputSender.inputSeq.Add(1)
	}
	return s.sendInputWithSeq(leaseID, events, seq)
}

func (s *RemoteHostStream) sendInputWithSeq(leaseID string, events []kongproto.RemoteHostInputEvent, seq uint32) error {
	if s == nil || s.ws == nil {
		return ErrRemoteHostStreamEnded
	}
	msg := map[string]any{
		"type": "input", "session_id": s.sessionID, "lease_id": leaseID, "events": events,
	}
	if seq != 0 {
		msg["seq"] = seq
	}
	raw, _ := json.Marshal(msg)
	s.wsWriteMu.Lock()
	defer s.wsWriteMu.Unlock()
	return s.ws.WriteText(raw)
}

func (s *RemoteHostStream) recordPongTimestamp() {
	now := time.Now().UnixNano()
	for {
		prev := s.lastPongUnix.Load()
		next := now
		if next <= prev {
			next = prev + 1
		}
		if s.lastPongUnix.CompareAndSwap(prev, next) {
			for {
				probe := s.resumeProbeUnix.Load()
				if probe == 0 || next < probe {
					break
				}
				if s.resumeProbeUnix.CompareAndSwap(probe, 0) {
					break
				}
			}
			return
		}
	}
}

// LastWSReadAt returns the timestamp of the latest incoming WebSocket message
// received on this host stream.
func (s *RemoteHostStream) LastWSReadAt() time.Time {
	if s == nil {
		return time.Time{}
	}
	if ns := s.lastWSReadUnix.Load(); ns > 0 {
		return time.Unix(0, ns)
	}
	return time.Time{}
}

// LastPongAt returns the timestamp of the latest stream.pong received from the host.
func (s *RemoteHostStream) LastPongAt() time.Time {
	if s == nil {
		return time.Time{}
	}
	if ns := s.lastPongUnix.Load(); ns > 0 {
		return time.Unix(0, ns)
	}
	return time.Time{}
}

// ResumeProbeAt returns when the pending foreground resume liveness probe began,
// or zero if none is pending.
func (s *RemoteHostStream) ResumeProbeAt() time.Time {
	if s == nil {
		return time.Time{}
	}
	if ns := s.resumeProbeUnix.Load(); ns > 0 {
		return time.Unix(0, ns)
	}
	return time.Time{}
}

// ClearResumeProbe cancels any pending foreground resume liveness deadline.
func (s *RemoteHostStream) ClearResumeProbe() {
	if s == nil {
		return
	}
	s.resumeProbeUnix.Store(0)
}

// ProbeLiveness marks an active resume probe timestamp and sends stream.ping,
// aborting the stream immediately if the write fails.
func (s *RemoteHostStream) ProbeLiveness() error {
	if s == nil {
		return ErrRemoteHostStreamEnded
	}
	probe := time.Now().UnixNano()
	if prev := s.lastPongUnix.Load(); probe <= prev {
		probe = prev + 1
	}
	s.resumeProbeUnix.CompareAndSwap(0, probe)
	if err := s.Ping(time.Now().UnixMicro()); err != nil && !errors.Is(err, ErrRemoteHostStreamEnded) {
		s.AbortStalled(err)
		return err
	}
	return nil
}

// AbortStalled immediately tears down a hung stream and wakes ReadFrame with reason.
func (s *RemoteHostStream) AbortStalled(reason error) {
	if s == nil {
		return
	}
	if reason == nil {
		reason = errors.New("remotehost: stream stalled")
	}
	s.finish(reason)
	if s.ws != nil {
		_ = s.ws.ForceClose()
	}
}
