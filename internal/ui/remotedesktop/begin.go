package remotedesktop

import (
	"cmp"
	"context"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// captureWish is the stream a session wants, as far as that can be said without
// knowing its host.
type captureWish struct {
	target                kongproto.RemoteHostTarget
	quality               string
	maxFPS                int
	jpeg, mini            bool
	audio, hdr, chroma444 bool
	// replaces is the host's session that this one takes the place of.
	replaces string
}

func (st *remoteDesktopState) captureWish(target kongproto.RemoteHostTarget, snapshot bool) captureWish {
	return captureWish{
		target:    target,
		quality:   cmp.Or(st.quality, rdQualityHigh),
		maxFPS:    remoteDesktopEffectiveMaxFPS(st.decoder.targetFPS),
		jpeg:      st.decoder.preferJPEG || snapshot,
		mini:      st.appLib.miniMonitor.active,
		audio:     st.avDisplay.audioEnabled,
		hdr:       st.avDisplay.hdrEnabled,
		chroma444: st.avDisplay.chroma444Enabled && !st.avDisplay.hdrEnabled,
		replaces:  cmp.Or(st.sessionID, st.leaseInput.lastSessionID),
	}
}

// options is what to ask the host of client for.
func (w captureWish) options(client *kongrpc.Client) kongproto.RemoteHostCaptureOptions {
	opts := remoteDesktopCaptureOptionsForQuality(client, w.target, w.quality, w.maxFPS, w.jpeg)
	opts.Replaces = w.replaces
	live := opts.Mode == kongproto.RemoteHostCaptureLive
	if live && w.mini {
		opts.FPS = rdMiniMonitorFPS
	}
	if !live || w.target.Kind != "display" {
		opts.ShowCursor = true
		return opts
	}
	// The pointer is not part of live pictures of a display: the app draws it
	// itself, at the full rate of its own screen and never twice.
	opts.CaptureAudio = w.audio
	opts.HDR = w.hdr
	opts.Chroma444 = w.chroma444
	return opts
}

// earlyWish is the stream to ask for before the host has told anything about
// itself: what st showed last, or else the host's main display. It is nil if
// st first has to make a display of its own.
func (r *Controller) earlyWish(st *remoteDesktopState) *captureWish {
	if r.startsInAppMode(st) && !st.avDisplay.virtualDisplayOn {
		return nil
	}
	target := st.target
	if !st.targetValid() {
		target = kongproto.RemoteHostTarget{Kind: "display"}
	}
	wish := st.captureWish(target, false)
	return &wish
}

// begunStream is a stream that was asked for. A session is shown sooner when its
// stream is asked for together with what the host is, rather than after it.
type begunStream struct {
	client *kongrpc.Client
	opts   kongproto.RemoteHostCaptureOptions
	done   chan struct{}
	stream *kongrpc.RemoteHostStream
	err    error
	// settled is set once somebody shows the stream or has it ended.
	settled bool
}

const streamStartLimit = 20 * time.Second

func beginStream(client *kongrpc.Client, opts kongproto.RemoteHostCaptureOptions) *begunStream {
	b := &begunStream{client: client, opts: opts, done: make(chan struct{})}
	go func() {
		defer close(b.done)
		ctx, cancel := context.WithTimeout(context.Background(), streamStartLimit)
		defer cancel()
		b.stream, b.err = client.StartHostStream(ctx, opts)
	}()
	return b
}

func (b *begunStream) wait() (*kongrpc.RemoteHostStream, error) {
	<-b.done
	return b.stream, b.err
}

// take reports whether the stream shows what opts ask for, and leaves it to the
// caller then. displays are the host's.
func (b *begunStream) take(client *kongrpc.Client, opts kongproto.RemoteHostCaptureOptions, displays []kongproto.RemoteHostDisplay) bool {
	if b == nil || b.settled || b.client != client {
		return false
	}
	asked := b.opts
	if asked.Target == (kongproto.RemoteHostTarget{Kind: "display"}) {
		main, _ := kongproto.MainRemoteHostDisplay(displays, 0)
		asked.Target.DisplayID = main.ID
	}
	b.settled = asked == opts
	return b.settled
}

// discard ends the stream unless somebody took it.
func (b *begunStream) discard() {
	if b == nil || b.settled {
		return
	}
	b.settled = true
	go func() {
		if stream, err := b.wait(); err == nil {
			endHostStream(b.client, stream)
		}
	}()
}

// endHostStream closes a stream nobody shows, and has the host end its session.
func endHostStream(client *kongrpc.Client, stream *kongrpc.RemoteHostStream) {
	sessionID := stream.Config().SessionID
	_ = stream.Close()
	if client != nil && sessionID != "" {
		_ = client.Call(context.Background(), "remotehost.capture.stop", map[string]any{"session_id": sessionID}, nil)
	}
}
