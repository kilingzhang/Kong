// Package kongdb implements the unified SQLite store (<StateDir>/kong.db).
// Active spec: docs/specs/mesh-and-store.md
package kongdb

import (
	"path/filepath"
	"strings"
)

// ResolveDBPath maps a StateDir, explicit .db path, or nested service directory
// (such as <StateDir>/servers/<hash>, <StateDir>/extensions-data/overlays,
// <StateDir>/worktrees, or <StateDir>/<file>.json) to <StateDir>/kong.db.
func ResolveDBPath(pathOrDir string) string {
	raw := strings.TrimSpace(pathOrDir)
	if raw == "" {
		return ""
	}
	clean := filepath.Clean(raw)
	if strings.HasSuffix(strings.ToLower(clean), ".db") {
		return clean
	}
	if strings.HasSuffix(strings.ToLower(clean), ".json") || strings.HasSuffix(strings.ToLower(clean), ".toml") {
		clean = filepath.Dir(clean)
	}
	// Unwind known nested directories under <StateDir>.
	if filepath.Base(clean) == "overlays" && filepath.Base(filepath.Dir(clean)) == "extensions-data" {
		clean = filepath.Dir(filepath.Dir(clean))
	} else if filepath.Base(filepath.Dir(clean)) == "servers" {
		clean = filepath.Dir(filepath.Dir(clean))
	} else if filepath.Base(clean) == "worktrees" || filepath.Base(clean) == "device" {
		clean = filepath.Dir(clean)
	}
	return filepath.Join(clean, FileName)
}
