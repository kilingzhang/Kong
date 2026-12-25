//go:build !ios && !android

package kongdb

import (
	"database/sql"
	"errors"
)

// SaveBotActivity adds a span or changes one, and drops others that went into
// it. Without words, those it has stay.
func (db *DB) SaveBotActivity(r BotActivityRow, drop ...string) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		for _, id := range drop {
			if _, err := tx.Exec(`DELETE FROM bot_activity WHERE id = ?`, id); err != nil {
				return err
			}
		}
		_, err := tx.Exec(`
			INSERT INTO bot_activity (id, device, start_ms, end_ms, status, attempts, retry_ms, data_json, words_json)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET device = excluded.device, start_ms = excluded.start_ms, end_ms = excluded.end_ms,
				status = excluded.status, attempts = excluded.attempts, retry_ms = excluded.retry_ms, data_json = excluded.data_json,
				words_json = CASE WHEN excluded.words_json = '' THEN bot_activity.words_json ELSE excluded.words_json END
		`, r.ID, r.Device, r.StartMs, r.EndMs, r.Status, r.Attempts, r.RetryMs, r.DataJSON, r.WordsJSON)
		return err
	})
}

// ListBotActivity returns the spans that began from fromMs up to toMs, newest
// first, without their words. An empty status is any.
func (db *DB) ListBotActivity(fromMs, toMs int64, status string, limit int) ([]BotActivityRow, error) {
	return db.botActivity(`
		SELECT id, device, start_ms, end_ms, status, attempts, retry_ms, data_json, '' FROM bot_activity
		WHERE start_ms >= ? AND start_ms < ? AND (? = '' OR status = ?) ORDER BY start_ms DESC, id LIMIT ?
	`, fromMs, toMs, status, status, limit)
}

// GetBotActivity returns a span with its words.
func (db *DB) GetBotActivity(id string) (BotActivityRow, bool, error) {
	rows, err := db.botActivity(`
		SELECT id, device, start_ms, end_ms, status, attempts, retry_ms, data_json, words_json FROM bot_activity WHERE id = ?
	`, id)
	if err != nil || len(rows) == 0 {
		return BotActivityRow{}, false, err
	}
	return rows[0], true, nil
}

func (db *DB) botActivity(query string, args ...any) ([]BotActivityRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BotActivityRow
	for rows.Next() {
		var r BotActivityRow
		if err := rows.Scan(&r.ID, &r.Device, &r.StartMs, &r.EndMs, &r.Status, &r.Attempts, &r.RetryMs, &r.DataJSON, &r.WordsJSON); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DropBotActivityWords forgets the words of the spans that ended before.
func (db *DB) DropBotActivityWords(beforeMs int64) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE bot_activity SET words_json = '' WHERE end_ms < ? AND words_json <> ''`, beforeMs)
		return err
	})
}

// DeleteBotActivity forgets everything a computer sent, and every report,
// which may tell of it.
func (db *DB) DeleteBotActivity(device string) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM bot_activity WHERE device = ?`, device); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM bot_activity_reports`)
		return err
	})
}

// SaveBotActivityReport keeps the report of a day.
func (db *DB) SaveBotActivityReport(day, text string, madeMs int64) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO bot_activity_reports (day, made_ms, text) VALUES (?, ?, ?)
			ON CONFLICT(day) DO UPDATE SET made_ms = excluded.made_ms, text = excluded.text`, day, madeMs, text)
		return err
	})
}

// GetBotActivityReport returns the report of a day, empty without one.
func (db *DB) GetBotActivityReport(day string) (text string, madeMs int64, err error) {
	if db == nil || db.core == nil {
		return "", 0, errors.New("kongdb: nil database handle")
	}
	err = db.core.sqlDB.QueryRow(`SELECT text, made_ms FROM bot_activity_reports WHERE day = ?`, day).Scan(&text, &madeMs)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, nil
	}
	return text, madeMs, err
}
