package previewfmt

import (
	"path/filepath"
	"strings"
)

func IsJSONLExt(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jsonl", ".ndjson":
		return true
	}
	return false
}

func IsNotebookExt(path string) bool {
	return strings.EqualFold(filepath.Ext(path), ".ipynb")
}

func IsPatchExt(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".diff", ".patch", ".rej":
		return true
	}
	return false
}

func IsSQLitePath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".db", ".sqlite", ".sqlite3", ".db3":
		return true
	}
	return false
}

func IsPlistPath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".plist", ".entitlements":
		return true
	}
	return false
}

func IsConfigExt(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".json", ".jsonc", ".yaml", ".yml", ".toml":
		return true
	}
	return false
}

func IsEnvPath(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	if base == ".env" || strings.HasPrefix(base, ".env.") {
		return true
	}
	return strings.HasSuffix(base, ".env")
}
