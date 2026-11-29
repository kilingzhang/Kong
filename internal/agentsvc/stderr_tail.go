//go:build !ios && !android

package agentsvc

import "sync"

// stderrTail keeps the most recent bytes a child process wrote to stderr.
// codex app-server reports warnings and fatal provider errors there, and the
// process exits before anything else captures them. The buffer is bounded so a
// chatty child can never grow the server's memory or logs without limit.
// StderrTail aliases stderrTail for driver subpackages capturing child stderr.
type StderrTail = stderrTail

type stderrTail struct {
	mu  sync.Mutex
	buf []byte
	max int
}

// NewStderrTail allocates a bounded circular stderr buffer.
func NewStderrTail(max int) *StderrTail {
	return newStderrTail(max)
}

func newStderrTail(max int) *stderrTail {
	if max <= 0 {
		max = 8192
	}
	return &stderrTail{max: max}
}

func (t *stderrTail) Write(p []byte) (int, error) {
	if t == nil {
		return len(p), nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(p) >= t.max {
		t.buf = append(t.buf[:0], p[len(p)-t.max:]...)
		return len(p), nil
	}
	t.buf = append(t.buf, p...)
	if overflow := len(t.buf) - t.max; overflow > 0 {
		copy(t.buf, t.buf[overflow:])
		t.buf = t.buf[:t.max]
	}
	return len(p), nil
}

// Tail returns a copy of the retained bytes.
func (t *stderrTail) Tail() string {
	if t == nil {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.buf) == 0 {
		return ""
	}
	return string(append([]byte(nil), t.buf...))
}
