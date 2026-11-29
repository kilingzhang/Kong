//go:build !ios && !android

package kongd

import (
	"strings"

	"kong/internal/daemonctl"
	"kong/internal/kongdb"
	"kong/internal/transport/meshconn"
)

func init() {
	daemonctl.ServerDomainIDFunc = ServerDomainID
	daemonctl.ExistingHostIDLookup = func(stateDir string) string {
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
	meshconn.ClientIrohSecretDBLookup = func(dir string) (string, bool) {
		if db, exists, err := kongdb.OpenExistingStateDir(dir); err == nil && exists {
			defer db.Close()
			if row, ok, gErr := db.GetNodeIdentity(); gErr == nil && ok {
				return row.IrohSecretHex, true
			}
		}
		return "", false
	}
}
