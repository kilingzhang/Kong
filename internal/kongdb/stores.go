//go:build !ios && !android

package kongdb

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// --- 1. Node Identity ---

func (db *DB) GetNodeIdentity() (NodeIdentity, bool, error) {
	if db == nil || db.core == nil {
		return NodeIdentity{}, false, errors.New("kongdb: nil database handle")
	}
	var out NodeIdentity
	err := db.core.sqlDB.QueryRow(`
		SELECT host_id, iroh_secret_hex, tls_cert_pem, tls_key_pem, tls_fp,
		       icloud_account_scope, icloud_token_id, created_at_ms, updated_at_ms
		FROM node_identity WHERE singleton = 1
	`).Scan(
		&out.HostID, &out.IrohSecretHex, &out.TLSCertPEM, &out.TLSKeyPEM, &out.TLSFP,
		&out.ICloudAccountScope, &out.ICloudTokenID, &out.CreatedAtMs, &out.UpdatedAtMs,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return NodeIdentity{}, false, nil
	}
	if err != nil {
		return NodeIdentity{}, false, err
	}
	return out, true, nil
}

func (db *DB) UpsertNodeIdentity(in NodeIdentity) error {
	nowMs := time.Now().UnixMilli()
	if in.CreatedAtMs <= 0 {
		in.CreatedAtMs = nowMs
	}
	if in.UpdatedAtMs <= 0 {
		in.UpdatedAtMs = nowMs
	}
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`
			INSERT INTO node_identity (
				singleton, host_id, iroh_secret_hex, tls_cert_pem, tls_key_pem, tls_fp,
				icloud_account_scope, icloud_token_id, created_at_ms, updated_at_ms
			) VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(singleton) DO UPDATE SET
				host_id = excluded.host_id,
				iroh_secret_hex = excluded.iroh_secret_hex,
				tls_cert_pem = excluded.tls_cert_pem,
				tls_key_pem = excluded.tls_key_pem,
				tls_fp = excluded.tls_fp,
				icloud_account_scope = excluded.icloud_account_scope,
				icloud_token_id = excluded.icloud_token_id,
				updated_at_ms = excluded.updated_at_ms
		`,
			in.HostID, in.IrohSecretHex, in.TLSCertPEM, in.TLSKeyPEM, in.TLSFP,
			in.ICloudAccountScope, in.ICloudTokenID, in.CreatedAtMs, in.UpdatedAtMs,
		)
		return err
	})
}

func (db *DB) UpdateICloudBinding(accountScope, tokenID string, nowMs int64) error {
	if nowMs <= 0 {
		nowMs = time.Now().UnixMilli()
	}
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`
			UPDATE node_identity
			SET icloud_account_scope = ?, icloud_token_id = ?, updated_at_ms = ?
			WHERE singleton = 1
		`, strings.TrimSpace(accountScope), strings.TrimSpace(tokenID), nowMs)
		return err
	})
}

// --- 2. Peer Nodes ---

func scanPeerNode(scanner interface{ Scan(dest ...any) error }) (PeerNodeRow, error) {
	var r PeerNodeRow
	var disabled, authFailed int
	err := scanner.Scan(
		&r.ID, &r.HostID, &r.Label, &r.Source, &r.NodeCardJSON,
		&r.SSHEndpoint, &r.SSHAgent, &r.AccessToken, &r.RelaySecret,
		&disabled, &authFailed, &r.AuthError, &r.CreatedAtMs, &r.UpdatedAtMs,
	)
	r.Disabled = disabled != 0
	r.AuthFailed = authFailed != 0
	return r, err
}

func (db *DB) ListPeerNodes() ([]PeerNodeRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`
		SELECT id, host_id, label, source, node_card_json,
		       ssh_endpoint, ssh_agent, access_token, relay_secret,
		       disabled, auth_failed, auth_error, created_at_ms, updated_at_ms
		FROM peer_nodes
		ORDER BY created_at_ms ASC, id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []PeerNodeRow
	for rows.Next() {
		r, sErr := scanPeerNode(rows)
		if sErr != nil {
			return nil, sErr
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (db *DB) GetPeerNode(id string) (PeerNodeRow, bool, error) {
	if db == nil || db.core == nil {
		return PeerNodeRow{}, false, errors.New("kongdb: nil database handle")
	}
	row := db.core.sqlDB.QueryRow(`
		SELECT id, host_id, label, source, node_card_json,
		       ssh_endpoint, ssh_agent, access_token, relay_secret,
		       disabled, auth_failed, auth_error, created_at_ms, updated_at_ms
		FROM peer_nodes WHERE id = ?
	`, strings.TrimSpace(id))
	r, err := scanPeerNode(row)
	if errors.Is(err, sql.ErrNoRows) {
		return PeerNodeRow{}, false, nil
	}
	if err != nil {
		return PeerNodeRow{}, false, err
	}
	return r, true, nil
}

func (db *DB) GetPeerNodeByHostID(hostID string) (PeerNodeRow, bool, error) {
	clean := strings.TrimSpace(hostID)
	if clean == "" {
		return PeerNodeRow{}, false, nil
	}
	if db == nil || db.core == nil {
		return PeerNodeRow{}, false, errors.New("kongdb: nil database handle")
	}
	row := db.core.sqlDB.QueryRow(`
		SELECT id, host_id, label, source, node_card_json,
		       ssh_endpoint, ssh_agent, access_token, relay_secret,
		       disabled, auth_failed, auth_error, created_at_ms, updated_at_ms
		FROM peer_nodes WHERE host_id = ?
	`, clean)
	r, err := scanPeerNode(row)
	if errors.Is(err, sql.ErrNoRows) {
		return PeerNodeRow{}, false, nil
	}
	if err != nil {
		return PeerNodeRow{}, false, err
	}
	return r, true, nil
}

func normalizePeerSource(src string) string {
	switch strings.ToLower(strings.TrimSpace(src)) {
	case "icloud":
		return "icloud"
	case "ssh":
		return "ssh"
	default:
		return "paired"
	}
}

func upsertPeerNodeTx(tx *sql.Tx, r PeerNodeRow) error {
	nowMs := time.Now().UnixMilli()
	if r.CreatedAtMs <= 0 {
		r.CreatedAtMs = nowMs
	}
	if r.UpdatedAtMs <= 0 {
		r.UpdatedAtMs = nowMs
	}
	if strings.TrimSpace(r.NodeCardJSON) == "" {
		r.NodeCardJSON = "{}"
	}
	r.Source = normalizePeerSource(r.Source)
	if cleanHostID := strings.TrimSpace(r.HostID); cleanHostID != "" {
		_, _ = tx.Exec(`DELETE FROM peer_nodes WHERE host_id = ? AND id != ?`, cleanHostID, r.ID)
	}
	_, err := tx.Exec(`
		INSERT INTO peer_nodes (
			id, host_id, label, source, node_card_json,
			ssh_endpoint, ssh_agent, access_token, relay_secret,
			disabled, auth_failed, auth_error, created_at_ms, updated_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			host_id = excluded.host_id,
			label = excluded.label,
			source = excluded.source,
			node_card_json = excluded.node_card_json,
			ssh_endpoint = excluded.ssh_endpoint,
			ssh_agent = excluded.ssh_agent,
			access_token = excluded.access_token,
			relay_secret = excluded.relay_secret,
			disabled = excluded.disabled,
			auth_failed = excluded.auth_failed,
			auth_error = excluded.auth_error,
			updated_at_ms = excluded.updated_at_ms
	`,
		r.ID, strings.TrimSpace(r.HostID), r.Label, r.Source, r.NodeCardJSON,
		r.SSHEndpoint, r.SSHAgent, r.AccessToken, r.RelaySecret,
		boolToInt(r.Disabled), boolToInt(r.AuthFailed), r.AuthError, r.CreatedAtMs, r.UpdatedAtMs,
	)
	return err
}

func (db *DB) UpsertPeerNode(r PeerNodeRow) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		return upsertPeerNodeTx(tx, r)
	})
}

func (db *DB) ReplacePeerNodes(rows []PeerNodeRow) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM peer_nodes`); err != nil {
			return err
		}
		for _, r := range rows {
			if err := upsertPeerNodeTx(tx, r); err != nil {
				return err
			}
		}
		return nil
	})
}

func (db *DB) DeletePeerNode(id string) (bool, error) {
	var deleted bool
	err := db.withWriteTx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`DELETE FROM peer_nodes WHERE id = ?`, strings.TrimSpace(id))
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		deleted = n > 0
		return nil
	})
	return deleted, err
}

func (db *DB) DeletePeerNodesBySource(source string) (int64, error) {
	var count int64
	err := db.withWriteTx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`DELETE FROM peer_nodes WHERE source = ?`, normalizePeerSource(source))
		if err != nil {
			return err
		}
		count, _ = res.RowsAffected()
		return nil
	})
	return count, err
}

func (db *DB) SetPeerNodeAuthFailure(id string, failed bool, authErr string, nowMs int64) error {
	if nowMs <= 0 {
		nowMs = time.Now().UnixMilli()
	}
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`
			UPDATE peer_nodes
			SET auth_failed = ?, auth_error = ?, updated_at_ms = ?
			WHERE id = ?
		`, boolToInt(failed), strings.TrimSpace(authErr), nowMs, strings.TrimSpace(id))
		return err
	})
}

// --- 3. Paired Devices ---

func normalizePairedKind(kind string) string {
	if strings.EqualFold(strings.TrimSpace(kind), "icloud") {
		return "icloud"
	}
	return "paired"
}

func upsertPairedDeviceTx(tx *sql.Tx, r PairedDeviceRow) error {
	nowMs := time.Now().UnixMilli()
	if r.CreatedAtMs <= 0 {
		r.CreatedAtMs = nowMs
	}
	if r.AuthzVersion <= 0 {
		r.AuthzVersion = 1
	}
	r.Kind = normalizePairedKind(r.Kind)
	if r.Kind != "icloud" {
		r.TokenPlaintext = ""
	} else {
		r.PairingDeviceKey = ""
	}
	_, err := tx.Exec(`
		INSERT INTO paired_devices (
			id, token_sha256, token_plaintext, kind, device_id, pairing_device_key, label,
			screen_view, desktop_control, authz_version, created_at_ms, last_seen_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			token_sha256 = excluded.token_sha256,
			token_plaintext = excluded.token_plaintext,
			kind = excluded.kind,
			device_id = excluded.device_id,
			pairing_device_key = excluded.pairing_device_key,
			label = excluded.label,
			screen_view = excluded.screen_view,
			desktop_control = excluded.desktop_control,
			authz_version = excluded.authz_version,
			last_seen_at_ms = excluded.last_seen_at_ms
	`,
		r.ID, r.TokenSHA256, r.TokenPlaintext, r.Kind, r.DeviceID, r.PairingDeviceKey, r.Label,
		boolToInt(r.ScreenView), boolToInt(r.DesktopControl), r.AuthzVersion,
		r.CreatedAtMs, r.LastSeenAtMs,
	)
	return err
}

func (db *DB) ListPairedDevices() ([]PairedDeviceRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`
		SELECT id, token_sha256, token_plaintext, kind, device_id, pairing_device_key, label,
		       screen_view, desktop_control, authz_version, created_at_ms, last_seen_at_ms
		FROM paired_devices
		ORDER BY created_at_ms ASC, id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []PairedDeviceRow
	for rows.Next() {
		var r PairedDeviceRow
		var sv, dc int
		if err := rows.Scan(
			&r.ID, &r.TokenSHA256, &r.TokenPlaintext, &r.Kind, &r.DeviceID, &r.PairingDeviceKey, &r.Label,
			&sv, &dc, &r.AuthzVersion, &r.CreatedAtMs, &r.LastSeenAtMs,
		); err != nil {
			return nil, err
		}
		r.ScreenView = sv != 0
		r.DesktopControl = dc != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

func (db *DB) UpsertPairedDevice(r PairedDeviceRow) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		return upsertPairedDeviceTx(tx, r)
	})
}

func (db *DB) ReplacePairedDevices(rows []PairedDeviceRow) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM paired_devices`); err != nil {
			return err
		}
		for _, r := range rows {
			if err := upsertPairedDeviceTx(tx, r); err != nil {
				return err
			}
		}
		return nil
	})
}

func (db *DB) DeletePairedDevice(id string) (bool, error) {
	var deleted bool
	err := db.withWriteTx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`DELETE FROM paired_devices WHERE id = ?`, strings.TrimSpace(id))
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		deleted = n > 0
		return nil
	})
	return deleted, err
}

func (db *DB) DeletePairedDevicesByKind(kind string) (int64, error) {
	var count int64
	err := db.withWriteTx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`DELETE FROM paired_devices WHERE kind = ?`, normalizePairedKind(kind))
		if err != nil {
			return err
		}
		count, _ = res.RowsAffected()
		return nil
	})
	return count, err
}

// --- 4. Structured Configs ---

func (db *DB) GetConfig(key string) (ConfigRow, bool, error) {
	if db == nil || db.core == nil {
		return ConfigRow{}, false, errors.New("kongdb: nil database handle")
	}
	var r ConfigRow
	err := db.core.sqlDB.QueryRow(`
		SELECT key, revision, origin_host_id, updated_at_ms, value_json
		FROM configs WHERE key = ?
	`, strings.TrimSpace(key)).Scan(&r.Key, &r.Revision, &r.OriginHostID, &r.UpdatedAtMs, &r.ValueJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return ConfigRow{}, false, nil
	}
	if err != nil {
		return ConfigRow{}, false, err
	}
	return r, true, nil
}

func (db *DB) GetConfigJSON(key string, out any) (ConfigRow, bool, error) {
	r, ok, err := db.GetConfig(key)
	if err != nil || !ok {
		return r, ok, err
	}
	if out != nil {
		if err := json.Unmarshal([]byte(r.ValueJSON), out); err != nil {
			return r, false, err
		}
	}
	return r, true, nil
}

func putConfigTx(tx *sql.Tx, r ConfigRow) error {
	if r.Revision <= 0 {
		r.Revision = 1
	}
	if r.UpdatedAtMs <= 0 {
		r.UpdatedAtMs = time.Now().UnixMilli()
	}
	_, err := tx.Exec(`
		INSERT INTO configs (key, revision, origin_host_id, updated_at_ms, value_json)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET
			revision = excluded.revision,
			origin_host_id = excluded.origin_host_id,
			updated_at_ms = excluded.updated_at_ms,
			value_json = excluded.value_json
	`, strings.TrimSpace(r.Key), r.Revision, strings.TrimSpace(r.OriginHostID), r.UpdatedAtMs, r.ValueJSON)
	return err
}

func (db *DB) PutConfig(r ConfigRow) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		return putConfigTx(tx, r)
	})
}

func (db *DB) PutConfigJSON(key string, revision int64, originHostID string, updatedAtMs int64, val any) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	return db.PutConfig(ConfigRow{
		Key:          key,
		Revision:     revision,
		OriginHostID: originHostID,
		UpdatedAtMs:  updatedAtMs,
		ValueJSON:    string(raw),
	})
}

func (db *DB) DeleteConfig(key string) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM configs WHERE key = ?`, strings.TrimSpace(key))
		return err
	})
}

// --- 5. Agent Store (projects, sessions, execution_profiles + agent_store_meta) ---

const agentStoreMetaConfigKey = "agent_store_meta"

func (db *DB) LoadAgentStore() (AgentStoreState, error) {
	if db == nil || db.core == nil {
		return AgentStoreState{}, errors.New("kongdb: nil database handle")
	}
	var st AgentStoreState
	_, _, _ = db.GetConfigJSON(agentStoreMetaConfigKey, &st.Meta)

	pRows, err := db.core.sqlDB.Query(`
		SELECT id, name, root_path, sort_order, archived, data_json, updated_at_ms
		FROM projects ORDER BY sort_order ASC, id ASC
	`)
	if err != nil {
		return st, err
	}
	defer pRows.Close()
	for pRows.Next() {
		var r ProjectRow
		var arch int
		if err := pRows.Scan(&r.ID, &r.Name, &r.RootPath, &r.SortOrder, &arch, &r.DataJSON, &r.UpdatedAtMs); err != nil {
			return st, err
		}
		r.Archived = arch != 0
		st.Projects = append(st.Projects, r)
	}
	if err := pRows.Err(); err != nil {
		return st, err
	}

	sRows, err := db.core.sqlDB.Query(`
		SELECT id, project_id, provider, status, archived, background, sort_order, data_json, updated_at_ms
		FROM sessions ORDER BY sort_order ASC, id ASC
	`)
	if err != nil {
		return st, err
	}
	defer sRows.Close()
	for sRows.Next() {
		var r SessionRow
		var arch, bg int
		if err := sRows.Scan(&r.ID, &r.ProjectID, &r.Provider, &r.Status, &arch, &bg, &r.SortOrder, &r.DataJSON, &r.UpdatedAtMs); err != nil {
			return st, err
		}
		r.Archived = arch != 0
		r.Background = bg != 0
		st.Sessions = append(st.Sessions, r)
	}
	if err := sRows.Err(); err != nil {
		return st, err
	}

	epRows, err := db.core.sqlDB.Query(`
		SELECT id, data_json, updated_at_ms FROM execution_profiles ORDER BY rowid ASC
	`)
	if err != nil {
		return st, err
	}
	defer epRows.Close()
	for epRows.Next() {
		var r ExecutionProfileRow
		if err := epRows.Scan(&r.ID, &r.DataJSON, &r.UpdatedAtMs); err != nil {
			return st, err
		}
		st.Profiles = append(st.Profiles, r)
	}
	return st, epRows.Err()
}

// SaveAgentStore replaces the complete agent store in one transaction.
func (db *DB) SaveAgentStore(st AgentStoreState) error {
	return db.withAgentStoreWrite(st.Meta, st.UpdatedAtMs, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM projects`); err != nil {
			return err
		}
		for _, p := range st.Projects {
			if _, err := tx.Exec(`
				INSERT INTO projects (id, name, root_path, sort_order, archived, data_json, updated_at_ms)
				VALUES (?, ?, ?, ?, ?, ?, ?)
			`, p.ID, p.Name, p.RootPath, p.SortOrder, boolToInt(p.Archived), p.DataJSON, p.UpdatedAtMs); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`DELETE FROM sessions`); err != nil {
			return err
		}
		for _, s := range st.Sessions {
			if _, err := tx.Exec(`
				INSERT INTO sessions (id, project_id, provider, status, archived, background, sort_order, data_json, updated_at_ms)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			`, s.ID, s.ProjectID, s.Provider, s.Status, boolToInt(s.Archived), boolToInt(s.Background), s.SortOrder, s.DataJSON, s.UpdatedAtMs); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`DELETE FROM execution_profiles`); err != nil {
			return err
		}
		for _, ep := range st.Profiles {
			if _, err := tx.Exec(`
				INSERT INTO execution_profiles (id, data_json, updated_at_ms)
				VALUES (?, ?, ?)
			`, ep.ID, ep.DataJSON, ep.UpdatedAtMs); err != nil {
				return err
			}
		}
		return nil
	})
}

// SaveAgentSession inserts or updates one session and commits its metadata in the same transaction.
// Insertions append to the persisted order; updates do not move existing rows.
func (db *DB) SaveAgentSession(r SessionRow, meta AgentStoreMeta, updatedAtMs int64, insert bool) error {
	return db.withAgentStoreWrite(meta, updatedAtMs, func(tx *sql.Tx) error {
		if insert {
			_, err := tx.Exec(`
				INSERT INTO sessions (id, project_id, provider, status, archived, background, sort_order, data_json, updated_at_ms)
				SELECT ?, ?, ?, ?, ?, ?, COALESCE(MAX(sort_order) + 1, 0), ?, ? FROM sessions
			`, r.ID, r.ProjectID, r.Provider, r.Status, boolToInt(r.Archived), boolToInt(r.Background), r.DataJSON, r.UpdatedAtMs)
			return err
		}
		res, err := tx.Exec(`
			UPDATE sessions SET project_id = ?, provider = ?, status = ?, archived = ?, background = ?, data_json = ?, updated_at_ms = ?
			WHERE id = ?
		`, r.ProjectID, r.Provider, r.Status, boolToInt(r.Archived), boolToInt(r.Background), r.DataJSON, r.UpdatedAtMs, r.ID)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return sql.ErrNoRows
		}
		return nil
	})
}

// DeleteAgentSession removes one session and updates the metadata without renumbering other rows.
func (db *DB) DeleteAgentSession(id string, meta AgentStoreMeta, updatedAtMs int64) error {
	return db.withAgentStoreWrite(meta, updatedAtMs, func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM sessions WHERE id = ?`, id)
		return err
	})
}

// SaveAgentStoreBackground persists recovery metadata and updates only the changed background flags.
func (db *DB) SaveAgentStoreBackground(meta AgentStoreMeta, updatedAtMs int64, started, finished []string) error {
	return db.withAgentStoreWrite(meta, updatedAtMs, func(tx *sql.Tx) error {
		for _, id := range started {
			if _, err := tx.Exec(`UPDATE sessions SET background = 1 WHERE id = ?`, id); err != nil {
				return err
			}
		}
		for _, id := range finished {
			if _, err := tx.Exec(`UPDATE sessions SET background = 0 WHERE id = ?`, id); err != nil {
				return err
			}
		}
		return nil
	})
}

func (db *DB) withAgentStoreWrite(meta AgentStoreMeta, updatedAtMs int64, write func(*sql.Tx) error) error {
	metaBytes, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	return db.withWriteTx(func(tx *sql.Tx) error {
		if err := write(tx); err != nil {
			return err
		}
		return putConfigTx(tx, ConfigRow{
			Key:         agentStoreMetaConfigKey,
			Revision:    int64(max(uint64(1), meta.Revision)),
			UpdatedAtMs: updatedAtMs,
			ValueJSON:   string(metaBytes),
		})
	})
}

// --- 6. Drafts ---

func (db *DB) ListDrafts() ([]DraftRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`
		SELECT key, session_id, project_id, data_json, updated_at_ms
		FROM drafts ORDER BY updated_at_ms DESC, key ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DraftRow
	for rows.Next() {
		var r DraftRow
		if err := rows.Scan(&r.Key, &r.SessionID, &r.ProjectID, &r.DataJSON, &r.UpdatedAtMs); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (db *DB) PutDraft(r DraftRow) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`
			INSERT INTO drafts (key, session_id, project_id, data_json, updated_at_ms)
			VALUES (?, ?, ?, ?, ?)
			ON CONFLICT(key) DO UPDATE SET
				session_id = excluded.session_id,
				project_id = excluded.project_id,
				data_json = excluded.data_json,
				updated_at_ms = excluded.updated_at_ms
		`, r.Key, r.SessionID, r.ProjectID, r.DataJSON, r.UpdatedAtMs)
		return err
	})
}

func (db *DB) DeleteDraft(key string) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM drafts WHERE key = ?`, key)
		return err
	})
}

func (db *DB) ReplaceDrafts(rows []DraftRow) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM drafts`); err != nil {
			return err
		}
		for _, r := range rows {
			if _, err := tx.Exec(`
				INSERT INTO drafts (key, session_id, project_id, data_json, updated_at_ms)
				VALUES (?, ?, ?, ?, ?)
			`, r.Key, r.SessionID, r.ProjectID, r.DataJSON, r.UpdatedAtMs); err != nil {
				return err
			}
		}
		return nil
	})
}

// --- 7. Turn Overlays ---

func (db *DB) ListAllTurnOverlays() ([]TurnOverlayRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`
		SELECT scope_id, item_id, data_json, updated_at_ms
		FROM turn_overlays ORDER BY scope_id ASC, item_id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TurnOverlayRow
	for rows.Next() {
		var r TurnOverlayRow
		if err := rows.Scan(&r.ScopeID, &r.ItemID, &r.DataJSON, &r.UpdatedAtMs); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (db *DB) PutTurnOverlay(scopeID, itemID, dataJSON string, updatedAtMs int64) error {
	if updatedAtMs <= 0 {
		updatedAtMs = time.Now().UnixMilli()
	}
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`
			INSERT INTO turn_overlays (scope_id, item_id, data_json, updated_at_ms)
			VALUES (?, ?, ?, ?)
			ON CONFLICT(scope_id, item_id) DO UPDATE SET
				data_json = excluded.data_json,
				updated_at_ms = excluded.updated_at_ms
		`, scopeID, itemID, dataJSON, updatedAtMs)
		return err
	})
}

// --- 8. Engine Session States ---

func (db *DB) GetEngineSessionState(engine, sessionID string) (string, int64, bool, error) {
	if db == nil || db.core == nil {
		return "", 0, false, errors.New("kongdb: nil database handle")
	}
	var data string
	var updatedAt int64
	err := db.core.sqlDB.QueryRow(`
		SELECT data_json, updated_at_ms
		FROM engine_session_states WHERE engine = ? AND session_id = ?
	`, strings.TrimSpace(engine), strings.TrimSpace(sessionID)).Scan(&data, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, false, nil
	}
	if err != nil {
		return "", 0, false, err
	}
	return data, updatedAt, true, nil
}

func (db *DB) GetEngineSessionStateMeta(engine, sessionID string) (int64, int64, bool, error) {
	if db == nil || db.core == nil {
		return 0, 0, false, errors.New("kongdb: nil database handle")
	}
	var updatedAt int64
	var sizeBytes int64
	err := db.core.sqlDB.QueryRow(`
		SELECT updated_at_ms, COALESCE(LENGTH(CAST(data_json AS BLOB)), 0)
		FROM engine_session_states WHERE engine = ? AND session_id = ?
	`, strings.TrimSpace(engine), strings.TrimSpace(sessionID)).Scan(&updatedAt, &sizeBytes)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, false, nil
	}
	if err != nil {
		return 0, 0, false, err
	}
	return updatedAt, sizeBytes, true, nil
}

func (db *DB) PutEngineSessionState(engine, sessionID, dataJSON string, updatedAtMs int64) error {
	if updatedAtMs <= 0 {
		updatedAtMs = time.Now().UnixMilli()
	}
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`
			INSERT INTO engine_session_states (engine, session_id, data_json, updated_at_ms)
			VALUES (?, ?, ?, ?)
			ON CONFLICT(engine, session_id) DO UPDATE SET
				data_json = excluded.data_json,
				updated_at_ms = excluded.updated_at_ms
		`, strings.TrimSpace(engine), strings.TrimSpace(sessionID), dataJSON, updatedAtMs)
		return err
	})
}

func (db *DB) DeleteEngineSessionState(engine, sessionID string) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`
			DELETE FROM engine_session_states WHERE engine = ? AND session_id = ?
		`, strings.TrimSpace(engine), strings.TrimSpace(sessionID))
		return err
	})
}

// --- 9. Scheduled Tasks ---

const scheduledTasksMetaConfigKey = "scheduled_tasks_meta"

func (db *DB) LoadScheduledTasksState() ([]ScheduledTaskRow, string, error) {
	if db == nil || db.core == nil {
		return nil, "", errors.New("kongdb: nil database handle")
	}
	metaCfg, hasMeta, err := db.GetConfig(scheduledTasksMetaConfigKey)
	if err != nil {
		return nil, "", err
	}
	var metaJSON string
	if hasMeta {
		metaJSON = metaCfg.ValueJSON
	}
	rows, err := db.core.sqlDB.Query(`
		SELECT id, project_id, enabled, data_json, updated_at_ms
		FROM scheduled_tasks ORDER BY updated_at_ms DESC, id ASC
	`)
	if err != nil {
		return nil, metaJSON, err
	}
	defer rows.Close()
	var out []ScheduledTaskRow
	for rows.Next() {
		var r ScheduledTaskRow
		var en int
		if err := rows.Scan(&r.ID, &r.ProjectID, &en, &r.DataJSON, &r.UpdatedAtMs); err != nil {
			return nil, metaJSON, err
		}
		r.Enabled = en != 0
		out = append(out, r)
	}
	return out, metaJSON, rows.Err()
}

func (db *DB) SaveScheduledTasksState(rows []ScheduledTaskRow, metaJSON string, updatedAtMs int64) error {
	if updatedAtMs <= 0 {
		updatedAtMs = time.Now().UnixMilli()
	}
	return db.withWriteTx(func(tx *sql.Tx) error {
		if strings.TrimSpace(metaJSON) != "" {
			if err := putConfigTx(tx, ConfigRow{
				Key:         scheduledTasksMetaConfigKey,
				Revision:    1,
				UpdatedAtMs: updatedAtMs,
				ValueJSON:   metaJSON,
			}); err != nil {
				return err
			}
		} else {
			if _, err := tx.Exec(`DELETE FROM configs WHERE key = ?`, scheduledTasksMetaConfigKey); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`DELETE FROM scheduled_tasks`); err != nil {
			return err
		}
		for _, r := range rows {
			if _, err := tx.Exec(`
				INSERT INTO scheduled_tasks (id, project_id, enabled, data_json, updated_at_ms)
				VALUES (?, ?, ?, ?, ?)
			`, r.ID, r.ProjectID, boolToInt(r.Enabled), r.DataJSON, r.UpdatedAtMs); err != nil {
				return err
			}
		}
		return nil
	})
}

// --- 10. Worktree Leases ---

func (db *DB) ListWorktreeLeases() ([]WorktreeLeaseRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`
		SELECT id, project_id, session_id, data_json, updated_at_ms
		FROM worktree_leases ORDER BY updated_at_ms ASC, id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WorktreeLeaseRow
	for rows.Next() {
		var r WorktreeLeaseRow
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.SessionID, &r.DataJSON, &r.UpdatedAtMs); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (db *DB) ReplaceWorktreeLeases(rows []WorktreeLeaseRow) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM worktree_leases`); err != nil {
			return err
		}
		for _, r := range rows {
			if _, err := tx.Exec(`
				INSERT INTO worktree_leases (id, project_id, session_id, data_json, updated_at_ms)
				VALUES (?, ?, ?, ?, ?)
			`, r.ID, r.ProjectID, r.SessionID, r.DataJSON, r.UpdatedAtMs); err != nil {
				return err
			}
		}
		return nil
	})
}

// --- 11. Live Activity Devices ---

func (db *DB) ListLiveActivityDevices() ([]LiveActivityDeviceRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`
		SELECT device_id, data_json, updated_at_ms
		FROM liveactivity_devices ORDER BY device_id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LiveActivityDeviceRow
	for rows.Next() {
		var r LiveActivityDeviceRow
		if err := rows.Scan(&r.DeviceID, &r.DataJSON, &r.UpdatedAtMs); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (db *DB) ReplaceLiveActivityDevices(rows []LiveActivityDeviceRow) error {
	return db.withWriteTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM liveactivity_devices`); err != nil {
			return err
		}
		for _, r := range rows {
			if _, err := tx.Exec(`
				INSERT INTO liveactivity_devices (device_id, data_json, updated_at_ms)
				VALUES (?, ?, ?)
			`, r.DeviceID, r.DataJSON, r.UpdatedAtMs); err != nil {
				return err
			}
		}
		return nil
	})
}
