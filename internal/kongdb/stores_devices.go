//go:build !ios && !android

package kongdb

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

// ListDevices returns every entry of the user's devices list, removed ones
// included, ordered by device key.
func (db *DB) ListDevices() ([]DeviceRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`
		SELECT device_key, name, kind, info_at_ms, removed, added_via, state_at_ms, changed_by
		FROM devices
		ORDER BY device_key ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DeviceRow
	for rows.Next() {
		var r DeviceRow
		var removed int
		if err := rows.Scan(&r.Key, &r.Name, &r.Kind, &r.InfoAtMs, &removed, &r.AddedVia, &r.StateAtMs, &r.ChangedBy); err != nil {
			return nil, err
		}
		r.Removed = removed != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

// SaveDevices writes entries of the user's devices list in one transaction,
// replacing the stored entry of each key.
func (db *DB) SaveDevices(rows []DeviceRow) error {
	if len(rows) == 0 {
		return nil
	}
	return db.withWriteTx(func(tx *sql.Tx) error {
		for _, r := range rows {
			if err := upsertDeviceTx(tx, r); err != nil {
				return err
			}
		}
		return nil
	})
}

func upsertDeviceTx(tx *sql.Tx, r DeviceRow) error {
	key := strings.ToLower(strings.TrimSpace(r.Key))
	if key == "" {
		return errors.New("kongdb: device key is required")
	}
	_, err := tx.Exec(`
		INSERT INTO devices (device_key, name, kind, info_at_ms, removed, added_via, state_at_ms, changed_by)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(device_key) DO UPDATE SET
			name = excluded.name,
			kind = excluded.kind,
			info_at_ms = excluded.info_at_ms,
			removed = excluded.removed,
			added_via = excluded.added_via,
			state_at_ms = excluded.state_at_ms,
			changed_by = excluded.changed_by
	`, key, r.Name, r.Kind, r.InfoAtMs, boolToInt(r.Removed), r.AddedVia, r.StateAtMs, r.ChangedBy)
	return err
}

// isDeviceKey reports whether s is a device key: 64 hex digits.
func isDeviceKey(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// genericPairedLabel reports whether a stored pairing label names no device:
// the label a peer server or an unnamed client sent.
func genericPairedLabel(label string) bool {
	l := strings.ToLower(strings.TrimSpace(label))
	if l == "" || l == "kong device" || l == "kong mobile" {
		return true
	}
	for _, prefix := range []string{"kongd-peer:", "paired:", "icloud:", "ts-mesh:"} {
		if strings.HasPrefix(l, prefix) {
			return true
		}
	}
	return false
}

// upgradeHostRecord is the part of a saved host record the upgrade reads.
type upgradeHostRecord struct {
	Endpoints []string `json:"endpoints"`
	Source    string   `json:"source"`
	Card      *struct {
		Platform string `json:"platform"`
		Channels struct {
			P2P struct {
				EndpointID string `json:"endpoint_id"`
			} `json:"p2p"`
		} `json:"channels"`
	} `json:"card"`
}

func (r upgradeHostRecord) deviceKey() string {
	for _, ep := range r.Endpoints {
		ep = strings.TrimRight(strings.TrimSpace(ep), "/")
		if rest, ok := strings.CutPrefix(ep, "p2p://"); ok {
			if key := strings.ToLower(rest); isDeviceKey(key) {
				return key
			}
		}
	}
	if r.Card != nil {
		if key := strings.ToLower(strings.TrimSpace(r.Card.Channels.P2P.EndpointID)); isDeviceKey(key) {
			return key
		}
	}
	return ""
}

// upgradeAddedAtMs is the change time of an entry the upgrade carries over.
// It is older than any change a person makes, so a removal made on another
// device wins over it, and the same carry-over on several devices merges to
// one entry.
const upgradeAddedAtMs = 1

// migrateDevicesListTx fills the user's devices list once, from what the
// credential model held: a device is one of the user's devices when it holds
// a credential here with any grant on, or is a device of this computer's
// iCloud account, or when this computer holds a working credential for it.
// A Tailscale-introduced device without a grant is not one; the tailnet adds
// it again by its account when it qualifies.
func migrateDevicesListTx(tx *sql.Tx, hasPaired bool) error {
	entries := map[string]DeviceRow{}
	add := func(key, name, kind string) {
		if !isDeviceKey(key) {
			return
		}
		e, ok := entries[key]
		if !ok {
			e = DeviceRow{Key: key, AddedVia: "upgrade", StateAtMs: upgradeAddedAtMs}
		}
		if e.Name == "" && !genericPairedLabel(name) {
			e.Name = strings.TrimSpace(name)
		}
		if e.Kind == "" {
			e.Kind = strings.ToLower(strings.TrimSpace(kind))
		}
		if e.Name != "" || e.Kind != "" {
			e.InfoAtMs = upgradeAddedAtMs
		}
		entries[key] = e
	}

	if hasPaired {
		paired, err := tx.Query(`
			SELECT link_endpoint, label FROM paired_devices
			WHERE link_endpoint != ''
			  AND (screen_view != 0 OR desktop_control != 0 OR remote_exec != 0 OR kind = 'icloud')
		`)
		if err != nil {
			return err
		}
		for paired.Next() {
			var endpoint, label string
			if err := paired.Scan(&endpoint, &label); err != nil {
				paired.Close()
				return err
			}
			add(strings.ToLower(strings.TrimSpace(endpoint)), label, "")
		}
		if err := paired.Close(); err != nil {
			return err
		}
	}

	peers, err := tx.Query(`
		SELECT label, source, node_card_json, access_token, auth_failed FROM peer_nodes
	`)
	if err != nil {
		return err
	}
	for peers.Next() {
		var label, source, cardJSON, token string
		var authFailed int
		if err := peers.Scan(&label, &source, &cardJSON, &token, &authFailed); err != nil {
			peers.Close()
			return err
		}
		var rec upgradeHostRecord
		_ = json.Unmarshal([]byte(cardJSON), &rec)
		tailnet := strings.EqualFold(strings.TrimSpace(rec.Source), "tailscale")
		working := strings.TrimSpace(token) != "" && authFailed == 0 && !tailnet
		if source != "icloud" && !working {
			continue
		}
		kind := ""
		if rec.Card != nil {
			kind = rec.Card.Platform
		}
		add(rec.deviceKey(), label, kind)
	}
	if err := peers.Close(); err != nil {
		return err
	}

	for _, e := range entries {
		if err := upsertDeviceTx(tx, e); err != nil {
			return err
		}
	}
	return nil
}
