package appleshare

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"io"
	"math/big"
	"net"
	"sync"
	"testing"
	"time"
)

func testSRTPProtectRTP(t *testing.T, keyBlob []byte, pt uint8, marker bool, seq uint16, roc uint32, ts, ssrc uint32, ext, payload []byte) []byte {
	t.Helper()
	ctx, err := newSRTPContext(keyBlob)
	if err != nil {
		t.Fatalf("newSRTPContext: %v", err)
	}
	pkt := make([]byte, 0, 12+len(ext)+len(payload)+srtpAuthTagLen)
	vpxcc := byte(0x80)
	if len(ext) > 0 {
		if len(ext) < 4 || len(ext)%4 != 0 {
			t.Fatalf("invalid rtp ext len %d", len(ext))
		}
		vpxcc |= 0x10
	}
	ptByte := pt & 0x7F
	if marker {
		ptByte |= 0x80
	}
	var hdr [12]byte
	hdr[0] = vpxcc
	hdr[1] = ptByte
	binary.BigEndian.PutUint16(hdr[2:4], seq)
	binary.BigEndian.PutUint32(hdr[4:8], ts)
	binary.BigEndian.PutUint32(hdr[8:12], ssrc)
	pkt = append(pkt, hdr[:]...)
	pkt = append(pkt, ext...)

	enc := make([]byte, len(payload))
	idx := (uint64(roc) << 16) | uint64(seq)
	iv := srtpPacketIV(ctx.srtpSalt, ssrc, idx)
	cipher.NewCTR(ctx.srtpEnc, iv[:]).XORKeyStream(enc, payload)
	pkt = append(pkt, enc...)

	var rocBuf [4]byte
	binary.BigEndian.PutUint32(rocBuf[:], roc)
	mac := hmac.New(sha1.New, ctx.srtpAuthKey)
	_, _ = mac.Write(pkt)
	_, _ = mac.Write(rocBuf[:])
	tag := mac.Sum(nil)
	return append(pkt, tag[:srtpAuthTagLen]...)
}

func testBuildAnswerBlob(t *testing.T, audioSSRC, videoBaseSSRC uint32, w, h, stripes int) []byte {
	t.Helper()
	var aDesc []byte
	aDesc = appendProtoVarintField(aDesc, 1, uint64(audioSSRC))
	var aProto []byte
	aProto = appendProtoBytesField(aProto, 3, aDesc)
	aPlist, err := encodeOfferPlist(hpAudioMode, aProto, buildEndpointInfoProto(), "AUDIO-ANSWER")
	if err != nil {
		t.Fatalf("encode audio answer plist: %v", err)
	}

	var vDesc []byte
	vDesc = appendProtoVarintField(vDesc, 1, uint64(videoBaseSSRC))
	vDesc = appendProtoVarintField(vDesc, 4, uint64(w))
	vDesc = appendProtoVarintField(vDesc, 5, uint64(h))
	vDesc = appendProtoVarintField(vDesc, 6, uint64(stripes))
	var vProto []byte
	vProto = appendProtoBytesField(vProto, 5, vDesc)
	vPlist, err := encodeOfferPlist(hpVideoMode, vProto, buildEndpointInfoProto(), "VIDEO-ANSWER")
	if err != nil {
		t.Fatalf("encode video answer plist: %v", err)
	}

	body := make([]byte, 18+len(aPlist)+len(vPlist))
	binary.BigEndian.PutUint16(body[8:10], uint16(len(aPlist)))
	binary.BigEndian.PutUint16(body[10:12], uint16(len(vPlist)))
	copy(body[18:], aPlist)
	copy(body[18+len(aPlist):], vPlist)
	return body
}

func TestHPNegotiateOfferAndAnswerRoundTrip(t *testing.T) {
	now := time.Unix(1730000000, 500_000_000)
	st, offer, err := buildMediaStreamOffer(4, false, true, now)
	if err != nil {
		t.Fatalf("buildMediaStreamOffer: %v", err)
	}
	if offer[0] != msgMediaStreamOptions || offer[1] != 0 {
		t.Fatalf("unexpected offer prefix %x", offer[:4])
	}
	msgSize := int(binary.BigEndian.Uint16(offer[2:4]))
	if msgSize != len(offer)-4 {
		t.Fatalf("message_size=%d, want %d", msgSize, len(offer)-4)
	}
	if gotVer := binary.BigEndian.Uint16(offer[4:6]); gotVer != 3 {
		t.Fatalf("version=%d, want 3", gotVer)
	}
	if gotFlags := binary.BigEndian.Uint32(offer[6:10]); gotFlags != 13 {
		t.Fatalf("flags=%d, want 13", gotFlags)
	}
	aLen := int(binary.BigEndian.Uint16(offer[10:12]))
	vLen := int(binary.BigEndian.Uint16(offer[12:14]))
	wantLen := 36 + hpKeyBlobLen + aLen + hpKeyBlobLen + vLen
	if len(offer) != wantLen {
		t.Fatalf("offer len=%d, want %d", len(offer), wantLen)
	}
	aBlobOff := 36 + hpKeyBlobLen
	vBlobOff := aBlobOff + aLen + hpKeyBlobLen
	if vProto, err := decodeAnswerMediaBlob(offer[vBlobOff : vBlobOff+vLen]); err != nil {
		t.Fatalf("decode video offer blob: %v", err)
	} else if vDesc, ok, _ := findProtoBytesField(vProto, 5); !ok {
		t.Fatal("missing video field 5 in HEVC offer")
	} else if ssrc, ok, _ := findProtoVarintField(vDesc, 1); !ok || uint32(ssrc) != st.clientVideoSSRC {
		t.Fatalf("client video ssrc=%d ok=%v, want %d", ssrc, ok, st.clientVideoSSRC)
	}
	aProto, err := decodeAnswerMediaBlob(offer[aBlobOff : aBlobOff+aLen])
	if err != nil {
		t.Fatalf("decode audio offer blob: %v", err)
	}
	aDesc, ok, err := findProtoBytesField(aProto, 3)
	if err != nil || !ok {
		t.Fatalf("missing audio field 3: ok=%v err=%v", ok, err)
	}
	if ssrc, ok, _ := findProtoVarintField(aDesc, 1); !ok || uint32(ssrc) != st.clientAudioSSRC {
		t.Fatalf("client audio ssrc=%d ok=%v, want %d", ssrc, ok, st.clientAudioSSRC)
	}
	if bitrate, ok, _ := findProtoVarintField(aDesc, 4); !ok || bitrate != hpAudioBitrateOn {
		t.Fatalf("audio bitrate=%d ok=%v, want %d", bitrate, ok, hpAudioBitrateOn)
	}

	_, mutedOffer, err := buildMediaStreamOffer(2, true, false, now)
	if err != nil {
		t.Fatalf("buildMediaStreamOffer muted: %v", err)
	}
	maLen := int(binary.BigEndian.Uint16(mutedOffer[10:12]))
	maProto, err := decodeAnswerMediaBlob(mutedOffer[aBlobOff : aBlobOff+maLen])
	if err != nil {
		t.Fatalf("decode muted audio offer: %v", err)
	}
	maDesc, _, _ := findProtoBytesField(maProto, 3)
	if bitrate, ok, _ := findProtoVarintField(maDesc, 4); !ok || bitrate != 0 {
		t.Fatalf("muted audio bitrate=%d ok=%v, want 0", bitrate, ok)
	}

	mvLen := int(binary.BigEndian.Uint16(mutedOffer[12:14]))
	mvOff := aBlobOff + maLen + hpKeyBlobLen
	mvProto, err := decodeAnswerMediaBlob(mutedOffer[mvOff : mvOff+mvLen])
	if err != nil {
		t.Fatalf("decode video offer: %v", err)
	}
	mvDesc, ok, _ := findProtoBytesField(mvProto, 5)
	if !ok {
		t.Fatal("missing video field 5")
	}
	if gotStripes, ok, _ := findProtoVarintField(mvDesc, 6); !ok || gotStripes != 2 {
		t.Fatalf("stripes=%d ok=%v, want 2", gotStripes, ok)
	}

	portsBody := make([]byte, 20)
	binary.BigEndian.PutUint16(portsBody[0:2], 1)
	binary.BigEndian.PutUint16(portsBody[8:10], 5910)
	binary.BigEndian.PutUint16(portsBody[14:16], 5911)
	parsedPorts, err := parseMediaStreamMessage(portsBody)
	if err != nil || parsedPorts.kind != hpServerMsgPorts || parsedPorts.audioPort != 5910 || parsedPorts.videoPort != 5911 {
		t.Fatalf("unexpected ports parse: %+v err=%v", parsedPorts, err)
	}

	ansBody := testBuildAnswerBlob(t, 0x11223344, 0x55667780, 3840, 2160, 4)
	parsedAns, err := parseMediaStreamMessage(ansBody)
	if err != nil {
		t.Fatalf("parse answer: %v", err)
	}
	if parsedAns.kind != hpServerMsgAnswer ||
		parsedAns.serverAudioSSRC != 0x11223344 ||
		parsedAns.serverVideoSSRC != 0x55667780 ||
		parsedAns.width != 3840 ||
		parsedAns.height != 2160 ||
		parsedAns.stripes != 4 {
		t.Fatalf("unexpected parsed answer: %+v", parsedAns)
	}
}

func TestHPSRTPCryptoAndReplay(t *testing.T) {
	blob := make([]byte, 46)
	for i := range blob {
		blob[i] = byte(i*7 + 3)
	}
	rx, err := newSRTPContext(blob)
	if err != nil {
		t.Fatalf("newSRTPContext: %v", err)
	}
	tx, err := newSRTPContext(blob)
	if err != nil {
		t.Fatalf("newSRTPContext tx: %v", err)
	}

	ext := []byte{0xbe, 0xde, 0x00, 0x01, 0x00, 0x01, 0x00, 0x07}
	plain := []byte("hello-hevc-donl-payload")

	// Start near seq 65534 and roll over ROC 0 -> 1 cleanly across two SSRCs.
	p1 := testSRTPProtectRTP(t, blob, hpVideoHEVCPT, false, 65534, 0, 9000, 0x1000, ext, plain)
	p2 := testSRTPProtectRTP(t, blob, hpVideoHEVCPT, true, 65535, 0, 9000, 0x1000, ext, plain)
	p3 := testSRTPProtectRTP(t, blob, hpVideoHEVCPT, true, 0, 1, 10500, 0x1000, ext, plain)
	p4OtherSSRC := testSRTPProtectRTP(t, blob, hpVideoHEVCPT, true, 12, 0, 10500, 0x1001, ext, plain)

	got1, idx1, err := rx.unprotectRTP(p1)
	if err != nil || idx1 != 65534 || !bytes.Equal(got1.payload, plain) || !bytes.Equal(got1.ext, ext) {
		t.Fatalf("unprotect 65534 failed: idx=%d err=%v payload=%q", idx1, err, got1.payload)
	}
	if _, _, err := rx.unprotectRTP(p1); err == nil {
		t.Fatal("expected replay rejection for duplicate seq 65534")
	}
	if _, idx2, err := rx.unprotectRTP(p2); err != nil || idx2 != 65535 {
		t.Fatalf("unprotect 65535 failed: idx=%d err=%v", idx2, err)
	}
	if _, idx3, err := rx.unprotectRTP(p3); err != nil || idx3 != 65536 {
		t.Fatalf("expected ROC rollover to idx=65536, got idx=%d err=%v", idx3, err)
	}
	if got4, idx4, err := rx.unprotectRTP(p4OtherSSRC); err != nil || idx4 != 12 || got4.ssrc != 0x1001 {
		t.Fatalf("independent SSRC track failed: idx=%d err=%v", idx4, err)
	}

	tampered := append([]byte(nil), p3...)
	tampered[len(tampered)-1] ^= 0xFF
	if _, _, err := rx.unprotectRTP(tampered); err == nil {
		t.Fatal("expected tampered HMAC tag rejection")
	}

	// SRTCP protect / unprotect + replay check.
	rtcpPlain := buildLTRAppAck(0x22334455, 42)
	encRTCP, err := tx.protectRTCP(rtcpPlain)
	if err != nil {
		t.Fatalf("protectRTCP: %v", err)
	}
	if !isRTCPPayloadType(encRTCP[1]) {
		t.Fatalf("expected rtcp-mux PT in [192..223], got %d", encRTCP[1])
	}
	decRTCP, err := rx.unprotectRTCP(encRTCP)
	if err != nil || !bytes.Equal(decRTCP, rtcpPlain) {
		t.Fatalf("unprotectRTCP=%x err=%v, want %x", decRTCP, err, rtcpPlain)
	}
	if _, err := rx.unprotectRTCP(encRTCP); err == nil {
		t.Fatal("expected SRTCP replay rejection")
	}
}

func testMakeRTPExt(pktCount, picNum uint16) []byte {
	ext := make([]byte, 8)
	ext[0], ext[1], ext[2], ext[3] = 0xbe, 0xde, 0x00, 0x01
	binary.BigEndian.PutUint16(ext[4:6], pktCount)
	binary.BigEndian.PutUint16(ext[6:8], picNum)
	return ext
}

func TestHPAssemblerHEVCDONLAndH264(t *testing.T) {
	var emitted []HPStripeFrame
	lossCalled := 0
	asm := newHPVideoAssembler(0x5000, 4, 3840, 2160, HPCodecHEVC, func(f HPStripeFrame) {
		emitted = append(emitted, f)
	}, func() {
		lossCalled++
	})

	// DON 10 on stripe 1 (P-frame, non-key) arrives out of order before DON 9 IDR on stripe 0.
	p10 := make([]byte, 6)
	p10[0], p10[1] = 0x02, 0x01 // NAL type 1 (TRAIL_R)
	binary.BigEndian.PutUint16(p10[2:4], 10)
	p10[4], p10[5] = 0xAA, 0xBB
	asm.push(rtpPacket{pt: hpVideoHEVCPT, seq: 20, timestamp: 9000, ssrc: 0x5001, ext: testMakeRTPExt(1, 10), payload: p10}, 100)
	if len(emitted) != 0 {
		t.Fatalf("expected DON 10 held before IDR, got %d emitted", len(emitted))
	}

	// DON 9 on stripe 0: fragmented IDR (type 19) using FU-49 with 2-byte DONL on both fragments.
	fu1 := []byte{49 << 1, 0x01, 0x80 | 19, 0x00, 9, 0x11, 0x22}
	fu2 := []byte{49 << 1, 0x01, 0x40 | 19, 0x00, 9, 0x33, 0x44}
	asm.push(rtpPacket{pt: hpVideoHEVCPT, seq: 11, timestamp: 9000, ssrc: 0x5000, ext: testMakeRTPExt(2, 9), payload: fu2}, 105)
	asm.push(rtpPacket{pt: hpVideoHEVCPT, seq: 10, timestamp: 9000, ssrc: 0x5000, ext: testMakeRTPExt(2, 9), payload: fu1}, 106)

	if len(emitted) != 2 {
		t.Fatalf("expected DON 9 & DON 10 emitted in order, got %d", len(emitted))
	}
	if emitted[0].DON != 9 || emitted[0].Stripe != 0 || !emitted[0].Keyframe {
		t.Fatalf("unexpected first frame: %+v", emitted[0])
	}
	wantIDR := []byte{0x00, 0x00, 0x00, 0x01, 19 << 1, 0x01, 0x11, 0x22, 0x33, 0x44}
	if !bytes.Equal(emitted[0].AnnexB, wantIDR) {
		t.Fatalf("assembled FU-49 AnnexB=%x, want %x", emitted[0].AnnexB, wantIDR)
	}
	if emitted[1].DON != 10 || emitted[1].Stripe != 1 || emitted[1].Keyframe {
		t.Fatalf("unexpected second frame: %+v", emitted[1])
	}

	// AP-48 with two aggregated NALs at DON 11 on stripe 2.
	nalA := []byte{0x02, 0x01, 0x99}
	nalB := []byte{0x02, 0x01, 0x88}
	ap := make([]byte, 4+2+len(nalA)+2+len(nalB))
	ap[0], ap[1] = 48<<1, 0x01
	binary.BigEndian.PutUint16(ap[2:4], 11)
	off := 4
	binary.BigEndian.PutUint16(ap[off:off+2], uint16(len(nalA)))
	copy(ap[off+2:], nalA)
	off += 2 + len(nalA)
	binary.BigEndian.PutUint16(ap[off:off+2], uint16(len(nalB)))
	copy(ap[off+2:], nalB)
	asm.push(rtpPacket{pt: hpVideoHEVCPT, seq: 30, timestamp: 9000, ssrc: 0x5002, ext: testMakeRTPExt(1, 11), payload: ap}, 110)
	if len(emitted) != 3 || emitted[2].Stripe != 2 {
		t.Fatalf("expected AP-48 emitted as frame 3, got %d", len(emitted))
	}

	// Missing DON 12 while DON 13 arrives -> stall triggers onLoss.
	p13 := []byte{0x02, 0x01, 0x00, 13, 0xCC}
	asm.push(rtpPacket{pt: hpVideoHEVCPT, seq: 40, timestamp: 12000, ssrc: 0x5000, ext: testMakeRTPExt(1, 13), payload: p13}, 120)
	asm.tick(500)
	if lossCalled == 0 {
		t.Fatal("expected stall check to trigger onLoss FIR/PLI request")
	}

	// Verify H.264 type-18 avcC extraction + single-NAL IDR.
	var h264Emitted []HPStripeFrame
	h264Asm := newHPVideoAssembler(0x7000, 1, 1280, 720, HPCodecH264, func(f HPStripeFrame) {
		h264Emitted = append(h264Emitted, f)
	}, nil)
	sps := []byte{0x67, 0x42, 0x00, 0x1e}
	pps := []byte{0x68, 0xce, 0x38, 0x80}
	paramPkt := []byte{0x92, 0x00, 0x00, 0x00, 0x00, 'a', 'v', 'c', 'C', 1, 0x42, 0x00, 0x1e, 0xff, 0xe1, 0, byte(len(sps))}
	paramPkt = append(paramPkt, sps...)
	paramPkt = append(paramPkt, 1, 0, byte(len(pps)))
	paramPkt = append(paramPkt, pps...)
	h264Asm.push(rtpPacket{pt: hpVideoH264PT, seq: 1, timestamp: 1800, ssrc: 0x7000, ext: testMakeRTPExt(2, 1), payload: paramPkt}, 10)
	h264Asm.push(rtpPacket{pt: hpVideoH264PT, seq: 2, marker: true, timestamp: 1800, ssrc: 0x7000, ext: testMakeRTPExt(2, 1), payload: []byte{0x65, 0x88, 0x99}}, 11)
	if len(h264Emitted) != 1 || !h264Emitted[0].Keyframe {
		t.Fatalf("expected H.264 type-18+IDR picture, got %+v", h264Emitted)
	}

	// PT 101 AAC-ELD depayloader.
	apkt, ok := depayloadHPAudio(rtpPacket{pt: hpAudioPT, timestamp: 48000, payload: []byte{1, 2, 3, 4, 5, 6, 7, 8}})
	if !ok || apkt.Codec != "aac_eld" || apkt.PTSMicros != 1_000_000 || len(apkt.Data) != 8 {
		t.Fatalf("unexpected depayloaded audio packet: %+v ok=%v", apkt, ok)
	}
}

type fakeHPWireLayer struct {
	enc cipher.BlockMode
	dec cipher.BlockMode
	seq uint32
}

func newFakeHPWireLayer(key, iv []byte) *fakeHPWireLayer {
	blk, _ := aes.NewCipher(key)
	return &fakeHPWireLayer{
		enc: cipher.NewCBCEncrypter(blk, iv),
		dec: cipher.NewCBCDecrypter(blk, iv),
	}
}

func (l *fakeHPWireLayer) writeMsg(w io.Writer, msg []byte) error {
	plainLen := 2 + len(msg) + sha1.Size
	filler := (aes.BlockSize - plainLen%aes.BlockSize) % aes.BlockSize
	plain := make([]byte, 2+len(msg)+filler+sha1.Size)
	binary.BigEndian.PutUint16(plain[:2], uint16(len(msg)))
	copy(plain[2:], msg)
	var seq [4]byte
	binary.BigEndian.PutUint32(seq[:], l.seq)
	l.seq++
	h := sha1.New()
	_, _ = h.Write(seq[:])
	_, _ = h.Write(plain[:len(plain)-sha1.Size])
	copy(plain[len(plain)-sha1.Size:], h.Sum(nil))
	ct := make([]byte, len(plain))
	l.enc.CryptBlocks(ct, plain)
	var hdr [2]byte
	binary.BigEndian.PutUint16(hdr[:], uint16(len(ct)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err := w.Write(ct)
	return err
}

func (l *fakeHPWireLayer) readMsg(r io.Reader) ([]byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	sz := int(binary.BigEndian.Uint16(hdr[:]))
	ct := make([]byte, sz)
	if _, err := io.ReadFull(r, ct); err != nil {
		return nil, err
	}
	plain := make([]byte, sz)
	l.dec.CryptBlocks(plain, ct)
	n := int(binary.BigEndian.Uint16(plain[:2]))
	return plain[2 : 2+n], nil
}

func testMakeFakeRectUpdate(enc int32, w, h int, body []byte) []byte {
	msg := make([]byte, 16+len(body))
	binary.BigEndian.PutUint16(msg[2:4], 1)
	binary.BigEndian.PutUint16(msg[8:10], uint16(w))
	binary.BigEndian.PutUint16(msg[10:12], uint16(h))
	binary.BigEndian.PutUint32(msg[12:16], uint32(enc))
	copy(msg[16:], body)
	return msg
}

func TestHPLoopbackMediaResizeAndAudio(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	srvAudioConn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer srvAudioConn.Close()
	srvVideoConn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer srvVideoConn.Close()

	offerCount := make(chan int, 8)
	ackSeen := make(chan uint16, 8)

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(8 * time.Second))

		_, _ = conn.Write([]byte("RFB 003.889\n"))
		var ver [12]byte
		_, _ = io.ReadFull(conn, ver[:])
		_, _ = conn.Write([]byte{1, 30})
		var sel [1]byte
		_, _ = io.ReadFull(conn, sel[:])

		prime, _ := new(big.Int).SetString(testPrimeHex, 16)
		priv := big.NewInt(7)
		pub := new(big.Int).Exp(big.NewInt(2), priv, prime)
		var hdr [4]byte
		binary.BigEndian.PutUint16(hdr[0:2], 2)
		binary.BigEndian.PutUint16(hdr[2:4], 128)
		_, _ = conn.Write(hdr[:])
		_, _ = conn.Write(leftPad(prime, 128))
		_, _ = conn.Write(leftPad(pub, 128))

		reply := make([]byte, 256)
		if _, err := io.ReadFull(conn, reply); err != nil {
			return
		}
		shared := new(big.Int).Exp(new(big.Int).SetBytes(reply[128:]), priv, prime)
		wrapKey := md5.Sum(leftPad(shared, 128))
		blk, _ := aes.NewCipher(wrapKey[:])
		_, _ = conn.Write([]byte{0, 0, 0, 0})

		var ci [1]byte
		_, _ = io.ReadFull(conn, ci[:])
		sInit := make([]byte, 28)
		binary.BigEndian.PutUint16(sInit[0:2], 320)
		binary.BigEndian.PutUint16(sInit[2:4], 180)
		sInit[4], sInit[5], sInit[7] = 32, 24, 1
		binary.BigEndian.PutUint16(sInit[8:10], 255)
		binary.BigEndian.PutUint16(sInit[10:12], 255)
		binary.BigEndian.PutUint16(sInit[12:14], 255)
		sInit[15], sInit[16] = 8, 16
		binary.BigEndian.PutUint32(sInit[20:24], 4)
		copy(sInit[24:], "HP01")
		_, _ = conn.Write(sInit)

		var prelude [78]byte
		_, _ = io.ReadFull(conn, prelude[:])
		newKey := make([]byte, 16)
		newIV := make([]byte, 16)
		_, _ = rand.Read(newKey)
		_, _ = rand.Read(newIV)
		rekey := make([]byte, 16+36)
		binary.BigEndian.PutUint16(rekey[2:4], 1)
		binary.BigEndian.PutUint32(rekey[12:16], uint32(EncodingAppleRekey))
		binary.BigEndian.PutUint32(rekey[16:20], 1)
		blk.Encrypt(rekey[20:36], newKey)
		blk.Encrypt(rekey[36:52], newIV)
		_, _ = conn.Write(rekey)

		var stop [8]byte
		_, _ = io.ReadFull(conn, stop[:])
		sec := newFakeHPWireLayer(newKey, newIV)
		br := bufio.NewReader(conn)

		// Announce media ports (Kind 1 on 0x3f2) and trigger HP offer via 0x456 DeviceInfo.
		portsPayload := make([]byte, 22)
		binary.BigEndian.PutUint16(portsPayload[0:2], 20)
		binary.BigEndian.PutUint16(portsPayload[2:4], 1)
		binary.BigEndian.PutUint16(portsPayload[10:12], uint16(srvAudioConn.LocalAddr().(*net.UDPAddr).Port))
		binary.BigEndian.PutUint16(portsPayload[16:18], uint16(srvVideoConn.LocalAddr().(*net.UDPAddr).Port))
		_ = sec.writeMsg(conn, testMakeFakeRectUpdate(int32(EncodingAppleMediaAnnounce), 0, 0, portsPayload))
		_ = sec.writeMsg(conn, testMakeFakeRectUpdate(int32(EncodingAppleDeviceInfo), 0, 0, []byte{0, 2, 0, 0}))

		offersSeen := 0
		var clientVideoAddr *net.UDPAddr
		var clientAudioAddr *net.UDPAddr
		var clientVideoIn *srtpContext
		var clientAudioOutKey []byte
		var clientVideoOutKey []byte

		for {
			rec, err := sec.readMsg(br)
			if err != nil {
				return
			}
			if len(rec) == 0 {
				continue
			}
			switch rec[0] {
			case msgMediaStreamOptions:
				offersSeen++
				offerCount <- offersSeen
				aKeys := rec[36 : 36+92]
				aLen := int(binary.BigEndian.Uint16(rec[10:12]))
				vKeys := rec[36+92+aLen : 36+92+aLen+92]
				clientAudioOutKey = append([]byte(nil), aKeys[46:92]...)
				clientVideoOutKey = append([]byte(nil), vKeys[46:92]...)
				clientVideoIn, _ = newSRTPContext(vKeys[:46])

				ansBody := testBuildAnswerBlob(t, 0x6000, 0x5000, 640, 360, 2)
				ansWrapped := make([]byte, 2+len(ansBody))
				binary.BigEndian.PutUint16(ansWrapped[:2], uint16(len(ansBody)))
				copy(ansWrapped[2:], ansBody)
				_ = sec.writeMsg(conn, testMakeFakeRectUpdate(int32(EncodingAppleMediaAnnounce), 0, 0, ansWrapped))

				if offersSeen == 1 {
					// Read client's UDP punch packets to discover client ephemeral addresses.
					buf := make([]byte, 2048)
					_, cVA, err1 := srvVideoConn.ReadFromUDP(buf)
					_, cAA, err2 := srvAudioConn.ReadFromUDP(buf)
					if err1 == nil && err2 == nil {
						clientVideoAddr = cVA
						clientAudioAddr = cAA
						go func() {
							for {
								n, _, rErr := srvVideoConn.ReadFromUDP(buf)
								if rErr != nil {
									return
								}
								if clientVideoIn != nil && n > 14 && isRTCPPayloadType(buf[1]) {
									if plain, uErr := clientVideoIn.unprotectRTCP(buf[:n]); uErr == nil && len(plain) >= 16 {
										if binary.BigEndian.Uint32(plain[0:4]) == 0x80CC0003 {
											ackSeen <- uint16(binary.BigEndian.Uint32(plain[12:16]))
										}
									}
								}
							}
						}()
						// Send 2 stripes in reverse order (DON 2 before DON 1) and 1 audio packet.
						p1 := []byte{19 << 1, 0x01, 0x00, 0x01, 0xAA, 0xBB}
						p2 := []byte{0x02, 0x01, 0x00, 0x02, 0xCC, 0xDD}
						rtp2 := testSRTPProtectRTP(t, clientVideoOutKey, hpVideoHEVCPT, true, 1, 0, 9000, 0x5001, testMakeRTPExt(1, 2), p2)
						rtp1 := testSRTPProtectRTP(t, clientVideoOutKey, hpVideoHEVCPT, true, 1, 0, 9000, 0x5000, testMakeRTPExt(1, 1), p1)
						_, _ = srvVideoConn.WriteToUDP(rtp2, clientVideoAddr)
						_, _ = srvVideoConn.WriteToUDP(rtp1, clientVideoAddr)

						aud := testSRTPProtectRTP(t, clientAudioOutKey, hpAudioPT, true, 5, 0, 4800, 0x6000, nil, []byte{1, 2, 3, 4, 5, 6, 7, 8, 9})
						_, _ = srvAudioConn.WriteToUDP(aud, clientAudioAddr)
					}
				}
			case msgSetDisplayConfig:
				if offersSeen >= 1 {
					layout := make([]byte, 16)
					binary.BigEndian.PutUint16(layout[0:2], 14)
					binary.BigEndian.PutUint16(layout[4:6], 1280)
					binary.BigEndian.PutUint16(layout[6:8], 720)
					binary.BigEndian.PutUint16(layout[8:10], 2560)
					binary.BigEndian.PutUint16(layout[10:12], 1440)
					_ = sec.writeMsg(conn, testMakeFakeRectUpdate(int32(EncodingAppleDisplayLayout), 2560, 1440, layout))
				}
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	sess, err := Dial(ctx, Options{
		Addr:            ln.Addr().String(),
		Username:        "dev",
		Password:        "pw",
		HighPerformance: true,
		AudioEnabled:    true,
		Stripes:         2,
		HPTimeout:       3 * time.Second,
	})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer sess.Close()

	var (
		mu      sync.Mutex
		stripes []HPStripeFrame
		audios  []HPAudioPacket
		states  []HPStatus
	)
	gotAll := make(chan struct{})
	var closeGotOnce sync.Once
	sess.OnVideoStripe(func(f HPStripeFrame) {
		mu.Lock()
		stripes = append(stripes, f)
		done := len(stripes) >= 2 && len(audios) >= 1
		mu.Unlock()
		if done {
			closeGotOnce.Do(func() { close(gotAll) })
		}
	})
	sess.OnAudio(func(a HPAudioPacket) {
		mu.Lock()
		audios = append(audios, a)
		done := len(stripes) >= 2 && len(audios) >= 1
		mu.Unlock()
		if done {
			closeGotOnce.Do(func() { close(gotAll) })
		}
	})
	sess.OnHPStatus(func(st HPStatus) {
		mu.Lock()
		states = append(states, st)
		mu.Unlock()
	})

	runErrCh := make(chan error, 1)
	go func() { runErrCh <- sess.Run(ctx) }()

	select {
	case first := <-offerCount:
		if first != 1 {
			t.Fatalf("expected offer 1, got %d", first)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for initial 0x1c offer")
	}
	select {
	case <-gotAll:
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for SRTP video stripes + AAC-ELD audio")
	}

	mu.Lock()
	if stripes[0].DON != 1 || stripes[0].Stripe != 0 || !stripes[0].Keyframe || stripes[1].DON != 2 || stripes[1].Stripe != 1 {
		t.Fatalf("unexpected emitted stripes order: %+v", stripes)
	}
	if audios[0].Codec != "aac_eld" || len(audios[0].Data) != 9 {
		t.Fatalf("unexpected audio packet: %+v", audios[0])
	}
	mu.Unlock()

	select {
	case ackDON := <-ackSeen:
		if ackDON != 1 && ackDON != 2 {
			t.Fatalf("unexpected LTR ACK DON %d", ackDON)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for client SRTCP LTR APP ACK")
	}

	if err := sess.SendDisplayConfiguration("Kong Display", 1280, 720, 2); err != nil {
		t.Fatalf("SendDisplayConfiguration: %v", err)
	}
	select {
	case second := <-offerCount:
		if second < 2 {
			t.Fatalf("expected re-offer on display resize, got %d", second)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for 0x1c re-offer after resize")
	}
	_ = sess.Close()
}

func TestHPTimeoutFallbackToTCPFramebuffer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		_, _ = conn.Write([]byte("RFB 003.889\n"))
		var ver [12]byte
		_, _ = io.ReadFull(conn, ver[:])
		_, _ = conn.Write([]byte{1, 30})
		var sel [1]byte
		_, _ = io.ReadFull(conn, sel[:])

		prime, _ := new(big.Int).SetString(testPrimeHex, 16)
		priv := big.NewInt(5)
		pub := new(big.Int).Exp(big.NewInt(2), priv, prime)
		var hdr [4]byte
		binary.BigEndian.PutUint16(hdr[0:2], 2)
		binary.BigEndian.PutUint16(hdr[2:4], 128)
		_, _ = conn.Write(hdr[:])
		_, _ = conn.Write(leftPad(prime, 128))
		_, _ = conn.Write(leftPad(pub, 128))

		reply := make([]byte, 256)
		_, _ = io.ReadFull(conn, reply)
		shared := new(big.Int).Exp(new(big.Int).SetBytes(reply[128:]), priv, prime)
		wrapKey := md5.Sum(leftPad(shared, 128))
		blk, _ := aes.NewCipher(wrapKey[:])
		_, _ = conn.Write([]byte{0, 0, 0, 0})

		var ci [1]byte
		_, _ = io.ReadFull(conn, ci[:])
		sInit := make([]byte, 28)
		binary.BigEndian.PutUint16(sInit[0:2], 4)
		binary.BigEndian.PutUint16(sInit[2:4], 2)
		sInit[4], sInit[5], sInit[7] = 32, 24, 1
		binary.BigEndian.PutUint16(sInit[8:10], 255)
		binary.BigEndian.PutUint16(sInit[10:12], 255)
		binary.BigEndian.PutUint16(sInit[12:14], 255)
		sInit[15], sInit[16] = 8, 16
		binary.BigEndian.PutUint32(sInit[20:24], 4)
		copy(sInit[24:], "FB01")
		_, _ = conn.Write(sInit)

		var prelude [78]byte
		_, _ = io.ReadFull(conn, prelude[:])
		newKey := make([]byte, 16)
		newIV := make([]byte, 16)
		_, _ = rand.Read(newKey)
		_, _ = rand.Read(newIV)
		rekey := make([]byte, 16+36)
		binary.BigEndian.PutUint16(rekey[2:4], 1)
		binary.BigEndian.PutUint32(rekey[12:16], uint32(EncodingAppleRekey))
		binary.BigEndian.PutUint32(rekey[16:20], 1)
		blk.Encrypt(rekey[20:36], newKey)
		blk.Encrypt(rekey[36:52], newIV)
		_, _ = conn.Write(rekey)

		var stop [8]byte
		_, _ = io.ReadFull(conn, stop[:])
		sec := newFakeHPWireLayer(newKey, newIV)
		br := bufio.NewReader(conn)

		// Announce HP via 0x456, then deliberately ignore client's 0x1c.
		_ = sec.writeMsg(conn, testMakeFakeRectUpdate(int32(EncodingAppleDeviceInfo), 0, 0, []byte{0, 2, 0, 0}))

		sentFrame := false
		for {
			rec, err := sec.readMsg(br)
			if err != nil {
				return
			}
			if len(rec) > 0 && rec[0] == msgFramebufferUpdate && rec[1] == 0 && !sentFrame {
				// After fallback triggers RequestFullUpdate, deliver Raw RGBA frame!
				sentFrame = true
				raw := make([]byte, 16+4*2*4)
				binary.BigEndian.PutUint16(raw[2:4], 1)
				binary.BigEndian.PutUint16(raw[8:10], 4)
				binary.BigEndian.PutUint16(raw[10:12], 2)
				for i := 16; i < len(raw); i += 4 {
					raw[i], raw[i+1], raw[i+2], raw[i+3] = 0x33, 0x44, 0x55, 0xff
				}
				_ = sec.writeMsg(conn, raw)
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	sess, err := Dial(ctx, Options{
		Addr:            ln.Addr().String(),
		Username:        "dev",
		Password:        "pw",
		HighPerformance: true,
		HPTimeout:       120 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer sess.Close()

	fallbackCh := make(chan HPStatus, 4)
	frameCh := make(chan struct{}, 4)
	sess.OnHPStatus(func(st HPStatus) {
		if !st.Active && st.FallbackReason != "" {
			fallbackCh <- st
		}
	})
	sess.OnFrame(func() {
		select {
		case frameCh <- struct{}{}:
		default:
		}
	})
	go func() { _ = sess.Run(ctx) }()

	select {
	case st := <-fallbackCh:
		if st.FallbackReason == "" {
			t.Fatal("expected fallback reason")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for HP fallback status")
	}

	var raw []byte
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-frameCh:
		case <-time.After(50 * time.Millisecond):
		}
		w, h, cp := sess.CopyFrame(raw)
		raw = cp
		if w == 4 && h == 2 && len(cp) >= 32 && cp[0] == 0x33 && cp[1] == 0x44 && cp[2] == 0x55 {
			return
		}
	}
	t.Fatal("expected fallback TCP RFB pixels after HP timeout")
}

// Keep unused-import guards satisfied if zlib is validated here too.
var _ = errors.New
var _ = zlib.NewReader
