//go:build !ios && !android

package kongd

import (
	"strings"

	"kong/internal/daemonctl"
	"kong/internal/kongdb"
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
}
