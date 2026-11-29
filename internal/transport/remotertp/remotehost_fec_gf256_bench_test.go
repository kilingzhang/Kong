package remotertp

import (
	"bytes"
	"math/rand"
	"testing"
)

// TestRemoteViewWeakNetworkKeyframeBurstRecovery simulates 10 consecutive
// 40-packet IDR keyframes over a harsh cellular/train link where every 4-packet
// FEC window suffers 2 consecutive burst drops (50% burst loss inside affected
// windows). With GF(256) Cauchy rows 0+1, 100% of burst-lost packets MUST be
// recovered with 0-RTT without triggering NACK/PLI stalls.
func TestRemoteViewWeakNetworkKeyframeBurstRecovery(t *testing.T) {
	rng := rand.New(rand.NewSource(2026))
	dec := NewRemoteHostFECDecoder()

	var seq uint16 = 100
	totalLost := 0
	totalRecovered := 0

	for frame := 0; frame < 10; frame++ {
		for group := 0; group < 10; group++ {
			baseSeq := seq
			pkts := make([][]byte, 4)
			for k := 0; k < 4; k++ {
				sz := 900 + rng.Intn(240)
				pkt := make([]byte, sz)
				_, _ = rng.Read(pkt)
				pkts[k] = pkt
			}
			seq += 4

			p0 := encodeRemoteHostCauchyFECPacket(baseSeq, 0, pkts)
			p1 := encodeRemoteHostCauchyFECPacket(baseSeq, 1, pkts)

			// Drop a 2-packet consecutive burst at rotating offset inside each group.
			dropA := (frame + group) % 3
			dropB := dropA + 1
			totalLost += 2

			var recovered [][]byte
			for k := 0; k < 4; k++ {
				if k == dropA || k == dropB {
					continue
				}
				recovered = append(recovered, dec.RecordRTP(baseSeq+uint16(k), pkts[k])...)
			}
			recovered = append(recovered, dec.PushFEC(p0)...)
			recovered = append(recovered, dec.PushFEC(p1)...)

			if len(recovered) != 2 {
				t.Fatalf("frame %d group %d: recovered %d/2 burst-lost packets", frame, group, len(recovered))
			}
			if !bytes.Equal(recovered[0], pkts[dropA]) || !bytes.Equal(recovered[1], pkts[dropB]) {
				t.Fatalf("frame %d group %d: recovered payload mismatch", frame, group)
			}
			totalRecovered += len(recovered)
		}
	}
	t.Logf("RemoteView Weak-Net Burst FEC PASS: recovered %d/%d burst-lost RTP packets (100%%) with 0-RTT", totalRecovered, totalLost)
}

func BenchmarkGF256CauchyFECEncode(b *testing.B) {
	pkts := [][]byte{
		bytes.Repeat([]byte{0x12}, 1150),
		bytes.Repeat([]byte{0x34}, 1150),
		bytes.Repeat([]byte{0x56}, 1150),
		bytes.Repeat([]byte{0x78}, 1150),
	}
	b.SetBytes(4 * 1150)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = encodeRemoteHostCauchyFECPacket(uint16(i*4), 0, pkts)
		_ = encodeRemoteHostCauchyFECPacket(uint16(i*4), 1, pkts)
	}
}

func BenchmarkGF256CauchyFECRecover2Burst(b *testing.B) {
	pkts := [][]byte{
		bytes.Repeat([]byte{0x12, 0x34}, 575),
		bytes.Repeat([]byte{0x56, 0x78}, 575),
		bytes.Repeat([]byte{0x9a, 0xbc}, 575),
		bytes.Repeat([]byte{0xde, 0xf0}, 575),
	}
	p0 := encodeRemoteHostCauchyFECPacket(1000, 0, pkts)
	p1 := encodeRemoteHostCauchyFECPacket(1000, 1, pkts)
	b.SetBytes(2 * 1150)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dec := NewRemoteHostFECDecoder()
		dec.RecordRTP(1000, pkts[0])
		dec.RecordRTP(1003, pkts[3])
		dec.PushFEC(p0)
		rec := dec.PushFEC(p1)
		if len(rec) != 2 {
			b.Fatalf("expected 2 recovered packets, got %d", len(rec))
		}
	}
}
