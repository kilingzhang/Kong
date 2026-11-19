// Package testpreview displays MyGo test checkpoints in macOS system Picture
// in Picture. It is test infrastructure, never part of the application runtime.
package testpreview

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"net"
	"os"
	"sync"
	"time"
)

type frame struct {
	Width    int     `json:"width"`
	Height   int     `json:"height"`
	Name     string  `json:"name"`
	Action   string  `json:"action"`
	Sequence uint64  `json:"sequence"`
	X        float32 `json:"x"`
	Y        float32 `json:"y"`
	Pointer  bool    `json:"pointer"`
	Pressed  bool    `json:"pressed"`
}

type receipt struct {
	Event    string `json:"event"`
	Sequence uint64 `json:"sequence"`
	Active   bool   `json:"active"`
	Error    string `json:"error"`
	PID      int    `json:"pid"`
}

type session struct {
	conn     net.Conn
	decoder  *json.Decoder
	cleanup  func()
	sequence uint64
	frames   uint64
	pid      int
}

var shared struct {
	sync.Mutex
	started bool
	session *session
	err     error
}

func current() (*session, error) {
	if !shared.started {
		shared.started = true
		shared.session, shared.err = start()
	}
	return shared.session, shared.err
}

func publish(img *image.RGBA, f frame, hold time.Duration) error {
	shared.Lock()
	defer shared.Unlock()
	s, err := current()
	if err != nil || s == nil {
		return err
	}
	started := time.Now()
	s.sequence++
	f.Sequence = s.sequence
	if err := s.send(img, f); err != nil {
		shared.err = err
		return err
	}
	s.frames++
	if remaining := hold - time.Since(started); remaining > 0 {
		time.Sleep(remaining)
	}
	return nil
}

func (s *session) send(img *image.RGBA, f frame) error {
	f.Width, f.Height = img.Bounds().Dx(), img.Bounds().Dy()
	if f.Width < 1 || f.Height < 1 || f.Width > 8192 || f.Height > 8192 {
		return fmt.Errorf("testpreview: unsupported frame dimensions %dx%d", f.Width, f.Height)
	}
	if err := s.conn.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
		return err
	}
	header, err := json.Marshal(f)
	if err != nil {
		return err
	}
	var size [4]byte
	binary.LittleEndian.PutUint32(size[:], uint32(len(header)))
	parts := net.Buffers{size[:], header}
	for y := 0; y < f.Height; y++ {
		parts = append(parts, img.Pix[y*img.Stride:y*img.Stride+f.Width*4])
	}
	if _, err := parts.WriteTo(s.conn); err != nil {
		return fmt.Errorf("testpreview: transmit frame: %w", err)
	}
	var r receipt
	for {
		if err := s.decoder.Decode(&r); err != nil {
			return fmt.Errorf("testpreview: PiP receipt: %w", err)
		}
		if r.Event == "paused" {
			if err := s.conn.SetReadDeadline(time.Time{}); err != nil {
				return err
			}
			continue
		}
		if r.Event == "resumed" {
			if err := s.conn.SetReadDeadline(time.Now().Add(15 * time.Second)); err != nil {
				return err
			}
			continue
		}
		break
	}
	if r.Error != "" {
		return fmt.Errorf("testpreview: %s", r.Error)
	}
	if r.Event != "frame" || r.Sequence != f.Sequence || !r.Active {
		return fmt.Errorf("testpreview: invalid PiP receipt: %+v", r)
	}
	if s.frames == 0 {
		fmt.Fprintf(os.Stderr, "testpreview: system PiP active, helper PID %d\n", s.pid)
	}
	return nil
}

// Run owns the preview's lifetime around testing.M.Run. The viewer starts
// lazily at the first tester and exits when this run finishes. A preview error
// fails a desktop run instead of silently presenting a substitute window.
func Run(run func() int) (code int) {
	defer Close()
	code = run()
	shared.Lock()
	defer shared.Unlock()
	if shared.err != nil {
		fmt.Fprintln(os.Stderr, shared.err)
		if code == 0 {
			code = 1
		}
	}
	return code
}

// Close releases the viewer and its private socket. It is safe to repeat.
func Close() {
	shared.Lock()
	defer shared.Unlock()
	if s := shared.session; s != nil {
		fmt.Fprintf(os.Stderr, "testpreview: acknowledged %d frames in system PiP\n", s.frames)
		_ = s.conn.SetDeadline(time.Now().Add(3 * time.Second))
		_, _ = s.conn.Write([]byte{0, 0, 0, 0})
		var r receipt
		if err := s.decoder.Decode(&r); err != nil && err != io.EOF {
			fmt.Fprintln(os.Stderr, "testpreview: closing:", err)
		}
		_ = s.conn.Close()
		s.cleanup()
		shared.session = nil
	}
}
