package appleshare

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// A relay carries a Screen Sharing session through Kong on the shared Mac.
// Kong there connects to its own Screen Sharing from a second local address,
// so macOS sends the High-Performance media to sockets Kong holds, and both
// the session bytes and the media cross Kong's link as frames:
//
//	[kind u8][length u32][payload]
//
// The first frame from the Mac is a status. A media payload starts with the
// flow (0 audio, 1 video) and a u16 port: the Mac's port toward it, the port
// it came from toward the viewer.
const (
	relayFrameStatus byte = 0
	relayFrameRFB    byte = 1
	relayFrameMedia  byte = 2

	relayStatusReady     byte = 0
	relayStatusNoAnswer  byte = 1
	relayStatusNoAddress byte = 2

	relayMaxFrame  = 1 << 20
	relayChunk     = 64 << 10
	relayMediaHead = 3
)

var errRelayFrame = errors.New("appleshare: bad relay frame")

// relayConn is the viewer's end: the session reads and writes it like the TCP
// connection, and media frames go to the open media path as they pass.
type relayConn struct {
	conn net.Conn
	r    *bufio.Reader
	left int // bytes of the current session frame not yet read

	wmu  sync.Mutex
	sink atomic.Pointer[relayMedia]
}

// openRelay waits for the Mac's status on a fresh relay stream.
func openRelay(conn net.Conn) (*relayConn, error) {
	c := &relayConn{conn: conn, r: bufio.NewReaderSize(conn, 64<<10)}
	kind, n, err := c.readHeader()
	if err != nil {
		return nil, fmt.Errorf("%w: relay: %w", ErrNoAnswer, err)
	}
	if kind != relayFrameStatus || n != 1 {
		return nil, errRelayFrame
	}
	code, err := c.r.ReadByte()
	if err != nil {
		return nil, fmt.Errorf("%w: relay: %w", ErrNoAnswer, err)
	}
	switch code {
	case relayStatusReady:
		return c, nil
	case relayStatusNoAddress:
		return nil, fmt.Errorf("%w: the Mac has no network address to share from", ErrNoAnswer)
	default:
		return nil, fmt.Errorf("%w: Screen Sharing is not answering on the Mac", ErrNoAnswer)
	}
}

func (c *relayConn) readHeader() (byte, int, error) {
	var h [5]byte
	if _, err := io.ReadFull(c.r, h[:]); err != nil {
		return 0, 0, err
	}
	n := binary.BigEndian.Uint32(h[1:])
	if n > relayMaxFrame {
		return 0, 0, errRelayFrame
	}
	return h[0], int(n), nil
}

func (c *relayConn) Read(p []byte) (int, error) {
	for c.left == 0 {
		kind, n, err := c.readHeader()
		if err != nil {
			return 0, err
		}
		switch kind {
		case relayFrameRFB:
			c.left = n
		case relayFrameMedia:
			pkt := make([]byte, n)
			if _, err := io.ReadFull(c.r, pkt); err != nil {
				return 0, err
			}
			if m := c.sink.Load(); m != nil {
				m.deliver(pkt)
			}
		default:
			return 0, errRelayFrame
		}
	}
	if len(p) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	c.left -= n
	return n, err
}

func (c *relayConn) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		chunk := p
		if len(chunk) > relayChunk {
			chunk = chunk[:relayChunk]
		}
		if err := c.writeFrame(relayFrameRFB, nil, chunk); err != nil {
			return written, err
		}
		written += len(chunk)
		p = p[len(chunk):]
	}
	return written, nil
}

func (c *relayConn) writeFrame(kind byte, head, payload []byte) error {
	buf := make([]byte, 5+len(head)+len(payload))
	buf[0] = kind
	binary.BigEndian.PutUint32(buf[1:5], uint32(len(head)+len(payload)))
	copy(buf[5:], head)
	copy(buf[5+len(head):], payload)
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, err := c.conn.Write(buf)
	return err
}

func (c *relayConn) Close() error {
	if m := c.sink.Load(); m != nil {
		m.close()
	}
	return c.conn.Close()
}

func (c *relayConn) LocalAddr() net.Addr                { return c.conn.LocalAddr() }
func (c *relayConn) RemoteAddr() net.Addr               { return c.conn.RemoteAddr() }
func (c *relayConn) SetDeadline(t time.Time) error      { return c.conn.SetDeadline(t) }
func (c *relayConn) SetReadDeadline(t time.Time) error  { return c.conn.SetReadDeadline(t) }
func (c *relayConn) SetWriteDeadline(t time.Time) error { return c.conn.SetWriteDeadline(t) }

// openMedia makes m the receiver of media frames, replacing an earlier one.
func (c *relayConn) openMedia() *relayMedia {
	m := &relayMedia{
		conn:  c,
		audio: make(chan []byte, 256),
		video: make(chan []byte, 2048),
		done:  make(chan struct{}),
	}
	if prev := c.sink.Swap(m); prev != nil {
		prev.close()
	}
	return m
}

// relayMedia is the media path of a relayed session.
type relayMedia struct {
	conn         *relayConn
	audio, video chan []byte
	done         chan struct{}
	once         sync.Once
}

func (m *relayMedia) deliver(pkt []byte) {
	if len(pkt) < relayMediaHead {
		return
	}
	ch := m.audio
	if pkt[0] == 1 {
		ch = m.video
	}
	select {
	case ch <- pkt[relayMediaHead:]:
	default: // a full queue drops, as a socket buffer would
	}
}

func (m *relayMedia) read(video bool, buf []byte) (int, error) {
	ch := m.audio
	if video {
		ch = m.video
	}
	select {
	case pkt := <-ch:
		return copy(buf, pkt), nil
	case <-m.done:
		return 0, net.ErrClosed
	}
}

func (m *relayMedia) write(video bool, port int, b []byte) {
	var head [relayMediaHead]byte
	if video {
		head[0] = 1
	}
	binary.BigEndian.PutUint16(head[1:], uint16(port))
	_ = m.conn.writeFrame(relayFrameMedia, head[:], b)
}

func (m *relayMedia) close() {
	m.once.Do(func() {
		close(m.done)
		m.conn.sink.CompareAndSwap(m, nil)
	})
}

// RelayPorts are the local sockets the Mac's end uses. Zero values pick the
// Screen Sharing defaults; tests choose free ones.
type RelayPorts struct {
	// Target is the Screen Sharing address to connect to. Empty picks this
	// Mac's own network address on port 5900.
	Target string
	// AudioPort and VideoPort receive the media on 127.0.0.1. macOS sends it
	// to 5900 and 5901 of whatever address the session comes from.
	AudioPort, VideoPort int
}

// ServeRelay is the shared Mac's end: it connects to this Mac's Screen
// Sharing from 127.0.0.1 and carries the session and its media over client
// until either side closes.
func ServeRelay(client net.Conn, ports RelayPorts) error {
	defer client.Close()
	var wmu sync.Mutex
	send := func(kind byte, head, payload []byte) error {
		buf := make([]byte, 5+len(head)+len(payload))
		buf[0] = kind
		binary.BigEndian.PutUint32(buf[1:5], uint32(len(head)+len(payload)))
		copy(buf[5:], head)
		copy(buf[5+len(head):], payload)
		wmu.Lock()
		defer wmu.Unlock()
		_, err := client.Write(buf)
		return err
	}

	target := ports.Target
	if target == "" {
		ip := localShareIP()
		if ip == nil {
			_ = send(relayFrameStatus, nil, []byte{relayStatusNoAddress})
			return errors.New("appleshare relay: no local network address")
		}
		target = net.JoinHostPort(ip.String(), "5900")
	}
	targetHost, _, _ := net.SplitHostPort(target)
	targetIP := net.ParseIP(targetHost)
	d := net.Dialer{Timeout: 5 * time.Second, LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}}
	screen, err := d.Dial("tcp", target)
	if err != nil {
		_ = send(relayFrameStatus, nil, []byte{relayStatusNoAnswer})
		return fmt.Errorf("appleshare relay: %w", err)
	}
	defer screen.Close()

	// Another viewer may hold the media ports; the session still works and
	// High Performance gives up on its own.
	audioPort, videoPort := ports.AudioPort, ports.VideoPort
	if audioPort == 0 {
		audioPort = hpDefaultAudioPort
	}
	if videoPort == 0 {
		videoPort = hpDefaultVideoPort
	}
	loop := net.IPv4(127, 0, 0, 1)
	audio, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: loop, Port: audioPort})
	video, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: loop, Port: videoPort})
	socks := [2]*net.UDPConn{audio, video}
	for _, s := range socks {
		if s != nil {
			defer s.Close()
		}
	}

	if err := send(relayFrameStatus, nil, []byte{relayStatusReady}); err != nil {
		return err
	}

	done := make(chan error, 4)
	go func() {
		buf := make([]byte, relayChunk)
		for {
			n, err := screen.Read(buf)
			if n > 0 {
				if werr := send(relayFrameRFB, nil, buf[:n]); werr != nil {
					done <- werr
					return
				}
			}
			if err != nil {
				done <- err
				return
			}
		}
	}()
	for flow, s := range socks {
		if s == nil {
			continue
		}
		go func(flow byte, s *net.UDPConn) {
			buf := make([]byte, 65536)
			var head [relayMediaHead]byte
			head[0] = flow
			for {
				n, from, err := s.ReadFromUDP(buf)
				if err != nil {
					return // closed with the relay
				}
				binary.BigEndian.PutUint16(head[1:], uint16(from.Port))
				if err := send(relayFrameMedia, head[:], buf[:n]); err != nil {
					done <- err
					return
				}
			}
		}(byte(flow), s)
	}
	go func() {
		r := bufio.NewReaderSize(client, 64<<10)
		var h [5]byte
		buf := make([]byte, relayMaxFrame)
		for {
			if _, err := io.ReadFull(r, h[:]); err != nil {
				done <- err
				return
			}
			n := binary.BigEndian.Uint32(h[1:])
			if n > relayMaxFrame {
				done <- errRelayFrame
				return
			}
			payload := buf[:n]
			if _, err := io.ReadFull(r, payload); err != nil {
				done <- err
				return
			}
			switch h[0] {
			case relayFrameRFB:
				if _, err := screen.Write(payload); err != nil {
					done <- err
					return
				}
			case relayFrameMedia:
				if len(payload) < relayMediaHead {
					continue
				}
				s := socks[0]
				if payload[0] == 1 {
					s = socks[1]
				}
				port := int(binary.BigEndian.Uint16(payload[1:3]))
				if s != nil && targetIP != nil && port > 0 {
					_, _ = s.WriteToUDP(payload[relayMediaHead:], &net.UDPAddr{IP: targetIP, Port: port})
				}
			default:
				done <- errRelayFrame
				return
			}
		}
	}()
	err = <-done
	if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

// localShareIP picks the address the relay reaches Screen Sharing on. It must
// differ from 127.0.0.1, where the media comes back, and a VPN tunnel's
// address does not take a connection from 127.0.0.1.
func localShareIP() net.IP {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil
	}
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok {
				if ip4 := ipn.IP.To4(); ip4 != nil && !ip4.IsLinkLocalUnicast() {
					return ip4
				}
			}
		}
	}
	return nil
}
