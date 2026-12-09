package appleshare

import (
	"sync"
	"time"
)

// macOS sometimes ignores the first request for a virtual display and sends
// an all-black picture for the whole session; asking again brings the
// picture. A full update request does not.
var blackDisplayWait = 2500 * time.Millisecond

const (
	blackDisplayChecks = 8 // looks, blackDisplayWait apart
	blackDisplayTries  = 3 // asks
)

type displayRequest struct {
	name                      string
	widthPoints, heightPoints int
	scale                     int
}

type lastDisplay struct {
	mu  sync.Mutex
	req displayRequest
}

func (r displayRequest) args() (string, int, int, int) {
	return r.name, r.widthPoints, r.heightPoints, r.scale
}

func (d *lastDisplay) get() displayRequest {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.req
}

func (s *Session) rememberDisplay(name string, widthPoints, heightPoints, scale int) {
	s.display.mu.Lock()
	s.display.req = displayRequest{name, widthPoints, heightPoints, scale}
	s.display.mu.Unlock()
}

// reviveBlackDisplay asks for the virtual display again while the Mac keeps
// sending a black picture. A picture still on its way is left to arrive, and
// High Performance sessions draw from video, so it leaves them be.
func (s *Session) reviveBlackDisplay() {
	var seen uint64
	asks := 0
	for check := 0; check < blackDisplayChecks && asks < blackDisplayTries; check++ {
		select {
		case <-s.done:
			return
		case <-time.After(blackDisplayWait):
		}
		if s.hp != nil && (s.hp.isActive() || s.hp.isNegotiating()) {
			continue
		}
		if s.frameLit() {
			return
		}
		n := s.pictures.Load()
		if n == seen {
			continue // nothing new from the Mac since the last look
		}
		seen = n
		asks++
		s.opts.log("screen sharing picture still black, asking for the virtual display again")
		if err := s.sendDisplayConfiguration(s.display.get().args()); err != nil {
			return
		}
	}
}

// frameLit reports whether any sampled pixel of the picture is not black.
func (s *Session) frameLit() bool {
	s.fbMu.RLock()
	defer s.fbMu.RUnlock()
	if s.fb == nil {
		return false
	}
	pix := s.fb.Pix
	for i := 0; i+2 < len(pix); i += 4 * 61 {
		if pix[i]|pix[i+1]|pix[i+2] != 0 {
			return true
		}
	}
	return false
}
