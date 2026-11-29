//go:build !ios && !android

package daemonctl

import (
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	maxServerLogBytes      = 8 << 20
	maxServerLogFiles      = 5
	maxServerLogTotalBytes = 40 << 20
)

// rotateServerLog bounds the daemon log across server restarts. The running
// server holds the active file descriptor, so rotation happens before a new
// process is spawned; a single long-running server can still reach the file
// cap until the next restart.
func rotateServerLog(activePath string) {
	RotateServerLogWithLimits(activePath, maxServerLogBytes, maxServerLogFiles, maxServerLogTotalBytes)
}

func RotateServerLogWithLimits(activePath string, maxFileBytes int64, maxFiles int, maxTotalBytes int64) {
	info, err := os.Stat(activePath)
	if err != nil || info.Size() < maxFileBytes || info.Size() == 0 {
		return
	}
	rotated := fmt.Sprintf("%s-%d.log", strings.TrimSuffix(activePath, ".log"), time.Now().UnixNano())
	if err := os.Rename(activePath, rotated); err != nil {
		return
	}
	if err := gzipServerLog(rotated, rotated+".gz"); err == nil {
		_ = os.Remove(rotated)
	}
	pruneServerLogs(filepath.Dir(activePath), activePath, maxFiles, maxTotalBytes)
}

func gzipServerLog(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	writer := gzip.NewWriter(out)
	if _, err := io.Copy(writer, in); err != nil {
		_ = writer.Close()
		_ = out.Close()
		return err
	}
	if err := writer.Close(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func pruneServerLogs(dir, activePath string, maxFiles int, maxTotalBytes int64) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type logFile struct {
		path    string
		size    int64
		modTime time.Time
	}
	var files []logFile
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".log") && !strings.HasSuffix(name, ".log.gz") {
			continue
		}
		path := filepath.Join(dir, name)
		if path == activePath {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		files = append(files, logFile{path: path, size: info.Size(), modTime: info.ModTime()})
	}
	sort.Slice(files, func(i, j int) bool {
		return files[i].modTime.After(files[j].modTime)
	})
	total := int64(0)
	for i, file := range files {
		if i >= maxFiles {
			_ = os.Remove(file.path)
			continue
		}
		total += file.size
		if total > maxTotalBytes {
			_ = os.Remove(file.path)
			total -= file.size
		}
	}
}
