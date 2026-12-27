//go:build !ios && !android

package flow

import (
	"encoding/json"
	"fmt"

	"kong/internal/agentproto"
	"kong/internal/kongdb"
)

// Commit numbers a batch of records after s's last one, checks them against
// the rules, and stores them with the run's summary in one transaction. It
// returns the run after the batch and the numbered records. When anything
// fails, nothing is stored and s is unchanged.
func Commit(db *kongdb.DB, s *State, batch []agentproto.FlowRecord, notes ...kongdb.PeerNoteRow) (*State, []agentproto.FlowRecord, error) {
	if len(batch) == 0 {
		return s, nil, refuse("the change is empty")
	}
	next := s.Clone()
	numbered := make([]agentproto.FlowRecord, len(batch))
	rows := make([]kongdb.FlowRecordRow, len(batch))
	for i, rec := range batch {
		rec.Seq = next.lastSeq + 1
		if err := next.guard(rec); err != nil {
			return s, nil, err
		}
		if err := next.allows(rec); err != nil {
			return s, nil, err
		}
		if err := next.Apply(rec); err != nil {
			return s, nil, err
		}
		row, err := EncodeRecord(rec)
		if err != nil {
			return s, nil, err
		}
		numbered[i], rows[i] = rec, row
	}
	row, err := next.row()
	if err != nil {
		return s, nil, err
	}
	if err := db.AppendFlowRecords(row, rows, notes...); err != nil {
		return s, nil, fmt.Errorf("workflow run %s: store: %w", s.id, err)
	}
	return next, numbered, nil
}

// guard accepts a record its author may make. What only the user may do, an
// agent does with the words in which they asked for it. A run that a bot began
// itself nobody asked for, so the bot may end it by itself too.
func (s *State) guard(rec agentproto.FlowRecord) error {
	by := rec.By
	switch by.Kind {
	case agentproto.IssueByPerson, agentproto.IssueByKong:
	case agentproto.IssueBySession, agentproto.IssueByBot:
		if by.ID == "" {
			return refuse("an agent says which one it is")
		}
	default:
		return refuse("unknown author %q", by.Kind)
	}
	users := false
	switch rec.Kind {
	case agentproto.FlowRecordAnswer, agentproto.FlowRecordOverrule, agentproto.FlowRecordPause, agentproto.FlowRecordResume:
		users = true
	case agentproto.FlowRecordMove:
		users = rec.Move.Hand
	case agentproto.FlowRecordEnd:
		users = rec.End.How == agentproto.FlowStopped
	case agentproto.FlowRecordEnter:
		users = rec.Enter.Hand
	}
	if !users || by.Kind == agentproto.IssueByPerson {
		return nil
	}
	if by.Kind == agentproto.IssueByKong && (rec.Kind == agentproto.FlowRecordPause || rec.Kind == agentproto.FlowRecordResume || rec.Kind == agentproto.FlowRecordEnd) {
		// Kong pauses a run that lost the node it stood at, and a run
		// that is a node of another follows that one: it pauses, goes on,
		// and stops with it.
		return nil
	}
	if by.IsAgent() && rec.Said != nil && rec.Said.Text != "" && rec.Said.SessionID != "" {
		return nil
	}
	if o := s.start.Owner; rec.Kind == agentproto.FlowRecordEnd && by.Kind == agentproto.IssueByBot && o.Kind == agentproto.FlowOwnerBot && o.Own && o.ID == by.ID {
		return nil
	}
	return refuse("only the user can do this; an agent quotes the words with which they asked for it")
}

// Load works a stored run out from its records.
func Load(db *kongdb.DB, id string) (*State, error) {
	records, err := LoadRecords(db, id, 0)
	if err != nil {
		return nil, err
	}
	if len(records) == 0 {
		return nil, fmt.Errorf("%w: %s", ErrNoFlow, id)
	}
	return Replay(id, records)
}

// LoadRecords returns a run's stored records after a sequence.
func LoadRecords(db *kongdb.DB, id string, after int64) ([]agentproto.FlowRecord, error) {
	rows, err := db.LoadFlowRecords(id, after)
	if err != nil {
		return nil, err
	}
	records := make([]agentproto.FlowRecord, len(rows))
	for i, row := range rows {
		if records[i], err = DecodeRecord(row); err != nil {
			return nil, fmt.Errorf("workflow run %s: %w", id, err)
		}
	}
	return records, nil
}

// row is what the store keeps of the run next to its records.
func (s *State) row() (kongdb.FlowRow, error) {
	sum := s.Summary()
	body, err := json.Marshal(sum)
	if err != nil {
		return kongdb.FlowRow{}, err
	}
	return kongdb.FlowRow{
		ID: s.id, OwnerKind: sum.Owner.Kind, OwnerDevice: sum.Owner.Device, OwnerID: sum.Owner.ID,
		TemplateID: sum.Template, TemplateVersion: sum.Version, State: sum.State, SummaryJSON: string(body),
		LastSeq: s.lastSeq, StartedAtMs: s.startedMs, UpdatedAtMs: s.updatedMs, EndedAtMs: s.endedMs,
	}, nil
}

// stored is the envelope of a record's row: its one body, and the words of
// the user an agent acted on.
type stored struct {
	Body json.RawMessage        `json:"body"`
	Said *agentproto.IssueQuote `json:"said,omitempty"`
}

// EncodeRecord turns a record into its stored row.
func EncodeRecord(rec agentproto.FlowRecord) (kongdb.FlowRecordRow, error) {
	if err := checkBody(rec); err != nil {
		return kongdb.FlowRecordRow{}, err
	}
	author, err := json.Marshal(rec.By)
	if err != nil {
		return kongdb.FlowRecordRow{}, fmt.Errorf("record %d: %w", rec.Seq, err)
	}
	inner, err := json.Marshal(bodies(&rec)[rec.Kind].value)
	if err != nil {
		return kongdb.FlowRecordRow{}, fmt.Errorf("record %d: %w", rec.Seq, err)
	}
	body, err := json.Marshal(stored{Body: inner, Said: rec.Said})
	if err != nil {
		return kongdb.FlowRecordRow{}, fmt.Errorf("record %d: %w", rec.Seq, err)
	}
	return kongdb.FlowRecordRow{Seq: rec.Seq, AtMs: rec.AtMs, Author: string(author), ChangeID: rec.Change, Kind: rec.Kind, BodyJSON: string(body)}, nil
}

// DecodeRecord turns a stored row back into its record.
func DecodeRecord(row kongdb.FlowRecordRow) (agentproto.FlowRecord, error) {
	rec := agentproto.FlowRecord{Seq: row.Seq, AtMs: row.AtMs, Change: row.ChangeID, Kind: row.Kind}
	if err := json.Unmarshal([]byte(row.Author), &rec.By); err != nil {
		return rec, fmt.Errorf("record %d: author: %w", row.Seq, err)
	}
	b, known := bodies(&rec)[row.Kind]
	if !known {
		return rec, fmt.Errorf("record %d: unknown kind %q", row.Seq, row.Kind)
	}
	var env stored
	if err := json.Unmarshal([]byte(row.BodyJSON), &env); err != nil {
		return rec, fmt.Errorf("record %d: %w", row.Seq, err)
	}
	if err := json.Unmarshal(env.Body, b.make()); err != nil {
		return rec, fmt.Errorf("record %d: %w", row.Seq, err)
	}
	rec.Said = env.Said
	return rec, nil
}
