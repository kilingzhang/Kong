//go:build !ios && !android

package kongdb

import (
	"database/sql"
	"errors"
)

// --- 9e. Work bots carry on of their own accord (docs/specs/bot-initiative.md 4) ---

// PutOwnWork adds or replaces a piece of work and deletes others, in one step.
func (db *DB) PutOwnWork(r OwnWorkRow, drop []string) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`
			INSERT INTO bot_own_work (id, bot_id, made_ms, data_json) VALUES (?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET bot_id = excluded.bot_id, made_ms = excluded.made_ms, data_json = excluded.data_json
		`, r.ID, r.BotID, r.MadeMs, r.DataJSON); err != nil {
			return err
		}
		for _, id := range drop {
			if _, err := tx.Exec(`DELETE FROM bot_own_work WHERE id = ?`, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// ListOwnWork returns every piece of work, oldest first.
func (db *DB) ListOwnWork() ([]OwnWorkRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`SELECT id, bot_id, made_ms, data_json FROM bot_own_work ORDER BY made_ms, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OwnWorkRow
	for rows.Next() {
		var r OwnWorkRow
		if err := rows.Scan(&r.ID, &r.BotID, &r.MadeMs, &r.DataJSON); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
