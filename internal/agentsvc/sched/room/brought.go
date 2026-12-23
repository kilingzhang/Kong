//go:build !ios && !android

package room

import (
	"errors"
	"slices"

	"kong/internal/agentproto"
)

// broughtIn is the room's work last brought into the person's checkout.
type broughtIn struct {
	seq    int64
	commit string
	files  []string
	first  string // The merge that first brought work in.
}

// applyBrought keeps what the person brought in, so the room does not offer
// it again, even after a restart (docs/specs/hive.md 4.5).
func (s *State) applyBrought(seq int64, author string, b agentproto.RoomBrought) error {
	if author != agentproto.RoomAuthorPerson {
		return errors.New("only the person brings the room's work in")
	}
	if s.open.Files != agentproto.RoomFilesOwn {
		return errors.New("a room without its own copies has nothing to bring in")
	}
	first := s.brought.first
	if first == "" {
		first = b.Commit
	}
	s.brought = broughtIn{seq: seq, commit: b.Commit, files: slices.Clone(b.Files), first: first}
	return nil
}

// recordBrought stores that the person brought the room's work in, live or ended.
func (m *Module) recordBrought(roomID string, res Merge) {
	rec := agentproto.RoomRecord{Author: agentproto.RoomAuthorPerson, Kind: agentproto.RoomRecordBrought, Brought: &agentproto.RoomBrought{Commit: res.Commit, Files: res.Files}}
	m.mu.Lock()
	defer m.mu.Unlock()
	if lr := m.rooms[roomID]; lr != nil {
		_ = m.commitLocked(lr, rec)
		return
	}
	if m.db == nil {
		return
	}
	st, err := Load(m.db, roomID)
	if err != nil || st.phase != phaseEnded {
		return
	}
	rec.AtMs = m.now().UnixMilli()
	next, _, err := Commit(m.db, st, []agentproto.RoomRecord{rec})
	if err != nil {
		return
	}
	m.ended[roomID] = next.View()
	if m.onChanged != nil {
		m.onChanged(roomID)
	}
}
