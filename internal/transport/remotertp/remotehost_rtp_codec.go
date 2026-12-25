package remotertp

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"

	"github.com/pion/rtp/codecs"
	"kong/internal/kongproto"
)

const (
	// picturePart is how much of a picture one packet takes. A link takes no
	// larger datagrams than the narrowest of its roads. It begins with what every
	// road takes, and goes back to that when it tries another road or when many
	// packets get lost. What had left before may have to be repeated then, so no
	// packet is ever larger than what always fits.
	picturePart = 1100
	// RemoteHostRTPMinDatagramMTU is the size of a datagram pictures need: such a
	// part, and the headers of RTP and of parity over full packets.
	RemoteHostRTPMinDatagramMTU = picturePart + rtpHeaderSize + parityHeaderSize
	rtpHeaderSize               = 12
)

// avccToAnnexB converts 4-byte length-prefixed NAL units (Apple VideoToolbox
// AVCC / HVCC sample format) into Annex-B start-code-prefixed NAL units for
// Pion's RFC 6184 / RFC 7798 RTP payloaders.
func avccToAnnexB(data []byte) []byte {
	if len(data) < 5 {
		return nil
	}
	out := make([]byte, 0, len(data)+16)
	off := 0
	for off+4 <= len(data) {
		n := int(binary.BigEndian.Uint32(data[off : off+4]))
		off += 4
		if n <= 0 || off+n > len(data) {
			return nil
		}
		out = append(out, 0, 0, 0, 1)
		out = append(out, data[off:off+n]...)
		off += n
	}
	return out
}

// annexBToAVCC converts Annex-B start-code-prefixed NAL units (3- or 4-byte
// start codes) into 4-byte length-prefixed NAL units expected by Apple
// VideoToolbox VTDecompressionSession.
func annexBToAVCC(data []byte) []byte {
	if len(data) < 3 {
		return nil
	}
	out := make([]byte, 0, len(data)+16)
	nalStart := -1
	pos := 0
	startCode3 := []byte{0, 0, 1}
	for pos <= len(data)-3 {
		rel := bytes.Index(data[pos:], startCode3)
		if rel < 0 {
			break
		}
		idx := pos + rel
		nalEnd := idx
		if idx > 0 && data[idx-1] == 0 && (nalStart < 0 || idx-1 >= nalStart) {
			nalEnd = idx - 1
		}
		if nalStart >= 0 && nalEnd > nalStart {
			nalu := data[nalStart:nalEnd]
			out = binary.BigEndian.AppendUint32(out, uint32(len(nalu)))
			out = append(out, nalu...)
		}
		pos = idx + 3
		nalStart = pos
	}
	if nalStart >= 0 && nalStart < len(data) {
		nalu := data[nalStart:]
		out = binary.BigEndian.AppendUint32(out, uint32(len(nalu)))
		out = append(out, nalu...)
	}
	return out
}

// avccContainsKeyframe inspects 4-byte length-prefixed NAL units for an IDR
// (H.264) or IRAP/IDR/CRA (HEVC) slice.
func avccContainsKeyframe(codec kongproto.RemoteHostCodec, data []byte) bool {
	off := 0
	for off+4 < len(data) {
		n := int(binary.BigEndian.Uint32(data[off : off+4]))
		off += 4
		if n <= 0 || off+n > len(data) {
			return false
		}
		hdr := data[off]
		switch codec {
		case kongproto.RemoteHostCodecH264:
			if hdr&0x1f == 5 {
				return true
			}
		case kongproto.RemoteHostCodecHEVC:
			nalType := (hdr >> 1) & 0x3f
			if nalType >= 16 && nalType <= 21 {
				return true
			}
		}
		off += n
	}
	return false
}

// remoteHostRTPPayloader wraps Pion's H.264 / H.265 payloaders to packetize
// VideoToolbox AVCC/HVCC frames into MTU-bounded RTP payloads.
type remoteHostRTPPayloader struct {
	h264 codecs.H264Payloader
	h265 codecs.H265Payloader
}

func (p *remoteHostRTPPayloader) packetize(codec kongproto.RemoteHostCodec, mtu uint16, avccFrame []byte) [][]byte {
	annexB := avccToAnnexB(avccFrame)
	if len(annexB) == 0 {
		return nil
	}
	if mtu < 256 {
		mtu = 256
	}
	switch codec {
	case kongproto.RemoteHostCodecHEVC:
		return p.h265.Payload(mtu, annexB)
	default:
		return p.h264.Payload(mtu, annexB)
	}
}

// joinPicture puts the pieces of a picture together, in the form in which the
// decoders take it: each NAL unit after its length.
func joinPicture(codec kongproto.RemoteHostCodec, payloads [][]byte) ([]byte, error) {
	size := 0
	for _, p := range payloads {
		size += len(p) + 4
	}
	out := make([]byte, 0, size)
	if codec == kongproto.RemoteHostCodecHEVC {
		var pieces codecs.H265Depacketizer
		for _, p := range payloads {
			part, err := pieces.Unmarshal(p)
			if err != nil {
				return nil, err
			}
			out = append(out, part...)
		}
		out = annexBToAVCC(out)
	} else {
		pieces := codecs.H264Packet{IsAVC: true}
		for _, p := range payloads {
			part, err := pieces.Unmarshal(p)
			if err != nil {
				return nil, err
			}
			out = append(out, part...)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("remotehost rtp: empty picture")
	}
	return out, nil
}

const FastMouseMoveDatagramSize = 25

// encodeFastMouseMoveDatagram packs one pure mouse_move event into 25 bytes
// for zero-HOL unreliable QUIC datagram delivery over Iroh:
//
//	[0:4]   seq       (uint32 BE, monotonic; receiver drops stale seq)
//	[4:8]   displayID (uint32 BE)
//	[8:16]  x         (float64 IEEE-754 BE, normalized 0..1)
//	[16:24] y         (float64 IEEE-754 BE, normalized 0..1)
//	[24]    modBits   (bit0=cmd, bit1=ctrl, bit2=alt, bit3=shift)
func EncodeFastMouseMoveDatagram(seq, displayID uint32, x, y float64, mods []string) []byte {
	buf := make([]byte, FastMouseMoveDatagramSize)
	binary.BigEndian.PutUint32(buf[0:4], seq)
	binary.BigEndian.PutUint32(buf[4:8], displayID)
	binary.BigEndian.PutUint64(buf[8:16], math.Float64bits(x))
	binary.BigEndian.PutUint64(buf[16:24], math.Float64bits(y))
	var bits byte
	for _, m := range mods {
		switch m {
		case "cmd", "command":
			bits |= 1 << 0
		case "ctrl", "control":
			bits |= 1 << 1
		case "alt", "option":
			bits |= 1 << 2
		case "shift":
			bits |= 1 << 3
		}
	}
	buf[24] = bits
	return buf
}

func DecodeFastMouseMoveDatagram(raw []byte) (seq uint32, ev kongproto.RemoteHostInputEvent, ok bool) {
	if len(raw) < FastMouseMoveDatagramSize {
		return 0, kongproto.RemoteHostInputEvent{}, false
	}
	seq = binary.BigEndian.Uint32(raw[0:4])
	displayID := binary.BigEndian.Uint32(raw[4:8])
	x := math.Float64frombits(binary.BigEndian.Uint64(raw[8:16]))
	y := math.Float64frombits(binary.BigEndian.Uint64(raw[16:24]))
	if math.IsNaN(x) || math.IsNaN(y) || x < 0 || x > 1 || y < 0 || y > 1 {
		return 0, kongproto.RemoteHostInputEvent{}, false
	}
	bits := raw[24]
	var mods []string
	if bits&(1<<0) != 0 {
		mods = append(mods, "cmd")
	}
	if bits&(1<<1) != 0 {
		mods = append(mods, "ctrl")
	}
	if bits&(1<<2) != 0 {
		mods = append(mods, "alt")
	}
	if bits&(1<<3) != 0 {
		mods = append(mods, "shift")
	}
	return seq, kongproto.RemoteHostInputEvent{
		Kind:      "mouse_move",
		DisplayID: displayID,
		X:         x,
		Y:         y,
		Modifiers: mods,
	}, true
}
