//go:build !ios && !android

package botbrowser

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

// errGone is what a call returns when the browser ended under it.
var errGone = errors.New("the browser was closed")

// pageError is the browser's answer to a call it could not do.
type pageError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *pageError) Error() string { return e.Message }

type message struct {
	ID      int64           `json:"id,omitempty"`
	Session string          `json:"sessionId,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *pageError      `json:"error,omitempty"`
}

// conn speaks the browser's DevTools protocol over a pair of pipes that only
// Kong holds, so no other program can steer the browser.
type conn struct {
	w   io.WriteCloser
	wmu sync.Mutex

	mu      sync.Mutex
	next    int64
	waiting map[int64]chan message
	news    *mailbox
	done    chan struct{}
}

func newConn(r io.Reader, w io.WriteCloser, onEvent func(session, method string, params json.RawMessage)) *conn {
	c := &conn{w: w, waiting: map[int64]chan message{}, news: newMailbox(), done: make(chan struct{})}
	go c.read(r)
	go c.news.deliver(c.done, onEvent)
	return c
}

func (c *conn) closed() <-chan struct{} { return c.done }

func (c *conn) read(r io.Reader) {
	br := bufio.NewReaderSize(r, 1<<16)
	for {
		raw, err := br.ReadBytes(0)
		if err != nil {
			break
		}
		var m message
		if json.Unmarshal(bytes.TrimSuffix(raw, []byte{0}), &m) != nil {
			continue
		}
		if m.ID == 0 {
			c.news.put(m)
			continue
		}
		c.mu.Lock()
		ch := c.waiting[m.ID]
		delete(c.waiting, m.ID)
		c.mu.Unlock()
		if ch != nil {
			ch <- m
		}
	}
	c.mu.Lock()
	for id, ch := range c.waiting {
		delete(c.waiting, id)
		close(ch)
	}
	c.mu.Unlock()
	close(c.done)
}

// send asks for a method and returns how to wait for its answer. Calls reach
// the browser in the order they are sent.
func (c *conn) send(session, method string, params any) func(ctx context.Context, out any) error {
	failed := func(err error) func(context.Context, any) error {
		return func(context.Context, any) error { return err }
	}
	if params == nil {
		params = struct{}{}
	}
	p, err := json.Marshal(params)
	if err != nil {
		return failed(err)
	}
	ch := make(chan message, 1)
	c.mu.Lock()
	select {
	case <-c.done:
		c.mu.Unlock()
		return failed(errGone)
	default:
	}
	c.next++
	id := c.next
	c.waiting[id] = ch
	c.mu.Unlock()
	raw, _ := json.Marshal(message{ID: id, Session: session, Method: method, Params: p})
	c.wmu.Lock()
	_, err = c.w.Write(append(raw, 0))
	c.wmu.Unlock()
	if err != nil {
		c.forget(id)
		return failed(errGone)
	}
	return func(ctx context.Context, out any) error {
		select {
		case m, ok := <-ch:
			switch {
			case !ok:
				return errGone
			case m.Error != nil:
				return fmt.Errorf("%s: %w", method, m.Error)
			case out == nil:
				return nil
			}
			return json.Unmarshal(m.Result, out)
		case <-ctx.Done():
			c.forget(id)
			return ctx.Err()
		}
	}
}

func (c *conn) forget(id int64) {
	c.mu.Lock()
	delete(c.waiting, id)
	c.mu.Unlock()
}
