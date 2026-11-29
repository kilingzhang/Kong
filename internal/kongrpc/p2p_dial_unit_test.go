package kongrpc

import (
	"context"
	"errors"
	"kong/internal/irohp2p"
	"kong/internal/transport/meshconn"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeAcceptIrohConn struct {
	accepted atomic.Bool
}

func (f *fakeAcceptIrohConn) Info() (irohp2p.ConnInfo, error) {
	return irohp2p.ConnInfo{RemoteID: "remote-peer", PathKind: "direct"}, nil
}
func (f *fakeAcceptIrohConn) Stats() (irohp2p.ConnStats, error) {
	return irohp2p.ConnStats{PathKind: "direct"}, nil
}
func (f *fakeAcceptIrohConn) OpenStream(context.Context) (irohp2p.BiStream, error) {
	return nil, errors.ErrUnsupported
}
func (f *fakeAcceptIrohConn) AcceptStream(context.Context) (irohp2p.BiStream, error) {
	return nil, irohp2p.ErrEOF
}
func (f *fakeAcceptIrohConn) SendDatagram([]byte) error { return nil }
func (f *fakeAcceptIrohConn) ReadDatagram(context.Context) ([]byte, error) {
	return nil, irohp2p.ErrEOF
}
func (f *fakeAcceptIrohConn) MaxDatagramSize() (int, error) { return 0, nil }
func (f *fakeAcceptIrohConn) Close() error                  { return nil }

type fakeAcceptBiStream struct{}

func (s *fakeAcceptBiStream) Read(int, int64) ([]byte, error)  { return nil, irohp2p.ErrEOF }
func (s *fakeAcceptBiStream) Write([]byte, int64) (int, error) { return 0, irohp2p.ErrEOF }
func (s *fakeAcceptBiStream) WakeRead()                        {}
func (s *fakeAcceptBiStream) WakeWrite()                       {}
func (s *fakeAcceptBiStream) SetPriority(int) error            { return nil }
func (s *fakeAcceptBiStream) Reset(uint32) error               { return nil }
func (s *fakeAcceptBiStream) StopSending(uint32) error         { return nil }
func (s *fakeAcceptBiStream) CloseWrite() error                { return nil }
func (s *fakeAcceptBiStream) Close() error                     { return nil }

type fakeSerializableIrohConn struct {
	fakeAcceptIrohConn
	closed atomic.Bool
}

func (f *fakeSerializableIrohConn) OpenStream(context.Context) (irohp2p.BiStream, error) {
	return &fakeAcceptBiStream{}, nil
}

func (f *fakeSerializableIrohConn) Close() error {
	f.closed.Store(true)
	return nil
}

func TestClientDialP2PEndpointSerializesConcurrentDials(t *testing.T) {
	var dialCalls atomic.Int32
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	fakeConn := &fakeSerializableIrohConn{}

	cli := &Client{
		opts: ClientOptions{
			P2PDial: func(dCtx context.Context) (meshconn.P2PDialResult, error) {
				if dialCalls.Add(1) == 1 {
					close(firstStarted)
					select {
					case <-releaseFirst:
					case <-dCtx.Done():
						return meshconn.P2PDialResult{}, dCtx.Err()
					}
				}
				return meshconn.P2PDialResult{
					IrohConn:     fakeConn,
					IrohLocalID:  "loc-peer",
					IrohRemoteID: "rem-peer",
				}, nil
			},
		},
	}
	defer cli.closeP2P()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conns := make([]net.Conn, 2)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		conns[0], errs[0] = cli.dialP2PEndpoint(ctx)
	}()

	select {
	case <-firstStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("first dial did not enter P2PDial")
	}

	go func() {
		defer wg.Done()
		conns[1], errs[1] = cli.dialP2PEndpoint(ctx)
	}()

	time.Sleep(40 * time.Millisecond)
	close(releaseFirst)
	wg.Wait()

	for i := range conns {
		if errs[i] != nil {
			t.Fatalf("dial %d unexpected error: %v", i, errs[i])
		}
		if conns[i] == nil {
			t.Fatalf("dial %d returned nil conn", i)
		}
		_ = conns[i].Close()
	}
	if got := dialCalls.Load(); got != 1 {
		t.Fatalf("expected P2PDial to run once across concurrent cold dials, got %d", got)
	}
	if fakeConn.closed.Load() {
		t.Fatal("expected shared IrohConn not to be closed by concurrent waiter")
	}
}
