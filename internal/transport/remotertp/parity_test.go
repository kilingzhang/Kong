package remotertp

import (
	"bytes"
	"encoding/binary"
	"slices"
	"testing"
	"time"

	"pgregory.net/rapid"
)

// TestProof_GFProductIsMultiplicationModuloThePolynomial compares the tables
// with the definition, for all 65,536 pairs.
func TestProof_GFProductIsMultiplicationModuloThePolynomial(t *testing.T) {
	for a := range 256 {
		for b := range 256 {
			want := 0
			for bit := range 8 {
				if b&(1<<bit) != 0 {
					want ^= a << bit
				}
			}
			for bit := 15; bit >= 8; bit-- {
				if want&(1<<bit) != 0 {
					want ^= 0x11d << (bit - 8)
				}
			}
			if got := gfProduct[a][b]; int(got) != want {
				t.Fatalf("%d * %d = %d, want %d", a, b, got, want)
			}
		}
		if a > 0 && gfProduct[a][gfInverse[a]] != 1 {
			t.Fatalf("%d has the wrong inverse %d", a, gfInverse[a])
		}
	}
}

// TestProof_ParityGivesBackAsManyPacketsAsItHas loses every possible set of
// packets, over windows of up to 7 packets with up to 3 parity packets, and
// lets the parity come first, last and in between.
func TestProof_ParityGivesBackAsManyPacketsAsItHas(t *testing.T) {
	const first = 126 // the factors repeat after 128 packets
	cases := 0
	for size := 1; size <= 7; size++ {
		packets := make([][]byte, size)
		for i := range packets {
			packets[i] = bytes.Repeat([]byte{byte(31*i + 7)}, 5+3*i)
		}
		for rows := 1; rows <= 3; rows++ {
			var parity [][]byte
			for row := range rows {
				parity = append(parity, encodeParity(byte(254+row)|128, first, packets))
			}
			for lost := range 1 << size {
				for when := 0; when <= size; when++ {
					cases++
					here := map[int64][]byte{}
					var p paritySolver
					solve := func() {
						for {
							n, packet, ok := p.solved()
							if !ok {
								return
							}
							if want := packets[n-first]; !bytes.Equal(packet, want) {
								t.Fatalf("size=%d rows=%d lost=%b: packet %d came back wrong", size, rows, lost, n)
							}
							here[n] = packet
						}
					}
					for i := 0; i <= size; i++ {
						if i == when {
							for _, raw := range parity {
								p.add(time.Time{}, first, raw, func(n int64) []byte { return here[n] })
							}
						}
						if i < size && lost&(1<<i) == 0 {
							n := int64(first + i)
							if here[n] == nil {
								here[n] = packets[i]
								p.arrived(n, packets[i])
							}
						}
						solve()
					}
					missing := 0
					for i := range size {
						if here[int64(first+i)] == nil {
							missing++
						}
					}
					count := 0
					for i := range size {
						count += lost >> i & 1
					}
					if count <= rows && missing > 0 {
						t.Fatalf("size=%d rows=%d lost=%b when=%d: %d packets are still missing", size, rows, lost, when, missing)
					}
					if count > rows && missing != count {
						t.Fatalf("size=%d rows=%d lost=%b when=%d: %d packets missing, %d were lost", size, rows, lost, when, missing, count)
					}
				}
			}
		}
	}
	t.Logf("%d cases", cases)
}

// determined returns which of the missing packets the parity packets decide,
// worked out the slow way: with all rows at once.
func determined(rows [][]byte) []int {
	var out []int
	width := 0
	if len(rows) > 0 {
		width = len(rows[0])
	}
	rank := 0
	for column := 0; column < width && rank < len(rows); column++ {
		pivot := -1
		for i := rank; i < len(rows); i++ {
			if rows[i][column] != 0 {
				pivot = i
				break
			}
		}
		if pivot < 0 {
			continue
		}
		rows[rank], rows[pivot] = rows[pivot], rows[rank]
		inverse := gfInverse[rows[rank][column]]
		for i := range rows[rank] {
			rows[rank][i] = gfProduct[inverse][rows[rank][i]]
		}
		for i := range rows {
			if f := rows[i][column]; i != rank && f != 0 {
				gfAddProduct(rows[i], rows[rank], f)
			}
		}
		rank++
	}
	for _, row := range rows[:rank] {
		at, others := -1, false
		for i, f := range row {
			if f != 0 && at < 0 {
				at = i
			} else if f != 0 {
				others = true
			}
		}
		if at >= 0 && !others {
			out = append(out, at)
		}
	}
	return out
}

// TestProp_ParityOverAnyRangesGivesBackAllItCan sends a stream whose parity
// packets cover ranges that overlap in any way, loses some of both, and lets
// everything come in any order.
func TestProp_ParityOverAnyRangesGivesBackAllItCan(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		const packets = 40
		first := int64(rapid.IntRange(0, 1<<17).Draw(t, "first"))
		sent := make([][]byte, packets)
		lost := make([]bool, packets)
		for i := range sent {
			sent[i] = rapid.SliceOfN(rapid.Byte(), 1, 24).Draw(t, "packet")
			lost[i] = rapid.IntRange(0, 3).Draw(t, "lost") == 0
		}
		type parity struct {
			from, count int
			raw         []byte
		}
		var rows []parity
		for x := range rapid.IntRange(1, 16).Draw(t, "rows") {
			from := rapid.IntRange(0, packets-1).Draw(t, "from")
			count := rapid.IntRange(1, packets-from).Draw(t, "count")
			rows = append(rows, parity{from, count, encodeParity(128+byte(x), uint16(first)+uint16(from), sent[from:from+count])})
		}

		here := map[int64][]byte{}
		var p paritySolver
		order := rapid.Permutation(slices.Collect(func(yield func(int) bool) {
			for i := range packets + len(rows) {
				if !yield(i) {
					return
				}
			}
		})).Draw(t, "order")
		for _, i := range order {
			if i >= packets {
				row := rows[i-packets]
				p.add(time.Time{}, first+int64(row.from), row.raw, func(n int64) []byte { return here[n] })
			} else if n := first + int64(i); !lost[i] && here[n] == nil {
				here[n] = sent[i]
				p.arrived(n, sent[i])
			}
			for {
				n, packet, ok := p.solved()
				if !ok {
					break
				}
				if here[n] != nil || !bytes.Equal(packet, sent[n-first]) {
					t.Fatalf("packet %d came back wrong or twice", n-first)
				}
				here[n] = packet
			}
		}

		var matrix [][]byte
		for x, row := range rows {
			factors := make([]byte, packets)
			for i := row.from; i < row.from+row.count; i++ {
				if lost[i] {
					factors[i] = parityFactor(128+byte(x), first+int64(i))
				}
			}
			matrix = append(matrix, factors)
		}
		can := determined(matrix)
		for i := range packets {
			if lost[i] != (here[first+int64(i)] == nil) && !slices.Contains(can, i) {
				t.Fatalf("packet %d came back without enough parity", i)
			}
		}
		for _, i := range can {
			if here[first+int64(i)] == nil {
				t.Fatalf("packet %d is missing although the parity decides it", i)
			}
		}
	})
}

func TestEncodeParityRefusesWhatNoViewerTakes(t *testing.T) {
	packet := [][]byte{{1, 2, 3}}
	if encodeParity(127, 0, packet) != nil {
		t.Error("a parity number below 128 was accepted")
	}
	if encodeParity(128, 0, nil) != nil {
		t.Error("parity over nothing was made")
	}
	if encodeParity(128, 0, slices.Repeat(packet, parityReach+1)) != nil {
		t.Error("parity over more packets than it can reach was made")
	}
	raw := encodeParity(255, 7, slices.Repeat(packet, parityReach))
	if binary.BigEndian.Uint16(raw) != 7 || raw[2] != parityReach || raw[3] != 255 || len(raw) != parityHeaderSize+3 {
		t.Errorf("unexpected header % x", raw[:parityHeaderSize])
	}
}

func TestParityPlan(t *testing.T) {
	const long, short = 90 * time.Millisecond, 5 * time.Millisecond
	sent := func(pictures, packets int, loss float64, rtt time.Duration, rate float64) (rows int) {
		var p parityPlan
		for range pictures {
			for i := range packets {
				rows += p.due(i == packets-1, loss, rtt, rate)
			}
		}
		return rows
	}
	if n := sent(100, 10, 0.05, short, 10e6); n != 0 {
		t.Errorf("%d parity packets on a short road, where a lost packet comes again before anyone notices", n)
	}
	if n := sent(100, 10, 0.05, long, 10e6); n < 290 || n > 310 {
		t.Errorf("%d parity packets for 1000 on a bad long road, want about 300", n)
	}
	if n := sent(100, 10, 0, long, 10e6); n < 45 || n > 55 {
		t.Errorf("%d parity packets for 1000 on a good long road, want about 50", n)
	}
	if n := sent(100, 1, 0.01, long, 10e6); n != 100 {
		t.Errorf("%d parity packets for 100 pictures of one packet, want one each", n)
	}
	if n := sent(100, 1, 0.01, long, 1e6); n > 25 {
		t.Errorf("%d parity packets for 100 small pictures on a slow road", n)
	}
	// A large picture gets its first parity on the way, not only at its end.
	var p parityPlan
	for i := range 2 * parityEvery {
		if p.due(false, 0.05, long, 10e6) > 0 {
			if i >= parityEvery {
				t.Errorf("the first parity came after %d packets", i+1)
			}
			return
		}
	}
	t.Error("a large picture got no parity on the way")
}
