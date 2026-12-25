package pathfmt

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// LocalServerID identifies the active local server in client entity namespaces.
	LocalServerID = "local"

	FilePreviewMaxCacheSize       = 2048
	FilePreviewMaxRemoteVideoSize = 128 * 1024 * 1024
)

// MediaFile is a file of another computer that is shown from a copy on this
// device's disk.
type MediaFile struct {
	ServerID, Path string
	// Size and ModTime are those of the version wanted, and MaxBytes is the
	// most a copy may take.
	Size     int64
	ModTime  time.Time
	MaxBytes int64
	// FallbackExt ends the name of the copy when Path has no usable ending.
	FallbackExt string
	// Arrived, when set, is told how much of the copy there is.
	Arrived func(bytes int64)
}

// NormalizeServerID normalizes empty or "local" IDs to LocalServerID.
func NormalizeServerID(id string) string {
	s := strings.TrimSpace(id)
	if s == "" || strings.EqualFold(s, LocalServerID) {
		return LocalServerID
	}
	return s
}

// FirstNonEmptyString returns the first trimmed non-empty string in values.
func FirstNonEmptyString(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// DisplayHostLabel trims every leading "kong-" prefix when rendering host
// labels.
func DisplayHostLabel(label string) string {
	label = strings.TrimSpace(label)
	const prefix = "kong-"
	for len(label) > len(prefix) && strings.EqualFold(label[:len(prefix)], prefix) {
		trimmed := strings.TrimSpace(label[len(prefix):])
		if trimmed == "" {
			break
		}
		label = trimmed
	}
	return label
}

// IsRawHostLabel reports whether label is a machine identifier rather than a
// human-readable device name.
func IsRawHostLabel(label string) bool {
	l := strings.ToLower(strings.TrimSpace(label))
	for _, prefix := range []string{"hostid:", "host:", "icloud:", "paired:", "kongd-peer:"} {
		if strings.HasPrefix(l, prefix) {
			return true
		}
	}
	return false
}

// IsGenericHostLabel reports whether label is an internal placeholder rather
// than a human-readable device name.
func IsGenericHostLabel(label string) bool {
	raw := strings.ToLower(strings.TrimSpace(label))
	switch raw {
	case "", "kong", "kong.app", "kong desktop", "kong mobile", "kong-desktop", "kong-mobile", "kong-cli",
		"kong-update", "kong-stop", "kong-activation", "kongd-remote-driver",
		"icloud mesh", "localhost", "local", "this device", "this machine":
		return true
	}
	return IsRawHostLabel(raw)
}

// DisplayDeviceLabel returns label only when it is a real device name.
func DisplayDeviceLabel(label string) string {
	if IsGenericHostLabel(label) {
		return ""
	}
	label = DisplayHostLabel(label)
	if IsGenericHostLabel(label) {
		return ""
	}
	return label
}

// FirstDisplayHostLabel returns the first real device name, skipping blank
// placeholders and raw machine identifiers and stripping leading "kong-" prefixes.
func FirstDisplayHostLabel(values ...string) string {
	for _, value := range values {
		if label := DisplayDeviceLabel(value); label != "" {
			return label
		}
	}
	return ""
}

// QualifyServerEntityID namespaces remote project/session/terminal IDs as
// `@<serverID>/<rawID>` while keeping `"local"` IDs unprefixed.
func QualifyServerEntityID(serverID, rawID string) string {
	sid := NormalizeServerID(serverID)
	rid := strings.TrimSpace(rawID)
	if rid == "" || sid == LocalServerID {
		return rid
	}
	prefix := "@" + sid + "/"
	if strings.HasPrefix(rid, prefix) {
		return rid
	}
	if existingSID, inner := SplitServerEntityID(rid); existingSID != LocalServerID && inner != "" {
		return "@" + sid + "/" + inner
	}
	return prefix + rid
}

// SplitServerEntityID splits `@<serverID>/<rawID>` into `(serverID, rawID)`.
func SplitServerEntityID(qualified string) (serverID, rawID string) {
	s := strings.TrimSpace(qualified)
	if !strings.HasPrefix(s, "@") {
		return LocalServerID, s
	}
	slash := strings.IndexByte(s, '/')
	if slash <= 1 || slash >= len(s)-1 {
		return LocalServerID, s
	}
	return NormalizeServerID(s[1:slash]), s[slash+1:]
}

// FileExistsOnDisk reports whether absPath exists on disk and is a regular file.
func FileExistsOnDisk(path string) bool {
	if path == "" || !filepath.IsAbs(path) {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
