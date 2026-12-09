package kongd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/remotertp"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestPearsonBudgetControllerDistinguishesRandomLossFromCongestion(t *testing.T) {
	ctrl := remotertp.NewRemoteHostProtectionBudgetController(6_000_000, 600_000, 20_000_000)
	now := time.Now()

	// Phase 1: Wireless random packet loss (RTT stays flat ~18ms while loss fluctuates 0%..6%).
	var randDec remotertp.StreamProtectionDecision
	for i := 0; i < 8; i++ {
		loss := 0.01
		if i%2 == 1 {
			loss = 0.06
		}
		randDec = ctrl.Observe(6_000_000, loss, 18.0+float64(i%2)*0.2, false, now.Add(time.Duration(i)*time.Second))
	}
	if randDec.CongestionState != "random_loss" {
		t.Fatalf("expected random_loss classification for flat-RTT loss, got %+v", randDec)
	}
	if randDec.FECParityRows < 2 {
		t.Fatalf("expected >= 2 Cauchy FEC parity rows for 6%% random loss, got %+v", randDec)
	}
	if randDec.VideoBitrateBps < 4_000_000 {
		t.Fatalf("random loss should preserve high video bitrate (allocate FEC share instead of crushing video), got %d", randDec.VideoBitrateBps)
	}

	// Phase 2: True congestion (RTT climbs steadily alongside rising loss -> strong positive Pearson r).
	ctrlCong := remotertp.NewRemoteHostProtectionBudgetController(6_000_000, 600_000, 20_000_000)
	var congDec remotertp.StreamProtectionDecision
	for i := 0; i < 8; i++ {
		loss := 0.005 * float64(i+1)
		rtt := 18.0 + float64(i)*12.0
		congDec = ctrlCong.Observe(6_000_000, loss, rtt, false, now.Add(time.Duration(i)*time.Second))
	}
	if congDec.CongestionState != "congested" {
		t.Fatalf("expected congested classification when loss correlates with rising RTT, got %+v", congDec)
	}
	if congDec.PearsonR < 0.8 {
		t.Fatalf("expected strong positive Pearson r >= 0.8, got %.3f", congDec.PearsonR)
	}
	if congDec.FECParityRows != 1 {
		t.Fatalf("expected minimal 1-row FEC during real congestion to avoid queue amplification, got %d", congDec.FECParityRows)
	}
	if congDec.VideoBitrateBps >= 5_000_000 {
		t.Fatalf("expected congested video bitrate to throttle below 5 Mbps, got %d", congDec.VideoBitrateBps)
	}
}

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
		SessionID:  "s-audio",
		Codec:      kongproto.RemoteHostCodecH264,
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
		SessionID:  "s-audio",
		Codec:      kongproto.RemoteHostCodecH264,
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

func TestBinaryUploadResumableAcrossInterrupt(t *testing.T) {
	_, _, dir := startPhase1TestServer(t, daemonctl.Config{})
	sock := filepath.Join(dir, "s.sock")
	ep := "unix://" + sock

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config:      daemonctl.Config{StateDir: dir, SocketPath: sock, Endpoint: ep},
		Endpoint:    ep,
		ClientLabel: "resumable-upload-test",
		ClientKind:  "cli",
	})
	if err != nil {
		t.Fatalf("ConnectControl: %v", err)
	}
	defer cli.Close(ctx)

	fullData := bytes.Repeat([]byte("RESUMABLE-BINARY-PAYLOAD-"), 4000) // 100 KB
	split := 37_000
	uploadID := "20261123aabbccddeeff001122334455"

	// Part 1: upload first 37,000 bytes with final=0 (simulating interrupted transfer).
	hc, baseURL := cli.HTTPClient(10 * time.Second)
	req1, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/fs/upload?filename=archive.bin&upload_id="+uploadID+"&offset=0&final=0", bytes.NewReader(fullData[:split]))
	cli.PrepareNodeHTTPRequest(req1)
	resp1, err := hc.Do(req1)
	if err != nil || resp1.StatusCode != http.StatusOK {
		t.Fatalf("part 1 upload failed: resp=%v err=%v", resp1, err)
	}
	resp1.Body.Close()

	// Resume via Client.UploadFileResumable: must query HEAD offset=37000, seek, and upload remainder!
	srcPath := filepath.Join(t.TempDir(), "archive.bin")
	if err := os.WriteFile(srcPath, fullData, 0600); err != nil {
		t.Fatalf("write src: %v", err)
	}
	off, err := cli.QueryResumableUploadOffset(ctx, uploadID, "archive.bin")
	if err != nil || off != int64(split) {
		t.Fatalf("QueryResumableUploadOffset = (%d, %v), want (%d, nil)", off, err, split)
	}
	out, err := cli.UploadFileResumable(ctx, srcPath, "archive.bin", "application/octet-stream", uploadID)
	if err != nil || !out.Completed || out.Size != int64(len(fullData)) {
		t.Fatalf("UploadFileResumable failed: out=%+v err=%v", out, err)
	}
	gotBytes, err := os.ReadFile(out.Path)
	if err != nil {
		t.Fatalf("read finalized file: %v", err)
	}
	if sha256.Sum256(gotBytes) != sha256.Sum256(fullData) {
		t.Fatalf("resumed file sha256 mismatch (got %d bytes, want %d)", len(gotBytes), len(fullData))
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

func TestBudgetControllerSustainedOveruseSuppressesFECAndAdaptsAIMDBurst(t *testing.T) {
	ctrl := remotertp.NewRemoteHostProtectionBudgetController(6_000_000, 600_000, 20_000_000)
	now := time.Now()

	// Sustained congestion for 12s -> FEC must suppress to 0 rows, burst shrinks to 2, pacing expands.
	var dec remotertp.StreamProtectionDecision
	for i := 0; i < 12; i++ {
		loss := 0.02 + 0.005*float64(i)
		rtt := 20.0 + float64(i)*12.0
		dec = ctrl.Observe(6_000_000, loss, rtt, true, now.Add(time.Duration(i)*time.Second))
	}
	if !dec.FECSuppressed || dec.FECParityRows != 0 || dec.FECBitrateBps != 0 {
		t.Fatalf("expected sustained overuse to suppress FEC to 0 rows, got %+v", dec)
	}
	if dec.BurstSize != remotertp.RemoteHostBurstSizeMin || dec.PacingWindowMs < 10 {
		t.Fatalf("expected AIMD burst shrink (2) and expanded pacing window (>=10ms), got %+v", dec)
	}

	// Return to healthy headroom for 6s -> suppression lifts and burst grows additively.
	for i := 12; i < 18; i++ {
		dec = ctrl.Observe(6_000_000, 0.0, 20.0, false, now.Add(time.Duration(i)*time.Second))
	}
	if dec.FECSuppressed {
		t.Fatalf("expected safe headroom to lift FEC suppression, got %+v", dec)
	}
	if dec.BurstSize <= remotertp.RemoteHostBurstSizeMin {
		t.Fatalf("expected AIMD burst size to recover above %d, got %d", remotertp.RemoteHostBurstSizeMin, dec.BurstSize)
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
