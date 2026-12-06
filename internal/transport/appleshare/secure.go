package appleshare

import (
	"bufio"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// secureLayer is the Apple AES-128-CBC record layer. One CBC context spans
// the session in each direction and sequence numbers never reset.
type secureLayer struct {
	wrapKey []byte
	key     []byte
	iv      []byte

	enc cipher.BlockMode
	dec cipher.BlockMode

	sendSeq uint32
	recvSeq uint32

	pending []byte
}

func newSecureLayer(key, iv []byte) (*secureLayer, error) {
	layer := &secureLayer{wrapKey: append([]byte(nil), key...), key: append([]byte(nil), key...), iv: append([]byte(nil), iv...)}
	if err := layer.resetCiphers(); err != nil {
		return nil, err
	}
	return layer, nil
}

func (s *secureLayer) resetCiphers() error {
	if len(s.key) != 16 || len(s.iv) != 16 {
		return fmt.Errorf("appleshare: record key and IV must be 16 bytes, got %d/%d", len(s.key), len(s.iv))
	}
	block, err := aes.NewCipher(s.key)
	if err != nil {
		return fmt.Errorf("appleshare: record cipher: %w", err)
	}
	s.enc = cipher.NewCBCEncrypter(block, s.iv)
	s.dec = cipher.NewCBCDecrypter(block, s.iv)
	return nil
}

func (s *secureLayer) readFull(r *bufio.Reader, dst []byte) error {
	for len(dst) > 0 {
		if len(s.pending) == 0 {
			if err := s.readRecord(r); err != nil {
				return err
			}
			continue
		}
		n := copy(dst, s.pending)
		s.pending = s.pending[n:]
		dst = dst[n:]
	}
	return nil
}

func (s *secureLayer) readRecord(r *bufio.Reader) error {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return fmtShortRead("record length", err)
	}
	size := int(binary.BigEndian.Uint16(hdr[:]))
	if size == 0 || size%aes.BlockSize != 0 {
		return fmt.Errorf("appleshare: invalid record length %d", size)
	}
	ciphertext := make([]byte, size)
	if _, err := io.ReadFull(r, ciphertext); err != nil {
		return fmtShortRead("record body", err)
	}
	plain := make([]byte, size)
	s.dec.CryptBlocks(plain, ciphertext)
	if size < 2+sha1.Size {
		return errors.New("appleshare: record too short")
	}
	trailer := plain[size-sha1.Size:]
	sum := sha1.Sum(append(seqBytes(s.recvSeq), plain[:size-sha1.Size]...))
	if !equalBytes(trailer, sum[:]) {
		return errors.New("appleshare: record integrity check failed")
	}
	s.recvSeq++
	bodyLen := int(binary.BigEndian.Uint16(plain[:2]))
	if bodyLen > size-2-sha1.Size {
		return fmt.Errorf("appleshare: record body length %d exceeds record", bodyLen)
	}
	s.pending = append(s.pending[:0], plain[2:2+bodyLen]...)
	return nil
}

// maxRecordMessage is the largest message one record can carry: the 16-bit
// record length must cover the 2-byte body length, the body, and the SHA-1
// trailer in whole AES blocks.
const maxRecordMessage = 0xFFF0 - 2 - sha1.Size

func (s *secureLayer) writeMessage(w *bufio.Writer, msg []byte) error {
	if len(msg) > maxRecordMessage {
		// Both length fields are 16 bits wide. Writing a longer message would
		// wrap them and desynchronise the record stream for the whole session.
		return fmt.Errorf("appleshare: message of %d bytes exceeds the %d-byte record limit", len(msg), maxRecordMessage)
	}
	plainLen := 2 + len(msg) + sha1.Size
	filler := (aes.BlockSize - plainLen%aes.BlockSize) % aes.BlockSize
	plain := make([]byte, 2+len(msg)+filler+sha1.Size)
	be16(plain[:2], uint16(len(msg)))
	copy(plain[2:], msg)
	if filler > 0 {
		if _, err := rand.Read(plain[2+len(msg) : 2+len(msg)+filler]); err != nil {
			return err
		}
	}
	sum := sha1.Sum(append(seqBytes(s.sendSeq), plain[:len(plain)-sha1.Size]...))
	copy(plain[len(plain)-sha1.Size:], sum[:])

	ciphertext := make([]byte, len(plain))
	s.enc.CryptBlocks(ciphertext, plain)
	var hdr [2]byte
	be16(hdr[:], uint16(len(ciphertext)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if _, err := w.Write(ciphertext); err != nil {
		return err
	}
	if err := w.Flush(); err != nil {
		return err
	}
	s.sendSeq++
	return nil
}

// unwrapRekey decrypts the 36-byte rekey payload with the current wrap key.
func unwrapRekey(wrapKey, payload []byte) (key, iv []byte, err error) {
	if len(payload) < 36 {
		return nil, nil, fmt.Errorf("appleshare: short rekey payload (%d bytes)", len(payload))
	}
	block, err := aes.NewCipher(wrapKey)
	if err != nil {
		return nil, nil, fmt.Errorf("appleshare: rekey cipher: %w", err)
	}
	key = make([]byte, 16)
	iv = make([]byte, 16)
	block.Decrypt(key, payload[4:20])
	block.Decrypt(iv, payload[20:36])
	return key, iv, nil
}

// rekey installs a new record key and IV, and rotates the wrap key to the new
// content key for the next rekey.
func (s *secureLayer) rekey(payload []byte) error {
	key, iv, err := unwrapRekey(s.wrapKey, payload)
	if err != nil {
		return err
	}
	s.key, s.iv, s.wrapKey = key, iv, key
	return s.resetCiphers()
}

func seqBytes(seq uint32) []byte {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], seq)
	return b[:]
}

func equalBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	var v byte
	for i := range a {
		v |= a[i] ^ b[i]
	}
	return v == 0
}
