package meshconn

import (
	"context"
	"net"
	"sync"

	"kong/internal/kongproto"
)

// localLink connects an app or CLI to its own server: every stream is one
// Unix socket connection, which the server authenticates by peer credentials.
// Datagrams travel on one more connection, the datagram channel, once a
// client opens it (OpenLocalDatagrams).
type localLink struct {
	path string
	once sync.Once
	done chan struct{}
	hub  *DatagramHub

	dgMu sync.Mutex
	dg   *localDatagrams
}

// LocalLink returns the link to the server listening on the Unix socket at
// path.
func LocalLink(path string) Link {
	l := &localLink{path: path, done: make(chan struct{})}
	l.hub = NewDatagramHub(l)
	return l
}

func (l *localLink) OpenStream(ctx context.Context, _ kongproto.Lane) (Stream, error) {
	select {
	case <-l.done:
		return nil, ErrLinkDown
	default:
	}
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", l.path)
	if err != nil {
		return nil, err
	}
	return unixStream{c.(*net.UnixConn)}, nil
}

func (l *localLink) AcceptStream(context.Context) (Stream, error) { return nil, ErrNoAccept }

func (l *localLink) State() LinkState {
	select {
	case <-l.done:
		return LinkDown
	default:
		return LinkUp
	}
}

func (l *localLink) Peer() string          { return "local" }
func (l *localLink) Kind() string          { return "local" }
func (l *localLink) Road() uint64          { return 0 }
func (l *localLink) Done() <-chan struct{} { return l.done }

func (l *localLink) Close() error {
	l.once.Do(func() {
		close(l.done)
		l.hub.Close()
		if dg := l.datagrams(); dg != nil {
			_ = dg.conn.Close()
		}
	})
	return nil
}

type unixStream struct{ *net.UnixConn }

// Reset closes the connection; a Unix socket has no separate abort, and the
// other side sees the read fail before any response was finished.
func (s unixStream) Reset() error { return s.UnixConn.Close() }
