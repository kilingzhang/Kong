//go:build !ios && !android

package kongdb

import (
	"database/sql"
	"errors"
	"strings"
)

// --- Chats on another computer than their project (docs/specs/chat-home.md) ---

// ListLentWorkspaces returns every loan of this computer's folders.
func (db *DB) ListLentWorkspaces() ([]LentWorkspaceRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`
		SELECT session_id, chat_host, project_id, state, data_json, updated_at_ms
		FROM lent_workspaces ORDER BY session_id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LentWorkspaceRow
	for rows.Next() {
		var r LentWorkspaceRow
		if err := rows.Scan(&r.SessionID, &r.ChatHost, &r.ProjectID, &r.State, &r.DataJSON, &r.UpdatedAtMs); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// PutLentWorkspace adds or replaces one loan.
func (db *DB) PutLentWorkspace(r LentWorkspaceRow) error {
	return db.withWriteTx(func(tx *sql.Tx) error { return putLentWorkspaceTx(tx, r) })
}

func putLentWorkspaceTx(tx *sql.Tx, r LentWorkspaceRow) error {
	if strings.TrimSpace(r.SessionID) == "" || strings.TrimSpace(r.ChatHost) == "" {
		return errors.New("kongdb: lent workspace without a session or its computer")
	}
	_, err := tx.Exec(`
		INSERT INTO lent_workspaces (session_id, chat_host, project_id, state, data_json, updated_at_ms)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id) DO UPDATE SET
			chat_host = excluded.chat_host,
			project_id = excluded.project_id,
			state = excluded.state,
			data_json = excluded.data_json,
			updated_at_ms = excluded.updated_at_ms
	`, r.SessionID, r.ChatHost, r.ProjectID, r.State, r.DataJSON, r.UpdatedAtMs)
	return err
}

// DeleteLentWorkspace ends one loan.
func (db *DB) DeleteLentWorkspace(sessionID string) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM lent_workspaces WHERE session_id = ?`, sessionID)
		return err
	})
}

// AddPeerNote stores a note for a computer and returns its number. Numbers
// only grow, also when notes were deleted.
func (db *DB) AddPeerNote(note PeerNoteRow) (int64, error) {
	var seq int64
	err := db.withWriteTx(func(tx *sql.Tx) (err error) {
		seq, err = insertPeerNote(tx, note)
		return err
	})
	return seq, err
}

func insertPeerNote(tx *sql.Tx, note PeerNoteRow) (int64, error) {
	if strings.TrimSpace(note.Device) == "" || strings.TrimSpace(note.Kind) == "" {
		return 0, errors.New("kongdb: note without a computer or a kind")
	}
	res, err := tx.Exec(`INSERT INTO peer_notes (device, kind, body_json, created_at_ms) VALUES (?, ?, ?, ?)`,
		note.Device, note.Kind, note.BodyJSON, note.CreatedAtMs)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ListPeerNotes returns the oldest notes for a computer, at most limit.
func (db *DB) ListPeerNotes(device string, limit int) ([]PeerNoteRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`
		SELECT seq, device, kind, body_json, created_at_ms
		FROM peer_notes WHERE device = ? ORDER BY seq LIMIT ?
	`, device, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PeerNoteRow
	for rows.Next() {
		var n PeerNoteRow
		if err := rows.Scan(&n.Seq, &n.Device, &n.Kind, &n.BodyJSON, &n.CreatedAtMs); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// PeerNoteDevices returns the computers that notes wait for.
func (db *DB) PeerNoteDevices() ([]string, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`SELECT DISTINCT device FROM peer_notes ORDER BY device`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var device string
		if err := rows.Scan(&device); err != nil {
			return nil, err
		}
		out = append(out, device)
	}
	return out, rows.Err()
}

// DeletePeerNotes removes the notes for a computer up to and including seq,
// which it has confirmed.
func (db *DB) DeletePeerNotes(device string, seq int64) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM peer_notes WHERE device = ? AND seq <= ?`, device, seq)
		return err
	})
}

// PeerNotesApplied returns the number of the last note of a computer that was
// applied here.
func (db *DB) PeerNotesApplied(device string) (int64, error) {
	if db == nil || db.core == nil {
		return 0, errors.New("kongdb: nil database handle")
	}
	var seq int64
	err := db.core.sqlDB.QueryRow(`SELECT seq FROM peer_notes_applied WHERE device = ?`, device).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return seq, err
}

// SetPeerNotesApplied records that the notes of a computer up to seq were
// applied. It only moves forward.
func (db *DB) SetPeerNotesApplied(device string, seq int64) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`
			INSERT INTO peer_notes_applied (device, seq) VALUES (?, ?)
			ON CONFLICT(device) DO UPDATE SET seq = MAX(seq, excluded.seq)
		`, device, seq)
		return err
	})
}
