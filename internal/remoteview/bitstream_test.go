package remoteview

import (
	"encoding/binary"
	"errors"
	"io"
	"testing"
	"time"
)

func buildTestAVCC(sps, pps []byte) []byte {
	out := []byte{
		0x01, sps[1], sps[2], sps[3],
		0xff, // lengthSizeMinusOne = 3 -> 4-byte NAL lengths
		0xe1, // 1 SPS
	}
	var sz [2]byte
	binary.BigEndian.PutUint16(sz[:], uint16(len(sps)))
	out = append(out, sz[:]...)
	out = append(out, sps...)
	out = append(out, 0x01) // 1 PPS
	binary.BigEndian.PutUint16(sz[:], uint16(len(pps)))
	out = append(out, sz[:]...)
	out = append(out, pps...)
	return out
}

func buildTestHVCC(main10 bool, vps, sps, pps []byte) []byte {
	out := make([]byte, 23)
	out[0] = 1
	if main10 {
		out[1] = 2 // Main 10 profile
	} else {
		out[1] = 1 // Main
	}
	out[21] = 0x03 // 4-byte NAL length prefix
	out[22] = 3    // 3 arrays: VPS, SPS, PPS
	appendArray := func(nalType byte, nal []byte) {
		out = append(out, nalType&0x3f, 0x00, 0x01)
		var sz [2]byte
		binary.BigEndian.PutUint16(sz[:], uint16(len(nal)))
		out = append(out, sz[:]...)
		out = append(out, nal...)
	}
	appendArray(32, vps)
	appendArray(33, sps)
	appendArray(34, pps)
	return out
}

func wrapLengthPrefixedAU(nals ...[]byte) []byte {
	var out []byte
	var hdr [4]byte
	for _, nal := range nals {
		binary.BigEndian.PutUint32(hdr[:], uint32(len(nal)))
		out = append(out, hdr[:]...)
		out = append(out, nal...)
	}
	return out
}

func TestParseAVCCAndConvertH264ToAnnexB(t *testing.T) {
	sps := []byte{0x67, 0x64, 0x00, 0x28, 0xac, 0xd9}
	pps := []byte{0x68, 0xee, 0x3c, 0x80}
	avcc := buildTestAVCC(sps, pps)

	gotSPS, gotPPS, err := ParseAVCC(avcc)
	if err != nil {
		t.Fatalf("ParseAVCC failed: %v", err)
	}
	if len(gotSPS) != 1 || len(gotPPS) != 1 {
		t.Fatalf("got sps=%d pps=%d, want 1/1", len(gotSPS), len(gotPPS))
	}
	paramSets := BuildAnnexBParamSets(gotSPS, gotPPS)

	idrNAL := []byte{0x65, 0x88, 0x84, 0x21}
	seiNAL := []byte{0x06, 0x05, 0x02, 0x00}
	idrAU := wrapLengthPrefixedAU(seiNAL, idrNAL)
	annexIDR, isIDR, err := ConvertLengthPrefixedToAnnexB(nil, "h264", paramSets, idrAU)
	if err != nil {
		t.Fatalf("ConvertLengthPrefixedToAnnexB IDR failed: %v", err)
	}
	if !isIDR {
		t.Fatal("expected IDR frame to set isIDR=true")
	}
	wantPrefix := append(append([]byte(nil), paramSets...), 0, 0, 0, 1)
	if len(annexIDR) <= len(wantPrefix) {
		t.Fatalf("unexpected annexIDR len %d", len(annexIDR))
	}
	for i, b := range wantPrefix {
		if annexIDR[i] != b {
			t.Fatalf("byte %d = %#x, want %#x", i, annexIDR[i], b)
		}
	}

	pNAL := []byte{0x41, 0x9a, 0x24, 0x68}
	pAU := wrapLengthPrefixedAU(pNAL)
	annexP, isIDRP, err := ConvertLengthPrefixedToAnnexB(annexIDR[:0], "h264", paramSets, pAU)
	if err != nil {
		t.Fatalf("ConvertLengthPrefixedToAnnexB P failed: %v", err)
	}
	if isIDRP {
		t.Fatal("expected P frame not to set isIDR")
	}
	if len(annexP) != 4+len(pNAL) {
		t.Fatalf("got P len %d, want %d (must not prepend param sets)", len(annexP), 4+len(pNAL))
	}
}

func TestParseHVCCAndConvertHEVCToAnnexB(t *testing.T) {
	vps := []byte{0x40, 0x01, 0x0c, 0x01}
	sps := []byte{0x42, 0x01, 0x01, 0x01}
	pps := []byte{0x44, 0x01, 0xc0, 0xf3}
	hvcc := buildTestHVCC(true, vps, sps, pps)

	gotVPS, gotSPS, gotPPS, hdr, err := ParseHVCC(hvcc)
	if err != nil {
		t.Fatalf("ParseHVCC failed: %v", err)
	}
	if !hdr || len(gotVPS) != 1 || len(gotSPS) != 1 || len(gotPPS) != 1 {
		t.Fatalf("unexpected ParseHVCC result hdr=%v vps=%d sps=%d pps=%d", hdr, len(gotVPS), len(gotSPS), len(gotPPS))
	}
	paramSets := BuildAnnexBParamSets(gotVPS, gotSPS, gotPPS)

	// HEVC IDR_W_RADL has nal_unit_type = 19 -> first byte (19 << 1) = 0x26.
	idr := []byte{0x26, 0x01, 0xaf, 0x00}
	out, isIDR, err := ConvertLengthPrefixedToAnnexB(nil, "hevc", paramSets, wrapLengthPrefixedAU(idr))
	if err != nil || !isIDR {
		t.Fatalf("HEVC IDR failed: isIDR=%v err=%v", isIDR, err)
	}
	if len(out) != len(paramSets)+4+len(idr) {
		t.Fatalf("got HEVC IDR len %d, want %d", len(out), len(paramSets)+4+len(idr))
	}

	// HEVC TRAIL_R has nal_unit_type = 1 -> first byte (1 << 1) = 0x02.
	trail := []byte{0x02, 0x01, 0x20, 0x30}
	_, isIDR2, err := ConvertLengthPrefixedToAnnexB(nil, "hevc", paramSets, wrapLengthPrefixedAU(trail))
	if err != nil || isIDR2 {
		t.Fatalf("HEVC TRAIL failed: isIDR=%v err=%v", isIDR2, err)
	}

	if _, _, err := ConvertLengthPrefixedToAnnexB(nil, "h264", nil, []byte{0x00, 0x00, 0x00, 0x99, 0x65}); !errors.Is(err, ErrKeyframeRequired) {
		t.Fatalf("malformed NAL length err = %v, want ErrKeyframeRequired", err)
	}
}

func TestFrameTelemetryWindowAndStutterSuppression(t *testing.T) {
	now := time.Unix(1700000000, 0)
	tel := newFrameTelemetry()
	tel.nowFn = func() time.Time { return now }

	// Normal 60fps stream over ~1.1s.
	for i := range 66 {
		now = now.Add(16667 * time.Microsecond)
		tel.recordFrame(10000, 2.0, int64(i)*16667)
	}
	stats := tel.snapshot()
	if stats.Decoded != 66 {
		t.Fatalf("Decoded = %d, want 66", stats.Decoded)
	}
	if stats.Stutters != 0 {
		t.Fatalf("Stutters = %d on steady 60fps stream, want 0", stats.Stutters)
	}
	if stats.ShownFPS < 50 || stats.BitrateBps <= 0 {
		t.Fatalf("unexpected FPS/bitrate: %+v", stats)
	}

	// Static desktop gap: wall jump matches PTS delta -> not counted as stutter.
	now = now.Add(500 * time.Millisecond)
	tel.recordFrame(12000, 2.0, stats.Decoded*16667+500000)
	if tel.snapshot().Stutters != 0 {
		t.Fatalf("static desktop PTS jump falsely counted as stutter")
	}

	// True decode/network stall: wall jump 180ms with only 16.6ms PTS delta -> stutter.
	now = now.Add(180 * time.Millisecond)
	tel.recordFrame(12000, 2.0, stats.Decoded*16667+516667)
	if tel.snapshot().Stutters != 1 {
		t.Fatalf("Stutters = %d, want 1", tel.snapshot().Stutters)
	}

	// Visibility pause resets gap baseline without zeroing counters, preventing false stutters on resume.
	tel.resetGap()
	now = now.Add(600 * time.Millisecond)
	tel.recordFrame(12000, 2.0, stats.Decoded*16667+533334)
	if snap := tel.snapshot(); snap.Stutters != 1 || snap.Decoded < 68 {
		t.Fatalf("expected resetGap to preserve Stutters=1 & Decoded>=68 without false resume stutter, got %+v", snap)
	}

	// Non-monotonic PTS (e.g. stream switch / RTP timestamp wrap) realigns without counting a false stutter.
	now = now.Add(250 * time.Millisecond)
	tel.recordFrame(12000, 2.0, 16667)
	if tel.snapshot().Stutters != 1 {
		t.Fatalf("expected non-monotonic PTS not to increment stutters, got %d", tel.snapshot().Stutters)
	}
}

func TestAACStreamDecoderBoundsLatencyAndWakesOnClose(t *testing.T) {
	dec := newAACStreamDecoder()
	for i := 1; i <= maxQueuedPCMPackets+4; i++ {
		dec.push([]float32{float32(i), float32(i)})
	}
	buf := make([]float32, 4)
	n, err := dec.Read(buf)
	if err != nil || n != 2 {
		t.Fatalf("first Read = (%d, %v), want (2, nil)", n, err)
	}
	// Packets 1..4 should have been dropped to cap latency; oldest kept is 5.
	if buf[0] != 5 {
		t.Fatalf("first sample = %v, want 5 after dropping oldest packets", buf[0])
	}

	// Drain remaining 7 packets.
	for want := 6; want <= 12; want++ {
		n, err = dec.Read(buf)
		if err != nil || n != 2 || buf[0] != float32(want) {
			t.Fatalf("packet Read = (%d, %v, %v), want (2, nil, %d)", n, err, buf[0], want)
		}
	}

	// Blocked Read wakes cleanly with io.EOF when Close is called.
	done := make(chan error, 1)
	go func() {
		_, rErr := dec.Read(buf)
		done <- rErr
	}()
	time.Sleep(15 * time.Millisecond)
	_ = dec.Close()
	select {
	case rErr := <-done:
		if !errors.Is(rErr, io.EOF) {
			t.Fatalf("Read after Close err = %v, want io.EOF", rErr)
		}
	case <-time.After(time.Second):
		t.Fatal("blocked Read did not wake on Close")
	}
}
