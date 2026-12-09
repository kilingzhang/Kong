//go:build !ios && !android

package meshconn

import (
	"context"
	"net"
	"sync"

	"kong/internal/kongproto"
	"kong/internal/transport/sshtunnel"
)

// sshLink reaches a server over plain SSH: one private OpenSSH ControlMaster
// forwards the remote server's Unix socket, and every stream is one SSH
// channel to it.
type sshLink struct {
	opts sshtunnel.Options

	mu  sync.Mutex
	tun *sshtunnel.Tunnel
	// road is the road of tun (see Link.Road).
	road    uint64
	opening bool
	closed  bool
	changed chan struct{}
	done    chan struct{}
}

// SSHLink returns the link to the server reached by opts.Endpoint
// (ssh://user@host). The SSH session opens with the first stream and again
// whenever it was lost.
func SSHLink(opts sshtunnel.Options) Link {
	return &sshLink{opts: opts, changed: make(chan struct{}), done: make(chan struct{})}
}

func (l *sshLink) notifyLocked() {
	close(l.changed)
	l.changed = make(chan struct{})
}

func (l *sshLink) OpenStream(ctx context.Context, _ kongproto.Lane) (Stream, error) {
	var d net.Dialer
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil, ErrLinkDown
	}
	tun := l.tun
	l.mu.Unlock()
	if tun != nil {
		if c, err := d.DialContext(ctx, "unix", tun.LocalSocketPath()); err == nil {
			return unixStream{c.(*net.UnixConn)}, nil
		}
		l.mu.Lock()
		if l.tun == tun {
			l.tun = nil
			l.notifyLocked()
		}
		l.mu.Unlock()
		_ = tun.Close()
	}

	l.mu.Lock()
	l.opening = true
	l.notifyLocked()
	l.mu.Unlock()
	fresh, err := sshtunnel.Open(ctx, l.opts)
	l.mu.Lock()
	l.opening = false
	if err != nil {
		l.notifyLocked()
		l.mu.Unlock()
		return nil, err
	}
	if l.closed {
		l.mu.Unlock()
		_ = fresh.Close()
		return nil, ErrLinkDown
	}
	if l.tun != nil {
		// Another stream opened the session meanwhile; keep that one.
		_ = fresh.Close()
		fresh = l.tun
	} else {
		l.tun = fresh
		l.road = nextRoad()
	}
	l.notifyLocked()
	l.mu.Unlock()
	c, err := d.DialContext(ctx, "unix", fresh.LocalSocketPath())
	if err != nil {
		return nil, err
	}
	return unixStream{c.(*net.UnixConn)}, nil
}

func (l *sshLink) AcceptStream(context.Context) (Stream, error) { return nil, ErrNoAccept }
func (l *sshLink) SendDatagram([]byte) error                    { return ErrNoDatagrams }
func (l *sshLink) ReadDatagram(context.Context) ([]byte, error) {
	return nil, ErrNoDatagrams
}
func (l *sshLink) MaxDatagramSize() int { return 0 }

func (l *sshLink) State() LinkState {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case l.closed:
		return LinkDown
	case l.tun != nil:
		return LinkUp
	case l.opening:
		return LinkConnecting
	}
	return LinkDown
}

func (l *sshLink) stateChanged() <-chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.changed
}

// SSHLinkMode reports how an SSH link reaches the remote server's socket
// ("forward" or "dial-stdio"), or "" while no SSH session is open.
func SSHLinkMode(l Link) string {
	sl, ok := l.(*sshLink)
	if !ok {
		return ""
	}
	sl.mu.Lock()
	defer sl.mu.Unlock()
	if sl.tun == nil {
		return ""
	}
	return sl.tun.Mode()
}

func (l *sshLink) Peer() string { return l.opts.Endpoint }
func (l *sshLink) Kind() string { return "ssh" }

func (l *sshLink) Road() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.tun == nil {
		return 0
	}
	return l.road
}
func (l *sshLink) Done() <-chan struct{} { return l.done }

func (l *sshLink) Close() error {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}
	l.closed = true
	tun := l.tun
	l.tun = nil
	close(l.done)
	l.notifyLocked()
	l.mu.Unlock()
	if tun != nil {
		return tun.Close()
	}
	return nil
}
