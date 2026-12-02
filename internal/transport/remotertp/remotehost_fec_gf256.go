package remotertp

import (
	"encoding/binary"
	"time"
)

// GF(256) Cauchy Matrix Forward Error Correction (RFC 8681 style).
//
// Wire-compatible with Kong's 6-byte FEC header (remoteHostFECHeaderSize = 6):
//   [0:2] baseSeq    (big-endian uint16)
//   [2]   count      (uint8, k = 2..16 source RTP packets in this window)
//   [3]   parityRow  (uint8, 0 = pure XOR backward-compat row; 1..4 = Cauchy rows)
//   [4:6] lenParity  (big-endian uint16, GF(256) linear combination of the 2-byte big-endian packet lengths)
//   [6:]  body       (GF(256) linear combination of the raw RTP packet bytes)
//
// Notice that for parityRow == 0, every coefficient is 1 in GF(256), so both
// lenParity and body are bit-for-bit identical to legacy 1D XOR parity!
// When parityRow >= 1 is also transmitted (e.g., 2 parity packets for keyframes
// or high-loss links), the receiver solves the resulting m x m GF(256) linear
// system via Gaussian elimination and recovers up to m simultaneous burst-lost
// packets in 0-RTT without waiting for NACK retransmission.

var (
	gf256Exp [512]byte
	gf256Log [256]byte
)

func init() {
	// Primitive polynomial x^8 + x^4 + x^3 + x^2 + 1 (0x11d) over GF(2).
	x := 1
	for i := 0; i < 255; i++ {
		gf256Exp[i] = byte(x)
		gf256Exp[i+255] = byte(x)
		gf256Log[x] = byte(i)
		x <<= 1
		if x&0x100 != 0 {
			x ^= 0x11d
		}
	}
	gf256Exp[510] = gf256Exp[0]
	gf256Exp[511] = gf256Exp[1]
}

func gfMul(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return gf256Exp[int(gf256Log[a])+int(gf256Log[b])]
}

func gfInv(a byte) byte {
	if a == 0 {
		return 0
	}
	return gf256Exp[255-int(gf256Log[a])]
}

// cauchyCoeff returns the GF(256) coefficient for parity row r (0..15) and
// source packet column c (0..15).
// Row 0 is all-1s (exact XOR compatibility); rows >= 1 use a systematic Cauchy
// construction 1 / ((r + 32) ^ c), guaranteed invertible for any square
// submatrix with distinct evaluation points over GF(256).
func cauchyCoeff(parityRow, col int) byte {
	if parityRow == 0 {
		return 1
	}
	x := byte(32 + parityRow)
	y := byte(col)
	return gfInv(x ^ y)
}

func gfMulAddSlice(dst, src []byte, coeff byte) {
	if coeff == 0 {
		return
	}
	if coeff == 1 {
		for i, b := range src {
			dst[i] ^= b
		}
		return
	}
	logC := int(gf256Log[coeff])
	for i, b := range src {
		if b != 0 {
			dst[i] ^= gf256Exp[int(gf256Log[b])+logC]
		}
	}
}

// encodeRemoteHostCauchyFECPacket encodes one GF(256) parity packet at parityRow
// (0 = XOR, 1..4 = Cauchy burst-recovery rows) covering `pkts`.
func encodeRemoteHostCauchyFECPacket(baseSeq uint16, parityRow byte, pkts [][]byte) []byte {
	if len(pkts) < 2 || len(pkts) > 16 || parityRow > 4 {
		return nil
	}
	maxLen := 0
	for _, p := range pkts {
		if len(p) > maxLen {
			maxLen = len(p)
		}
	}
	if maxLen == 0 || maxLen > 2048 {
		return nil
	}
	out := make([]byte, RemoteHostFECHeaderSize+maxLen)
	binary.BigEndian.PutUint16(out[0:2], baseSeq)
	out[2] = byte(len(pkts))
	out[3] = parityRow

	var lenHi, lenLo byte
	body := out[RemoteHostFECHeaderSize:]
	for col, p := range pkts {
		c := cauchyCoeff(int(parityRow), col)
		l := uint16(len(p))
		lenHi ^= gfMul(c, byte(l>>8))
		lenLo ^= gfMul(c, byte(l&0xff))
		gfMulAddSlice(body, p, c)
	}
	out[4] = lenHi
	out[5] = lenLo
	return out
}

// solveGF256LinearSystem solves A * X = B in-place over GF(256), where A is
// m x m and B has m rows of equal byte length. Returns false if A is singular.
func solveGF256LinearSystem(a [][]byte, b [][]byte) bool {
	m := len(a)
	if m == 0 || len(b) != m {
		return false
	}
	cols := len(b[0])
	for col := 0; col < m; col++ {
		pivot := -1
		for r := col; r < m; r++ {
			if a[r][col] != 0 {
				pivot = r
				break
			}
		}
		if pivot < 0 {
			return false
		}
		if pivot != col {
			a[col], a[pivot] = a[pivot], a[col]
			b[col], b[pivot] = b[pivot], b[col]
		}
		inv := gfInv(a[col][col])
		if inv != 1 {
			for j := col; j < m; j++ {
				a[col][j] = gfMul(a[col][j], inv)
			}
			for j := 0; j < cols; j++ {
				b[col][j] = gfMul(b[col][j], inv)
			}
		}
		for r := 0; r < m; r++ {
			if r == col {
				continue
			}
			factor := a[r][col]
			if factor == 0 {
				continue
			}
			for j := col; j < m; j++ {
				a[r][j] ^= gfMul(factor, a[col][j])
			}
			gfMulAddSlice(b[r], b[col], factor)
		}
	}
	return true
}

// remoteHostAdaptiveLadder returns target resolution scale and max FPS for a
// given GCC target bitrate so RemoteView degrades smoothly below 1.5 Mbps.
func remoteHostAdaptiveLadder(targetBitrateBps int) (scale float64, maxFPS int) {
	switch {
	case targetBitrateBps <= 0 || targetBitrateBps >= 3_000_000:
		return 1.0, 60
	case targetBitrateBps >= 1_500_000:
		return 1.0, 45
	case targetBitrateBps >= 900_000:
		return 0.75, 30
	default:
		return 0.55, 20
	}
}

var remoteHostCongestedFloorLadder = [4]int{20, 12, 8, 5}

// remoteHostCongestedFloorFPS steps FPS down through [20, 12, 8, 5] every 3s
// when stuck at minVideoBps under link congestion to keep input responsive.
func remoteHostCongestedFloorFPS(atFloorFor time.Duration) int {
	if atFloorFor <= 0 {
		return remoteHostCongestedFloorLadder[0]
	}
	step := int(atFloorFor / (3 * time.Second))
	if step >= len(remoteHostCongestedFloorLadder) {
		step = len(remoteHostCongestedFloorLadder) - 1
	}
	return remoteHostCongestedFloorLadder[step]
}

// encodeRemoteHostAudioDatagram packs one encoded audio frame (e.g. 48 kHz AAC-LC)
// into a zero-HOL QUIC datagram payload (kind = kongproto.IrohDgramKindAudio).
// Layout: [0:8] ptsMicros (BE int64), [8:12] sampleRate (BE uint32), [12:14] channels (BE uint16), [14:] data
func encodeRemoteHostAudioDatagram(ptsMicros int64, sampleRate uint32, channels uint16, payload []byte) []byte {
	out := make([]byte, 14+len(payload))
	binary.BigEndian.PutUint64(out[0:8], uint64(ptsMicros))
	binary.BigEndian.PutUint32(out[8:12], sampleRate)
	binary.BigEndian.PutUint16(out[12:14], channels)
	copy(out[14:], payload)
	return out
}

// decodeRemoteHostAudioDatagram unpacks an audio datagram produced by encodeRemoteHostAudioDatagram.
func decodeRemoteHostAudioDatagram(raw []byte) (ptsMicros int64, sampleRate uint32, channels uint16, payload []byte, ok bool) {
	if len(raw) <= 14 {
		return 0, 0, 0, nil, false
	}
	ptsMicros = int64(binary.BigEndian.Uint64(raw[0:8]))
	sampleRate = binary.BigEndian.Uint32(raw[8:12])
	channels = binary.BigEndian.Uint16(raw[12:14])
	payload = append([]byte(nil), raw[14:]...)
	return ptsMicros, sampleRate, channels, payload, true
}
