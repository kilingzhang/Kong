//go:build !ios && !android

package issues

import (
	"encoding/json"
	"fmt"

	"kong/internal/agentproto"
	"kong/internal/kongdb"
)

// Moving an issue to another device (docs/specs/tasks.md 2.2). The old home
// asks the new one for a number, then stores, in one step, that the issue moved
// and a note that tells the new home. From then on it is only a pointer here,
// so there are never two homes. The note arrives also after either device was
// off, and the new home then reads the records and the files from the old one.

// Number is the number an issue has, or would get, on this device. With take
// it is kept for the issue.
func (m *Module) Number(id string, take bool) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if row, ok, err := m.db.GetIssue(id); err != nil || ok {
		return row.Number, err
	}
	if take {
		return m.db.TakeIssueNumber()
	}
	return m.db.NextIssueNumber()
}

// Leave moves an issue to another device, where it gets number.
func (m *Module) Leave(id, change string, by agentproto.IssueAuthor, to string, number int64) (agentproto.Issue, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, err := m.load(id)
	if err != nil {
		return agentproto.Issue{}, err
	}
	if s.Has(change) {
		return m.show(s), nil
	}
	if m.away(s.MovedTo()) {
		return m.show(s), ErrMoved
	}
	body, err := json.Marshal(agentproto.IssueArrival{ID: id})
	if err != nil {
		return agentproto.Issue{}, err
	}
	moved := agentproto.IssueRecord{
		Kind: agentproto.IssueRecordMoved, Moved: &agentproto.IssueMoved{From: m.device(), To: to, Number: number},
	}
	note := kongdb.PeerNoteRow{Device: to, Kind: agentproto.PeerNoteIssueArrives, BodyJSON: string(body), CreatedAtMs: m.now().UnixMilli()}
	return m.commit(s, change, by, []agentproto.IssueRecord{moved}, note)
}

// Arrive stores an issue that moved here, from all of its records. One that is
// here already with those records stays as it is.
func (m *Module) Arrive(id string, records []agentproto.IssueRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, err := Replay(id, records)
	if err != nil {
		return err
	}
	have := m.known[id].LastSeq
	if have >= s.lastSeq {
		return nil
	}
	if s.movedTo != m.device() {
		return fmt.Errorf("task %s has its home on %s: %w", id, s.movedTo, ErrMoved)
	}
	if err := store(m.db, m.device(), s, records[have:]); err != nil {
		return err
	}
	m.keep(s)
	m.changed(s.Summary())
	return nil
}

// Records returns a page of an issue's records after a sequence, and whether
// others follow.
func (m *Module) Records(id string, after int64, limit int) ([]agentproto.IssueRecord, bool, error) {
	records, err := LoadRecords(m.db, id, after)
	if err != nil {
		return nil, false, err
	}
	if len(records) == 0 && after == 0 {
		return nil, false, fmt.Errorf("%w: %s", ErrNoIssue, id)
	}
	size := 0
	for i, rec := range records {
		b, err := json.Marshal(rec)
		if err != nil {
			return nil, false, err
		}
		if size += len(b); size > limit && i > 0 {
			return records[:i], true, nil
		}
	}
	return records, false, nil
}

// List returns a page of the summaries here, by ID, and whether others follow.
func (m *Module) List(after string, limit int) ([]agentproto.IssueSummary, bool, error) {
	all := m.byID()
	size := 0
	var out []agentproto.IssueSummary
	for _, sum := range all {
		if sum.ID <= after {
			continue
		}
		b, err := json.Marshal(sum)
		if err != nil {
			return nil, false, err
		}
		if size += len(b); size > limit && len(out) > 0 {
			return out, true, nil
		}
		out = append(out, sum)
	}
	return out, false, nil
}
