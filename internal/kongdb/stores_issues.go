//go:build !ios && !android

package kongdb

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// --- Issues (docs/specs/tasks.md 9.2) ---

const issueColumns = `id, number, project_device, project_id, title, state, moved_to, summary_json,
	last_seq, created_at_ms, updated_at_ms, closed_at_ms, deleted_at_ms`

func scanIssue(scan func(...any) error) (IssueRow, error) {
	var r IssueRow
	err := scan(&r.ID, &r.Number, &r.ProjectDevice, &r.ProjectID, &r.Title, &r.State, &r.MovedTo, &r.SummaryJSON,
		&r.LastSeq, &r.CreatedAtMs, &r.UpdatedAtMs, &r.ClosedAtMs, &r.DeletedAtMs)
	return r, err
}

// AppendIssueRecords stores a batch of an issue's records together with its
// summary row, everything it links, and notes for other devices, in one
// transaction. The batch continues
// the issue: its first record follows the last one stored, its numbers have no
// gaps, and issue.LastSeq is the batch's last number. A batch that fails leaves
// nothing behind. A number once given out is never given out again.
func (db *DB) AppendIssueRecords(issue IssueRow, records []IssueRecordRow, links []IssueLinkRow, notes ...PeerNoteRow) error {
	if db == nil || db.core == nil {
		return errors.New("kongdb: nil database handle")
	}
	if strings.TrimSpace(issue.ID) == "" {
		return errors.New("kongdb: issue id is empty")
	}
	if issue.Number <= 0 {
		return fmt.Errorf("kongdb: issue %s has no number", issue.ID)
	}
	if len(records) == 0 {
		return errors.New("kongdb: empty issue batch")
	}
	if last := records[len(records)-1].Seq; issue.LastSeq != last {
		return fmt.Errorf("kongdb: issue %s summary is at %d, batch ends at %d", issue.ID, issue.LastSeq, last)
	}
	return db.withWriteTx(func(tx *sql.Tx) error {
		var stored int64
		if err := tx.QueryRow(`SELECT COALESCE(MAX(seq), 0) FROM issue_records WHERE issue_id = ?`, issue.ID).Scan(&stored); err != nil {
			return err
		}
		if _, err := tx.Exec(`
			INSERT INTO issues (`+issueColumns+`)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				number = excluded.number,
				project_device = excluded.project_device,
				project_id = excluded.project_id,
				title = excluded.title,
				state = excluded.state,
				moved_to = excluded.moved_to,
				summary_json = excluded.summary_json,
				last_seq = excluded.last_seq,
				updated_at_ms = excluded.updated_at_ms,
				closed_at_ms = excluded.closed_at_ms,
				deleted_at_ms = excluded.deleted_at_ms
		`, issue.ID, issue.Number, issue.ProjectDevice, issue.ProjectID, issue.Title, issue.State, issue.MovedTo, issue.SummaryJSON,
			issue.LastSeq, issue.CreatedAtMs, issue.UpdatedAtMs, issue.ClosedAtMs, issue.DeletedAtMs); err != nil {
			return err
		}
		if err := takeIssueNumber(tx, issue.Number); err != nil {
			return err
		}
		insert, err := tx.Prepare(`INSERT INTO issue_records (issue_id, seq, at_ms, author, change_id, kind, body_json) VALUES (?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer insert.Close()
		for _, r := range records {
			if r.Seq != stored+1 {
				return fmt.Errorf("kongdb: issue %s record %d does not follow %d", issue.ID, r.Seq, stored)
			}
			if _, err := insert.Exec(issue.ID, r.Seq, r.AtMs, r.Author, r.ChangeID, r.Kind, r.BodyJSON); err != nil {
				return err
			}
			stored = r.Seq
		}
		if _, err := tx.Exec(`DELETE FROM issue_links WHERE issue_id = ?`, issue.ID); err != nil {
			return err
		}
		for _, l := range links {
			if _, err := tx.Exec(`INSERT INTO issue_links (issue_id, link_id, kind, device, resource, relation) VALUES (?, ?, ?, ?, ?, ?)`,
				issue.ID, l.LinkID, l.Kind, l.Device, l.Resource, l.Relation); err != nil {
				return err
			}
		}
		for _, n := range notes {
			if _, err := insertPeerNote(tx, n); err != nil {
				return err
			}
		}
		return nil
	})
}

func takeIssueNumber(tx *sql.Tx, number int64) error {
	_, err := tx.Exec(`
		INSERT INTO issue_numbers (only_row, last) VALUES (1, ?)
		ON CONFLICT(only_row) DO UPDATE SET last = MAX(last, excluded.last)
	`, number)
	return err
}

// TakeIssueNumber gives out the next number, for an issue that is on its way
// here from another device.
func (db *DB) TakeIssueNumber() (int64, error) {
	if db == nil || db.core == nil {
		return 0, errors.New("kongdb: nil database handle")
	}
	var number int64
	err := db.withWriteTx(func(tx *sql.Tx) error {
		if err := tx.QueryRow(`SELECT COALESCE(MAX(last), 0) + 1 FROM issue_numbers`).Scan(&number); err != nil {
			return err
		}
		return takeIssueNumber(tx, number)
	})
	return number, err
}

// NextIssueNumber returns the number the next issue made here gets.
func (db *DB) NextIssueNumber() (int64, error) {
	if db == nil || db.core == nil {
		return 0, errors.New("kongdb: nil database handle")
	}
	var last int64
	err := db.core.sqlDB.QueryRow(`SELECT last FROM issue_numbers WHERE only_row = 1`).Scan(&last)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	return last + 1, nil
}

// ListIssues returns every issue's summary, most recently changed first, the
// deleted ones and the pointers of moved ones included.
func (db *DB) ListIssues() ([]IssueRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`SELECT ` + issueColumns + ` FROM issues ORDER BY updated_at_ms DESC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []IssueRow
	for rows.Next() {
		r, err := scanIssue(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetIssue returns one issue's summary.
func (db *DB) GetIssue(id string) (IssueRow, bool, error) {
	if db == nil || db.core == nil {
		return IssueRow{}, false, errors.New("kongdb: nil database handle")
	}
	r, err := scanIssue(db.core.sqlDB.QueryRow(`SELECT `+issueColumns+` FROM issues WHERE id = ?`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return IssueRow{}, false, nil
	}
	return r, err == nil, err
}

// IssueOfChange returns the issue a sender's change was already stored in.
func (db *DB) IssueOfChange(change string) (string, bool, error) {
	if db == nil || db.core == nil {
		return "", false, errors.New("kongdb: nil database handle")
	}
	if change == "" {
		return "", false, nil
	}
	var id string
	err := db.core.sqlDB.QueryRow(`SELECT issue_id FROM issue_records WHERE change_id = ? LIMIT 1`, change).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return id, err == nil, err
}

// LoadIssueRecords returns an issue's records after afterSeq, in order.
func (db *DB) LoadIssueRecords(issueID string, afterSeq int64) ([]IssueRecordRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`
		SELECT seq, at_ms, author, change_id, kind, body_json
		FROM issue_records WHERE issue_id = ? AND seq > ? ORDER BY seq ASC
	`, issueID, afterSeq)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []IssueRecordRow
	for rows.Next() {
		var r IssueRecordRow
		if err := rows.Scan(&r.Seq, &r.AtMs, &r.Author, &r.ChangeID, &r.Kind, &r.BodyJSON); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// IssuesWithText returns the issues with a record that holds text, whatever its
// case. It is a first pass: the text may have been changed since, so the caller
// looks at the issue itself.
func (db *DB) IssuesWithText(text string) ([]string, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	pattern := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(text) + "%"
	rows, err := db.core.sqlDB.Query(`
		SELECT DISTINCT issue_id FROM issue_records
		WHERE kind IN ('open', 'edit', 'comment', 'proposal') AND (
			json_extract(body_json, '$.title') LIKE ?1 ESCAPE '\' OR
			json_extract(body_json, '$.description') LIKE ?1 ESCAPE '\' OR
			json_extract(body_json, '$.text') LIKE ?1 ESCAPE '\')
	`, pattern)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// IssueLinksTo returns the links of all issues here to a resource, whatever
// device they name for it.
func (db *DB) IssueLinksTo(kind, resource string) ([]IssueLinkRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`
		SELECT issue_id, link_id, kind, device, resource, relation
		FROM issue_links WHERE resource = ? AND kind = ? ORDER BY issue_id, link_id
	`, resource, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []IssueLinkRow
	for rows.Next() {
		var l IssueLinkRow
		if err := rows.Scan(&l.IssueID, &l.LinkID, &l.Kind, &l.Device, &l.Resource, &l.Relation); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// RemoveIssue removes an issue for good, with its records and links.
func (db *DB) RemoveIssue(id string) error {
	if db == nil || db.core == nil {
		return errors.New("kongdb: nil database handle")
	}
	return db.withWriteTx(func(tx *sql.Tx) error {
		for _, q := range []string{
			`DELETE FROM issue_links WHERE issue_id = ?`,
			`DELETE FROM issue_records WHERE issue_id = ?`,
			`DELETE FROM issues WHERE id = ?`,
		} {
			if _, err := tx.Exec(q, id); err != nil {
				return err
			}
		}
		return nil
	})
}
