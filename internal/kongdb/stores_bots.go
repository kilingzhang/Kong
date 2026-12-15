//go:build !ios && !android

package kongdb

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

// --- 9b. Bots ---

const botsMetaConfigKey = "bots_meta"

func (db *DB) LoadBotsState() ([]BotRow, string, error) {
	if db == nil || db.core == nil {
		return nil, "", errors.New("kongdb: nil database handle")
	}
	metaCfg, hasMeta, err := db.GetConfig(botsMetaConfigKey)
	if err != nil {
		return nil, "", err
	}
	var metaJSON string
	if hasMeta {
		metaJSON = metaCfg.ValueJSON
	}
	rows, err := db.core.sqlDB.Query(`
		SELECT id, name, enabled, chat_session_id, project_id, data_json, updated_at_ms
		FROM bots ORDER BY updated_at_ms DESC, id ASC
	`)
	if err != nil {
		return nil, metaJSON, err
	}
	defer rows.Close()
	var out []BotRow
	for rows.Next() {
		var r BotRow
		var en int
		if err := rows.Scan(&r.ID, &r.Name, &en, &r.ChatSessionID, &r.ProjectID, &r.DataJSON, &r.UpdatedAtMs); err != nil {
			return nil, metaJSON, err
		}
		r.Enabled = en != 0
		out = append(out, r)
	}
	return out, metaJSON, rows.Err()
}

func (db *DB) SaveBotsState(rows []BotRow, metaJSON string, updatedAtMs int64) error {
	if updatedAtMs <= 0 {
		updatedAtMs = time.Now().UnixMilli()
	}
	return db.withWriteTx(func(tx *sql.Tx) error {
		if strings.TrimSpace(metaJSON) != "" {
			if err := putConfigTx(tx, ConfigRow{
				Key:         botsMetaConfigKey,
				Revision:    1,
				UpdatedAtMs: updatedAtMs,
				ValueJSON:   metaJSON,
			}); err != nil {
				return err
			}
		} else {
			if _, err := tx.Exec(`DELETE FROM configs WHERE key = ?`, botsMetaConfigKey); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`DELETE FROM bots`); err != nil {
			return err
		}
		for _, r := range rows {
			if _, err := tx.Exec(`
				INSERT INTO bots (id, name, enabled, chat_session_id, project_id, data_json, updated_at_ms)
				VALUES (?, ?, ?, ?, ?, ?, ?)
			`, r.ID, r.Name, boolToInt(r.Enabled), r.ChatSessionID, r.ProjectID, r.DataJSON, r.UpdatedAtMs); err != nil {
				return err
			}
		}
		return nil
	})
}

// --- 9c. Bot memory ---

const botMemorySelect = `SELECT id, bot_id, saved_by, kind, text, created_ms, updated_ms FROM bot_memory`

// ListBotMemory returns a bot's memory, with the shared facts about the user
// when withShared is set, oldest first within each kind and in saved order
// within one millisecond.
func (db *DB) ListBotMemory(botID string, withShared bool) ([]BotMemoryRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	q := botMemorySelect + ` WHERE bot_id = ?`
	args := []any{botID}
	if withShared {
		q += ` OR bot_id = ''`
	}
	q += ` ORDER BY kind ASC, created_ms ASC, rowid ASC`
	rows, err := db.core.sqlDB.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BotMemoryRow
	for rows.Next() {
		var r BotMemoryRow
		if err := rows.Scan(&r.ID, &r.BotID, &r.SavedBy, &r.Kind, &r.Text, &r.CreatedMs, &r.UpdatedMs); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// InsertBotMemory adds one entry.
func (db *DB) InsertBotMemory(r BotMemoryRow) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`
			INSERT INTO bot_memory (id, bot_id, saved_by, kind, text, created_ms, updated_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?)
		`, r.ID, r.BotID, r.SavedBy, r.Kind, r.Text, r.CreatedMs, r.UpdatedMs)
		return err
	})
}

// UpdateBotMemoryText changes one entry's text. It reports whether the entry exists.
func (db *DB) UpdateBotMemoryText(id, text string, updatedMs int64) (bool, error) {
	changed := false
	err := db.withWriteTx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE bot_memory SET text = ?, updated_ms = ? WHERE id = ?`, text, updatedMs, id)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		changed = n > 0
		return nil
	})
	return changed, err
}

// DeleteBotMemory removes one entry. It reports whether the entry existed.
func (db *DB) DeleteBotMemory(id string) (bool, error) {
	changed := false
	err := db.withWriteTx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`DELETE FROM bot_memory WHERE id = ?`, id)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		changed = n > 0
		return nil
	})
	return changed, err
}

// DeleteBotMemoryOfBot removes a deleted bot's memory and the shared facts it saved.
func (db *DB) DeleteBotMemoryOfBot(botID string) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM bot_memory WHERE bot_id = ? OR (bot_id = '' AND saved_by = ?)`, botID, botID)
		return err
	})
}

// PruneBotMemoryKind keeps a bot's newest keep entries of one kind.
func (db *DB) PruneBotMemoryKind(botID, kind string, keep int) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`
			DELETE FROM bot_memory WHERE bot_id = ? AND kind = ? AND id NOT IN (
				SELECT id FROM bot_memory WHERE bot_id = ? AND kind = ?
				ORDER BY created_ms DESC, rowid DESC LIMIT ?
			)
		`, botID, kind, botID, kind, keep)
		return err
	})
}

// --- 9d. Bot routines ---

// ListBotRoutines returns every bot's routines.
func (db *DB) ListBotRoutines() ([]BotRoutineRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`SELECT id, bot_id, data_json, updated_ms FROM bot_routines ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BotRoutineRow
	for rows.Next() {
		var r BotRoutineRow
		if err := rows.Scan(&r.ID, &r.BotID, &r.DataJSON, &r.UpdatedMs); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// PutBotRoutine adds or replaces one routine.
func (db *DB) PutBotRoutine(r BotRoutineRow) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`
			INSERT INTO bot_routines (id, bot_id, data_json, updated_ms) VALUES (?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET bot_id = excluded.bot_id, data_json = excluded.data_json, updated_ms = excluded.updated_ms
		`, r.ID, r.BotID, r.DataJSON, r.UpdatedMs)
		return err
	})
}

// DeleteBotRoutine removes one routine.
func (db *DB) DeleteBotRoutine(id string) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM bot_routines WHERE id = ?`, id)
		return err
	})
}

// ListBotSessionMarks returns what bots last saw of every session.
func (db *DB) ListBotSessionMarks() ([]BotSessionMarkRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`SELECT session_id, data_json, updated_ms FROM bot_session_marks ORDER BY session_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BotSessionMarkRow
	for rows.Next() {
		var r BotSessionMarkRow
		if err := rows.Scan(&r.SessionID, &r.DataJSON, &r.UpdatedMs); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SaveBotSessionMarks writes the changed marks and removes those of gone sessions.
func (db *DB) SaveBotSessionMarks(put []BotSessionMarkRow, gone []string) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		for _, r := range put {
			if _, err := tx.Exec(`
				INSERT INTO bot_session_marks (session_id, data_json, updated_ms) VALUES (?, ?, ?)
				ON CONFLICT(session_id) DO UPDATE SET data_json = excluded.data_json, updated_ms = excluded.updated_ms
			`, r.SessionID, r.DataJSON, r.UpdatedMs); err != nil {
				return err
			}
		}
		for _, id := range gone {
			if _, err := tx.Exec(`DELETE FROM bot_session_marks WHERE session_id = ?`, id); err != nil {
				return err
			}
		}
		return nil
	})
}
