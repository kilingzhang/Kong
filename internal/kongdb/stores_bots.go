//go:build !ios && !android

package kongdb

import (
	"database/sql"
	"errors"
	"slices"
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

// --- 9c. Old bot memory ---

// OldBotMemory returns what bots kept here before their memory moved into
// files, oldest first. There is none once DropOldBotMemory ran.
func (db *DB) OldBotMemory() ([]BotMemoryRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	var table int
	if err := db.core.sqlDB.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'bot_memory'`).Scan(&table); err != nil || table == 0 {
		return nil, err
	}
	rows, err := db.core.sqlDB.Query(`SELECT id, bot_id, saved_by, kind, text, created_ms, updated_ms FROM bot_memory ORDER BY created_ms ASC, rowid ASC`)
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

// DropOldBotMemory removes the old memory table.
func (db *DB) DropOldBotMemory() error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`DROP TABLE IF EXISTS bot_memory`)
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

// AddBotLog records one thing a bot did on its own, and drops the bot's rows
// from before keepFromMs.
func (db *DB) AddBotLog(r BotLogRow, keepFromMs int64) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`
			INSERT INTO bot_log (bot_id, at_ms, kind, status, title, text, turn_id, routine_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		`, r.BotID, r.AtMs, r.Kind, r.Status, r.Title, r.Text, r.TurnID, r.RoutineID); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM bot_log WHERE bot_id = ? AND at_ms < ?`, r.BotID, keepFromMs)
		return err
	})
}

// ListBotLog returns what a bot did on its own from fromMs up to toMs, newest first.
func (db *DB) ListBotLog(botID string, fromMs, toMs int64) ([]BotLogRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`
		SELECT id, bot_id, at_ms, kind, status, title, text, turn_id, routine_id FROM bot_log
		WHERE bot_id = ? AND at_ms >= ? AND at_ms < ? ORDER BY at_ms DESC, id DESC
	`, botID, fromMs, toMs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BotLogRow
	for rows.Next() {
		var r BotLogRow
		if err := rows.Scan(&r.ID, &r.BotID, &r.AtMs, &r.Kind, &r.Status, &r.Title, &r.Text, &r.TurnID, &r.RoutineID); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DeleteBotLog removes everything recorded of a bot.
func (db *DB) DeleteBotLog(botID string) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM bot_log WHERE bot_id = ?`, botID)
		return err
	})
}

// ListBotMemories returns what a bot remembers, newest first, without the archive.
func (db *DB) ListBotMemories(botID string) ([]BotMemoryEntry, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`
		SELECT id, bot_id, content, temporary, source, said_ms, saved_ms, uses FROM bot_memories
		WHERE bot_id = ? AND archived_ms = 0 ORDER BY saved_ms DESC, rowid DESC
	`, botID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BotMemoryEntry
	for rows.Next() {
		var r BotMemoryEntry
		if err := rows.Scan(&r.ID, &r.BotID, &r.Content, &r.Temporary, &r.Source, &r.SaidAtMs, &r.SavedAtMs, &r.Uses); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ChangeBotMemories adds memories to a bot's and archives others, all or nothing.
func (db *DB) ChangeBotMemories(botID string, add []BotMemoryEntry, archive []BotMemoryArchive, nowMs int64) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		for _, r := range add {
			if _, err := tx.Exec(`
				INSERT INTO bot_memories (id, bot_id, content, temporary, source, said_ms, saved_ms, uses) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			`, r.ID, botID, r.Content, r.Temporary, r.Source, r.SaidAtMs, r.SavedAtMs, r.Uses); err != nil {
				return err
			}
		}
		for _, a := range archive {
			if _, err := tx.Exec(`
				UPDATE bot_memories SET archived_ms = ?, archived_reason = ?, archived_into = ? WHERE id = ? AND bot_id = ? AND archived_ms = 0
			`, nowMs, a.Reason, a.Into, a.ID, botID); err != nil {
				return err
			}
		}
		return nil
	})
}

// CountBotMemoryUses counts that memories were given to a turn.
func (db *DB) CountBotMemoryUses(botID string, ids []string) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		for _, id := range ids {
			if _, err := tx.Exec(`UPDATE bot_memories SET uses = uses + 1 WHERE id = ? AND bot_id = ?`, id, botID); err != nil {
				return err
			}
		}
		return nil
	})
}

// ForgetBotMemory removes a memory, and whatever became part of it, for good.
func (db *DB) ForgetBotMemory(botID, id string) (found bool, err error) {
	err = db.withWriteTx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`DELETE FROM bot_memories WHERE bot_id = ? AND (id = ? OR archived_into = ?)`, botID, id, id)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		found = n > 0
		return err
	})
	return found, err
}

// DropBotMemoryArchive removes what a bot archived before beforeMs.
func (db *DB) DropBotMemoryArchive(botID string, beforeMs int64) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM bot_memories WHERE bot_id = ? AND archived_ms > 0 AND archived_ms < ?`, botID, beforeMs)
		return err
	})
}

// DeleteBotMemories removes everything a bot remembers.
func (db *DB) DeleteBotMemories(botID string) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM bot_memories WHERE bot_id = ?`, botID)
		return err
	})
}

// AddBotTalk keeps a message of a bot's chat, and drops those from before
// keepFromMs.
func (db *DB) AddBotTalk(botID string, r BotTalkRow, keepFromMs int64) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO bot_talk (bot_id, at_ms, who, text) VALUES (?, ?, ?, ?)`, botID, r.AtMs, r.Who, r.Text); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM bot_talk WHERE bot_id = ? AND at_ms < ?`, botID, keepFromMs)
		return err
	})
}

// ListBotTalk returns the last messages of a bot's chat from fromMs up to
// toMs, at most limit of them, oldest first.
func (db *DB) ListBotTalk(botID string, fromMs, toMs int64, limit int) ([]BotTalkRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`
		SELECT at_ms, who, text FROM bot_talk WHERE bot_id = ? AND at_ms >= ? AND at_ms < ? ORDER BY at_ms DESC, id DESC LIMIT ?
	`, botID, fromMs, toMs, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BotTalkRow
	for rows.Next() {
		var r BotTalkRow
		if err := rows.Scan(&r.AtMs, &r.Who, &r.Text); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	slices.Reverse(out)
	return out, rows.Err()
}

// DeleteBotTalk removes what was said in a bot's chat.
func (db *DB) DeleteBotTalk(botID string) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM bot_talk WHERE bot_id = ?`, botID)
		return err
	})
}
