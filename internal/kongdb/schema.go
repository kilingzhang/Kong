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

// schemaV12IssuesDDL adds issues, which the app calls tasks
// (docs/specs/tasks.md 9.2): their records, in order, with a summary of each
// and an index of what they link; the last number given out on this device; and
// the ledger of the changes sessions made to files here.
const schemaV12IssuesDDL = `
CREATE TABLE IF NOT EXISTS issues (
    id             TEXT PRIMARY KEY,
    number         INTEGER NOT NULL UNIQUE,
    project_device TEXT NOT NULL DEFAULT '',
    project_id     TEXT NOT NULL DEFAULT '',
    title          TEXT NOT NULL DEFAULT '',
    state          TEXT NOT NULL,
    moved_to       TEXT NOT NULL DEFAULT '',
    summary_json   TEXT NOT NULL,
    last_seq       INTEGER NOT NULL,
    created_at_ms  INTEGER NOT NULL,
    updated_at_ms  INTEGER NOT NULL,
    closed_at_ms   INTEGER NOT NULL DEFAULT 0,
    deleted_at_ms  INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_issues_updated ON issues(updated_at_ms);
CREATE TABLE IF NOT EXISTS issue_records (
    issue_id  TEXT NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
    seq       INTEGER NOT NULL,
    at_ms     INTEGER NOT NULL,
    author    TEXT NOT NULL,
    change_id TEXT NOT NULL DEFAULT '',
    kind      TEXT NOT NULL,
    body_json TEXT NOT NULL,
    PRIMARY KEY (issue_id, seq)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_issue_records_change ON issue_records(change_id) WHERE change_id != '';
CREATE TABLE IF NOT EXISTS issue_links (
    issue_id TEXT NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
    link_id  TEXT NOT NULL,
    kind     TEXT NOT NULL,
    device   TEXT NOT NULL DEFAULT '',
    resource TEXT NOT NULL,
    relation TEXT NOT NULL,
    PRIMARY KEY (issue_id, link_id)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_issue_links_resource ON issue_links(resource, kind, device);
CREATE TABLE IF NOT EXISTS issue_numbers (
    only_row INTEGER PRIMARY KEY CHECK (only_row = 1),
    last     INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS issue_changes (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    repo           TEXT NOT NULL,
    folder         TEXT NOT NULL,
    path           TEXT NOT NULL,
    blob           TEXT NOT NULL,
    session_device TEXT NOT NULL,
    session_id     TEXT NOT NULL,
    turn_id        TEXT NOT NULL,
    at_ms          INTEGER NOT NULL,
    issue_device   TEXT NOT NULL DEFAULT '',
    issue_id       TEXT NOT NULL DEFAULT '',
    commit_id      TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_issue_changes_path ON issue_changes(repo, path, blob);
CREATE INDEX IF NOT EXISTS idx_issue_changes_session ON issue_changes(session_id, turn_id);
CREATE INDEX IF NOT EXISTS idx_issue_changes_issue ON issue_changes(issue_id) WHERE issue_id != '';
CREATE INDEX IF NOT EXISTS idx_issue_changes_commit ON issue_changes(commit_id);
`

// schemaV13BotLogDDL adds what each bot did on its own, for its Today page
// (docs/specs/bot-companion.md 4.4).
const schemaV13BotLogDDL = `
CREATE TABLE IF NOT EXISTS bot_log (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    bot_id     TEXT NOT NULL,
    at_ms      INTEGER NOT NULL,
    kind       TEXT NOT NULL,
    status     TEXT NOT NULL,
    title      TEXT NOT NULL DEFAULT '',
    text       TEXT NOT NULL DEFAULT '',
    turn_id    TEXT NOT NULL DEFAULT '',
    routine_id TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_bot_log_bot ON bot_log(bot_id, at_ms);
`

// schemaV14BotMemoryDDL adds what each bot remembers about its user
// (docs/specs/bot-companion.md 4.7). An archived row has archived_ms.
const schemaV14BotMemoryDDL = `
CREATE TABLE IF NOT EXISTS bot_memories (
    id              TEXT PRIMARY KEY,
    bot_id          TEXT NOT NULL,
    content         TEXT NOT NULL,
    temporary       INTEGER NOT NULL DEFAULT 0,
    source          TEXT NOT NULL DEFAULT '',
    said_ms         INTEGER NOT NULL DEFAULT 0,
    saved_ms        INTEGER NOT NULL,
    uses            INTEGER NOT NULL DEFAULT 0,
    archived_ms     INTEGER NOT NULL DEFAULT 0,
    archived_reason TEXT NOT NULL DEFAULT '',
    archived_into   TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_bot_memories_bot ON bot_memories(bot_id, archived_ms, saved_ms);
`

// schemaV15BotTalkDDL adds what was said in each bot's chat lately, from which
// its diary is written and its character grows (docs/specs/bot-companion.md
// 4.5). It outlasts Start over, and does not depend on the engine.
const schemaV15BotTalkDDL = `
CREATE TABLE IF NOT EXISTS bot_talk (
    id     INTEGER PRIMARY KEY AUTOINCREMENT,
    bot_id TEXT NOT NULL,
    at_ms  INTEGER NOT NULL,
    who    TEXT NOT NULL DEFAULT '',
    text   TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_bot_talk_bot ON bot_talk(bot_id, at_ms);
`

// schemaV16BotActivityDDL adds what the user did on the screens of their Macs,
// a row for each span, with what the primary bot made of it, and its report of
// a day (docs/specs/bot-companion.md 4.10). The words that were on the screen
// go after a month.
const schemaV16BotActivityDDL = `
CREATE TABLE IF NOT EXISTS bot_activity (
    id         TEXT PRIMARY KEY,
    device     TEXT NOT NULL DEFAULT '',
    start_ms   INTEGER NOT NULL,
    end_ms     INTEGER NOT NULL,
    status     TEXT NOT NULL,
    attempts   INTEGER NOT NULL DEFAULT 0,
    retry_ms   INTEGER NOT NULL DEFAULT 0,
    data_json  TEXT NOT NULL,
    words_json TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_bot_activity_start ON bot_activity(start_ms);
CREATE INDEX IF NOT EXISTS idx_bot_activity_status ON bot_activity(status, start_ms);
CREATE TABLE IF NOT EXISTS bot_activity_reports (
    day     TEXT PRIMARY KEY,
    made_ms INTEGER NOT NULL,
    text    TEXT NOT NULL
);
`

// schemaV17BotRuntimeDDL adds what the bot runtime keeps (docs/specs/bot-runtime-tech.md 3):
// who used which tokens, each conversation of a talker, how far each reader
// has read each source, a digest of each session, what the user did, and what
// bots wanted to say on their own.
const schemaV17BotRuntimeDDL = `
CREATE TABLE IF NOT EXISTS bot_usage (
    day    TEXT NOT NULL,
    bot_id TEXT NOT NULL,
    kind   TEXT NOT NULL,
    owner  TEXT NOT NULL DEFAULT '',
    calls  INTEGER NOT NULL DEFAULT 0,
    tokens INTEGER NOT NULL DEFAULT 0,
    input  INTEGER NOT NULL DEFAULT 0,
    cached INTEGER NOT NULL DEFAULT 0,
    output INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (day, bot_id, kind, owner)
);
CREATE TABLE IF NOT EXISTS bot_convs (
    id        INTEGER PRIMARY KEY AUTOINCREMENT,
    bot_id    TEXT NOT NULL,
    thread    TEXT NOT NULL DEFAULT '',
    start_ms  INTEGER NOT NULL,
    end_ms    INTEGER NOT NULL DEFAULT 0,
    tokens    INTEGER NOT NULL DEFAULT 0,
    summary   TEXT NOT NULL DEFAULT '',
    told_json TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_bot_convs_bot ON bot_convs(bot_id, start_ms);
CREATE TABLE IF NOT EXISTS bot_places (
    reader TEXT NOT NULL,
    source TEXT NOT NULL,
    mark   TEXT NOT NULL,
    at_ms  INTEGER NOT NULL,
    PRIMARY KEY (reader, source)
);
CREATE TABLE IF NOT EXISTS session_digests (
    session_id TEXT PRIMARY KEY,
    text       TEXT NOT NULL,
    position   INTEGER NOT NULL,
    at_ms      INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS user_traces (
    id      INTEGER PRIMARY KEY AUTOINCREMENT,
    at_ms   INTEGER NOT NULL,
    device  TEXT NOT NULL DEFAULT '',
    kind    TEXT NOT NULL,
    subject TEXT NOT NULL DEFAULT '',
    detail  TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_user_traces_subject ON user_traces(subject, at_ms);
CREATE INDEX IF NOT EXISTS idx_user_traces_at ON user_traces(at_ms);
CREATE TABLE IF NOT EXISTS bot_sayings (
    id        TEXT PRIMARY KEY,
    bot_id    TEXT NOT NULL,
    at_ms     INTEGER NOT NULL,
    state     TEXT NOT NULL,
    subject   TEXT NOT NULL DEFAULT '',
    data_json TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_bot_sayings_bot ON bot_sayings(bot_id, at_ms);
CREATE INDEX IF NOT EXISTS idx_bot_sayings_state ON bot_sayings(state, at_ms);
`

// schemaV18FlowsDDL adds Workflows (docs/specs/workflows.md 11.1): every
// version of the user's own Workflows and of their own kinds of nodes, and
// the runs, each as its records in order with a summary of where it stands.
const schemaV18FlowsDDL = `
CREATE TABLE IF NOT EXISTS flow_templates (
    id             TEXT NOT NULL,
    version        INTEGER NOT NULL,
    project_device TEXT NOT NULL DEFAULT '',
    project_id     TEXT NOT NULL DEFAULT '',
    name           TEXT NOT NULL,
    body_json      TEXT NOT NULL,
    changed_at_ms  INTEGER NOT NULL,
    deleted_at_ms  INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (id, version)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS flow_kinds (
    id            TEXT NOT NULL,
    version       INTEGER NOT NULL,
    name          TEXT NOT NULL,
    body_json     TEXT NOT NULL,
    changed_at_ms INTEGER NOT NULL,
    deleted_at_ms INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (id, version)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS flows (
    id               TEXT PRIMARY KEY,
    owner_kind       TEXT NOT NULL,
    owner_device     TEXT NOT NULL DEFAULT '',
    owner_id         TEXT NOT NULL DEFAULT '',
    template_id      TEXT NOT NULL DEFAULT '',
    template_version INTEGER NOT NULL DEFAULT 0,
    state            TEXT NOT NULL,
    summary_json     TEXT NOT NULL,
    last_seq         INTEGER NOT NULL,
    started_at_ms    INTEGER NOT NULL,
    updated_at_ms    INTEGER NOT NULL,
    ended_at_ms      INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_flows_owner ON flows(owner_kind, owner_id);
CREATE INDEX IF NOT EXISTS idx_flows_updated ON flows(updated_at_ms);
CREATE INDEX IF NOT EXISTS idx_flows_template ON flows(template_id);
CREATE TABLE IF NOT EXISTS flow_records (
    flow_id   TEXT NOT NULL REFERENCES flows(id) ON DELETE CASCADE,
    seq       INTEGER NOT NULL,
    at_ms     INTEGER NOT NULL,
    author    TEXT NOT NULL,
    change_id TEXT NOT NULL DEFAULT '',
    kind      TEXT NOT NULL,
    body_json TEXT NOT NULL,
    PRIMARY KEY (flow_id, seq)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_flow_records_change ON flow_records(change_id) WHERE change_id != '';
`

// schemaV19FlowDeclinedDDL adds what the user did not want in a Workflow
// (docs/specs/workflows.md 4.4): a change several of its runs made, offered
// to it once. For a Workflow that comes with Kong the offer is to a
// project's own version, so the project is part of what is remembered.
const schemaV19FlowDeclinedDDL = `
CREATE TABLE IF NOT EXISTS flow_declined (
    template_id TEXT NOT NULL,
    project_id  TEXT NOT NULL DEFAULT '',
    habit       TEXT NOT NULL,
    at_ms       INTEGER NOT NULL,
    PRIMARY KEY (template_id, project_id, habit)
) WITHOUT ROWID;
`

// schemaV20FlowsFollowedDDL adds the last word of the runs on other computers
// that belong to a chat or a Bot here (docs/specs/workflows.md 8.1).
const schemaV20FlowsFollowedDDL = `
CREATE TABLE IF NOT EXISTS flows_followed (
    flow_id   TEXT PRIMARY KEY,
    body_json TEXT NOT NULL,
    at_ms     INTEGER NOT NULL
) WITHOUT ROWID;
`

// schemaV21InterestsDDL adds what the user cares about and what they wrote,
// from which it is learned (docs/specs/bot-initiative.md 3). An interest is
// the same on every computer of the user; words stay where they were written.
const schemaV21InterestsDDL = `
CREATE TABLE IF NOT EXISTS user_words (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    at_ms      INTEGER NOT NULL,
    session_id TEXT NOT NULL,
    bot_id     TEXT NOT NULL DEFAULT '',
    text       TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_user_words_session ON user_words(session_id, at_ms);
CREATE TABLE IF NOT EXISTS interests (
    id         TEXT PRIMARY KEY,
    changed_ms INTEGER NOT NULL,
    data_json  TEXT NOT NULL
) WITHOUT ROWID;
`

// schemaV22OwnWorkDDL adds the work bots carry on of their own accord
// (docs/specs/bot-initiative.md 4).
const schemaV22OwnWorkDDL = `
CREATE TABLE IF NOT EXISTS bot_own_work (
    id        TEXT PRIMARY KEY,
    bot_id    TEXT NOT NULL,
    made_ms   INTEGER NOT NULL,
    data_json TEXT NOT NULL
) WITHOUT ROWID;
`
