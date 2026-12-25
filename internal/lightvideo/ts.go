package lightvideo

import (
	"encoding/binary"
	"time"
)

const (
	sampleRate    = 48000
	packetSamples = 1024 // of an AAC packet

	tsPacket   = 188
	pmtID      = 0x1000
	videoID    = 0x100
	audioID    = 0x101
	clock      = 90000
	clockStart = clock * 3 / 2 // so that no time in the stream is negative
	// clockLead is how far the clock of the stream runs behind the times in it:
	// how long before a picture shows its data may arrive.
	clockLead = clock / 2
)

// segment packs a made piece as an MPEG transport stream, the pieces of which
// join without a seam.
func segment(p Piece, made Made) ([]byte, error) {
	video, audio, err := readMP4(made.MP4)
	if err != nil {
		return nil, err
	}
	out := tsWriter{next: map[uint16]byte{}}
	out.tables(audio != nil && p.AudioBps > 0)

	type unit struct {
		id   uint16
		at   int64
		data []byte
		key  bool
	}
	var pictures, sound []unit
	if video != nil {
		params, lengthSize, err := parameterSets(video.config)
		if err != nil {
			return nil, err
		}
		first := ticks(made.First)
		for i, s := range video.samples {
			at := first + video.at[i]*clock/int64(video.scale)
			data, key := annexB(s, lengthSize, params)
			pictures = append(pictures, unit{videoID, at, data, key})
		}
	}
	if audio != nil && p.AudioBps > 0 {
		const perUnit = 6 // packets that travel together, and up to 11 at the end
		when := func(i int) int64 { return p.AudioFrom + int64(i)*packetSamples - int64(made.AudioDelay) }
		first, end := 0, len(audio.samples)
		for first < end && when(first) < samples(p.From) {
			first++
		}
		for end > first && when(end-1) >= samples(p.To) {
			end--
		}
		for i := first; i < end; i++ {
			if len(sound) == 0 || (i-first)%perUnit == 0 && end-i >= perUnit {
				sound = append(sound, unit{id: audioID, at: when(i) * clock / sampleRate, key: true})
			}
			last := &sound[len(sound)-1]
			last.data = append(append(last.data, adts(len(audio.samples[i]))...), audio.samples[i]...)
		}
	}
	for len(pictures)+len(sound) > 0 {
		from := &pictures
		if len(pictures) == 0 || len(sound) > 0 && sound[0].at < pictures[0].at {
			from = &sound
		}
		u := (*from)[0]
		*from = (*from)[1:]
		out.unit(u.id, clockStart+u.at, u.data, u.key, len(*from) == 0)
	}
	return out.b, nil
}

func ticks(d time.Duration) int64 { return int64(d/time.Microsecond) * clock / 1e6 }

// parameterSets returns the SPS and PPS of an avcC box, with start codes, and
// how many bytes the length before each NAL unit takes.
func parameterSets(avcC []byte) (sets []byte, lengthSize int, err error) {
	if len(avcC) < 7 {
		return nil, 0, errMP4
	}
	lengthSize = int(avcC[4]&3) + 1
	rest := avcC[6:]
	for count := int(avcC[5] & 31); ; count = int(rest[0]) {
		if sets != nil {
			rest = rest[1:]
		}
		pps := sets != nil
		for range count {
			if len(rest) < 2 {
				return nil, 0, errMP4
			}
			n := int(binary.BigEndian.Uint16(rest))
			if len(rest) < 2+n {
				return nil, 0, errMP4
			}
			sets = append(append(sets, 0, 0, 0, 1), rest[2:2+n]...)
			rest = rest[2+n:]
		}
		if pps {
			return sets, lengthSize, nil
		}
		if sets == nil || len(rest) == 0 {
			return nil, 0, errMP4
		}
	}
}

// annexB rewrites a picture for a stream: a mark that a picture begins, the
// parameter sets before one that stands for itself, and start codes in place
// of lengths.
func annexB(sample []byte, lengthSize int, params []byte) (out []byte, key bool) {
	const idr, sps, pps, delimiter = 5, 7, 8, 9
	var units [][]byte
	for len(sample) > lengthSize {
		n := 0
		for _, b := range sample[:lengthSize] {
			n = n<<8 | int(b)
		}
		if n > len(sample)-lengthSize {
			break
		}
		unit := sample[lengthSize : lengthSize+n]
		sample = sample[lengthSize+n:]
		if n == 0 {
			continue
		}
		switch unit[0] & 31 {
		case sps, pps, delimiter:
			continue
		case idr:
			key = true
		}
		units = append(units, unit)
	}
	out = append(out, 0, 0, 0, 1, delimiter, 0xf0)
	if key {
		out = append(out, params...)
	}
	for _, unit := range units {
		out = append(append(out, 0, 0, 0, 1), unit...)
	}
	return out, key
}

// adts is the header before an AAC-LC packet of n bytes, stereo at 48 kHz.
func adts(n int) []byte {
	n += 7
	return []byte{0xff, 0xf1, 0x4c, 0x80 | byte(n>>11), byte(n >> 3), byte(n<<5) | 0x1f, 0xfc}
}

type tsWriter struct {
	b    []byte
	next map[uint16]byte // continuity counter of each stream
}

func (w *tsWriter) tables(audio bool) {
	pat := []byte{0, 1, 0xe0 | pmtID>>8, pmtID & 0xff}
	pmt := []byte{0xe0 | videoID>>8, videoID & 0xff, 0xf0, 0, 0x1b, 0xe0 | videoID>>8, videoID & 0xff, 0xf0, 0}
	if audio {
		pmt = append(pmt, 0x0f, 0xe0|audioID>>8, audioID&0xff, 0xf0, 0)
	}
	// Sixteen of each bring their counters round, as at the end of the streams.
	for range 16 {
		w.table(0, 0, pat)
		w.table(pmtID, 2, pmt)
	}
}

func (w *tsWriter) table(id uint16, kind byte, body []byte) {
	n := len(body) + 9
	s := append([]byte{kind, 0xb0 | byte(n>>8), byte(n), 0, 1, 0xc1, 0, 0}, body...)
	s = binary.BigEndian.AppendUint32(s, crc32(s))
	w.packet(id, append([]byte{0}, s...), true, nil, true)
}

// unit writes pictures or sound that start showing at the tick at. The last
// unit of a stream takes as many packets as bring its counter back to where the
// next piece starts to count.
func (w *tsWriter) unit(id uint16, at int64, data []byte, key, last bool) {
	head := []byte{0, 0, 1, 0xe0, 0, 0, 0x80, 0x80, 5,
		0x21 | byte(at>>29)&0x0e, byte(at >> 22), byte(at>>14) | 1, byte(at >> 7), byte(at<<1) | 1}
	if id == audioID {
		head[3] = 0xc0
		binary.BigEndian.PutUint16(head[4:], uint16(len(data)+8))
	}
	pes := append(head[:len(head):len(head)], data...)

	var adapt []byte
	if id == videoID || key {
		adapt = []byte{0}
		if key {
			adapt[0] = 0x40
		}
		if id == videoID {
			c := at - clockLead
			adapt[0] |= 0x10
			adapt = append(adapt, byte(c>>25), byte(c>>17), byte(c>>9), byte(c>>1), byte(c<<7)|0x7e, 0)
		}
	}
	first, small := room(adapt), 0
	if last {
		first, small = w.fillers(id, len(pes), first, len(head)+1)
	}
	for start := true; len(pes) > 0; start = false {
		n := tsPacket - 4
		switch {
		case start:
			n = first
		case small > 0:
			n = 1
			small--
		}
		n = min(n, len(pes))
		w.packet(id, pes[:n], start, adapt, false)
		pes, adapt = pes[n:], nil
	}
}

// room is how much of a packet is left beside its adaptation field.
func room(adapt []byte) int {
	if adapt == nil {
		return tsPacket - 4
	}
	return tsPacket - 5 - len(adapt)
}

// fillers returns how much the first packet of a unit carries, and how many
// after it carry one byte only, for the stream to end on a multiple of 16
// packets. A unit of little data has to leave some of it to the others: least
// is what the first one carries then.
func (w *tsWriter) fillers(id uint16, size, first, least int) (int, int) {
	for _, first := range []int{first, least} {
		for k := 0; k <= 16 && first+k <= size; k++ {
			rest := size - first - k
			if (int(w.next[id])+1+k+(rest+tsPacket-5)/(tsPacket-4))%16 == 0 {
				return first, k
			}
		}
	}
	return first, 0
}

// packet writes payload, which fits, filling what is left of the packet: a
// table with 0xff, anything else with an adaptation field.
func (w *tsWriter) packet(id uint16, payload []byte, start bool, adapt []byte, table bool) {
	head := [4]byte{0x47, byte(id >> 8), byte(id), 0x10 | w.next[id]}
	w.next[id] = (w.next[id] + 1) & 15
	if start {
		head[1] |= 0x40
	}
	end := len(w.b) + tsPacket
	free := tsPacket - 4 - len(payload)
	if !table && free > 0 {
		head[3] |= 0x20
	}
	w.b = append(w.b, head[:]...)
	if !table && free > 0 {
		w.b = append(w.b, byte(free-1))
		if free > 1 && adapt == nil {
			adapt = []byte{0}
		}
		w.b = append(w.b, adapt...)
		for len(w.b) < end-len(payload) {
			w.b = append(w.b, 0xff)
		}
	}
	w.b = append(w.b, payload...)
	for len(w.b) < end {
		w.b = append(w.b, 0xff)
	}
}

// crc32 is the checksum of MPEG tables, which is not that of hash/crc32.
func crc32(b []byte) uint32 {
	c := uint32(0xffffffff)
	for _, v := range b {
		c ^= uint32(v) << 24
		for range 8 {
			if c&(1<<31) != 0 {
				c = c<<1 ^ 0x04c11db7
			} else {
				c <<= 1
			}
		}
	}
	return c
}
