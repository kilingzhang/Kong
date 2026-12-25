//go:build !ios && !android

package clientcache

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"kong/internal/agentproto"
)

type sqliteStore struct {
	mu      sync.Mutex
	db      *sql.DB
	closed  bool
	maxSess int
	maxByte int64
}

// Open opens (creating if absent) the single-file SQLite client mirror cache.
func Open(path string) (Store, error) {
	return OpenWithLimits(path, MaxCachedSessions, MaxCachedBytes)
}

// OpenWithLimits opens the cache with limits of its own, so that a test
// reaches them.
func OpenWithLimits(path string, maxSessions int, maxBytes int64) (Store, error) {
	p := strings.TrimSpace(path)
	if p == "" {
		return nil, errors.New("clientcache: path is empty")
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return nil, err
	}
	dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(3000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)", p)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if _, err := db.Exec(clientCacheDDL); err != nil {
		_ = db.Close()
		return nil, err
	}
	if maxSessions <= 0 {
		maxSessions = MaxCachedSessions
	}
	if maxBytes <= 0 {
		maxBytes = MaxCachedBytes
	}
	return &sqliteStore{
		db:      db,
		maxSess: maxSessions,
		maxByte: maxBytes,
	}, nil
}

func (s *sqliteStore) LoadNodeIndexes() ([]CachedNodeIndex, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return nil, nil
	}
	rows, err := s.db.Query(sqlSelectNodeIndexes)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CachedNodeIndex
	for rows.Next() {
		var entry CachedNodeIndex
		var blob []byte
		if err := rows.Scan(&entry.NodeID, &entry.InstanceID, &entry.Revision, &blob, &entry.UpdatedAtMs); err != nil {
			continue
		}
		if err := unmarshalZstd(blob, &entry.AgentIndex); err != nil {
			continue
		}
		out = append(out, entry)
	}
	return out, rows.Err()
}

func (s *sqliteStore) SaveNodeIndex(entry CachedNodeIndex) error {
	id, instanceID, blob, now, ok, err := prepareNodeIndexSave(entry)
	if !ok || err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return nil
	}
	_, err = s.db.Exec(sqlUpsertNodeIndex, id, instanceID, entry.Revision, blob, now)
	return err
}

func (s *sqliteStore) DeleteNodeIndex(nodeID string) error {
	id := strings.TrimSpace(nodeID)
	if id == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return nil
	}
	if _, err := s.db.Exec(sqlDeleteNodeIndex, id); err != nil {
		return err
	}
	if _, err := s.db.Exec(sqlDeleteNodeIssues, id); err != nil {
		return err
	}
	_, err := s.db.Exec(sqlDeleteNodeSessions, id)
	return err
}

func (s *sqliteStore) LoadNodeIssues() (map[string][]agentproto.IssueSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return nil, nil
	}
	rows, err := s.db.Query(sqlSelectNodeIssues)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]agentproto.IssueSummary{}
	for rows.Next() {
		var id string
		var blob []byte
		var all []agentproto.IssueSummary
		if rows.Scan(&id, &blob) == nil && unmarshalZstd(blob, &all) == nil {
			out[id] = all
		}
	}
	return out, rows.Err()
}

func (s *sqliteStore) SaveNodeIssues(nodeID string, all []agentproto.IssueSummary) error {
	id, blob, ok, err := prepareNodeIssuesSave(nodeID, all)
	if !ok || err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return nil
	}
	_, err = s.db.Exec(sqlUpsertNodeIssues, id, blob)
	return err
}

func (s *sqliteStore) LoadSession(sessionID string) (CachedSessionHydrate, bool, error) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return CachedSessionHydrate{}, false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return CachedSessionHydrate{}, false, nil
	}
	var entry CachedSessionHydrate
	var blob []byte
	err := s.db.QueryRow(sqlSelectSessionHydrate, sid).Scan(&entry.SessionID, &entry.ServerID, &entry.InstanceID, &entry.LastSeq, &entry.UpdatedAtMs, &blob)
	if errors.Is(err, sql.ErrNoRows) {
		return CachedSessionHydrate{}, false, nil
	}
	if err != nil {
		return CachedSessionHydrate{}, false, err
	}
	if err := unmarshalZstd(blob, &entry.Hydrate); err != nil {
		_, _ = s.db.Exec(sqlDeleteSessionHydrate, sid)
		return CachedSessionHydrate{}, false, nil
	}
	_, _ = s.db.Exec(sqlTouchSessionHydrate, time.Now().UnixMilli(), sid)
	return entry, true, nil
}

func (s *sqliteStore) SaveSession(entry CachedSessionHydrate) error {
	sid, serverID, instanceID, blob, updatedAt, now, ok, err := prepareSessionSave(entry)
	if !ok || err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return nil
	}
	if _, err := s.db.Exec(sqlUpsertSessionHydrate, sid, serverID, instanceID, entry.LastSeq, updatedAt, len(blob), now, blob); err != nil {
		return err
	}
	s.evictLRULocked()
	return nil
}

func (s *sqliteStore) evictLRULocked() {
	var count int
	var totalBytes int64
	if err := s.db.QueryRow(sqlSessionHydratesStats).Scan(&count, &totalBytes); err != nil {
		return
	}
	if count <= s.maxSess && totalBytes <= s.maxByte {
		return
	}
	rows, err := s.db.Query(sqlSelectSessionLRU)
	if err != nil {
		return
	}
	var toDelete []string
	for rows.Next() && (count > s.maxSess || totalBytes > s.maxByte) {
		var id string
		var sz int64
		if err := rows.Scan(&id, &sz); err != nil {
			break
		}
		toDelete = append(toDelete, id)
		count--
		totalBytes -= sz
	}
	_ = rows.Close()
	for _, id := range toDelete {
		_, _ = s.db.Exec(sqlDeleteSessionHydrate, id)
	}
}

func (s *sqliteStore) DeleteSession(sessionID string) error {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return nil
	}
	_, err := s.db.Exec(sqlDeleteSessionHydrate, sid)
	return err
}

func (s *sqliteStore) KeepSessions(serverID string, keep map[string]bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return nil
	}
	rows, err := s.db.Query(sqlSelectNodeSessions, strings.TrimSpace(serverID))
	if err != nil {
		return err
	}
	var gone []string
	for rows.Next() {
		var sid string
		if err := rows.Scan(&sid); err == nil && !keep[sid] {
			gone = append(gone, sid)
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, sid := range gone {
		if _, err := s.db.Exec(sqlDeleteSessionHydrate, sid); err != nil {
			return err
		}
	}
	return nil
}

func (s *sqliteStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}
