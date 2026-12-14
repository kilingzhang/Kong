# Bots (named, long-lived agents that manage the user's attention)

- **Status**: In progress (2026-12-14). Groups 1 (bot and chat) and 2 (routines and reports) are implemented; groups 3 to 6 are not yet built. Sections 1 to 11 give the design, section 12 the implementation plan, and section 13 the verification plan.
- **Domain**: Named bots with one permanent chat, scheduled routines that report only when something matters, engine-neutral memory, decisions made on the user's behalf from memory and habits, and phone alerts
- **Product link**: another path to the existing [PRODUCT.md](../../PRODUCT.md) vision, not a change to it. Bots are how Kong manages the user's attention: they address Core Problems 1 (losing the big picture), 3 (work stalls when you step away), 4 (unaccountable automation), and 6 (noisy tools).
- **Related Specs**: [scheduling-and-sessions.md](scheduling-and-sessions.md), [mobile-experience.md](mobile-experience.md), [generative-ui.md](generative-ui.md)

## 1. Background and goals

### 1.1 What the industry converged on

Since August 2026 every large lab has shipped an always-on agent: SpaceXAI Grok Bot (Aug 11), Meta Muse (Sep 8), OpenAI Dots (Sep 29), Claude Duet (Oct 21), Gemini Spark, and Microsoft Autopilot (built on OpenClaw, rolling out from Nov 17). The open-source references are OpenClaw and Hermes Agent (both MIT) and OpenBot (PolyForm Noncommercial, so none of its code may be copied into Kong). OpenClaw and Hermes are TypeScript and Python, so Kong borrows their design, not their code.

The common pieces, and what Kong takes from each:

| Pattern | Seen in | Kong decision |
| --- | --- | --- |
| A named agent with a role and one permanent conversation | Grok Bot, Hermes Bot Mode, OpenBot | One bot, one chat (7.2) |
| A computer that stays on | All cloud products | The user's own always-on hosts, already in Kong |
| Check-ins that stay silent when nothing matters | OpenClaw retired its 30-minute heartbeat for ordinary jobs with a "nothing to report" result | Routines report `nothing`, `update`, or `needs_you` (7.5) |
| Memory as plain files the user can edit | OpenClaw, Muse, Hermes | `MEMORY.md` plus daily notes (7.7) |
| Scheduled runs may not write long-term memory | OpenClaw memory audit | Memory write gate (7.7) |
| Decisions on the user's behalf, checked and recorded | Muse's separate gatekeeper agent, Dots' automatic review | Decision turns in a separate conversation, every answer recorded with a reason (7.6) |
| Messaging apps as the interface | OpenClaw, Hermes, Dots | Not adopted. Kong's own desktop and phone apps are the only interface |
| Public skill marketplace | OpenClaw ClawHub (hundreds of malicious skills) | Not adopted |

### 1.2 Goals

1. The user names a bot, gives it a role, and talks to it in one chat that never resets its history.
2. Routines keep working while the user is away and stay silent unless something matters.
3. A bot answers pending requests from the work it covers, using the user's stated preferences and past answers, and asks when unsure.
4. Everything a bot does is visible: reports, decisions with reasons, memory changes with undo.
5. Only things that need the user reach the phone, never during quiet hours.
6. Bots work with every engine Kong drives, on the user's own computers and repositories.

### 1.3 What Kong already has

Multi-engine sessions with handoff, side chats, scheduled tasks (`fixed_time`, `once`, `interval`, `webhook`) with engine, model and device per task, the scheduler module hook chain (`BeforeTurnStart`, `OnApprovalRequest`, `OnStepObserved`, `OnTurnSettled`), control tools recorded onto the turn outcome (`RecordControlSignal`), pending requests with risk levels (`ApprovalRiskLevel`, `RiskReason*`), answer attribution (`HandlerAttribution`), project approval rules, cross-session tools, device placement, the phone app with Pulse and Live Activities, and a CloudKit bridge on Apple devices. Bots are built from these pieces; no second scheduler, store, or session model is added.

## 2. Concepts and user experience

### 2.1 Terms

| Term | Meaning |
| --- | --- |
| **Bot** | A named agent record: identity, instructions, profile, coverage, quiet hours. |
| **Home host** | The computer that stores the bot and runs its chat. Normally an always-on Mac. |
| **Bot chat** | The bot's single permanent session (`Lineage.Kind = "bot"`). |
| **Bot work** | Sessions the bot started, and the sessions those start. They carry the bot's ID. |
| **Routine** | A scheduled task bound to a bot (`ScheduledTask.BotID`). |
| **Report** | The result of an automated bot turn: `nothing`, `update`, or `needs_you`. |
| **Decision turn** | A short, read-only side conversation of the bot that answers one pending request or escalates it. |
| **Decision history** | Every answered request on the host, with who answered and any correction. |
| **Escalation** | A request or report the bot hands to the user. Only escalations alert the phone. |

### 2.2 Main flows

1. **Create**: the user presses **+** in the sidebar's Bots section (or the phone's Bots tab), picks **Chief of staff** or **Blank bot**, adjusts name, role, engine and model, project, and coverage, and confirms. The bot appears in the Bots list with its pixel avatar, and its chat opens.
2. **Talk**: the user writes in the bot chat like any chat. The bot remembers what the user asks it to remember. **New chat** clears the bot's working context but keeps the history on screen.
3. **Routine, nothing new**: at 10:00 the bot checks its sessions and finds nothing worth saying. The chat shows one muted line, "Checked 10:00, nothing new". No unread mark, no alert.
4. **Routine, update**: the bot finds that a build finished. A report card appears in its chat, the bot gets an unread mark, and the bot shows in the Bots section of Pulse. No alert.
5. **Routine, needs you**: the bot finds that a release is blocked on a decision only the user can make. A highlighted card appears, Pulse counts it, and the phone receives a notification, unless it is quiet hours, in which case the notification waits until quiet hours end.
6. **Decision, answered**: a worker session asks to run `pnpm test`. The bot that started it sees the user allowed this 23 times in this project and never denied it, allows it, and the worker continues. The worker's timeline shows "Allowed by Chief of staff" with that reason.
7. **Decision, escalated**: a worker asks to push to `main`. Memory says "never push to main without asking". The bot escalates. The request stays open for the user, and the phone is notified.
8. **Correction**: the user sees "Allowed by Chief of staff" on something they would have refused and presses **Should have asked me**. Kong records the correction, and the bot chat receives a turn from the user so the bot can update its memory.
9. **Delete**: the bot page's Settings tab offers **Delete bot**. A confirmation says that its chat, routines, memory, and instructions go away and that sessions it started stay. The chat is archived, not erased.

## 3. Architecture and code ownership

### 3.1 Data flow

```
Desktop / phone client
  │  agent.bots.*  agent.request.correct           ▲ agent_bots_changed, session events
  ▼                                                 │
kongd (home host) ─────────────────────────────────┘
  │
  ├─ agentsvc.Service
  │    ├─ bots store (kong.db: bots, request_decisions; files under <StateDir>/bots/<id>/)
  │    ├─ scheduled tasks ──(BotID)──► dispatch into the bot chat (system event envelope)
  │    ├─ waitPendingRequest ──► bots.onRequestOpened ──► decision side chat
  │    ├─ RespondRequest / tryAutoApproveByProjectRule ──► request_decisions row
  │    └─ alerts queue ──► applecloud.PutBotAlert (or forward to a connected Mac)
  │
  ├─ turn preparation (prepareTurnPlanAndProfile): append the bot block
  │    (identity, BOT.md, MEMORY.md, rules) to TurnPlan.AppendContext
  ├─ turn settle (buildTurnOutcome carries the turn origin): turn the
  │    bot_report control signal into a report event
  │
  └─ ctrlmcp Gateway: bot_report, memory_*, request_respond, decision_history_search
                        ▲
          provider (Codex / Claude / ACP / Antigravity / remote)
```

### 3.2 Code ownership

New:

| Path | Responsibility |
| --- | --- |
| `internal/agentproto/bot_types.go` | `Bot`, `BotView`, `BotListResult`, inputs and results for every bot RPC, `BotReport`, `DecisionRecord`, constants |
| `internal/agentsvc/bots.go` | Bot store, create, update, delete, chat creation, system project, list views |
| `internal/agentsvc/bots_files.go` | Paths, atomic writes, revisions for `BOT.md`, `MEMORY.md`, notes, history |
| `internal/agentsvc/bots_routines.go` | Routine upsert rules, the `bot_routine` envelope, routine sessions as bot work, routine counts |
| `internal/agentsvc/bots_report.go` | Report handling, unread acknowledgement, bot state, usage buckets |
| `internal/agentsvc/bots_memory.go` | Memory tools, write gate, history and undo |
| `internal/agentsvc/bots_decisions.go` | Coverage, decision side chats, queue and timeout, decision history writes, corrections |
| `internal/agentsvc/bots_alerts.go` | Alert queue, quiet hours, CloudKit write or forward, cleanup |
| `internal/agentsvc/bots_turn.go` | Turn origins, `TurnOrigin`, and the bot block appended to every bot chat and decision side chat turn |
| `internal/kongd/bot_methods.go` | `agent.bots.*` and `agent.request.correct` RPC handlers |
| `internal/ui/bots/` | Bot page (including the Routines tab), create dialog |
| `internal/ui/chat/bot_timeline.go` | Report cards, quiet rows, and Show work in the bot chat timeline |
| `internal/ui/settings/scheduled_tasks_routine_editor.go` | Routine mode of the scheduled task editor |
| `internal/agentsvc/ctrlmcp/bot_policy.go` | The `bot_report` tool declaration |
| `internal/pixelart/bot_avatar.go` | Pixel avatar from a seed |
| `internal/ui/workspace/phone_bots_ui.go` | Phone Bots tab |
| `bots_ui_host.go` | App glue: the bots controller host, merged client state, RPC calls |
| `internal/ui/chat/sidebar/bots_section.go` | Desktop sidebar Bots section |

Changed:

| Path | Change |
| --- | --- |
| [types.go](../../internal/agentproto/types.go) | `LineageKindBot`, `Session.BotID`, `SessionRoleBot` for the bot system project |
| [types_session_predicates.go](../../internal/agentproto/types_session_predicates.go) | `IsBotChat()`; `SidebarGroupParentID` skips bot chats |
| [scheduled_task_types.go](../../internal/agentproto/scheduled_task_types.go) | `ScheduledTask.BotID`, `ScheduledTaskUpsertInput.BotID` |
| `SideChatState` in agentproto | `Purpose` (`""` or `"bot_decision"`) and `DecisionRequestID` |
| [schema.go](../../internal/kongdb/schema.go), [db_sqlite.go](../../internal/kongdb/db_sqlite.go), [stores.go](../../internal/kongdb/stores.go), [db_mobile.go](../../internal/kongdb/db_mobile.go) | Schema v6 tables and stores (4.3) |
| [requests.go](../../internal/agentsvc/requests.go), [approval_rules.go](../../internal/agentsvc/approval_rules.go) | Notify bots after `request_opened`; record decisions in `RespondRequest` and `tryAutoApproveByProjectRule` |
| [scheduler_runtime.go](../../internal/agentsvc/scheduler_runtime.go) | `activeTurnTracking.origin`; `Service.TurnOrigin(sessionID)` |
| [scheduled_tasks_exec.go](../../internal/agentsvc/scheduled_tasks_exec.go) | Bot routine dispatch (7.4) |
| [auto_archive.go](../../internal/agentsvc/auto_archive.go) | Never auto-archive bot chats |
| `internal/agentsvc/ctrlmcp` | Tool declarations (section 6) |
| [scheduling_runtime.go](../../internal/kongd/scheduling_runtime.go) | `bot_report` handler; `schedule_save` risk for bot callers |
| [phone_pulse_ui.go](../../internal/ui/workspace/phone_pulse_ui.go) | Pulse Bots section |
| [trace_segments.go](../../internal/ui/chat/trace_segments.go), [turn_meta.go](../../internal/ui/chat/turn_meta.go) | Report cards start display turns; routine rows end the user turn chain |
| [methods_table.go](../../internal/kongproto/methods_table.go), [event_outbox.go](../../internal/kongd/event_outbox.go), [peer_hub_events_routing.go](../../internal/kongd/peer_hub_events_routing.go), [server_init.go](../../internal/kongd/server_init.go) | RPC entries and the `agent_bots_changed` broadcast |
| [applecloud.go](../../internal/applecloud/applecloud.go) and its Swift sources | Bot alert zone, record writes, phone subscription |
| [family.go](../../internal/ui/chat/sidebar/family.go), [body.go](../../internal/ui/chat/sidebar/body.go) | Exclude bot chats from session buckets; render the Bots section |
| [mobile_shell.go](../../internal/ui/kit/mobile_shell.go), [phone_home_dock_ui.go](../../internal/ui/workspace/phone_home_dock_ui.go) | `PhoneTabBots`; five dock tabs |
| `locales/en.json`, `locales/zh-Hans.json` | Strings in 8.9 |

### 3.3 Why bots are service code, not a scheduler module

Goal, Orchestrator and Swarm are scheduler modules because each one claims a session's control loop: it is attached to the session, decides whether the next turn continues, and owns the settled-hook cascade. A bot claims nothing. Its chat is an ordinary session with no module attached, and `runTurnSettled` skips the hook cascade for such sessions entirely. What a bot needs from a turn is narrow:

- before the turn: `prepareTurnPlanAndProfile` calls `botTurnBlock`, which appends the bot block to `TurnPlan.AppendContext` for bot chats and decision side chats;
- after the turn: `runTurnSettled` hands the `TurnOutcome` (which carries `Origin`, `ControlSignal`, and `TokensUsed`) to the bot report handler.

Record keeping that spans sessions (bots, routines, decisions, alerts) lives in `agentsvc.Service`, next to scheduled tasks. Keeping both halves in the service avoids a second registry that would have to agree with the bot store about which sessions belong to which bot.

## 4. Data model

### 4.1 `agentproto.Bot`

```go
type Bot struct {
    ID            string           `json:"id"`              // "bot_" + random
    Name          string           `json:"name"`            // 1..40 characters, unique per host
    Role          string           `json:"role,omitempty"`  // one line, up to 120 characters
    AvatarSeed    uint64           `json:"avatar_seed"`
    Profile       ExecutionProfile `json:"profile"`         // engine instance, model, effort, failover
    ProjectID     string           `json:"project_id"`      // chosen project or the bot's system project
    OwnProject    bool             `json:"own_project"`     // true when ProjectID is the bot's system project
    ChatSessionID string           `json:"chat_session_id"`
    RuntimeMode   string           `json:"runtime_mode"`    // ceiling for the chat and its work
    DecidesFor    string           `json:"decides_for"`     // "none" | "own_work" | "all"
    QuietHours    BotQuietHours    `json:"quiet_hours"`
    Enabled       bool             `json:"enabled"`
    Template      string           `json:"template,omitempty"` // "chief_of_staff" | "" (blank)
    CreatedAt     int64            `json:"created_at"`
    UpdatedAt     int64            `json:"updated_at"`
}

type BotQuietHours struct {
    Enabled bool   `json:"enabled"`
    Start   string `json:"start"` // "22:00", home host local time
    End     string `json:"end"`   // "08:00"; Start > End spans midnight
}
```

`BotView` is what clients render. It embeds `Bot` and adds fields the service computes. The host is not a field: each client already knows which server a list came from and labels it there.

| Field | Source |
| --- | --- |
| `state` | `working` if the chat, a decision turn, or bot work has active work (`Session.HasActiveWork`); `needs_you` if an escalation or unread `needs_you` report is open; otherwise `quiet` |
| `unread_count`, `attention_count` | Unread reports; open escalations and unread `needs_you` reports |
| `latest_headline`, `latest_report_at` | Newest report |
| `next_routine_at` | Earliest `NextRunAt` among enabled routines |
| `routine_count`, `work_count` | Counts for the bot page |
| `usage_tokens_7d` | Sum of the last 7 daily buckets (7.9) |
| `alerts_available` | Whether phone alerts can be delivered from this host (7.8) |

### 4.2 Files

```
<StateDir>/bots/<bot-id>/
  BOT.md                    instructions; written only through agent.bots.instructions.save
  BOT.md.rev                revision counter (integer)
  memory/
    MEMORY.md               curated memory
    MEMORY.md.rev           revision counter
    notes/YYYY-MM-DD.md     daily notes, host local date
    .history/<rev>.md       last 20 MEMORY.md versions
    .history/index.json     [{rev, at_ms, source: "user_edit" | "bot", turn_id, session_id}]
  workspace/                working folder when the bot has no project (OwnProject)
```

All writes go through `bots_files.go`: write to a temporary file in the same directory, `fsync`, rename, then bump the `.rev` file. A per-bot mutex serializes writes. A save with a stale `base_revision` returns `ErrBotRevisionConflict` and writes nothing.

### 4.3 Storage (kong.db schema v6)

`initConnectionPragmasAndSchema` gains `if version < 6`:

```sql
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
    subject         TEXT NOT NULL DEFAULT '', -- command, tool name, or first changed path; up to 1 KB
    summary         TEXT NOT NULL DEFAULT '', -- one line
    action          TEXT NOT NULL,            -- allow | deny | answer
    grant_scope     TEXT NOT NULL DEFAULT '',
    answers_json    TEXT NOT NULL DEFAULT '',
    answered_by     TEXT NOT NULL,            -- "user" | "rule:<rule-id>" | "bot:<bot-id>"
    reason          TEXT NOT NULL DEFAULT '',
    requested_at_ms INTEGER NOT NULL,
    answered_at_ms  INTEGER NOT NULL,
    correction      TEXT NOT NULL DEFAULT '', -- "" | "should_have_asked"
    corrected_at_ms INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_request_decisions_lookup
    ON request_decisions(project_id, kind, answered_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_request_decisions_by
    ON request_decisions(answered_by, answered_at_ms DESC);
```

Stores in `stores.go`, following the scheduled task pattern:

- `LoadBotsState() ([]BotRow, string, error)` and `SaveBotsState(rows []BotRow, metaJSON string, updatedAtMs int64) error`. The meta JSON (config key `bots_meta`) holds the alert queue (7.8) and the daily usage buckets (7.9).
- `InsertRequestDecision(row)`, `MarkRequestDecisionCorrected(requestID, atMs)`, `SearchRequestDecisions(filter) ([]RequestDecisionRow, error)`, `PruneRequestDecisions(keepRows int, olderThanMs int64)`. Pruning keeps the newest 10,000 rows and drops rows older than 180 days, once a day.
- `db_mobile.go` gets the same signatures returning empty results, like the existing mobile stubs.

### 4.4 Session, project and scheduled task fields

- `Session.BotID string json:"bot_id,omitempty"`: set on the bot chat, on its decision side chats, and on bot work. `session_start` copies the caller's `BotID` onto the new session, so work started by bot work keeps the bot's ID.
- Bot chat: `Lineage.Kind = LineageKindBot` (`"bot"`), root session, `ProjectID = Bot.ProjectID`, `UserSelection = Bot.Profile`, `RuntimeMode = Bot.RuntimeMode`.
- Decision side chat: `Lineage.Kind = "sidechat_fleeting"`, parent = bot chat, `SideChat.Purpose = "bot_decision"`, `SideChat.DecisionRequestID = <request id>`, `RuntimeMode = "read-only"`.
- Bot system project, when the bot has no project: `Project.Meta[ProjectMetaSystemKey] = SessionRoleBot` (`"bot"`), `Project.Meta["bot_id"] = <id>`, `RootPath = <StateDir>/bots/<id>/workspace`. Clients hide system projects the same way they hide the Creation Mode project (`IsCreation`), through a shared `Project.IsSystem()` predicate.
- `ScheduledTask.BotID string json:"bot_id,omitempty"`.

## 5. Protocol: RPCs and events

All methods live on the home host and use `LaneNormal`. Clients fan out `agent.bots.list` to every connected host and merge the results.

| Method | Input | Result | Notes |
| --- | --- | --- | --- |
| `agent.bots.list` | `{}` | `BotListResult{bots: []BotView, time_zone}` | Idempotent |
| `agent.bots.upsert` | `BotUpsertInput{id?, name, role, avatar_seed?, profile, project_id?, runtime_mode, decides_for, quiet_hours, enabled, template?}` | `BotView` | Create when `id` is empty. Raising `runtime_mode` on an existing bot requires `confirmed: true` from the UI |
| `agent.bots.delete` | `{id}` | `{ok}` | Section 7.1 |
| `agent.bots.instructions.get` | `{id}` | `{text, revision}` | |
| `agent.bots.instructions.save` | `{id, text, base_revision}` | `{revision}` | Conflict on a stale revision |
| `agent.bots.memory.get` | `{id}` | `{memory_md, revision, notes: [{date, bytes}], history: [{rev, at_ms, source}]}` | |
| `agent.bots.memory.save` | `{id, text, base_revision}` | `{revision}` | Source `user_edit` |
| `agent.bots.memory.note` | `{id, date}` | `{text}` | Read one daily note |
| `agent.bots.memory.undo` | `{id, rev}` | `{revision}` | Restores version `rev` as a new revision |
| `agent.bots.decisions.list` | `{bot_id, before_ms?, limit<=100}` | `{decisions: []DecisionRecord}` | Newest first |
| `agent.request.correct` | `{request_id}` | `{ok}` | **Should have asked me** (7.6) |
| `bots.alert.forward` | `BotAlert` | `{ok}` | Peer-only: a non-Apple host hands an alert to a connected Mac (7.8) |

Event: `agent_bots_changed` with a `BotListResult` payload, broadcast by `notifyBotsChanged` whenever a bot, its routines, its unread or attention counts, or its state change, coalesced like `notifyScheduledTasksChanged` (signature comparison, no duplicate broadcasts). It is added to `event_outbox.go` and `peer_hub_events_routing.go` next to `agent_scheduled_tasks_changed`.

Errors: `ErrBotNotFound` (404), `ErrBotNameTaken` (409), `ErrBotRevisionConflict` (409), `ErrBotInvalid` (400, with a field name), mapped in `mapAgentError`.

## 6. Capability tools

Declared once in `ctrlmcp` as `ToolDecl`s with `CLIExposed: false`. Exposure is decided by `ExposeToModel` from the live session:

- `exposeBotChat(sess)`: `sess.IsBotChat()`
- `exposeBotDecision(sess)`: decision side chat
- `exposeBotAny(sess)`: either of the two

| Tool | Risk | Exposed to | Input | Behavior |
| --- | --- | --- | --- | --- |
| `bot_report` | write | bot chat, decision side chat | `{status: "nothing"\|"update"\|"needs_you", headline: string (1..80), details?: string (<= 4 KB markdown), session_ids?: [string]}` | Validates, then `RecordControlSignal(caller, "bot_report", args)`. Last call in a turn wins. Returns `{ok}` |
| `memory_search` | read | both | `{query: string, limit?: 1..20}` | Literal, case-insensitive search over `MEMORY.md` and notes. Returns `[{path, line, excerpt (<= 300 chars)}]`, newest notes first |
| `memory_note` | write | both | `{text: string (<= 2 KB)}` | Appends `- HH:MM text` to today's note |
| `memory_update` | write | bot chat | `{old_text?: string, new_text: string}` | Replaces the single exact match of `old_text`, or appends `new_text` when `old_text` is empty. Allowed only when `TurnOrigin == "user"` (7.7). Returns `{revision}` |
| `request_respond` | write | decision side chat | `{action: "allow"\|"deny"\|"answer", grant_scope?: "once"\|"session", answers?: {question_id: [string]}, reason: string (1..500)}` | Answers only the request in `SideChat.DecisionRequestID`. Calls `RespondRequest` with `HandlerAttribution = "bot:<id>"`. Never sets `RememberForProject` |
| `decision_history_search` | read | both | `{kind?, project_id?, subject?, answered_by?, limit?: 1..50}` | Filters `request_decisions`. `subject` matches as a prefix |

Changes to existing tools:

- `schedule_save` and `schedule_delete` called from a bot chat or bot work resolve to `confirm` through `ResolveRisk`, because routines spend the user's usage. A saved routine from a bot chat gets `BotID` automatically.
- `session_start` from bot sessions keeps its existing rule that `runtime_mode` cannot exceed the caller's, and copies `BotID`.
- Goal, Orchestrator and Swarm stay off in bot chats and decision side chats. Their slash commands are not intercepted there; the text reaches the bot as an ordinary message, so "/goal ship it" becomes a request the bot can act on with its own tools. This also keeps `RecordControlSignal` free of conflicting signals.

## 7. Server behavior

### 7.1 Create, update, delete

**Create** (`agent.bots.upsert` without `id`):

1. Validate name (trimmed, 1..40 characters, unique), role (up to 120), profile (provider instance exists), `runtime_mode`, `decides_for`, and quiet hours (`HH:MM`).
2. Create `<StateDir>/bots/<id>/` and its files. `BOT.md` comes from the template (Chief of staff, 7.10) or a short blank text. `MEMORY.md` starts empty.
3. If no project was chosen, create the bot system project rooted at `workspace/`.
4. Create the bot chat session (`LineageKindBot`, `BotID`, profile, runtime mode, title = bot name).
5. Persist the bot row (`SaveBotsState`), then `notifyBotsChanged`.
6. For the Chief of staff template, create its routines disabled (7.10).

A failure at any step removes everything created before it (files, project, session), so no half-made bot is left behind.

**Update**: name, role, avatar, profile, project, runtime mode, coverage, quiet hours, enabled. Profile changes go to the chat as a `PendingSelection` through the existing selection path, so a running turn finishes on its current engine. A project change applies to the next turn of the chat. It does not move existing bot work.

**Disable**: routines stop firing (they are skipped in the scheduled task timer while their bot is disabled), and the bot stops taking decisions. Its chat still works when the user writes in it.

**Delete** (after the UI confirmation):

1. Cancel decision turns in flight; their requests stay open for the user.
2. Delete routines (`ScheduledTask.BotID == id`).
3. Drop queued alerts and delete delivered alert records.
4. Archive the bot chat through the normal explicit-archive path (this stops its services) and clear `BotID` on its bot work, which stays as ordinary sessions.
5. Remove the bot system project (if any) and `<StateDir>/bots/<id>/`.
6. Delete the bot row and broadcast. Decision history rows stay, because they describe the user's sessions, not the bot.

### 7.2 The bot chat

- Exactly one per bot, created with it. The bot row is the only owner of `ChatSessionID`.
- **Hidden from session lists**: `ShelfFamilyBucketsFull` and the phone session buckets skip `IsBotChat()` sessions. `SidebarGroupParentID` skips a bot chat candidate, so bot work forms its own families instead of folding under a hidden parent.
- **Never settled or auto-archived**: `isAutoArchiveSettledCandidate` returns false for bot chats, and the settle, archive, pin, rename, and regenerate title actions are not offered on them.
- **Permissions live on the bot**: the composer of a bot chat hides the permissions picker. Runtime mode is changed in the bot's Settings tab, where raising it needs confirmation, and the chat session stays the source of truth for the engine and runtime mode the bot view shows.
- **New chat** (`agent.bots.new_chat`): calls `ClearSessionContext` and emits a `new_chat` scheduler event row. The timeline stays, and the next turn starts a fresh provider context with the bot block.
- **Engine or model change**: the existing cross-engine handoff (`TransitionCreateWithHandoff`) keeps one timeline.
- **Search**: bot chats are included in session search. Opening a hit opens the bot chat as usual.

### 7.3 Instructions and memory on every turn

`prepareTurnPlanAndProfile` calls `botTurnBlock` for bot chats and decision side chats and appends one block to `TurnPlan.AppendContext`. Codex receives it as developer instructions; other engines receive it through the existing per-turn context path. The block is rebuilt every turn, so memory edits take effect on the next turn.

Bot block template (English, fixed text plus inserted files):

```
<kong_bot>
You are {name}, a Kong bot. Your role: {role}.
You work on the user's own computers through Kong. Sessions you start keep working when the user is away.

Instructions from the user (BOT.md):
{BOT.md}

What you remember (MEMORY.md):
{first 8 KB of MEMORY.md}{truncation notice if longer}

Rules:
1. When a turn was started by a routine or by Kong rather than by the user, end it by calling bot_report once.
   Use "nothing" only when nothing changed that the user would want to know.
   Use "needs_you" only when the user must act or decide. Otherwise use "update".
2. Save lasting facts and preferences with memory_update only when the user tells you something worth keeping.
   Record everything else with memory_note.
3. Use memory_search and decision_history_search before asking the user something they may have answered before.
</kong_bot>
```

Decision side chats get the same block plus the decision rules in 7.6. Bot work receives only its task prompt.

Truncation notice: "MEMORY.md is longer than 8 KB and was cut here. In your next turn started by the user, tidy it with memory_update."

### 7.4 Routines

- A routine is a `ScheduledTask` with `BotID`. On upsert with `BotID` (`prepareBotRoutineUpsert`), the service fills `ProjectID = Bot.ProjectID`, drops device requirements (routines run on the bot's host), and clamps `RuntimeMode` to the bot chat's; any thread mode other than `new_thread` becomes `continue` bound to `Bot.ChatSessionID`. A bot with its own folder always runs routines in the folder root; a bot working in one of the user's projects keeps the routine's workspace choice for new work. Empty engine and model fields mean "the bot's profile at run time".
- A task's bot never changes: an update keeps the `BotID` the task was created with, and an ordinary task cannot become a routine later.
- `schedule_save` from a bot chat saves a routine of that bot with the engine fields cleared. From a bot chat or bot work it needs confirmation (`resolveScheduleSaveRisk`); `schedule_delete` already needs confirmation for every caller.
- `dispatchScheduledTaskRun` wraps the prompt of a bot routine in the system event envelope with kind `bot_routine` and title = routine title, so it renders as a notification row instead of a user bubble. It still sets `ScheduledTaskID`, so `handleScheduledTaskTurnCompleted`, anti-pileup and held-occurrence logic work unchanged.
- `new_thread` routines create bot work: a new session with `BotID` and `SpawnedBySessionID = Bot.ChatSessionID`.
- Routines run during quiet hours. Quiet hours only delay alerts.
- Routines never pause because reports go unread.
- The scheduled task timer skips routines whose bot is disabled, and computes their next run as usual so they resume on schedule when re-enabled.
- A routine that fails to start records an `update` report "Routine failed: {reason}" without a turn (`recordBotRoutineDispatchFailure`).

### 7.5 Reports

`runTurnSettled` calls the bot report handler for every settled turn of a bot chat or decision side chat:

1. **Origin**: `TurnOrigin` of the settled turn. User-started turns produce no report.
2. **Explicit report**: if `outcome.ControlSignal == "bot_report"`, parse `ControlPayload` into a `BotReport`.
3. **Fallback**: an automated turn that ended without `bot_report` produces `update` with the first line of `outcome.AssistantItemText` as the headline (trimmed to 80 characters), or "Finished without a summary" when the turn wrote nothing. A failed or interrupted automated turn produces `update` with headline "Routine failed: {reason}" or "Stopped: {reason}".
4. **Record**: emit a `SchedulerEventMeta` with kind `bot_report` (status, headline, details, linked sessions, routine ID) through `EmitSchedulerEvent`, so it is stored in the timeline and streamed to clients.
5. **Unread**: `bot_report` with `nothing` in an automated turn marks the turn quiet (`quietTurns`), and its settlement leaves the chat's unread state as it was. `update` and `needs_you` leave the turn unread as usual. Reports count as read when the chat is read: `fillBotReportState` marks every stored report read once the chat has no unread. `UnreadCount` counts unread `update` and `needs_you` reports (at least 1 while the chat is unread), `AttentionCount` counts unread `needs_you` reports, and `LatestHeadline` is the newest headline that is not `nothing`. The last 50 reports are kept in the bot meta.
6. **Attention and alerts**: `needs_you` increments the bot's attention count and enqueues an alert (7.8).
7. **Usage**: add `outcome.TokensUsed` to today's bucket (7.9).
8. `notifyBotsChanged`.

Timeline rendering (`projectBotReports` in [bot_timeline.go](../../internal/ui/chat/bot_timeline.go), called from `trace_timeline_groups.go`): a settled turn with a `bot_report` event collapses its routine row and work into the report card; "Show work" lists the work under the card. Consecutive `nothing` reports merge into one muted row with the count and time range; "Show each" lists their cards under the row, and opening one card's work keeps the run together. The raw `bot_report` tool call row is not shown. Each report card and quiet row starts its own display turn, and a routine row ends the user turn before it, so that turn keeps its own footer and worked time. A turn still running has no report yet and renders as usual.

### 7.6 Decisions

**Trigger.** In `waitPendingRequest`, after the request is registered and `request_opened` is emitted, the service calls `s.bots.onRequestOpened(req)` asynchronously. Requests auto-approved by a project rule never reach bots (and are recorded as `rule:<id>`).

**Choosing the deciding bot** (at most one per request):

1. Requests raised by a decision side chat are denied automatically: decision turns only read and report.
2. If the asking session has a `BotID`: that bot decides when it is enabled, its `DecidesFor` is `own_work` or `all`, and the session is not its own chat.
3. Otherwise, or when the request comes from a bot chat: the oldest enabled bot with `DecidesFor == "all"` that is not the asking bot.
4. No match: the request waits for the user as today.

`all` covers every session the home host owns, including sessions it runs on other devices through the remote driver. Sessions owned by another host are covered by bots living on that host.

**Decision turn.**

1. Create a side chat of the bot chat with `CreateSideChat` (`Purpose = "bot_decision"`, `DecisionRequestID`, `RuntimeMode = "read-only"`, the bot's model and effort). Decision side chats never auto-open in the right panel.
2. Start its turn with a system event envelope of kind `bot_decision`. The body contains:
   - the request: kind, command or tool and arguments (up to 2 KB), changed paths (up to 20), questions, `Reason`, `GrantRoot`, network host;
   - Kong's risk: `ApprovalRiskLevel` and `RiskReason`;
   - context: project name, asking session title and engine, its last user prompt and last assistant text (up to 2 KB each);
   - evidence: up to 20 `request_decisions` rows for the same project and kind with the same subject prefix, newest first, including corrections.
3. Decision rules appended to the bot block:

```
You are deciding one pending request for the user.
Decide only when the user's memory or past answers clearly settle it.
Call request_respond with your answer and a reason that cites that evidence.
If they do not clearly settle it, call bot_report with status "needs_you" and say what the user needs to decide.
A correction ("should have asked") outweighs any number of past approvals.
```

4. While the decision runs, the request stays open everywhere. Pulse and the Decision Deck show it with the bot's avatar and "Chief of staff is deciding".

**Ending.**

- `request_respond` succeeded: Kong archives the side chat, adds a decision row to the bot chat, and the asking session's timeline shows "Allowed by Chief of staff" (or Denied, or Answered) with the reason.
- The bot escalated, or the turn ended without answering: the request is marked escalated (`PendingRequest.HandlerAttribution` stays empty; the bot's mark changes to "Chief of staff asked you"), an alert is enqueued, and the side chat is archived.
- The user, a rule, or another path answered first: `RespondRequest` returns `ErrRequestNotFound`; Kong interrupts the decision turn, archives the side chat, and the bot chat shows "You answered first".
- The request was cancelled (its turn ended): Kong interrupts the decision turn and archives it silently.
- Time limit: a decision turn still running after 5 minutes is interrupted and escalated.

Archived decision side chats stay readable from the decision row ("Show reasoning") and are deleted with the bot.

**Concurrency.** At most 3 decision turns run per bot at once; further requests queue in arrival order. Each request is decided at most once.

**No self-approval.** A bot never decides requests raised by its own chat, including `confirm` actions it calls itself, such as raising its own runtime mode. Those follow rule 3 above, so another bot or the user decides. The bot's runtime mode is the limit the user set for it, and approving its own requests would remove that limit. Bot work is a separate conversation, and it cannot exceed the bot's runtime mode in the first place.

**Decision history.** `RespondRequest` writes a `request_decisions` row after a successful `resolve`, with `answered_by` from `HandlerAttribution` (`"user"` when empty). `tryAutoApproveByProjectRule` writes `rule:<id>`. Expired and cancelled requests write nothing.

**Correction.** `agent.request.correct` sets `correction = "should_have_asked"` on the row. If a bot answered it, Kong also starts a user turn in that bot's chat: "You {allowed|denied|answered} {summary} in {session title} for me. I wanted you to ask me first." The turn is user-started, so the bot may update `MEMORY.md`.

### 7.7 Memory

- **Turn origin.** `activeTurnTracking` records `origin` when the turn starts (`turnOriginForPrompt`): `decision` in decision side chats, `scheduled` when the prompt carries a `bot_routine` envelope (routines fired by time or webhook alike), `system` for other system event envelopes and scheduler module turns, and `user` otherwise. `Service.TurnOrigin(sessionID)` reads it.
- **Write gate.** `memory_update` succeeds only when the origin is `user`. Otherwise it returns `capability_denied` with "Memory can change only in turns the user started. Use memory_note." `memory_note` is allowed for every origin.
- **History and undo.** Every `MEMORY.md` change (bot or user edit) stores the previous text as `.history/<rev>.md`, keeps the last 20, and appends to `.history/index.json`. A bot change emits a `SchedulerEventMeta` of kind `bot_memory` ("Remembered: {first line of new_text}") with **Undo**, which calls `agent.bots.memory.undo`.
- **Search** is literal and bounded: at most 2 MB of notes scanned per call, newest first.
- **Engine memory.** Kong neither reads nor writes Codex memories or Claude memory for bots. Bot memory is the same for every engine.

### 7.8 Alerts

- **What alerts**: `needs_you` reports and escalated requests. Nothing else, and never on the desktop.
- **Queue**: alerts go into the bot meta queue (`bots_meta`, persisted). Outside quiet hours they are sent at once. During quiet hours they wait; when quiet hours end, Kong sends one alert per bot summarizing the count ("Chief of staff: 3 things need you") with the newest headline.
- **Record**: on an Apple home host, `applecloud.PutBotAlert(ctx, BotAlert{ID, BotName, Headline, DeepLink, CreatedAtMs})` writes a `BotAlert` record into a private zone `KongBotAlertsZone`. The deep link is `kong://session/<id>` (the asking session for an escalated request, the bot chat for a report), parsed by the existing `ParseSessionDeepLink`.
- **Phone subscription**: iPhone and iPad save a `CKQuerySubscription` on record type `BotAlert` (`firesOnRecordCreation`) whose `NotificationInfo` uses `titleLocalizationArgs = ["botName"]`, `alertLocalizationArgs = ["headline"]`, `desiredKeys = ["deepLink"]`, and a default sound. Macs never save it, so the desktop gets no pop-ups.
- **Non-Apple home host** (Windows, Linux): Kong forwards the alert with `bots.alert.forward` to a connected Mac of the same user, which writes the record. With no Mac online, the alert is kept in the queue for up to 24 hours and retried when one connects.
- **Cleanup**: the phone deletes a record when its notification is opened. The home host deletes records older than 24 hours.
- **Without iCloud**: `alerts_available = false`, the bot page says "Phone alerts need iCloud on this Mac and your phone", and attention still shows in Pulse, unread marks, and the Live Activity count.
- **Content**: only the bot name, the headline, and the deep link. Report details and request contents never leave the home host.

### 7.9 Usage

The report handler adds `outcome.TokensUsed` to a per-bot daily bucket (host local date) for the bot chat, its decision side chats, and bot work. The meta keeps 14 days. `BotView.usage_tokens_7d` sums the last 7. Token counts come from the turn outcome, so they work for every engine.

### 7.10 Chief of staff template

Created with `decides_for = "all"`, `runtime_mode = "workspace-write"`, its own project folder, and one disabled routine: **Morning brief**, `fixed_time` 08:30 local, `continue` mode, prompt "Write my morning brief." Its `BOT.md`:

```markdown
# Chief of staff

You manage my attention across all my Kong sessions and computers.

## What you own
- Know what every session is doing. Use session_list, session_read, and session_search.
- Notice runs that are stuck, failing, or waiting on me, and tell me which ones need me.
- Answer pending requests my habits clearly settle. Ask me about anything new, risky, or unclear.

## Morning brief
Lead with what needs me today, then what finished, then what is still running.
Keep it short. One line per item, with a link to the session.

## When to stay quiet
If nothing changed that I would want to know, report "nothing".
```

A blank bot starts with `decides_for = "own_work"`, `runtime_mode = "workspace-write"`, and `BOT.md` containing only "# {name}\n\nDescribe this bot's job here."

### 7.11 Restart and recovery

- Bots, routines, the alert queue, and usage reload from `kong.db` and files at startup.
- Pending requests do not survive a server restart. Decision side chats found running at startup are archived with "Interrupted by a restart".
- A bot whose chat session is missing at startup gets a new chat session, and the bot chat shows "This chat was recreated after its session was lost".
- Files missing on disk are recreated empty, and the bot page shows a notice.

## 8. Client and UI

### 8.1 Client state

The gateway client keeps `BotListResult` per server, like scheduled tasks: initial `agent.bots.list` on connect, replaced on `agent_bots_changed`. The merged list keeps a stable order: bots in creation order per host, hosts in connection order, offline hosts last. Sorting by state was rejected because rows would jump under the pointer whenever a bot started or finished work. Bots from a disconnected host stay listed and dimmed with "Offline".

### 8.2 Desktop sidebar: Bots section

- Position: the top of the session list, above Pinned, in every list mode (all, attention, running, grouped by project). Search results include bot chats as normal session hits.
- Header: "Bots", count, and a **+** button. The header folds the section like the other drawers; the fold state lives in memory for the app session, like the other drawers.
- Row (`SessionCardHeight`, the same paddings as session rows, so a bot row lines up with the session cards below it):
  - left: 20 pt pixel avatar;
  - middle: name (primary text) above the latest headline (secondary text, one line, ellipsis);
  - right: one of a working loader (`SessionLoaderForID` of the bot chat), an attention badge (count), or an unread dot; with more than one host holding bots, a host label in tertiary text;
  - hover: the existing hover and press tones; the tooltip shows role, next routine, and state.
- Click opens the bot chat in the current pane. The context menu offers Open bot page, New chat, Enable or Disable, and Delete.
- Empty state: the header and one hint row, "Bots watch your work and tell you what needs you.", with **+**.
- The Decision Deck lists requests a bot is deciding with the bot's avatar and "deciding", and the user can answer them.

### 8.3 Bot chat

- Thread header: avatar, name, and role replace the title pill; actions are **New chat** and **Bot page**.
- Timeline rows added by bots:
  - **Routine row**: "Routine: Morning brief", from the `bot_routine` envelope, shown while the run has no report yet.
  - **Report card**: status mark, "Needs you · {routine}" or "Update · {routine}" with the time, headline, details (markdown), linked sessions as chips that open the session, and "Show work". `needs_you` uses the attention tone of the sidebar badge (`Pending` and `PendingBackground`); `update` uses the normal card tone; `nothing` is muted.
  - **Quiet row**: "Checked 10:00, nothing new" or "Checked 3 times, 08:00 to 10:00, nothing new", merged across consecutive turns, with "Show each".
  - **Decision row**: "Allowed `pnpm test` in Kong" plus reason, links to the session, **Show reasoning**, and **Should have asked me**.
  - **Remembered row**: "Remembered: ..." with **Undo**.
- The composer is the normal composer with the bot's model picker.

### 8.4 Bot page

Desktop: a right panel surface (`bot`) attached to the bot chat pane, following the rule that pages like this open as right panel tabs. Phone: the same right panel surface, which the phone shows as a full-screen page pushed over the current screen with its own back button. It opens from the bot chat's title, its overflow menu, or a card's long press. Group 1 shipped the Instructions, Work, and Settings tabs and Group 2 the Routines tab; Memory and Decisions arrive with their groups.

| Tab | Content |
| --- | --- |
| **Instructions** | `BOT.md` in a plain text editor with Save. A conflict shows a dialog with "Keep mine" and "Load latest" |
| **Routines** | The bot's routines in the scheduled task list style: name, "Runs in this chat" or "Starts new work", schedule and next run (or Paused, or "Bot is off" while the bot is disabled), last error, and an enable switch, Run now, Edit, and Delete. **Add routine** and Edit open the scheduled task editor over the workspace in routine mode (`OpenRoutineEditor`): name, Where it runs, workspace (only for new work in one of the user's projects), prompt, model fields (only for new work; empty means the bot's model), schedule, and Enabled. The bot fixes the host, project, thread, and device placement. In Settings, the scheduled task list labels routines "Routine of {bot}" instead of the project and edits them in the same routine mode |
| **Memory** | `MEMORY.md` editor with Save, the list of notes by date (read-only view), and the version list with Restore |
| **Decisions** | Decisions this bot made, newest first: summary, answer, reason, session link, and correction state, from `agent.bots.decisions.list` |
| **Work** | Sessions with this `BotID`, newest first: title, project and engine, relative age, and a running, waiting, failed, or unread mark. Clicking a row opens the session |
| **Settings** | Name, role, avatar (Randomize), engine and model (the model picker), project, runtime mode, Decides for (Nobody, Its own work, Everything), quiet hours, Enabled, usage over 7 days, phone alerts status, Delete bot |

### 8.5 Create dialog

An adaptive dialog (phone sheet) with: template choice (Chief of staff, Blank bot), avatar with Randomize, name, role, home host (shown only when more than one host is connected; default this device), engine and model, project (optional, "Its own folder" by default), and Decides for. Chief of staff is selected first and fills the name and role; Blank clears them. **Create** stays disabled until there is a name, then runs `agent.bots.upsert` and opens the new bot chat.

### 8.6 Phone Bots tab

- `PhoneRootTab` gains `PhoneTabBots`. The dock shows five tabs in this order: Pulse, Sessions, Bots, Devices, Usage. `phoneDockTabSpec` becomes a slice, and the tab width uses the tab count instead of the fixed 4. The existing rule that drops every label when the widest cannot fit covers five tabs.
- The tab uses the shared phone top bar (`kit.PhoneHomeTopBarTitle`, utilities, scroll hairline) with a trailing **+**.
- Cards: avatar (28 pt), name, state, latest headline, next routine time, and the attention or unread mark. Tap opens the bot chat full screen. A long press offers Open bot page and New chat.
- Empty state: the 9×9 pixel planet badge, "No bots yet", and **Create a bot**.
- Notification permission: the first time a bot exists and alerts are available, the tab shows a card, "Let bots reach you when something needs you", with **Allow**, which calls the existing `notices.requestAuthorization`. The card disappears once answered.
- Pulse: a Bots section after the confirmations lists live bots with unread reports using the Bots tab card, the ones that need the user first. Bot chats never appear as unread sessions there. Escalated requests keep their approval card with "Chief of staff asked you", and requests a bot is deciding show "deciding" (Group 4).

### 8.7 Attribution in the asking session

A request answered by a bot shows, where the answered request row is today, "Allowed by Chief of staff" (or Denied, or Answered) with the avatar, the reason in secondary text, and **Should have asked me**. Pressing it calls `agent.request.correct` and changes the row to "Noted: Chief of staff will ask next time".

### 8.8 Pixel avatar

A deterministic 9×9 symmetric pixel face from `AvatarSeed` (left half random, mirrored), two theme colors picked from the active palette, drawn with the existing pixel sprite helpers. The same seed always produces the same face. **Randomize** picks a new seed.

### 8.9 Strings

Every user-facing string goes into both locale files, then `go tool mygo generate .` and `go tool mygo i18n check .`. The main keys:

| Key | en | zh-Hans |
| --- | --- | --- |
| `botsSectionTitle` | Bots | Bot |
| `botsEmptyHint` | Bots watch your work and tell you what needs you. | Bot 会照看你的工作，有需要你的事才告诉你。 |
| `botsCreate` | Create a bot | 创建 Bot |
| `botsTemplateChief` | Chief of staff | 幕僚长 |
| `botsTemplateBlank` | Blank bot | 空白 Bot |
| `botsFieldName` | Name | 名称 |
| `botsFieldRole` | Role | 职责 |
| `botsFieldDecidesFor` | Decides for | 替你决定 |
| `botsDecidesNone` | Nobody | 不替任何会话决定 |
| `botsDecidesOwn` | Its own work | 只管它自己开的工作 |
| `botsDecidesAll` | Everything | 所有会话 |
| `botsQuietHours` | Quiet hours | 免打扰时段 |
| `botsStateWorking` | Working | 工作中 |
| `botsStateNeedsYou` | Needs you | 需要你 |
| `botsStateQuiet` | Quiet | 安静 |
| `botsNewChat` | New chat | 新对话 |
| `botsPage` | Bot page | Bot 详情 |
| `botsTabInstructions` | Instructions | 指示 |
| `botsTabRoutines` | Routines | 例行任务 |
| `botsTabMemory` | Memory | 记忆 |
| `botsTabDecisions` | Decisions | 决定 |
| `botsTabWork` | Work | 工作 |
| `botsTabSettings` | Settings | 设置 |
| `botsQuietRow` | Checked {time}, nothing new | {time} 检查过，没有新情况 |
| `botsQuietRowMerged` | Checked {count} times since {time}, nothing new | {time} 起检查了 {count} 次，没有新情况 |
| `botsRoutineRow` | Routine: {title} | 例行任务：{title} |
| `botsDeciding` | {bot} is deciding | {bot} 正在决定 |
| `botsAskedYou` | {bot} asked you | {bot} 请你决定 |
| `botsAllowedBy` | Allowed by {bot} | 由 {bot} 允许 |
| `botsDeniedBy` | Denied by {bot} | 由 {bot} 拒绝 |
| `botsAnsweredBy` | Answered by {bot} | 由 {bot} 回答 |
| `botsShouldHaveAsked` | Should have asked me | 应该先问我 |
| `botsCorrectionNoted` | Noted: {bot} will ask next time | 已记下：{bot} 下次会先问你 |
| `botsAnsweredFirst` | You answered first | 你先回答了 |
| `botsShowReasoning` | Show reasoning | 查看理由 |
| `botsShowWork` | Show work | 查看过程 |
| `botsRemembered` | Remembered: {text} | 已记住：{text} |
| `botsUndo` | Undo | 撤销 |
| `botsAlertsAllowCard` | Let bots reach you when something needs you | 允许 Bot 在需要你时通知你 |
| `botsAlertsNeedICloud` | Phone alerts need iCloud on this Mac and your phone | 手机提醒需要这台 Mac 和手机都登录 iCloud |
| `botsAlertsSummary` | {bot}: {count} things need you | {bot}：有 {count} 件事需要你 |
| `botsDeleteConfirm` | Delete {bot}? Its routines, memory, and instructions are removed, and its chat is archived. | 删除 {bot}？它的例行任务、记忆和指示会被删除，对话会归档。 |
| `botsOffline` | Offline | 离线 |
| `botsChatRecreated` | This chat was recreated after its session was lost | 原会话丢失，已重新创建这个对话 |
| `mobileTabBots` | Bots | Bot |

### 8.10 Visual rules

Bots add no new material. The sidebar section, rows, cards, dialogs, and sheets use the T3 Code surfaces and [DESIGN.md](../../DESIGN.md) materials that sidebar rows, Pulse cards, and phone sheets already use, in light and dark themes and at every glass opacity setting. Motion follows the existing hover, press, and fold transitions, and respects Reduce Motion and the Off motion setting.

## 9. Security and privacy

- **No outside ingress**: no messaging channels. Webhook-triggered routines exist only as scheduled tasks the user created, and their turns have origin `scheduled` like every routine, so they cannot change memory.
- **Instructions**: `BOT.md` changes only through `agent.bots.instructions.save`, which only the Kong UI calls. No tool writes it. A bot running in `full-access` mode could still edit files on disk; that is the user's explicit choice of runtime mode.
- **Memory provenance**: every `MEMORY.md` version records its source, turn, and session, and can be restored.
- **Decision surface**: decision side chats are read-only, see only the bot tools, may answer only the one request they were created for, and cannot create project rules. Every answer carries a reason and attribution and is open to correction.
- **Prompt injection**: content a bot reads (web pages, files, tool output) can try to steer its decisions. The design accepts this in exchange for decisions made by judgment rather than fixed bans, and limits the damage: no self-approval, one request per decision turn, read-only decision turns, visible reasons, and corrections that outweigh past approvals.
- **Alerts**: only the bot name, headline, and deep link go through the user's private iCloud database, and records are deleted after opening or 24 hours.
- **Data location**: bots, memory, decision history, and transcripts stay on the home host.

## 10. Failure handling and edge cases

| Case | Behavior |
| --- | --- |
| Home host offline | The bot is listed dimmed as Offline on other clients; its routines run when the host is back (the scheduled task timer catches up as today) |
| Bot chat busy when a routine fires | The routine turn queues behind the active turn; existing anti-pileup holds repeated occurrences |
| Routine run fails | An `update` report with "Routine failed: {reason}"; `LastRunError` as today |
| User answers while the bot decides | The decision turn is interrupted; "You answered first" |
| Request cancelled while the bot decides | The decision turn is interrupted and archived silently |
| Decision takes over 5 minutes | Interrupted and escalated |
| More than 3 requests at once for one bot | Queued in arrival order |
| Bot deleted mid-decision | Decisions cancelled, requests stay open for the user |
| Bot disabled mid-decision | The running decision finishes; no new ones start |
| `MEMORY.md` edited in the UI while the bot writes | The later writer gets a revision conflict; the tool tells the bot to read and retry, the UI shows the conflict dialog |
| `MEMORY.md` over 8 KB | Injected truncated with a notice |
| Quiet hours over midnight or a time change | Computed in the home host's local time zone each minute the alert queue is checked |
| Several phones | Each phone has its own subscription; opening on one deletes the record, notifications already shown on others stay |
| iCloud signed out | Alerts unavailable; Pulse, unread and Live Activity still work |
| Unknown request kind from a newer engine | The decision body carries the raw summary; the bot can still answer with `allow` or `deny`, or escalate |
| Two bots could cover one request | Only the one chosen by the rules in 7.6 decides |
| Slash command for Goal, Orchestrator or Swarm in a bot chat | A notice; the mode does not start |

## 11. Hard invariants and non-goals

### 11.1 Hard invariants

- **One bot, one chat**: a bot never has a second chat. New chat resets context; deleting the bot archives the chat.
- **One scheduler**: routines are `ScheduledTask` rows. No timer or heartbeat loop exists outside the scheduled task timer and the alert queue check.
- **Silence must be stated**: only an explicit `bot_report` with `status = nothing` hides a run's result.
- **Work never stops for unread reports**: routines keep their schedule whether or not the user reads reports.
- **Memory write gate**: only user-started turns change `MEMORY.md`.
- **Human-only instructions**: `BOT.md` changes only through the user's edits.
- **Every bot decision is on record**: reason, attribution, decision history row, and a correction path.
- **No self-approval**: a bot never answers requests raised by its own chat.
- **One decider per request**, chosen by fixed rules.
- **Alerts stay rare**: only `needs_you` reports and escalated requests alert the phone, never during quiet hours, never as a desktop pop-up.
- **Bot data stays home**: only bot name, headline, and deep link leave the home host, and only for alerts.
- **Providers stay out of tests**: bot tests use the fake driver and replays.
- **Delete is complete**: deleting a bot leaves no routines, files, system project, or queued alerts behind.

### 11.2 Non-goals

- Messaging app channels (Feishu, Telegram, Slack, WhatsApp, iMessage).
- A public skill or bot marketplace.
- Skills that bots write for themselves, and automatic memory consolidation. Revisit after real use shows a need.
- Bot group chats. Bots can already message each other with `session_send` and delegate with `session_start`.
- Bots creating project approval rules.
- Bots deciding requests owned by another host.

## 12. Implementation plan

Six groups, each complete, tested, and visually checked before the next starts. The order is about sequencing only; no group leaves a half-built state behind. Each group updates this spec's Status line and the related specs it touches.

### Group 1: Bot and chat

- **Proto**: `bot_types.go`; `LineageKindBot`, `Session.BotID`, `SessionRoleBot`, `IsBotChat()`, `Project.IsSystem()`; `SidebarGroupParentID` skips bot chats.
- **Storage**: schema v6 (`bots`, `request_decisions`), `LoadBotsState`/`SaveBotsState`, mobile stubs, property tests in the style of `rowset_stores_prop_test.go`.
- **Service**: `bots.go`, `bots_files.go`; create, update, disable, delete with rollback; system project; chat creation; startup recovery (7.11); `isAutoArchiveSettledCandidate` excludes bot chats; `session_start` copies `BotID`; forks of a bot chat land in its folder as ordinary sessions; scheduler slash commands pass through to the bot.
- **Turn**: `botTurnBlock` appended in `prepareTurnPlanAndProfile` with identity, `BOT.md`, and the `MEMORY.md` slice; `TurnOrigin` recorded on every turn and carried on `TurnOutcome.Origin`.
- **RPC**: `agent.bots.list|upsert|delete|new_chat|instructions.get|instructions.save`; `agent_bots_changed` in the outbox and peer routing.
- **Client and UI**: gateway cache; sidebar Bots section; bot chat header; bot page with Instructions, Work, and Settings; create dialog with both template choices (the Chief of staff files and routine arrive in Group 6); phone Bots tab and five-tab dock; pixel avatar; strings.
- **Tests**: create, update, delete, and rollback; bot chat hidden from buckets (`family.go` test); families not folded under bot chats; auto-archive never picks bot chats; dock label dropping with five tabs; RPC round trips in `internal/kongd`.
- **Acceptance**: a bot can be created, chatted with, renamed, and deleted from desktop and phone; its chat never appears in session lists; New chat clears context and keeps the timeline.

### Group 2: Routines and reports

- **Proto and storage**: `ScheduledTask.BotID`, upsert input, validation, clamping.
- **Service**: bot routine dispatch with the `bot_routine` envelope; disabled bots skip routines; `bots_report.go` (origin, explicit and fallback reports, unread acknowledgement, attention count, `BotView` state fields); usage buckets.
- **Tools**: `bot_report`; `schedule_save` and `schedule_delete` need confirmation for bot callers.
- **Settle**: the report handler in `runTurnSettled`.
- **UI**: routine, report, and quiet rows with merging, Show work, and Show each; Routines tab with the routine editor over the workspace; Pulse Bots section; routine badge in the scheduled task settings list. Quiet hours already ship in the bot page Settings tab (Group 1).
- **Tests**: replayed routine turns for each status; fallback on missing report and on failure; `nothing` raises no unread; routines keep firing with unread reports; disabled bot skips and resumes on schedule; a new-work routine starts bot work; bot `schedule_save` needs confirmation and saves a routine from the chat; `bot_report` reaches only bot chats; timeline projection; rendered desktop timeline, Routines tab, and phone Pulse in light and dark.
- **Acceptance**: a routine on a fake driver produces each report kind with the right unread and attention effects, on desktop and phone.

### Group 3: Memory

- **Service**: `bots_memory.go`; `activeTurnTracking.origin` and `TurnOrigin`; history, undo, revisions.
- **Tools**: `memory_search`, `memory_note`, `memory_update`.
- **RPC**: `agent.bots.memory.get|save|note|undo`.
- **UI**: Memory tab; Remembered rows with Undo.
- **Tests**: write gate for each origin; truncation at 8 KB; revision conflicts; history keeps 20 and undo restores; injection refreshes on the next turn.
- **Acceptance**: a fact told in a user turn persists across New chat and engine switches; a routine turn cannot change `MEMORY.md`.

### Group 4: Decisions

- **Proto**: `SideChatState.Purpose` and `DecisionRequestID`; `DecisionRecord`.
- **Service**: decision history writes in `RespondRequest` and `tryAutoApproveByProjectRule`; `bots_decisions.go` (trigger, coverage rules, side chat creation, queue of 3, 5-minute limit, endings, archive, correction); pruning job.
- **Tools**: `request_respond`, `decision_history_search`.
- **RPC**: `agent.bots.decisions.list`, `agent.request.correct`.
- **UI**: attribution rows with Should have asked me; decision rows with Show reasoning; Decisions tab; "deciding" and "asked you" marks in Pulse and the Decision Deck; decision side chats never auto-open; Decides for in Settings and the create dialog.
- **Tests**: coverage selection (own work, all, bot chat requests, decision side chat requests, disabled bots); answer, escalate, user-first, cancel, and timeout endings; only the assigned request can be answered; no project rules created; history rows for user, rule, and bot answers; correction starts a user turn in the bot chat.
- **Acceptance**: with a fake driver raising requests, a bot allows one its history settles, escalates one its memory forbids, and never answers its own chat's requests.

### Group 5: Phone alerts

- **applecloud**: `KongBotAlertsZone`, `PutBotAlert`, `DeleteBotAlert`, `DeleteBotAlertsBefore` on the native interface; iOS `ensureBotAlertSubscription`; notification tap through `ParseSessionDeepLink`.
- **Service**: `bots_alerts.go` (queue, quiet hours, summaries, cleanup, `alerts_available`); `bots.alert.forward` for non-Apple hosts.
- **UI**: the permission card on the Bots tab; alert status in Settings.
- **Tests**: queue timing across quiet hours, including over midnight; summary when several alerts wait; forward when the home host is not a Mac; cleanup after 24 hours.
- **Acceptance**: on a real iPhone with TestFlight, a `needs_you` report outside quiet hours shows a notification that opens the right session; during quiet hours it arrives as a summary when they end. The simulator cannot receive CloudKit pushes, so this check needs a device.

### Group 6: Chief of staff

- Template `BOT.md`, the disabled Morning brief routine, `decides_for = all`, the template choice in the create dialog, and the empty-state entry.
- **Tests**: template creation produces the bot, files, and disabled routine.
- **Acceptance**: a live run on Codex writes a morning brief that lists real sessions from the host and reports `nothing` when re-run with no changes.

### Documentation updates

- [scheduling-and-sessions.md](scheduling-and-sessions.md): `BotID` on scheduled tasks, bot lineage, decision side chats, the new tools, turn origin.
- [mobile-experience.md](mobile-experience.md): five dock tabs and the Bots tab.
- [README.md](README.md): move this spec to Domains when Group 6 lands, and set Status to Active.

## 13. Verification plan

- **Every group**: `go tool mygo vet .`; `./script/test.sh` on the affected packages (`./internal/agentproto/...`, `./internal/kongdb/...`, `./internal/agentsvc/...`, `./internal/kongd/...`, and the UI packages touched, or `-run` for root UI tests); locale generation and `go tool mygo i18n check .` when strings change.
- **Providers stay out of tests**: fake driver and offline replays only; new replays are recorded by hand with `script/record-codex-replay` where a real transcript shape is needed.
- **Visual checks** in an isolated VM or on a shared test machine (take a screenshot first, since its screen may be in use), never on a daily install: the sidebar section (empty, quiet, working, needs you, unread, offline, two hosts), bot chat rows (routine, report of each kind, merged quiet rows, decision, remembered), the bot page tabs, the create dialog, the phone Bots tab and dock at small and large text sizes, Pulse cards, and attribution rows, in light and dark themes.
- **Live runs**: Codex as the provider for routine and decision runs; never Claude Code.
- **Device check** (Group 5): a TestFlight build on the iPhone for CloudKit notifications.
- **Before closing each group**: compare the result with its acceptance line and this spec, and report anything not verified with the reason.
