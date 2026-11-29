package protowire

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func appendVarint(dst []byte, v uint64) []byte {
	var buf [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(buf[:], v)
	return append(dst, buf[:n]...)
}

func appendTag(dst []byte, fieldNum int, wireType int) []byte {
	return appendVarint(dst, uint64(fieldNum<<3|wireType))
}

func appendBytesField(dst []byte, fieldNum int, payload []byte) []byte {
	dst = appendTag(dst, fieldNum, 2)
	dst = appendVarint(dst, uint64(len(payload)))
	return append(dst, payload...)
}

func TestParseAndAccessors(t *testing.T) {
	// Nested google.protobuf.Timestamp: sec=1700000001, nanos=250_000_000.
	var ts []byte
	ts = appendTag(ts, 1, 0)
	ts = appendVarint(ts, 1700000001)
	ts = appendTag(ts, 2, 0)
	ts = appendVarint(ts, 250_000_000)

	var msg []byte
	// Field 1: repeated varints (0 and 42).
	msg = appendTag(msg, 1, 0)
	msg = appendVarint(msg, 0)
	msg = appendTag(msg, 1, 0)
	msg = appendVarint(msg, 42)
	// Field 2: fixed64 (wire type 1, skipped).
	msg = appendTag(msg, 2, 1)
	msg = append(msg, 1, 2, 3, 4, 5, 6, 7, 8)
	// Field 3: fixed32 (wire type 5, skipped).
	msg = appendTag(msg, 3, 5)
	msg = append(msg, 9, 10, 11, 12)
	// Field 4: UTF-8 string with surrounding whitespace.
	msg = appendBytesField(msg, 4, []byte("  hello kong \n"))
	// Field 5: embedded Timestamp message.
	msg = appendBytesField(msg, 5, ts)
	// Field 6: varint larger than JS safe integer (1<<53) -> parsed without error, IsNum=false.
	msg = appendTag(msg, 6, 0)
	msg = appendVarint(msg, uint64(1)<<53)
	// Field 7: empty bytes field.
	msg = appendBytesField(msg, 7, nil)

	fields, err := Parse(msg)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if len(fields[1]) != 2 || fields[1][0].NumVal != 0 || fields[1][1].NumVal != 42 {
		t.Fatalf("unexpected field 1 occurrences: %+v", fields[1])
	}
	if got := NumberAt(fields, 1); got != 0 {
		t.Fatalf("NumberAt(1) = %d, want 0", got)
	}
	if got := NumberAt(fields, 99); got != 0 {
		t.Fatalf("missing NumberAt(99) = %d, want 0", got)
	}
	if len(fields[2]) != 0 || len(fields[3]) != 0 {
		t.Fatalf("fixed64/fixed32 fields should be skipped, got f2=%v f3=%v", fields[2], fields[3])
	}
	if len(fields[6]) != 1 || fields[6][0].IsNum {
		t.Fatalf("expected field 6 (>2^53-1) to mark IsNum=false, got %+v", fields[6])
	}
	if got := NumberAt(fields, 6); got != 0 {
		t.Fatalf("NumberAt(6) = %d, want 0 when IsNum=false", got)
	}

	txt, err := TextAt(fields, 4)
	if err != nil || txt != "hello kong" {
		t.Fatalf("TextAt(4) = (%q, %v), want (%q, nil)", txt, err, "hello kong")
	}
	if b := BytesAt(fields, 7); b == nil || len(b) != 0 {
		t.Fatalf("BytesAt(7) = %v, want empty non-nil slice", b)
	}
	if b := BytesAt(fields, 99); b != nil {
		t.Fatalf("BytesAt(99) = %v, want nil", b)
	}

	nested, err := Nested(fields, 5)
	if err != nil || nested == nil {
		t.Fatalf("Nested(5) = (%v, %v), want non-nil", nested, err)
	}
	ms := TimestampMs(nested)
	if ms == nil || *ms != 1700000001250 {
		t.Fatalf("TimestampMs = %v, want 1700000001250", ms)
	}
	ns := TimestampNs(nested)
	if ns == nil || *ns != 1700000001250000000 {
		t.Fatalf("TimestampNs = %v, want 1700000001250000000", ns)
	}
	if missing, err := Nested(fields, 99); err != nil || missing != nil {
		t.Fatalf("Nested(99) = (%v, %v), want (nil, nil)", missing, err)
	}
	if TimestampMs(nil) != nil || TimestampNs(nil) != nil {
		t.Fatal("nil Timestamp fields must return nil")
	}
	if TimestampMs(Fields{}) != nil || TimestampNs(Fields{}) != nil {
		t.Fatal("zero-second Timestamp must return nil")
	}
}

func TestParseAndTextAtErrors(t *testing.T) {
	cases := []struct {
		name string
		raw  []byte
	}{
		{"zero_tag", []byte{0x00}},
		{"zero_field_num", []byte{0x02, 0x00}},
		{"truncated_varint", []byte{0x08, 0x80}},
		{"overlong_varint", bytes.Repeat([]byte{0x80}, 10)},
		{"unsupported_wire_3", []byte{(1 << 3) | 3}},
		{"unsupported_wire_4", []byte{(1 << 3) | 4}},
		{"truncated_fixed64", []byte{(1 << 3) | 1, 1, 2, 3}},
		{"truncated_fixed32", []byte{(1 << 3) | 5, 1, 2}},
		{"truncated_bytes", []byte{(1 << 3) | 2, 0x05, 'a', 'b'}},
		{"oversized_length", append(appendTag(nil, 1, 2), 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x7f)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Parse(tc.raw); err == nil {
				t.Fatalf("Parse(%s) succeeded, want error", tc.name)
			}
		})
	}

	// Invalid UTF-8 bytes parse cleanly at wire layer, but TextAt rejects them.
	raw := appendBytesField(nil, 1, []byte{0xff, 0xfe, 0xfd})
	fields, err := Parse(raw)
	if err != nil {
		t.Fatalf("Parse invalid UTF-8 bytes failed: %v", err)
	}
	if _, err := TextAt(fields, 1); err == nil {
		t.Fatal("TextAt on invalid UTF-8 succeeded, want error")
	}
}
