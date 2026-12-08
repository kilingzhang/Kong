//go:build !ios && !android

package kongd

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
	"time"

	"kong/internal/kongdb"
	"kong/internal/pathfmt"
)

func ensureNodeIdentity(db *kongdb.DB) (kongdb.NodeIdentity, error) {
	nowMs := time.Now().UnixMilli()
	row, exists, err := db.GetNodeIdentity()
	if err != nil {
		return kongdb.NodeIdentity{}, err
	}
	changed := !exists
	if !isValidHostID(row.HostID) {
		row.HostID = "hostid:" + randomHex(16)
		changed = true
	}
	if decoded, dErr := hex.DecodeString(strings.ToLower(strings.TrimSpace(row.IrohSecretHex))); dErr != nil || len(decoded) != 32 {
		var seed [32]byte
		if _, rErr := rand.Read(seed[:]); rErr != nil {
			return kongdb.NodeIdentity{}, rErr
		}
		row.IrohSecretHex = hex.EncodeToString(seed[:])
		changed = true
	} else {
		row.IrohSecretHex = strings.ToLower(strings.TrimSpace(row.IrohSecretHex))
	}

	if row.CreatedAtMs <= 0 {
		row.CreatedAtMs = nowMs
		changed = true
	}
	if changed {
		row.UpdatedAtMs = nowMs
		if err := db.UpsertNodeIdentity(row); err != nil {
			return kongdb.NodeIdentity{}, err
		}
	}
	return row, nil
}

func isValidHostID(id string) bool {
	if !strings.HasPrefix(id, "hostid:") {
		return false
	}
	rest := strings.TrimPrefix(id, "hostid:")
	if len(rest) < 16 || len(rest) > 64 {
		return false
	}
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// LocalHostID reads the persisted local node HostID from <stateDir>/kong.db
// without creating a new database or mutating state.
func LocalHostID(stateDir string) (string, bool) {
	if strings.TrimSpace(stateDir) == "" {
		resolved, err := pathfmt.DefaultStateDir()
		if err != nil {
			return "", false
		}
		stateDir = resolved
	}
	db, exists, err := kongdb.OpenExistingStateDir(stateDir)
	if err != nil || !exists {
		return "", false
	}
	defer func() { _ = db.Close() }()
	row, ok, err := db.GetNodeIdentity()
	if err != nil || !ok {
		return "", false
	}
	hid := strings.TrimSpace(row.HostID)
	return hid, hid != ""
}
