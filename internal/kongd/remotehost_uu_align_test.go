package kongd

import (
	"context"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/remotertp"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestRemoteHostAudioDatagramAndJitterBuffer(t *testing.T) {
	jb := remotertp.NewRemoteHostAudioJitterBuffer()
	if ok, gap := jb.Accept(100_000); !ok || gap != 0 {
		t.Fatalf("first audio packet failed: ok=%v gap=%d", ok, gap)
	}
	if ok, _ := jb.Accept(100_000); ok {
		t.Fatal("duplicate PTS should be dropped")
	}
	if ok, _ := jb.Accept(80_000); ok {
		t.Fatal("stale out-of-order PTS should be dropped")
	}
	// Jump 100ms ahead (~4 missing 21.3ms AAC frames).
	if ok, gap := jb.Accept(200_000); !ok || gap < 3 {
		t.Fatalf("expected forward jump to report gap >= 3 frames, got ok=%v gap=%d", ok, gap)
	}
	rx, stale, gaps := jb.Stats()
	if rx != 2 || stale != 2 || gaps < 3 {
		t.Fatalf("unexpected jitter stats: rx=%d stale=%d gaps=%d", rx, stale, gaps)
	}

	// End-to-end audio datagram delivery through a link's datagram hub -> remoteHostRTPReceiver.
	aToB := make(chan []byte, 32)
	bToA := make(chan []byte, 32)
	hubA := meshconn.NewDatagramHub(newFakeAlignDgramConn(aToB, bToA))
	hubB := meshconn.NewDatagramHub(newFakeAlignDgramConn(bToA, aToB))
	defer hubA.Close()
	defer hubB.Close()

	gotAudio := make(chan int64, 4)
	recv, err := remotertp.NewRemoteHostRTPReceiver(remotertp.RemoteHostRTPReceiverConfig{
		Hub:        hubB,
		SessionTag: 0x1234,
		SSRC:       0x9999,
		OnAudio: func(data []byte, ptsMicros int64) {
			if len(data) > 0 {
				gotAudio <- ptsMicros
			}
		},
	})
	if err != nil {
		t.Fatalf("newRemoteHostRTPReceiver: %v", err)
	}
	defer recv.Close()

	sender, err := remotertp.NewRemoteHostRTPSender(remotertp.RemoteHostRTPSenderConfig{
		Hub:        hubA,
		SessionTag: 0x1234,
		SSRC:       0x9999,
	})
	if err != nil {
		t.Fatalf("newRemoteHostRTPSender: %v", err)
	}
	defer sender.Close()

	if err := sender.SendAudio(kongproto.RemoteHostFrame{
		Codec:     kongproto.RemoteHostCodecAAC,
		Width:     48_000,
		Height:    2,
		PTSMicros: 42_000,
		Data:      []byte{0xaa, 0xbb, 0xcc, 0xdd},
	}); err != nil {
		t.Fatalf("SendAudio: %v", err)
	}
	select {
	case pts := <-gotAudio:
		if pts != 42_000 {
			t.Fatalf("got audio pts %d, want 42000", pts)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for QUIC audio datagram")
	}
}

func TestRemoteHostCompatPolicyRules(t *testing.T) {
	pol := DefaultRemoteHostCompatPolicy()
	baseOpts := kongproto.RemoteHostCaptureOptions{
		Codec:     kongproto.RemoteHostCodecHEVC,
		Chroma444: true,
		HDR:       true,
		MaxWidth:  3840,
		MaxHeight: 2160,
		FPS:       120,
	}

	// Legacy Windows GTX 970 -> HEVC & 4:4:4 disabled -> falls back to H.264.
	win970 := pol.Apply(baseOpts, RemoteHostDeviceProfile{
		Role: "controller", Platform: "windows", GPU: "NVIDIA GeForce GTX 970",
	})
	if win970.Codec != kongproto.RemoteHostCodecH264 || win970.Chroma444 {
		t.Fatalf("GTX 970 should disable HEVC and 4:4:4, got %+v", win970)
	}

	// Lenovo TB371FC Android tablet -> capped to 1920x1200@60.
	tab := pol.Apply(baseOpts, RemoteHostDeviceProfile{
		Role: "controller", Platform: "android", Brand: "Lenovo", Model: "TB371FC",
	})
	if tab.MaxWidth != 1920 || tab.MaxHeight != 1200 || tab.FPS != 60 {
		t.Fatalf("Lenovo TB371FC cap not applied: %+v", tab)
	}

	// Apple M4 Mac -> untouched full HEVC + 4:4:4 + HDR + 4K120.
	m4 := pol.Apply(baseOpts, RemoteHostDeviceProfile{
		Role: "controller", Platform: "macos", GPU: "Apple M4",
	})
	if m4.Codec != kongproto.RemoteHostCodecHEVC || !m4.Chroma444 || !m4.HDR || m4.FPS != 120 {
		t.Fatalf("Apple M4 should keep full capabilities, got %+v", m4)
	}
}

func TestRenderPreLoginLaunchAgentPlistContainsLoginWindowAndAqua(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS LaunchAgent plist test")
	}
	plist, err := daemonctl.RenderPreLoginLaunchAgentPlist("app.kong.server.prelogin", "/Applications/Kong.app/Contents/Helpers/kong", "")
	if err != nil {
		t.Fatalf("RenderPreLoginLaunchAgentPlist: %v", err)
	}
	text := string(plist)
	if !strings.Contains(text, "<key>LimitLoadToSessionType</key>") ||
		!strings.Contains(text, "<string>LoginWindow</string>") ||
		!strings.Contains(text, "<string>Aqua</string>") ||
		!strings.Contains(text, "<string>Interactive</string>") {
		t.Fatalf("plist missing LoginWindow/Aqua session types:\n%s", text)
	}
}

// fakeAlignDgramConn is a stand-in link that only carries datagrams.
type fakeAlignDgramConn struct {
	tx     chan []byte
	rx     chan []byte
	maxMTU int
	done   chan struct{}
}

func newFakeAlignDgramConn(tx, rx chan []byte) *fakeAlignDgramConn {
	return &fakeAlignDgramConn{tx: tx, rx: rx, maxMTU: 1200, done: make(chan struct{})}
}

func (c *fakeAlignDgramConn) OpenStream(context.Context, kongproto.Lane) (meshconn.Stream, error) {
	return nil, meshconn.ErrLinkDown
}
func (c *fakeAlignDgramConn) AcceptStream(context.Context) (meshconn.Stream, error) {
	return nil, meshconn.ErrLinkDown
}
func (c *fakeAlignDgramConn) State() meshconn.LinkState { return meshconn.LinkUp }
func (c *fakeAlignDgramConn) Peer() string              { return "fake" }
func (c *fakeAlignDgramConn) Kind() string              { return "quic" }
func (c *fakeAlignDgramConn) Road() uint64              { return 0 }
func (c *fakeAlignDgramConn) Done() <-chan struct{}     { return c.done }
func (c *fakeAlignDgramConn) Close() error              { return nil }

func (c *fakeAlignDgramConn) SendDatagram(p []byte) error {
	cp := append([]byte(nil), p...)
	select {
	case c.tx <- cp:
	default:
	}
	return nil
}

func (c *fakeAlignDgramConn) ReadDatagram(ctx context.Context) ([]byte, error) {
	select {
	case p := <-c.rx:
		return p, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *fakeAlignDgramConn) MaxDatagramSize() int { return c.maxMTU }
