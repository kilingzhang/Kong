//go:build !ios && !android

package kongd

import (
	"encoding/base64"
	"kong/internal/kongproto"
	"kong/internal/transport/remotertp"
	"testing"
)

func TestRemoteHostNextStreamConfigWaitsForKeyframeAVCC(t *testing.T) {
	initial := remotertp.RemoteHostStreamConfigMessage{
		Type: "stream.config", SessionID: "rhs_1", Codec: string(kongproto.RemoteHostCodecH264),
		Width: 1920, Height: 1200, FPS: 30,
	}
	// Frames produced before the encoder publishes its first AVCC must not
	// replace the config with an empty decoder description.
	if _, ok := remoteHostNextStreamConfig(initial, "rhs_1", kongproto.RemoteHostFrame{
		Codec: kongproto.RemoteHostCodecH264, Keyframe: false, Width: 1280, Height: 720,
	}); ok {
		t.Fatal("a frame without AVCC must not produce a stream.config")
	}

	avcc := []byte{1, 2, 3, 4}
	cfg, ok := remoteHostNextStreamConfig(initial, "rhs_1", kongproto.RemoteHostFrame{
		Codec: kongproto.RemoteHostCodecH264, Keyframe: true, Width: 1280, Height: 720, AVCC: avcc,
	})
	if !ok {
		t.Fatal("the first keyframe with AVCC must emit stream.config")
	}
	if cfg.Width != 1280 || cfg.Height != 720 || cfg.AVCC != base64.StdEncoding.EncodeToString(avcc) {
		t.Fatalf("config does not match the keyframe: %+v", cfg)
	}
	if cfg.SessionID != "rhs_1" || cfg.Codec != string(kongproto.RemoteHostCodecH264) || cfg.FPS != 30 {
		t.Fatalf("config lost session fields: %+v", cfg)
	}

	// The same configuration must not be re-sent for every following frame.
	if _, again := remoteHostNextStreamConfig(cfg, "rhs_1", kongproto.RemoteHostFrame{
		Codec: kongproto.RemoteHostCodecH264, Width: 1280, Height: 720,
	}); again {
		t.Fatal("an unchanged configuration must not be re-sent")
	}

	// A late viewer joining a shared encoder gets the cached AVCC through
	// EncoderConfig, and a new AVCC still forces a refresh.
	if next, changed := remoteHostNextStreamConfig(cfg, "rhs_1", kongproto.RemoteHostFrame{
		Codec: kongproto.RemoteHostCodecH264, Keyframe: true, Width: 1280, Height: 720, AVCC: []byte{9, 9},
	}); !changed || next.AVCC != base64.StdEncoding.EncodeToString([]byte{9, 9}) {
		t.Fatalf("a changed AVCC must refresh the config, got %+v changed=%v", next, changed)
	}
}

func TestRemoteHostNextStreamConfigIgnoresJPEG(t *testing.T) {
	last := remotertp.RemoteHostStreamConfigMessage{Type: "stream.config", SessionID: "rhs_j", Codec: string(kongproto.RemoteHostCodecJPEG), Width: 800, Height: 600, FPS: 1}
	if _, ok := remoteHostNextStreamConfig(last, "rhs_j", kongproto.RemoteHostFrame{
		Codec: kongproto.RemoteHostCodecJPEG, Keyframe: true, Width: 800, Height: 600,
	}); ok {
		t.Fatal("JPEG snapshots do not need stream.config")
	}
}

func TestRemoteHostEncoderRefsSurvivePendingSessionClose(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_a", "iPad", true, false)
	a := env.desktop(env.mgr, "dd_a")
	opts := kongproto.RemoteHostCaptureOptions{Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}, Mode: kongproto.RemoteHostCaptureLive, Codec: kongproto.RemoteHostCodecH264}
	attached := mustStart(t, env.mgr, a, opts)
	pending := mustStart(t, env.mgr, a, opts)
	if !pending.Reused {
		t.Fatal("the second session should reuse the encoder")
	}
	if err := env.mgr.AttachViewer(newViewer(env.mgr, attached.SessionID, a)); err != nil {
		t.Fatal(err)
	}
	// Closing a session that never attached must not release the ref the
	// attached viewer still holds.
	if err := env.mgr.StopCapture(a, pending.SessionID); err != nil {
		t.Fatal(err)
	}
	env.mgr.mu.Lock()
	refs := 0
	encoders := len(env.mgr.encoders)
	for _, enc := range env.mgr.encoders {
		refs = enc.refs
	}
	env.mgr.mu.Unlock()
	if encoders != 1 || refs != 1 {
		t.Fatalf("want the attached viewer to keep 1 ref, got encoders=%d refs=%d", encoders, refs)
	}
}

func TestRemoteHostAudioFrameWireRoundTrip(t *testing.T) {
	payload := []byte{0x21, 0x10, 0x04, 0x60, 0x8c, 0x1c, 0xaa, 0xbb}
	chunks, err := remotertp.SplitRemoteHostFrame(remotertp.RemoteHostFrameSpec{
		SessionID: "rhs_audio", FrameID: 7, Codec: kongproto.RemoteHostCodecAAC, PTSMicros: 123456,
	}, payload)
	if err != nil {
		t.Fatalf("split audio frame: %v", err)
	}
	if len(chunks) != 1 {
		t.Fatalf("want 1 chunk for small AAC packet, got %d", len(chunks))
	}
	if chunks[0][1] != remotertp.RemoteHostStreamTypeAudio {
		t.Fatalf("want RemoteHostStreamTypeAudio (%d), got %d", remotertp.RemoteHostStreamTypeAudio, chunks[0][1])
	}
	hdr, codec, _, body, err := remotertp.DecodeRemoteHostFrame(chunks[0])
	if err != nil {
		t.Fatalf("decode audio frame: %v", err)
	}
	if codec != kongproto.RemoteHostCodecAAC || hdr.PTSMicros != 123456 || hdr.SessionID != "rhs_audio" || string(body) != string(payload) {
		t.Fatalf("unexpected decoded audio frame: codec=%q hdr=%+v body=%x", codec, hdr, body)
	}
}
