package browser

import (
	"context"
	"encoding/base64"
	"errors"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/remoteview"
)

func (p *RemotePage) bindStream(gen uint64, stream *kongrpc.RemoteHostStream) {
	svc := p.svc
	if svc != nil {
		_ = svc.Reset()
	}
	stream.OnCursorState(func(cs kongproto.RemoteHostCursorState) {
		p.host.PostUIUpdate(func() {
			if gen != p.gen || p.svc == nil {
				return
			}
			_ = p.svc.SetRemoteCursor(cs.X, cs.Y, cs.Shape, cs.Visible)
			if cs.Shape != "" && cs.Shape != p.cursorShape {
				p.cursorShape = cs.Shape
				p.syncInteraction()
			}
		})
	})
	stream.OnClipboard(func(text string) {
		p.host.PostUIUpdate(func() {
			if gen == p.gen && p.clipboardRequested {
				p.clipboardRequested = false
				p.host.WriteClipboard(text)
			}
		})
	})
	stream.OnControlReleased(func(leaseID, reason string) {
		p.host.PostUIUpdate(func() {
			if gen != p.gen || p.leaseID == "" || (leaseID != "" && leaseID != p.leaseID) {
				return
			}
			p.leaseID = ""
			p.syncInteraction()
			if reason == kongproto.RemoteHostReleasePrivacyEscape {
				p.fail(gen, RemoteFailEndedThere, "")
				return
			}
			if reason != "revoked" {
				p.acquireControl(gen)
			}
		})
	})
	go p.readFrames(gen, stream, svc)
}

func (p *RemotePage) readFrames(gen uint64, stream *kongrpc.RemoteHostStream, svc remoteview.Service) {
	var lastCodec, lastConfig string
	var lastW, lastH int
	var lastConfigGen uint64
	configured := false
	misses := 0
	for {
		frame, err := stream.ReadFrame(context.Background())
		if err != nil {
			p.host.PostUIUpdate(func() {
				if gen != p.gen || p.closed {
					return
				}
				// The stream broke: reconnect, keeping the page.
				p.phase = RemoteConnecting
				p.start()
				p.host.InvalidateAllWindows()
			})
			return
		}
		if svc == nil || !frame.Codec.IsVideo() {
			continue
		}
		if cg := stream.ConfigGen(); cg != lastConfigGen || !configured {
			lastConfigGen = cg
			cfg := stream.Config()
			if !configured || cfg.Codec != lastCodec || cfg.Width != lastW || cfg.Height != lastH || cfg.AVCC != lastConfig {
				config, _ := base64.StdEncoding.DecodeString(cfg.AVCC)
				if len(config) == 0 {
					requestKeyframe(stream, true)
					continue
				}
				if err := svc.ConfigureCodec(cfg.Codec, cfg.Width, cfg.Height, config); err != nil {
					configured = false
					requestKeyframe(stream, true)
					continue
				}
				configured = true
				lastCodec, lastW, lastH, lastConfig = cfg.Codec, cfg.Width, cfg.Height, cfg.AVCC
			}
		}
		if err := svc.Decode(frame.Data, frame.Keyframe, frame.PTSMicros); err != nil {
			if errors.Is(err, remoteview.ErrKeyframeRequired) {
				misses++
				requestKeyframe(stream, misses >= 2)
			}
			continue
		}
		misses = 0
	}
}

func requestKeyframe(stream *kongrpc.RemoteHostStream, reliable bool) {
	go func() {
		_ = stream.RequestKeyframe()
		if reliable {
			_ = stream.RequestKeyframeReliable()
		}
	}()
}

func (p *RemotePage) acquireControl(gen uint64) {
	if p.acquiring || p.leaseID != "" || p.client == nil || p.sessionID == "" {
		return
	}
	p.acquiring = true
	client, sessionID := p.client, p.sessionID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		var out struct {
			LeaseID string `json:"lease_id"`
		}
		err := client.Call(ctx, "remotehost.control.acquire", map[string]any{"session_id": sessionID}, &out)
		p.host.PostUIUpdate(func() {
			if gen != p.gen {
				if err == nil && out.LeaseID != "" {
					go func() {
						rctx, rcancel := context.WithTimeout(context.Background(), 3*time.Second)
						defer rcancel()
						_ = client.Call(rctx, "remotehost.control.release", map[string]any{"session_id": sessionID, "lease_id": out.LeaseID}, nil)
					}()
				}
				return
			}
			p.acquiring = false
			if err != nil || out.LeaseID == "" {
				p.fail(gen, RemoteFailControl, errText(err))
				return
			}
			p.leaseID = out.LeaseID
			p.syncInteraction()
			if len(p.pendingInput) > 0 && p.stream != nil {
				p.stream.SendInputAsync(p.leaseID, p.pendingInput)
			}
			p.pendingInput = nil
		})
	}()
}

// handleInput turns the surface's input into events on the virtual display.
// It runs on the UI thread.
func (p *RemotePage) handleInput(act remoteview.InputAction) {
	if p.closed {
		return
	}
	switch act.Kind {
	case "keyboard":
		p.keyboardVisible = act.Active
		return
	case "viewport":
		p.resizeTo(act.ViewWidth, act.ViewHeight)
		return
	case "focus_request":
		if p.svc != nil {
			_ = p.svc.Focus()
		}
		return
	case "clipboard_paste":
		if p.leaseID != "" && p.stream != nil {
			if text := p.host.ReadClipboard(); text != "" {
				_ = p.stream.SetClipboard(p.leaseID, text)
			}
		}
		return
	case "clipboard_copy":
		if stream := p.stream; stream != nil {
			p.afterUI(150*time.Millisecond, func() {
				if p.stream == stream {
					p.clipboardRequested = true
					_ = stream.RequestClipboard()
				}
			})
		}
		return
	}
	if act.Kind == "slide" {
		if !act.Active {
			p.slide = remoteview.Slide{}
		}
		for _, key := range p.slide.Arrows(act.DeltaX, act.DeltaY) {
			for _, kind := range [...]string{"key_down", "key_up"} {
				p.handleInput(remoteview.InputAction{Kind: kind, Key: key})
			}
		}
		return
	}
	ev, ok := inputEvent(act, p.displayID)
	if !ok || p.displayID == 0 {
		return
	}
	if p.leaseID == "" || p.stream == nil {
		if ev.Kind != "mouse_move" && len(p.pendingInput) < 64 {
			p.pendingInput = append(p.pendingInput, ev)
		}
		return
	}
	p.stream.SendInputAsync(p.leaseID, []kongproto.RemoteHostInputEvent{ev})
}

func inputEvent(act remoteview.InputAction, displayID uint32) (kongproto.RemoteHostInputEvent, bool) {
	ev := kongproto.RemoteHostInputEvent{Kind: act.Kind, DisplayID: displayID, Modifiers: act.Modifiers}
	switch act.Kind {
	case "mouse_move", "mouse_down", "mouse_up", "scroll":
		ev.X, ev.Y = act.X, act.Y
		ev.Button, ev.Clicks = act.Button, act.Clicks
		ev.DeltaX, ev.DeltaY = act.DeltaX, act.DeltaY
		ev.Precise, ev.ScrollPhase = act.Precise, act.ScrollPhase
	case "key_down", "key_up":
		ev.Key, ev.HasKeyCode, ev.KeyCode = act.Key, act.HasKeyCode, act.KeyCode
	case "text":
		if act.Text == "" {
			return ev, false
		}
		ev.Text = act.Text
		ev.Modifiers = nil
	default:
		return ev, false
	}
	return ev, true
}
