//go:build !ios && !android

package room

import (
	"encoding/json"
	"errors"
	"fmt"

	"kong/internal/agentproto"
	"kong/internal/kongdb"
)

// Commit numbers a batch of records after s's last one, checks them against
// the rules, and stores them with the room's summary in one transaction. It
// returns the room after the batch and the numbered records. When anything
// fails, nothing is stored and s is unchanged.
func Commit(db *kongdb.DB, s *State, batch []agentproto.RoomRecord) (*State, []agentproto.RoomRecord, error) {
	if len(batch) == 0 {
		return s, nil, errors.New("room: empty batch")
	}
	next := s.Clone()
	numbered := make([]agentproto.RoomRecord, len(batch))
	rows := make([]kongdb.RoomRecordRow, len(batch))
	for i, rec := range batch {
		rec.Seq = next.LastSeq() + 1
		if err := next.Apply(rec); err != nil {
			return s, nil, err
		}
		row, err := EncodeRecord(rec)
		if err != nil {
			return s, nil, err
		}
		numbered[i], rows[i] = rec, row
	}
	if err := db.AppendRoomRecords(next.summary(), rows); err != nil {
		return s, nil, fmt.Errorf("room %s: store batch: %w", s.id, err)
	}
	return next, numbered, nil
}

// Load works a stored room out from its records.
func Load(db *kongdb.DB, id string) (*State, error) {
	rows, err := db.LoadRoomRecords(id, 0, 0)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("%w: %s", ErrNoRoom, id)
	}
	records := make([]agentproto.RoomRecord, len(rows))
	for i, row := range rows {
		if records[i], err = DecodeRecord(row); err != nil {
			return nil, fmt.Errorf("room %s: %w", id, err)
		}
	}
	return Replay(id, records)
}

// summary is the room's row in the rooms table.
func (s *State) summary() kongdb.RoomRow {
	return kongdb.RoomRow{
		ID:          s.id,
		ProjectID:   s.open.ProjectID,
		Title:       s.open.Title,
		State:       s.roomState(),
		LastSeq:     s.lastSeq,
		CreatedAtMs: s.openedAtMs,
		UpdatedAtMs: s.changedMs,
	}
}

// EncodeRecord turns a record into its stored row: the record's one body as JSON.
func EncodeRecord(rec agentproto.RoomRecord) (kongdb.RoomRecordRow, error) {
	if err := checkBody(rec); err != nil {
		return kongdb.RoomRecordRow{}, err
	}
	body, err := json.Marshal(recordBody(&rec))
	if err != nil {
		return kongdb.RoomRecordRow{}, fmt.Errorf("record %d: %w", rec.Seq, err)
	}
	return kongdb.RoomRecordRow{Seq: rec.Seq, AtMs: rec.AtMs, Author: rec.Author, Kind: rec.Kind, BodyJSON: string(body)}, nil
}

// DecodeRecord turns a stored row back into its record.
func DecodeRecord(row kongdb.RoomRecordRow) (agentproto.RoomRecord, error) {
	rec := agentproto.RoomRecord{Seq: row.Seq, AtMs: row.AtMs, Author: row.Author, Kind: row.Kind}
	switch row.Kind {
	case agentproto.RoomRecordOpen:
		rec.Open = &agentproto.RoomOpen{}
	case agentproto.RoomRecordMember:
		rec.Member = &agentproto.RoomMember{}
	case agentproto.RoomRecordMemberLeft:
		rec.MemberLeft = &agentproto.RoomMemberLeft{}
	case agentproto.RoomRecordSay:
		rec.Say = &agentproto.RoomSay{}
	case agentproto.RoomRecordTaskAdd:
		rec.TaskAdd = &agentproto.RoomTaskAdd{}
	case agentproto.RoomRecordTask:
		rec.Task = &agentproto.RoomTaskChange{}
	case agentproto.RoomRecordMerged:
		rec.Merged = &agentproto.RoomMerged{}
	case agentproto.RoomRecordConflict:
		rec.Conflict = &agentproto.RoomConflict{}
	case agentproto.RoomRecordCheck:
		rec.Check = &agentproto.RoomCheck{}
	case agentproto.RoomRecordPause:
		rec.Pause = &agentproto.RoomPause{}
	case agentproto.RoomRecordTrouble:
		rec.Trouble = &agentproto.RoomTrouble{}
	case agentproto.RoomRecordReview:
		rec.Review = &agentproto.RoomReview{}
	case agentproto.RoomRecordFinished:
		rec.Finished = &agentproto.RoomFinished{}
	case agentproto.RoomRecordBrought:
		rec.Brought = &agentproto.RoomBrought{}
	default:
		return rec, fmt.Errorf("record %d: unknown kind %q", row.Seq, row.Kind)
	}
	if err := json.Unmarshal([]byte(row.BodyJSON), recordBody(&rec)); err != nil {
		return rec, fmt.Errorf("record %d: %w", row.Seq, err)
	}
	return rec, nil
}

// recordBody returns the pointer to the body the record's kind names.
func recordBody(rec *agentproto.RoomRecord) any {
	switch rec.Kind {
	case agentproto.RoomRecordOpen:
		return rec.Open
	case agentproto.RoomRecordMember:
		return rec.Member
	case agentproto.RoomRecordMemberLeft:
		return rec.MemberLeft
	case agentproto.RoomRecordSay:
		return rec.Say
	case agentproto.RoomRecordTaskAdd:
		return rec.TaskAdd
	case agentproto.RoomRecordTask:
		return rec.Task
	case agentproto.RoomRecordMerged:
		return rec.Merged
	case agentproto.RoomRecordConflict:
		return rec.Conflict
	case agentproto.RoomRecordCheck:
		return rec.Check
	case agentproto.RoomRecordPause:
		return rec.Pause
	case agentproto.RoomRecordTrouble:
		return rec.Trouble
	case agentproto.RoomRecordReview:
		return rec.Review
	case agentproto.RoomRecordFinished:
		return rec.Finished
	case agentproto.RoomRecordBrought:
		return rec.Brought
	}
	return nil
}

// checkBody accepts a record whose one body matches its kind.
func checkBody(rec agentproto.RoomRecord) error {
	set := map[string]bool{
		agentproto.RoomRecordOpen:       rec.Open != nil,
		agentproto.RoomRecordMember:     rec.Member != nil,
		agentproto.RoomRecordMemberLeft: rec.MemberLeft != nil,
		agentproto.RoomRecordSay:        rec.Say != nil,
		agentproto.RoomRecordTaskAdd:    rec.TaskAdd != nil,
		agentproto.RoomRecordTask:       rec.Task != nil,
		agentproto.RoomRecordMerged:     rec.Merged != nil,
		agentproto.RoomRecordConflict:   rec.Conflict != nil,
		agentproto.RoomRecordCheck:      rec.Check != nil,
		agentproto.RoomRecordPause:      rec.Pause != nil,
		agentproto.RoomRecordTrouble:    rec.Trouble != nil,
		agentproto.RoomRecordReview:     rec.Review != nil,
		agentproto.RoomRecordFinished:   rec.Finished != nil,
		agentproto.RoomRecordBrought:    rec.Brought != nil,
	}
	has, known := set[rec.Kind]
	if !known {
		return fmt.Errorf("unknown record kind %q", rec.Kind)
	}
	if !has {
		return fmt.Errorf("%s record has no %s body", rec.Kind, rec.Kind)
	}
	n := 0
	for _, v := range set {
		if v {
			n++
		}
	}
	if n != 1 {
		return fmt.Errorf("%s record carries %d bodies", rec.Kind, n)
	}
	return nil
}
