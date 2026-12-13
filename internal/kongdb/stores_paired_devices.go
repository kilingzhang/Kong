//go:build !ios && !android

package kongdb

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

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
	// DeletePairedDevice trims the id, so store it trimmed too; otherwise a
	// padded id would name a pairing that can never be revoked by id.
	r.ID = strings.TrimSpace(r.ID)
	r.DeviceID = strings.TrimSpace(r.DeviceID)
	r.LinkEndpoint = strings.TrimSpace(r.LinkEndpoint)
	if r.Kind != "icloud" {
		r.TokenPlaintext = ""
	} else if r.DeviceID != "" {
		// A per-device iCloud credential is bound by its proof key and does
		// not need the shared secret stored in plaintext.
		r.TokenPlaintext = ""
	} else {
		r.PairingDeviceKey = ""
	}
	_, err := tx.Exec(`
		INSERT INTO paired_devices (
			id, token_sha256, token_plaintext, kind, device_id, pairing_device_key, label,
			screen_view, desktop_control, remote_exec, authz_version, created_at_ms, last_seen_at_ms,
			link_endpoint
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			token_sha256 = excluded.token_sha256,
			token_plaintext = excluded.token_plaintext,
			kind = excluded.kind,
			device_id = excluded.device_id,
			pairing_device_key = excluded.pairing_device_key,
			label = excluded.label,
			screen_view = excluded.screen_view,
			desktop_control = excluded.desktop_control,
			remote_exec = excluded.remote_exec,
			authz_version = excluded.authz_version,
			last_seen_at_ms = excluded.last_seen_at_ms,
			link_endpoint = COALESCE(NULLIF(excluded.link_endpoint, ''), paired_devices.link_endpoint)
	`,
		r.ID, r.TokenSHA256, r.TokenPlaintext, r.Kind, r.DeviceID, r.PairingDeviceKey, r.Label,
		boolToInt(r.ScreenView), boolToInt(r.DesktopControl), boolToInt(r.RemoteExec), r.AuthzVersion,
		r.CreatedAtMs, r.LastSeenAtMs, r.LinkEndpoint,
	)
	return err
}

func (db *DB) ListPairedDevices() ([]PairedDeviceRow, error) {
	if db == nil || db.core == nil {
		return nil, errors.New("kongdb: nil database handle")
	}
	rows, err := db.core.sqlDB.Query(`
		SELECT id, token_sha256, token_plaintext, kind, device_id, pairing_device_key, label,
		       screen_view, desktop_control, remote_exec, authz_version, created_at_ms, last_seen_at_ms,
		       link_endpoint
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
		var sv, dc, re int
		if err := rows.Scan(
			&r.ID, &r.TokenSHA256, &r.TokenPlaintext, &r.Kind, &r.DeviceID, &r.PairingDeviceKey, &r.Label,
			&sv, &dc, &re, &r.AuthzVersion, &r.CreatedAtMs, &r.LastSeenAtMs, &r.LinkEndpoint,
		); err != nil {
			return nil, err
		}
		r.ScreenView = sv != 0
		r.DesktopControl = dc != 0
		r.RemoteExec = re != 0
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
