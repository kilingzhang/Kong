//go:build !ios && !android

package kongdb

import (
	"database/sql"
	"errors"
	"slices"
	"strings"
)

// --- 9c. Bot runtime (docs/specs/bot-runtime-tech.md 3) ---

// AddBotUsage adds what one owner used to its row of the day, and drops rows
// from before keepFromDay.
func (db *DB) AddBotUsage(r BotUsageRow, keepFromDay string) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`
			INSERT INTO bot_usage (day, bot_id, kind, owner, calls, tokens, input, cached, output) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(day, bot_id, kind, owner) DO UPDATE SET
				calls = calls + excluded.calls, tokens = tokens + excluded.tokens, input = input + excluded.input,
				cached = cached + excluded.cached, output = output + excluded.output
		`, r.Day, r.BotID, r.Kind, r.Owner, r.Calls, r.Tokens, r.Input, r.Cached, r.Output); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM bot_usage WHERE day < ?`, keepFromDay)
		return err
	})
}

// BotUsageSinceMs returns when this database began to count what bots use:
// the moment its bot_usage table was made, or 0 when that is not on record.
func (db *DB) BotUsageSinceMs() (int64, error) {
	if db == nil || db.core == nil {
		return 0, errors.New("kongdb: nil database handle")
	}
	var at sql.NullInt64
	err := db.core.sqlDB.QueryRow(`SELECT applied_at_ms FROM schema_migrations WHERE version = 17`).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return at.Int64, err
}

// ListBotUsage returns the usage of the days from fromDay on, oldest first.
func (db *DB) ListBotUsage(fromDay string) ([]BotUsageRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`
		SELECT day, bot_id, kind, owner, calls, tokens, input, cached, output FROM bot_usage
		WHERE day >= ? ORDER BY day, bot_id, kind, owner
	`, fromDay)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BotUsageRow
	for rows.Next() {
		var r BotUsageRow
		if err := rows.Scan(&r.Day, &r.BotID, &r.Kind, &r.Owner, &r.Calls, &r.Tokens, &r.Input, &r.Cached, &r.Output); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DeleteBotRuntime removes everything the runtime keeps of a bot: its usage,
// its conversations, its places, what it wanted to say, and its own work.
func (db *DB) DeleteBotRuntime(botID string) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		for _, stmt := range []string{
			`DELETE FROM bot_usage WHERE bot_id = ?`,
			`DELETE FROM bot_convs WHERE bot_id = ?`,
			`DELETE FROM bot_sayings WHERE bot_id = ?`,
			`DELETE FROM bot_own_work WHERE bot_id = ?`,
		} {
			if _, err := tx.Exec(stmt, botID); err != nil {
				return err
			}
		}
		_, err := tx.Exec(`DELETE FROM bot_places WHERE reader = ? OR reader LIKE ?`, "bot:"+botID, "bot:"+botID+"/%")
		return err
	})
}

// PutBotConv adds a conversation of a talker when r.ID is 0, and replaces it
// otherwise. It returns the row's ID.
func (db *DB) PutBotConv(r BotConvRow) (int64, error) {
	id := r.ID
	err := db.withWriteTx(func(tx *sql.Tx) error {
		if r.ID == 0 {
			res, err := tx.Exec(`
				INSERT INTO bot_convs (bot_id, thread, start_ms, end_ms, tokens, summary, told_json) VALUES (?, ?, ?, ?, ?, ?, ?)
			`, r.BotID, r.Thread, r.StartMs, r.EndMs, r.Tokens, r.Summary, r.ToldJSON)
			if err != nil {
				return err
			}
			id, err = res.LastInsertId()
			return err
		}
		_, err := tx.Exec(`
			UPDATE bot_convs SET thread = ?, start_ms = ?, end_ms = ?, tokens = ?, summary = ?, told_json = ? WHERE id = ?
		`, r.Thread, r.StartMs, r.EndMs, r.Tokens, r.Summary, r.ToldJSON, r.ID)
		return err
	})
	return id, err
}

// ListBotConvs returns a bot's conversations, newest first, at most limit.
func (db *DB) ListBotConvs(botID string, limit int) ([]BotConvRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`
		SELECT id, bot_id, thread, start_ms, end_ms, tokens, summary, told_json FROM bot_convs
		WHERE bot_id = ? ORDER BY start_ms DESC, id DESC LIMIT ?
	`, botID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BotConvRow
	for rows.Next() {
		var r BotConvRow
		if err := rows.Scan(&r.ID, &r.BotID, &r.Thread, &r.StartMs, &r.EndMs, &r.Tokens, &r.Summary, &r.ToldJSON); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// PutBotPlaces records how far readers have read their sources.
func (db *DB) PutBotPlaces(rows []BotPlaceRow) error {
	if len(rows) == 0 {
		return nil
	}
	return db.withWriteTx(func(tx *sql.Tx) error {
		for _, r := range rows {
			if _, err := tx.Exec(`
				INSERT INTO bot_places (reader, source, mark, at_ms) VALUES (?, ?, ?, ?)
				ON CONFLICT(reader, source) DO UPDATE SET mark = excluded.mark, at_ms = excluded.at_ms
			`, r.Reader, r.Source, r.Mark, r.AtMs); err != nil {
				return err
			}
		}
		return nil
	})
}

// ListBotPlaces returns every place of a reader.
func (db *DB) ListBotPlaces(reader string) ([]BotPlaceRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`SELECT reader, source, mark, at_ms FROM bot_places WHERE reader = ? ORDER BY source`, reader)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BotPlaceRow
	for rows.Next() {
		var r BotPlaceRow
		if err := rows.Scan(&r.Reader, &r.Source, &r.Mark, &r.AtMs); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DeleteBotPlaces forgets how far a reader has read, everything or one source.
func (db *DB) DeleteBotPlaces(reader, source string) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		if source == "" {
			_, err := tx.Exec(`DELETE FROM bot_places WHERE reader = ?`, reader)
			return err
		}
		_, err := tx.Exec(`DELETE FROM bot_places WHERE reader = ? AND source = ?`, reader, source)
		return err
	})
}

// GetSessionDigest returns the digest of a session.
func (db *DB) GetSessionDigest(sessionID string) (SessionDigestRow, bool, error) {
	if db == nil || db.core == nil {
		return SessionDigestRow{}, false, errors.New("kongdb: nil database handle")
	}
	r := SessionDigestRow{SessionID: sessionID}
	err := db.core.sqlDB.QueryRow(`SELECT text, position, at_ms FROM session_digests WHERE session_id = ?`, sessionID).Scan(&r.Text, &r.Position, &r.AtMs)
	if errors.Is(err, sql.ErrNoRows) {
		return SessionDigestRow{}, false, nil
	}
	return r, err == nil, err
}

// PutSessionDigest stores the digest of a session unless one that goes
// further is there already. It reports whether it stored it.
func (db *DB) PutSessionDigest(r SessionDigestRow) (bool, error) {
	stored := false
	err := db.withWriteTx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`
			INSERT INTO session_digests (session_id, text, position, at_ms) VALUES (?, ?, ?, ?)
			ON CONFLICT(session_id) DO UPDATE SET text = excluded.text, position = excluded.position, at_ms = excluded.at_ms
			WHERE excluded.position > session_digests.position
		`, r.SessionID, r.Text, r.Position, r.AtMs)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		stored = n > 0
		return err
	})
	return stored, err
}

// DeleteSessionDigest removes the digest of a session that is gone.
func (db *DB) DeleteSessionDigest(sessionID string) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM session_digests WHERE session_id = ?`, sessionID)
		return err
	})
}

// AddUserTraces records what the user did, and drops what is from before keepFromMs.
func (db *DB) AddUserTraces(rows []UserTraceRow, keepFromMs int64) error {
	if len(rows) == 0 {
		return nil
	}
	return db.withWriteTx(func(tx *sql.Tx) error {
		for _, r := range rows {
			if _, err := tx.Exec(`INSERT INTO user_traces (at_ms, device, kind, subject, detail) VALUES (?, ?, ?, ?, ?)`, r.AtMs, r.Device, r.Kind, r.Subject, r.Detail); err != nil {
				return err
			}
		}
		_, err := tx.Exec(`DELETE FROM user_traces WHERE at_ms < ?`, keepFromMs)
		return err
	})
}

// ListUserTraces returns what the user did from fromMs on, oldest first, at
// most limit of the newest. With subjects, only what is about one of them.
func (db *DB) ListUserTraces(subjects []string, fromMs int64, limit int) ([]UserTraceRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	query, args := `SELECT id, at_ms, device, kind, subject, detail FROM user_traces WHERE at_ms >= ?`, []any{fromMs}
	if len(subjects) > 0 {
		query += ` AND subject IN (?` + strings.Repeat(`, ?`, len(subjects)-1) + `)`
		for _, s := range subjects {
			args = append(args, s)
		}
	}
	rows, err := db.core.sqlDB.Query(query+` ORDER BY at_ms DESC, id DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UserTraceRow
	for rows.Next() {
		var r UserTraceRow
		if err := rows.Scan(&r.ID, &r.AtMs, &r.Device, &r.Kind, &r.Subject, &r.Detail); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	slices.Reverse(out)
	return out, rows.Err()
}

// ClearUserTraces forgets everything the user did.
func (db *DB) ClearUserTraces() error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM user_traces`)
		return err
	})
}

// PutBotSaying adds or replaces something a bot wanted to say, and drops what
// is from before keepFromMs.
func (db *DB) PutBotSaying(r BotSayingRow, keepFromMs int64) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`
			INSERT INTO bot_sayings (id, bot_id, at_ms, state, subject, data_json) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET state = excluded.state, subject = excluded.subject, data_json = excluded.data_json
		`, r.ID, r.BotID, r.AtMs, r.State, r.Subject, r.DataJSON); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM bot_sayings WHERE at_ms < ?`, keepFromMs)
		return err
	})
}

// ListBotSayings returns what bots wanted to say from fromMs on, newest first,
// at most limit. An empty botID means every bot, an empty state every state.
func (db *DB) ListBotSayings(botID, state string, fromMs int64, limit int) ([]BotSayingRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`
		SELECT id, bot_id, at_ms, state, subject, data_json FROM bot_sayings
		WHERE at_ms >= ? AND (? = '' OR bot_id = ?) AND (? = '' OR state = ?) ORDER BY at_ms DESC, id DESC LIMIT ?
	`, fromMs, botID, botID, state, state, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BotSayingRow
	for rows.Next() {
		var r BotSayingRow
		if err := rows.Scan(&r.ID, &r.BotID, &r.AtMs, &r.State, &r.Subject, &r.DataJSON); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
