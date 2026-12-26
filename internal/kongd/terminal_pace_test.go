//go:build !ios && !android

package kongd

import (
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/termsvc"
)

// countedFrames counts the pictures a viewer gets.
type countedFrames struct {
	kongproto.FrameReadWriteCloser
	frames atomic.Int64
}

func (c *countedFrames) ReadFrame() ([]byte, error) {
	f, err := c.FrameReadWriteCloser.ReadFrame()
	if err == nil && len(f) > 0 && f[0] == kongproto.OpFrame {
		c.frames.Add(1)
	}
	return f, err
}

// A program that prints without end has a viewer draw as smoothly as an ordinary
// display shows, not for each refresh of a fast one unless somebody works in the
// terminal, and next to nothing while nobody can see it.
func TestPrintingTerminalSendsAsManyPicturesAsNeeded(t *testing.T) {
	svc := termsvc.NewService(nil, nil)
	defer svc.Close()
	info, err := svc.Create(kongproto.CreateParams{
		Cwd:     t.TempDir(),
		Command: []string{"/bin/sh", "-c", "while :; do echo line; sleep 0.002; done"},
		Cols:    80, Rows: 24,
	})
	if err != nil {
		t.Fatal(err)
	}
	serverRWC, clientRWC := newTestInMemoryFramePipe()
	go func() { _ = svc.AttachFrameConn(info.ID, serverRWC) }()
	counted := &countedFrames{FrameReadWriteCloser: clientRWC}
	conn := kongrpc.NewClientStreamConn(counted, nil)
	defer conn.Close()
	go func() {
		buf := make([]byte, 64<<10)
		for {
			if _, err := conn.Read(buf); err != nil {
				return
			}
		}
	}()
	waitTermCondition(t, 10*time.Second, "the first pictures", func() bool { return counted.frames.Load() > 3 })
	over := func(d time.Duration) int64 {
		before := counted.frames.Load()
		time.Sleep(d)
		return counted.frames.Load() - before
	}

	// A busy computer can only send fewer, so the best second counts.
	watched := int64(0)
	for try := 0; try < 4 && watched < 50; try++ {
		watched = max(watched, over(time.Second))
	}
	if watched > 70 || watched < 45 {
		t.Errorf("a printing terminal sent %d pictures in a second, want about 60", watched)
	}

	if _, err := conn.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if typed := over(500 * time.Millisecond); typed <= watched/2 {
		t.Errorf("%d pictures in half a second after a key, not more than the %d a second without", typed, watched)
	}

	conn.SetInView(false)
	time.Sleep(100 * time.Millisecond)
	if unseen := over(2 * time.Second); unseen > 3 || unseen < 1 {
		t.Errorf("%d pictures in two seconds of a terminal nobody sees, want one a second", unseen)
	}

	conn.SetInView(true)
	waitTermCondition(t, 500*time.Millisecond, "a picture at once when it is seen again", func() bool { return over(100*time.Millisecond) > 0 })
}
