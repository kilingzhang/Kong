//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"kong/internal/kongproto"
	"kong/internal/transport/remotertp"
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
		return kongproto.RemoteHostStartResult{}, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "target.display_id is required")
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
			if s.state == remoteHostStateClosed {
				continue
			}
			total++
			if s.owner.key == subj.key {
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
		Event: "capture.start", PrincipalKind: subj.kind, DesktopDeviceID: subj.pairedClientID,
		SessionID: session.id, Target: req.Target.Key(), Result: "pending",
	})
	out := kongproto.RemoteHostStartResult{
		SessionID: session.id,
		Ticket:    m.tickets.issue(session.id, subj.key, subj.pairedClientID, subj.authzVersion, now, remoteHostPendingTTL),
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
	wasRemote := s.owner.isPairedDevice()
	hadEmptyLease := m.sessionHasEmptyLeaseLocked(s)
	m.closeSessionLocked(s, "stopped")
	m.audit.Write(kongproto.RemoteHostAuditRecord{
		Event: "capture.stop", PrincipalKind: subj.kind, DesktopDeviceID: subj.pairedClientID,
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
	tok := m.tickets.issue(s.id, subj.key, subj.pairedClientID, subj.authzVersion, now, remoteHostPendingTTL)
	m.mu.Unlock()
	return tok, int(remoteHostPendingTTL / time.Second), nil
}

// ConsumeTicket validates and consumes one media ticket for a session.
func (m *RemoteHostManager) ConsumeTicket(sessionID, ticket string, subj remoteHostSubject) error {
	if !m.tickets.consume(ticket, sessionID, subj.key, subj.pairedClientID, subj.authzVersion, m.now()) {
		return kongproto.RemoteHostAPIError(kongproto.ErrCodeInvalidTicket, "The media ticket is invalid or expired.")
	}
	return nil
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
	if sess.owner.isPairedDevice() && !m.indState.indicatorShown {
		ownerLabel := sess.owner.label
		m.mu.Unlock()
		// Menu bar indicator is best-effort; never drop a remote viewer if the
		// local menu bar UI is unavailable or busy.
		_ = m.ensureIndicatorShown(kongproto.RemoteHostIndicatorSummary{Viewers: []string{ownerLabel}})
		m.mu.Lock()
		sess = m.sessions[s.sessionID]
		if sess == nil || sess.state == remoteHostStateClosed {
			m.mu.Unlock()
			m.syncIndicator()
			return kongproto.RemoteHostAPIError(kongproto.ErrCodeSessionExpired, "This session has ended.")
		}
		if sess.viewer != nil {
			m.mu.Unlock()
			return kongproto.RemoteHostAPIError(kongproto.ErrCodeControlLeaseConflict, "This session already has a media connection.")
		}
		if !sess.expiresAt.IsZero() && !m.now().Before(sess.expiresAt) {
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
	}
	sess.viewer = s
	sess.state = remoteHostStateConnected
	sess.lastActivity = now
	// Connected live sessions never expire while the viewer stays attached.
	sess.expiresAt = time.Time{}
	enc := m.encoders[sess.encoderKey]
	if enc == nil {
		enc = &remoteHostEncoder{
			key:            sess.encoderKey,
			opts:           sess.opts,
			width:          sess.width,
			height:         sess.height,
			subs:           make(map[*remoteHostViewer]struct{}),
			viewerBitrates: make(map[*remoteHostViewer]int),
		}
		m.encoders[sess.encoderKey] = enc
	}
	enc.refs++
	enc.subs[s] = struct{}{}
	needKeyframe := false
	if !enc.started {
		enc.started = true
		ctx, cancel := context.WithCancel(context.Background())
		enc.cancel = cancel
		go m.runCapture(ctx, enc)
	} else if sess.codec.IsVideo() {
		needKeyframe = true
	}
	m.audit.Write(kongproto.RemoteHostAuditRecord{
		Event: "stream.attach", PrincipalKind: sess.owner.kind, DesktopDeviceID: sess.owner.pairedClientID,
		SessionID: sess.id, Target: sess.target.Key(), Result: "ok",
	})
	m.mu.Unlock()
	m.syncIndicator()
	m.reconcilePrivacyOnSessionChange()
	if needKeyframe {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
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
	wasRemote := sess.owner.isPairedDevice() && sess.mode != kongproto.RemoteHostCaptureSnapshot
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
		delete(enc.viewerBitrates, viewer)
		delete(enc.viewerLimits, viewer)
		delete(enc.viewerPrefLimits, viewer)
	}
	enc.refs--
	if enc.refs <= 0 {
		if enc.cancel != nil {
			enc.cancel()
		}
		delete(m.encoders, sess.encoderKey)
		return
	}
	targetBps, targetFPS, targetScale := remoteHostAggregateLimitsLocked(enc)
	if targetBps == 0 && enc.lastBitrate > 0 {
		targetBps = remotertp.RemoteHostBitrateMaxBps
	}
	changedBps := targetBps > 0 && targetBps != enc.lastBitrate
	changedLimit := (targetFPS > 0 && targetFPS != enc.lastMaxFPS) || (targetScale > 0 && targetScale != enc.lastScale)
	if !changedBps && !changedLimit {
		return
	}
	if targetBps > 0 {
		enc.lastBitrate = targetBps
	}
	if changedLimit {
		if targetFPS > 0 {
			enc.lastMaxFPS = targetFPS
		}
		if targetScale > 0 {
			enc.lastScale = targetScale
		}
		enc.lastLimitAt = m.now()
	}
	key := sess.encoderKey
	backend := m.env.Backend
	if targetFPS > 0 && targetScale > 0 {
		if setter, ok := backend.(kongproto.RemoteHostStreamLimitsSetter); ok {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				_ = setter.SetStreamLimits(ctx, key, targetBps, targetFPS, targetScale)
			}()
			return
		}
	}
	if targetBps > 0 {
		if setter, ok := backend.(remoteHostBitrateSetter); ok {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				_ = setter.SetBitrate(ctx, key, targetBps)
			}()
		}
	}
}

func (m *RemoteHostManager) closeSessionLocked(sess *remoteHostSession, reason string) {
	if sess.state == remoteHostStateClosed {
		return
	}
	viewer := sess.viewer
	if viewer != nil {
		viewer.Close(reason)
	}
	sess.viewer = nil
	m.releaseLeaseForSessionLocked(sess, reason)
	if viewer != nil {
		m.dropViewerEncoderLocked(sess, viewer)
	}
	sess.state = remoteHostStateClosed
	delete(m.sessions, sess.id)
	m.tickets.invalidateSession(sess.id)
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
	for {
		if ctx.Err() != nil {
			return
		}
		gotFrame := false
		var captureErr error
		for frame, err := range m.env.Backend.Capture(ctx, enc.key, enc.opts) {
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				captureErr = err
				break
			}
			gotFrame = true
			backoff = 250 * time.Millisecond
			m.mu.Lock()
			if !enc.started {
				m.mu.Unlock()
				return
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
			for _, v := range subs {
				v.SendFrame(frame)
			}
		}
		if ctx.Err() != nil {
			return
		}
		if enc.opts.Mode == kongproto.RemoteHostCaptureSnapshot {
			if captureErr != nil {
				m.mu.Lock()
				for v := range enc.subs {
					if hardErr, ok := remoteHostCaptureErrorIsHard(captureErr); ok {
						v.SendError(hardErr)
					} else {
						v.SendError(kongproto.RemoteHostAPIError(kongproto.ErrCodeTargetNotFound, captureErr.Error()))
					}
				}
				m.mu.Unlock()
			}
			return
		}
		if captureErr != nil {
			if hardErr, ok := remoteHostCaptureErrorIsHard(captureErr); ok {
				m.mu.Lock()
				for v := range enc.subs {
					v.SendError(hardErr)
				}
				m.mu.Unlock()
				return
			}
			if m.logger != nil {
				m.logger.Printf("remotehost capture transient error (retrying in %s): key=%s err=%v", backoff, enc.key, captureErr)
			}
		} else if !gotFrame {
			// Backend ended cleanly without emitting frames (e.g. test fake stream).
			return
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

// SetBitrate adapts the shared encoder's target bitrate in response to GCC
// bandwidth estimation. When multiple viewers share an encoder, the lowest
// active viewer budget wins so slower links are never overwhelmed.
func (m *RemoteHostManager) SetBitrate(ctx context.Context, sessionID string, bps int) error {
	if bps < remotertp.RemoteHostRelayBitrateMinBps {
		bps = remotertp.RemoteHostRelayBitrateMinBps
	}
	if bps > remotertp.RemoteHostBitrateMaxBps {
		bps = remotertp.RemoteHostBitrateMaxBps
	}
	m.mu.Lock()
	sess := m.sessions[sessionID]
	if sess == nil || sess.viewer == nil {
		m.mu.Unlock()
		return nil
	}
	enc := m.encoders[sess.encoderKey]
	if enc == nil {
		m.mu.Unlock()
		return nil
	}
	if enc.viewerBitrates == nil {
		enc.viewerBitrates = make(map[*remoteHostViewer]int)
	}
	enc.viewerBitrates[sess.viewer] = bps
	target := bps
	for _, vBps := range enc.viewerBitrates {
		if vBps > 0 && vBps < target {
			target = vBps
		}
	}
	// Avoid thrashing VideoToolbox for tiny GCC fluctuations (<8%).
	if enc.lastBitrate > 0 {
		diff := target - enc.lastBitrate
		if diff < 0 {
			diff = -diff
		}
		if diff*100 < enc.lastBitrate*8 {
			m.mu.Unlock()
			return nil
		}
	}
	enc.lastBitrate = target
	key := sess.encoderKey
	backend := m.env.Backend
	m.mu.Unlock()

	if setter, ok := backend.(remoteHostBitrateSetter); ok {
		return setter.SetBitrate(ctx, key, target)
	}
	return nil
}

// SetStreamLimits applies GCC+budget bitrate, max FPS, and capture scale limits
// for one session. When multiple viewers share an encoder, each dimension uses
// the conservative minimum across active viewers, debounced by 8% bitrate and 2s
// FPS/scale intervals.
func (m *RemoteHostManager) SetStreamLimits(ctx context.Context, sessionID string, dec remotertp.StreamProtectionDecision) error {
	bps := dec.VideoBitrateBps
	if bps < remotertp.RemoteHostRelayBitrateMinBps {
		bps = remotertp.RemoteHostRelayBitrateMinBps
	}
	if bps > remotertp.RemoteHostBitrateMaxBps {
		bps = remotertp.RemoteHostBitrateMaxBps
	}
	scale := dec.TargetScale
	if scale <= 0 || scale > 1.0 {
		scale = 1.0
	} else if scale < 0.25 {
		scale = 0.25
	}

	m.mu.Lock()
	sess := m.sessions[sessionID]
	if sess == nil || sess.viewer == nil {
		m.mu.Unlock()
		return nil
	}
	enc := m.encoders[sess.encoderKey]
	if enc == nil {
		m.mu.Unlock()
		return nil
	}
	maxFPS := dec.TargetMaxFPS
	if maxFPS <= 0 {
		maxFPS = enc.opts.FPS
		if maxFPS <= 0 {
			maxFPS = 60
		}
	}
	if maxFPS >= 60 && enc.opts.FPS > 60 && dec.CongestionState != "congested" {
		maxFPS = enc.opts.FPS
	} else if enc.opts.FPS > 0 && maxFPS > enc.opts.FPS {
		maxFPS = enc.opts.FPS
	}
	if maxFPS < 5 {
		maxFPS = 5
	}

	if enc.viewerBitrates == nil {
		enc.viewerBitrates = make(map[*remoteHostViewer]int)
	}
	if enc.viewerLimits == nil {
		enc.viewerLimits = make(map[*remoteHostViewer]remoteHostStreamLimit)
	}
	now := m.now()
	committed := remoteHostStreamLimit{bps: bps, maxFPS: maxFPS, scale: scale}
	if prev, hadPrev := enc.viewerLimits[sess.viewer]; hadPrev {
		if !remoteHostBitrateDelta8Pct(prev.bps, bps) && !remoteHostBitrateDelta8Pct(enc.lastBitrate, bps) {
			committed.bps = prev.bps
		}
		if !enc.lastLimitAt.IsZero() && now.Sub(enc.lastLimitAt) < 2*time.Second {
			committed.maxFPS = prev.maxFPS
			committed.scale = prev.scale
		}
	}
	enc.viewerBitrates[sess.viewer] = committed.bps
	enc.viewerLimits[sess.viewer] = committed
	targetBps, targetFPS, targetScale := remoteHostAggregateLimitsLocked(enc)

	bpsChanged := enc.lastBitrate == 0 || (targetBps > 0 && remoteHostBitrateDelta8Pct(enc.lastBitrate, targetBps))
	scaleDiff := targetScale - enc.lastScale
	if scaleDiff < 0 {
		scaleDiff = -scaleDiff
	}
	fpsScaleChanged := enc.lastLimitAt.IsZero() ||
		((targetFPS != enc.lastMaxFPS || scaleDiff >= 0.01) && now.Sub(enc.lastLimitAt) >= 2*time.Second)

	if !bpsChanged && !fpsScaleChanged {
		m.mu.Unlock()
		return nil
	}
	if bpsChanged && targetBps > 0 {
		enc.lastBitrate = targetBps
	}
	if fpsScaleChanged {
		enc.lastMaxFPS = targetFPS
		enc.lastScale = targetScale
		enc.lastLimitAt = now
	}
	applyBps := enc.lastBitrate
	if applyBps == 0 {
		applyBps = targetBps
	}
	applyFPS := enc.lastMaxFPS
	if applyFPS == 0 {
		applyFPS = targetFPS
	}
	applyScale := enc.lastScale
	if applyScale == 0 {
		applyScale = targetScale
	}
	key := sess.encoderKey
	backend := m.env.Backend
	m.mu.Unlock()

	if setter, ok := backend.(kongproto.RemoteHostStreamLimitsSetter); ok {
		return setter.SetStreamLimits(ctx, key, applyBps, applyFPS, applyScale)
	}
	if setter, ok := backend.(remoteHostBitrateSetter); ok && bpsChanged {
		return setter.SetBitrate(ctx, key, applyBps)
	}
	return nil
}

func remoteHostBitrateDelta8Pct(base, next int) bool {
	if base <= 0 {
		return next > 0
	}
	diff := next - base
	if diff < 0 {
		diff = -diff
	}
	return diff*100 >= base*8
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
		Event: "clipboard.set", PrincipalKind: subj.kind, DesktopDeviceID: subj.pairedClientID,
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
		Event: "clipboard.set_image", PrincipalKind: subj.kind, DesktopDeviceID: subj.pairedClientID,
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
