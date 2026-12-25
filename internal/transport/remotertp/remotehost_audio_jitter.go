package remotertp

import (
	"encoding/binary"
	"sync"
)

// remoteHostAudioJitterBuffer provides lightweight PTS-ordered deduplication and
// packet-loss tracking for zero-HOL QUIC audio datagrams (kongproto.IrohDgramKindAudio).
type remoteHostAudioJitterBuffer struct {
	mu           sync.Mutex
	lastPTS      int64
	hasLast      bool
	received     uint64
	droppedStale uint64
	gapsDetected uint64
}

func NewRemoteHostAudioJitterBuffer() *remoteHostAudioJitterBuffer {
	return &remoteHostAudioJitterBuffer{}
}

// Accept validates a freshly arrived audio datagram's PTS. Stale/duplicate
// datagrams are dropped cleanly; forward PTS jumps > 55ms (~2.5 AAC frames)
// increment gapsDetected so diagnostics can track audio loss accurately.
func (b *remoteHostAudioJitterBuffer) Accept(ptsMicros int64) (ok bool, gapFrames int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.hasLast {
		if ptsMicros <= b.lastPTS {
			b.droppedStale++
			return false, 0
		}
		deltaUs := ptsMicros - b.lastPTS
		// Standard 48kHz 1024-sample AAC frame is 21,333 us.
		if deltaUs > 55_000 && deltaUs < 2_000_000 {
			gapFrames = int(deltaUs/21_333) - 1
			if gapFrames > 0 {
				b.gapsDetected += uint64(gapFrames)
			}
		}
	}
	b.lastPTS = ptsMicros
	b.hasLast = true
	b.received++
	return true, gapFrames
}

func (b *remoteHostAudioJitterBuffer) Stats() (received, droppedStale, gaps uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.received, b.droppedStale, b.gapsDetected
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
