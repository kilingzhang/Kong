//go:build !ios && !android

package kongdb

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

// --- The change ledger (docs/specs/tasks.md 3.4) ---

const issueChangeColumns = `id, repo, folder, path, blob, session_device, session_id, turn_id, at_ms, issue_device, issue_id, commit_id`

// AddIssueChanges notes what a session changed. A version of a file that the
// same turn has already is not noted twice.
func (db *DB) AddIssueChanges(changes []IssueChangeRow) error {
	if db == nil || db.core == nil {
		return errors.New("kongdb: nil database handle")
	}
	if len(changes) == 0 {
		return nil
	}
	return db.withWriteTx(func(tx *sql.Tx) error {
		insert, err := tx.Prepare(`
			INSERT INTO issue_changes (repo, folder, path, blob, session_device, session_id, turn_id, at_ms, issue_device, issue_id, commit_id)
			SELECT ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11
			WHERE NOT EXISTS (
				SELECT 1 FROM issue_changes
				WHERE repo = ?1 AND folder = ?2 AND path = ?3 AND blob = ?4 AND session_device = ?5 AND session_id = ?6 AND turn_id = ?7
					AND (path != '' OR issue_id = ?10 AND commit_id = ?11))`)
		if err != nil {
			return err
		}
		defer insert.Close()
		for _, c := range changes {
			if _, err := insert.Exec(c.Repo, c.Folder, c.Path, c.Blob, c.SessionDevice, c.SessionID, c.TurnID, c.AtMs, c.IssueDevice, c.IssueID, c.CommitID); err != nil {
				return err
			}
		}
		return nil
	})
}

// IssueChanges returns the rows that match, in the order they were noted.
func (db *DB) IssueChanges(q IssueChangeQuery) ([]IssueChangeRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	where, args := []string{"1 = 1"}, []any{}
	for _, f := range []struct{ column, value string }{
		{"repo", q.Repo}, {"folder", q.Folder}, {"path", q.Path}, {"session_device", q.SessionDevice}, {"session_id", q.SessionID},
		{"issue_id", q.IssueID}, {"commit_id", q.CommitID},
	} {
		if f.value != "" {
			where, args = append(where, f.column+" = ?"), append(args, f.value)
		}
	}
	if q.Open {
		where = append(where, "commit_id = ''")
	}
	rows, err := db.core.sqlDB.Query(`SELECT `+issueChangeColumns+` FROM issue_changes WHERE `+strings.Join(where, " AND ")+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []IssueChangeRow
	for rows.Next() {
		var c IssueChangeRow
		if err := rows.Scan(&c.ID, &c.Repo, &c.Folder, &c.Path, &c.Blob, &c.SessionDevice, &c.SessionID, &c.TurnID, &c.AtMs, &c.IssueDevice, &c.IssueID, &c.CommitID); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// SetIssueChangesCommit notes which commit holds these changes.
func (db *DB) SetIssueChangesCommit(ids []int64, commit string) error {
	if db == nil || db.core == nil {
		return errors.New("kongdb: nil database handle")
	}
	return db.withWriteTx(func(tx *sql.Tx) error {
		for _, id := range ids {
			if _, err := tx.Exec(`UPDATE issue_changes SET commit_id = ? WHERE id = ?`, commit, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// ClaimIssueChanges says which issue the changes are for that a session made
// from a time on and before another, 0 for no end. Those in the commits of
// except are for none.
func (db *DB) ClaimIssueChanges(sessionDevice, sessionID string, fromMs, toMs int64, issueDevice, issueID string, except []string) error {
	kept, _ := json.Marshal(append([]string{}, except...))
	return db.execIssueChanges(`UPDATE issue_changes SET
			issue_device = CASE WHEN commit_id IN (SELECT value FROM json_each(?1)) THEN '' ELSE ?2 END,
			issue_id = CASE WHEN commit_id IN (SELECT value FROM json_each(?1)) THEN '' ELSE ?3 END
		WHERE session_device = ?4 AND session_id = ?5 AND at_ms >= ?6 AND (?7 = 0 OR at_ms < ?7)`,
		string(kept), issueDevice, issueID, sessionDevice, sessionID, fromMs, toMs)
}

// ReleaseIssueChanges says that what a session changed was not for an issue.
func (db *DB) ReleaseIssueChanges(sessionDevice, sessionID, issueID string) error {
	return db.execIssueChanges(`UPDATE issue_changes SET issue_device = '', issue_id = ''
		WHERE session_device = ? AND session_id = ? AND issue_id = ?`, sessionDevice, sessionID, issueID)
}

// ForgetIssueChanges removes what was noted before a time.
func (db *DB) ForgetIssueChanges(beforeMs int64) error {
	return db.execIssueChanges(`DELETE FROM issue_changes WHERE at_ms < ?`, beforeMs)
}

func (db *DB) execIssueChanges(query string, args ...any) error {
	if db == nil || db.core == nil {
		return errors.New("kongdb: nil database handle")
	}
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(query, args...)
		return err
	})
}

// IssueChangeRepos returns the repositories of the ledger.
func (db *DB) IssueChangeRepos() ([]string, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`SELECT DISTINCT repo FROM issue_changes ORDER BY repo`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var repo string
		if err := rows.Scan(&repo); err != nil {
			return nil, err
		}
		out = append(out, repo)
	}
	return out, rows.Err()
}
