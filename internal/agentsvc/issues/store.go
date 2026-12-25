//go:build !ios && !android

package issues

import (
	"encoding/json"
	"fmt"

	"kong/internal/agentproto"
	"kong/internal/kongdb"
)

// Commit numbers a batch of records after s's last one, checks them against
// the rules, and stores them with the issue's summary and links, and with notes
// for other devices, in one transaction. It returns the issue after the batch
// and the numbered records. When anything fails, nothing is stored and s is
// unchanged. device is the one the issue is stored on.
func Commit(db *kongdb.DB, device string, s *State, batch []agentproto.IssueRecord, notes ...kongdb.PeerNoteRow) (*State, []agentproto.IssueRecord, error) {
	if len(batch) == 0 {
		return s, nil, refuse("the change is empty")
	}
	next := s.Clone()
	numbered := make([]agentproto.IssueRecord, len(batch))
	for i, rec := range batch {
		rec.Seq = next.lastSeq + 1
		if err := next.guard(rec); err != nil {
			return s, nil, err
		}
		if err := next.Apply(rec); err != nil {
			return s, nil, err
		}
		numbered[i] = rec
	}
	if err := store(db, device, next, numbered, notes...); err != nil {
		return s, nil, err
	}
	return next, numbered, nil
}

// store keeps records that lead to s.
func store(db *kongdb.DB, device string, s *State, records []agentproto.IssueRecord, notes ...kongdb.PeerNoteRow) error {
	rows := make([]kongdb.IssueRecordRow, len(records))
	for i, rec := range records {
		var err error
		if rows[i], err = EncodeRecord(rec); err != nil {
			return err
		}
	}
	issue, links, err := s.rows(device)
	if err != nil {
		return err
	}
	if err := db.AppendIssueRecords(issue, rows, links, notes...); err != nil {
		return fmt.Errorf("task %s: store: %w", s.id, err)
	}
	return nil
}

// Load works a stored issue out from its records.
func Load(db *kongdb.DB, id string) (*State, error) {
	records, err := LoadRecords(db, id, 0)
	if err != nil {
		return nil, err
	}
	if len(records) == 0 {
		return nil, fmt.Errorf("%w: %s", ErrNoIssue, id)
	}
	return Replay(id, records)
}

// LoadRecords returns an issue's stored records after a sequence.
func LoadRecords(db *kongdb.DB, id string, after int64) ([]agentproto.IssueRecord, error) {
	rows, err := db.LoadIssueRecords(id, after)
	if err != nil {
		return nil, err
	}
	records := make([]agentproto.IssueRecord, len(rows))
	for i, row := range rows {
		if records[i], err = DecodeRecord(row); err != nil {
			return nil, fmt.Errorf("task %s: %w", id, err)
		}
	}
	return records, nil
}

// rows are what the store keeps of the issue next to its records.
func (s *State) rows(device string) (kongdb.IssueRow, []kongdb.IssueLinkRow, error) {
	sum := s.Summary()
	body, err := json.Marshal(sum)
	if err != nil {
		return kongdb.IssueRow{}, nil, err
	}
	row := kongdb.IssueRow{
		ID: s.id, Number: s.numberOn(device), Title: s.title, State: sum.State, MovedTo: s.movedTo, SummaryJSON: string(body),
		LastSeq: s.lastSeq, CreatedAtMs: s.createdMs, UpdatedAtMs: s.updateMs, ClosedAtMs: s.closedMs, DeletedAtMs: s.deletedMs,
	}
	if s.project != nil {
		row.ProjectDevice, row.ProjectID = s.project.Device, s.project.ID
	}
	links := make([]kongdb.IssueLinkRow, len(s.links))
	for i, l := range s.links {
		links[i] = kongdb.IssueLinkRow{IssueID: s.id, LinkID: l.LinkID, Kind: l.Kind, Device: l.Device, Resource: l.ID, Relation: l.Relation}
	}
	return row, links, nil
}

// EncodeRecord turns a record into its stored row: the record's one body as
// JSON.
func EncodeRecord(rec agentproto.IssueRecord) (kongdb.IssueRecordRow, error) {
	if err := checkBody(rec); err != nil {
		return kongdb.IssueRecordRow{}, err
	}
	author, err := json.Marshal(rec.By)
	if err != nil {
		return kongdb.IssueRecordRow{}, fmt.Errorf("record %d: %w", rec.Seq, err)
	}
	body, err := json.Marshal(bodies(&rec)[rec.Kind].value)
	if err != nil {
		return kongdb.IssueRecordRow{}, fmt.Errorf("record %d: %w", rec.Seq, err)
	}
	return kongdb.IssueRecordRow{
		Seq: rec.Seq, AtMs: rec.AtMs, Author: string(author), ChangeID: rec.Change, Kind: rec.Kind, BodyJSON: string(body),
	}, nil
}

// DecodeRecord turns a stored row back into its record.
func DecodeRecord(row kongdb.IssueRecordRow) (agentproto.IssueRecord, error) {
	rec := agentproto.IssueRecord{Seq: row.Seq, AtMs: row.AtMs, Change: row.ChangeID, Kind: row.Kind}
	if err := json.Unmarshal([]byte(row.Author), &rec.By); err != nil {
		return rec, fmt.Errorf("record %d: author: %w", row.Seq, err)
	}
	b, known := bodies(&rec)[row.Kind]
	if !known {
		return rec, fmt.Errorf("record %d: unknown kind %q", row.Seq, row.Kind)
	}
	if err := json.Unmarshal([]byte(row.BodyJSON), b.make()); err != nil {
		return rec, fmt.Errorf("record %d: %w", row.Seq, err)
	}
	return rec, nil
}

// body is one of the bodies a record can have.
type body struct {
	set   bool
	value any
	// make puts an empty body in the record and returns it.
	make func() any
}

func bodyOf[T any](field **T) body {
	return body{set: *field != nil, value: *field, make: func() any {
		*field = new(T)
		return *field
	}}
}

// bodies lists the bodies of a record by the kind they belong to.
func bodies(rec *agentproto.IssueRecord) map[string]body {
	return map[string]body{
		agentproto.IssueRecordOpen:     bodyOf(&rec.Open),
		agentproto.IssueRecordEdit:     bodyOf(&rec.Edit),
		agentproto.IssueRecordComment:  bodyOf(&rec.Comment),
		agentproto.IssueRecordBox:      bodyOf(&rec.Box),
		agentproto.IssueRecordLink:     bodyOf(&rec.Link),
		agentproto.IssueRecordUnlink:   bodyOf(&rec.Unlink),
		agentproto.IssueRecordSeen:     bodyOf(&rec.Seen),
		agentproto.IssueRecordCheck:    bodyOf(&rec.Check),
		agentproto.IssueRecordProposal: bodyOf(&rec.Proposal),
		agentproto.IssueRecordClose:    bodyOf(&rec.Close),
		agentproto.IssueRecordReopen:   bodyOf(&rec.Reopen),
		agentproto.IssueRecordDelete:   bodyOf(&rec.Delete),
		agentproto.IssueRecordRestore:  bodyOf(&rec.Restore),
		agentproto.IssueRecordMoved:    bodyOf(&rec.Moved),
	}
}

// checkBody accepts a record whose one body matches its kind.
func checkBody(rec agentproto.IssueRecord) error {
	all := bodies(&rec)
	own, known := all[rec.Kind]
	if !known {
		return refuse("unknown kind of record %q", rec.Kind)
	}
	n := 0
	for _, b := range all {
		if b.set {
			n++
		}
	}
	if !own.set || n != 1 {
		return refuse("a %s record carries its own body and no other", rec.Kind)
	}
	return nil
}
