package remotertp

import (
	"encoding/binary"
	"slices"
	"time"
)

// Parity packets let a viewer work out packets that got lost, without asking
// for them and waiting a round trip.
//
// Each one is a combination over GF(256) of the last packets of pictures sent
// before it. Packet n counts with the factor 1 / (x ^ (n mod 128)), where x is
// the parity packet's own number between 128 and 255. Such factors form a
// Cauchy matrix, in which every square part can be solved: as many parity
// packets as there are packets missing give back all of them, whichever those
// are. Parity packets that cover different ranges work together too.
//
// On the wire:
//
//	[0:2] number of the first packet it covers
//	[2]   how many packets in a row it covers, up to 128
//	[3]   x
//	[4:6] combination of the lengths of these packets
//	[6:]  combination of the packets, shorter ones filled up with zeros
const (
	parityHeaderSize = 6
	parityReach      = 128
	// parityRowsKept bounds the parity packets a viewer keeps while they are
	// of no use yet, and parityKept how long it keeps one.
	parityRowsKept = 64
	parityKept     = time.Second
)

var (
	gfInverse [256]byte
	gfProduct [256][256]byte
)

func init() {
	// The field is GF(2)[x] / (x^8 + x^4 + x^3 + x^2 + 1), in which x
	// generates all elements but zero.
	var exp [510]byte
	var log [256]int
	v := 1
	for i := range 255 {
		exp[i], exp[i+255] = byte(v), byte(v)
		log[v] = i
		v <<= 1
		if v&0x100 != 0 {
			v ^= 0x11d
		}
	}
	for a := 1; a < 256; a++ {
		gfInverse[a] = exp[255-log[a]]
		for b := 1; b < 256; b++ {
			gfProduct[a][b] = exp[log[a]+log[b]]
		}
	}
}

// gfAddProduct adds factor * src to dst, which is at least as long.
func gfAddProduct(dst, src []byte, factor byte) {
	if factor == 0 {
		return
	}
	products := &gfProduct[factor]
	dst = dst[:len(src)]
	for i, b := range src {
		dst[i] ^= products[b]
	}
}

func parityFactor(x byte, n int64) byte { return gfInverse[x^byte(n&0x7f)] }

// encodeParity returns the parity packet with number x, 128 or more, over
// packets, of which the first has number first.
func encodeParity(x byte, first uint16, packets [][]byte) []byte {
	if len(packets) == 0 || len(packets) > parityReach || x < 128 {
		return nil
	}
	longest := 0
	for _, p := range packets {
		longest = max(longest, len(p))
	}
	out := make([]byte, parityHeaderSize+longest)
	binary.BigEndian.PutUint16(out, first)
	out[2] = byte(len(packets))
	out[3] = x
	for i, p := range packets {
		factor := parityFactor(x, int64(first)+int64(i))
		size := [2]byte{byte(len(p) >> 8), byte(len(p))}
		gfAddProduct(out[4:6], size[:], factor)
		gfAddProduct(out[parityHeaderSize:], p, factor)
	}
	return out
}

// parityRow is what is left of a parity packet once the packets that arrived
// are taken off: a combination of those that are missing.
type parityRow struct {
	at      time.Time
	missing []int64 // in rising order
	factors []byte  // how much of each is in sum
	pivot   int64   // the missing packet no other row holds, here with factor 1
	sum     []byte  // the length in the first two bytes, then the packet
}

func (r *parityRow) factor(n int64) byte {
	if i, ok := slices.BinarySearch(r.missing, n); ok {
		return r.factors[i]
	}
	return 0
}

// add adds factor * o to r.
func (r *parityRow) add(o *parityRow, factor byte) {
	if len(o.sum) > len(r.sum) {
		r.sum = append(r.sum, make([]byte, len(o.sum)-len(r.sum))...)
	}
	gfAddProduct(r.sum, o.sum, factor)
	for i, n := range o.missing {
		f := gfProduct[factor][o.factors[i]]
		at, ok := slices.BinarySearch(r.missing, n)
		switch {
		case !ok:
			r.missing = slices.Insert(r.missing, at, n)
			r.factors = slices.Insert(r.factors, at, f)
		case r.factors[at] == f:
			r.missing = slices.Delete(r.missing, at, at+1)
			r.factors = slices.Delete(r.factors, at, at+1)
		default:
			r.factors[at] ^= f
		}
	}
}

func (r *parityRow) scale(factor byte) {
	products := &gfProduct[factor]
	for i, b := range r.sum {
		r.sum[i] = products[b]
	}
	for i, f := range r.factors {
		r.factors[i] = products[f]
	}
}

// paritySolver works out missing packets. Its rows are kept solved as far as
// they can be: each has a packet of its own that no other row holds.
type paritySolver struct {
	rows []*parityRow
}

// add takes in a parity packet that covers the packets from first on. have
// returns the bytes of a packet that arrived.
func (p *paritySolver) add(now time.Time, first int64, raw []byte, have func(n int64) []byte) {
	count, x := int(raw[2]), raw[3]
	row := &parityRow{at: now, sum: slices.Clone(raw[4:])}
	for n := first; n < first+int64(count); n++ {
		factor := parityFactor(x, n)
		packet := have(n)
		if packet == nil {
			row.missing = append(row.missing, n)
			row.factors = append(row.factors, factor)
		} else if !row.takeOff(packet, factor) {
			return
		}
	}
	p.insert(row)
	p.rows = slices.DeleteFunc(p.rows, func(r *parityRow) bool { return now.Sub(r.at) > parityKept })
	if len(p.rows) > parityRowsKept {
		p.rows = slices.Delete(p.rows, 0, len(p.rows)-parityRowsKept)
	}
}

// takeOff takes a packet off the sum. It reports false for a packet longer than
// the parity over it, which then belongs to other packets.
func (r *parityRow) takeOff(packet []byte, factor byte) bool {
	if len(packet) > len(r.sum)-2 {
		return false
	}
	size := [2]byte{byte(len(packet) >> 8), byte(len(packet))}
	gfAddProduct(r.sum, size[:], factor)
	gfAddProduct(r.sum[2:], packet, factor)
	return true
}

func (p *paritySolver) insert(row *parityRow) {
	for _, r := range p.rows {
		if f := row.factor(r.pivot); f != 0 {
			row.add(r, f)
		}
	}
	if len(row.missing) == 0 {
		return
	}
	row.pivot = row.missing[0]
	row.scale(gfInverse[row.factors[0]])
	for _, r := range p.rows {
		if f := r.factor(row.pivot); f != 0 {
			r.add(row, f)
		}
	}
	p.rows = append(p.rows, row)
}

// arrived takes packet n off every row.
func (p *paritySolver) arrived(n int64, packet []byte) {
	var again []*parityRow
	p.rows = slices.DeleteFunc(p.rows, func(r *parityRow) bool {
		i, ok := slices.BinarySearch(r.missing, n)
		if !ok {
			return false
		}
		fits := r.takeOff(packet, r.factors[i])
		r.missing = slices.Delete(r.missing, i, i+1)
		r.factors = slices.Delete(r.factors, i, i+1)
		if fits && r.pivot != n {
			return false
		}
		if fits {
			again = append(again, r)
		}
		return true
	})
	for _, r := range again {
		p.insert(r)
	}
}

// solved returns a packet that is worked out, and forgets it.
func (p *paritySolver) solved() (n int64, packet []byte, ok bool) {
	for i, r := range p.rows {
		if len(r.missing) != 1 {
			continue
		}
		p.rows = slices.Delete(p.rows, i, i+1)
		size := int(binary.BigEndian.Uint16(r.sum))
		if size == 0 || size > len(r.sum)-2 {
			return p.solved() // no packet looks like this
		}
		return r.missing[0], r.sum[2 : 2+size], true
	}
	return 0, nil, false
}

const (
	// parityAge is how old a packet can be that parity still protects. After
	// that the viewer has asked for it.
	parityAge = 150 * time.Millisecond
	// parityEvery is how many packets of one large picture go without parity
	// at most.
	parityEvery = 64
)

// parityPlan decides how many parity packets go along.
type parityPlan struct {
	number byte    // of the next parity packet
	owed   float64 // parity packets for what has been sent
	alone  int     // packets since the last one
}

// parityShare returns how many parity packets go with one of a picture. On a
// short road the viewer asks for a lost packet and has it before anyone
// notices; on a long one that takes a whole round trip, in which nothing moves.
func parityShare(loss float64, rtt time.Duration) float64 {
	switch {
	case rtt < 30*time.Millisecond:
		return 0
	case loss >= 0.03:
		return 0.3
	case loss >= 0.007:
		return 0.2
	case loss >= 0.001:
		return 0.12
	case rtt >= 60*time.Millisecond:
		// Of many packets one is lost now and then on any long road.
		return 0.05
	}
	return 0
}

// due is called after every packet, and returns how many parity packets follow
// it. last is set after the last packet of a picture.
func (p *parityPlan) due(last bool, loss float64, rtt time.Duration, rate float64) int {
	p.owed += parityShare(loss, rtt)
	p.alone++
	if !last && p.alone < parityEvery {
		return 0
	}
	rows := int(p.owed)
	if rows == 0 && loss >= 0.001 && rtt >= 30*time.Millisecond && rate >= 3_000_000 {
		// Also a small picture gets its own, where that costs little.
		rows = 1
	}
	if rows > 0 {
		p.owed = max(0, p.owed-float64(rows))
		p.alone = 0
	}
	return rows
}
