package appleshare

import (
	"bytes"
	"compress/zlib"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

const (
	hpMsgVersion       = 3
	hpMsgFlags         = 13
	hpKeyBlobLen       = 92
	hpAudioMode        = 8
	hpVideoMode        = 7
	hpAudioPT          = 101
	hpVideoHEVCPT      = 100
	hpVideoH264PT      = 123
	hpAudioBitrateOn   = 7807
	hpAudioBitrateOff  = 0
	hpMaxMediaBlobSize = 1 << 20
)

var hpViceroyTierTable = [][]uint64{
	{4074, 0, 16384},
	{1, 299},
	{4, 6500},
	{16, 4100},
	{0, 6000000, 131072},
	{0, 20000000, 98304},
	{0, 40000000, 12288},
	{0, 60000000, 262144},
	{0, 75000000, 524288},
	{0, 100000000, 1048576},
}

type hpOfferState struct {
	sessionUUID     [16]byte
	audioKeys       [hpKeyBlobLen]byte
	videoKeys       [hpKeyBlobLen]byte
	clientAudioSSRC uint32
	clientVideoSSRC uint32
	stripes         int
	preferH264      bool
}

type hpServerMsgKind uint8

const (
	hpServerMsgUnknown hpServerMsgKind = iota
	hpServerMsgPorts
	hpServerMsgAnswer
)

type hpServerMessage struct {
	kind            hpServerMsgKind
	audioPort       int
	videoPort       int
	serverAudioSSRC uint32
	serverVideoSSRC uint32
	width           int
	height          int
	stripes         int
}

func buildMediaStreamOffer(stripes int, preferH264, audioEnabled bool, now time.Time) (hpOfferState, []byte, error) {
	if stripes <= 0 {
		stripes = 4
	}
	if stripes > 4 {
		stripes = 4
	}
	var st hpOfferState
	st.stripes = stripes
	st.preferH264 = preferH264

	if _, err := rand.Read(st.sessionUUID[:]); err != nil {
		return hpOfferState{}, nil, fmt.Errorf("appleshare: hp uuid rand: %w", err)
	}
	if _, err := rand.Read(st.audioKeys[:]); err != nil {
		return hpOfferState{}, nil, fmt.Errorf("appleshare: hp audio key rand: %w", err)
	}
	if _, err := rand.Read(st.videoKeys[:]); err != nil {
		return hpOfferState{}, nil, fmt.Errorf("appleshare: hp video key rand: %w", err)
	}
	var err error
	st.clientAudioSSRC, err = randomNonZeroU32()
	if err != nil {
		return hpOfferState{}, nil, err
	}
	st.clientVideoSSRC, err = randomNonZeroU32()
	if err != nil {
		return hpOfferState{}, nil, err
	}

	audioCallID, err := randomUUIDString()
	if err != nil {
		return hpOfferState{}, nil, err
	}
	videoCallID, err := randomUUIDString()
	if err != nil {
		return hpOfferState{}, nil, err
	}

	endpointInfo := buildEndpointInfoProto()
	common := buildCommonMediaBlobFields(now)

	audioBitrate := uint64(hpAudioBitrateOff)
	if audioEnabled {
		audioBitrate = hpAudioBitrateOn
	}
	audioProto := buildAudioOfferProto(st.clientAudioSSRC, audioBitrate, common)
	audioOffer, err := encodeOfferPlist(hpAudioMode, audioProto, endpointInfo, audioCallID)
	if err != nil {
		return hpOfferState{}, nil, err
	}

	videoProto := buildVideoOfferProto(st.clientVideoSSRC, stripes, preferH264, common)
	videoOffer, err := encodeOfferPlist(hpVideoMode, videoProto, endpointInfo, videoCallID)
	if err != nil {
		return hpOfferState{}, nil, err
	}

	totalLen := 36 + hpKeyBlobLen + len(audioOffer) + hpKeyBlobLen + len(videoOffer)
	msg := make([]byte, 0, totalLen)
	var hdr [36]byte
	hdr[0] = msgMediaStreamOptions
	be16(hdr[2:4], uint16(totalLen-4))
	be16(hdr[4:6], hpMsgVersion)
	be32(hdr[6:10], hpMsgFlags)
	be16(hdr[10:12], uint16(len(audioOffer)))
	be16(hdr[12:14], uint16(len(videoOffer)))
	copy(hdr[20:36], st.sessionUUID[:])
	msg = append(msg, hdr[:]...)
	msg = append(msg, st.audioKeys[:]...)
	msg = append(msg, audioOffer...)
	msg = append(msg, st.videoKeys[:]...)
	msg = append(msg, videoOffer...)
	return st, msg, nil
}

func parseMediaStreamMessage(body []byte) (hpServerMessage, error) {
	if len(body) >= 20 && binary.BigEndian.Uint16(body[0:2]) == 1 {
		audioPort := int(binary.BigEndian.Uint16(body[8:10]))
		videoPort := int(binary.BigEndian.Uint16(body[14:16]))
		return hpServerMessage{
			kind:      hpServerMsgPorts,
			audioPort: audioPort,
			videoPort: videoPort,
		}, nil
	}
	if len(body) < 18 {
		return hpServerMessage{}, errors.New("appleshare: short 0x3f2 media message")
	}
	audioLen := int(binary.BigEndian.Uint16(body[8:10]))
	videoLen := int(binary.BigEndian.Uint16(body[10:12]))
	audioEnd := 18 + audioLen
	videoEnd := audioEnd + videoLen
	if audioLen <= 0 || videoLen <= 0 || videoEnd > len(body) {
		return hpServerMessage{}, errors.New("appleshare: invalid 0x3f2 answer bounds")
	}
	audioProto, err := decodeAnswerMediaBlob(body[18:audioEnd])
	if err != nil {
		return hpServerMessage{}, fmt.Errorf("appleshare: audio answer: %w", err)
	}
	videoProto, err := decodeAnswerMediaBlob(body[audioEnd:videoEnd])
	if err != nil {
		return hpServerMessage{}, fmt.Errorf("appleshare: video answer: %w", err)
	}

	audioDesc, ok, err := findProtoBytesField(audioProto, 3)
	if err != nil || !ok {
		return hpServerMessage{}, errors.New("appleshare: audio answer missing field 3")
	}
	serverAudioSSRC, ok, err := findProtoVarintField(audioDesc, 1)
	if err != nil || !ok {
		return hpServerMessage{}, errors.New("appleshare: audio answer missing server ssrc")
	}

	videoDesc, ok, err := findProtoBytesField(videoProto, 5)
	if err != nil || !ok {
		return hpServerMessage{}, errors.New("appleshare: video answer missing field 5")
	}
	serverVideoSSRC, ok, err := findProtoVarintField(videoDesc, 1)
	if err != nil || !ok {
		return hpServerMessage{}, errors.New("appleshare: video answer missing server ssrc")
	}
	w, okW, errW := findProtoVarintField(videoDesc, 4)
	h, okH, errH := findProtoVarintField(videoDesc, 5)
	if errW != nil || errH != nil || !okW || !okH || w < 1 || w > 16384 || h < 1 || h > 16384 {
		return hpServerMessage{}, errors.New("appleshare: invalid video answer geometry")
	}
	stripesVal, hasStripes, errS := findProtoVarintField(videoDesc, 6)
	if errS != nil {
		return hpServerMessage{}, errS
	}
	stripes := 1
	if hasStripes && stripesVal > 0 {
		if stripesVal > 64 {
			return hpServerMessage{}, errors.New("appleshare: invalid stripe count")
		}
		stripes = int(stripesVal)
	}

	return hpServerMessage{
		kind:            hpServerMsgAnswer,
		serverAudioSSRC: uint32(serverAudioSSRC),
		serverVideoSSRC: uint32(serverVideoSSRC),
		width:           int(w),
		height:          int(h),
		stripes:         stripes,
	}, nil
}

func decodeAnswerMediaBlob(plistBytes []byte) ([]byte, error) {
	compressed, err := decodeBplistDictBytes(plistBytes, "avcMediaStreamNegotiatorMediaBlob")
	if err != nil {
		return nil, err
	}
	zr, err := zlib.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	raw, err := io.ReadAll(io.LimitReader(zr, hpMaxMediaBlobSize+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > hpMaxMediaBlobSize {
		return nil, errors.New("media blob too large")
	}
	return raw, nil
}

func encodeOfferPlist(mode uint64, protoBlob, endpointInfo []byte, callID string) ([]byte, error) {
	var comp bytes.Buffer
	zw := zlib.NewWriter(&comp)
	if _, err := zw.Write(protoBlob); err != nil {
		_ = zw.Close()
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	entries := []bplistEntry{
		{key: "avcMediaStreamOptionRemoteEndpointInfo", kind: bplistData, data: endpointInfo},
		{key: "avcMediaStreamNegotiatorMode", kind: bplistInt, intVal: mode},
		{key: "avcMediaStreamNegotiatorMediaBlob", kind: bplistData, data: comp.Bytes()},
		{key: "avcMediaStreamOptionCallID", kind: bplistASCII, strVal: callID},
	}
	return encodeBplistDict(entries)
}

func buildEndpointInfoProto() []byte {
	var b []byte
	b = appendProtoVarintField(b, 1, 0)
	b = appendProtoVarintField(b, 2, 1)
	b = appendProtoBytesField(b, 3, []byte("Mac13,1"))
	b = appendProtoBytesField(b, 4, []byte("2235.63.5.2"))
	b = appendProtoBytesField(b, 5, []byte("26A428"))
	return b
}

func buildCommonMediaBlobFields(now time.Time) []byte {
	var b []byte
	b = appendProtoBytesField(b, 6, []byte("Viceroy 1.7.0"))
	b = appendProtoVarintField(b, 8, 0)
	for _, tuple := range hpViceroyTierTable {
		var sub []byte
		for idx, val := range tuple {
			sub = appendProtoVarintField(sub, uint32(idx+1), val)
		}
		b = appendProtoBytesField(b, 9, sub)
	}
	sec := uint64(now.Unix()) + 2208988800
	frac := (uint64(now.Nanosecond()) << 32) / 1_000_000_000
	ntp := (sec << 32) | frac
	b = appendProtoVarintField(b, 13, ntp)
	b = appendProtoVarintField(b, 14, 2)
	b = appendProtoVarintField(b, 16, 0)
	b = appendProtoVarintField(b, 18, 1)
	return b
}

func buildAudioOfferProto(clientSSRC uint32, bitrate uint64, common []byte) []byte {
	var sub []byte
	sub = appendProtoVarintField(sub, 1, uint64(clientSSRC))
	sub = appendProtoVarintField(sub, 2, 0)
	sub = appendProtoVarintField(sub, 3, 0)
	sub = appendProtoVarintField(sub, 4, bitrate)
	sub = appendProtoVarintField(sub, 5, 0)
	sub = appendProtoVarintField(sub, 6, 0)

	var b []byte
	b = appendProtoVarintField(b, 1, 1)
	b = appendProtoVarintField(b, 2, 1)
	b = appendProtoBytesField(b, 3, sub)
	b = append(b, common...)
	return b
}

func buildVideoOfferProto(clientSSRC uint32, stripes int, preferH264 bool, common []byte) []byte {
	var desc []byte
	desc = appendProtoVarintField(desc, 1, uint64(clientSSRC))
	desc = appendProtoVarintField(desc, 2, 0)
	desc = appendProtoBytesField(desc, 3, buildCodecOfferEntry(
		hpVideoH264PT,
		[]uint64{1, 2, 1, 2},
		"FLS;MS:-1;LF:-1;LTR;CABAC;POS:0;EOD:1;HTS:2;RR:3;SW:4;AR:8/5,5/8;XR:8/5,5/8;",
		1,
	))
	if !preferH264 {
		desc = appendProtoBytesField(desc, 3, buildCodecOfferEntry(
			hpVideoHEVCPT,
			[]uint64{1, 2},
			"FLS;LF:-1;POS:5;EOD:1;HTS:2;RR:3;POSE:4;SW:0;AR:8/5,5/8;XR:8/5,5/8;",
			14,
		))
	}
	desc = appendProtoVarintField(desc, 6, uint64(stripes))
	desc = appendProtoVarintField(desc, 7, 1)
	desc = appendProtoVarintField(desc, 8, 255)
	desc = appendProtoVarintField(desc, 9, 1)
	desc = appendProtoVarintField(desc, 12, 1)

	var b []byte
	b = appendProtoVarintField(b, 1, 1)
	b = appendProtoVarintField(b, 2, 1)
	b = appendProtoBytesField(b, 5, desc)
	b = append(b, common...)
	return b
}

func buildCodecOfferEntry(pt uint64, modes []uint64, features string, profileFlag uint64) []byte {
	var b []byte
	b = appendProtoVarintField(b, 1, pt)
	for _, m := range modes {
		var sub []byte
		sub = appendProtoVarintField(sub, 1, 1)
		sub = appendProtoVarintField(sub, 2, m)
		sub = appendProtoVarintField(sub, 3, 50115)
		sub = appendProtoVarintField(sub, 4, 0)
		b = appendProtoBytesField(b, 2, sub)
	}
	b = appendProtoBytesField(b, 3, []byte(features))
	b = appendProtoVarintField(b, 4, profileFlag)
	return b
}

func appendProtoVarint(dst []byte, v uint64) []byte {
	for v >= 0x80 {
		dst = append(dst, byte(v)|0x80)
		v >>= 7
	}
	return append(dst, byte(v))
}

func appendProtoVarintField(dst []byte, field uint32, v uint64) []byte {
	dst = appendProtoVarint(dst, uint64(field)<<3)
	return appendProtoVarint(dst, v)
}

func appendProtoBytesField(dst []byte, field uint32, raw []byte) []byte {
	dst = appendProtoVarint(dst, (uint64(field)<<3)|2)
	dst = appendProtoVarint(dst, uint64(len(raw)))
	return append(dst, raw...)
}

func readProtoVarint(b []byte, pos int) (uint64, int, error) {
	var v uint64
	var shift uint
	for pos < len(b) && shift < 64 {
		c := b[pos]
		pos++
		v |= uint64(c&0x7f) << shift
		if c&0x80 == 0 {
			return v, pos, nil
		}
		shift += 7
	}
	return 0, pos, errors.New("malformed protobuf varint")
}

func walkProtoFields(b []byte, fn func(field uint32, wireType uint8, varint uint64, bytesVal []byte) (stop bool)) error {
	pos := 0
	for pos < len(b) {
		tag, next, err := readProtoVarint(b, pos)
		if err != nil {
			return err
		}
		pos = next
		field := uint32(tag >> 3)
		wireType := uint8(tag & 7)
		switch wireType {
		case 0:
			v, nextPos, err := readProtoVarint(b, pos)
			if err != nil {
				return err
			}
			pos = nextPos
			if fn(field, wireType, v, nil) {
				return nil
			}
		case 1:
			if pos+8 > len(b) {
				return errors.New("truncated protobuf fixed64")
			}
			v := binary.LittleEndian.Uint64(b[pos : pos+8])
			pos += 8
			if fn(field, wireType, v, nil) {
				return nil
			}
		case 2:
			sz, nextPos, err := readProtoVarint(b, pos)
			if err != nil {
				return err
			}
			pos = nextPos
			if sz > uint64(len(b)-pos) {
				return errors.New("truncated protobuf bytes")
			}
			slice := b[pos : pos+int(sz)]
			pos += int(sz)
			if fn(field, wireType, 0, slice) {
				return nil
			}
		case 5:
			if pos+4 > len(b) {
				return errors.New("truncated protobuf fixed32")
			}
			v := uint64(binary.LittleEndian.Uint32(b[pos : pos+4]))
			pos += 4
			if fn(field, wireType, v, nil) {
				return nil
			}
		default:
			return fmt.Errorf("unsupported protobuf wire type %d", wireType)
		}
	}
	return nil
}

func findProtoVarintField(b []byte, target uint32) (uint64, bool, error) {
	var out uint64
	var found bool
	err := walkProtoFields(b, func(field uint32, wireType uint8, varint uint64, _ []byte) bool {
		if field == target && wireType == 0 {
			out = varint
			found = true
			return true
		}
		return false
	})
	return out, found, err
}

func findProtoBytesField(b []byte, target uint32) ([]byte, bool, error) {
	var out []byte
	var found bool
	err := walkProtoFields(b, func(field uint32, wireType uint8, _ uint64, bytesVal []byte) bool {
		if field == target && wireType == 2 {
			out = bytesVal
			found = true
			return true
		}
		return false
	})
	return out, found, err
}

type bplistKind uint8

const (
	bplistData bplistKind = iota
	bplistInt
	bplistASCII
)

type bplistEntry struct {
	key    string
	kind   bplistKind
	data   []byte
	intVal uint64
	strVal string
}

func encodeBplistDict(entries []bplistEntry) ([]byte, error) {
	if len(entries) >= 120 {
		return nil, errors.New("appleshare: too many bplist entries")
	}
	n := len(entries)
	objects := make([][]byte, 0, 1+2*n)

	dict := appendBplistMarker(nil, 0xD, n)
	for i := 1; i <= n; i++ {
		dict = append(dict, byte(i))
	}
	for i := 0; i < n; i++ {
		dict = append(dict, byte(n+1+i))
	}
	objects = append(objects, dict)
	for _, e := range entries {
		objects = append(objects, encodeBplistASCII(e.key))
	}
	for _, e := range entries {
		switch e.kind {
		case bplistData:
			obj := appendBplistMarker(make([]byte, 0, 8+len(e.data)), 0x4, len(e.data))
			obj = append(obj, e.data...)
			objects = append(objects, obj)
		case bplistInt:
			objects = append(objects, encodeBplistInt(e.intVal))
		case bplistASCII:
			objects = append(objects, encodeBplistASCII(e.strVal))
		default:
			return nil, errors.New("appleshare: unsupported bplist value kind")
		}
	}

	out := make([]byte, 0, 1024)
	out = append(out, "bplist00"...)
	offsets := make([]int, len(objects))
	for i, obj := range objects {
		offsets[i] = len(out)
		out = append(out, obj...)
	}
	offsetTableStart := len(out)
	offsetSize := 4
	if offsetTableStart < 256 {
		offsetSize = 1
	} else if offsetTableStart < 65536 {
		offsetSize = 2
	}
	for _, off := range offsets {
		switch offsetSize {
		case 1:
			out = append(out, byte(off))
		case 2:
			out = binary.BigEndian.AppendUint16(out, uint16(off))
		default:
			out = binary.BigEndian.AppendUint32(out, uint32(off))
		}
	}
	var trailer [32]byte
	trailer[6] = byte(offsetSize)
	trailer[7] = 1 // objectRefSize
	binary.BigEndian.PutUint64(trailer[8:16], uint64(len(objects)))
	binary.BigEndian.PutUint64(trailer[16:24], 0)
	binary.BigEndian.PutUint64(trailer[24:32], uint64(offsetTableStart))
	out = append(out, trailer[:]...)
	return out, nil
}

func appendBplistMarker(dst []byte, typeNib byte, count int) []byte {
	if count < 15 {
		return append(dst, (typeNib<<4)|byte(count))
	}
	dst = append(dst, (typeNib<<4)|0x0F)
	return append(dst, encodeBplistInt(uint64(count))...)
}

func encodeBplistInt(v uint64) []byte {
	switch {
	case v < 256:
		return []byte{0x10, byte(v)}
	case v < 65536:
		return []byte{0x11, byte(v >> 8), byte(v)}
	case v < 1<<32:
		return []byte{0x12, byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)}
	default:
		var b [9]byte
		b[0] = 0x13
		binary.BigEndian.PutUint64(b[1:], v)
		return b[:]
	}
}

func encodeBplistASCII(s string) []byte {
	out := appendBplistMarker(make([]byte, 0, 4+len(s)), 0x5, len(s))
	return append(out, s...)
}

func decodeBplistDictBytes(raw []byte, wantKey string) ([]byte, error) {
	if len(raw) < 40 || string(raw[:8]) != "bplist00" {
		return nil, errors.New("not a valid bplist00 header")
	}
	trailer := raw[len(raw)-32:]
	offsetSize := int(trailer[6])
	refSize := int(trailer[7])
	numObjects := binary.BigEndian.Uint64(trailer[8:16])
	topObject := binary.BigEndian.Uint64(trailer[16:24])
	offsetTableOff := binary.BigEndian.Uint64(trailer[24:32])

	limit := uint64(len(raw) - 32)
	if offsetSize < 1 || offsetSize > 8 || refSize < 1 || refSize > 8 {
		return nil, errors.New("invalid bplist integer sizes")
	}
	if numObjects == 0 || topObject >= numObjects || offsetTableOff < 8 || offsetTableOff > limit {
		return nil, errors.New("invalid bplist trailer bounds")
	}
	if numObjects > (limit-offsetTableOff)/uint64(offsetSize) {
		return nil, errors.New("truncated bplist offset table")
	}

	readBE := func(off, sz int) (uint64, error) {
		if off < 0 || off+sz > len(raw) {
			return 0, errors.New("bplist offset out of bounds")
		}
		var v uint64
		for i := 0; i < sz; i++ {
			v = (v << 8) | uint64(raw[off+i])
		}
		return v, nil
	}
	objOffset := func(idx uint64) (int, error) {
		if idx >= numObjects {
			return 0, errors.New("bplist object index out of range")
		}
		off, err := readBE(int(offsetTableOff)+int(idx)*offsetSize, offsetSize)
		if err != nil {
			return 0, err
		}
		if off < 8 || off >= offsetTableOff {
			return 0, errors.New("bplist object offset out of range")
		}
		return int(off), nil
	}
	readCount := func(pos int, lo byte) (int, int, error) {
		if lo < 0x0F {
			return int(lo), pos, nil
		}
		if pos >= int(offsetTableOff) {
			return 0, pos, errors.New("truncated bplist extended length")
		}
		marker := raw[pos]
		pos++
		if marker>>4 != 0x1 {
			return 0, pos, errors.New("non-int bplist extended length")
		}
		intBytes := 1 << (marker & 0x0F)
		if intBytes > 8 || pos+intBytes > int(offsetTableOff) {
			return 0, pos, errors.New("invalid bplist extended int size")
		}
		v, err := readBE(pos, intBytes)
		if err != nil || v > uint64(offsetTableOff) {
			return 0, pos, errors.New("bplist length exceeds object section")
		}
		return int(v), pos + intBytes, nil
	}
	readStringObj := func(idx uint64) (string, error) {
		off, err := objOffset(idx)
		if err != nil {
			return "", err
		}
		marker := raw[off]
		cnt, pos, err := readCount(off+1, marker&0x0F)
		if err != nil {
			return "", err
		}
		switch marker >> 4 {
		case 0x5:
			if pos+cnt > int(offsetTableOff) {
				return "", errors.New("bplist ascii string out of bounds")
			}
			return string(raw[pos : pos+cnt]), nil
		case 0x6:
			if cnt > (int(offsetTableOff)-pos)/2 {
				return "", errors.New("bplist utf16 string out of bounds")
			}
			return decodeUTF16BE(raw[pos : pos+cnt*2]), nil
		default:
			return "", nil
		}
	}

	rootOff, err := objOffset(topObject)
	if err != nil {
		return nil, err
	}
	rootMarker := raw[rootOff]
	if rootMarker>>4 != 0xD {
		return nil, errors.New("bplist root is not a dict")
	}
	count, pos, err := readCount(rootOff+1, rootMarker&0x0F)
	if err != nil {
		return nil, err
	}
	if count > (int(offsetTableOff)-pos)/(2*refSize) {
		return nil, errors.New("bplist dict refs exceed object section")
	}
	for i := 0; i < count; i++ {
		keyIdx, err := readBE(pos+i*refSize, refSize)
		if err != nil {
			return nil, err
		}
		k, err := readStringObj(keyIdx)
		if err != nil {
			return nil, err
		}
		if k != wantKey {
			continue
		}
		valIdx, err := readBE(pos+(count+i)*refSize, refSize)
		if err != nil {
			return nil, err
		}
		vOff, err := objOffset(valIdx)
		if err != nil {
			return nil, err
		}
		vMarker := raw[vOff]
		if vMarker>>4 != 0x4 {
			return nil, errors.New("bplist target value is not data")
		}
		vLen, vPos, err := readCount(vOff+1, vMarker&0x0F)
		if err != nil {
			return nil, err
		}
		if vPos+vLen > int(offsetTableOff) {
			return nil, errors.New("bplist data exceeds object section")
		}
		cp := make([]byte, vLen)
		copy(cp, raw[vPos:vPos+vLen])
		return cp, nil
	}
	return nil, fmt.Errorf("bplist key %q not found", wantKey)
}

func randomNonZeroU32() (uint32, error) {
	var b [4]byte
	for {
		if _, err := rand.Read(b[:]); err != nil {
			return 0, err
		}
		v := binary.BigEndian.Uint32(b[:])
		if v != 0 {
			return v, nil
		}
	}
}

func randomUUIDString() (string, error) {
	var u [16]byte
	if _, err := rand.Read(u[:]); err != nil {
		return "", err
	}
	u[6] = (u[6] & 0x0f) | 0x40
	u[8] = (u[8] & 0x3f) | 0x80
	s := fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		binary.BigEndian.Uint32(u[0:4]),
		binary.BigEndian.Uint16(u[4:6]),
		binary.BigEndian.Uint16(u[6:8]),
		binary.BigEndian.Uint16(u[8:10]),
		u[10:16],
	)
	return strings.ToUpper(s), nil
}
