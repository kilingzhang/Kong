//go:build ios && cgo

package clientcache

/*
#include <dlfcn.h>
#include <pthread.h>
#include <sqlite3.h>
#include <stdlib.h>

typedef struct {
	int (*open_v2)(const char *, sqlite3 **, int, const char *);
	int (*close)(sqlite3 *);
	int (*exec)(sqlite3 *, const char *, int (*)(void *, int, char **, char **), void *, char **);
	void (*free)(void *);
	int (*prepare_v2)(sqlite3 *, const char *, int, sqlite3_stmt **, const char **);
	int (*step)(sqlite3_stmt *);
	int (*finalize)(sqlite3_stmt *);
	int (*bind_text)(sqlite3_stmt *, int, const char *, int, void (*)(void *));
	int (*bind_int64)(sqlite3_stmt *, int, sqlite3_int64);
	int (*bind_blob)(sqlite3_stmt *, int, const void *, int, void (*)(void *));
	const unsigned char *(*column_text)(sqlite3_stmt *, int);
	sqlite3_int64 (*column_int64)(sqlite3_stmt *, int);
	const void *(*column_blob)(sqlite3_stmt *, int);
	int (*column_bytes)(sqlite3_stmt *, int);
	int ok;
} kc_sqlite_api;

static kc_sqlite_api kc_api;
static pthread_once_t kc_once = PTHREAD_ONCE_INIT;

static void kc_load_sqlite(void) {
	void *h = dlopen("/usr/lib/libsqlite3.dylib", RTLD_LAZY | RTLD_LOCAL);
	if (!h) return;
	kc_api.open_v2 = dlsym(h, "sqlite3_open_v2");
	kc_api.close = dlsym(h, "sqlite3_close");
	kc_api.exec = dlsym(h, "sqlite3_exec");
	kc_api.free = dlsym(h, "sqlite3_free");
	kc_api.prepare_v2 = dlsym(h, "sqlite3_prepare_v2");
	kc_api.step = dlsym(h, "sqlite3_step");
	kc_api.finalize = dlsym(h, "sqlite3_finalize");
	kc_api.bind_text = dlsym(h, "sqlite3_bind_text");
	kc_api.bind_int64 = dlsym(h, "sqlite3_bind_int64");
	kc_api.bind_blob = dlsym(h, "sqlite3_bind_blob");
	kc_api.column_text = dlsym(h, "sqlite3_column_text");
	kc_api.column_int64 = dlsym(h, "sqlite3_column_int64");
	kc_api.column_blob = dlsym(h, "sqlite3_column_blob");
	kc_api.column_bytes = dlsym(h, "sqlite3_column_bytes");
	kc_api.ok = kc_api.open_v2 && kc_api.close && kc_api.exec && kc_api.free &&
		kc_api.prepare_v2 && kc_api.step && kc_api.finalize &&
		kc_api.bind_text && kc_api.bind_int64 && kc_api.bind_blob &&
		kc_api.column_text && kc_api.column_int64 && kc_api.column_blob && kc_api.column_bytes;
}

static int kc_init(void) {
	pthread_once(&kc_once, kc_load_sqlite);
	return kc_api.ok;
}
static int kc_open_v2(const char *path, sqlite3 **db, int flags) {
	return kc_api.open_v2(path, db, flags, NULL);
}
static int kc_close(sqlite3 *db) { return kc_api.close(db); }
static int kc_exec(sqlite3 *db, const char *sql, char **errMsg) {
	return kc_api.exec(db, sql, NULL, NULL, errMsg);
}
static void kc_free(void *p) { kc_api.free(p); }
static int kc_prepare_v2(sqlite3 *db, const char *sql, sqlite3_stmt **stmt) {
	return kc_api.prepare_v2(db, sql, -1, stmt, NULL);
}
static int kc_step(sqlite3_stmt *stmt) { return kc_api.step(stmt); }
static int kc_finalize(sqlite3_stmt *stmt) { return kc_api.finalize(stmt); }
static int kc_bind_blob(sqlite3_stmt *stmt, int idx, const void *data, int n) {
	return kc_api.bind_blob(stmt, idx, data, n, SQLITE_TRANSIENT);
}
static int kc_bind_text(sqlite3_stmt *stmt, int idx, const char *s, int n) {
	return kc_api.bind_text(stmt, idx, s, n, SQLITE_TRANSIENT);
}
static int kc_bind_int64(sqlite3_stmt *stmt, int idx, sqlite3_int64 v) {
	return kc_api.bind_int64(stmt, idx, v);
}
static const unsigned char *kc_column_text(sqlite3_stmt *stmt, int col) {
	return kc_api.column_text(stmt, col);
}
static sqlite3_int64 kc_column_int64(sqlite3_stmt *stmt, int col) {
	return kc_api.column_int64(stmt, col);
}
static const void *kc_column_blob(sqlite3_stmt *stmt, int col) {
	return kc_api.column_blob(stmt, col);
}
static int kc_column_bytes(sqlite3_stmt *stmt, int col) {
	return kc_api.column_bytes(stmt, col);
}
*/
import "C"

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"

	"kong/internal/agentproto"
)

const iosCacheDDL = clientCachePragmas + clientCacheDDL

type iosSQLiteStore struct {
	mu      sync.Mutex
	db      *C.sqlite3
	closed  bool
	maxSess int
	maxByte int64
}

// Open opens (creating if absent) client-cache.db via Apple's system libsqlite3 on iOS.
func Open(path string) (Store, error) {
	if C.kc_init() == 0 {
		return nil, errors.New("clientcache: libsqlite3 unavailable")
	}
	p := strings.TrimSpace(path)
	if p == "" {
		return nil, errors.New("clientcache: path is empty")
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return nil, err
	}
	cp := C.CString(p)
	defer C.free(unsafe.Pointer(cp))
	var db *C.sqlite3
	if rc := C.kc_open_v2(cp, &db, C.SQLITE_OPEN_READWRITE|C.SQLITE_OPEN_CREATE|C.SQLITE_OPEN_FULLMUTEX); rc != C.SQLITE_OK {
		if db != nil {
			C.kc_close(db)
		}
		return nil, fmt.Errorf("clientcache: sqlite3_open_v2 rc=%d", int(rc))
	}
	s := &iosSQLiteStore{db: db, maxSess: MaxCachedSessions, maxByte: MaxCachedBytes}
	if err := s.execSQL(iosCacheDDL); err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

func (s *iosSQLiteStore) execSQL(query string) error {
	cq := C.CString(query)
	defer C.free(unsafe.Pointer(cq))
	var errMsg *C.char
	rc := C.kc_exec(s.db, cq, &errMsg)
	if errMsg != nil {
		defer C.kc_free(unsafe.Pointer(errMsg))
	}
	if rc != C.SQLITE_OK {
		if errMsg != nil {
			return errors.New(C.GoString(errMsg))
		}
		return fmt.Errorf("clientcache: sqlite3_exec rc=%d", int(rc))
	}
	return nil
}

func (s *iosSQLiteStore) prepare(query string) (*C.sqlite3_stmt, error) {
	cq := C.CString(query)
	defer C.free(unsafe.Pointer(cq))
	var stmt *C.sqlite3_stmt
	if rc := C.kc_prepare_v2(s.db, cq, &stmt); rc != C.SQLITE_OK {
		return nil, fmt.Errorf("clientcache: sqlite3_prepare_v2 rc=%d", int(rc))
	}
	return stmt, nil
}

func bindText(stmt *C.sqlite3_stmt, idx int, val string) {
	cs := C.CString(val)
	defer C.free(unsafe.Pointer(cs))
	C.kc_bind_text(stmt, C.int(idx), cs, C.int(len(val)))
}

func bindBlob(stmt *C.sqlite3_stmt, idx int, data []byte) {
	if len(data) == 0 {
		C.kc_bind_blob(stmt, C.int(idx), nil, 0)
		return
	}
	C.kc_bind_blob(stmt, C.int(idx), unsafe.Pointer(&data[0]), C.int(len(data)))
}

func colText(stmt *C.sqlite3_stmt, col int) string {
	ptr := C.kc_column_text(stmt, C.int(col))
	if ptr == nil {
		return ""
	}
	n := C.kc_column_bytes(stmt, C.int(col))
	return C.GoStringN((*C.char)(unsafe.Pointer(ptr)), n)
}

func colBlob(stmt *C.sqlite3_stmt, col int) []byte {
	ptr := C.kc_column_blob(stmt, C.int(col))
	n := C.kc_column_bytes(stmt, C.int(col))
	if ptr == nil || n <= 0 {
		return nil
	}
	return C.GoBytes(ptr, n)
}

func (s *iosSQLiteStore) LoadNodeIndexes() ([]CachedNodeIndex, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return nil, nil
	}
	stmt, err := s.prepare(sqlSelectNodeIndexes)
	if err != nil {
		return nil, err
	}
	defer C.kc_finalize(stmt)
	var out []CachedNodeIndex
	for C.kc_step(stmt) == C.SQLITE_ROW {
		var entry CachedNodeIndex
		entry.NodeID = colText(stmt, 0)
		entry.InstanceID = colText(stmt, 1)
		entry.Revision = uint64(C.kc_column_int64(stmt, 2))
		blob := colBlob(stmt, 3)
		entry.UpdatedAtMs = int64(C.kc_column_int64(stmt, 4))
		if err := unmarshalZstd(blob, &entry.AgentIndex); err != nil {
			continue
		}
		out = append(out, entry)
	}
	return out, nil
}

func (s *iosSQLiteStore) SaveNodeIndex(entry CachedNodeIndex) error {
	id, instanceID, blob, now, ok, err := prepareNodeIndexSave(entry)
	if !ok || err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return nil
	}
	stmt, err := s.prepare(sqlUpsertNodeIndex)
	if err != nil {
		return err
	}
	defer C.kc_finalize(stmt)
	bindText(stmt, 1, id)
	bindText(stmt, 2, instanceID)
	C.kc_bind_int64(stmt, 3, C.sqlite3_int64(entry.Revision))
	bindBlob(stmt, 4, blob)
	C.kc_bind_int64(stmt, 5, C.sqlite3_int64(now))
	if rc := C.kc_step(stmt); rc != C.SQLITE_DONE {
		return fmt.Errorf("clientcache: save node index rc=%d", int(rc))
	}
	return nil
}

func (s *iosSQLiteStore) DeleteNodeIndex(nodeID string) error {
	id := strings.TrimSpace(nodeID)
	if id == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return nil
	}
	stmt, err := s.prepare(sqlDeleteNodeIndex)
	if err != nil {
		return err
	}
	bindText(stmt, 1, id)
	C.kc_step(stmt)
	C.kc_finalize(stmt)

	for _, query := range []string{sqlDeleteNodeIssues, sqlDeleteNodeSessions} {
		if stmt, err := s.prepare(query); err == nil {
			bindText(stmt, 1, id)
			C.kc_step(stmt)
			C.kc_finalize(stmt)
		}
	}
	return nil
}

func (s *iosSQLiteStore) LoadNodeIssues() (map[string][]agentproto.IssueSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return nil, nil
	}
	stmt, err := s.prepare(sqlSelectNodeIssues)
	if err != nil {
		return nil, err
	}
	defer C.kc_finalize(stmt)
	out := map[string][]agentproto.IssueSummary{}
	for C.kc_step(stmt) == C.SQLITE_ROW {
		var all []agentproto.IssueSummary
		id := colText(stmt, 0)
		if unmarshalZstd(colBlob(stmt, 1), &all) == nil {
			out[id] = all
		}
	}
	return out, nil
}

func (s *iosSQLiteStore) SaveNodeIssues(nodeID string, all []agentproto.IssueSummary) error {
	id, blob, ok, err := prepareNodeIssuesSave(nodeID, all)
	if !ok || err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return nil
	}
	stmt, err := s.prepare(sqlUpsertNodeIssues)
	if err != nil {
		return err
	}
	defer C.kc_finalize(stmt)
	bindText(stmt, 1, id)
	bindBlob(stmt, 2, blob)
	if rc := C.kc_step(stmt); rc != C.SQLITE_DONE {
		return fmt.Errorf("clientcache: save node issues rc=%d", int(rc))
	}
	return nil
}

func (s *iosSQLiteStore) LoadSession(sessionID string) (CachedSessionHydrate, bool, error) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return CachedSessionHydrate{}, false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return CachedSessionHydrate{}, false, nil
	}
	stmt, err := s.prepare(sqlSelectSessionHydrate)
	if err != nil {
		return CachedSessionHydrate{}, false, err
	}
	bindText(stmt, 1, sid)
	rc := C.kc_step(stmt)
	if rc != C.SQLITE_ROW {
		C.kc_finalize(stmt)
		return CachedSessionHydrate{}, false, nil
	}
	entry := CachedSessionHydrate{
		SessionID:   colText(stmt, 0),
		ServerID:    colText(stmt, 1),
		InstanceID:  colText(stmt, 2),
		LastSeq:     uint64(C.kc_column_int64(stmt, 3)),
		UpdatedAtMs: int64(C.kc_column_int64(stmt, 4)),
	}
	blob := colBlob(stmt, 5)
	C.kc_finalize(stmt)
	if err := unmarshalZstd(blob, &entry.Hydrate); err != nil {
		s.deleteSessionLocked(sid)
		return CachedSessionHydrate{}, false, nil
	}
	if uStmt, uErr := s.prepare(sqlTouchSessionHydrate); uErr == nil {
		C.kc_bind_int64(uStmt, 1, C.sqlite3_int64(time.Now().UnixMilli()))
		bindText(uStmt, 2, sid)
		C.kc_step(uStmt)
		C.kc_finalize(uStmt)
	}
	return entry, true, nil
}

func (s *iosSQLiteStore) SaveSession(entry CachedSessionHydrate) error {
	sid, serverID, instanceID, blob, updatedAt, now, ok, err := prepareSessionSave(entry)
	if !ok || err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return nil
	}
	stmt, err := s.prepare(sqlUpsertSessionHydrate)
	if err != nil {
		return err
	}
	bindText(stmt, 1, sid)
	bindText(stmt, 2, serverID)
	bindText(stmt, 3, instanceID)
	C.kc_bind_int64(stmt, 4, C.sqlite3_int64(entry.LastSeq))
	C.kc_bind_int64(stmt, 5, C.sqlite3_int64(updatedAt))
	C.kc_bind_int64(stmt, 6, C.sqlite3_int64(len(blob)))
	C.kc_bind_int64(stmt, 7, C.sqlite3_int64(now))
	bindBlob(stmt, 8, blob)
	rc := C.kc_step(stmt)
	C.kc_finalize(stmt)
	if rc != C.SQLITE_DONE {
		return fmt.Errorf("clientcache: save session rc=%d", int(rc))
	}
	s.evictLRULocked()
	return nil
}

func (s *iosSQLiteStore) evictLRULocked() {
	cStmt, err := s.prepare(sqlSessionHydratesStats)
	if err != nil {
		return
	}
	var count int
	var totalBytes int64
	if C.kc_step(cStmt) == C.SQLITE_ROW {
		count = int(C.kc_column_int64(cStmt, 0))
		totalBytes = int64(C.kc_column_int64(cStmt, 1))
	}
	C.kc_finalize(cStmt)
	if count <= s.maxSess && totalBytes <= s.maxByte {
		return
	}
	lStmt, err := s.prepare(sqlSelectSessionLRU)
	if err != nil {
		return
	}
	var toDelete []string
	for C.kc_step(lStmt) == C.SQLITE_ROW && (count > s.maxSess || totalBytes > s.maxByte) {
		toDelete = append(toDelete, colText(lStmt, 0))
		count--
		totalBytes -= int64(C.kc_column_int64(lStmt, 1))
	}
	C.kc_finalize(lStmt)
	for _, id := range toDelete {
		s.deleteSessionLocked(id)
	}
}

func (s *iosSQLiteStore) deleteSessionLocked(sid string) {
	stmt, err := s.prepare(sqlDeleteSessionHydrate)
	if err != nil {
		return
	}
	defer C.kc_finalize(stmt)
	bindText(stmt, 1, sid)
	C.kc_step(stmt)
}

func (s *iosSQLiteStore) DeleteSession(sessionID string) error {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return nil
	}
	s.deleteSessionLocked(sid)
	return nil
}

func (s *iosSQLiteStore) KeepSessions(serverID string, keep map[string]bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return nil
	}
	stmt, err := s.prepare(sqlSelectNodeSessions)
	if err != nil {
		return err
	}
	bindText(stmt, 1, strings.TrimSpace(serverID))
	var gone []string
	for C.kc_step(stmt) == C.SQLITE_ROW {
		if sid := colText(stmt, 0); !keep[sid] {
			gone = append(gone, sid)
		}
	}
	C.kc_finalize(stmt)
	for _, sid := range gone {
		s.deleteSessionLocked(sid)
	}
	return nil
}

func (s *iosSQLiteStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	if s.db != nil {
		C.kc_close(s.db)
		s.db = nil
	}
	return nil
}
