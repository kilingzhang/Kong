//go:build !ios && !android

package kongd

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"kong/internal/kongproto"
)

const (
	// gateSweepEvery admissions, gates of callers that went quiet are
	// dropped.
	gateSweepEvery = 1024
	// idempotencyMaxBytes bounds the replies kept for idempotency keys; the
	// oldest go first.
	idempotencyMaxBytes = 32 << 20
	// rejectLogEvery bounds how often refusals of one caller and method are
	// logged.
	rejectLogEvery = time.Minute
)

// rpcAdmission is the receiving side of admission: the lane limits the
// caller applies, per caller and target node, with a margin for the time
// between the caller admitting a request and it arriving, as a second
// defence; and the replies of requests that carried an idempotency key.
type rpcAdmission struct {
	mu        sync.Mutex
	gates     map[string]*kongproto.LaneGate
	admitted  int
	rejectLog map[string]time.Time

	keys idempotencyKeys
}

// rpcCallerKey names the caller a request's limits count against: the
// device whose link it came on, or the local client that sent it.
func rpcCallerKey(p kongproto.Principal, r *http.Request) string {
	if p.Transport == "link" && strings.HasPrefix(p.RemoteAddr, "p2p://") {
		return p.RemoteAddr
	}
	if id := strings.TrimSpace(r.Header.Get(kongproto.HeaderClient)); id != "" {
		return p.Transport + "\x00" + id
	}
	return p.Transport + "\x00" + p.RemoteAddr
}

// admit takes a slot in lane for caller's requests to node.
func (a *rpcAdmission) admit(caller, node string, spec kongproto.MethodSpec, now time.Time) (release func(), err *kongproto.APIError, logReject bool) {
	key := caller + "\x00" + node
	a.mu.Lock()
	if a.gates == nil {
		a.gates = make(map[string]*kongproto.LaneGate)
		a.rejectLog = make(map[string]time.Time)
	}
	if a.admitted++; a.admitted >= gateSweepEvery {
		a.admitted = 0
		for k, g := range a.gates {
			if g.Idle(now) {
				delete(a.gates, k)
			}
		}
		for k, at := range a.rejectLog {
			if now.Sub(at) >= rejectLogEvery {
				delete(a.rejectLog, k)
			}
		}
	}
	g := a.gates[key]
	if g == nil {
		g = &kongproto.LaneGate{Scale: kongproto.ReceiverLimitScale}
		a.gates[key] = g
	}
	a.mu.Unlock()
	release, wait, ok := g.Admit(spec.Lane, now)
	if ok {
		return release, nil, false
	}
	logKey := key + "\x00" + spec.Name
	a.mu.Lock()
	if now.Sub(a.rejectLog[logKey]) >= rejectLogEvery {
		a.rejectLog[logKey] = now
		logReject = true
	}
	a.mu.Unlock()
	return nil, kongproto.ErrOverloaded(spec.Lane.String()+" lane is full", wait), logReject
}

// idempotencyKeys remembers the reply of each request that carried an
// idempotency key, for kongproto.IdempotencyKeyTTL, so a retry gets the
// first result instead of applying the request again.
type idempotencyKeys struct {
	mu      sync.Mutex
	entries map[string]*idempotentReply
	order   []string
	bytes   int
}

type idempotentReply struct {
	done   chan struct{}
	at     time.Time
	status int
	body   []byte
}

// begin returns the reply kept under key and whether this request is the
// first with it: the first runs and finishes the reply, a later one waits
// for it.
func (k *idempotencyKeys) begin(key string, now time.Time) (*idempotentReply, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.entries == nil {
		k.entries = make(map[string]*idempotentReply)
	}
	k.expireLocked(now)
	if e := k.entries[key]; e != nil {
		return e, false
	}
	e := &idempotentReply{done: make(chan struct{}), at: now}
	k.entries[key] = e
	k.order = append(k.order, key)
	return e, true
}

// finish keeps the reply of the first request under key.
func (k *idempotencyKeys) finish(e *idempotentReply, status int, body []byte) {
	k.mu.Lock()
	e.status, e.body = status, body
	k.bytes += len(body)
	close(e.done)
	for n := len(k.order); n > 0 && k.bytes > idempotencyMaxBytes; n-- {
		k.dropOldestLocked()
	}
	k.mu.Unlock()
}

// forget drops a key whose first request never produced a reply to keep.
func (k *idempotencyKeys) forget(key string, e *idempotentReply) {
	k.mu.Lock()
	if k.entries[key] == e {
		delete(k.entries, key)
	}
	close(e.done)
	k.mu.Unlock()
}

func (k *idempotencyKeys) expireLocked(now time.Time) {
	for n := len(k.order); n > 0; n-- {
		e := k.entries[k.order[0]]
		if e != nil && now.Sub(e.at) < kongproto.IdempotencyKeyTTL {
			return
		}
		k.dropOldestLocked()
	}
}

func (k *idempotencyKeys) dropOldestLocked() {
	key := k.order[0]
	k.order = k.order[1:]
	if e := k.entries[key]; e != nil {
		select {
		case <-e.done:
			k.bytes -= len(e.body)
			delete(k.entries, key)
		default:
			// Still running: it stays until it finishes.
			k.order = append(k.order, key)
		}
	}
}

// replyOnce answers a request that carried an idempotency key. The first
// request with key runs reply and its reply is kept; a retry with the same
// key waits for that first one and gets the same reply. A first request
// that ended by its own cancel or deadline keeps nothing (keep is false), so
// a retry waiting for it runs the request itself.
func (a *rpcAdmission) replyOnce(ctx context.Context, w http.ResponseWriter, key string, reply func() (status int, body []byte, keep bool)) {
	for {
		e, first := a.keys.begin(key, time.Now())
		if first {
			status, body, keep := reply()
			if keep {
				a.keys.finish(e, status, body)
			} else {
				a.keys.forget(key, e)
			}
			writeReply(w, status, body)
			return
		}
		select {
		case <-e.done:
		case <-ctx.Done():
			writeAPIError(w, sessionErrorFor(ctx, kongproto.ErrDeadlineExceeded("waiting for the first request with this idempotency key")))
			return
		}
		a.keys.mu.Lock()
		status, body := e.status, e.body
		a.keys.mu.Unlock()
		if status != 0 {
			writeReply(w, status, body)
			return
		}
	}
}

func writeReply(w http.ResponseWriter, status int, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}
