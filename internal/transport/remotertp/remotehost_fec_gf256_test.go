package remotertp

import (
	"bytes"
	"testing"
)

func TestGF256CauchyFECRecoversMultiPacketBurstLoss(t *testing.T) {
	// 4 variable-length RTP packets in a group (simulating a real keyframe burst).
	pkts := [][]byte{
		bytes.Repeat([]byte{0x11, 0x22, 0x33}, 120),
		bytes.Repeat([]byte{0x44, 0x55, 0x66}, 95),
		bytes.Repeat([]byte{0x77, 0x88, 0x99}, 140),
		bytes.Repeat([]byte{0xaa, 0xbb, 0xcc}, 80),
	}
	const baseSeq uint16 = 1000

	p0 := encodeRemoteHostCauchyFECPacket(baseSeq, 0, pkts)
	p1 := encodeRemoteHostCauchyFECPacket(baseSeq, 1, pkts)
	p2 := encodeRemoteHostCauchyFECPacket(baseSeq, 2, pkts)
	if len(p0) == 0 || len(p1) == 0 || len(p2) == 0 {
		t.Fatalf("failed to encode Cauchy parity packets")
	}

	// Case 1: 2 consecutive packets lost (1001 and 1002) — impossible for 1D XOR,
	// recovered in 0-RTT by GF(256) Cauchy rows 0 + 1!
	dec := NewRemoteHostFECDecoder()
	dec.RecordRTP(baseSeq+0, pkts[0])
	dec.RecordRTP(baseSeq+3, pkts[3])
	if rec := dec.PushFEC(p0); len(rec) != 0 {
		t.Fatalf("1 parity should not recover 2 missing packets, got %d", len(rec))
	}
	rec := dec.PushFEC(p1)
	if len(rec) != 2 {
		t.Fatalf("expected 2 burst-lost packets recovered, got %d", len(rec))
	}
	if !bytes.Equal(rec[0], pkts[1]) || !bytes.Equal(rec[1], pkts[2]) {
		t.Fatalf("recovered 2-packet burst payload mismatch")
	}

	// Case 2: 3 consecutive packets lost (1000, 1001, 1002) — recovered by rows 0 + 1 + 2!
	dec3 := NewRemoteHostFECDecoder()
	dec3.RecordRTP(baseSeq+3, pkts[3])
	dec3.PushFEC(p0)
	dec3.PushFEC(p1)
	rec3 := dec3.PushFEC(p2)
	if len(rec3) != 3 {
		t.Fatalf("expected 3 burst-lost packets recovered, got %d", len(rec3))
	}
	for i := 0; i < 3; i++ {
		if !bytes.Equal(rec3[i], pkts[i]) {
			t.Fatalf("recovered packet %d mismatch", i)
		}
	}
}

func TestRemoteHostAdaptiveLadderAndAudioDatagram(t *testing.T) {
	if s, fps := remoteHostAdaptiveLadder(6_000_000); s != 1.0 || fps != 60 {
		t.Fatalf("high bitrate ladder = (%v, %d), want (1.0, 60)", s, fps)
	}
	if s, fps := remoteHostAdaptiveLadder(1_200_000); s != 0.75 || fps != 30 {
		t.Fatalf("mid-low bitrate ladder = (%v, %d), want (0.75, 30)", s, fps)
	}
	if s, fps := remoteHostAdaptiveLadder(600_000); s != 0.55 || fps != 20 {
		t.Fatalf("low bitrate ladder = (%v, %d), want (0.55, 20)", s, fps)
	}

	aac := []byte{0xde, 0xad, 0xbe, 0xef, 0x01, 0x02}
	raw := encodeRemoteHostAudioDatagram(123456789, 48000, 2, aac)
	pts, sr, ch, got, ok := decodeRemoteHostAudioDatagram(raw)
	if !ok || pts != 123456789 || sr != 48000 || ch != 2 || !bytes.Equal(got, aac) {
		t.Fatalf("audio datagram roundtrip failed: ok=%v pts=%d sr=%d ch=%d got=%x", ok, pts, sr, ch, got)
	}
}
