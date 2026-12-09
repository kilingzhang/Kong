//go:build !ios && !android

package services

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"kong/internal/agentproto"
)

type serviceStore struct {
	root string
}

func newServiceStore(stateDir string) *serviceStore {
	root := strings.TrimSpace(stateDir)
	if root == "" {
		root = os.TempDir()
	}
	return &serviceStore{root: filepath.Join(root, "session-services")}
}

func (s *serviceStore) sessionDir(sessionID string) string {
	return filepath.Join(s.root, safeSegment(sessionID))
}

func (s *serviceStore) recordPath(sessionID, serviceID string) string {
	return filepath.Join(s.sessionDir(sessionID), safeSegment(serviceID)+".json")
}

func (s *serviceStore) logPath(sessionID, serviceID string) string {
	return filepath.Join(s.sessionDir(sessionID), safeSegment(serviceID)+".log")
}

func (s *serviceStore) openLog(sessionID, serviceID string, _ time.Time) (string, *os.File, error) {
	dir := s.sessionDir(sessionID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", nil, err
	}
	path := s.logPath(sessionID, serviceID)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return "", nil, err
	}
	return path, file, nil
}

func (s *serviceStore) save(record agentproto.SessionService) error {
	dir := s.sessionDir(record.SessionID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	path := s.recordPath(record.SessionID, record.ID)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (s *serviceStore) remove(sessionID, serviceID string) error {
	var firstErr error
	for _, path := range []string{s.recordPath(sessionID, serviceID), s.logPath(sessionID, serviceID)} {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (s *serviceStore) removeSession(sessionID string) error {
	err := os.RemoveAll(s.sessionDir(sessionID))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func (s *serviceStore) loadAll() ([]agentproto.SessionService, error) {
	var out []agentproto.SessionService
	err := filepath.WalkDir(s.root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		if filepath.Ext(path) != ".json" || strings.HasSuffix(path, ".tmp") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		var record agentproto.SessionService
		if json.Unmarshal(raw, &record) != nil || record.ID == "" || record.SessionID == "" {
			return nil
		}
		out = append(out, record)
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return out, err
}

func safeSegment(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "unknown"
	}
	var b strings.Builder
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
		if b.Len() >= 128 {
			break
		}
	}
	out := b.String()
	if out == "" || out == "." || out == ".." {
		return "unknown"
	}
	return out
}
