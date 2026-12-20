//go:build !ios && !android

package kongdb

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// --- Rooms (docs/specs/hive.md 8.2) ---

// AppendRoomRecords stores a batch of a room's records together with the
// room's summary row, in one transaction. The batch continues the room: its
// first record follows the last one stored and its numbers have no gaps, and
// room.LastSeq is the batch's last number. A batch that fails leaves nothing
// behind.
func (db *DB) AppendRoomRecords(room RoomRow, records []RoomRecordRow) error {
	if db == nil || db.core == nil {
		return errors.New("kongdb: nil database handle")
	}
	room.ID = strings.TrimSpace(room.ID)
	if room.ID == "" {
		return errors.New("kongdb: room id is empty")
	}
	if len(records) == 0 {
		return errors.New("kongdb: empty room batch")
	}
	if last := records[len(records)-1].Seq; room.LastSeq != last {
		return fmt.Errorf("kongdb: room %s summary is at %d, batch ends at %d", room.ID, room.LastSeq, last)
	}
	return db.withWriteTx(func(tx *sql.Tx) error {
		var stored int64
		if err := tx.QueryRow(`SELECT COALESCE(MAX(seq), 0) FROM room_records WHERE room_id = ?`, room.ID).Scan(&stored); err != nil {
			return err
		}
		if _, err := tx.Exec(`
			INSERT INTO rooms (id, project_id, title, state, last_seq, created_at_ms, updated_at_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				project_id = excluded.project_id,
				title = excluded.title,
				state = excluded.state,
				last_seq = excluded.last_seq,
				updated_at_ms = excluded.updated_at_ms
		`, room.ID, room.ProjectID, room.Title, room.State, room.LastSeq, room.CreatedAtMs, room.UpdatedAtMs); err != nil {
			return err
		}
		stmt, err := tx.Prepare(`INSERT INTO room_records (room_id, seq, at_ms, author, kind, body_json) VALUES (?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, r := range records {
			if r.Seq != stored+1 {
				return fmt.Errorf("kongdb: room %s record %d does not follow %d", room.ID, r.Seq, stored)
			}
			if _, err := stmt.Exec(room.ID, r.Seq, r.AtMs, r.Author, r.Kind, r.BodyJSON); err != nil {
				return err
			}
			stored = r.Seq
		}
		return nil
	})
}

// ListRooms returns every room's summary, most recently changed first.
func (db *DB) ListRooms() ([]RoomRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`
		SELECT id, project_id, title, state, last_seq, created_at_ms, updated_at_ms
		FROM rooms ORDER BY updated_at_ms DESC, id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RoomRow
	for rows.Next() {
		var r RoomRow
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.Title, &r.State, &r.LastSeq, &r.CreatedAtMs, &r.UpdatedAtMs); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DeleteRoom removes a room with its records and read positions.
func (db *DB) DeleteRoom(roomID string) error {
	if db == nil || db.core == nil {
		return errors.New("kongdb: nil database handle")
	}
	return db.withWriteTx(func(tx *sql.Tx) error {
		for _, q := range []string{
			`DELETE FROM room_reads WHERE room_id = ?`,
			`DELETE FROM room_records WHERE room_id = ?`,
			`DELETE FROM rooms WHERE id = ?`,
		} {
			if _, err := tx.Exec(q, roomID); err != nil {
				return err
			}
		}
		return nil
	})
}

// LoadRoomRecords returns a room's records after afterSeq, in order, at most
// limit of them (all when limit is not positive).
func (db *DB) LoadRoomRecords(roomID string, afterSeq int64, limit int) ([]RoomRecordRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	if limit <= 0 {
		limit = -1
	}
	rows, err := db.core.sqlDB.Query(`
		SELECT seq, at_ms, author, kind, body_json
		FROM room_records WHERE room_id = ? AND seq > ?
		ORDER BY seq ASC LIMIT ?
	`, roomID, afterSeq, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RoomRecordRow
	for rows.Next() {
		var r RoomRecordRow
		if err := rows.Scan(&r.Seq, &r.AtMs, &r.Author, &r.Kind, &r.BodyJSON); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// LoadRoomReads returns how far each member of a room has read.
func (db *DB) LoadRoomReads(roomID string) (map[string]int64, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`SELECT member_id, seq FROM room_reads WHERE room_id = ?`, roomID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var member string
		var seq int64
		if err := rows.Scan(&member, &seq); err != nil {
			return nil, err
		}
		out[member] = seq
	}
	return out, rows.Err()
}

// SaveRoomReads stores how far members of a room have read. A position only
// moves forward.
func (db *DB) SaveRoomReads(roomID string, reads map[string]int64) error {
	if len(reads) == 0 {
		return nil
	}
	return db.withWriteTx(func(tx *sql.Tx) error {
		for member, seq := range reads {
			if _, err := tx.Exec(`
				INSERT INTO room_reads (room_id, member_id, seq) VALUES (?, ?, ?)
				ON CONFLICT(room_id, member_id) DO UPDATE SET seq = MAX(seq, excluded.seq)
			`, roomID, member, seq); err != nil {
				return err
			}
		}
		return nil
	})
}
