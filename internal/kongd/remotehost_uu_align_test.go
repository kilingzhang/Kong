package kongd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type fakeAlignDgramConn struct {
	tx     chan []byte
	rx     chan []byte
	maxMTU int
}

func (c *fakeAlignDgramConn) SendDatagram(data []byte) error {
	cp := append([]byte(nil), data...)
	select {
	case c.tx <- cp:
	default:
	}
	return nil
}

func (c *fakeAlignDgramConn) ReadDatagram(ctx context.Context) ([]byte, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case b := <-c.rx:
		return b, nil
	}
}

func (c *fakeAlignDgramConn) MaxDatagramSize() (int, error) { return c.maxMTU, nil }

func newPairedFakeDatagramHubs(maxMTU int) (*irohDatagramHub, *irohDatagramHub) {
	aToB := make(chan []byte, 64)
	bToA := make(chan []byte, 64)
	return newIrohDatagramHub(&fakeAlignDgramConn{tx: aToB, rx: bToA, maxMTU: maxMTU}),
		newIrohDatagramHub(&fakeAlignDgramConn{tx: bToA, rx: aToB, maxMTU: maxMTU})
}

func TestPearsonBudgetControllerDistinguishesRandomLossFromCongestion(t *testing.T) {
	ctrl := newRemoteHostProtectionBudgetController(6_000_000, 600_000, 20_000_000)
	now := time.Now()

	// Phase 1: Wireless random packet loss (RTT stays flat ~18ms while loss fluctuates 0%..6%).
	var randDec StreamProtectionDecision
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
	ctrlCong := newRemoteHostProtectionBudgetController(6_000_000, 600_000, 20_000_000)
	var congDec StreamProtectionDecision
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
	jb := newRemoteHostAudioJitterBuffer()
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

	// End-to-end audio datagram delivery through irohDatagramHub -> remoteHostRTPReceiver.
	hubA, hubB := newPairedFakeDatagramHubs(1200)
	defer hubA.Close()
	defer hubB.Close()

	gotAudio := make(chan int64, 4)
	recv, err := newRemoteHostRTPReceiver(remoteHostRTPReceiverConfig{
		SessionID:  "s-audio",
		Codec:      RemoteHostCodecH264,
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

	sender, err := newRemoteHostRTPSender(remoteHostRTPSenderConfig{
		SessionID:  "s-audio",
		Codec:      RemoteHostCodecH264,
		Hub:        hubA,
		SessionTag: 0x1234,
		SSRC:       0x9999,
	})
	if err != nil {
		t.Fatalf("newRemoteHostRTPSender: %v", err)
	}
	defer sender.Close()

	if err := sender.SendAudio(RemoteHostFrame{
		Codec:     RemoteHostCodecAAC,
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
	baseOpts := RemoteHostCaptureOptions{
		Codec:     RemoteHostCodecHEVC,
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
	if win970.Codec != RemoteHostCodecH264 || win970.Chroma444 {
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
	if m4.Codec != RemoteHostCodecHEVC || !m4.Chroma444 || !m4.HDR || m4.FPS != 120 {
		t.Fatalf("Apple M4 should keep full capabilities, got %+v", m4)
	}
}

func TestBinaryUploadResumableAcrossInterrupt(t *testing.T) {
	dir := t.TempDir()
	srv, err := NewServer(Config{StateDir: dir}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/fs/upload", srv.handleFSUploadBinary)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	fullData := bytes.Repeat([]byte("RESUMABLE-BINARY-PAYLOAD-"), 4000) // 100 KB
	split := 37_000
	uploadID := "20261123aabbccddeeff001122334455"

	// Part 1: upload first 37,000 bytes with final=0 (simulating interrupted transfer).
	req1, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/fs/upload?filename=archive.bin&upload_id="+uploadID+"&offset=0&final=0", bytes.NewReader(fullData[:split]))
	resp1, err := http.DefaultClient.Do(req1)
	if err != nil || resp1.StatusCode != http.StatusOK {
		t.Fatalf("part 1 upload failed: resp=%v err=%v", resp1, err)
	}
	resp1.Body.Close()

	// Resume via Client.UploadFileResumable: must query HEAD offset=37000, seek, and upload remainder!
	srcPath := filepath.Join(t.TempDir(), "archive.bin")
	if err := os.WriteFile(srcPath, fullData, 0600); err != nil {
		t.Fatalf("write src: %v", err)
	}
	cli := &Client{endpoint: ts.URL}
	off, err := cli.QueryResumableUploadOffset(context.Background(), uploadID, "archive.bin")
	if err != nil || off != int64(split) {
		t.Fatalf("QueryResumableUploadOffset = (%d, %v), want (%d, nil)", off, err, split)
	}
	out, err := cli.UploadFileResumable(context.Background(), srcPath, "archive.bin", "application/octet-stream", uploadID)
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
	plist, err := RenderPreLoginLaunchAgentPlist("app.kong.server.prelogin", "/Applications/Kong.app/Contents/Helpers/kong", "")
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
	ctrl := newRemoteHostProtectionBudgetController(6_000_000, 600_000, 20_000_000)
	now := time.Now()

	// Sustained congestion for 12s -> FEC must suppress to 0 rows, burst shrinks to 2, pacing expands.
	var dec StreamProtectionDecision
	for i := 0; i < 12; i++ {
		loss := 0.02 + 0.005*float64(i)
		rtt := 20.0 + float64(i)*12.0
		dec = ctrl.Observe(6_000_000, loss, rtt, true, now.Add(time.Duration(i)*time.Second))
	}
	if !dec.FECSuppressed || dec.FECParityRows != 0 || dec.FECBitrateBps != 0 {
		t.Fatalf("expected sustained overuse to suppress FEC to 0 rows, got %+v", dec)
	}
	if dec.BurstSize != remoteHostBurstSizeMin || dec.PacingWindowMs < 10 {
		t.Fatalf("expected AIMD burst shrink (2) and expanded pacing window (>=10ms), got %+v", dec)
	}

	// Return to healthy headroom for 6s -> suppression lifts and burst grows additively.
	for i := 12; i < 18; i++ {
		dec = ctrl.Observe(6_000_000, 0.0, 20.0, false, now.Add(time.Duration(i)*time.Second))
	}
	if dec.FECSuppressed {
		t.Fatalf("expected safe headroom to lift FEC suppression, got %+v", dec)
	}
	if dec.BurstSize <= remoteHostBurstSizeMin {
		t.Fatalf("expected AIMD burst size to recover above %d, got %d", remoteHostBurstSizeMin, dec.BurstSize)
	}
}

func TestRemoteHostRTPSenderRespectsFECSuppression(t *testing.T) {
	aToB := make(chan []byte, 32)
	bToA := make(chan []byte, 32)
	hubA := newIrohDatagramHub(&fakeAlignDgramConn{tx: aToB, rx: bToA, maxMTU: 1200})
	defer hubA.Close()

	sender, err := newRemoteHostRTPSender(remoteHostRTPSenderConfig{
		SessionID:  "s-fec-suppress",
		Codec:      RemoteHostCodecH264,
		Hub:        hubA,
		SessionTag: 0x2233,
		SSRC:       0x7788,
	})
	if err != nil {
		t.Fatalf("newRemoteHostRTPSender: %v", err)
	}
	defer sender.Close()

	// Force relay + active FEC timer, then drive budget into sustained-overuse FEC suppression.
	sender.mu.Lock()
	sender.isRelay = true
	sender.fecActiveUntil = time.Now().Add(30 * time.Second)
	sender.mu.Unlock()
	now := time.Now()
	for i := 0; i < 12; i++ {
		sender.budget.Observe(4_000_000, 0.03+0.005*float64(i), 20.0+float64(i)*12.0, true, now.Add(time.Duration(i)*time.Second))
	}
	if !sender.budget.Last().FECSuppressed {
		t.Fatal("expected budget to enter FECSuppressed")
	}

	// Send a multi-packet frame: RTP packets must be emitted, but zero FEC datagrams during suppression.
	if err := sender.SendFrame(RemoteHostFrame{
		Codec:     RemoteHostCodecH264,
		Keyframe:  true,
		PTSMicros: 100_000,
		Data:      makeH264IDRFrame(4800),
	}); err != nil {
		t.Fatalf("SendFrame: %v", err)
	}

	rtpCount := 0
	fecCount := 0
drain:
	for {
		select {
		case raw := <-aToB:
			if len(raw) >= 2 && raw[0] == irohDgramMagic {
				switch raw[1] {
				case irohDgramKindRTP:
					rtpCount++
				case irohDgramKindFEC:
					fecCount++
				}
			}
		default:
			break drain
		}
	}
	if rtpCount < 3 {
		t.Fatalf("expected >= 3 RTP datagrams, got %d", rtpCount)
	}
	if fecCount != 0 {
		t.Fatalf("expected 0 FEC datagrams during FECSuppressed, got %d", fecCount)
	}

	// Lift suppression via safe headroom -> FEC emission must resume on relay.
	for i := 12; i < 18; i++ {
		sender.budget.Observe(4_000_000, 0.0, 20.0, true, now.Add(time.Duration(i)*time.Second))
	}
	if sender.budget.Last().FECSuppressed {
		t.Fatal("expected safe headroom to lift FECSuppressed")
	}
	if err := sender.SendFrame(RemoteHostFrame{
		Codec:     RemoteHostCodecH264,
		Keyframe:  true,
		PTSMicros: 133_000,
		Data:      makeH264IDRFrame(4800),
	}); err != nil {
		t.Fatalf("SendFrame after recovery: %v", err)
	}
	fecResumed := 0
drainResumed:
	for {
		select {
		case raw := <-aToB:
			if len(raw) >= 2 && raw[0] == irohDgramMagic && raw[1] == irohDgramKindFEC {
				fecResumed++
			}
		default:
			break drainResumed
		}
	}
	if fecResumed == 0 {
		t.Fatal("expected FEC datagrams to resume once FECSuppressed is cleared")
	}
}
