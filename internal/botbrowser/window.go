//go:build !ios && !android

package botbrowser

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Google lets nobody sign in while a program drives the browser. So the user
// does that step in an ordinary window of the same browser, which Kong only
// opens and closes: it cannot see or touch what happens there. The profile is
// the same, so the bots are signed in afterwards.

// errWindow is what bots hear while that window is open.
var errWindow = errors.New("the user is signing in to Google in a window of this browser, which nobody else can use meanwhile. Do something else, or end your turn. They tell you when they are done")

// window is the browser as an ordinary program, for one screen.
type window struct {
	screen *Screen
	cmd    *exec.Cmd
	done   chan struct{} // closed when the browser ended
}

// ownWindow returns the address to open in a window, for a page that works
// only in a browser nobody drives. A sign-in begins anew, since the one in
// front may have been refused already.
func ownWindow(address string) (string, bool) {
	u, err := url.Parse(address)
	if err != nil || u.Hostname() != googleSignIn {
		return "", false
	}
	if next := u.Query().Get("continue"); next != "" && strings.Contains(u.Path, "/signin/") {
		return GoogleSignIn(next), true
	}
	return address, true
}

const googleSignIn = "accounts.google.com"

// GoogleSignIn is the page that signs in to Google and goes on to an address.
func GoogleSignIn(next string) string {
	return "https://" + googleSignIn + "/ServiceLogin?" + url.Values{"continue": {next}}.Encode()
}

// openWindow shows the page of a screen in a window, instead of in the
// browser Kong drives. It reports false where there is no need: the user's own
// Keel is a window already.
func (b *Browser) openWindow(s *Screen) (bool, error) {
	_, address := s.Page()
	address, own := ownWindow(address)
	with, shared, ok := b.choose()
	if !ok || shared || !own {
		return false, nil
	}
	b.starting.Lock()
	defer b.starting.Unlock()
	b.mu.Lock()
	p, open, closed := b.run, b.window, b.closed
	b.mu.Unlock()
	switch {
	case closed:
		return false, errGone
	case open != nil && open.screen == s:
		return true, nil
	case open != nil:
		return false, errWindow
	}
	if p != nil {
		b.quitLocked(p) // two programs cannot share a profile
	}
	args := append(b.profileArgs(filepath.Join(b.opts.ProfileDir, with.dir)), b.opts.Args...)
	w := &window{screen: s, cmd: exec.Command(with.exe, append(args, "--new-window", address)...), done: make(chan struct{})}
	ownGroup(w.cmd)
	if err := w.cmd.Start(); err != nil {
		return false, fmt.Errorf("the browser could not start: %w", err)
	}
	b.mu.Lock()
	b.window = w
	b.mu.Unlock()
	s.mu.Lock()
	s.last = address
	s.mu.Unlock()
	s.take(true, true)
	go func() {
		_ = w.cmd.Wait()
		b.mu.Lock()
		byUser := b.window == w
		if byUser {
			b.window = nil
		}
		b.mu.Unlock()
		close(w.done)
		if byUser && s.take(false, false) && b.opts.Returned != nil {
			b.opts.Returned(s.id)
		}
	}()
	return true, nil
}

// closeWindow ends the window, of s or of any screen, and waits until the
// browser has saved what the user did there.
func (b *Browser) closeWindow(s *Screen) {
	b.mu.Lock()
	w := b.window
	if w == nil || s != nil && w.screen != s {
		b.mu.Unlock()
		return
	}
	b.mu.Unlock()
	// Whoever needs the browser waits here until the profile is free.
	b.starting.Lock()
	defer b.starting.Unlock()
	b.mu.Lock()
	if b.window == w {
		b.window = nil
	}
	b.mu.Unlock()
	askToQuit(w.cmd)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	select {
	case <-w.done:
	case <-ctx.Done():
		killTree(w.cmd)
		<-w.done
	}
}
