package resourcediag

import (
	"context"
	"slices"
	"time"
)

type recheckRequest struct {
	ctx    context.Context
	event  Exceedance
	result chan recheckResult
}

type recheckResult struct {
	processes []Identity
	below     bool
	err       error
}

func (r *Recorder) recheck(ctx context.Context, event Exceedance) recheckResult {
	if r == nil || r.protection.Limits == nil {
		return recheckResult{err: errSamplerUnavailable}
	}
	request := recheckRequest{ctx: ctx, event: event, result: make(chan recheckResult, 1)}
	select {
	case <-ctx.Done():
		return recheckResult{err: ctx.Err()}
	case <-r.stopped:
		return recheckResult{err: errSamplerUnavailable}
	case r.requests <- request:
	}
	select {
	case <-ctx.Done():
		return recheckResult{err: ctx.Err()}
	case <-r.stopped:
		return recheckResult{err: errSamplerUnavailable}
	case result := <-request.result:
		return result
	}
}

// Recheck requires a fresh, complete reading for every enabled metric or
// evidence that the original identities are gone and no owned process remains.
func (r *Recorder) Recheck(ctx context.Context, event Exceedance) (bool, error) {
	result := r.recheck(ctx, event)
	return result.below, result.err
}

// OwnedProcesses samples currently attributed session processes in the same
// worker as protection. The caller must recheck identity before signalling.
func (r *Recorder) OwnedProcesses(ctx context.Context, event Exceedance) ([]Identity, error) {
	result := r.recheck(ctx, event)
	return result.processes, result.err
}

func checkReading(event Exceedance, live map[int]int64, reading sessionReading) recheckResult {
	result := recheckResult{processes: reading.processes}
	if live == nil {
		result.err = errSamplerUnavailable
		return result
	}
	for _, original := range event.Processes {
		start, present := live[original.PID]
		if present && (start == 0 || start == original.Started) && !slices.Contains(reading.processes, original) {
			return result
		}
	}
	result.below = (len(reading.processes) == 0 && !reading.hasProcesses) ||
		(!event.Limits.cpuEnabled() || (reading.cpuComplete && reading.cpu <= event.Limits.CPUPercent)) &&
			(event.Limits.MemoryBytes == 0 || (reading.memoryComplete && reading.memory <= event.Limits.MemoryBytes))
	return result
}

type sampledOwner struct {
	sessionID string
	root      Identity
}

type ownershipSnapshot struct {
	at     time.Time
	owners map[Identity]sampledOwner
}

func newOwnershipSnapshot(at time.Time, processes []Process) ownershipSnapshot {
	result := ownershipSnapshot{at: at, owners: make(map[Identity]sampledOwner)}
	for _, process := range processes {
		if process.SessionID != "" && !process.Unverified {
			result.owners[Identity{PID: process.PID, Started: process.Started}] = sampledOwner{
				sessionID: process.SessionID, root: Identity{PID: process.RootPID, Started: process.RootStarted},
			}
		}
	}
	return result
}

// WithOwnedIdentity runs a bounded native operation while the process and
// its freshly sampled session ownership still match. It skips the operation
// when the identity or ownership has changed. The callback must not reenter
// the Recorder.
func (r *Recorder) WithOwnedIdentity(sessionID string, identity Identity, signal func() error) error {
	if r == nil || signal == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	owner, owned := r.ownership.owners[identity]
	if !owned || owner.sessionID != sessionID || r.closed || !saneInterval(time.Now(), r.ownership.at, maxProtectionInterval) {
		return nil
	}
	if root, registered := r.roots[owner.root.PID]; registered &&
		(root.Started != owner.root.Started || root.SessionID != sessionID) {
		return nil
	}
	current, err := ProcessIdentity(identity.PID)
	if err != nil || current != identity {
		return err
	}
	return signal()
}
