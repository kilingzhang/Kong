//go:build !ios && !android

package kongd

import (
	"context"
	"kong/internal/kongproto"
	"strconv"
	"time"
)

// controlContext validates one session + lease pair for control operations.
func (m *RemoteHostManager) controlContext(subj remoteHostSubject, sessionID, leaseID string) (*remoteHostSession, *remoteHostLease, *kongproto.APIError) {
	if err := m.authz.Authorize(subj, remoteHostActionControl); err != nil {
		return nil, nil, err
	}
	if apiErr := m.requireTrustedHelper(); apiErr != nil {
		return nil, nil, apiErr
	}
	if err := m.env.SecurityBlock(); err != nil {
		return nil, nil, asAPIError(err)
	}
	m.mu.Lock()
	m.pruneSessionsLocked()
	sess := m.sessions[sessionID]
	if sess == nil || sess.state != remoteHostStateConnected {
		m.mu.Unlock()
		m.postStateChange()
		return nil, nil, kongproto.RemoteHostAPIError(kongproto.ErrCodeSessionExpired, "This session has ended.")
	}
	if subj.kind != remoteHostSubjectLocalUI && sess.owner.key != subj.key {
		m.mu.Unlock()
		m.postStateChange()
		return nil, nil, kongproto.RemoteHostAPIError(kongproto.ErrCodeInvalidTicket, "This session belongs to another device.")
	}
	if sess.target.Kind != "display" {
		m.mu.Unlock()
		m.postStateChange()
		return nil, nil, kongproto.RemoteHostAPIError(kongproto.ErrCodeTargetReadOnly, "Window sessions are view-only.")
	}
	lease := m.activeLeaseLocked(sessionID, leaseID)
	if lease == nil {
		m.mu.Unlock()
		m.postStateChange()
		return nil, nil, kongproto.RemoteHostAPIError(kongproto.ErrCodeControlLeaseRequired, "Acquire a control lease first.")
	}
	if subj.kind != remoteHostSubjectLocalUI && lease.subject.key != subj.key {
		m.mu.Unlock()
		m.postStateChange()
		return nil, nil, kongproto.RemoteHostAPIError(kongproto.ErrCodeControlLeaseRequired, "This control lease belongs to another device.")
	}
	if !m.indState.indicatorShown {
		m.mu.Unlock()
		// Indicator is best-effort; never interrupt remote control if the menu bar
		// item cannot be shown (e.g. headless Mac or macOS UI hiccup).
		_ = m.ensureIndicatorShown(kongproto.RemoteHostIndicatorSummary{Controllers: []string{subj.label}})
		m.mu.Lock()
		m.pruneSessionsLocked()
		sess = m.sessions[sessionID]
		if sess == nil || sess.state != remoteHostStateConnected {
			m.mu.Unlock()
			m.postStateChange()
			return nil, nil, kongproto.RemoteHostAPIError(kongproto.ErrCodeSessionExpired, "This session has ended.")
		}
		lease = m.activeLeaseLocked(sessionID, leaseID)
		if lease == nil {
			m.mu.Unlock()
			m.postStateChange()
			return nil, nil, kongproto.RemoteHostAPIError(kongproto.ErrCodeControlLeaseRequired, "Acquire a control lease first.")
		}
		if subj.kind != remoteHostSubjectLocalUI && (sess.owner.key != subj.key || lease.subject.key != subj.key) {
			m.mu.Unlock()
			m.postStateChange()
			return nil, nil, kongproto.RemoteHostAPIError(kongproto.ErrCodeControlLeaseRequired, "This control lease belongs to another device.")
		}
	}
	m.mu.Unlock()
	return sess, lease, nil
}

// SendInputFastMouseMove injects one zero-HOL datagram pointer move for the
// viewer's currently active control lease without JSON marshaling, session
// pruning scans, or state broadcasts.
func (m *RemoteHostManager) SendInputFastMouseMove(ctx context.Context, subj remoteHostSubject, sessionID string, ev kongproto.RemoteHostInputEvent) error {
	if ev.Kind == "" {
		ev.Kind = "mouse_move"
	}
	if ev.Kind != "mouse_move" {
		return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "Fast pointer move requires kind=mouse_move.")
	}
	now := m.now()
	m.mu.Lock()
	var leaseID string
	var lease *remoteHostLease
	for id, l := range m.leases {
		if l != nil && l.sessionID == sessionID && (subj.kind == remoteHostSubjectLocalUI || l.subject.key == subj.key) {
			leaseID = id
			lease = l
			break
		}
	}
	if lease == nil {
		m.mu.Unlock()
		return nil
	}
	sess := m.sessions[sessionID]
	indShown := m.indState.indicatorShown
	if sess == nil || sess.state != remoteHostStateConnected || sess.target.Kind != "display" ||
		!now.Before(lease.idleAt.Add(remoteHostLeaseIdle)) || !indShown {
		m.mu.Unlock()
		return m.SendInput(ctx, subj, sessionID, leaseID, []kongproto.RemoteHostInputEvent{ev})
	}
	if subj.kind != remoteHostSubjectLocalUI && (sess.owner.key != subj.key || lease.subject.key != subj.key) {
		m.mu.Unlock()
		return kongproto.RemoteHostAPIError(kongproto.ErrCodeControlLeaseRequired, "This control lease belongs to another device.")
	}
	displayID := sess.target.DisplayID
	backend := m.env.Backend
	m.mu.Unlock()

	if err := m.authz.Authorize(subj, remoteHostActionControl); err != nil {
		return err
	}
	if apiErr := m.requireTrustedHelper(); apiErr != nil {
		return apiErr
	}
	if err := m.env.SecurityBlock(); err != nil {
		return asAPIError(err)
	}
	if ev.DisplayID == 0 {
		ev.DisplayID = displayID
	}
	if ev.DisplayID != displayID {
		return kongproto.RemoteHostAPIError(kongproto.ErrCodeTargetNotFound, "The input display does not match this session.")
	}
	if ev.X < 0 {
		ev.X = 0
	} else if ev.X > 1 {
		ev.X = 1
	}
	if ev.Y < 0 {
		ev.Y = 0
	} else if ev.Y > 1 {
		ev.Y = 1
	}

	m.inputMu.Lock()
	defer m.inputMu.Unlock()
	m.mu.Lock()
	curLease := m.leases[leaseID]
	curSess := m.sessions[sessionID]
	if curSess == nil || curSess.state != remoteHostStateConnected || curLease == nil || curLease.sessionID != sessionID {
		m.mu.Unlock()
		return kongproto.RemoteHostAPIError(kongproto.ErrCodeControlLeaseRequired, "This control lease is no longer active.")
	}
	backend = m.env.Backend
	m.mu.Unlock()

	var batch [1]kongproto.RemoteHostInputEvent
	batch[0] = ev
	if err := backend.SendInput(ctx, batch[:]); err != nil {
		return err
	}
	m.mu.Lock()
	if curLease = m.leases[leaseID]; curLease != nil && curLease.sessionID == sessionID {
		curLease.idleAt = m.now()
	}
	m.mu.Unlock()
	return nil
}

// SendInput validates and forwards one batch of synthetic input.
func (m *RemoteHostManager) SendInput(ctx context.Context, subj remoteHostSubject, sessionID, leaseID string, events []kongproto.RemoteHostInputEvent) error {
	sess, lease, apiErr := m.controlContext(subj, sessionID, leaseID)
	if apiErr != nil {
		return apiErr
	}
	if len(events) == 0 {
		return nil
	}
	if len(events) > 120 {
		return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "Too many input events in one request.")
	}
	textBytes := 0
	for i := range events {
		textBytes += len(events[i].Text)
	}
	if textBytes > 48<<10 {
		return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "Input batch is larger than 64 KiB.")
	}
	now := m.now()
	m.mu.Lock()
	heldTooMany := !lease.idleAt.IsZero() && now.Sub(lease.idleAt) < time.Second && len(lease.pressedKeys)+len(lease.pressedButtons) > 200
	displayID := sess.target.DisplayID
	m.mu.Unlock()
	if heldTooMany {
		return kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, "Too many held inputs.")
	}
	for i := range events {
		e := &events[i]
		switch e.Kind {
		case "mouse_move", "mouse_down", "mouse_up", "scroll":
			if e.DisplayID == 0 {
				e.DisplayID = displayID
			}
			if e.DisplayID != displayID {
				return kongproto.RemoteHostAPIError(kongproto.ErrCodeTargetNotFound, "The input display does not match this session.")
			}
			if e.X < 0 {
				e.X = 0
			} else if e.X > 1 {
				e.X = 1
			}
			if e.Y < 0 {
				e.Y = 0
			} else if e.Y > 1 {
				e.Y = 1
			}
		case "key_down", "key_up", "text":
			if e.DisplayID == 0 {
				e.DisplayID = displayID
			}
			if e.DisplayID != displayID {
				return kongproto.RemoteHostAPIError(kongproto.ErrCodeTargetNotFound, "The input display does not match this session.")
			}
			if e.HasKeyCode && (e.KeyCode < 0 || e.KeyCode > 255) {
				return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "Key code must be between 0 and 255.")
			}
		default:
			return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "Unsupported input event kind.")
		}
	}
	m.inputMu.Lock()
	defer m.inputMu.Unlock()
	m.mu.Lock()
	curLease := m.leases[leaseID]
	curSess := m.sessions[sessionID]
	if curSess == nil || curSess.state != remoteHostStateConnected || curLease == nil || curLease.sessionID != sessionID {
		m.mu.Unlock()
		return kongproto.RemoteHostAPIError(kongproto.ErrCodeControlLeaseRequired, "This control lease is no longer active.")
	}
	backend := m.env.Backend
	m.mu.Unlock()
	if err := backend.SendInput(ctx, events); err != nil {
		return err
	}
	m.mu.Lock()
	if curLease = m.leases[leaseID]; curLease != nil && curLease.sessionID == sessionID {
		for _, e := range events {
			keyID := e.Key
			if keyID == "" && e.HasKeyCode {
				keyID = "kc:" + strconv.Itoa(e.KeyCode)
			}
			switch e.Kind {
			case "key_down":
				if keyID != "" {
					curLease.pressedKeys[keyID] = struct{}{}
				}
			case "key_up":
				if keyID != "" {
					delete(curLease.pressedKeys, keyID)
				}
			case "mouse_down":
				button := e.Button
				if button == "" {
					button = "left"
				}
				curLease.pressedButtons[button] = struct{}{}
			case "mouse_up":
				button := e.Button
				if button == "" {
					button = "left"
				}
				delete(curLease.pressedButtons, button)
			}
		}
		curLease.idleAt = m.now()
	}
	m.mu.Unlock()
	return nil
}
