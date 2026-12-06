package pathfmt

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	// LocalServerID identifies the active local server in client entity namespaces.
	LocalServerID = "local"

	FilePreviewMaxCacheSize       = 2048
	FilePreviewMaxRemoteVideoSize = 128 * 1024 * 1024
	RemoteMediaCacheMaxBytes      = 256 * 1024 * 1024
	RemoteMediaCacheMaxFiles      = 24
)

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

// CappedMediaWriter copies streamed remote media while enforcing Limit.
type CappedMediaWriter struct {
	Dst     io.Writer
	written int64
	Limit   int64
}

func (w *CappedMediaWriter) Write(p []byte) (int, error) {
	if w.written+int64(len(p)) > w.Limit {
		return 0, fmt.Errorf("remote file exceeds %d MiB limit", w.Limit>>20)
	}
	n, err := w.Dst.Write(p)
	w.written += int64(n)
	return n, err
}

// PruneRemoteMediaCache evicts oldest cached remote media files beyond maxBytes or maxFiles.
func PruneRemoteMediaCache(cacheDir, keepPath string, maxBytes int64, maxFiles int) {
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		return
	}
	type cacheItem struct {
		path    string
		size    int64
		modTime time.Time
	}
	var items []cacheItem
	var total int64
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasSuffix(name, ".part") {
			continue
		}
		info, iErr := entry.Info()
		if iErr != nil {
			continue
		}
		full := filepath.Join(cacheDir, name)
		items = append(items, cacheItem{
			path:    full,
			size:    info.Size(),
			modTime: info.ModTime(),
		})
		total += info.Size()
	}
	if len(items) <= maxFiles && total <= maxBytes {
		return
	}
	slices.SortFunc(items, func(a, b cacheItem) int {
		if a.modTime.Before(b.modTime) {
			return -1
		}
		if a.modTime.After(b.modTime) {
			return 1
		}
		return strings.Compare(a.path, b.path)
	})
	remaining := len(items)
	for _, item := range items {
		if remaining <= maxFiles && total <= maxBytes {
			break
		}
		if item.path == keepPath {
			continue
		}
		if os.Remove(item.path) == nil {
			total -= item.size
			remaining--
		}
	}
}
