package appleshare

import (
	"bufio"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"sync"
)

// wire owns the TCP connection and switches between cleartext and the
// encrypted record layer without changing callers.
type wire struct {
	conn net.Conn
	r    *bufio.Reader
	w    *bufio.Writer

	wmu      sync.Mutex
	secure   *secureLayer
	keyBlock cipher.Block
}

func newWire(conn net.Conn) *wire {
	return &wire{
		conn: conn,
		r:    bufio.NewReaderSize(conn, 256<<10),
		w:    bufio.NewWriterSize(conn, 64<<10),
	}
}

func (w *wire) readFull(b []byte) error {
	if w.secure != nil {
		return w.secure.readFull(w.r, b)
	}
	_, err := io.ReadFull(w.r, b)
	return err
}

func (w *wire) readU8() (uint8, error) {
	var b [1]byte
	err := w.readFull(b[:])
	return b[0], err
}

func (w *wire) readU16() (uint16, error) {
	var b [2]byte
	if err := w.readFull(b[:]); err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint16(b[:]), nil
}

func (w *wire) readU32() (uint32, error) {
	var b [4]byte
	if err := w.readFull(b[:]); err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint32(b[:]), nil
}

func (w *wire) readBytes(n int) ([]byte, error) {
	b := make([]byte, n)
	if err := w.readFull(b); err != nil {
		return nil, err
	}
	return b, nil
}

// writeMessage sends one client message. When the record layer is active the
// message becomes exactly one record.
func (w *wire) writeMessage(msg []byte) error {
	w.wmu.Lock()
	defer w.wmu.Unlock()
	return w.writeMessageLocked(msg)
}

func (w *wire) writeMessageLocked(msg []byte) error {
	if w.secure != nil {
		return w.secure.writeMessage(w.w, msg)
	}
	if _, err := w.w.Write(msg); err != nil {
		return err
	}
	return w.w.Flush()
}

func (w *wire) setKey(key []byte) error {
	if len(key) != 16 {
		return nil
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return fmt.Errorf("appleshare: key cipher: %w", err)
	}
	w.wmu.Lock()
	w.keyBlock = block
	w.wmu.Unlock()
	return nil
}

func (w *wire) writeRaw(b []byte) error {
	w.wmu.Lock()
	defer w.wmu.Unlock()
	if _, err := w.w.Write(b); err != nil {
		return err
	}
	return w.w.Flush()
}

func (w *wire) activateSecure(key, iv []byte) error {
	layer, err := newSecureLayer(key, iv)
	if err != nil {
		return err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return fmt.Errorf("appleshare: key cipher: %w", err)
	}
	w.wmu.Lock()
	defer w.wmu.Unlock()
	if w.w.Buffered() > 0 {
		if err := w.w.Flush(); err != nil {
			return err
		}
	}
	w.secure = layer
	w.keyBlock = block
	return nil
}

func (w *wire) rekey(payload []byte) error {
	w.wmu.Lock()
	defer w.wmu.Unlock()
	if w.secure == nil {
		return nil
	}
	if err := w.secure.rekey(payload); err != nil {
		return err
	}
	block, err := aes.NewCipher(w.secure.key)
	if err != nil {
		return fmt.Errorf("appleshare: rekey input cipher: %w", err)
	}
	w.keyBlock = block
	return nil
}

func (w *wire) close() error {
	return w.conn.Close()
}

func be16(b []byte, v uint16) {
	binary.BigEndian.PutUint16(b, v)
}

func be32(b []byte, v uint32) {
	binary.BigEndian.PutUint32(b, v)
}

func fmtShortRead(what string, err error) error {
	return fmt.Errorf("appleshare: read %s: %w", what, err)
}
