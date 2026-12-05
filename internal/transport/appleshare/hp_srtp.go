package appleshare

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
)

const (
	srtpMasterKeyLen  = 32
	srtpMasterSaltLen = 14
	srtpAuthTagLen    = 10
	srtcpTrailerLen   = 4
	srtpReplayWindow  = 64
)

type replayTracker struct {
	initialized bool
	highest     uint64
	window      uint64
}

func (r *replayTracker) accept(index uint64) bool {
	if !r.initialized {
		return true
	}
	if index > r.highest {
		return true
	}
	diff := r.highest - index
	if diff >= srtpReplayWindow {
		return false
	}
	return (r.window & (1 << diff)) == 0
}

func (r *replayTracker) commit(index uint64) {
	if !r.initialized {
		r.initialized = true
		r.highest = index
		r.window = 1
		return
	}
	if index > r.highest {
		shift := index - r.highest
		if shift >= srtpReplayWindow {
			r.window = 1
		} else {
			r.window = (r.window << shift) | 1
		}
		r.highest = index
		return
	}
	diff := r.highest - index
	if diff < srtpReplayWindow {
		r.window |= 1 << diff
	}
}

type rtpPacket struct {
	pt        uint8
	marker    bool
	seq       uint16
	timestamp uint32
	ssrc      uint32
	ext       []byte
	payload   []byte
}

// srtpContext implements RFC 3711 AES_CM_256 + HMAC-SHA1-80 for one media direction.
type srtpContext struct {
	mu           sync.Mutex
	srtpEnc      cipher.Block
	srtpAuthKey  []byte
	srtpSalt     [srtpMasterSaltLen]byte
	srtcpEnc     cipher.Block
	srtcpAuthKey []byte
	srtcpSalt    [srtpMasterSaltLen]byte

	rtpReplay     map[uint32]*replayTracker
	rtcpReplay    map[uint32]*replayTracker
	sendRTCPIndex uint32
	authFailures  uint64
}

func newSRTPContext(blob []byte) (*srtpContext, error) {
	if len(blob) != srtpMasterKeyLen+srtpMasterSaltLen {
		return nil, fmt.Errorf("appleshare: invalid srtp blob length %d", len(blob))
	}
	masterKey := blob[:srtpMasterKeyLen]
	masterSalt := blob[srtpMasterKeyLen:]
	masterBlock, err := aes.NewCipher(masterKey)
	if err != nil {
		return nil, fmt.Errorf("appleshare: srtp master cipher: %w", err)
	}

	derive := func(label byte, outLen int) []byte {
		var iv [aes.BlockSize]byte
		copy(iv[:srtpMasterSaltLen], masterSalt)
		iv[7] ^= label
		out := make([]byte, outLen)
		cipher.NewCTR(masterBlock, iv[:]).XORKeyStream(out, out)
		return out
	}

	srtpEnc, err := aes.NewCipher(derive(0, 32))
	if err != nil {
		return nil, err
	}
	srtcpEnc, err := aes.NewCipher(derive(3, 32))
	if err != nil {
		return nil, err
	}
	ctx := &srtpContext{
		srtpEnc:      srtpEnc,
		srtpAuthKey:  derive(1, 20),
		srtcpEnc:     srtcpEnc,
		srtcpAuthKey: derive(4, 20),
		rtpReplay:    make(map[uint32]*replayTracker),
		rtcpReplay:   make(map[uint32]*replayTracker),
	}
	copy(ctx.srtpSalt[:], derive(2, srtpMasterSaltLen))
	copy(ctx.srtcpSalt[:], derive(5, srtpMasterSaltLen))
	return ctx, nil
}

func srtpPacketIV(salt [srtpMasterSaltLen]byte, ssrc uint32, index uint64) [aes.BlockSize]byte {
	var iv [aes.BlockSize]byte
	binary.BigEndian.PutUint32(iv[4:8], ssrc)
	iv[8] = byte(index >> 40)
	iv[9] = byte(index >> 32)
	iv[10] = byte(index >> 24)
	iv[11] = byte(index >> 16)
	iv[12] = byte(index >> 8)
	iv[13] = byte(index)
	for i := 0; i < srtpMasterSaltLen; i++ {
		iv[i] ^= salt[i]
	}
	return iv
}

func (c *srtpContext) verifyRTPTag(pktNoTag, tag []byte, roc uint32) bool {
	var rocBuf [4]byte
	binary.BigEndian.PutUint32(rocBuf[:], roc)
	mac := hmac.New(sha1.New, c.srtpAuthKey)
	_, _ = mac.Write(pktNoTag)
	_, _ = mac.Write(rocBuf[:])
	sum := mac.Sum(nil)
	return hmac.Equal(sum[:srtpAuthTagLen], tag)
}

func (c *srtpContext) verifyRTCPTag(pktNoTag, tag []byte) bool {
	mac := hmac.New(sha1.New, c.srtcpAuthKey)
	_, _ = mac.Write(pktNoTag)
	sum := mac.Sum(nil)
	return hmac.Equal(sum[:srtpAuthTagLen], tag)
}

func (c *srtpContext) unprotectRTP(pkt []byte) (rtpPacket, uint64, error) {
	if len(pkt) < 12+srtpAuthTagLen {
		return rtpPacket{}, 0, errors.New("appleshare: short srtp packet")
	}
	if pkt[0]>>6 != 2 {
		return rtpPacket{}, 0, errors.New("appleshare: bad rtp version")
	}
	cc := int(pkt[0] & 0x0F)
	hasExt := (pkt[0] & 0x10) != 0
	hasPad := (pkt[0] & 0x20) != 0
	hdrEnd := 12 + cc*4
	if hdrEnd > len(pkt)-srtpAuthTagLen {
		return rtpPacket{}, 0, errors.New("appleshare: truncated rtp header")
	}
	var ext []byte
	if hasExt {
		if hdrEnd+4 > len(pkt)-srtpAuthTagLen {
			return rtpPacket{}, 0, errors.New("appleshare: truncated rtp extension header")
		}
		extWords := int(binary.BigEndian.Uint16(pkt[hdrEnd+2 : hdrEnd+4]))
		extDataLen := extWords * 4
		extEnd := hdrEnd + 4 + extDataLen
		if extEnd > len(pkt)-srtpAuthTagLen {
			return rtpPacket{}, 0, errors.New("appleshare: truncated rtp extension")
		}
		ext = pkt[hdrEnd : hdrEnd+4+extDataLen]
		hdrEnd = extEnd
	}
	seq := uint16(binary.BigEndian.Uint16(pkt[2:4]))
	ts := binary.BigEndian.Uint32(pkt[4:8])
	ssrc := binary.BigEndian.Uint32(pkt[8:12])
	tagOff := len(pkt) - srtpAuthTagLen
	pktNoTag := pkt[:tagOff]
	tag := pkt[tagOff:]

	c.mu.Lock()
	defer c.mu.Unlock()

	tracker := c.rtpReplay[ssrc]
	if tracker == nil {
		tracker = &replayTracker{}
		c.rtpReplay[ssrc] = tracker
	}
	roc := estimateROC(tracker, seq)
	matched := c.verifyRTPTag(pktNoTag, tag, roc)
	if !matched {
		if c.verifyRTPTag(pktNoTag, tag, roc+1) {
			roc++
			matched = true
		} else if roc > 0 && c.verifyRTPTag(pktNoTag, tag, roc-1) {
			roc--
			matched = true
		}
	}
	if !matched {
		c.authFailures++
		return rtpPacket{}, 0, errors.New("appleshare: srtp auth failed")
	}
	index := (uint64(roc) << 16) | uint64(seq)
	if !tracker.accept(index) {
		return rtpPacket{}, 0, errors.New("appleshare: srtp replayed packet")
	}
	tracker.commit(index)

	payload := make([]byte, tagOff-hdrEnd)
	iv := srtpPacketIV(c.srtpSalt, ssrc, index)
	cipher.NewCTR(c.srtpEnc, iv[:]).XORKeyStream(payload, pkt[hdrEnd:tagOff])
	if hasPad && len(payload) > 0 {
		padLen := int(payload[len(payload)-1])
		if padLen == 0 || padLen > len(payload) {
			return rtpPacket{}, 0, errors.New("appleshare: invalid srtp padding")
		}
		payload = payload[:len(payload)-padLen]
	}

	return rtpPacket{
		pt:        pkt[1] & 0x7F,
		marker:    (pkt[1] & 0x80) != 0,
		seq:       seq,
		timestamp: ts,
		ssrc:      ssrc,
		ext:       ext,
		payload:   payload,
	}, index, nil
}

func estimateROC(tracker *replayTracker, seq uint16) uint32 {
	if !tracker.initialized {
		return 0
	}
	roc := uint32(tracker.highest >> 16)
	highestSeq := uint16(tracker.highest)
	if highestSeq < 32768 {
		if uint32(seq)-uint32(highestSeq) > 32768 && roc > 0 {
			roc--
		}
	} else if uint32(highestSeq)-32768 > uint32(seq) {
		roc++
	}
	return roc
}

func (c *srtpContext) unprotectRTCP(pkt []byte) ([]byte, error) {
	if len(pkt) < 8+srtcpTrailerLen+srtpAuthTagLen {
		return nil, errors.New("appleshare: short srtcp packet")
	}
	tagOff := len(pkt) - srtpAuthTagLen
	trailerOff := tagOff - srtcpTrailerLen
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.verifyRTCPTag(pkt[:tagOff], pkt[tagOff:]) {
		c.authFailures++
		return nil, errors.New("appleshare: srtcp auth failed")
	}
	ssrc := binary.BigEndian.Uint32(pkt[4:8])
	trailer := binary.BigEndian.Uint32(pkt[trailerOff:tagOff])
	encrypted := (trailer >> 31) != 0
	index := uint64(trailer & 0x7FFFFFFF)
	tracker := c.rtcpReplay[ssrc]
	if tracker == nil {
		tracker = &replayTracker{}
		c.rtcpReplay[ssrc] = tracker
	}
	if !tracker.accept(index) {
		return nil, errors.New("appleshare: srtcp replayed packet")
	}
	tracker.commit(index)

	out := make([]byte, trailerOff)
	copy(out[:8], pkt[:8])
	if encrypted {
		iv := srtpPacketIV(c.srtcpSalt, ssrc, index)
		cipher.NewCTR(c.srtcpEnc, iv[:]).XORKeyStream(out[8:], pkt[8:trailerOff])
	} else {
		copy(out[8:], pkt[8:trailerOff])
	}
	return out, nil
}

func (c *srtpContext) protectRTCP(plain []byte) ([]byte, error) {
	if len(plain) < 8 {
		return nil, errors.New("appleshare: short rtcp packet")
	}
	c.mu.Lock()
	c.sendRTCPIndex++
	idx := c.sendRTCPIndex & 0x7FFFFFFF
	ssrc := binary.BigEndian.Uint32(plain[4:8])
	out := make([]byte, len(plain)+srtcpTrailerLen+srtpAuthTagLen)
	copy(out[:8], plain[:8])
	iv := srtpPacketIV(c.srtcpSalt, ssrc, uint64(idx))
	cipher.NewCTR(c.srtcpEnc, iv[:]).XORKeyStream(out[8:len(plain)], plain[8:])
	binary.BigEndian.PutUint32(out[len(plain):len(plain)+srtcpTrailerLen], idx|0x80000000)

	mac := hmac.New(sha1.New, c.srtcpAuthKey)
	_, _ = mac.Write(out[:len(plain)+srtcpTrailerLen])
	sum := mac.Sum(nil)
	copy(out[len(plain)+srtcpTrailerLen:], sum[:srtpAuthTagLen])
	c.mu.Unlock()
	return out, nil
}
