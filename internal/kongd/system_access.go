//go:build !ios && !android

package kongd

import (
	"sync"
	"time"

	"kong/internal/wsfsmount"
)

const (
	// systemAccessMaxAge is how long an answer is given without finding out
	// again beside it.
	systemAccessMaxAge = 30 * time.Second
	// After Set Up, the person turns file access on in the system's settings.
	fileAccessSetupEvery = 2 * time.Second
	fileAccessSetupFor   = 10 * time.Minute
)

// systemAccess is what the system lets Kong do on this computer.
type systemAccess struct {
	remoteDesktop bool   // this Kong can share the screen at all
	screen        bool   // it may record the screen
	input         bool   // it may control the computer
	files         bool   // it can open the project files of another computer
	filesStatus   string // a kongproto.AttachedWorkspaceStatus value
}

// systemAccessState keeps what was last found out. Finding out asks the
// system about its permissions and runs several of its programs, and the
// switches are in the system's settings, which tell Kong nothing. So everyone
// gets the answer there is, an answer that has aged is found out again beside
// them, and the other computers hear of every change.
type systemAccessState struct {
	// ask finds out in a test; nil asks the system.
	ask func() systemAccess

	// finding is held while finding out, never together with mu or the
	// server's mutex.
	finding sync.Mutex

	mu            sync.Mutex
	last          systemAccess
	foundAt       time.Time // zero before the first answer
	refreshing    bool
	awaitingFiles bool
}

// systemAccess is the latest answer. Only the first one is waited for, which
// the server does when it starts.
func (s *Server) systemAccess() systemAccess {
	a := &s.meshSync.access
	a.mu.Lock()
	last, first := a.last, a.foundAt.IsZero()
	refresh := !first && !a.refreshing && time.Since(a.foundAt) > systemAccessMaxAge
	if refresh {
		a.refreshing = true
	}
	a.mu.Unlock()
	if first {
		return s.firstSystemAccess()
	}
	if refresh {
		go func() {
			s.findSystemAccess()
			a.mu.Lock()
			a.refreshing = false
			a.mu.Unlock()
		}()
	}
	return last
}

func (s *Server) firstSystemAccess() systemAccess {
	a := &s.meshSync.access
	a.finding.Lock()
	defer a.finding.Unlock()
	a.mu.Lock()
	last, found := a.last, !a.foundAt.IsZero()
	a.mu.Unlock()
	if found {
		return last
	}
	now, _ := s.askSystem()
	return now
}

// findSystemAccess finds out how it is now, and tells the other computers
// when it is no longer what it was. The caller must not hold the server's
// mutex.
func (s *Server) findSystemAccess() systemAccess {
	a := &s.meshSync.access
	a.finding.Lock()
	now, changed := s.askSystem()
	a.finding.Unlock()
	if changed {
		s.mu.Lock()
		s.broadcastNodeCardIfChangedLocked()
		s.mu.Unlock()
	}
	return now
}

// askSystem finds out and keeps the answer. The caller holds finding.
func (s *Server) askSystem() (now systemAccess, changed bool) {
	a := &s.meshSync.access
	if a.ask != nil {
		now = a.ask()
	} else {
		if s.remoteHost != nil {
			st := s.remoteHost.Status(remoteHostSubject{})
			now.remoteDesktop, now.screen, now.input = st.Available, st.ScreenCaptureReady, st.AccessibilityReady
		}
		now.files, now.filesStatus = s.workspaceMounter().CheckAvailable()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	changed = !a.foundAt.IsZero() && now != a.last
	a.last, a.foundAt = now, time.Now()
	return now, changed
}

// workspaceMounter mounts the project folders of other computers here.
func (s *Server) workspaceMounter() wsfsmount.Mounter {
	if m := s.transports.wsfsMounts; m != nil && m.mounter != nil {
		return m.mounter
	}
	return wsfsmount.NewMounter(s.cfg.StateDir)
}

// awaitFileAccess finds out every so often until file access is on, for at
// most atMost. One such watch runs at a time.
func (s *Server) awaitFileAccess(every, atMost time.Duration) {
	a := &s.meshSync.access
	a.mu.Lock()
	running := a.awaitingFiles
	a.awaitingFiles = true
	a.mu.Unlock()
	if running {
		return
	}
	go func() {
		defer func() {
			a.mu.Lock()
			a.awaitingFiles = false
			a.mu.Unlock()
		}()
		tick := time.NewTicker(every)
		defer tick.Stop()
		end := time.After(atMost)
		for {
			select {
			case <-s.lifecycle.shutdownCh:
				return
			case <-end:
				return
			case <-tick.C:
			}
			if s.findSystemAccess().files {
				return
			}
		}
	}()
}
