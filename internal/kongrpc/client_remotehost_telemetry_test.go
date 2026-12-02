package kongrpc

import (
	"bufio"
	"encoding/json"
	"kong/internal/kongproto"
	"kong/internal/transport/remotertp"
	"net"
	"testing"
	"time"
)

func TestRemoteHostStreamTelemetryPiggybackAndNetworkStats(t *testing.T) {
	cConn, sConn := net.Pipe()
	defer cConn.Close()
	defer sConn.Close()

	cWS := NewWSConn(cConn, bufio.NewReader(cConn), true, kongproto.RemoteHostProtocol, false, 1<<20, kongproto.Principal{})
	sWS := NewWSConn(sConn, bufio.NewReader(sConn), false, kongproto.RemoteHostProtocol, false, 1<<20, kongproto.Principal{})

	stream := &RemoteHostStream{
		ws:        cWS,
		sessionID: "sess-tel-client",
		reasm:     remotertp.NewRemoteHostFrameReassembler("sess-tel-client"),
		frames:    make(chan kongproto.RemoteHostFrame, 4),
		done:      make(chan struct{}),
		inputSender: RemoteHostInputSender{
			inputWake: make(chan struct{}, 1),
		},
	}
	go stream.wsReadLoop()
	defer stream.Close()

	pongSeen := make(chan struct{}, 4)
	stream.OnPong(func(int64) {
		select {
		case pongSeen <- struct{}{}:
		default:
		}
	})

	// Server handler echoing pong, attaching telemetry only when ping asks for it.
	doneSrv := make(chan struct{})
	go func() {
		defer close(doneSrv)
		for {
			_, raw, err := sWS.ReadMessage()
			if err != nil {
				return
			}
			var ping struct {
				Type      string `json:"type"`
				SessionID string `json:"session_id"`
				T         int64  `json:"t"`
				Telemetry bool   `json:"telemetry"`
			}
			if json.Unmarshal(raw, &ping) != nil {
				continue
			}
			pong := map[string]any{
				"type":       "stream.pong",
				"session_id": ping.SessionID,
				"t":          ping.T,
			}
			if ping.Telemetry {
				pong["telemetry"] = kongproto.RemoteHostStreamTelemetry{
					CaptureDelayUs:   1100,
					EncodeDelayUs:    3200,
					PacerDelayUs:     450,
					SenderLossPct:    1.25,
					FECOverheadPct:   15.0,
					TargetBitrateBps: 4_200_000,
					TargetFPS:        60,
					TargetScale:      1.0,
					CongestionState:  "normal",
				}
			}
			out, _ := json.Marshal(pong)
			_ = sWS.WriteText(out)
		}
	}()

	// HUD off: standard Ping sends no telemetry request and ServerTelemetry remains empty.
	if err := stream.Ping(time.Now().UnixMilli()); err != nil {
		t.Fatalf("Ping(off): %v", err)
	}
	select {
	case <-pongSeen:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for pong (HUD off)")
	}
	if tel := stream.ServerTelemetry(); tel.TargetBitrateBps != 0 {
		t.Fatalf("expected empty telemetry when disabled, got %+v", tel)
	}

	// HUD on via SetTelemetryEnabled: Ping carries telemetry flag and ServerTelemetry updates.
	stream.SetTelemetryEnabled(true)
	if err := stream.Ping(time.Now().UnixMilli()); err != nil {
		t.Fatalf("Ping(on): %v", err)
	}
	select {
	case <-pongSeen:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for pong (HUD on)")
	}
	tel := stream.ServerTelemetry()
	if tel.CaptureDelayUs != 1100 || tel.EncodeDelayUs != 3200 || tel.PacerDelayUs != 450 ||
		tel.TargetBitrateBps != 4_200_000 || tel.TargetFPS != 60 || tel.FECOverheadPct != 15.0 {
		t.Fatalf("unexpected ServerTelemetry: %+v", tel)
	}

	// NetworkStats stays safe when RTP receiver is nil.
	if ns := stream.NetworkStats(); ns.WindowPackets != 0 {
		t.Fatalf("expected empty NetworkStats without RTP receiver, got %+v", ns)
	}
}

func TestRemoteHostStreamSetStreamLimitsControlMessage(t *testing.T) {
	cConn, sConn := net.Pipe()
	defer cConn.Close()
	defer sConn.Close()

	cWS := NewWSConn(cConn, bufio.NewReader(cConn), true, kongproto.RemoteHostProtocol, false, 1<<20, kongproto.Principal{})
	sWS := NewWSConn(sConn, bufio.NewReader(sConn), false, kongproto.RemoteHostProtocol, false, 1<<20, kongproto.Principal{})

	stream := &RemoteHostStream{
		ws:        cWS,
		sessionID: "sess-lim-client",
		reasm:     remotertp.NewRemoteHostFrameReassembler("sess-lim-client"),
		frames:    make(chan kongproto.RemoteHostFrame, 4),
		done:      make(chan struct{}),
		inputSender: RemoteHostInputSender{
			inputWake: make(chan struct{}, 1),
		},
	}
	defer stream.Close()

	msgCh := make(chan map[string]any, 1)
	go func() {
		_, raw, err := sWS.ReadMessage()
		if err != nil {
			return
		}
		var m map[string]any
		if json.Unmarshal(raw, &m) == nil {
			msgCh <- m
		}
	}()

	if err := stream.SetStreamLimits(5, 1_200_000, 0.5); err != nil {
		t.Fatalf("SetStreamLimits: %v", err)
	}
	select {
	case m := <-msgCh:
		if m["type"] != "stream.limits" || m["session_id"] != "sess-lim-client" ||
			m["max_fps"] != float64(5) || m["max_bitrate_bps"] != float64(1_200_000) || m["scale"] != 0.5 {
			t.Fatalf("unexpected stream.limits message: %+v", m)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for stream.limits message")
	}
}
