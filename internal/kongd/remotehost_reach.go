//go:build !ios && !android

package kongd

import (
	"context"
	"time"

	"kong/internal/kongproto"
)

// Windows keeps the windows of programs with administrator rights, its question
// for those rights and the lock screen from an ordinary program. A small helper
// of Kong gets there (internal/remotehost/reach). It is installed when an agent
// first meets such a window, and Windows asks the person at the computer once
// whether it may, unless it is set to never ask.

// remoteHostReachBackend is a computer that may need the helper.
type remoteHostReachBackend interface {
	// Reach tells whether Kong gets everywhere, and whether it just met
	// something that it does not get at.
	Reach(ctx context.Context) (ready, needed bool, err error)
	// SetUpReach installs the helper. It returns once the person has answered.
	SetUpReach(ctx context.Context) error
}

const (
	// remoteHostReachWait is how long a step waits for the helper. A step
	// answers within a minute.
	remoteHostReachWait = 25 * time.Second
	// remoteHostReachStarts is how long a helper takes to answer after its
	// installation.
	remoteHostReachStarts = 10 * time.Second
	// remoteHostReachDeclined is how long nobody is asked again after a no.
	remoteHostReachDeclined = 10 * time.Minute
)

// remoteHostReachSetup is the installation of the helper: at most one runs.
type remoteHostReachSetup struct {
	running  chan struct{} // closed when it ended
	declined time.Time
}

// reachesEverywhere reports whether Kong gets at all of this computer's windows
// now, the lock screen included.
func (m *RemoteHostManager) reachesEverywhere() bool {
	m.mu.Lock()
	reach, ok := m.env.Backend.(remoteHostReachBackend)
	m.mu.Unlock()
	if !ok {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ready, _, err := reach.Reach(ctx)
	return err == nil && ready
}

// agentReaches sees to it that Kong gets at what the screen shows. came is true
// when the helper was missing and is there now.
func (m *RemoteHostManager) agentReaches(ctx context.Context) (came bool, err error) {
	m.mu.Lock()
	reach, ok := m.env.Backend.(remoteHostReachBackend)
	m.mu.Unlock()
	if !ok {
		return false, nil
	}
	ready, needed, err := reach.Reach(ctx)
	if err != nil || ready || !needed {
		return false, nil // the step itself tells what does not work
	}
	m.mu.Lock()
	setup := &m.agent.reach
	if !setup.declined.IsZero() && m.now().Sub(setup.declined) < remoteHostReachDeclined {
		m.mu.Unlock()
		return false, kongproto.NewAPIError(kongproto.ErrCodeRefused, 409, "Windows keeps this window from Kong, and Kong's helper for it was not installed: somebody said no at that computer, or it did not work. Ask the user to press this window there.")
	}
	if setup.running == nil {
		setup.running = make(chan struct{})
		go m.setUpReach(reach, setup.running)
	}
	running := setup.running
	m.mu.Unlock()
	select {
	case <-running:
	case <-time.After(remoteHostReachWait):
		if m.env.IsScreenLocked() {
			return false, kongproto.NewAPIError(kongproto.ErrCodeRefused, 409, "That computer is locked, and Kong's helper that opens it is not installed there yet. Ask the user to unlock it there once and to say yes when Windows asks about Kong Helper.exe. Afterwards Kong opens it by itself.")
		}
		return false, kongproto.NewAPIError(kongproto.ErrCodeRefused, 409, "Windows keeps this window from Kong. Kong has a helper that gets there, and Windows is asking at that computer whether it may be installed (Kong Helper.exe). Ask the user to answer what the screen shows there, first this window and then the question about Kong Helper.exe. That is needed once; afterwards Kong presses such windows by itself.")
	case <-ctx.Done():
		return false, ctx.Err()
	}
	if ready, _, err := reach.Reach(ctx); err == nil && ready {
		return true, nil
	}
	return m.agentReaches(ctx)
}

// setUpReach outlives the step that began it: the person may take a while.
func (m *RemoteHostManager) setUpReach(reach remoteHostReachBackend, ended chan struct{}) {
	ctx := context.Background()
	err := reach.SetUpReach(ctx)
	ready := false
	for end := time.Now().Add(remoteHostReachStarts); err == nil && !ready && time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		ready, _, err = reach.Reach(ctx)
	}
	record := kongproto.RemoteHostAuditRecord{Event: "agent.reach_setup", Result: "ok"}
	m.mu.Lock()
	m.agent.reach = remoteHostReachSetup{}
	if !ready {
		m.agent.reach.declined = m.now()
		record.Result = "error"
		record.Detail = "the helper does not answer"
		if err != nil {
			record.Detail = err.Error()
		}
	}
	m.mu.Unlock()
	m.audit.Write(record)
	close(ended)
}
