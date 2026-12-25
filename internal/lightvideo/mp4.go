package lightvideo

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// track is a track of an MP4 file: its samples in order, with when each starts,
// in units of 1/scale second.
type track struct {
	scale   uint32
	config  []byte // avcC of a video track
	samples [][]byte
	at      []int64
}

var errMP4 = errors.New("lightvideo: the encoder's file cannot be read")

// readMP4 finds the pictures and the sound of a file one of the encoders wrote.
func readMP4(file []byte) (video, audio *track, err error) {
	defer func() {
		// Every length in the file is one the slices below check.
		if r := recover(); r != nil {
			err = fmt.Errorf("%w: %v", errMP4, r)
		}
	}()
	eachBox(find(file, "moov"), func(kind string, trak []byte) {
		if kind != "trak" {
			return
		}
		mdia := find(trak, "mdia")
		t := readTrack(file, mdia)
		switch string(find(mdia, "hdlr")[8:12]) {
		case "vide":
			video = t
		case "soun":
			audio = t
		}
	})
	if video == nil && audio == nil {
		return nil, nil, errMP4
	}
	return video, audio, nil
}

func eachBox(b []byte, do func(kind string, body []byte)) {
	for len(b) >= 8 {
		size, head := uint64(binary.BigEndian.Uint32(b)), uint64(8)
		switch size {
		case 0:
			size = uint64(len(b))
		case 1:
			size, head = binary.BigEndian.Uint64(b[8:]), 16
		}
		do(string(b[4:8]), b[head:size])
		b = b[size:]
	}
}

func find(b []byte, path ...string) []byte {
	for _, want := range path {
		var found []byte
		eachBox(b, func(kind string, body []byte) {
			if kind == want && found == nil {
				found = body
			}
		})
		b = found
	}
	return b
}

func readTrack(file, mdia []byte) *track {
	u32 := binary.BigEndian.Uint32
	t := &track{}
	mdhd := find(mdia, "mdhd")
	if mdhd[0] == 1 {
		t.scale = u32(mdhd[20:])
	} else {
		t.scale = u32(mdhd[12:])
	}
	stbl := find(mdia, "minf", "stbl")
	eachBox(find(stbl, "stsd")[8:], func(kind string, entry []byte) {
		if kind == "avc1" || kind == "avc3" {
			t.config = find(entry[78:], "avcC")
		}
	})

	stsz := find(stbl, "stsz")
	same, count := u32(stsz[4:]), int(u32(stsz[8:]))
	size := func(i int) int {
		if same != 0 {
			return int(same)
		}
		return int(u32(stsz[12+4*i:]))
	}
	var chunks []uint64
	if co := find(stbl, "stco"); co != nil {
		for i := range int(u32(co[4:])) {
			chunks = append(chunks, uint64(u32(co[8+4*i:])))
		}
	} else {
		co := find(stbl, "co64")
		for i := range int(u32(co[4:])) {
			chunks = append(chunks, binary.BigEndian.Uint64(co[8+8*i:]))
		}
	}
	stsc := find(stbl, "stsc")
	runs, run := int(u32(stsc[4:])), 0
	for c, at := range chunks {
		for run+1 < runs && int(u32(stsc[8+12*(run+1):])) <= c+1 {
			run++
		}
		for range u32(stsc[8+12*run+4:]) {
			if len(t.samples) == count {
				break
			}
			n := uint64(size(len(t.samples)))
			t.samples = append(t.samples, file[at:at+n])
			at += n
		}
	}
	stts, now := find(stbl, "stts"), int64(0)
	for i := range int(u32(stts[4:])) {
		n, step := u32(stts[8+8*i:]), int64(u32(stts[12+8*i:]))
		for range n {
			t.at = append(t.at, now)
			now += step
		}
	}
	if len(t.at) < len(t.samples) {
		panic("samples without a time")
	}
	return t
}
