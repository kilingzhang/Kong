package resourcediag

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	serverLogLimit     = 4 << 20
	uiLogLimit         = 512 << 10
	protectionLogLimit = 512 << 10
	maxLogAge          = 7 * 24 * time.Hour
)

var fileMu sync.Mutex

var resourceLogNames = [...]string{"server.previous.jsonl", "server.jsonl", "ui.previous.jsonl", "ui.jsonl", "protection.previous.jsonl", "protection.jsonl", heapProfileName}

// Files returns only the bounded resource logs eligible for diagnostic export.
func Files(stateDir string) []string {
	var paths []string
	visitLogs(stateDir, func(root *os.Root, name string, info os.FileInfo) {
		if time.Since(info.ModTime()) <= maxLogAge {
			paths = append(paths, filepath.Join(root.Name(), name))
		}
	})
	return paths
}

// Usage measures known resource logs on disk, including expired logs.
func Usage(stateDir string) (bytes int64, count int) {
	visitLogs(stateDir, func(_ *os.Root, _ string, info os.FileInfo) {
		bytes += info.Size()
		count++
	})
	return bytes, count
}

// Clear removes known resource logs on disk, including expired logs.
func Clear(stateDir string) int {
	fileMu.Lock()
	defer fileMu.Unlock()
	removed := 0
	visitLogs(stateDir, func(root *os.Root, name string, _ os.FileInfo) {
		if root.Remove(name) == nil {
			removed++
		}
	})
	return removed
}

func visitLogs(stateDir string, visit func(*os.Root, string, os.FileInfo)) {
	root, err := openLogDirectory(stateDir)
	if err != nil {
		return
	}
	defer root.Close()
	for _, name := range resourceLogNames {
		if info, err := root.Lstat(name); err == nil && info.Mode().IsRegular() {
			visit(root, name, info)
		}
	}
}

func makeLogDirectory(stateDir string) (*os.Root, error) {
	if stateDir == "" {
		return nil, os.ErrInvalid
	}
	if err := os.MkdirAll(filepath.Join(stateDir, "resource-diagnostics"), 0o700); err != nil {
		return nil, err
	}
	return openLogDirectory(stateDir)
}

func openLogDirectory(stateDir string) (*os.Root, error) {
	if stateDir == "" {
		return nil, os.ErrInvalid
	}
	dir := filepath.Join(stateDir, "resource-diagnostics")
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, os.ErrInvalid
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	if actual, err := root.Stat("."); err != nil || !os.SameFile(info, actual) {
		_ = root.Close()
		return nil, errors.New("resource diagnostics directory changed while opening")
	}
	return root, nil
}

// AppendUI writes one metadata-only UI queue observation outside the main thread.
func AppendUI(stateDir string, record any) error {
	b, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return appendBatch(stateDir, "ui", append(b, '\n'), uiLogLimit)
}

func appendBatch(stateDir, name string, data []byte, limit int64) error {
	if stateDir == "" || int64(len(data)) > limit {
		return errors.New("invalid resource diagnostics destination or batch size")
	}
	fileMu.Lock()
	defer fileMu.Unlock()
	root, err := makeLogDirectory(stateDir)
	if err != nil {
		return err
	}
	defer root.Close()
	filename := name + ".jsonl"
	info, err := root.Lstat(filename)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if info != nil {
		if !info.Mode().IsRegular() {
			return errors.New("resource log is not a regular file")
		}
		last := info.ModTime().UTC()
		now := time.Now().UTC()
		if info.Size()+int64(len(data)) > limit || last.Year() != now.Year() || last.YearDay() != now.YearDay() {
			if err := root.Rename(filename, name+".previous.jsonl"); err != nil {
				return err
			}
		}
	}
	f, err := root.OpenFile(filename, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
}

func appendProtectionLog(stateDir string, records []byte) error {
	for len(records) > protectionLogLimit {
		end := bytes.LastIndexByte(records[:protectionLogLimit], '\n') + 1
		if end == 0 {
			return errors.New("oversize resource protection record")
		}
		if err := appendBatch(stateDir, "protection", records[:end], protectionLogLimit); err != nil {
			return err
		}
		records = records[end:]
	}
	return appendBatch(stateDir, "protection", records, protectionLogLimit)
}
