package nodebridge

import (
	"errors"
	"net"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"kong/internal/transport/portfwd"
)

const (
	// routeMaxFailures caps the addresses a Route remembers failures of.
	routeMaxFailures = 256
	// repeatWindow is how long after a failure a connection to the same
	// address counts as the web engine's own repeat.
	repeatWindow = 500 * time.Millisecond
)

var errNoAnswer = &portfwd.BrowseError{Reason: portfwd.BrowseNoAnswer, Err: errors.New("the connection closed before the site answered")}

type routeFailure struct {
	err error
	at  time.Time
}

// failureKey names host:port, with one name for every spelling of localhost.
func failureKey(host, port string) string {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		host = "localhost"
	}
	return net.JoinHostPort(host, port)
}

func (r *Route) noteFailure(key string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err == nil {
		delete(r.failures, key)
		return
	}
	if len(r.failures) >= routeMaxFailures {
		clear(r.failures)
	}
	r.failures[key] = routeFailure{err: err, at: time.Now()}
}

// failedJustNow reports whether an address could not be connected to a moment
// ago. The web engine tries eight times in a row before it says that a page
// did not load, and each try waited as long as the first: a site that never
// answers was reported after more than a minute.
func (r *Route) failedJustNow(key string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	last, ok := r.failures[key]
	// A connection that closed without an answer had been made; the next one
	// may well be answered.
	return ok && last.err != errNoAnswer && time.Since(last.at) < repeatWindow
}

// TakeFailure returns and forgets why the last connection for rawURL failed,
// nil when it did not. The web engine only reports that a connection was lost.
func (r *Route) TakeFailure(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return nil
	}
	port := u.Port()
	if port == "" {
		port = "443"
		if u.Scheme == "http" {
			port = "80"
		}
	}
	key := failureKey(u.Hostname(), port)
	r.mu.Lock()
	defer r.mu.Unlock()
	failure := r.failures[key].err
	delete(r.failures, key)
	return failure
}

// answerConn is the far end of a page's connection. It notes whether the site
// ever answered, unless this side closed first.
type answerConn struct {
	net.Conn
	note     func(error)
	answered bool // used by the one reader only
	closed   atomic.Bool
}

func (c *answerConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if c.answered {
		return n, err
	}
	if n > 0 {
		c.answered = true
		c.note(nil)
	} else if err != nil && !c.closed.Load() {
		c.note(errNoAnswer)
	}
	return n, err
}

func (c *answerConn) CloseWrite() error {
	c.closed.Store(true)
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return errors.ErrUnsupported
}

func (c *answerConn) Close() error {
	c.closed.Store(true)
	return c.Conn.Close()
}
