package kongd

import (
	"kong/internal/agentproto"
	"slices"
)

const indexDeltaRingCapacity = 128

// indexDeltaRing keeps a bounded history of recent AgentIndex deltas so
// reconnecting clients and mesh peers that fell behind by <= 128 revisions can
// catch up incrementally inside server.bootstrap instead of downloading a full
// snapshot.
type indexDeltaRing struct {
	entries   []agentproto.IndexDelta
	latestRev uint64
}

func (r *indexDeltaRing) reset(rev uint64) {
	if r == nil {
		return
	}
	r.entries = nil
	r.latestRev = rev
}

func (r *indexDeltaRing) advanceNoOp(rev uint64) {
	if r == nil || rev == 0 {
		return
	}
	if rev > r.latestRev {
		r.latestRev = rev
	}
}

func (r *indexDeltaRing) record(delta agentproto.IndexDelta) {
	if r == nil || delta.Revision == 0 {
		return
	}
	if len(r.entries) > 0 && delta.Revision <= r.entries[len(r.entries)-1].Revision {
		return
	}
	r.entries = append(r.entries, delta)
	if len(r.entries) > indexDeltaRingCapacity {
		drop := len(r.entries) - indexDeltaRingCapacity
		copy(r.entries, r.entries[drop:])
		r.entries = r.entries[:indexDeltaRingCapacity]
	}
	if delta.Revision > r.latestRev {
		r.latestRev = delta.Revision
	}
}

// catchUp checks whether a client at knownRev can reach currentRev with zero
// bytes (unchanged == true) or by replaying buffered deltas (ok == true).
// When omitArchived is true, archived session mutations are stripped from the
// returned deltas.
func (r *indexDeltaRing) catchUp(knownRev, currentRev uint64, omitArchived bool) (deltas []agentproto.IndexDelta, unchanged bool, ok bool) {
	if knownRev == 0 || currentRev == 0 {
		return nil, false, false
	}
	if knownRev == currentRev {
		if r != nil && r.latestRev == currentRev {
			return nil, true, true
		}
		return nil, false, false
	}
	if r == nil || knownRev > currentRev || len(r.entries) == 0 {
		return nil, false, false
	}
	// Find the earliest entry whose [BaseRevision, BaseMaxRevision] covers knownRev.
	start := -1
	for i := range r.entries {
		e := r.entries[i]
		maxBase := e.BaseRevision
		if e.BaseMaxRevision > maxBase {
			maxBase = e.BaseMaxRevision
		}
		if knownRev >= e.BaseRevision && knownRev <= maxBase {
			start = i
			break
		}
	}
	if start < 0 {
		// knownRev may already be past the last recorded real delta (only no-op
		// revisions happened since).
		last := r.entries[len(r.entries)-1]
		if knownRev >= last.Revision && r.latestRev >= currentRev {
			return []agentproto.IndexDelta{{
				BaseRevision:    knownRev,
				BaseMaxRevision: knownRev,
				Revision:        currentRev,
			}}, false, true
		}
		return nil, false, false
	}
	// Ensure the buffered tail covers currentRev (either exact revision or via
	// trailing no-op revision advances recorded in latestRev).
	last := r.entries[len(r.entries)-1]
	if last.Revision < currentRev && r.latestRev < currentRev {
		return nil, false, false
	}
	out := make([]agentproto.IndexDelta, 0, len(r.entries)-start+1)
	for _, e := range r.entries[start:] {
		cp := cloneIndexDeltaForWire(e, omitArchived)
		out = append(out, cp)
	}
	if len(out) > 0 && out[len(out)-1].Revision < currentRev {
		// Advance the final delta's Revision over trailing no-op revisions so the
		// client lands on currentRev cleanly.
		out[len(out)-1].Revision = currentRev
	}
	return out, false, true
}

func cloneIndexDeltaForWire(in agentproto.IndexDelta, omitArchived bool) agentproto.IndexDelta {
	out := in
	if len(in.Projects) > 0 {
		out.Projects = slices.Clone(in.Projects)
	}
	if len(in.ProjectRefs) > 0 {
		out.ProjectRefs = slices.Clone(in.ProjectRefs)
	}
	if len(in.Profiles) > 0 {
		out.Profiles = slices.Clone(in.Profiles)
	}
	if len(in.UpsertedSessions) > 0 {
		out.UpsertedSessions = slices.Clone(in.UpsertedSessions)
	}
	if len(in.RemovedSessionIDs) > 0 {
		out.RemovedSessionIDs = slices.Clone(in.RemovedSessionIDs)
	}
	if omitArchived {
		out.UpsertedArchivedSessions = nil
		out.RemovedArchivedSessionIDs = nil
	} else {
		if len(in.UpsertedArchivedSessions) > 0 {
			out.UpsertedArchivedSessions = slices.Clone(in.UpsertedArchivedSessions)
		}
		if len(in.RemovedArchivedSessionIDs) > 0 {
			out.RemovedArchivedSessionIDs = slices.Clone(in.RemovedArchivedSessionIDs)
		}
	}
	return out
}
