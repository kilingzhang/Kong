//go:build !ios && !android

package kongd

import (
	"os"
	"path/filepath"
	"strings"
)

func loadOrCreateHostID(stateDir string) (string, error) {
	path := filepath.Join(stateDir, "host_id")
	if raw, err := os.ReadFile(path); err == nil {
		if id := strings.TrimSpace(string(raw)); isValidHostID(id) {
			return id, nil
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}
	id := "hostid:" + randomHex(16)
	if err := writeFileAtomic(path, []byte(id+"\n"), 0600); err != nil {
		return "", err
	}
	return id, nil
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
