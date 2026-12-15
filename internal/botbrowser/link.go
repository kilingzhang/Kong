//go:build !ios && !android

package botbrowser

import (
	"context"
	"encoding/json"
	"sync"
)

// link is how Kong drives a browser: in the DevTools protocol, whose sessions
// are pages and the frames of other websites in them. There are two kinds:
// chrome, which Kong starts for bots alone, and keelLink, the user's own Keel.
type link interface {
	// send asks a session for a method ("" is the browser itself) and returns
	// how to wait for its answer.
	send(session, method string, params any) func(ctx context.Context, out any) error
	closed() <-chan struct{}
	// openTab makes an empty page for a screen. The page reports itself as an
	// event, before or after the answer.
	openTab(ctx context.Context, s *Screen) (target string, err error)
	closeTab(ctx context.Context, target string) error
	// closeScreen ends a screen whose chat is gone, with its tabs.
	closeScreen(ctx context.Context, s *Screen, targets []string)
	tabLimit() int
	// takeBack gets back a screen the user took over in the browser itself.
	takeBack(ctx context.Context, s *Screen) error
	// save keeps what the browser itself would forget when it ends.
	save(ctx context.Context)
	// finish ends what Kong has in the browser, and kill ends the link.
	finish(ctx context.Context)
	kill()
}

// call runs a method in a session. out may be nil.
func (p *process) call(ctx context.Context, session, method string, params, out any) error {
	return p.link.send(session, method, params)(ctx, out)
}

// mailbox hands events on in order, apart from who reads them, so that a
// handler may make calls of its own.
type mailbox struct {
	mu   sync.Mutex
	list []message
	wake chan struct{}
}

func newMailbox() *mailbox { return &mailbox{wake: make(chan struct{}, 1)} }

func (b *mailbox) put(m message) {
	b.mu.Lock()
	b.list = append(b.list, m)
	b.mu.Unlock()
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

func (b *mailbox) deliver(done <-chan struct{}, to func(session, method string, params json.RawMessage)) {
	for {
		b.mu.Lock()
		list := b.list
		b.list = nil
		b.mu.Unlock()
		for _, m := range list {
			to(m.Session, m.Method, m.Params)
		}
		if len(list) > 0 {
			continue
		}
		select {
		case <-b.wake:
		case <-done:
			return
		}
	}
}
