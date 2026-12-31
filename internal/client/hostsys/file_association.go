package hostsys

import (
	"errors"
	"strings"
	"time"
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

// settledDefaultApp reads the default app until it is Kong or wait has passed,
// and returns the last reading.
func settledDefaultApp(ext string, inspect func(string) (FileAssociationInfo, error), wait, step time.Duration) (FileAssociationInfo, error) {
	deadline := time.Now().Add(wait)
	for {
		info, err := inspect(ext)
		if err != nil || info.IsKongDefault || !time.Now().Before(deadline) {
			return info, err
		}
		time.Sleep(step)
	}
}
