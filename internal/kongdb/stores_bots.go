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

// --- 9c. Request decisions ---

// InsertRequestDecision records one answered request. A repeated request ID replaces the earlier row.
func (db *DB) InsertRequestDecision(r RequestDecisionRow) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`
			INSERT OR REPLACE INTO request_decisions (
				request_id, session_id, project_id, kind, risk_level, risk_reason, subject, summary,
				action, grant_scope, answers_json, answered_by, reason, requested_at_ms, answered_at_ms,
				correction, corrected_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, r.RequestID, r.SessionID, r.ProjectID, r.Kind, r.RiskLevel, r.RiskReason, r.Subject, r.Summary,
			r.Action, r.GrantScope, r.AnswersJSON, r.AnsweredBy, r.Reason, r.RequestedAtMs, r.AnsweredAtMs,
			r.Correction, r.CorrectedAtMs)
		return err
	})
}

// GetRequestDecision returns the row for one request.
func (db *DB) GetRequestDecision(requestID string) (RequestDecisionRow, bool, error) {
	if db == nil || db.core == nil {
		return RequestDecisionRow{}, false, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(requestDecisionSelect+` WHERE request_id = ?`, requestID)
	if err != nil {
		return RequestDecisionRow{}, false, err
	}
	out, err := scanRequestDecisions(rows)
	if err != nil || len(out) == 0 {
		return RequestDecisionRow{}, false, err
	}
	return out[0], true, nil
}

// MarkRequestDecisionCorrected records that the user wanted to be asked. It reports whether a row changed.
func (db *DB) MarkRequestDecisionCorrected(requestID string, atMs int64) (bool, error) {
	changed := false
	err := db.withWriteTx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`
			UPDATE request_decisions SET correction = 'should_have_asked', corrected_at_ms = ?
			WHERE request_id = ? AND correction = ''
		`, atMs, requestID)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		changed = n > 0
		return nil
	})
	return changed, err
}

// SearchRequestDecisions returns matching rows, newest answer first.
func (db *DB) SearchRequestDecisions(f RequestDecisionFilter) ([]RequestDecisionRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	var where []string
	var args []any
	if f.ProjectID != "" {
		where = append(where, "project_id = ?")
		args = append(args, f.ProjectID)
	}
	if f.Kind != "" {
		where = append(where, "kind = ?")
		args = append(args, f.Kind)
	}
	if f.SubjectPrefix != "" {
		where = append(where, "substr(subject, 1, ?) = ?")
		args = append(args, len(f.SubjectPrefix), f.SubjectPrefix)
	}
	if f.AnsweredBy != "" {
		where = append(where, "answered_by = ?")
		args = append(args, f.AnsweredBy)
	}
	if f.AnsweredByPrefix != "" {
		where = append(where, "substr(answered_by, 1, ?) = ?")
		args = append(args, len(f.AnsweredByPrefix), f.AnsweredByPrefix)
	}
	if f.BeforeMs > 0 {
		where = append(where, "answered_at_ms < ?")
		args = append(args, f.BeforeMs)
	}
	q := requestDecisionSelect
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	limit := f.Limit
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	q += " ORDER BY answered_at_ms DESC, request_id ASC LIMIT ?"
	args = append(args, limit)
	rows, err := db.core.sqlDB.Query(q, args...)
	if err != nil {
		return nil, err
	}
	return scanRequestDecisions(rows)
}

// PruneRequestDecisions keeps at most keepRows rows and drops rows answered before olderThanMs.
func (db *DB) PruneRequestDecisions(keepRows int, olderThanMs int64) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		if olderThanMs > 0 {
			if _, err := tx.Exec(`DELETE FROM request_decisions WHERE answered_at_ms < ?`, olderThanMs); err != nil {
				return err
			}
		}
		if keepRows > 0 {
			if _, err := tx.Exec(`
				DELETE FROM request_decisions WHERE request_id NOT IN (
					SELECT request_id FROM request_decisions ORDER BY answered_at_ms DESC, request_id ASC LIMIT ?
				)
			`, keepRows); err != nil {
				return err
			}
		}
		return nil
	})
}

const requestDecisionSelect = `
	SELECT request_id, session_id, project_id, kind, risk_level, risk_reason, subject, summary,
		action, grant_scope, answers_json, answered_by, reason, requested_at_ms, answered_at_ms,
		correction, corrected_at_ms
	FROM request_decisions`

func scanRequestDecisions(rows *sql.Rows) ([]RequestDecisionRow, error) {
	defer rows.Close()
	var out []RequestDecisionRow
	for rows.Next() {
		var r RequestDecisionRow
		if err := rows.Scan(&r.RequestID, &r.SessionID, &r.ProjectID, &r.Kind, &r.RiskLevel, &r.RiskReason,
			&r.Subject, &r.Summary, &r.Action, &r.GrantScope, &r.AnswersJSON, &r.AnsweredBy, &r.Reason,
			&r.RequestedAtMs, &r.AnsweredAtMs, &r.Correction, &r.CorrectedAtMs); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
