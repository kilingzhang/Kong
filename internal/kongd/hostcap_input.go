//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"strconv"
	"time"
)

// controlContext validates one session + lease pair for control operations.
func (m *HostCapManager) controlContext(subj hostCapSubject, sessionID, leaseID string) (*hostCapSession, *hostCapLease, *APIError) {
	if err := m.authz.Authorize(subj, hostCapActionControl); err != nil {
		return nil, nil, err
	}
	if apiErr := m.requireTrustedHelper(); apiErr != nil {
		return nil, nil, apiErr
	}
	if err := m.env.securityBlock(); err != nil {
		return nil, nil, asAPIError(err)
	}
	m.mu.Lock()
	m.pruneSessionsLocked()
	sess := m.sessions[sessionID]
	if sess == nil || sess.state != hostCapStateConnected {
		m.mu.Unlock()
		m.postStateChange()
		return nil, nil, HostCapAPIError(ErrCodeSessionExpired, "This session has ended.")
	}
	if subj.kind != hostCapSubjectLocalUI && sess.owner.key != subj.key {
		m.mu.Unlock()
		m.postStateChange()
		return nil, nil, HostCapAPIError(ErrCodeInvalidTicket, "This session belongs to another device.")
	}
	if sess.target.Kind != "display" {
		m.mu.Unlock()
		m.postStateChange()
		return nil, nil, HostCapAPIError(ErrCodeTargetReadOnly, "Window sessions are view-only.")
	}
	lease := m.activeLeaseLocked(sessionID, leaseID)
	if lease == nil {
		m.mu.Unlock()
		m.postStateChange()
		return nil, nil, HostCapAPIError(ErrCodeControlLeaseRequired, "Acquire a control lease first.")
	}
	if subj.kind != hostCapSubjectLocalUI && lease.subject.key != subj.key {
		m.mu.Unlock()
		m.postStateChange()
		return nil, nil, HostCapAPIError(ErrCodeControlLeaseRequired, "This control lease belongs to another device.")
	}
	if !m.indicatorShown {
		m.mu.Unlock()
		if err := m.ensureIndicatorShown(HostCapIndicatorSummary{Controllers: []string{subj.label}}); err != nil {
			m.postStateChange()
			return nil, nil, asAPIError(err)
		}
		m.mu.Lock()
		m.pruneSessionsLocked()
		sess = m.sessions[sessionID]
		if sess == nil || sess.state != hostCapStateConnected {
			m.mu.Unlock()
			m.postStateChange()
			return nil, nil, HostCapAPIError(ErrCodeSessionExpired, "This session has ended.")
		}
		lease = m.activeLeaseLocked(sessionID, leaseID)
		if lease == nil {
			m.mu.Unlock()
			m.postStateChange()
			return nil, nil, HostCapAPIError(ErrCodeControlLeaseRequired, "Acquire a control lease first.")
		}
		if subj.kind != hostCapSubjectLocalUI && (sess.owner.key != subj.key || lease.subject.key != subj.key) {
			m.mu.Unlock()
			m.postStateChange()
			return nil, nil, HostCapAPIError(ErrCodeControlLeaseRequired, "This control lease belongs to another device.")
		}
	}
	m.mu.Unlock()
	m.postStateChange()
	return sess, lease, nil
}

// SendInput validates and forwards one batch of synthetic input.
func (m *HostCapManager) SendInput(ctx context.Context, subj hostCapSubject, sessionID, leaseID string, events []HostCapInputEvent) error {
	sess, lease, apiErr := m.controlContext(subj, sessionID, leaseID)
	if apiErr != nil {
		return apiErr
	}
	if len(events) == 0 {
		return nil
	}
	if len(events) > 120 {
		return NewAPIError(ErrCodeBadRequest, 400, "Too many input events in one request.")
	}
	raw, _ := json.Marshal(events)
	if len(raw) > 64<<10 {
		return NewAPIError(ErrCodeBadRequest, 400, "Input batch is larger than 64 KiB.")
	}
	now := m.now()
	m.mu.Lock()
	heldTooMany := !lease.idleAt.IsZero() && now.Sub(lease.idleAt) < time.Second && len(lease.pressedKeys)+len(lease.pressedButtons) > 200
	displayID := sess.target.DisplayID
	m.mu.Unlock()
	if heldTooMany {
		return NewAPIError(ErrCodeConflict, 409, "Too many held inputs.")
	}
	for i := range events {
		e := &events[i]
		switch e.Kind {
		case "mouse_move", "mouse_down", "mouse_up", "scroll":
			if e.DisplayID == 0 {
				e.DisplayID = displayID
			}
			if e.DisplayID != displayID {
				return HostCapAPIError(ErrCodeTargetNotFound, "The input display does not match this session.")
			}
			if e.Kind == "mouse_move" && (e.X < 0 || e.X > 1 || e.Y < 0 || e.Y > 1) {
				return NewAPIError(ErrCodeBadRequest, 400, "Normalized pointer coordinates must be between 0 and 1.")
			}
		case "key_down", "key_up", "text":
			if e.DisplayID == 0 {
				e.DisplayID = displayID
			}
			if e.DisplayID != displayID {
				return HostCapAPIError(ErrCodeTargetNotFound, "The input display does not match this session.")
			}
			if e.HasKeyCode && (e.KeyCode < 0 || e.KeyCode > 255) {
				return NewAPIError(ErrCodeBadRequest, 400, "Key code must be between 0 and 255.")
			}
		default:
			return NewAPIError(ErrCodeBadRequest, 400, "Unsupported input event kind.")
		}
	}
	m.inputMu.Lock()
	defer m.inputMu.Unlock()
	m.mu.Lock()
	curLease := m.leases[leaseID]
	curSess := m.sessions[sessionID]
	if curSess == nil || curSess.state != hostCapStateConnected || curLease == nil || curLease.sessionID != sessionID {
		m.mu.Unlock()
		return HostCapAPIError(ErrCodeControlLeaseRequired, "This control lease is no longer active.")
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
