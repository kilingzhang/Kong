//go:build !ios && !android

package macnotices

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"time"
	"unicode/utf16"
)

// macEpoch is Apple's reference date, 2001-01-01, in Unix seconds.
const macEpoch = 978307200

// maxPlistDepth ends a file whose objects hold each other.
const maxPlistDepth = 64

var errPlist = errors.New("not a readable property list")

// parsePlist reads a binary property list, as far as the records of
// Notification Center need it: map[string]any, []any, string, float64 for
// every number, bool, time.Time, []byte, and nil.
func parsePlist(buf []byte) (v any, err error) {
	if len(buf) < 40 || string(buf[:8]) != "bplist00" {
		return nil, errPlist
	}
	t := len(buf) - 32
	p := &plist{buf: buf[:t], offsetSize: int(buf[t+6]), refSize: int(buf[t+7])}
	count, top, table := binary.BigEndian.Uint64(buf[t+8:]), binary.BigEndian.Uint64(buf[t+16:]), binary.BigEndian.Uint64(buf[t+24:])
	size := uint64(t)
	if p.offsetSize < 1 || p.offsetSize > 8 || p.refSize < 1 || p.refSize > 8 || count == 0 || count > size || top >= count || table > size || count*uint64(p.offsetSize) > size-table {
		return nil, errPlist
	}
	p.count, p.table = int(count), int(table)
	// Every read below is a slice of buf, so a damaged file ends here.
	defer func() {
		if r := recover(); r != nil {
			v, err = nil, fmt.Errorf("%w: %v", errPlist, r)
		}
	}()
	return p.read(int(top), 0)
}

type plist struct {
	buf                 []byte
	offsetSize, refSize int
	count, table        int
}

func (p *plist) uint(at, size int) uint64 {
	v := uint64(0)
	for _, b := range p.buf[at : at+size] {
		v = v<<8 | uint64(b)
	}
	return v
}

// index is a number that points into the file.
func (p *plist) index(at, size int) int {
	v := p.uint(at, size)
	if v > uint64(len(p.buf)) {
		panic("out of range")
	}
	return int(v)
}

// span is the length of an object and where it starts. 15 in the marker means
// that a number with the length follows.
func (p *plist) span(at int) (n, start int) {
	if n = int(p.buf[at] & 0x0f); n != 0x0f {
		return n, at + 1
	}
	size := 1 << (p.buf[at+1] & 0x0f)
	return p.index(at+2, size), at + 2 + size
}

func (p *plist) read(ref, depth int) (any, error) {
	if ref < 0 || ref >= p.count || depth > maxPlistDepth {
		return nil, errPlist
	}
	at := p.index(p.table+ref*p.offsetSize, p.offsetSize)
	marker := p.buf[at]
	size := 1 << (marker & 0x0f)
	switch marker >> 4 {
	case 0x0:
		switch marker {
		case 0x08:
			return false, nil
		case 0x09:
			return true, nil
		}
		return nil, nil
	case 0x1:
		if size > 8 {
			return float64(int64(p.uint(at+1+size-8, 8))), nil
		}
		if size == 8 {
			return float64(int64(p.uint(at+1, 8))), nil
		}
		return float64(p.uint(at+1, size)), nil
	case 0x2:
		if size == 4 {
			return float64(math.Float32frombits(uint32(p.uint(at+1, 4)))), nil
		}
		return math.Float64frombits(p.uint(at+1, 8)), nil
	case 0x3:
		return macTime(math.Float64frombits(p.uint(at+1, 8))), nil
	case 0x4:
		n, start := p.span(at)
		return append([]byte(nil), p.buf[start:start+n]...), nil
	case 0x5:
		n, start := p.span(at)
		return string(p.buf[start : start+n]), nil
	case 0x6:
		n, start := p.span(at)
		units := make([]uint16, n)
		for i := range units {
			units[i] = uint16(p.uint(start+2*i, 2))
		}
		return string(utf16.Decode(units)), nil
	case 0x8: // a reference of an archive, which no record needs
		return nil, nil
	case 0xa, 0xc:
		n, start := p.span(at)
		var out []any
		for i := range n {
			v, err := p.read(p.index(start+i*p.refSize, p.refSize), depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case 0xd:
		n, start := p.span(at)
		out := map[string]any{}
		for i := range n {
			k, err := p.read(p.index(start+i*p.refSize, p.refSize), depth+1)
			if err != nil {
				return nil, err
			}
			v, err := p.read(p.index(start+(n+i)*p.refSize, p.refSize), depth+1)
			if err != nil {
				return nil, err
			}
			if name, ok := k.(string); ok {
				out[name] = v
			}
		}
		return out, nil
	}
	return nil, errPlist
}

// macTime is a time counted in seconds since 2001.
func macTime(sec float64) time.Time {
	return time.UnixMilli(int64((sec + macEpoch) * 1000)).UTC()
}
