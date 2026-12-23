//go:build !ios && !android

package kongdb

const schemaV1DDL = `
CREATE TABLE IF NOT EXISTS schema_migrations (
    version       INTEGER PRIMARY KEY,
    applied_at_ms INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS node_identity (
    singleton            INTEGER PRIMARY KEY CHECK (singleton = 1),
    host_id              TEXT NOT NULL,
    iroh_secret_hex      TEXT NOT NULL,
    tls_cert_pem         TEXT NOT NULL,
    tls_key_pem          TEXT NOT NULL,
    tls_fp               TEXT NOT NULL,
    icloud_account_scope TEXT NOT NULL DEFAULT '',
    icloud_token_id      TEXT NOT NULL DEFAULT '',
    created_at_ms        INTEGER NOT NULL,
    updated_at_ms        INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS peer_nodes (
    id             TEXT PRIMARY KEY,
    host_id        TEXT NOT NULL DEFAULT '',
    label          TEXT NOT NULL,
    source         TEXT NOT NULL CHECK (source IN ('icloud', 'paired', 'ssh')),
    node_card_json TEXT NOT NULL DEFAULT '{}',
    ssh_endpoint   TEXT NOT NULL DEFAULT '',
    ssh_agent      TEXT NOT NULL DEFAULT '',
    access_token   TEXT NOT NULL DEFAULT '',
    relay_secret   TEXT NOT NULL DEFAULT '',
    disabled       INTEGER NOT NULL DEFAULT 0,
    auth_failed    INTEGER NOT NULL DEFAULT 0,
    auth_error     TEXT NOT NULL DEFAULT '',
    created_at_ms  INTEGER NOT NULL,
    updated_at_ms  INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_peer_nodes_host_id
    ON peer_nodes(host_id) WHERE host_id != '';

CREATE TABLE IF NOT EXISTS configs (
    key            TEXT PRIMARY KEY,
    revision       INTEGER NOT NULL DEFAULT 1,
    origin_host_id TEXT NOT NULL DEFAULT '',
    updated_at_ms  INTEGER NOT NULL,
    value_json     TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS projects (
    id            TEXT PRIMARY KEY,
    name          TEXT NOT NULL,
    root_path     TEXT NOT NULL,
    sort_order    INTEGER NOT NULL DEFAULT 0,
    archived      INTEGER NOT NULL DEFAULT 0,
    data_json     TEXT NOT NULL,
    updated_at_ms INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS sessions (
    id            TEXT PRIMARY KEY,
    project_id    TEXT NOT NULL,
    provider      TEXT NOT NULL,
    status        TEXT NOT NULL,
    archived      INTEGER NOT NULL DEFAULT 0,
    background    INTEGER NOT NULL DEFAULT 0,
    sort_order    INTEGER NOT NULL DEFAULT 0,
    data_json     TEXT NOT NULL,
    updated_at_ms INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sessions_project_active
    ON sessions(project_id, archived, updated_at_ms DESC);

CREATE TABLE IF NOT EXISTS execution_profiles (
    id            TEXT PRIMARY KEY,
    data_json     TEXT NOT NULL,
    updated_at_ms INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS drafts (
    key           TEXT PRIMARY KEY,
    session_id    TEXT NOT NULL DEFAULT '',
    project_id    TEXT NOT NULL DEFAULT '',
    data_json     TEXT NOT NULL,
    updated_at_ms INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS turn_overlays (
    scope_id      TEXT NOT NULL,
    item_id       TEXT NOT NULL,
    data_json     TEXT NOT NULL,
    updated_at_ms INTEGER NOT NULL,
    PRIMARY KEY (scope_id, item_id)
);

CREATE TABLE IF NOT EXISTS engine_session_states (
    engine        TEXT NOT NULL,
    session_id    TEXT NOT NULL,
    data_json     TEXT NOT NULL,
    updated_at_ms INTEGER NOT NULL,
    PRIMARY KEY (engine, session_id)
);

CREATE TABLE IF NOT EXISTS scheduled_tasks (
    id            TEXT PRIMARY KEY,
    project_id    TEXT NOT NULL DEFAULT '',
    enabled       INTEGER NOT NULL DEFAULT 1,
    data_json     TEXT NOT NULL,
    updated_at_ms INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS worktree_leases (
    id            TEXT PRIMARY KEY,
    project_id    TEXT NOT NULL,
    session_id    TEXT NOT NULL DEFAULT '',
    data_json     TEXT NOT NULL,
    updated_at_ms INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS liveactivity_devices (
    device_id     TEXT PRIMARY KEY,
    data_json     TEXT NOT NULL,
    updated_at_ms INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS translation_cache (
    cache_key       TEXT PRIMARY KEY,
    op              TEXT NOT NULL,
    learning        INTEGER NOT NULL DEFAULT 0,
    translated      TEXT NOT NULL,
    reading_text    TEXT NOT NULL DEFAULT '',
    phrases_json    TEXT NOT NULL DEFAULT '[]',
    batch_json      TEXT NOT NULL DEFAULT '[]',
    provider_key    TEXT NOT NULL DEFAULT '',
    model           TEXT NOT NULL DEFAULT '',
    created_at_ms   INTEGER NOT NULL,
    last_used_at_ms INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_translation_cache_last_used
    ON translation_cache(last_used_at_ms ASC);
`

// schemaV6BotsDDL adds bots.
const schemaV6BotsDDL = `
CREATE TABLE IF NOT EXISTS bots (
    id              TEXT PRIMARY KEY,
    name            TEXT NOT NULL,
    enabled         INTEGER NOT NULL DEFAULT 1,
    chat_session_id TEXT NOT NULL,
    project_id      TEXT NOT NULL,
    data_json       TEXT NOT NULL,
    updated_at_ms   INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_bots_name ON bots(name);
`

// schemaV7DDL drops the request decision history that the retired decision
// design kept and nothing ever wrote. It once also made bot_memory, which
// bots now keep in files; DropOldBotMemory removes it where it exists.
const schemaV7DDL = `
DROP TABLE IF EXISTS request_decisions;
`

// schemaV8BotRoutinesDDL adds bot routines, and what bots last saw of each
// session, so an event that happened while Kong was off still starts them.
const schemaV8BotRoutinesDDL = `
CREATE TABLE IF NOT EXISTS bot_routines (
    id         TEXT PRIMARY KEY,
    bot_id     TEXT NOT NULL,
    data_json  TEXT NOT NULL,
    updated_ms INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_bot_routines_bot ON bot_routines(bot_id);
CREATE TABLE IF NOT EXISTS bot_session_marks (
    session_id TEXT PRIMARY KEY,
    data_json  TEXT NOT NULL,
    updated_ms INTEGER NOT NULL
);
`

// schemaV9DevicesDDL adds the user's devices list. See docs/specs/devices.md.
const schemaV9DevicesDDL = `
CREATE TABLE IF NOT EXISTS devices (
    device_key  TEXT PRIMARY KEY,
    name        TEXT NOT NULL DEFAULT '',
    kind        TEXT NOT NULL DEFAULT '',
    info_at_ms  INTEGER NOT NULL DEFAULT 0,
    removed     INTEGER NOT NULL DEFAULT 0,
    added_via   TEXT NOT NULL DEFAULT '',
    state_at_ms INTEGER NOT NULL,
    changed_by  TEXT NOT NULL DEFAULT ''
);
`

// schemaV10RoomsDDL adds rooms: their records, in order, and how far each
// member has read. See docs/specs/hive.md 8.2.
const schemaV10RoomsDDL = `
CREATE TABLE IF NOT EXISTS rooms (
    id            TEXT PRIMARY KEY,
    project_id    TEXT NOT NULL DEFAULT '',
    title         TEXT NOT NULL DEFAULT '',
    state         TEXT NOT NULL DEFAULT '',
    last_seq      INTEGER NOT NULL DEFAULT 0,
    created_at_ms INTEGER NOT NULL,
    updated_at_ms INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_rooms_project ON rooms(project_id, updated_at_ms);
CREATE TABLE IF NOT EXISTS room_records (
    room_id   TEXT NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
    seq       INTEGER NOT NULL,
    at_ms     INTEGER NOT NULL,
    author    TEXT NOT NULL,
    kind      TEXT NOT NULL,
    body_json TEXT NOT NULL,
    PRIMARY KEY (room_id, seq)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS room_reads (
    room_id   TEXT NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
    member_id TEXT NOT NULL,
    seq       INTEGER NOT NULL,
    PRIMARY KEY (room_id, member_id)
) WITHOUT ROWID;
`

// schemaV11ChatHomeDDL adds what chats that live on another computer than
// their project need (docs/specs/chat-home.md): the loans of this computer's
// folders, the notes that wait for another computer, and how far the notes of
// each computer were applied here.
const schemaV11ChatHomeDDL = `
CREATE TABLE IF NOT EXISTS lent_workspaces (
    session_id    TEXT PRIMARY KEY,
    chat_host     TEXT NOT NULL,
    project_id    TEXT NOT NULL,
    state         TEXT NOT NULL,
    data_json     TEXT NOT NULL,
    updated_at_ms INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_lent_workspaces_project ON lent_workspaces(project_id);
CREATE TABLE IF NOT EXISTS peer_notes (
    seq           INTEGER PRIMARY KEY AUTOINCREMENT,
    device        TEXT NOT NULL,
    kind          TEXT NOT NULL,
    body_json     TEXT NOT NULL,
    created_at_ms INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_peer_notes_device ON peer_notes(device, seq);
CREATE TABLE IF NOT EXISTS peer_notes_applied (
    device TEXT PRIMARY KEY,
    seq    INTEGER NOT NULL
);
`
