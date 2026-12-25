//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/kongproto"
	"kong/internal/transport/remotertp"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"
)

// StartCapture creates one viewer session. Resources are attached only when a
// media connection passes its second authentication.
func (m *RemoteHostManager) StartCapture(ctx context.Context, subj remoteHostSubject, req kongproto.RemoteHostCaptureOptions) (kongproto.RemoteHostStartResult, error) {
	if err := m.authz.Authorize(subj, remoteHostActionCapture); err != nil {
		return kongproto.RemoteHostStartResult{}, err
	}
	if apiErr := m.requireTrustedHelper(); apiErr != nil {
		return kongproto.RemoteHostStartResult{}, apiErr
	}
	if err := m.requireViewPolicy(subj); err != nil {
		return kongproto.RemoteHostStartResult{}, err
	}
	if st := m.permissionState(kongproto.RemoteHostPermissionScreenRecording); st != kongproto.RemoteHostPermissionGranted {
		return kongproto.RemoteHostStartResult{}, kongproto.RemoteHostAPIError(kongproto.ErrCodePermissionRequired, "Screen recording is not granted to Kong Server.")
	}
	if err := m.env.SecurityBlock(); err != nil {
		return kongproto.RemoteHostStartResult{}, err
	}
	if m.env.IsScreenLocked() {
		m.mu.Lock()
		autoUnlock := m.settings.AutoUnlockEnabled
		m.mu.Unlock()
		if autoUnlock {
			uCtx, uCancel := context.WithTimeout(ctx, 3*time.Second)
			_, _ = m.TryAutoUnlock(uCtx, subj)
			uCancel()
		}
	}
	req.Target.Kind = strings.ToLower(strings.TrimSpace(req.Target.Kind))
	if req.Target.Kind != "display" && req.Target.Kind != "window" {
		return kongproto.RemoteHostStartResult{}, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "target.kind must be display or window")
	}
	if req.Target.Kind == "display" && req.Target.DisplayID == 0 {
		displays, err := m.env.Backend.Displays(ctx)
		if err != nil {
			return kongproto.RemoteHostStartResult{}, err
		}
		display, ok := kongproto.MainRemoteHostDisplay(displays, 0)
		if !ok {
			return kongproto.RemoteHostStartResult{}, kongproto.RemoteHostAPIError(kongproto.ErrCodeTargetNotFound, "This computer has no display.")
		}
		req.Target.DisplayID = display.ID
	}
	if req.Target.Kind == "window" && req.Target.WindowID == 0 {
		return kongproto.RemoteHostStartResult{}, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "target.window_id is required")
	}
	preset := remoteHostResolvePreset(req.Preset, req.Mode, req.Codec)
	req = remoteHostClampCapture(preset, req)
	key := remoteHostEncoderKey(req)

	m.mu.Lock()
	m.pruneSessionsLocked()
	countSessions := func() (int, int) {
		total, owned := 0, 0
		for _, s := range m.sessions {
			mine := s.owner.key == subj.key
			if s.state == remoteHostStateClosed || mine && s.id == req.Replaces {
				continue
			}
			total++
			if mine {
				owned++
			}
		}
		return total, owned
	}
	reclaimedOld := false
	total, owned := countSessions()
	if owned >= remoteHostMaxPerSubject || total >= remoteHostMaxSessions {
		// Reclaim disconnected reconnecting sessions owned by this subject so
		// rapid reconnects after network drops never hit spurious session_limit.
		var oldest *remoteHostSession
		for _, s := range m.sessions {
			if s.state == remoteHostStateReconnecting && s.owner.key == subj.key {
				if oldest == nil || s.createdAt.Before(oldest.createdAt) {
					oldest = s
				}
			}
		}
		if oldest != nil {
			m.closeSessionLocked(oldest, "replaced")
			reclaimedOld = true
			total, owned = countSessions()
		}
	}
	if owned >= remoteHostMaxPerSubject || total >= remoteHostMaxSessions {
		m.mu.Unlock()
		m.postStateChange()
		return kongproto.RemoteHostStartResult{}, kongproto.RemoteHostAPIError(kongproto.ErrCodeSessionLimit, "Too many active host sessions.")
	}
	reused := false
	for _, existing := range m.sessions {
		if existing.state != remoteHostStateClosed && existing.encoderKey == key {
			reused = true
			break
		}
	}
	now := m.now()
	session := &remoteHostSession{
		id:           "rhs_" + randomHex(12),
		owner:        subj,
		target:       req.Target,
		mode:         req.Mode,
		codec:        req.Codec,
		opts:         req,
		encoderKey:   key,
		width:        req.MaxWidth,
		height:       req.MaxHeight,
		fps:          req.FPS,
		createdAt:    now,
		lastActivity: now,
		state:        remoteHostStatePending,
		expiresAt:    now.Add(remoteHostPendingTTL),
	}
	m.sessions[session.id] = session
	m.audit.Write(kongproto.RemoteHostAuditRecord{
		Event: "capture.start", PrincipalKind: subj.kind, DeviceKey: subj.deviceKey,
		SessionID: session.id, Target: req.Target.Key(), Result: "pending",
	})
	out := kongproto.RemoteHostStartResult{
		SessionID: session.id,
		Ticket:    m.tickets.issue(session.id, subj.key, subj.deviceKey, now, remoteHostPendingTTL),
		TTLSec:    int(remoteHostPendingTTL / time.Second),
		StreamURL: "/api/host/stream?session_id=" + session.id,
		Codec:     req.Codec,
		Width:     req.MaxWidth,
		Height:    req.MaxHeight,
		FPS:       req.FPS,
		Reused:    reused,
		Mode:      req.Mode,
	}
	m.mu.Unlock()
	m.postStateChange()
	if reclaimedOld {
		m.reconcilePrivacyOnSessionChange()
	}
	return out, nil
}

// StopCapture stops one session owned by the subject.
func (m *RemoteHostManager) StopCapture(subj remoteHostSubject, sessionID string) error {
	m.mu.Lock()
	s := m.sessions[sessionID]
	if s == nil || s.state == remoteHostStateClosed {
		m.mu.Unlock()
		return kongproto.RemoteHostAPIError(kongproto.ErrCodeSessionExpired, "This session has ended.")
	}
	if subj.kind != remoteHostSubjectLocalUI && s.owner.key != subj.key {
		m.mu.Unlock()
		return kongproto.RemoteHostAPIError(kongproto.ErrCodeInvalidTicket, "This session belongs to another device.")
	}
	wasRemote := s.owner.isDevice()
	hadEmptyLease := m.sessionHasEmptyLeaseLocked(s)
	m.closeSessionLocked(s, "stopped")
	m.audit.Write(kongproto.RemoteHostAuditRecord{
		Event: "capture.stop", PrincipalKind: subj.kind, DeviceKey: subj.deviceKey,
		SessionID: sessionID, Result: "ok",
	})
	m.mu.Unlock()
	m.postStateChange()
	if hadEmptyLease {
		m.ensureBackendInputReleased()
	}
	m.reconcilePrivacyOnSessionChange()
	m.maybeAutoLockOnDisconnect(wasRemote)
	return nil
}

// CaptureList lists sessions visible to the subject.
func (m *RemoteHostManager) CaptureList(subj remoteHostSubject) ([]kongproto.RemoteHostSessionSummary, error) {
	if err := m.authz.Authorize(subj, remoteHostActionEnumerate); err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.pruneSessionsLocked()
	out := make([]kongproto.RemoteHostSessionSummary, 0, len(m.sessions))
	for _, s := range m.sessions {
		if subj.kind != remoteHostSubjectLocalUI && s.owner.key != subj.key {
			continue
		}
		if s.state == remoteHostStateClosed {
			continue
		}
		out = append(out, remoteHostSessionSummary(s))
	}
	m.mu.Unlock()
	m.postStateChange()
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.Before(out[j].StartedAt) })
	return out, nil
}

func remoteHostSessionSummary(s *remoteHostSession) kongproto.RemoteHostSessionSummary {
	viewers := 0
	if s.viewer != nil {
		viewers = 1
	}
	return kongproto.RemoteHostSessionSummary{
		ID: s.id, Mode: s.mode, Target: s.target, Owner: s.owner.label, Viewers: viewers,
		Codec: s.codec, Width: s.width, Height: s.height, FPS: s.fps,
		StartedAt: s.createdAt, LastActivity: s.lastActivity,
	}
}

// IssueTicket reissues the media ticket inside the reconnect grace window.
func (m *RemoteHostManager) IssueTicket(subj remoteHostSubject, sessionID string) (string, int, error) {
	if err := m.authz.Authorize(subj, remoteHostActionCapture); err != nil {
		return "", 0, err
	}
	now := m.now()
	m.mu.Lock()
	s := m.sessions[sessionID]
	if s == nil || s.state == remoteHostStateClosed {
		m.mu.Unlock()
		return "", 0, kongproto.RemoteHostAPIError(kongproto.ErrCodeSessionExpired, "This session has ended.")
	}
	if s.owner.key != subj.key {
		m.mu.Unlock()
		return "", 0, kongproto.RemoteHostAPIError(kongproto.ErrCodeInvalidTicket, "This session belongs to another device.")
	}
	if s.state == remoteHostStateConnected {
		m.mu.Unlock()
		return "", 0, kongproto.RemoteHostAPIError(kongproto.ErrCodeControlLeaseConflict, "This session already has a media connection.")
	}
	if !now.Before(s.expiresAt) {
		m.closeSessionLocked(s, "expired")
		m.mu.Unlock()
		m.postStateChange()
		return "", 0, kongproto.RemoteHostAPIError(kongproto.ErrCodeSessionExpired, "This session has ended.")
	}
	tok := m.tickets.issue(s.id, subj.key, subj.deviceKey, now, remoteHostPendingTTL)
	m.mu.Unlock()
	return tok, int(remoteHostPendingTTL / time.Second), nil
}

// ConsumeTicket validates and consumes one media ticket for a session.
func (m *RemoteHostManager) ConsumeTicket(sessionID, ticket string, subj remoteHostSubject) error {
	if !m.tickets.consume(ticket, sessionID, subj.key, subj.deviceKey, m.now()) {
		return kongproto.RemoteHostAPIError(kongproto.ErrCodeInvalidTicket, "The media ticket is invalid or expired.")
	}
	return nil
}

// sessionForStream returns the session a media stream asks for: a new one that
// the request itself describes, so that the first picture needs one round trip,
// or one with a ticket.
func (m *RemoteHostManager) sessionForStream(ctx context.Context, q url.Values, subj remoteHostSubject) (sessionID, replaces string, err error) {
	if start := q.Get("start"); start != "" {
		var opts kongproto.RemoteHostCaptureOptions
		if err := json.Unmarshal([]byte(start), &opts); err != nil {
			return "", "", kongproto.NewAPIError(kongproto.ErrCodeBadRequest, http.StatusBadRequest, err.Error())
		}
		res, err := m.StartCapture(ctx, subj, opts)
		if err != nil {
			return "", opts.Replaces, err
		}
		return res.SessionID, opts.Replaces, m.ConsumeTicket(res.SessionID, res.Ticket, subj)
	}
	sessionID = strings.TrimSpace(q.Get("session_id"))
	return sessionID, "", m.ConsumeTicket(sessionID, strings.TrimSpace(q.Get("ticket")), subj)
}

// AttachViewer connects one authenticated viewer to a session. It starts the
// shared capture pipeline when this is the first viewer for that encoder.
func (m *RemoteHostManager) AttachViewer(s *remoteHostViewer) error {
	now := m.now()
	m.mu.Lock()
	sess := m.sessions[s.sessionID]
	if sess == nil || sess.state == remoteHostStateClosed {
		m.mu.Unlock()
		return kongproto.RemoteHostAPIError(kongproto.ErrCodeSessionExpired, "This session has ended.")
	}
	if sess.viewer != nil {
		m.mu.Unlock()
		return kongproto.RemoteHostAPIError(kongproto.ErrCodeControlLeaseConflict, "This session already has a media connection.")
	}
	if !sess.expiresAt.IsZero() && !now.Before(sess.expiresAt) {
		m.closeSessionLocked(sess, "expired")
		m.mu.Unlock()
		m.postStateChange()
		return kongproto.RemoteHostAPIError(kongproto.ErrCodeSessionExpired, "This session has ended.")
	}
	if err := m.env.SecurityBlock(); err != nil {
		m.closeSessionLocked(sess, "security")
		m.mu.Unlock()
		m.postStateChange()
		return err
	}
	sess.viewer = s
	sess.state = remoteHostStateConnected
	sess.lastActivity = now
	// Connected live sessions never expire while the viewer stays attached.
	sess.expiresAt = time.Time{}
	enc := m.encoders[sess.encoderKey]
	if enc == nil {
		enc = &remoteHostEncoder{
			key:    sess.encoderKey,
			opts:   sess.opts,
			width:  sess.width,
			height: sess.height,
			subs:   make(map[*remoteHostViewer]struct{}),
		}
		m.encoders[sess.encoderKey] = enc
	}
	enc.refs++
	enc.subs[s] = struct{}{}
	if s.rtp != nil {
		enc.setRoadLocked(s, s.rtp.Limits())
	}
	joined := enc.started && sess.codec.IsVideo()
	if !enc.started {
		enc.started = true
		// The capture begins with these, so a viewer that joins before it runs
		// has nothing to tell the encoder.
		enc.applied = enc.limitsLocked()
		ctx, cancel := context.WithCancel(context.Background())
		enc.cancel = cancel
		go m.runCapture(ctx, enc)
	}
	m.audit.Write(kongproto.RemoteHostAuditRecord{
		Event: "stream.attach", PrincipalKind: sess.owner.kind, DeviceKey: sess.owner.deviceKey,
		SessionID: sess.id, Target: sess.target.Key(), Result: "ok",
	})
	m.mu.Unlock()
	m.updateIndicator()
	m.reconcilePrivacyOnSessionChange()
	if joined {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = m.pushLimits(ctx, enc)
			_ = m.RequestKeyframe(ctx, s.sessionID)
		}()
	}
	return nil
}

// DetachViewer removes one viewer and enters the reconnect grace window for a
// live session.
func (m *RemoteHostManager) DetachViewer(s *remoteHostViewer) {
	m.mu.Lock()
	sess := m.sessions[s.sessionID]
	if sess == nil || sess.viewer != s {
		m.mu.Unlock()
		return
	}
	viewer := sess.viewer
	sess.viewer = nil
	hadEmptyLease := m.sessionHasEmptyLeaseLocked(sess)
	m.releaseLeaseForSessionLocked(sess, "disconnected")
	m.dropViewerEncoderLocked(sess, viewer)
	if sess.mode == kongproto.RemoteHostCaptureSnapshot {
		sess.state = remoteHostStateClosed
		delete(m.sessions, sess.id)
	} else {
		sess.state = remoteHostStateReconnecting
		sess.expiresAt = m.now().Add(remoteHostReconnectGrace)
	}
	wasRemote := sess.owner.isDevice() && sess.mode != kongproto.RemoteHostCaptureSnapshot
	m.mu.Unlock()
	m.postStateChange()
	if hadEmptyLease {
		m.ensureBackendInputReleased()
	}
	m.reconcilePrivacyOnSessionChange()
	m.maybeAutoLockOnDisconnect(wasRemote)
}

func (m *RemoteHostManager) dropViewerEncoderLocked(sess *remoteHostSession, viewer *remoteHostViewer) {
	enc := m.encoders[sess.encoderKey]
	if enc == nil {
		return
	}
	if viewer != nil {
		delete(enc.subs, viewer)
		delete(enc.viewerLimits, viewer)
		delete(enc.viewerPrefLimits, viewer)
		delete(enc.holds, viewer)
	}
	enc.refs--
	if enc.refs <= 0 {
		if enc.cancel != nil {
			enc.cancel()
		}
		delete(m.encoders, sess.encoderKey)
		return
	}
	// A slow viewer that leaves gives the others their quality back.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = m.pushLimits(ctx, enc)
	}()
}

func (m *RemoteHostManager) detachAndRemoveSessionLocked(sess *remoteHostSession, reason string) *remoteHostViewer {
	if sess.state == remoteHostStateClosed {
		return nil
	}
	viewer := sess.viewer
	sess.viewer = nil
	m.releaseLeaseForSessionLocked(sess, reason)
	if viewer != nil {
		m.dropViewerEncoderLocked(sess, viewer)
	}
	sess.state = remoteHostStateClosed
	delete(m.sessions, sess.id)
	m.tickets.invalidateSession(sess.id)
	return viewer
}

func (m *RemoteHostManager) closeSessionLocked(sess *remoteHostSession, reason string) {
	if viewer := m.detachAndRemoveSessionLocked(sess, reason); viewer != nil {
		viewer.Close(reason)
	}
}

func (m *RemoteHostManager) pruneSessionsLocked() bool {
	now := m.now()
	changed := false
	for _, s := range m.sessions {
		if s.state == remoteHostStateClosed {
			delete(m.sessions, s.id)
			changed = true
			continue
		}
		if !s.expiresAt.IsZero() && !now.Before(s.expiresAt) {
			m.closeSessionLocked(s, "expired")
			changed = true
		}
	}
	// Never revoke a control lease while its viewer is actively connected; only
	// reap orphaned leases whose session is gone or disconnected past idle TTL.
	for _, lease := range m.leases {
		if sess := m.sessions[lease.sessionID]; sess != nil && sess.state == remoteHostStateConnected && sess.viewer != nil {
			continue
		}
		if !now.Before(lease.idleAt.Add(remoteHostLeaseIdle)) {
			m.releaseLeaseLocked(lease, "idle")
			changed = true
		}
	}
	return changed
}

// Reap drops expired sessions and idle leases. The server's periodic tick uses
// it so state converges even when no remoteHost call arrives.
func (m *RemoteHostManager) Reap() {
	if m == nil {
		return
	}
	m.mu.Lock()
	changed := m.pruneSessionsLocked()
	m.mu.Unlock()
	if changed {
		m.postStateChange()
		m.reconcilePrivacyOnSessionChange()
	} else {
		m.dropOrphanVirtualDisplay()
	}
}

func remoteHostCaptureErrorIsHard(err error) (*kongproto.APIError, bool) {
	var apiErr *kongproto.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Code {
		case kongproto.ErrCodePermissionRequired, kongproto.ErrCodePermissionDenied, kongproto.ErrCodeRemoteHostUnsupported:
			return apiErr, true
		}
	}
	return nil, false
}

func remoteHostCaptureErrorIsTargetNotFound(err error) bool {
	var apiErr *kongproto.APIError
	return errors.As(err, &apiErr) && apiErr.Code == kongproto.ErrCodeTargetNotFound
}

func (m *RemoteHostManager) failEncoderSubscribers(enc *remoteHostEncoder, apiErr *kongproto.APIError, closeReason string) {
	if enc == nil || apiErr == nil {
		return
	}
	m.mu.Lock()
	subs := make([]*remoteHostViewer, 0, len(enc.subs))
	for v := range enc.subs {
		subs = append(subs, v)
	}
	m.mu.Unlock()
	for _, v := range subs {
		v.SendError(apiErr)
	}
	if closeReason == "" {
		return
	}
	var closedViewers []*remoteHostViewer
	m.mu.Lock()
	for _, v := range subs {
		if sess := m.sessions[v.sessionID]; sess != nil && sess.viewer == v {
			if detached := m.detachAndRemoveSessionLocked(sess, closeReason); detached != nil {
				closedViewers = append(closedViewers, detached)
			}
		}
	}
	m.mu.Unlock()
	if len(closedViewers) > 0 {
		for _, v := range closedViewers {
			v.closeAfterError()
		}
		m.postStateChange()
		m.reconcilePrivacyOnSessionChange()
	}
}

const remoteHostDisplayNotFoundLimit = 4

// runCapture consumes the native backend and fans frames out to viewers.
// For live streams, transient capture interruptions (display sleep/wake,
// resolution change, monitor hotplug, WindowServer reconfiguration) are
// transparently retried in place so viewer streams and control leases stay
// uninterrupted.
func (m *RemoteHostManager) runCapture(ctx context.Context, enc *remoteHostEncoder) {
	defer func() {
		m.mu.Lock()
		enc.started = false
		m.mu.Unlock()
	}()
	backoff := 250 * time.Millisecond
	notFoundStreak := 0
	for {
		if ctx.Err() != nil {
			return
		}
		gotFrame := false
		var captureErr error
		m.mu.Lock()
		limits := enc.limitsLocked()
		enc.applied = limits
		m.mu.Unlock()
		for frame, err := range m.env.Backend.Capture(ctx, enc.key, enc.opts, limits) {
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				captureErr = err
				break
			}
			first := !gotFrame
			gotFrame = true
			notFoundStreak = 0
			backoff = 250 * time.Millisecond
			m.mu.Lock()
			if !enc.started {
				m.mu.Unlock()
				return
			}
			if first {
				// What it was told while it was being made may have come too early.
				enc.missed = enc.applied != limits
			}
			if len(frame.AVCC) > 0 {
				enc.avcc = append([]byte(nil), frame.AVCC...)
			} else if frame.Codec.IsVideo() && frame.Keyframe && len(enc.avcc) > 0 {
				frame.AVCC = append([]byte(nil), enc.avcc...)
			}
			if frame.Width > 0 && frame.Height > 0 {
				enc.width, enc.height = frame.Width, frame.Height
			}
			subs := make([]*remoteHostViewer, 0, len(enc.subs))
			for v := range enc.subs {
				subs = append(subs, v)
			}
			m.mu.Unlock()
			if first {
				limitsCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				_ = m.pushLimits(limitsCtx, enc)
				cancel()
			}
			for _, v := range subs {
				v.SendFrame(frame)
			}
		}
		if ctx.Err() != nil {
			return
		}
		if enc.opts.Mode == kongproto.RemoteHostCaptureSnapshot {
			if captureErr != nil {
				apiErr, hard := remoteHostCaptureErrorIsHard(captureErr)
				if !hard {
					apiErr = kongproto.RemoteHostAPIError(kongproto.ErrCodeTargetNotFound, captureErr.Error())
				}
				m.mu.Lock()
				subs := slices.Collect(maps.Keys(enc.subs))
				m.mu.Unlock()
				for _, v := range subs {
					v.SendError(apiErr)
				}
			}
			return
		}
		if captureErr != nil {
			if hardErr, ok := remoteHostCaptureErrorIsHard(captureErr); ok {
				m.failEncoderSubscribers(enc, hardErr, "capture_error")
				return
			}
			if enc.opts.Target.Kind == "display" && remoteHostCaptureErrorIsTargetNotFound(captureErr) {
				notFoundStreak++
				if notFoundStreak >= remoteHostDisplayNotFoundLimit {
					m.failEncoderSubscribers(enc, kongproto.RemoteHostAPIError(kongproto.ErrCodeTargetNotFound, captureErr.Error()), "target_not_found")
					return
				}
			} else {
				notFoundStreak = 0
			}
			if m.logger != nil {
				m.logger.Printf("remotehost capture transient error (retrying in %s): key=%s err=%v", backoff, enc.key, captureErr)
			}
		} else if !gotFrame {
			// Backend ended cleanly without emitting frames (e.g. test fake stream).
			return
		} else {
			notFoundStreak = 0
		}
		m.mu.Lock()
		hasSubs := enc.started && len(enc.subs) > 0
		m.mu.Unlock()
		if !hasSubs {
			return
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if backoff < time.Second {
			backoff *= 2
			if backoff > time.Second {
				backoff = time.Second
			}
		}
	}
}

// EncoderConfig returns the current codec configuration for a session.
func (m *RemoteHostManager) EncoderConfig(sessionID string) (remotertp.RemoteHostStreamConfigMessage, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess := m.sessions[sessionID]
	if sess == nil {
		return remotertp.RemoteHostStreamConfigMessage{}, false
	}
	width, height := sess.width, sess.height
	var avcc []byte
	if enc := m.encoders[sess.encoderKey]; enc != nil {
		if enc.width > 0 && enc.height > 0 {
			width, height = enc.width, enc.height
		}
		if len(enc.avcc) > 0 {
			avcc = enc.avcc
		}
	}
	cfg := remotertp.NewRemoteHostStreamConfig(sessionID, sess.codec, width, height, sess.fps, avcc, "")
	cfg.DisplayID = sess.target.DisplayID
	return cfg, true
}

// RequestKeyframe asks the shared encoder for an IDR.
func (m *RemoteHostManager) RequestKeyframe(ctx context.Context, sessionID string) error {
	m.mu.Lock()
	sess := m.sessions[sessionID]
	if sess == nil {
		m.mu.Unlock()
		return kongproto.RemoteHostAPIError(kongproto.ErrCodeSessionExpired, "This session has ended.")
	}
	key := sess.encoderKey
	m.mu.Unlock()
	return m.env.Backend.RequestKeyframe(ctx, key)
}

// encoderKeyForSession returns the shared native encoder behind a session.
func (m *RemoteHostManager) encoderKeyForSession(sessionID string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess := m.sessions[sessionID]
	if sess == nil || sess.encoderKey == "" {
		return "", false
	}
	return sess.encoderKey, true
}

func (m *RemoteHostManager) sessionHasEmptyLeaseLocked(sess *remoteHostSession) bool {
	if sess == nil || sess.leaseID == "" {
		return false
	}
	lease := m.leases[sess.leaseID]
	return lease == nil || (len(lease.pressedKeys) == 0 && len(lease.pressedButtons) == 0)
}

func (m *RemoteHostManager) ensureBackendInputReleased() {
	m.inputMu.Lock()
	defer m.inputMu.Unlock()
	m.mu.Lock()
	backend := m.env.Backend
	m.mu.Unlock()
	if releaser, ok := backend.(interface{ ReleaseInput() error }); ok {
		_ = releaser.ReleaseInput()
	}
}

// GetClipboard reads the host pasteboard text for an authenticated viewer
// session when the host pasteboard changeCount has advanced.
func (m *RemoteHostManager) GetClipboard(ctx context.Context, subj remoteHostSubject, sessionID string, lastChangeCount int64) (kongproto.RemoteHostClipboardSnapshot, error) {
	if err := m.env.SecurityBlock(); err != nil {
		return kongproto.RemoteHostClipboardSnapshot{}, err
	}
	m.mu.Lock()
	sess := m.sessions[sessionID]
	if sess == nil || sess.state != remoteHostStateConnected || sess.viewer == nil || sess.owner.key != subj.key {
		m.mu.Unlock()
		return kongproto.RemoteHostClipboardSnapshot{}, kongproto.RemoteHostAPIError(kongproto.ErrCodeSessionExpired, "This session is not connected.")
	}
	backend := m.env.Backend
	m.mu.Unlock()
	cb, ok := backend.(remoteHostClipboardBackend)
	if !ok {
		return kongproto.RemoteHostClipboardSnapshot{}, nil
	}
	return cb.GetClipboard(ctx, lastChangeCount)
}

// SetClipboard writes UTF-8 text to the host pasteboard. It requires an active
// control lease on the session and never logs the clipboard contents.
func (m *RemoteHostManager) SetClipboard(ctx context.Context, subj remoteHostSubject, sessionID, leaseID, text string) error {
	if err := m.authz.Authorize(subj, remoteHostActionControl); err != nil {
		return err
	}
	if err := m.env.SecurityBlock(); err != nil {
		return err
	}
	m.mu.Lock()
	lease := m.activeLeaseLocked(sessionID, leaseID)
	if lease == nil || lease.subject.key != subj.key {
		m.mu.Unlock()
		return kongproto.RemoteHostAPIError(kongproto.ErrCodeControlLeaseRequired, "Take control before sending clipboard text.")
	}
	lease.idleAt = m.now()
	backend := m.env.Backend
	m.audit.Write(kongproto.RemoteHostAuditRecord{
		Event: "clipboard.set", PrincipalKind: subj.kind, DeviceKey: subj.deviceKey,
		SessionID: sessionID, Result: "ok",
	})
	m.mu.Unlock()
	cb, ok := backend.(remoteHostClipboardBackend)
	if !ok {
		return nil
	}
	if len(text) > 262_144 {
		text = text[:262_144]
	}
	return cb.SetClipboard(ctx, text)
}

// SetClipboardImage writes a PNG image (<= 4 MiB) to the host pasteboard under
// an active control lease.
func (m *RemoteHostManager) SetClipboardImage(ctx context.Context, subj remoteHostSubject, sessionID, leaseID string, png []byte) error {
	if err := m.authz.Authorize(subj, remoteHostActionControl); err != nil {
		return err
	}
	if err := m.env.SecurityBlock(); err != nil {
		return err
	}
	if len(png) == 0 || len(png) > 4<<20 {
		return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "Clipboard image must be between 1 byte and 4 MiB.")
	}
	m.mu.Lock()
	lease := m.activeLeaseLocked(sessionID, leaseID)
	if lease == nil || lease.subject.key != subj.key {
		m.mu.Unlock()
		return kongproto.RemoteHostAPIError(kongproto.ErrCodeControlLeaseRequired, "Take control before sending clipboard image.")
	}
	lease.idleAt = m.now()
	backend := m.env.Backend
	m.audit.Write(kongproto.RemoteHostAuditRecord{
		Event: "clipboard.set_image", PrincipalKind: subj.kind, DeviceKey: subj.deviceKey,
		SessionID: sessionID, Result: "ok",
	})
	m.mu.Unlock()
	cb, ok := backend.(remoteHostClipboardImageBackend)
	if !ok {
		return nil
	}
	return cb.SetClipboardImage(ctx, png)
}

// CursorShape returns the normalized host cursor shape for an active viewer.
func (m *RemoteHostManager) CursorShape(ctx context.Context, sessionID string) (string, error) {
	m.mu.Lock()
	sess := m.sessions[sessionID]
	if sess == nil || sess.state != remoteHostStateConnected || sess.viewer == nil {
		m.mu.Unlock()
		return "", nil
	}
	backend := m.env.Backend
	m.mu.Unlock()
	cb, ok := backend.(remoteHostCursorBackend)
	if !ok {
		return "", nil
	}
	return cb.CursorShape(ctx)
}

// CursorState returns the normalized host cursor shape and 0..1 coordinates on
// the session's display.
func (m *RemoteHostManager) CursorState(ctx context.Context, sessionID string) (kongproto.RemoteHostCursorState, error) {
	m.mu.Lock()
	sess := m.sessions[sessionID]
	if sess == nil || sess.state != remoteHostStateConnected || sess.viewer == nil {
		m.mu.Unlock()
		return kongproto.RemoteHostCursorState{}, nil
	}
	displayID := sess.target.DisplayID
	backend := m.env.Backend
	m.mu.Unlock()
	if cb, ok := backend.(remoteHostCursorStateBackend); ok {
		return cb.CursorState(ctx, displayID)
	}
	if cb, ok := backend.(remoteHostCursorBackend); ok {
		shape, err := cb.CursorShape(ctx)
		return kongproto.RemoteHostCursorState{Shape: shape}, err
	}
	return kongproto.RemoteHostCursorState{}, nil
}
