//go:build !ios && !android

package kongdb

import (
	"database/sql"
	"errors"
)

// --- 9d. What the user cares about (docs/specs/bot-initiative.md 3) ---

// AddUserWords keeps a message the user wrote, unless the same one is there
// from sameFromMs on, and drops what is from before keepFromMs.
func (db *DB) AddUserWords(r UserWordsRow, sameFromMs, keepFromMs int64) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`
			INSERT INTO user_words (at_ms, session_id, bot_id, text) SELECT ?, ?, ?, ?
			WHERE NOT EXISTS (SELECT 1 FROM user_words WHERE session_id = ? AND at_ms >= ? AND text = ?)
		`, r.AtMs, r.SessionID, r.BotID, r.Text, r.SessionID, sameFromMs, r.Text); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM user_words WHERE at_ms < ?`, keepFromMs)
		return err
	})
}

// ListUserWords returns what the user wrote after a row, oldest first, at
// most limit.
func (db *DB) ListUserWords(afterID int64, limit int) ([]UserWordsRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`SELECT id, at_ms, session_id, bot_id, text FROM user_words WHERE id > ? ORDER BY id LIMIT ?`, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UserWordsRow
	for rows.Next() {
		var r UserWordsRow
		if err := rows.Scan(&r.ID, &r.AtMs, &r.SessionID, &r.BotID, &r.Text); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ClearUserWords forgets what the user wrote in a session, or everywhere.
func (db *DB) ClearUserWords(sessionID string) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM user_words WHERE ? = '' OR session_id = ?`, sessionID, sessionID)
		return err
	})
}

// PutInterests adds or replaces interests and deletes others, in one step.
func (db *DB) PutInterests(rows []InterestRow, drop []string) error {
	if len(rows)+len(drop) == 0 {
		return nil
	}
	return db.withWriteTx(func(tx *sql.Tx) error {
		for _, r := range rows {
			if _, err := tx.Exec(`
				INSERT INTO interests (id, changed_ms, data_json) VALUES (?, ?, ?)
				ON CONFLICT(id) DO UPDATE SET changed_ms = excluded.changed_ms, data_json = excluded.data_json
			`, r.ID, r.ChangedMs, r.DataJSON); err != nil {
				return err
			}
		}
		for _, id := range drop {
			if _, err := tx.Exec(`DELETE FROM interests WHERE id = ?`, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// ListInterests returns every interest, by its ID.
func (db *DB) ListInterests() ([]InterestRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`SELECT id, changed_ms, data_json FROM interests ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []InterestRow
	for rows.Next() {
		var r InterestRow
		if err := rows.Scan(&r.ID, &r.ChangedMs, &r.DataJSON); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
