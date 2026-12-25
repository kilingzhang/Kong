//go:build !ios && !android

package botbrowser

import (
	"context"
	"fmt"
	"strings"
)

// Glance returns the text of a page, read in a tab of its own with the
// sign-ins all bots share. Nobody sees the tab. A browser that runs only for
// glances ends with the last one, so a page watched all day does not keep a
// browser running.
func (b *Browser) Glance(ctx context.Context, address string) (string, error) {
	address, err := CleanAddress(address)
	if err != nil {
		return "", err
	}
	var page struct {
		Text   string `json:"text"`
		Status int    `json:"status"`
	}
	err = b.glance(ctx, func(t *tab) error {
		if err := t.navigate(ctx, address); err != nil {
			return err
		}
		t.settle(ctx)
		if d := t.asks(); d != nil {
			return dialogWaits(d)
		}
		return t.eval(ctx, `(() => { const n = performance.getEntriesByType('navigation')[0]; return {text: document.body ? document.body.innerText : '', status: n && n.responseStatus || 0} })()`, &page)
	})
	if err != nil {
		return "", err
	}
	if page.Status >= 400 {
		return "", fmt.Errorf("the page answered %d", page.Status)
	}
	return strings.TrimSpace(page.Text), nil
}

// glance does something in a tab of its own, which closes afterwards.
func (b *Browser) glance(ctx context.Context, do func(*tab) error) error {
	b.mu.Lock()
	b.glances++
	b.mu.Unlock()
	defer b.glanced()
	s := &Screen{b: b, glance: true, refs: map[string]nodeRef{}, names: map[nodeRef]string{}}
	defer s.CloseAll()
	t, err := s.newTab(ctx)
	if err != nil {
		return err
	}
	return do(t)
}

// glanced ends the browser after the last glance, unless a bot uses it.
func (b *Browser) glanced() {
	b.starting.Lock()
	defer b.starting.Unlock()
	b.mu.Lock()
	b.glances--
	p := b.run
	done := b.glances == 0 && p != nil && p.glance
	b.mu.Unlock()
	if done {
		b.quitLocked(p)
	}
}
