package meshconn

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"kong/internal/kongproto"
)

// localDatagramMax is the largest datagram an app sends on its local link:
// the payload every QUIC path carries, so the server can pass it on to any
// link unchanged.
const localDatagramMax = 1200

// localDatagramQueue bounds datagrams read from the channel and not yet
// taken by the link's reader; beyond it they are dropped, as on any path.
const localDatagramQueue = 1024

// localDatagrams is the datagram channel of a local link.
type localDatagrams struct {
	conn net.Conn
	in   chan []byte
	wmu  sync.Mutex
	done chan struct{}
}

// OpenLocalDatagrams opens the datagram channel of the local link l for the
// client named clientID. Media from other devices then arrives on l through
// the server's links.
func OpenLocalDatagrams(ctx context.Context, l Link, clientID string) error {
	ll, ok := l.(*localLink)
	if !ok {
		return errors.New("not a local link")
	}
	ll.dgMu.Lock()
	defer ll.dgMu.Unlock()
	if ll.dg != nil {
		select {
		case <-ll.dg.done:
		default:
			return nil
		}
	}
	s, err := ll.OpenStream(ctx, kongproto.LaneInteractive)
	if err != nil {
		return err
	}
	conn := net.Conn(s)
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	req := "POST " + kongproto.LinkDatagramsPath + " HTTP/1.1\r\n" +
		"Host: local\r\n" +
		"Connection: Upgrade\r\n" +
		"Upgrade: " + kongproto.LinkDatagramsProtocol + "\r\n" +
		kongproto.HeaderClient + ": " + clientID + "\r\n\r\n"
	if _, err := io.WriteString(conn, req); err != nil {
		_ = conn.Close()
		return err
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		_ = conn.Close()
		return err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols || !strings.EqualFold(resp.Header.Get("Upgrade"), kongproto.LinkDatagramsProtocol) {
		_ = resp.Body.Close()
		_ = conn.Close()
		return fmt.Errorf("datagram channel refused: %s", resp.Status)
	}
	_ = conn.SetDeadline(time.Time{})
	dg := &localDatagrams{conn: conn, in: make(chan []byte, localDatagramQueue), done: make(chan struct{})}
	ll.dg = dg
	go dg.readLoop(br)
	return nil
}

func (d *localDatagrams) readLoop(br *bufio.Reader) {
	defer close(d.done)
	for {
		b, err := ReadDatagramFrame(br)
		if err != nil {
			return
		}
		select {
		case d.in <- b:
		default:
		}
	}
}

func (d *localDatagrams) send(b []byte) error {
	d.wmu.Lock()
	defer d.wmu.Unlock()
	return WriteDatagramFrame(d.conn, b)
}

func (l *localLink) datagrams() *localDatagrams {
	l.dgMu.Lock()
	defer l.dgMu.Unlock()
	return l.dg
}

func (l *localLink) SendDatagram(b []byte) error {
	dg := l.datagrams()
	if dg == nil {
		return ErrNoDatagrams
	}
	return dg.send(b)
}

func (l *localLink) ReadDatagram(ctx context.Context) ([]byte, error) {
	dg := l.datagrams()
	if dg == nil {
		return nil, ErrNoDatagrams
	}
	select {
	case b := <-dg.in:
		return b, nil
	case <-dg.done:
		return nil, ErrNoDatagrams
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (l *localLink) MaxDatagramSize() int {
	dg := l.datagrams()
	if dg == nil {
		return 0
	}
	select {
	case <-dg.done:
		return 0
	default:
		return localDatagramMax
	}
}

func (l *localLink) datagramHub() *DatagramHub { return l.hub }

// WriteDatagramFrame writes one datagram on a stream that carries
// datagrams: a 2-byte big-endian length, then the bytes.
func WriteDatagramFrame(w io.Writer, b []byte) error {
	if len(b) > 0xffff {
		return fmt.Errorf("datagram of %d bytes is too large", len(b))
	}
	buf := make([]byte, 2+len(b))
	binary.BigEndian.PutUint16(buf, uint16(len(b)))
	copy(buf[2:], b)
	_, err := w.Write(buf)
	return err
}

// ReadDatagramFrame reads one datagram written by WriteDatagramFrame.
func ReadDatagramFrame(r *bufio.Reader) ([]byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	b := make([]byte, binary.BigEndian.Uint16(hdr[:]))
	if _, err := io.ReadFull(r, b); err != nil {
		return nil, err
	}
	return b, nil
}
