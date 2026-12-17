package previewfmt

import "strings"

func pathBase(p string) string {
	clean := strings.TrimRight(strings.TrimSpace(p), "/\\")
	if idx := strings.LastIndexAny(clean, "/\\"); idx >= 0 {
		return clean[idx+1:]
	}
	return clean
}

func pathExt(p string) string {
	base := pathBase(p)
	if dot := strings.LastIndexByte(base, '.'); dot >= 0 {
		return base[dot:]
	}
	return ""
}

func IsJSONLExt(path string) bool {
	switch strings.ToLower(pathExt(path)) {
	case ".jsonl", ".ndjson":
		return true
	}
	return false
}

func IsNotebookExt(path string) bool {
	return strings.EqualFold(pathExt(path), ".ipynb")
}

func IsPatchExt(path string) bool {
	switch strings.ToLower(pathExt(path)) {
	case ".diff", ".patch", ".rej":
		return true
	}
	return false
}

func IsSQLitePath(path string) bool {
	switch strings.ToLower(pathExt(path)) {
	case ".db", ".sqlite", ".sqlite3", ".db3":
		return true
	}
	return false
}

func IsPlistPath(path string) bool {
	switch strings.ToLower(pathExt(path)) {
	case ".plist", ".entitlements":
		return true
	}
	return false
}

func IsConfigExt(path string) bool {
	switch strings.ToLower(pathExt(path)) {
	case ".json", ".jsonc", ".yaml", ".yml", ".toml":
		return true
	}
	return false
}

func IsEnvPath(path string) bool {
	base := strings.ToLower(pathBase(path))
	if base == ".env" || strings.HasPrefix(base, ".env.") {
		return true
	}
	return strings.HasSuffix(base, ".env")
}
