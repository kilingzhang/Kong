//go:build !ios && !android

package kongdb

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// --- Workflows (docs/specs/workflows.md 11.1) ---

const flowColumns = `id, owner_kind, owner_device, owner_id, template_id, template_version, state, summary_json,
	last_seq, started_at_ms, updated_at_ms, ended_at_ms`

func scanFlow(scan func(...any) error) (FlowRow, error) {
	var r FlowRow
	err := scan(&r.ID, &r.OwnerKind, &r.OwnerDevice, &r.OwnerID, &r.TemplateID, &r.TemplateVersion, &r.State, &r.SummaryJSON,
		&r.LastSeq, &r.StartedAtMs, &r.UpdatedAtMs, &r.EndedAtMs)
	return r, err
}

// AppendFlowRecords stores a batch of a run's records together with its
// summary row, and notes for other devices, in one transaction. The batch
// continues the run: its first record follows the last one stored, its
// numbers have no gaps, and flow.LastSeq is the batch's last number. A batch
// that fails leaves nothing behind.
func (db *DB) AppendFlowRecords(flow FlowRow, records []FlowRecordRow, notes ...PeerNoteRow) error {
	if db == nil || db.core == nil {
		return errors.New("kongdb: nil database handle")
	}
	if strings.TrimSpace(flow.ID) == "" {
		return errors.New("kongdb: flow id is empty")
	}
	if len(records) == 0 {
		return errors.New("kongdb: empty flow batch")
	}
	if last := records[len(records)-1].Seq; flow.LastSeq != last {
		return fmt.Errorf("kongdb: flow %s summary is at %d, batch ends at %d", flow.ID, flow.LastSeq, last)
	}
	return db.withWriteTx(func(tx *sql.Tx) error {
		var stored int64
		if err := tx.QueryRow(`SELECT COALESCE(MAX(seq), 0) FROM flow_records WHERE flow_id = ?`, flow.ID).Scan(&stored); err != nil {
			return err
		}
		if _, err := tx.Exec(`
			INSERT INTO flows (`+flowColumns+`)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				state = excluded.state,
				summary_json = excluded.summary_json,
				last_seq = excluded.last_seq,
				updated_at_ms = excluded.updated_at_ms,
				ended_at_ms = excluded.ended_at_ms
		`, flow.ID, flow.OwnerKind, flow.OwnerDevice, flow.OwnerID, flow.TemplateID, flow.TemplateVersion, flow.State, flow.SummaryJSON,
			flow.LastSeq, flow.StartedAtMs, flow.UpdatedAtMs, flow.EndedAtMs); err != nil {
			return err
		}
		insert, err := tx.Prepare(`INSERT INTO flow_records (flow_id, seq, at_ms, author, change_id, kind, body_json) VALUES (?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer insert.Close()
		for _, r := range records {
			if r.Seq != stored+1 {
				return fmt.Errorf("kongdb: flow %s record %d does not follow %d", flow.ID, r.Seq, stored)
			}
			if _, err := insert.Exec(flow.ID, r.Seq, r.AtMs, r.Author, r.ChangeID, r.Kind, r.BodyJSON); err != nil {
				return err
			}
			stored = r.Seq
		}
		for _, n := range notes {
			if _, err := insertPeerNote(tx, n); err != nil {
				return err
			}
		}
		return nil
	})
}

// ListFlows returns every run's summary, most recently changed first.
func (db *DB) ListFlows() ([]FlowRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`SELECT ` + flowColumns + ` FROM flows ORDER BY updated_at_ms DESC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FlowRow
	for rows.Next() {
		r, err := scanFlow(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// FlowOfChange returns the run a sender's change was already stored in.
func (db *DB) FlowOfChange(change string) (string, bool, error) {
	if db == nil || db.core == nil {
		return "", false, errors.New("kongdb: nil database handle")
	}
	if change == "" {
		return "", false, nil
	}
	var id string
	err := db.core.sqlDB.QueryRow(`SELECT flow_id FROM flow_records WHERE change_id = ? LIMIT 1`, change).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return id, err == nil, err
}

// LoadFlowRecords returns a run's records after afterSeq, in order.
func (db *DB) LoadFlowRecords(flowID string, afterSeq int64) ([]FlowRecordRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`
		SELECT seq, at_ms, author, change_id, kind, body_json
		FROM flow_records WHERE flow_id = ? AND seq > ? ORDER BY seq ASC
	`, flowID, afterSeq)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FlowRecordRow
	for rows.Next() {
		var r FlowRecordRow
		if err := rows.Scan(&r.Seq, &r.AtMs, &r.Author, &r.ChangeID, &r.Kind, &r.BodyJSON); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RemoveFlow removes a run for good, with its records.
func (db *DB) RemoveFlow(id string) error {
	if db == nil || db.core == nil {
		return errors.New("kongdb: nil database handle")
	}
	return db.withWriteTx(func(tx *sql.Tx) error {
		for _, q := range []string{`DELETE FROM flow_records WHERE flow_id = ?`, `DELETE FROM flows WHERE id = ?`} {
			if _, err := tx.Exec(q, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// SaveFlowTemplate stores one more version of a Workflow. A version is
// written once and stays.
func (db *DB) SaveFlowTemplate(r FlowTemplateRow) error {
	if db == nil || db.core == nil {
		return errors.New("kongdb: nil database handle")
	}
	if strings.TrimSpace(r.ID) == "" || r.Version <= 0 {
		return errors.New("kongdb: a Workflow has an id and a version")
	}
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO flow_templates (id, version, project_device, project_id, name, body_json, changed_at_ms, deleted_at_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, r.ID, r.Version, r.ProjectDevice, r.ProjectID, r.Name, r.BodyJSON, r.ChangedAtMs, r.DeletedAtMs)
		return err
	})
}

// ListFlowTemplates returns the newest version of every Workflow kept here,
// the deleted ones included.
func (db *DB) ListFlowTemplates() ([]FlowTemplateRow, error) {
	return db.flowTemplates(`
		SELECT t.id, t.version, t.project_device, t.project_id, t.name, t.body_json, t.changed_at_ms, t.deleted_at_ms
		FROM flow_templates t
		WHERE t.version = (SELECT MAX(version) FROM flow_templates WHERE id = t.id)
		ORDER BY t.changed_at_ms DESC, t.id ASC`)
}

// FlowTemplateVersions returns every version of one Workflow, the newest
// first.
func (db *DB) FlowTemplateVersions(id string) ([]FlowTemplateRow, error) {
	return db.flowTemplates(`
		SELECT id, version, project_device, project_id, name, body_json, changed_at_ms, deleted_at_ms
		FROM flow_templates WHERE id = ? ORDER BY version DESC`, id)
}

func (db *DB) flowTemplates(query string, args ...any) ([]FlowTemplateRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FlowTemplateRow
	for rows.Next() {
		var r FlowTemplateRow
		if err := rows.Scan(&r.ID, &r.Version, &r.ProjectDevice, &r.ProjectID, &r.Name, &r.BodyJSON, &r.ChangedAtMs, &r.DeletedAtMs); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DeclineFlowHabit remembers that the user did not want a change in a
// Workflow. Saying it twice is saying it once.
func (db *DB) DeclineFlowHabit(r FlowDeclinedRow) error {
	if db == nil || db.core == nil {
		return errors.New("kongdb: nil database handle")
	}
	if strings.TrimSpace(r.TemplateID) == "" || strings.TrimSpace(r.Habit) == "" {
		return errors.New("kongdb: what was declined names its Workflow and the change")
	}
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO flow_declined (template_id, project_id, habit, at_ms) VALUES (?, ?, ?, ?)
			ON CONFLICT (template_id, project_id, habit) DO NOTHING`, r.TemplateID, r.ProjectID, r.Habit, r.AtMs)
		return err
	})
}

// ListFlowDeclined returns everything the user did not want in a Workflow.
func (db *DB) ListFlowDeclined() ([]FlowDeclinedRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`SELECT template_id, project_id, habit, at_ms FROM flow_declined ORDER BY at_ms ASC, template_id ASC, habit ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FlowDeclinedRow
	for rows.Next() {
		var r FlowDeclinedRow
		if err := rows.Scan(&r.TemplateID, &r.ProjectID, &r.Habit, &r.AtMs); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SaveFlowFollowed keeps the last word of a run on another computer.
func (db *DB) SaveFlowFollowed(r FlowFollowedRow) error {
	if db == nil || db.core == nil {
		return errors.New("kongdb: nil database handle")
	}
	if strings.TrimSpace(r.FlowID) == "" {
		return errors.New("kongdb: flow id is empty")
	}
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO flows_followed (flow_id, body_json, at_ms) VALUES (?, ?, ?)
			ON CONFLICT (flow_id) DO UPDATE SET body_json = excluded.body_json, at_ms = excluded.at_ms`, r.FlowID, r.BodyJSON, r.AtMs)
		return err
	})
}

// ListFlowsFollowed returns the last word of every run on another computer
// that belongs to a chat or a Bot here.
func (db *DB) ListFlowsFollowed() ([]FlowFollowedRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`SELECT flow_id, body_json, at_ms FROM flows_followed ORDER BY at_ms DESC, flow_id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FlowFollowedRow
	for rows.Next() {
		var r FlowFollowedRow
		if err := rows.Scan(&r.FlowID, &r.BodyJSON, &r.AtMs); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ForgetFlowFollowed drops the last word of a run that was removed.
func (db *DB) ForgetFlowFollowed(flowID string) error {
	if db == nil || db.core == nil {
		return errors.New("kongdb: nil database handle")
	}
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM flows_followed WHERE flow_id = ?`, flowID)
		return err
	})
}

// SaveFlowKind stores one more version of a kind of node the user made.
func (db *DB) SaveFlowKind(r FlowKindRow) error {
	if db == nil || db.core == nil {
		return errors.New("kongdb: nil database handle")
	}
	if strings.TrimSpace(r.ID) == "" || r.Version <= 0 {
		return errors.New("kongdb: a kind of node has an id and a version")
	}
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO flow_kinds (id, version, name, body_json, changed_at_ms, deleted_at_ms) VALUES (?, ?, ?, ?, ?, ?)`,
			r.ID, r.Version, r.Name, r.BodyJSON, r.ChangedAtMs, r.DeletedAtMs)
		return err
	})
}

// ListFlowKinds returns the newest version of every kind of node kept here,
// the deleted ones included.
func (db *DB) ListFlowKinds() ([]FlowKindRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`
		SELECT k.id, k.version, k.name, k.body_json, k.changed_at_ms, k.deleted_at_ms
		FROM flow_kinds k
		WHERE k.version = (SELECT MAX(version) FROM flow_kinds WHERE id = k.id)
		ORDER BY k.name ASC, k.id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FlowKindRow
	for rows.Next() {
		var r FlowKindRow
		if err := rows.Scan(&r.ID, &r.Version, &r.Name, &r.BodyJSON, &r.ChangedAtMs, &r.DeletedAtMs); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
