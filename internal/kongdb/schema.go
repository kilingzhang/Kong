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

CREATE TABLE IF NOT EXISTS paired_devices (
    id              TEXT PRIMARY KEY,
    token_sha256    TEXT NOT NULL UNIQUE,
    token_plaintext TEXT NOT NULL DEFAULT '',
    kind            TEXT NOT NULL CHECK (kind IN ('icloud', 'paired')),
    device_id       TEXT NOT NULL DEFAULT '',
    label           TEXT NOT NULL,
    screen_view     INTEGER NOT NULL DEFAULT 0,
    desktop_control INTEGER NOT NULL DEFAULT 0,
    authz_version   INTEGER NOT NULL DEFAULT 1,
    created_at_ms   INTEGER NOT NULL,
    last_seen_at_ms INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_paired_devices_device_id
    ON paired_devices(device_id) WHERE device_id != '';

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

// schemaV6BotsDDL adds bots and request decision history.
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

CREATE TABLE IF NOT EXISTS request_decisions (
    request_id      TEXT PRIMARY KEY,
    session_id      TEXT NOT NULL,
    project_id      TEXT NOT NULL DEFAULT '',
    kind            TEXT NOT NULL,
    risk_level      TEXT NOT NULL DEFAULT '',
    risk_reason     TEXT NOT NULL DEFAULT '',
    subject         TEXT NOT NULL DEFAULT '',
    summary         TEXT NOT NULL DEFAULT '',
    action          TEXT NOT NULL,
    grant_scope     TEXT NOT NULL DEFAULT '',
    answers_json    TEXT NOT NULL DEFAULT '',
    answered_by     TEXT NOT NULL,
    reason          TEXT NOT NULL DEFAULT '',
    requested_at_ms INTEGER NOT NULL,
    answered_at_ms  INTEGER NOT NULL,
    correction      TEXT NOT NULL DEFAULT '',
    corrected_at_ms INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_request_decisions_lookup
    ON request_decisions(project_id, kind, answered_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_request_decisions_by
    ON request_decisions(answered_by, answered_at_ms DESC);
`
