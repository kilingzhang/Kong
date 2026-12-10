package hostsys

import (
	"errors"
	"strings"
)

// FileAssociationInfo describes the macOS LaunchServices default opener state
// for a filename extension.
type FileAssociationInfo struct {
	Extension       string
	UTI             string
	DefaultAppName  string
	DefaultBundleID string
	IsKongDefault   bool
	CanSetDefault   bool
}

// NormalizeFileExtension cleans an extension string (e.g. ".MD" -> "md") and
// rejects empty or path-containing inputs.
func NormalizeFileExtension(raw string) (string, error) {
	ext := strings.TrimSpace(raw)
	ext = strings.TrimPrefix(ext, "*")
	ext = strings.TrimPrefix(ext, ".")
	ext = strings.TrimSpace(ext)
	ext = strings.ToLower(ext)
	if ext == "" || strings.ContainsAny(ext, "/\\ \t\r\n:") {
		return "", errors.New("invalid file extension")
	}
	return ext, nil
}
