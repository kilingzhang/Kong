//go:build !ios && !android

package botbrowser

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
)

// Site is a page of a service in which Kong runs a script of its own, with the
// sign-in of the browser.
type Site struct {
	Address string
	// Stay reports a page of this website the script can use as it is. Without
	// it the address is loaded anew each time, so that nothing of what the page
	// showed before is taken for the answer.
	Stay func(address string) bool
}

// LandedError says that a website sent the browser to another one, as Google
// does with somebody who is not signed in.
type LandedError struct{ Address string }

func (e *LandedError) Error() string {
	return "the website went to " + SiteOf(e.Address) + " instead"
}

// fetchStart is how long a file may take until its download begins.
const fetchStart = 25 * time.Second

// RunIn runs a script in a tab of the screen, which it opens or brings to the
// front, and reads what the script returns into out.
func (s *Screen) RunIn(ctx context.Context, site Site, script string, out any) error {
	s.acting.Lock()
	defer s.acting.Unlock()
	if s.userHasIt() {
		return ErrUserHasIt
	}
	s.b.touch()
	s.mu.Lock()
	tabs := slices.Clone(s.tabs)
	s.used = time.Now()
	s.mu.Unlock()
	var t *tab
	// A tab left at Google's sign-in is the one that waited for this.
	for _, want := range []string{SiteOf(site.Address), "https://" + googleSignIn} {
		for _, o := range tabs {
			if t == nil && SiteOf(o.address()) == want {
				t = o
			}
		}
	}
	if t == nil {
		var err error
		if t, err = s.newTab(ctx); err != nil {
			return err
		}
	} else if t != s.current() {
		s.add(t)
		s.view.show(t)
		s.b.changed(s.id)
	}
	return t.runIn(ctx, site, script, out)
}

// GlanceIn is RunIn in a tab nobody sees, like Glance.
func (b *Browser) GlanceIn(ctx context.Context, site Site, script string, out any) error {
	return b.glance(ctx, func(t *tab) error { return t.runIn(ctx, site, script, out) })
}

func (t *tab) address() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.url
}

func (t *tab) runIn(ctx context.Context, site Site, script string, out any) error {
	if site.Stay == nil || !site.Stay(t.address()) {
		if SiteOf(t.address()) == SiteOf(site.Address) {
			if err := t.navigate(ctx, "about:blank"); err != nil {
				return err
			}
		}
		if err := t.navigate(ctx, site.Address); err != nil {
			return err
		}
	}
	t.settle(ctx)
	if d := t.asks(); d != nil {
		return dialogWaits(d)
	}
	if at := t.address(); SiteOf(at) != SiteOf(site.Address) {
		return &LandedError{Address: at}
	}
	threw, err := t.evaluate(ctx, script, out)
	if err == nil && threw != "" {
		err = errors.New("the page could not do it: " + short(threw, 300))
	}
	return err
}

// File is something Fetch downloaded. Without a path it is in the user's own
// Downloads folder.
type File struct{ Name, Path string }

// fetch is the download Fetch waits for: the first one that begins.
type fetch struct {
	id    string // the browser's, once it began
	begun chan struct{}
	ended chan fetched
}

type fetched struct {
	file File
	err  error
}

// Fetch downloads an address with the sign-ins of the page in front, which
// stays open.
func (s *Screen) Fetch(ctx context.Context, address string) (File, error) {
	s.acting.Lock()
	defer s.acting.Unlock()
	if s.userHasIt() {
		return File{}, ErrUserHasIt
	}
	t, err := s.front(ctx)
	if err != nil {
		return File{}, err
	}
	f := &fetch{begun: make(chan struct{}), ended: make(chan fetched, 1)}
	s.setFetch(f)
	defer s.setFetch(nil)
	if err := t.navigate(ctx, address); err != nil {
		return File{}, err
	}
	select {
	case <-f.begun:
	case <-ctx.Done():
		return File{}, ctx.Err()
	case <-time.After(fetchStart):
		return File{}, fmt.Errorf("no download began. The page in front says why: %s", SiteOf(t.address()))
	}
	select {
	case got := <-f.ended:
		return got.file, got.err
	case <-ctx.Done():
		return File{}, errors.New("the download takes long and goes on. You hear of it with your next step in the browser")
	}
}

func (s *Screen) setFetch(f *fetch) {
	s.mu.Lock()
	s.fetch = f
	s.mu.Unlock()
}

// fetchBegan reports a download that somebody waits for.
func (s *Screen) fetchBegan(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fetch == nil || s.fetch.id != "" {
		return false
	}
	s.fetch.id = id
	close(s.fetch.begun)
	return true
}

func (s *Screen) fetchEnded(id string, got fetched) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fetch == nil || s.fetch.id != id {
		return false
	}
	s.fetch.ended <- got
	return true
}
