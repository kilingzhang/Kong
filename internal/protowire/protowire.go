package protowire

import (
	"fmt"
	"math"
	"strings"
	"unicode/utf8"
)

// FieldVal stores one decoded raw protobuf wire field value (varint or length-delimited bytes).
type FieldVal struct {
	NumVal int64
	IsNum  bool
	Bytes  []byte
	IsByte bool
}

// Fields maps protobuf field numbers to decoded occurrences in wire order.
type Fields map[int][]FieldVal

func readVarint(b []byte, offset *int) (int64, bool, error) {
	var val uint64
	for shift := 0; shift < 70; shift += 7 {
		if *offset >= len(b) || (shift == 63 && b[*offset] > 1) {
			return 0, false, fmt.Errorf("invalid protobuf varint")
		}
		by := b[*offset]
		*offset++
		val |= uint64(by&0x7f) << shift
		if by < 0x80 {
			const maxSafeJS = uint64(1)<<53 - 1
			if val > maxSafeJS {
				return 0, false, nil
			}
			return int64(val), true, nil
		}
	}
	return 0, false, fmt.Errorf("invalid protobuf varint")
}

// Parse decodes raw protobuf wire bytes into a map of field numbers to values.
func Parse(b []byte) (Fields, error) {
	out := make(Fields)
	off := 0
	for off < len(b) {
		tag, ok, err := readVarint(b, &off)
		if err != nil {
			return nil, err
		}
		if !ok || tag <= 0 {
			return nil, fmt.Errorf("invalid protobuf field tag")
		}
		num := int(tag >> 3)
		wire := int(tag & 7)
		if num <= 0 {
			return nil, fmt.Errorf("invalid protobuf field number")
		}
		switch wire {
		case 0:
			v, vOK, err := readVarint(b, &off)
			if err != nil {
				return nil, err
			}
			out[num] = append(out[num], FieldVal{NumVal: v, IsNum: vOK})
		case 1, 5, 2:
			var length int
			if wire == 2 {
				l, lOK, err := readVarint(b, &off)
				if err != nil {
					return nil, err
				}
				if !lOK || l < 0 {
					return nil, fmt.Errorf("invalid protobuf field length")
				}
				length = int(l)
			} else if wire == 1 {
				length = 8
			} else {
				length = 4
			}
			if length > len(b)-off {
				return nil, fmt.Errorf("truncated protobuf field")
			}
			sub := b[off : off+length]
			off += length
			if wire != 2 {
				continue
			}
			out[num] = append(out[num], FieldVal{Bytes: sub, IsByte: true})
		default:
			return nil, fmt.Errorf("unsupported protobuf wire type %d", wire)
		}
	}
	return out, nil
}

// NumberAt returns the first integer varint at field key, or 0 if missing.
func NumberAt(m Fields, key int) int64 {
	entries := m[key]
	if len(entries) > 0 && entries[0].IsNum {
		return entries[0].NumVal
	}
	return 0
}

// BytesAt returns the first length-delimited byte slice at field key, or nil.
func BytesAt(m Fields, key int) []byte {
	entries := m[key]
	if len(entries) > 0 && entries[0].IsByte {
		return entries[0].Bytes
	}
	return nil
}

// Nested decodes an embedded protobuf message stored at field key.
func Nested(m Fields, key int) (Fields, error) {
	b := BytesAt(m, key)
	if b == nil {
		return nil, nil
	}
	return Parse(b)
}

// TextAt returns a trimmed UTF-8 string stored at field key.
func TextAt(m Fields, key int) (string, error) {
	b := BytesAt(m, key)
	if b == nil {
		return "", nil
	}
	if !utf8.Valid(b) {
		return "", fmt.Errorf("invalid utf-8 in protobuf string")
	}
	return strings.TrimSpace(string(b)), nil
}

// TimestampMs decodes a google.protobuf.Timestamp message into Unix milliseconds.
func TimestampMs(m Fields) *int64 {
	if m == nil {
		return nil
	}
	sec := NumberAt(m, 1)
	if sec <= 0 {
		return nil
	}
	ms := sec*1000 + NumberAt(m, 2)/1_000_000
	return &ms
}

// TimestampNs decodes a google.protobuf.Timestamp message into Unix nanoseconds.
// Timestamps past the int64 nanosecond range (after 2262-04-11) are reported
// as absent instead of wrapping around to a negative value.
func TimestampNs(m Fields) *int64 {
	if m == nil {
		return nil
	}
	sec := NumberAt(m, 1)
	if sec <= 0 {
		return nil
	}
	nanos := NumberAt(m, 2)
	if nanos < 0 || sec > (math.MaxInt64-nanos)/1_000_000_000 {
		return nil
	}
	ns := sec*1_000_000_000 + nanos
	return &ns
}
