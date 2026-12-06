package protowire

import (
	"bytes"
	"encoding/binary"
	"math"
	"math/big"
	"testing"

	"pgregory.net/rapid"
)

// The oracles in this file never call back into the decoder: wire bytes are
// produced with encoding/binary, expected values are kept in a plain model
// slice, and timestamp arithmetic is checked with math/big.

const maxSafeInteger = uint64(1)<<53 - 1

type propWireField struct {
	num     int
	wire    int
	varint  uint64
	payload []byte
}

func propEncodeField(dst []byte, f propWireField) []byte {
	dst = binary.AppendUvarint(dst, uint64(f.num)<<3|uint64(f.wire))
	switch f.wire {
	case 0:
		dst = binary.AppendUvarint(dst, f.varint)
	case 1, 5:
		dst = append(dst, f.payload...)
	case 2:
		dst = binary.AppendUvarint(dst, uint64(len(f.payload)))
		dst = append(dst, f.payload...)
	}
	return dst
}

func propWireFieldGen() *rapid.Generator[propWireField] {
	return rapid.Custom(func(t *rapid.T) propWireField {
		f := propWireField{
			// Field numbers stay inside the protobuf range [1, 2^29-1]; a few
			// small numbers are favoured so repeated fields actually occur.
			num:  rapid.OneOf(rapid.IntRange(1, 4), rapid.IntRange(1, 1<<29-1)).Draw(t, "num"),
			wire: rapid.SampledFrom([]int{0, 0, 1, 2, 2, 5}).Draw(t, "wire"),
		}
		switch f.wire {
		case 0:
			f.varint = rapid.OneOf(
				rapid.Uint64Range(0, maxSafeInteger),
				rapid.Uint64Range(maxSafeInteger+1, math.MaxUint64),
				rapid.SampledFrom([]uint64{0, 1, 127, 128, maxSafeInteger, maxSafeInteger + 1, math.MaxUint64}),
			).Draw(t, "varint")
		case 1:
			f.payload = rapid.SliceOfN(rapid.Byte(), 8, 8).Draw(t, "fixed64")
		case 5:
			f.payload = rapid.SliceOfN(rapid.Byte(), 4, 4).Draw(t, "fixed32")
		case 2:
			f.payload = rapid.SliceOfN(rapid.Byte(), 0, 40).Draw(t, "bytes")
		}
		return f
	})
}

// A message built from any list of well-formed fields decodes to exactly the
// varint and length-delimited occurrences that were written, per field number
// and in wire order; fixed-width fields are skipped without disturbing them.
func TestProp_ParseRoundTripPreservesWireOrder(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		fields := rapid.SliceOfN(propWireFieldGen(), 0, 24).Draw(t, "fields")
		var raw []byte
		want := make(Fields)
		for _, f := range fields {
			raw = propEncodeField(raw, f)
			switch f.wire {
			case 0:
				if f.varint <= maxSafeInteger {
					want[f.num] = append(want[f.num], FieldVal{NumVal: int64(f.varint), IsNum: true})
				} else {
					want[f.num] = append(want[f.num], FieldVal{})
				}
			case 2:
				want[f.num] = append(want[f.num], FieldVal{Bytes: f.payload, IsByte: true})
			}
		}

		got, err := Parse(raw)
		if err != nil {
			t.Fatalf("Parse(% x) failed: %v", raw, err)
		}
		if len(got) != len(want) {
			t.Fatalf("decoded %d field numbers, want %d", len(got), len(want))
		}
		for num, wantVals := range want {
			gotVals := got[num]
			if len(gotVals) != len(wantVals) {
				t.Fatalf("field %d: %d occurrences, want %d", num, len(gotVals), len(wantVals))
			}
			for i := range wantVals {
				g, w := gotVals[i], wantVals[i]
				if g.IsNum != w.IsNum || g.NumVal != w.NumVal || g.IsByte != w.IsByte || !bytes.Equal(g.Bytes, w.Bytes) {
					t.Fatalf("field %d occurrence %d = %+v, want %+v", num, i, g, w)
				}
			}
		}
	})
}

// Cutting a well-formed message anywhere never panics and never yields a
// field that was not completely present in the prefix.
func TestProp_ParseTruncationNeverInventsFields(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		fields := rapid.SliceOfN(propWireFieldGen(), 1, 12).Draw(t, "fields")
		var raw []byte
		boundaries := []int{0}
		for _, f := range fields {
			raw = propEncodeField(raw, f)
			boundaries = append(boundaries, len(raw))
		}
		cut := rapid.IntRange(0, len(raw)).Draw(t, "cut")
		got, err := Parse(raw[:cut])
		onBoundary := false
		complete := 0
		for i, b := range boundaries {
			if b == cut {
				onBoundary = true
			}
			if b <= cut {
				complete = i
			}
		}
		if onBoundary && err != nil {
			t.Fatalf("prefix ending on a field boundary must parse, got %v", err)
		}
		if !onBoundary && err == nil {
			t.Fatalf("prefix cut inside a field (cut=%d of %d) parsed without error", cut, len(raw))
		}
		if err != nil {
			return
		}
		decoded := 0
		for _, vals := range got {
			decoded += len(vals)
		}
		stored := 0
		for _, f := range fields[:complete] {
			if f.wire == 0 || f.wire == 2 {
				stored++
			}
		}
		if decoded != stored {
			t.Fatalf("decoded %d values from a prefix holding %d complete stored fields", decoded, stored)
		}
	})
}

func propCheckVarintAgainstStdlib(t interface{ Fatalf(string, ...any) }, raw []byte) {
	wantVal, n := binary.Uvarint(raw)
	off := 0
	got, ok, err := readVarint(raw, &off)
	if n <= 0 {
		if err == nil {
			t.Fatalf("readVarint(% x) accepted input that binary.Uvarint rejects (n=%d)", raw, n)
		}
		return
	}
	if err != nil {
		t.Fatalf("readVarint(% x) failed: %v, binary.Uvarint read %d bytes", raw, err, n)
	}
	if off != n {
		t.Fatalf("readVarint(% x) consumed %d bytes, want %d", raw, off, n)
	}
	if wantVal <= maxSafeInteger {
		if !ok || got != int64(wantVal) {
			t.Fatalf("readVarint(% x) = (%d, %v), want (%d, true)", raw, got, ok, wantVal)
		}
		return
	}
	if ok || got != 0 {
		t.Fatalf("readVarint(% x) = (%d, %v), want (0, false) above 2^53-1", raw, got, ok)
	}
}

// readVarint agrees with encoding/binary on which inputs are valid, how many
// bytes they span and their value, and reports values above 2^53-1 as "not a
// safe number" instead of truncating them.
func TestProp_VarintAgreesWithEncodingBinary(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		var raw []byte
		if rapid.Bool().Draw(t, "wellFormed") {
			raw = binary.AppendUvarint(nil, rapid.Uint64().Draw(t, "value"))
			raw = append(raw, rapid.SliceOfN(rapid.Byte(), 0, 3).Draw(t, "tail")...)
			if rapid.Bool().Draw(t, "truncate") {
				raw = raw[:rapid.IntRange(0, len(raw)).Draw(t, "cut")]
			}
		} else {
			raw = rapid.SliceOfN(rapid.Byte(), 0, 12).Draw(t, "raw")
		}
		propCheckVarintAgainstStdlib(t, raw)
	})
}

// Domain: every input of length 0, 1 and 2 (1 + 256 + 65,536 = 65,793 byte
// strings), plus every 10-byte varint whose final byte ranges over all 256
// values (the only place where the 64-bit overflow rule applies).
func TestProof_VarintShortInputsAndOverflowByte(t *testing.T) {
	propCheckVarintAgainstStdlib(t, nil)
	for a := 0; a < 256; a++ {
		propCheckVarintAgainstStdlib(t, []byte{byte(a)})
		for b := 0; b < 256; b++ {
			propCheckVarintAgainstStdlib(t, []byte{byte(a), byte(b)})
		}
	}
	for last := 0; last < 256; last++ {
		raw := bytes.Repeat([]byte{0xff}, 9)
		raw = append(raw, byte(last), 0x00)
		propCheckVarintAgainstStdlib(t, raw)
	}
}

func propTimestampMessage(sec, nanos uint64) Fields {
	var raw []byte
	raw = propEncodeField(raw, propWireField{num: 1, wire: 0, varint: sec})
	raw = propEncodeField(raw, propWireField{num: 2, wire: 0, varint: nanos})
	fields, err := Parse(raw)
	if err != nil {
		panic(err)
	}
	return fields
}

func propCheckTimestamp(t interface{ Fatalf(string, ...any) }, sec, nanos uint64) {
	msg := propTimestampMessage(sec, nanos)
	bigSec := new(big.Int).SetUint64(sec)
	bigNanos := new(big.Int).SetUint64(nanos)

	wantNs := new(big.Int).Mul(bigSec, big.NewInt(1_000_000_000))
	wantNs.Add(wantNs, bigNanos)
	wantMs := new(big.Int).Mul(bigSec, big.NewInt(1000))
	wantMs.Add(wantMs, new(big.Int).Div(bigNanos, big.NewInt(1_000_000)))

	gotMs := TimestampMs(msg)
	gotNs := TimestampNs(msg)
	if sec == 0 {
		if gotMs != nil || gotNs != nil {
			t.Fatalf("zero seconds must decode as absent, got ms=%v ns=%v", gotMs, gotNs)
		}
		return
	}
	if !wantMs.IsInt64() {
		t.Fatalf("test domain error: %s ms does not fit int64", wantMs)
	}
	if gotMs == nil || *gotMs != wantMs.Int64() {
		t.Fatalf("TimestampMs(sec=%d nanos=%d) = %v, want %s", sec, nanos, gotMs, wantMs)
	}
	if !wantNs.IsInt64() {
		if gotNs != nil {
			t.Fatalf("TimestampNs(sec=%d nanos=%d) = %d, but the true value %s does not fit int64", sec, nanos, *gotNs, wantNs)
		}
		return
	}
	if gotNs == nil || *gotNs != wantNs.Int64() {
		t.Fatalf("TimestampNs(sec=%d nanos=%d) = %v, want %s", sec, nanos, gotNs, wantNs)
	}
	if *gotNs/1_000_000 != *gotMs {
		t.Fatalf("TimestampNs/1e6 = %d disagrees with TimestampMs = %d", *gotNs/1_000_000, *gotMs)
	}
}

// A decoded timestamp is either the exact Unix time or absent; it never wraps
// around int64. Seconds and nanos range over everything the varint decoder can
// hand back (0..2^53-1).
func TestProp_TimestampIsExactOrAbsent(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		secGen := rapid.OneOf(
			rapid.Uint64Range(0, 4_102_444_800),             // up to year 2100
			rapid.Uint64Range(9_223_372_000, 9_223_372_100), // around the int64 nanosecond limit
			rapid.Uint64Range(0, maxSafeInteger),
		)
		nanosGen := rapid.OneOf(rapid.Uint64Range(0, 999_999_999), rapid.Uint64Range(0, maxSafeInteger))
		propCheckTimestamp(t, secGen.Draw(t, "sec"), nanosGen.Draw(t, "nanos"))
	})
}

// Shrunk counterexample found by TestProp_TimestampIsExactOrAbsent: the first
// second whose nanosecond value exceeds int64 (2262-04-11T23:47:17Z) used to
// come back as a negative number.
func TestTimestampNsBeyondInt64RangeIsAbsent(t *testing.T) {
	const lastSafeSecond = uint64(math.MaxInt64 / 1_000_000_000)
	propCheckTimestamp(t, lastSafeSecond, 854_775_807)
	propCheckTimestamp(t, lastSafeSecond, 854_775_808)
	propCheckTimestamp(t, lastSafeSecond+1, 0)
	propCheckTimestamp(t, maxSafeInteger, maxSafeInteger)
	if got := TimestampNs(propTimestampMessage(lastSafeSecond+1, 0)); got != nil {
		t.Fatalf("TimestampNs past the int64 range = %d, want nil", *got)
	}
}

// Parse never panics, never reads outside its input, and every value it hands
// back is either a safe integer, a slice of the input, or an explicit
// "too large" marker.
func FuzzParse(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{0x00})
	f.Add([]byte{0x08, 0x96, 0x01})
	f.Add([]byte{0x12, 0x03, 'a', 'b', 'c'})
	f.Add([]byte{0x12, 0x7f})
	f.Add([]byte{0x0a, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x7f})
	f.Add([]byte{0x09, 1, 2, 3, 4, 5, 6, 7, 8, 0x0d, 1, 2, 3, 4})
	f.Add(bytes.Repeat([]byte{0x80}, 11))
	f.Add([]byte{0x2a, 0x06, 0x08, 0x81, 0xb4, 0xcf, 0xaa, 0x06})
	f.Fuzz(func(t *testing.T, raw []byte) {
		fields, err := Parse(raw)
		if err != nil {
			if fields != nil {
				t.Fatalf("Parse returned fields together with error %v", err)
			}
			return
		}
		total := 0
		for num, vals := range fields {
			if num <= 0 {
				t.Fatalf("decoded non-positive field number %d", num)
			}
			for _, v := range vals {
				if v.IsNum && v.IsByte {
					t.Fatalf("field %d is both a number and bytes", num)
				}
				if v.IsNum && (v.NumVal < 0 || uint64(v.NumVal) > maxSafeInteger) {
					t.Fatalf("field %d number %d outside [0, 2^53-1]", num, v.NumVal)
				}
				if !v.IsNum && v.NumVal != 0 {
					t.Fatalf("field %d carries NumVal %d without IsNum", num, v.NumVal)
				}
				total += len(v.Bytes)
			}
			_ = NumberAt(fields, num)
			_ = BytesAt(fields, num)
			_, _ = TextAt(fields, num)
			if nested, nErr := Nested(fields, num); nErr == nil {
				_ = TimestampMs(nested)
				_ = TimestampNs(nested)
			}
		}
		if total > len(raw) {
			t.Fatalf("decoded %d payload bytes from a %d-byte input", total, len(raw))
		}
		if ms, ns := TimestampMs(fields), TimestampNs(fields); ns != nil {
			if ms == nil || *ns < 0 || *ns/1_000_000 != *ms {
				t.Fatalf("inconsistent timestamp: ms=%v ns=%d", ms, *ns)
			}
		}
	})
}
