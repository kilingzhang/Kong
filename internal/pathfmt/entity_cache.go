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

// DisplayHostLabel trims a leading "kong-" prefix when rendering host labels.
func DisplayHostLabel(label string) string {
	label = strings.TrimSpace(label)
	const prefix = "kong-"
	if len(label) > len(prefix) && strings.EqualFold(label[:len(prefix)], prefix) {
		if trimmed := strings.TrimSpace(label[len(prefix):]); trimmed != "" {
			return trimmed
		}
	}
	return label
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
