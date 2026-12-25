//go:build !ios && !android

package kongd

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

const (
	// indexLogRemovals bounds the rows a log remembers after they left the
	// index. Past it the older half goes, and with it the revisions a client
	// could catch up from.
	indexLogRemovals = 4096
	// indexLogEarlier bounds the server processes before the current one a
	// log remembers.
	indexLogEarlier = 16
)

// indexLog is an agent index as clients see it, with the revision at which
// each part last changed: this server's own index, or its copy of another
// computer's. A client that was away gets everything that changed since the
// revision it knows as one delta with the newest contents, however long it
// was away, however often they changed meanwhile, and also when the server
// restarted.
//
// A stamp is the first revision that surely has the part as it is now: a
// client that knows an older one needs the part. The slices of Index are
// never changed in place, so a copy of it stays valid outside the lock.
type indexLog struct {
	// Instance is the server process Latest comes from. Earlier holds the
	// processes before it, each with the newest revision the log had of it.
	Instance string            `json:"instance_id,omitempty"`
	Earlier  map[string]uint64 `json:"earlier,omitempty"`

	// Index has the newest contents. Its revision is the last one that
	// changed them; Latest also counts those that changed nothing.
	Index  agentproto.IndexSnapshot `json:"agent_index"`
	Latest uint64                   `json:"latest,omitempty"`
	// Since is the oldest revision a client can catch up from.
	Since uint64 `json:"since,omitempty"`

	ProjectsAt uint64      `json:"projects_at,omitempty"`
	ProfilesAt uint64      `json:"profiles_at,omitempty"`
	Sessions   indexStamps `json:"sessions_at,omitzero"`
	Archived   indexStamps `json:"archived_at,omitzero"`

	// has is set once the log holds an index.
	has bool
}

// indexStamps are the stamps of one list of sessions, by session ID: of the
// rows that changed, and of those that left the list.
type indexStamps struct {
	Changed map[string]uint64 `json:"changed,omitempty"`
	Removed map[string]uint64 `json:"removed,omitempty"`
}

// indexNews is what taking over an index means for the clients that follow it.
type indexNews int

const (
	// indexStale: the index was older than the log's and changed nothing.
	indexStale indexNews = iota
	// indexSame: a newer revision with the same contents.
	indexSame
	// indexChanged: the delta says what changed.
	indexChanged
	// indexWhole: the log starts over, so clients need the index whole.
	indexWhole
)

// take makes next the contents, as the server process instance has them. The
// delta leads from what clients had to next, unless they need it whole.
func (l *indexLog) take(next agentproto.IndexSnapshot, instance string) (agentproto.IndexDelta, indexNews) {
	if !l.has || (l.restarted(instance) && next.Revision < l.Latest) {
		*l = indexLog{Instance: instance, Index: next, Latest: next.Revision, Since: next.Revision, has: true}
		return agentproto.IndexDelta{}, indexWhole
	}
	if next.Revision < l.Latest {
		return agentproto.IndexDelta{}, indexStale
	}
	l.follow(instance)
	delta, changed := agentproto.ComputeIndexDelta(l.Index, next)
	delta = l.record(delta)
	if !changed {
		return delta, indexSame
	}
	l.Index = next
	return delta, indexChanged
}

// apply takes a delta the server of the index sent. ok is false when the
// delta does not follow the contents, so they must be fetched.
func (l *indexLog) apply(delta agentproto.IndexDelta, instance string) (news indexNews, ok bool) {
	if !l.has {
		return indexStale, false
	}
	if !l.restarted(instance) && agentproto.IndexDeltaKnown(l.Latest, delta) {
		return indexStale, true
	}
	cur := l.Index
	cur.Revision = l.Latest
	next, ok := agentproto.ApplyIndexDelta(cur, delta)
	if !ok {
		return indexStale, false
	}
	l.follow(instance)
	l.record(delta)
	if !agentproto.IndexDeltaHasChanges(delta) {
		return indexSame, true
	}
	l.Index = next
	return indexChanged, true
}

func (l *indexLog) restarted(instance string) bool {
	return instance != "" && l.Instance != "" && instance != l.Instance
}

// follow notes that the next revisions come from the server process instance.
func (l *indexLog) follow(instance string) {
	if l.restarted(instance) {
		if l.Earlier == nil {
			l.Earlier = make(map[string]uint64)
		}
		l.Earlier[l.Instance] = l.Latest
		if len(l.Earlier) > indexLogEarlier {
			oldest := slices.MinFunc(slices.Collect(maps.Keys(l.Earlier)), func(a, b string) int {
				return cmp.Compare(l.Earlier[a], l.Earlier[b])
			})
			delete(l.Earlier, oldest)
		}
	}
	if instance != "" {
		l.Instance = instance
	}
}

// record stamps what delta changes and returns it with every revision it can
// be applied to.
func (l *indexLog) record(delta agentproto.IndexDelta) agentproto.IndexDelta {
	at := delta.Revision
	if at <= l.Latest {
		// Other contents under the same revision: a client that knows the
		// revision may have either.
		at = l.Latest + 1
	}
	if l.Latest > delta.BaseRevision {
		delta.BaseMaxRevision = l.Latest
	}
	l.Latest = max(l.Latest, delta.Revision)
	if delta.ProjectsReplaced {
		l.ProjectsAt = at
	}
	if delta.ProfilesReplaced {
		l.ProfilesAt = at
	}
	l.Sessions.record(delta.UpsertedSessions, delta.RemovedSessionIDs, at)
	l.Archived.record(delta.UpsertedArchivedSessions, delta.RemovedArchivedSessionIDs, at)
	l.forgetRemovals()
	return delta
}

func (s *indexStamps) record(upserted []agentproto.Session, removed []string, at uint64) {
	if len(upserted) > 0 && s.Changed == nil {
		s.Changed = make(map[string]uint64)
	}
	for i := range upserted {
		s.Changed[upserted[i].ID] = at
		delete(s.Removed, upserted[i].ID)
	}
	if len(removed) > 0 && s.Removed == nil {
		s.Removed = make(map[string]uint64)
	}
	for _, id := range removed {
		s.Removed[id] = at
		delete(s.Changed, id)
	}
}

func (l *indexLog) forgetRemovals() {
	if len(l.Sessions.Removed)+len(l.Archived.Removed) <= indexLogRemovals {
		return
	}
	stamps := slices.AppendSeq(slices.Collect(maps.Values(l.Sessions.Removed)), maps.Values(l.Archived.Removed))
	slices.Sort(stamps)
	cut := stamps[len(stamps)/2]
	older := func(_ string, at uint64) bool { return at <= cut }
	maps.DeleteFunc(l.Sessions.Removed, older)
	maps.DeleteFunc(l.Archived.Removed, older)
	l.Since = max(l.Since, cut)
}

// catchUp returns what a client that knows the index at known still needs. A
// delta without changes only moves the client on to the newest revision. ok
// is false when the client must take the index whole.
func (l *indexLog) catchUp(known kongproto.PeerIndexCursor, omitArchived bool) (delta agentproto.IndexDelta, ok bool) {
	instance := strings.TrimSpace(known.InstanceID)
	newest := l.Latest
	if instance != l.Instance {
		newest = l.Earlier[instance]
	}
	if !l.has || instance == "" || known.Revision == 0 || known.Revision < l.Since || known.Revision > newest {
		return agentproto.IndexDelta{}, false
	}
	// It has the newest contents of everything that changed after the known
	// revision, so it also fits a client that got further meanwhile.
	delta = agentproto.IndexDelta{BaseRevision: known.Revision, BaseMaxRevision: l.Latest, Revision: l.Latest}
	if l.ProjectsAt > known.Revision {
		delta.Projects, delta.ProjectRefs, delta.ProjectsReplaced = l.Index.Projects, l.Index.ProjectRefs, true
	}
	if l.ProfilesAt > known.Revision {
		delta.Profiles, delta.ProfilesReplaced = l.Index.Profiles, true
	}
	delta.UpsertedSessions, delta.RemovedSessionIDs = l.Sessions.after(known.Revision, l.Index.Sessions)
	if !omitArchived {
		delta.UpsertedArchivedSessions, delta.RemovedArchivedSessionIDs = l.Archived.after(known.Revision, l.Index.ArchivedSessions)
	}
	return delta, true
}

func (s *indexStamps) after(known uint64, rows []agentproto.Session) (upserted []agentproto.Session, removed []string) {
	for i := range rows {
		if s.Changed[rows[i].ID] > known {
			upserted = append(upserted, rows[i])
		}
	}
	for id, at := range s.Removed {
		if at > known {
			removed = append(removed, id)
		}
	}
	slices.Sort(removed)
	return upserted, removed
}

// whole is the index for a client that must take all of it.
func (l *indexLog) whole(omitArchived bool) agentproto.IndexSnapshot {
	snap := l.Index
	snap.Revision = l.Latest
	if omitArchived {
		snap.ArchivedSessions = nil
	}
	return snap
}

// cursor is how much of the index the log has.
func (l *indexLog) cursor() kongproto.PeerIndexCursor {
	if !l.has {
		return kongproto.PeerIndexCursor{}
	}
	return kongproto.PeerIndexCursor{InstanceID: l.Instance, Revision: l.Latest}
}

// copied is the log as it is now, for use outside the lock.
func (l *indexLog) copied() indexLog {
	out := *l
	out.Earlier = maps.Clone(l.Earlier)
	out.Sessions = indexStamps{Changed: maps.Clone(l.Sessions.Changed), Removed: maps.Clone(l.Sessions.Removed)}
	out.Archived = indexStamps{Changed: maps.Clone(l.Archived.Changed), Removed: maps.Clone(l.Archived.Removed)}
	return out
}

// upToDate reports whether delta, an answer of catchUp, leaves a client with
// what it has.
func upToDate(delta agentproto.IndexDelta) bool {
	return delta.Revision == delta.BaseRevision && !agentproto.IndexDeltaHasChanges(delta)
}

// restored makes a stored log ready for use, and reports whether it holds an
// index.
func (l *indexLog) restored() bool {
	if l.Index.Revision == 0 && len(l.Index.Projects) == 0 && len(l.Index.Sessions) == 0 {
		return false
	}
	if l.Latest == 0 {
		// Stored before logs kept what changed.
		l.Latest, l.Since = l.Index.Revision, l.Index.Revision
	}
	l.has = true
	return true
}
