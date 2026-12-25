package clientcache

import (
	"strings"
	"time"

	"kong/internal/agentproto"
)

const (
	clientCachePragmas = `
PRAGMA busy_timeout=3000;
PRAGMA journal_mode=WAL;
PRAGMA synchronous=NORMAL;
`
	clientCacheDDL = `
CREATE TABLE IF NOT EXISTS node_indexes (
    node_id       TEXT PRIMARY KEY,
    instance_id   TEXT NOT NULL DEFAULT '',
    revision      INTEGER NOT NULL DEFAULT 0,
    payload_zst   BLOB NOT NULL,
    updated_at_ms INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS node_issues (
    node_id       TEXT PRIMARY KEY,
    payload_zst   BLOB NOT NULL
);

CREATE TABLE IF NOT EXISTS session_hydrates (
    session_id       TEXT PRIMARY KEY,
    server_id        TEXT NOT NULL DEFAULT '',
    instance_id      TEXT NOT NULL DEFAULT '',
    last_seq         INTEGER NOT NULL DEFAULT 0,
    updated_at_ms    INTEGER NOT NULL DEFAULT 0,
    size_bytes       INTEGER NOT NULL DEFAULT 0,
    last_accessed_ms INTEGER NOT NULL DEFAULT 0,
    payload_zst      BLOB NOT NULL
);
DROP INDEX IF EXISTS idx_session_hydrates_lru;
CREATE INDEX IF NOT EXISTS idx_session_hydrates_age
    ON session_hydrates(last_accessed_ms, session_id, size_bytes);
CREATE INDEX IF NOT EXISTS idx_session_hydrates_server
    ON session_hydrates(server_id, session_id);
`
	sqlSelectNodeIndexes = `SELECT node_id, instance_id, revision, payload_zst, updated_at_ms FROM node_indexes`
	sqlUpsertNodeIndex   = `
		INSERT INTO node_indexes (node_id, instance_id, revision, payload_zst, updated_at_ms)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(node_id) DO UPDATE SET
			instance_id = excluded.instance_id,
			revision = excluded.revision,
			payload_zst = excluded.payload_zst,
			updated_at_ms = excluded.updated_at_ms
	`
	sqlDeleteNodeIndex      = `DELETE FROM node_indexes WHERE node_id = ?`
	sqlSelectNodeIssues     = `SELECT node_id, payload_zst FROM node_issues`
	sqlUpsertNodeIssues     = `INSERT OR REPLACE INTO node_issues (node_id, payload_zst) VALUES (?, ?)`
	sqlDeleteNodeIssues     = `DELETE FROM node_issues WHERE node_id = ?`
	sqlDeleteNodeSessions   = `DELETE FROM session_hydrates WHERE server_id = ?`
	sqlSelectNodeSessions   = `SELECT session_id FROM session_hydrates WHERE server_id = ?`
	sqlSelectSessionHydrate = `
		SELECT session_id, server_id, instance_id, last_seq, updated_at_ms, payload_zst
		FROM session_hydrates WHERE session_id = ?
	`
	sqlTouchSessionHydrate  = `UPDATE session_hydrates SET last_accessed_ms = ? WHERE session_id = ?`
	sqlDeleteSessionHydrate = `DELETE FROM session_hydrates WHERE session_id = ?`
	sqlUpsertSessionHydrate = `
		INSERT INTO session_hydrates (session_id, server_id, instance_id, last_seq, updated_at_ms, size_bytes, last_accessed_ms, payload_zst)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id) DO UPDATE SET
			server_id = excluded.server_id,
			instance_id = excluded.instance_id,
			last_seq = excluded.last_seq,
			updated_at_ms = excluded.updated_at_ms,
			size_bytes = excluded.size_bytes,
			last_accessed_ms = excluded.last_accessed_ms,
			payload_zst = excluded.payload_zst
	`
	sqlSessionHydratesStats = `SELECT COUNT(*), COALESCE(SUM(size_bytes), 0) FROM session_hydrates`
	sqlSelectSessionLRU     = `SELECT session_id, size_bytes FROM session_hydrates ORDER BY last_accessed_ms ASC, session_id ASC`
)

func prepareNodeIndexSave(entry CachedNodeIndex) (id, instanceID string, blob []byte, now int64, ok bool, err error) {
	id = strings.TrimSpace(entry.NodeID)
	if id == "" {
		return "", "", nil, 0, false, nil
	}
	blob, err = marshalZstd(entry.AgentIndex)
	if err != nil || len(blob) > MaxSingleEntryByte {
		return "", "", nil, 0, false, err
	}
	now = entry.UpdatedAtMs
	if now <= 0 {
		now = time.Now().UnixMilli()
	}
	return id, strings.TrimSpace(entry.InstanceID), blob, now, true, nil
}

func prepareNodeIssuesSave(nodeID string, all []agentproto.IssueSummary) (id string, blob []byte, ok bool, err error) {
	id = strings.TrimSpace(nodeID)
	if id == "" {
		return "", nil, false, nil
	}
	blob, err = marshalZstd(all)
	if err != nil || len(blob) > MaxSingleEntryByte {
		return "", nil, false, err
	}
	return id, blob, true, nil
}

func prepareSessionSave(entry CachedSessionHydrate) (sid, serverID, instanceID string, blob []byte, updatedAt, now int64, ok bool, err error) {
	sid = strings.TrimSpace(entry.SessionID)
	if sid == "" || entry.Hydrate.Session.ID == "" {
		return "", "", "", nil, 0, 0, false, nil
	}
	blob, err = marshalZstd(entry.Hydrate)
	if err != nil || len(blob) > MaxSingleEntryByte {
		return "", "", "", nil, 0, 0, false, err
	}
	now = time.Now().UnixMilli()
	updatedAt = entry.UpdatedAtMs
	if updatedAt <= 0 {
		updatedAt = now
	}
	return sid, strings.TrimSpace(entry.ServerID), strings.TrimSpace(entry.InstanceID), blob, updatedAt, now, true, nil
}
