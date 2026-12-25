package main

import (
	"bytes"
	"io"
	"sync"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// recordedFrames keeps what the app sends of one terminal.
type recordedFrames struct {
	mu   sync.Mutex
	sent [][]byte
}

func (*recordedFrames) ReadFrame() ([]byte, error) { return nil, io.EOF }
func (*recordedFrames) Close() error               { return nil }
func (r *recordedFrames) WriteFrame(f []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent = append(r.sent, bytes.Clone(f))
	return nil
}

func (r *recordedFrames) last() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.sent) == 0 {
		return nil
	}
	return r.sent[len(r.sent)-1]
}

// A terminal in a tab behind another, or in a window that is closed, tells its
// server so, which then stops sending it every picture.
func TestTerminalTellsWhetherItIsSeen(t *testing.T) {
	a := newApp()
	defer a.term.Shutdown()
	a.setTestGateway(newFakeGateway(localServerID))
	tt := newTester(t, a)
	tt.SetSize(1100, 780)
	tt.Frame()
	first := a.openNewTerminalInWorkspace("tab", "")
	shown := a.wsCtrl().EnsureLayout().ActiveWindowID
	tt.Frame()
	frames := &recordedFrames{}
	expect := func(when string, inView bool) {
		t.Helper()
		want := kongproto.EncodeInViewMsg(inView)
		for deadline := time.Now().Add(2 * time.Second); !bytes.Equal(frames.last(), want); time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%s the server last heard %v, want %v", when, frames.last(), want)
			}
		}
	}
	a.term.EnsureView(first).Conn = kongrpc.NewClientStreamConn(frames, nil)
	tt.Frame()
	if got := frames.last(); got != nil {
		t.Errorf("a terminal in view sent %v, want nothing", got)
	}
	a.openNewTerminalInWorkspace("tab", "")
	tt.Frame()
	expect("behind another tab", false)
	a.wsCtrl().EnsureLayout().ActiveWindowID = shown
	tt.Frame()
	expect("in front again", true)
	(&workspaceHost{a: a}).SetWindow(nil)
	expect("with its window closed", false)
}
