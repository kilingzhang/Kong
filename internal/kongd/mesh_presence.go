//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"kong/internal/kongproto"
	"time"
)

// ShutdownWithReason records a structured stop reason before initiating graceful shutdown.
func (s *Server) ShutdownWithReason(reason string) {
	if s == nil {
		return
	}
	clean := normalizeStopReason(reason)
	s.mu.Lock()
	if !s.lifecycle.stopping {
		s.lifecycle.stopReason = clean
		if clean == kongproto.StopReasonRestarting {
			s.lifecycle.presenceState = kongproto.NodePresenceRestarting
		} else {
			s.lifecycle.presenceState = kongproto.NodePresenceStopped
		}
		s.lifecycle.presenceChangedMs = time.Now().UnixMilli()
	}
	s.mu.Unlock()
	s.triggerShutdown()
}

func normalizeStopReason(reason string) string {
	switch reason {
	case kongproto.StopReasonRestarting, kongproto.StopReasonShutdown, kongproto.StopReasonStopping:
		return reason
	default:
		return kongproto.StopReasonStopping
	}
}

func (s *Server) setDefaultStopPresenceLocked() {
	if s.lifecycle.presenceState == "" || s.lifecycle.presenceState == kongproto.NodePresenceOnline || s.lifecycle.presenceState == kongproto.NodePresenceSleeping {
		s.lifecycle.presenceState = kongproto.NodePresenceStopped
		if s.lifecycle.stopReason == "" {
			s.lifecycle.stopReason = kongproto.StopReasonStopping
		}
		s.lifecycle.presenceChangedMs = time.Now().UnixMilli()
	}
}

func (s *Server) stoppingEventPayloadLocked() json.RawMessage {
	reason := normalizeStopReason(s.lifecycle.stopReason)
	state := s.lifecycle.presenceState
	if state == "" || state == kongproto.NodePresenceOnline {
		if reason == kongproto.StopReasonRestarting {
			state = kongproto.NodePresenceRestarting
		} else {
			state = kongproto.NodePresenceStopped
		}
	}
	changedMs := s.lifecycle.presenceChangedMs
	if changedMs == 0 {
		changedMs = time.Now().UnixMilli()
	}
	raw, err := json.Marshal(kongproto.ServerStoppingEvent{
		Reason:      reason,
		State:       state,
		Epoch:       s.instanceID,
		ChangedAtMs: changedMs,
	})
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return raw
}

// SetPowerSleeping updates server presence when the host OS enters or exits sleep,
// notifying active peers, pausing outbound peer connectors, and updating iCloud.
func (s *Server) SetPowerSleeping(sleeping bool) {
	if s == nil {
		return
	}
	nowMs := time.Now().UnixMilli()
	var ev kongproto.ServerPresenceEvent
	var conns []*controlConn

	s.mu.Lock()
	if s.lifecycle.stopping {
		s.mu.Unlock()
		return
	}
	if sleeping {
		s.lifecycle.presenceState = kongproto.NodePresenceSleeping
		s.lifecycle.stopReason = "sleep"
	} else {
		s.lifecycle.presenceState = kongproto.NodePresenceOnline
		s.lifecycle.stopReason = ""
	}
	s.lifecycle.presenceChangedMs = nowMs
	ev = kongproto.ServerPresenceEvent{
		State:       s.lifecycle.presenceState,
		Reason:      s.lifecycle.stopReason,
		Epoch:       s.instanceID,
		ChangedAtMs: nowMs,
	}
	if raw, err := json.Marshal(ev); err == nil {
		for _, cl := range s.clients {
			if cl != nil && cl.ActiveConn != nil {
				cl.ActiveConn.enqueueEvent("server_presence_changed", raw)
				conns = append(conns, cl.ActiveConn)
			}
		}
	}
	peerHubRef := s.transports.peerHub
	reg := s.meshSync.meshRegistrar
	s.mu.Unlock()

	if sleeping {
		if len(conns) > 0 {
			flushCtx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			for _, cc := range conns {
				cc.flushOutgoing(flushCtx)
			}
			cancel()
		}
		if peerHubRef != nil {
			peerHubRef.SetLocalSleeping(true)
		}
		if reg != nil {
			pubCtx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
			_ = reg.publishNow(pubCtx)
			cancel()
		}
		return
	}

	if peerHubRef != nil {
		peerHubRef.SetLocalSleeping(false)
	}
	if reg != nil {
		reg.wakeNow()
	}
	s.onOSNetworkChanged()
}

func (r *meshRegistrar) publishNow(ctx context.Context) error {
	if r == nil || r.publishReq == nil {
		return nil
	}
	reply := make(chan error, 1)
	select {
	case <-r.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case r.publishReq <- reply:
	}
	select {
	case err := <-reply:
		return err
	case <-r.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *meshRegistrar) publishOnly(ctx context.Context) error {
	status, err := r.backend.Status(ctx)
	if err != nil {
		return err
	}
	if status.State != "available" || status.AccountScope == "" {
		return nil
	}
	entry, publishSig, err := r.buildEntry(ctx, status.AccountScope)
	if err != nil {
		return err
	}
	if err := r.backend.PutNodeCard(ctx, entry); err != nil {
		return err
	}
	r.accountScope = status.AccountScope
	r.published = true
	r.lastPublishedSig = publishSig
	r.lastPublishedAt = r.now()
	return nil
}

// stopWithPresence stops the registrar loop cleanly and publishes one bounded
// final offline/restarting NodeCard to CloudKit when a card was previously published.
func (r *meshRegistrar) stopWithPresence() {
	if r == nil {
		return
	}
	r.stop()
	if !r.published || r.accountScope == "" || r.backend == nil || r.buildEntry == nil {
		return
	}
	pubCtx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	if entry, _, err := r.buildEntry(pubCtx, r.accountScope); err == nil {
		_ = r.backend.PutNodeCard(pubCtx, entry)
	}
}
