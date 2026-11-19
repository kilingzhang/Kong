package main

import (
	"path/filepath"
	"strings"
)

func isJSONLPreviewExt(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jsonl", ".ndjson":
		return true
	}
	return false
}

func isNotebookPreviewExt(path string) bool {
	return strings.EqualFold(filepath.Ext(path), ".ipynb")
}

func isPatchPreviewExt(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".diff", ".patch", ".rej":
		return true
	}
	return false
}

func isSQLitePreviewPath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".db", ".sqlite", ".sqlite3", ".db3":
		return true
	}
	return false
}

func isPlistPreviewPath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".plist", ".entitlements":
		return true
	}
	return false
}

func isConfigPreviewExt(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".json", ".jsonc", ".yaml", ".yml", ".toml":
		return true
	}
	return false
}

func isEnvPreviewPath(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	if base == ".env" || strings.HasPrefix(base, ".env.") {
		return true
	}
	return strings.HasSuffix(base, ".env")
}
