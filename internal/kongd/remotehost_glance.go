//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"sync/atomic"
	"time"

	"kong/internal/kongproto"
)

// What a phone asks for besides the live picture: small pictures of windows to
// pick one from, where typed text goes, and a cover for a screen that nobody
// sits at.

const (
	remoteHostPreviewWidth    = 360
	remoteHostPreviewMaxWidth = 1024
	// remoteHostPreviewWithin is how long one picture may take. A window that
	// belongs to a stuck app has none.
	remoteHostPreviewWithin = 6 * time.Second
	// remoteHostUnusedAfter is how long the keyboard and the pointer must have
	// been quiet before the computer counts as unused.
	remoteHostUnusedAfter = 5 * time.Minute
)

// remoteHostPreviews numbers the pictures, which the backend tells apart by name.
var remoteHostPreviews atomic.Uint64

type remoteHostTextFieldBackend interface {
	TextField(ctx context.Context, displayID uint32) (kongproto.RemoteHostTextField, error)
}

// remoteHostPresenceBackend tells since when nobody at the computer has touched
// its keyboard or pointer. What Kong sends does not count.
type remoteHostPresenceBackend interface {
	UnusedFor(ctx context.Context) (time.Duration, error)
}

// Preview makes a small picture of a window, or of a whole display.
func (m *RemoteHostManager) Preview(ctx context.Context, subj remoteHostSubject, in kongproto.RemoteHostPreviewInput) (kongproto.RemoteHostPreview, error) {
	var none kongproto.RemoteHostPreview
	if err := m.authz.Authorize(subj, remoteHostActionCapture); err != nil {
		return none, err
	}
	if err := m.env.SecurityBlock(); err != nil {
		return none, err
	}
	width := in.Width
	if width <= 0 {
		width = remoteHostPreviewWidth
	}
	target := kongproto.RemoteHostTarget{Kind: "window", WindowID: in.WindowID}
	if in.WindowID == 0 {
		target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: in.DisplayID}
	}
	frame, err := m.snapshot(ctx, target, min(width, remoteHostPreviewMaxWidth), 0.6)
	if err != nil {
		return none, err
	}
	return kongproto.RemoteHostPreview{JPEG: frame.Data}, nil
}

// snapshot takes one picture.
func (m *RemoteHostManager) snapshot(ctx context.Context, target kongproto.RemoteHostTarget, width int, quality float64) (kongproto.RemoteHostFrame, error) {
	var none kongproto.RemoteHostFrame
	m.mu.Lock()
	backend, closed := m.env.Backend, m.closed
	m.mu.Unlock()
	if closed {
		return none, errRemoteHostClosed
	}
	opts := kongproto.RemoteHostCaptureOptions{
		Target: target, Mode: kongproto.RemoteHostCaptureSnapshot, Codec: kongproto.RemoteHostCodecJPEG,
		MaxWidth: width, FPS: 1, Quality: quality,
	}
	ctx, cancel := context.WithTimeout(ctx, remoteHostPreviewWithin)
	defer cancel()
	for frame, err := range backend.Capture(ctx, "preview-"+strconv.FormatUint(remoteHostPreviews.Add(1), 10), opts, kongproto.RemoteHostStreamLimits{}) {
		if err != nil {
			return none, err
		}
		if len(frame.Data) > 0 {
			return frame, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return none, err
	}
	return none, kongproto.RemoteHostAPIError(kongproto.ErrCodeTargetNotFound, "That has no picture.")
}

// TextField tells whether typed text goes into a text field now, and where its
// next letter shows.
func (m *RemoteHostManager) TextField(ctx context.Context, subj remoteHostSubject, displayID uint32) (kongproto.RemoteHostTextField, error) {
	if err := m.authz.Authorize(subj, remoteHostActionControl); err != nil {
		return kongproto.RemoteHostTextField{}, err
	}
	m.mu.Lock()
	backend, ok := m.env.Backend.(remoteHostTextFieldBackend)
	m.mu.Unlock()
	if !ok {
		return kongproto.RemoteHostTextField{}, kongproto.RemoteHostAPIError(kongproto.ErrCodeRemoteHostUnsupported, "This computer does not tell where text goes.")
	}
	return backend.TextField(ctx, displayID)
}

// CoverIfUnused covers the computer's own screen when nobody sits at it, so
// that no passer-by reads along. A screen in use stays as it is.
func (m *RemoteHostManager) CoverIfUnused(ctx context.Context, subj remoteHostSubject) (kongproto.RemoteHostPrivacyState, error) {
	if err := m.authz.Authorize(subj, remoteHostActionControl); err != nil {
		return kongproto.RemoteHostPrivacyState{}, err
	}
	m.mu.Lock()
	presence, ok := m.env.Backend.(remoteHostPresenceBackend)
	pb := privacyBackendOf(m.env.Backend)
	// The cover goes with the last viewer, so it needs one.
	watched := m.countLivePrivacyViewersLocked() > 0
	m.mu.Unlock()
	if !ok || pb == nil {
		return kongproto.RemoteHostPrivacyState{}, kongproto.RemoteHostAPIError(kongproto.ErrCodeRemoteHostUnsupported, "This computer cannot cover its screen by itself.")
	}
	ps := privacyStateFor(m)
	ps.opMu.Lock()
	now := ps.snapshotLocked(pb)
	ps.opMu.Unlock()
	if now.Mode != kongproto.RemoteHostPrivacyOff || !watched || m.env.IsScreenLocked() {
		return now, nil
	}
	mode := coverMode(now.SupportedModes)
	if mode == "" {
		return now, nil
	}
	unused, err := presence.UnusedFor(ctx)
	if err != nil {
		return now, err
	}
	if unused < remoteHostUnusedAfter {
		return now, nil
	}
	return m.SetPrivacyMode(ctx, subj, mode, nil)
}

// coverMode is the way to cover a screen that disturbs it the least.
func coverMode(supported []kongproto.RemoteHostPrivacyMode) kongproto.RemoteHostPrivacyMode {
	for _, want := range []kongproto.RemoteHostPrivacyMode{kongproto.RemoteHostPrivacyCurtain, kongproto.RemoteHostPrivacyScreenOff} {
		if slices.Contains(supported, want) {
			return want
		}
	}
	return ""
}

func (s *Server) remoteHostWindowPreview(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongproto.RemoteHostPreviewInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if in.WindowID == 0 && in.DisplayID == 0 {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "window_id or display_id is required")
	}
	out, err := s.remoteHost.Preview(ctx, s.remoteHostSubjectOf(p), in)
	if err != nil {
		return nil, asAPIError(err)
	}
	return out, nil
}

func (s *Server) remoteHostTextField(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongproto.RemoteHostTextFieldInput
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
	}
	out, err := s.remoteHost.TextField(ctx, s.remoteHostSubjectOf(p), in.DisplayID)
	if err != nil {
		return nil, asAPIError(err)
	}
	return out, nil
}

func (s *Server) remoteHostPrivacyCoverIfUnused(ctx context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
	out, err := s.remoteHost.CoverIfUnused(ctx, s.remoteHostSubjectOf(p))
	if err != nil {
		return nil, asAPIError(err)
	}
	return s.remoteHost.withCoverEnd(out), nil
}
