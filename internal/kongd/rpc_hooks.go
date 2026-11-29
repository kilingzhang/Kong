//go:build !ios && !android

package kongd

import (
	"strings"

	"kong/internal/kongdb"
	"kong/internal/kongrpc"
)

func init() {
	kongrpc.ServerDomainIDFunc = ServerDomainID
	kongrpc.ExistingHostIDLookup = func(stateDir string) string {
		if db, exists, err := kongdb.OpenExistingStateDir(stateDir); err == nil && exists {
			defer db.Close()
			if row, ok, gErr := db.GetNodeIdentity(); gErr == nil && ok {
				id := strings.TrimSpace(row.HostID)
				if isValidHostID(id) {
					return id
				}
			}
		}
		return ""
	}
	kongrpc.ClientIrohSecretDBLookup = func(dir string) (string, bool) {
		if db, exists, err := kongdb.OpenExistingStateDir(dir); err == nil && exists {
			defer db.Close()
			if row, ok, gErr := db.GetNodeIdentity(); gErr == nil && ok {
				return row.IrohSecretHex, true
			}
		}
		return "", false
	}
}
