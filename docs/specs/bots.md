# Bots (the user's assistant, and optional extra bots)

- **Status**: In progress (2026-12-14). Redesigned on 2026-12-14 around one main assistant after a comparison with OpenAI Dots and Claude Duet. Groups 1 (bot and chat) and 2 (routines and reports) are built; Group 3 (the assistant) is being built; groups 4 to 6 are not yet built. Sections 1 to 11 give the design, section 12 the implementation plan, and section 13 the verification plan.
- **Domain**: The user's assistant: one always-there agent with one permanent conversation that watches all of the user's sessions, briefs them, keeps a heartbeat on what changed, reports only when something matters, learns from what the user tells it, decides on the user's behalf from memory and habits, and reaches the phone when something needs the user. Extra bots for separate jobs are an advanced option.
- **Product link**: another path to the existing [PRODUCT.md](../../PRODUCT.md) vision, not a change to it. The assistant is how Kong manages the user's attention: it addresses Core Problems 1 (losing the big picture), 3 (work stalls when you step away), 4 (unaccountable automation), and 6 (noisy tools).
- **Related Specs**: [scheduling-and-sessions.md](scheduling-and-sessions.md), [mobile-experience.md](mobile-experience.md), [generative-ui.md](generative-ui.md)

## 1. Background and goals

### 1.1 What the industry converged on

Since August 2026 every large lab has shipped an always-on agent: SpaceXAI Grok Bot (Aug 11), Meta Muse (Sep 8), OpenAI Dots (Sep 29), Claude Duet (Oct 21), Gemini Spark, and Microsoft Autopilot (built on OpenClaw, rolling out from Nov 17). The open-source references are OpenClaw and Hermes Agent (both MIT) and OpenBot (PolyForm Noncommercial, so none of its code may be copied into Kong). OpenClaw and Hermes are TypeScript and Python, so Kong borrows their design, not their code.

The consumer products agree on the product form, and Kong follows them:

| Aspect | Dots and Claude Duet | Kong |
| --- | --- | --- |
| How many | One personal agent per person ("Each member can create one personal dot"); setup asks for a name and a look, or for apps to connect | One main assistant that is always there, started with one press. Extra bots are an advanced option |
| Main screen | One conversation. Dots adds an Activity view (in progress, scheduled, completed); Duet adds Tasks and Make tabs | One conversation plus an Activity panel (needs you, running, scheduled, done) |
| Configuration | By talking: "Tell Claude once what it can do without asking"; schedules are asked for in chat | By talking; settings keep only name, look, brief time, heartbeat, quiet hours, and pause. Model, permissions, project, and instructions sit under Advanced |
| Proactive | On by default: Duet sends a morning brief and checks connected apps every few hours; Dots researches in the background | On by default: a morning brief and a heartbeat every 30 minutes, silent unless something matters |
| Reaching the user | Phone notifications; Dots can also text, Slack, or email | Phone notifications through the user's iCloud |
| Approvals | Inside the task: "shows you what it's about to do and waits for your approval" | Decisions from memory and past answers, asked when unsure, every answer recorded with a reason |
| Memory | Ask "what do you know about me" and correct it in chat | Same, plus a readable `MEMORY.md` with history and undo |

The engineering patterns Kong takes from the field:

| Pattern | Seen in | Kong decision |
| --- | --- | --- |
| A named agent with one permanent conversation | Grok Bot, Hermes Bot Mode, Dots, Duet | One bot, one chat (7.2) |
| A computer that stays on | All cloud products | The user's own always-on hosts, already in Kong |
| A first hello instead of a setup screen | OpenClaw's bootstrap ritual sends "Wake up, my friend!" after onboarding and injects `BOOTSTRAP.md` only until it has run once: keep it short, the user's request comes first, never narrate files or progress, no generic greeting. Hermes Agent's onboarding plays a short scripted greeting and carries the run's rules in a hidden opening turn, so the system prompt stays the same; one or two plain sentences, no praise, no exclamation marks, real data only, and a greeting already in the chat is not said again | On Start the assistant introduces itself in its chat from a hidden `bot_hello` turn: who it is, what it watches, how often it checks in, one line on what needs the user now from real sessions, and one question. The hello is a message, not a report, and its work never shows once it is sent (7.10) |
| A heartbeat that stays silent when nothing matters | OpenClaw's heartbeat runs every 30 minutes over a checklist, skips the run when the checklist is empty, and drops replies that say nothing needs attention | A heartbeat every 15 minutes by default, changeable in Settings or by asking in chat, over what changed and a watch list. Because most heartbeats run no model, Kong can check more often than OpenClaw. Kong compares sessions first, asks System One whether a change matters, and runs the bot's model only then (7.12). Routines report `nothing`, `update`, or `needs_you` (7.5) |
| The owner's agent can run the whole product | OpenClaw gives the owner's agent one `openclaw` tool for setup and repair (config, agents, models and providers, channels, plugins, restart; `src/agents/tools/openclaw-delegate-tool.ts`). It is owner-only, sub-agents never get it (`src/security/dangerous-tools.ts`, `docs/tools/subagents/tool-policy.md`), and its changes apply without approval under Full Access | The assistant, and only the assistant, gets `kong_api`: everything the user can do in the Kong app, on any of their computers (6.1). Looking is free; a change in a turn the user did not start waits for the user's OK |
| Memory as plain files the user can edit | OpenClaw, Muse, Hermes | `MEMORY.md` plus daily notes (7.7) |
| Scheduled runs may not write long-term memory | OpenClaw memory audit | Memory write gate (7.7) |
| Decisions on the user's behalf, checked and recorded | Muse's separate gatekeeper agent, Dots' automatic review | Decision turns in a separate conversation, every answer recorded with a reason (7.6) |
| Messaging apps as the interface | OpenClaw, Hermes, Dots | Not adopted. Kong's own desktop and phone apps are the only interface |
| Public skill marketplace | OpenClaw ClawHub (hundreds of malicious skills) | Not adopted |

### 1.2 Goals

1. The assistant is there from the first launch. One press starts it, and it says hello at once: who it is, what it does, and what needs the user right now.
2. It works without being set up: a morning brief and a heartbeat that stay silent unless something matters. A heartbeat with nothing new runs no model.
3. The user shapes it by talking to it, not by filling forms or editing files. The assistant can do anything the user can do in Kong, so asking it is always enough.
4. Everything it does is visible in one place: reports, running and scheduled work, decisions with reasons, memory changes with undo.
5. Only things that need the user reach the phone, never during quiet hours.
6. It works with every engine Kong drives, on the user's own computers and repositories, in the user's language.

### 1.3 What Kong already has

Multi-engine sessions with handoff, side chats, scheduled tasks (`fixed_time`, `once`, `interval`, `webhook`) with engine, model and device per task, the scheduler module hook chain (`BeforeTurnStart`, `OnApprovalRequest`, `OnStepObserved`, `OnTurnSettled`), control tools recorded onto the turn outcome (`RecordControlSignal`), pending requests with risk levels (`ApprovalRiskLevel`, `RiskReason*`), answer attribution (`HandlerAttribution`), project approval rules, cross-session tools, device placement, the phone app with Pulse and Live Activities, and a CloudKit bridge on Apple devices. Bots are built from these pieces; no second scheduler, store, or session model is added.

## 2. Concepts and user experience

### 2.1 Terms

| Term | Meaning |
| --- | --- |
| **Bot** | A named agent record: identity, instructions, profile, coverage, quiet hours, language. |
| **Assistant** | The user's main bot (`Bot.Main`). At most one per host; clients show one (8.1). Its default name is the localized word for "Assistant", and the user can rename it. |
| **Extra bot** | A bot that is not the assistant, created from the advanced menu for a separate job. It starts with blank instructions and no routines. |
| **Home host** | The computer that stores the bot and runs its chat. Normally an always-on Mac. |
| **Bot chat** | The bot's single permanent session (`Lineage.Kind = "bot"`). |
| **Bot work** | Sessions the bot started, and the sessions those start. They carry the bot's ID. |
| **Routine** | A scheduled task bound to a bot (`ScheduledTask.BotID`). |
| **Brief** | The assistant's daily routine: what needs the user, what finished, what is still running. |
| **Heartbeat** | A bot's interval routine (`Bot.HeartbeatTaskID`, every 15 minutes by default) that goes over what changed in the user's sessions and its watch list. Kong does the cheap part first, so most heartbeats end without running any model (7.12). Heartbeats do not run during quiet hours. |
| **Watch list** | What a bot keeps an eye on between heartbeats, kept with `bot_watch`: up to 20 items, each looked at on its own pace (such as every hour for a pull request) or whenever the user's sessions change. |
| **System One** | Kong's small, fast classifier model (Jev). The heartbeat asks it whether a change matters before waking the bot's own model. |
| **Report** | The result of an automated bot turn: `nothing`, `update`, or `needs_you`. |
| **Activity** | The panel that shows what the bot needs from the user, what it is doing, what is scheduled, and what it finished. |
| **Decision turn** | A short, read-only side conversation of the bot that answers one pending request or escalates it. |
| **Decision history** | Every answered request on the host, with who answered and any correction. |
| **Escalation** | A request or report the bot hands to the user. Only escalations alert the phone. |

### 2.2 Main flows

1. **Meet**: the top of the desktop sidebar always shows the assistant. Before it exists the row reads "Assistant · Get started". Opening it shows the introduction in the pane: what the assistant does, where it runs, and **Start**. On the phone the Assistant tab shows the same introduction.
2. **Start**: pressing **Start** creates the assistant on this device (on the phone, on the connected computer shown in the introduction; hosts are listed by name, so the first one is always the same), with the brief at 08:30 and a heartbeat every 15 minutes, and opens its chat. The assistant starts working at once and its first message is a short hello in the user's language, for example: "Hi, I'm Assistant. I keep an eye on your sessions on all your computers and tell you only what needs you. I check in every 15 minutes and send a morning brief at 08:30." followed by one line on what needs the user now, or that nothing does, and "What should I keep an eye on?". No report card, no prompt, and no list of steps shows for it. The chat offers three suggestions to send: "What needs me today?", "Check CI every hour", and "Running tests doesn't need my approval".
3. **Talk**: the user writes in the chat like any chat. Asking for a schedule ("brief me at 9 instead") makes the assistant change its routines. Asking it to keep an eye on something ("tell me when the release session finishes", "check PR 12 every hour") adds an item to its watch list. Telling it a rule or preference makes it remember (Group 5). **New chat** clears the working context but keeps the history on screen.
4. **Heartbeat, nothing new**: every 15 minutes Kong compares the user's sessions with the last heartbeat. When nothing changed and no watch item is due, or System One judges the changes unimportant, the heartbeat ends without running the assistant's model and the chat shows nothing; Activity shows the last heartbeat and how often the model ran today. When the assistant does wake and finds nothing worth saying, the chat shows one muted line, "Checked 14:00, nothing new". No unread mark, no alert.
5. **Brief or update**: a report card appears in the chat, the assistant gets an unread mark, and it shows in the Bots section of Pulse. No alert.
6. **Needs you**: a release is blocked on a decision only the user can make. A highlighted card appears, the sidebar row and the Assistant tab show the attention badge, Pulse counts it, and the phone receives a notification (Group 4), unless it is quiet hours, in which case the notification waits until they end.
7. **Activity**: pressing the assistant's name in the chat header opens Activity: Needs you, Running, Heartbeat with the watch list, Scheduled, and Done. Scheduled lists the brief and any other routine with a switch each. The gear opens Settings.
8. **Decision, answered or escalated** (Group 6): a worker session asks to run `pnpm test`. The assistant sees the user allowed this 23 times in this project and never denied it, allows it, and the worker's timeline shows "Allowed by {name}" with that reason. A request memory forbids is escalated to the user.
9. **Correction** (Group 6): the user presses **Should have asked me** on a bot answer. Kong records the correction, and the bot chat receives a turn from the user so the bot can update its memory.
10. **Extra bot**: the assistant row's menu offers **New bot**. A short dialog asks for a name, a role, a model, and a project. The extra bot appears under the assistant in the sidebar and in the Assistant tab's bot switcher on the phone, and works the same way without default routines.
11. **Pause and delete**: Settings has **Pause** (routines stop, the chat still answers). Advanced has **Delete**. Deleting the assistant returns the sidebar row to "Get started"; sessions it started stay.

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
  │    (identity, language, BOT.md, MEMORY.md, rules) to TurnPlan.AppendContext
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
| `internal/agentsvc/bots_routines.go` | Routine upsert rules, the `bot_routine` envelope, routine sessions as bot work, routine counts, the quiet hours rule for interval routines |
| `internal/agentsvc/bots_assistant.go` | The assistant's defaults: its `BOT.md`, the brief, the heartbeat, the hello |
| `internal/agentsvc/bots_heartbeat.go` | The heartbeat: session changes, due watch items, the System One check, the prompt, early heartbeats, and `bot_watch` |
| `internal/agentsvc/bots_report.go` | Report handling, unread acknowledgement, bot state, recent reports, usage buckets |
| `internal/agentsvc/bots_memory.go` | Memory tools, write gate, history and undo |
| `internal/agentsvc/bots_decisions.go` | Coverage, decision side chats, queue and timeout, decision history writes, corrections |
| `internal/agentsvc/bots_alerts.go` | Alert queue, quiet hours, CloudKit write or forward, cleanup |
| `internal/agentsvc/bots_turn.go` | Turn origins, `TurnOrigin`, and the bot block appended to every bot chat and decision side chat turn |
| `internal/kongd/bot_methods.go` | `agent.bots.*` and `agent.request.correct` RPC handlers |
| `internal/kongd/kongapi.go`, `kongapi_params.json` | `kong_api` (6.1) and the parameters of every method it can call, generated by `TestKongAPIParamsAreCurrent` in `kongapi_params_test.go` |
| `internal/ui/bots/` | Introduction, Activity panel and its Settings view, extra bot dialog, delete and permission dialogs |
| `internal/ui/chat/bot_timeline.go` | Report cards, quiet rows, Show work, and the folded live status row in the bot chat timeline |
| `internal/ui/settings/scheduled_tasks_routine_editor.go` | Routine mode of the scheduled task editor |
| `internal/agentsvc/ctrlmcp/bot_policy.go` | The `bot_report` tool declaration |
| `internal/pixelart/bot_avatar.go` | Pixel avatar from a seed |
| `internal/ui/workspace/phone_bots_ui.go` | Phone Assistant tab |
| `bots_ui_host.go` | App glue: the bots controller host, merged client state, RPC calls |
| `internal/ui/chat/sidebar/bots_section.go` | Desktop sidebar: the assistant row and extra bot rows |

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
| `internal/agentsvc/ctrlmcp` | Tool declarations (section 6) and `NoEnginePrompt` |
| [scheduling_runtime.go](../../internal/kongd/scheduling_runtime.go) | `bot_report` handler; `schedule_save` risk for bot callers |
| [phone_pulse_ui.go](../../internal/ui/workspace/phone_pulse_ui.go) | Pulse Bots section |
| [trace_segments.go](../../internal/ui/chat/trace_segments.go), [turn_meta.go](../../internal/ui/chat/turn_meta.go) | Report cards start display turns; routine rows end the user turn chain |
| [methods_table.go](../../internal/kongproto/methods_table.go), [event_outbox.go](../../internal/kongd/event_outbox.go), [peer_hub_events_routing.go](../../internal/kongd/peer_hub_events_routing.go), [server_init.go](../../internal/kongd/server_init.go) | RPC entries and the `agent_bots_changed` broadcast |
| [applecloud.go](../../internal/applecloud/applecloud.go) and its Swift sources | Bot alert zone, record writes, phone subscription |
| [family.go](../../internal/ui/chat/sidebar/family.go), [body.go](../../internal/ui/chat/sidebar/body.go) | Exclude bot chats from session buckets; render the assistant rows |
| [mobile_shell.go](../../internal/ui/kit/mobile_shell.go), [phone_home_dock_ui.go](../../internal/ui/workspace/phone_home_dock_ui.go) | `PhoneTabBots` (labelled Assistant); five dock tabs |
| `locales/en.json`, `locales/zh-Hans.json` | Strings in 8.10 |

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
    Main          bool             `json:"main,omitempty"`  // the assistant; at most one per host
    Language      string           `json:"language,omitempty"` // UI language when created or last saved: "en", "zh-Hans"
    Profile       ExecutionProfile `json:"profile"`         // engine instance, model, effort, failover
    ProjectID     string           `json:"project_id"`      // chosen project or the bot's system project
    OwnProject    bool             `json:"own_project"`     // true when ProjectID is the bot's system project
    ChatSessionID string           `json:"chat_session_id"`
    RuntimeMode   string           `json:"runtime_mode"`    // ceiling for the chat and its work
    DecidesFor    string           `json:"decides_for"`     // "none" | "own_work" | "all"
    QuietHours    BotQuietHours    `json:"quiet_hours"`
    Enabled       bool             `json:"enabled"`
    CreatedAt     int64            `json:"created_at"`
    UpdatedAt     int64            `json:"updated_at"`
    HeartbeatTaskID string         `json:"heartbeat_task_id,omitempty"` // the bot's heartbeat routine (7.12)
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
| `latest_headline`, `latest_report_at`, `latest_report_status` | Newest report of any status, except that an unread `needs_you` report stays the latest until the user reads it, so a later quiet check cannot hide it. Clients show a `nothing` report as "Checked {time}, nothing new" in the user's language instead of its headline |
| `recent_reports` | The 10 newest reports (`id`, `status`, `headline`, `routine_title`, `turn_id`, `at_ms`, `unread`) for Activity |
| `next_routine_at` | Earliest `NextRunAt` among enabled routines other than the heartbeat |
| `routine_count`, `work_count` | Counts; the heartbeat is not counted as a routine |
| `watch` | The watch list: `[{id, text, every_minutes?, added_at_ms, last_checked_ms?}]` (7.12) |
| `heartbeat` | `{last_at_ms, last_woke, checks_today, wakes_today}`: what the latest heartbeat did, and how many heartbeats ran and how many woke the model today |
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

- `LoadBotsState() ([]BotRow, string, error)` and `SaveBotsState(rows []BotRow, metaJSON string, updatedAtMs int64) error`. The meta JSON (config key `bots_meta`) holds the reports (7.5), the alert queue (7.8), the daily usage buckets (7.9), and each bot's heartbeat state: its watch list, what each session looked like at the last heartbeat, and today's counts (7.12).
- `InsertRequestDecision(row)`, `MarkRequestDecisionCorrected(requestID, atMs)`, `SearchRequestDecisions(filter) ([]RequestDecisionRow, error)`, `PruneRequestDecisions(keepRows int, olderThanMs int64)`. Pruning keeps the newest 10,000 rows and drops rows older than 180 days, once a day.
- `db_mobile.go` gets the same signatures returning empty results, like the existing mobile stubs.

Bot rows are stored as JSON in `data_json`, so `Main` and `Language` need no schema change. A row written before the redesign has neither: it loads as an extra bot in the language of the next save.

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
| `agent.bots.upsert` | `BotUpsertInput{id?, name, role, avatar_seed?, main?, language?, profile, project_id?, runtime_mode, decides_for, quiet_hours, enabled, confirmed?}` | `BotView` | Create when `id` is empty. An update starts from the bot as it is, so fields left out keep their values. `main` is read only on create; a second assistant on one host returns `ErrBotMainExists`. Raising `runtime_mode` on an existing bot requires `confirmed: true` from the UI |
| `agent.bots.delete` | `{id}` | `{ok}` | Section 7.1 |
| `agent.bots.new_chat` | `{id}` | `{ok}` | Section 7.2 |
| `agent.bots.instructions.get` | `{id}` | `{text, revision}` | |
| `agent.bots.instructions.save` | `{id, text, base_revision}` | `{revision}` | Conflict on a stale revision |
| `agent.bots.watch.add` | `{id, text, every_minutes?}` | `{ok}` | Adds one watch item with `bot_watch`'s limits and gives a bot without a heartbeat one (7.12); how the assistant sets up another bot's checks through `kong_api` (6.1) |
| `agent.bots.watch.remove` | `{id, item_id}` | `{ok}` | Removes one watch item; the remove button in Activity (8.5) |
| `agent.bots.memory.get` | `{id}` | `{memory_md, revision, notes: [{date, bytes}], history: [{rev, at_ms, source}]}` | |
| `agent.bots.memory.save` | `{id, text, base_revision}` | `{revision}` | Source `user_edit` |
| `agent.bots.memory.note` | `{id, date}` | `{text}` | Read one daily note |
| `agent.bots.memory.undo` | `{id, rev}` | `{revision}` | Restores version `rev` as a new revision |
| `agent.bots.decisions.list` | `{bot_id, before_ms?, limit<=100}` | `{decisions: []DecisionRecord}` | Newest first |
| `agent.request.correct` | `{request_id}` | `{ok}` | **Should have asked me** (7.6) |
| `bots.alert.forward` | `BotAlert` | `{ok}` | Peer-only: a non-Apple host hands an alert to a connected Mac (7.8) |

Event: `agent_bots_changed` with a `BotListResult` payload, broadcast by `notifyBotsChanged` whenever a bot, its routines, its unread or attention counts, its reports, or its state change, coalesced like `notifyScheduledTasksChanged` (signature comparison, no duplicate broadcasts). It is in `event_outbox.go` and `peer_hub_events_routing.go` next to `agent_scheduled_tasks_changed`.

Errors: `ErrBotNotFound` (404), `ErrBotNameTaken` (409), `ErrBotMainExists` (409), `ErrBotRevisionConflict` (409), `ErrBotInvalid` (400, with a field name), mapped in `mapAgentError`.

## 6. Capability tools

Declared once in `ctrlmcp` as `ToolDecl`s with `CLIExposed: false`. Exposure is decided by `ExposeToModel` from the live session:

- `exposeBotChat(sess)`: `sess.IsBotChat()` (`bot_watch` uses this)
- `exposeBotDecision(sess)`: decision side chat
- `exposeBotAny(sess)`: either of the two

| Tool | Risk | Exposed to | Input | Behavior |
| --- | --- | --- | --- | --- |
| `bot_report` | write | bot chat, decision side chat | `{status: "nothing"\|"update"\|"needs_you", headline: string (1..80), details?: string (<= 4 KB markdown), session_ids?: [string]}` | Validates, then `RecordControlSignal(caller, "bot_report", args)`. Last call in a turn wins. Returns `{ok}`. Marked `NoEnginePrompt`, so engines run it without their own approval prompt at every runtime mode; a prompt would hold the routine until someone answered |
| `bot_watch` | write | bot chat | `{action: "list"\|"add"\|"remove", text?: string (1..200), every_minutes?: 0 or >= 15, id?: string}` | Lists, adds, or removes a watch item and returns `{watch: [...]}`. `every_minutes` is how often an item needs an outside look; 0 means it only concerns the user's sessions. At most 20 items. Adding an item to a bot without a heartbeat gives it one (7.12). `NoEnginePrompt` |
| `kong_api` | read or write | the assistant's chat only (`Service.IsAssistantChat`) | `{action: "find"\|"describe"\|"call", query?, method?, params?: object, host?, why?: string (<= 200)}` | Everything the user can do in the Kong app (6.1). `NoEnginePrompt`, because Kong asks the user itself |
| `memory_search` | read | both | `{query: string, limit?: 1..20}` | Literal, case-insensitive search over `MEMORY.md` and notes. Returns `[{path, line, excerpt (<= 300 chars)}]`, newest notes first |
| `memory_note` | write | both | `{text: string (<= 2 KB)}` | Appends `- HH:MM text` to today's note. `NoEnginePrompt` |
| `memory_update` | write | bot chat | `{old_text?: string, new_text: string}` | Replaces the single exact match of `old_text`, or appends `new_text` when `old_text` is empty. Allowed only when `TurnOrigin == "user"` (7.7). Returns `{revision}`. `NoEnginePrompt` |
| `request_respond` | write | decision side chat | `{action: "allow"\|"deny"\|"answer", grant_scope?: "once"\|"session", answers?: {question_id: [string]}, reason: string (1..500)}` | Answers only the request in `SideChat.DecisionRequestID`. Calls `RespondRequest` with `HandlerAttribution = "bot:<id>"`. Never sets `RememberForProject` |
| `decision_history_search` | read | both | `{kind?, project_id?, subject?, answered_by?, limit?: 1..50}` | Filters `request_decisions`. `subject` matches as a prefix |

### 6.1 `kong_api`: the assistant can do what the user can do

The user decided on 2026-12-14 that the assistant should be able to do everything the user can do, and that only the assistant has this power. Kong's control plane is its RPC method table (`internal/kongproto/methods_table.go`), the same calls the apps make, so `kong_api` reaches those methods instead of a growing list of hand-made tools:

- **find** matches the query words against method names and descriptions and returns up to 30 `{method, description, changes}`. Without a query it lists every method by area.
- **describe** returns a method's description, whether it changes anything, whether this computer serves it, and its parameters as JSON Schema from `kongapi_params.json`. That file is generated from the handlers' source: the generator follows each method's payload to the value it is decoded into and turns that type, with its field comments, into a schema. `TestKongAPIParamsAreCurrent` fails when the file is stale (`KONG_UPDATE_KONG_API_PARAMS=1` rewrites it), so a new or changed method is documented in the same change. A few methods decode in ways the generator cannot follow and fall back to their description.
- **call** runs a method. On this computer it goes through the server's own dispatch as the user at the desktop would (a same-user local caller), with a handler panic turned into an error; whatever the call attached that throwaway caller to, such as a session it created with `attach`, is released when it returns. With `host` it runs on that computer through its live Kong connection, resolved like `remote_exec`. Results over 48 KB come back as a truncated preview.
- **Wiring is out of reach**: event streams, reverse calls (`client.*`), the `wsfs` file-sync protocol, OAuth callbacks, mesh internals, tickets for live connections, and calls forwarded for an attached workspace (`workspace.capability`) are not things the user does, and kong_api refuses them (`kongAPIPlumbing`). It refuses `server.stop` too: a stopped Kong stays stopped until someone at that computer opens it again.
- **Looking versus changing**: a method whose last segment is a reading verb (`list`, `get`, `status`, `search`, and so on) only looks and always runs at once. Any other method changes something. `test` and `models` are not reading verbs: a provider probe sends the saved API key to whatever address the call names. The rule is `kongproto.MethodChanges`, shared by the tool and the chat's step labels.
- **The runtime mode is the limit**: a change needs the assistant's chat at `full-access`, since changes in Kong reach past any workspace. Below it kong_api only looks, and a change is refused with a note that the user can raise the runtime mode under Advanced. This keeps the rule of 11 that lowering a bot's runtime mode limits what it can do.
- **Who decides a change** (the user's choice): in a turn the user directs (`TurnUserDirected`: they started it or wrote into it) the assistant does what was asked at once. In any other turn (the heartbeat, the brief, the hello) a change waits for the user: `RequestCapabilityConfirmation` shows Kong's approval card in the assistant's chat with the assistant's one-line `why`, the method, and the computer ("Allow this change in Kong?", Decline or Allow). The card always goes to the user; no bot decides it (7.6).
- **Only the assistant**: `ExposeToModel` offers the tool in the assistant's own chat only, and the handler checks the caller again, so extra bots, decision side chats, and the work the assistant starts never get it. Ordinary sessions with full access could still reach the same methods through the `kong` command line in their shell, as they could already edit Kong's files; the user chose not to block that on the server (2026-12-14), because it would not be a real wall while sessions have full access.
- **Changing a bot** with `agent.bots.upsert` and an `id` changes only the fields the call names; the rest keep their values (`Service.BotUpsertBase`). In the first live run a rename that sent only the name paused the bot and cleared its quiet hours, and the assistant had to ask again to put them back.
- **Setting up another bot**: `agent.bots.upsert` makes it with no routines. Its regular checks go on its watch list with `agent.bots.watch.add`, which gives it a real heartbeat (7.12); a routine the assistant made up would run the model every time. The assistant's block (7.3) and the upsert method's description both say so, because in the first live run the assistant made its own "Heartbeat" routine for a new bot.
- **In the chat** the step reads "Looked up what Kong can do", "Read from Kong: {method}", "Changed in Kong: {method}", or "Tried in Kong: {method}" when it failed or was declined. Codex reaches `kong_api`, like the other long-blocking tools, through a second server entry, `kong-ctrlmcp-direct` (`buildCodexThreadConfigWithShellEnv`); the chat folds that name into `kong-ctrlmcp`, so these labels and the bot chat's handling of `bot_report` hold on Codex too. Codex keeps a tool's result in the step's text rather than its output, cut short when long, so the label goes by the method (`kongproto.MethodChanges`) and never by the result.

`NoEnginePrompt` on a `ToolDecl` marks a write tool whose only effect is on the caller's own Kong state. The gateway advertises it with `readOnlyHint` in `tools/list`, which is the only way to make Codex run an MCP tool without asking.

Changes to existing tools:

- `schedule_save` from a bot chat saves a routine of that bot. In a turn the user directs (`TurnUserDirected`: the user started it, or steered a message into it, as during the hello or a routine) it is an ordinary write: the user just asked for it in the chat. In an automated turn the user has not written into, or from bot work, it resolves to `confirm` through `ResolveRisk`, because routines spend the user's usage and nobody asked. `schedule_delete` already needs confirmation for every caller.
- `session_start` from bot sessions keeps its existing rule that `runtime_mode` cannot exceed the caller's, and copies `BotID`.
- Goal, Orchestrator and Swarm stay off in bot chats and decision side chats. Their slash commands are not intercepted there; the text reaches the bot as an ordinary message, so "/goal ship it" becomes a request the bot can act on with its own tools. This also keeps `RecordControlSignal` free of conflicting signals.

## 7. Server behavior

### 7.1 Create, update, delete

**Create** (`agent.bots.upsert` without `id`):

1. Validate name (trimmed, 1..40 characters, unique), role (up to 120), profile (provider instance exists), `runtime_mode`, `decides_for`, quiet hours (`HH:MM`), and language. With `main`, refuse when this host already has an assistant (`ErrBotMainExists`).
2. Create `<StateDir>/bots/<id>/` and its files. `BOT.md` is the assistant's text (7.10) for the assistant and a short blank text for an extra bot. `MEMORY.md` starts empty.
3. If no project was chosen, create the bot system project rooted at `workspace/`.
4. Create the bot chat session (`LineageKindBot`, `BotID`, profile, runtime mode, title = bot name).
5. Persist the bot row (`SaveBotsState`), then `notifyBotsChanged`.
6. For the assistant, create the brief and the heartbeat and start the hello (7.10).

A failure in steps 1 to 5 removes everything created before it (files, project, session), so no half-made bot is left behind. A failure in step 6 is logged; the assistant exists and the user can add routines by asking.

Clients create the assistant with `runtime_mode = "full-access"` (Kong's default for every session), `decides_for = "all"`, its own folder, the default quiet hours, and the engine and model new sessions use. An extra bot gets `decides_for = "own_work"` and the same runtime mode.

**Update**: name, role, avatar, language, profile, project, runtime mode, coverage, quiet hours, enabled. Profile changes go to the chat as a `PendingSelection` through the existing selection path, so a running turn finishes on its current engine. A project change applies to the next turn of the chat. It does not move existing bot work. `main` never changes after create.

**Pause** (`enabled = false`): routines stop firing (they are skipped in the scheduled task timer while their bot is paused), and the bot stops taking decisions. Its chat still works when the user writes in it.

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
- **Permissions live on the bot**: the composer of a bot chat hides the permissions picker. Runtime mode is changed under Advanced in the bot's Settings, where raising it needs confirmation, and the chat session stays the source of truth for the engine and runtime mode the bot view shows.
- **New chat** (`agent.bots.new_chat`): calls `ClearSessionContext` and emits a `new_chat` scheduler event row, which reads "New chat" in the user's language. The next turn starts a fresh provider context with the bot block. Clearing records `Session.ContextClearedAtMs`, and no turn from before it is handed to a model again: the next turn carries no handoff on any engine, and a later engine switch hands on only the turns since (`collectSessionTurnsForHandoff`). Moving the bot to another folder also opens a new provider thread, but keeps the conversation and hands it to that thread. The whole conversation from before stays in the timeline on every client, with its reports and the divider (7.11): a bot chat's `ClearSessionContext` moves its provider threads to `Session.EarlierThreads` instead of dropping them, and the chat's history is those threads, oldest first, then the active one. Deleting the bot deletes the earlier threads with the rest.
- **Engine or model change**: the existing cross-engine handoff (`TransitionCreateWithHandoff`) keeps one timeline.
- **Search**: bot chats are included in session search. Opening a hit opens the bot chat as usual.

### 7.3 Instructions, language, and memory on every turn

`prepareTurnPlanAndProfile` calls `botTurnBlock` for bot chats and decision side chats and appends one block to `TurnPlan.AppendContext`. Codex receives it as developer instructions; other engines receive it through the existing per-turn context path. The block is rebuilt every turn, so memory edits take effect on the next turn.

Bot block template (English, fixed text plus inserted values):

```
<kong_bot>
You are {name}, a Kong bot. Your role: {role}.
You work on the user's own computers through Kong. Sessions you start keep working when the user is away.
{assistant only, not in decision side chats:} You are the user's assistant: you can do anything they can do in Kong with kong_api, such as making a new bot, adding a project, or changing a setting, on any of their computers. When they ask for something, do it rather than telling them where to click. A bot checks on things through its watch list, which gives it a heartbeat: to have a bot keep an eye on something, add it there with agent.bots.watch.add rather than making a routine for it.
Write to the user in {language name}, unless they write to you in another language.

Instructions from the user (BOT.md):
{BOT.md}

What you remember (MEMORY.md):
{first 8 KB of MEMORY.md}{truncation notice if longer}

Rules:
1. When a turn was started by a routine or by Kong rather than by the user, finish your work first, then call bot_report once as the very last step, unless the turn says otherwise. Its headline and details must say the same as your final message.
   Use "needs_you" when anything in the report needs the user to act or decide.
   Use "nothing" only when nothing changed that the user would want to know. Otherwise use "update".
2. Save lasting facts and preferences with memory_update only when the user tells you something worth keeping.
   Record everything else with memory_note.
3. Use memory_search and decision_history_search before asking the user something they may have answered before.
4. Name sessions, bots, projects, and anything else in Kong by their names, never by ID. In bot_report, put session IDs in session_ids so they show as links.
</kong_bot>
```

`{language name}` is the English name of `Bot.Language` ("Simplified Chinese", "English"); without a language the line is left out. Decision side chats get the same block plus the decision rules in 7.6. Bot work receives only its task prompt.

Truncation notice: "MEMORY.md is longer than 8 KB and was cut here. In your next turn started by the user, tidy it with memory_update."

### 7.4 Routines

- A routine is a `ScheduledTask` with `BotID`. On upsert with `BotID` (`prepareBotRoutineUpsert`), the service fills `ProjectID = Bot.ProjectID`, drops device requirements (routines run on the bot's host), and clamps `RuntimeMode` to the bot chat's; any thread mode other than `new_thread` becomes `continue` bound to `Bot.ChatSessionID`. A bot with its own folder always runs routines in the folder root; a bot working in one of the user's projects keeps the routine's workspace choice for new work. Empty engine and model fields mean "the bot's profile at run time".
- A task's bot never changes: an update keeps the `BotID` the task was created with, and an ordinary task cannot become a routine later.
- `dispatchScheduledTaskRun` wraps the prompt of a bot routine in the system event envelope with kind `bot_routine` and title = routine title, so it renders as a notification row instead of a user bubble. It still sets `ScheduledTaskID`, so `handleScheduledTaskTurnCompleted`, anti-pileup and held-occurrence logic work unchanged.
- `new_thread` routines create bot work: a new session with `BotID` and `SpawnedBySessionID = Bot.ChatSessionID`.
- **Quiet hours**: `interval` routines of a bot (the heartbeat and any other interval routine) are skipped while the bot's quiet hours are on, and resume with the first occurrence after they end. Other routines (the brief, anything the user scheduled for a fixed time) run during quiet hours; quiet hours only delay their alerts.
- Routines never pause because reports go unread.
- The scheduled task timer skips routines whose bot is paused, and computes their next run as usual so they resume on schedule.
- A routine that fails to start records an `update` report "Routine failed: {reason}" without a turn (`recordBotRoutineDispatchFailure`).

### 7.5 Reports

`runTurnSettled` calls the bot report handler for every settled turn of a bot chat or decision side chat:

1. **Origin**: `TurnOrigin` of the settled turn. User-started turns produce no report.
2. **Explicit report**: if `outcome.ControlSignal == "bot_report"`, parse `ControlPayload` into a `BotReport`.
3. **Fallback**: an automated turn that ended without `bot_report` produces `update` with the first line of `outcome.AssistantItemText` as the headline (trimmed to 80 characters), or "Finished without a summary" when the turn wrote nothing. A failed or interrupted automated turn produces `update` with headline "Routine failed: {reason}" or "Stopped: {reason}".
4. **Record**: emit a `SchedulerEventMeta` with kind `bot_report` (status, headline, details, linked sessions, routine ID) through `EmitSchedulerEvent`, so it is stored in the timeline and streamed to clients.
5. **Unread**: the reports own a bot chat's unread state. The settlement of an automated turn (any origin but the user and the hello) never touches unread (`BotReportOwnsUnread`), on every engine; recording an `update` or `needs_you` report marks the chat unread, and a `nothing` report, or a run the user stopped, leaves it as it was. Unread so follows the reports alone, whatever runs are queued or still working behind the one that reported: in the first review a `needs_you` report was marked read because another routine was queued behind its run. Starting a turn normally reads a session, but an automated turn starting in a bot chat leaves its unread state alone (`botTurnKeepsUnread`, also in the Antigravity driver), so the next heartbeat never reads a report the user has not seen. Reports count as read when the chat is read: `fillBotReportState` marks every stored report read once the chat has no unread. `UnreadCount` counts unread `update` and `needs_you` reports (at least 1 while the chat is unread), `AttentionCount` counts unread `needs_you` reports, and `LatestHeadline`, `LatestReportAt`, and `LatestReportStatus` describe the newest report, or the newest unread `needs_you` report while there is one. The last 50 reports are kept in the bot meta; the newest 10 are `recent_reports`.
6. **Attention and alerts**: `needs_you` increments the bot's attention count and enqueues an alert (7.8).
7. **Usage**: add `outcome.TokensUsed` to today's bucket (7.9).
8. `notifyBotsChanged`.

Timeline rendering is in 8.4.

### 7.6 Decisions

**Trigger.** In `waitPendingRequest`, after the request is registered and `request_opened` is emitted, the service calls `s.bots.onRequestOpened(req)` asynchronously. Requests auto-approved by a project rule never reach bots (and are recorded as `rule:<id>`).

**Choosing the deciding bot** (at most one per request):

1. Requests raised by a decision side chat are denied automatically: decision turns only read and report. A `kong_api` confirmation (6.1) always waits for the user and never reaches a bot.
2. If the asking session has a `BotID`: that bot decides when it is enabled, its `DecidesFor` is `own_work` or `all`, and the session is not its own chat.
3. Otherwise, or when the request comes from a bot chat: the assistant if it has `DecidesFor == "all"` and is not the asking bot, else the oldest enabled extra bot with `DecidesFor == "all"` that is not the asking bot.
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

4. While the decision runs, the request stays open everywhere. Pulse and the Decision Deck show it with the bot's avatar and "{name} is deciding".

**Ending.**

- `request_respond` succeeded: Kong archives the side chat, adds a decision row to the bot chat, and the asking session's timeline shows "Allowed by {name}" (or Denied, or Answered) with the reason.
- The bot escalated, or the turn ended without answering: the request is marked escalated (`PendingRequest.HandlerAttribution` stays empty; the bot's mark changes to "{name} asked you"), an alert is enqueued, and the side chat is archived.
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
- **Queue**: alerts go into the bot meta queue (`bots_meta`, persisted). Outside quiet hours they are sent at once. During quiet hours they wait; when quiet hours end, Kong sends one alert per bot summarizing the count ("{name}: 3 things need you") with the newest headline.
- **Record**: on an Apple home host, `applecloud.PutBotAlert(ctx, BotAlert{ID, BotName, Headline, DeepLink, CreatedAtMs})` writes a `BotAlert` record into a private zone `KongBotAlertsZone`. The deep link is `kong://session/<id>` (the asking session for an escalated request, the bot chat for a report), parsed by the existing `ParseSessionDeepLink`.
- **Phone subscription**: iPhone and iPad save a `CKQuerySubscription` on record type `BotAlert` (`firesOnRecordCreation`) whose `NotificationInfo` uses `titleLocalizationArgs = ["botName"]`, `alertLocalizationArgs = ["headline"]`, `desiredKeys = ["deepLink"]`, and a default sound. Macs never save it, so the desktop gets no pop-ups.
- **Non-Apple home host** (Windows, Linux): Kong forwards the alert with `bots.alert.forward` to a connected Mac of the same user, which writes the record. With no Mac online, the alert is kept in the queue for up to 24 hours and retried when one connects.
- **Cleanup**: the phone deletes a record when its notification is opened. The home host deletes records older than 24 hours.
- **Without iCloud**: `alerts_available = false`, Settings says "Phone alerts need iCloud on this Mac and your phone", and attention still shows in Pulse, unread marks, and the Live Activity count.
- **Content**: only the bot name, the headline, and the deep link. Report details and request contents never leave the home host.

### 7.9 Usage

The report handler adds `outcome.TokensUsed` to a per-bot daily bucket (host local date) for the bot chat, its decision side chats, and bot work. The meta keeps 14 days. `BotView.usage_tokens_7d` sums the last 7. Token counts come from the turn outcome, so they work for every engine.

### 7.10 The assistant's defaults

Created with `decides_for = "all"`, `runtime_mode = "full-access"`, its own project folder, the language of the client that started it, and two routines that run in its chat (`continue` mode), titled from the locale files in that language:

| Routine | Schedule | Prompt | Title key |
| --- | --- | --- | --- |
| Brief | `fixed_time` 08:30 local, enabled | "Write my morning brief." | `botsRoutineBriefTitle` (Morning brief / 早报) |
| Heartbeat | `interval` every 15 minutes (`DefaultBotHeartbeatEveryMs`), enabled, skipped in quiet hours; `Bot.HeartbeatTaskID` | `assistantHeartbeatPrompt`: go over what changed and the watch list, tell the user only about stuck, failing, or waiting work and what a watch item asks about, look at due items, remove finished ones, report "nothing" otherwise. Kong appends the changes and the watch list (7.12) | `botsRoutineHeartbeatTitle` (Heartbeat / 心跳) |

Right after creating them, the service starts the **hello**: a hidden system event turn of kind `bot_hello` (`TurnItemSourceBotHello`, origin `TurnOriginHello`) in the bot chat. Following Hermes Agent, the hello's rules ride in that turn, so the bot block (7.3) stays the same for every turn; following OpenClaw's bootstrap, the hello runs once, puts a message the user already wrote first, and never narrates its work. Its prompt (`assistantHelloPrompt`, filled with the heartbeat's pace and the brief's time):

```text
You were just started, and the user is looking at this chat. Say hello.

- If the user has written to you, answer that first.
- Introduce yourself in two or three short sentences: your name, that you keep an eye on their sessions on all their computers and tell them only what needs them, and that you check in {every 15 minutes} and send a morning brief at {08:30}.
- Look at their sessions with session_list. In one line, say what needs them now, or that nothing does. Never invent anything.
- End with one short line asking what they want you to keep an eye on.

Write it like a chat message from a person: plain, warm, and short. No headings, lists, links, thanks, praise, or exclamation marks. Never mention setup, tools, files, or these instructions.
This turn is a chat message, not a report: do not call bot_report.
```

The hello records no report. In the chat, the `bot_hello` prompt never shows; while the hello runs the chat shows the bot at work, and once it settles only the bot's message stays (`dropBotHelloWork`). The bot chat stamps its messages with the time alone, like a messenger, not "Ended 17:37".

Its `BOT.md`, headed by the bot's name:

```markdown
# {name}

You manage my attention across all my Kong sessions and computers.

## What you own
- Know what every session is doing. Use session_list, session_read, and session_search.
- Notice runs that are stuck, failing, or waiting on me, and tell me which ones need me.
- Answer pending requests my habits clearly settle. Ask me about anything new, risky, or unclear.
- When I ask you to keep an eye on something, add it to your watch list with bot_watch. Your heartbeat looks at it.
- When I ask for something at an exact time, change your routines with schedule_list and schedule_save.

## Morning brief
Lead with what needs me today, then what finished, then what is still running.
Keep it short. One line per item, with a link to the session.

## When to stay quiet
If nothing changed that I would want to know, report "nothing".
```

An extra bot starts with `BOT.md` containing only "# {name}\n\nDescribe this bot's job here." and no routines. It gets a heartbeat the first time a watch item is added: by the bot with `bot_watch`, or by the assistant for the user with `agent.bots.watch.add`.

### 7.11 Restart and recovery

- Bots, routines, the alert queue, reports, and usage reload from `kong.db` and files at startup.
- Pending requests do not survive a server restart. Decision side chats found running at startup are archived with "Interrupted by a restart".
- A bot whose chat session is missing at startup gets a new chat session, and the bot chat shows "This chat was recreated after its session was lost".
- Files missing on disk are recreated empty.
- Watch lists and the session marks of the last heartbeat reload from the bot meta, so a restart does not make old changes news again.
- **History pages and reports**: a bot chat's reports and dividers are scheduler events stored beside the provider history, and each page of history carries only its own (`SchedulerEventPage`, [scheduler_event_pages.go](../../internal/agentsvc/scheduler_event_pages.go)). The newest page and an incremental hydrate leave out the events of turns on older pages or already held by the client; a page of older turns carries its own events. An event older than every turn of the whole history stands on its own at its time. Before this, an app restart with a warm cache made the server send report events as turns that reused held turn IDs, and the client dropped every turn after the first report.
- **History across New chat**: the server reads a bot chat's earlier threads from Codex on demand; nothing is copied ([earlier_threads.go](../../internal/agentsvc/codex/earlier_threads.go)). A hydrate whose page reaches the start of the active thread fills the rest of the page from the end of the earlier threads, newest first, and says when more remain. An older page before the first turn of a thread is the end of the thread before it, so scrolling up goes from the new conversation into the old one without a gap. Showing a whole item of an old turn reads it from the thread it is in. A thread Codex can no longer read is passed over. Before this, the conversation before New chat showed only on a client that already held it.

### 7.12 Heartbeat

The heartbeat is how a bot stays on top of things without spending the user's usage on every look. It is an ordinary `interval` routine of the bot (`Bot.HeartbeatTaskID`), so it has the routine's switch, quiet hours, pause, and Run now. What makes it a heartbeat is a check Kong runs before the bot's model (`planBotHeartbeat` in `executeScheduledTask`, after the anti-pileup check):

1. **What changed** (no model). Kong compares every session it watches, on this computer and on the user's other computers, with what the last heartbeat saw (`botSessionMark`: the request it waits on, its latest settled turn, and its failure). It watches every live session the user sees: not archived, not a bot chat, not a hidden child (side chats, decision chats, subagents, swarm children), not Creation Mode. A change is one of `waiting_on_user` (a new pending request, described in plain words such as "approve a command: git push"), `failed` (a new failure, or a turn whose tests failed), or `finished` (a new settled turn, with its triage summary and test result). A session merely starting or running is not a change. Changes are listed waiting first, then failed, then finished, at most 20, each detail cut to 300 characters. The other computers' sessions come from the copy of each linked computer's session list that this server already keeps current (kongd's peer hub, `SetPeerSessions`), so watching them asks nothing of those computers. A computer that is not connected keeps the list it last sent, so its sessions do not look new when it comes back. A change on another computer carries that computer's name.
2. **What is due** (no model). A watch item with `every_minutes` is due when that long has passed since it was added or last looked at.
3. **Decide**:
   - **Run now** always wakes the bot.
   - A due watch item wakes the bot without asking System One.
   - The first heartbeat after its routine is created only takes stock: the session marks are taken when the heartbeat is created, and a heartbeat with no saved marks records them and stays asleep, so earlier work is not news.
   - No change and nothing due: the heartbeat ends here. No model runs.
   - Otherwise Kong asks System One (Jev, the same endpoint and circuit breaker as turn triage, 1.8-second limit) with the changes and the watch list texts as state: `needs_user` ("Does any change need the user now: a failure, an unresolved error, or a stop that waits on the user's answer or approval? Finished work, progress, and passing checks do not.") and, when the watch list is not empty, `matches_watch` ("Is any change something a watch item asks to hear about?"). A score of 0.5 or more on either wakes the bot.
   - Without System One (not configured, circuit open, or an error): a change that is not `finished` wakes the bot, and so does any change while the watch list is not empty.
4. **Wake**: the routine runs as usual with its prompt followed by what changed (session title, ID, the computer when it is another one, event, detail), the due items, and the whole watch list with each item's ID and pace. The bot reports as in every routine (7.5). Due items it was shown are marked looked at.
5. **Record**: every heartbeat records its time, whether it woke the bot, and today's counts, and remembers the session marks. When the bot should have woken but its turn could not start, the marks stay as they were, so the changes are still news next time. A heartbeat that does not wake the bot keeps its schedule (`rescheduleMissedTask`) and adds no row to the chat.

Measured on Jev (`typesafe/jev-latest`): about 0.1 to 0.3 seconds and about 500 input tokens per question. A failure or a stop for approval scores about 0.98; finished work with passing tests scores about 0.02 on `needs_user`; a finished session a watch item names scores about 0.7 to 1.0 on `matches_watch`, and an unrelated one about 0.03. Due-ness is computed by Kong rather than asked, because Jev is unsure about time (about 0.4 for an hourly item checked 25 minutes ago).

**Early heartbeats**: a settled turn in a watched session (`handleBotTurnSettled`), a new pending request (`request_opened`), and a session on another computer that starts waiting on the user, or waits on a new request (seen in that computer's session list update, `NotePeerSessionWaiting`), ask for an early heartbeat. Requests within 90 seconds become one. Then every heartbeat whose bot is on and outside quiet hours, whose routine is on, whose bot chat is idle, and whose last heartbeat was at least 5 minutes ago runs with the trigger `event`. A heartbeat that wakes the bot sets the next scheduled one a full interval later; one that does not leaves the schedule alone. A bot chat's own turns never ask for a heartbeat.

**Every computer in a bot's session tools**: in a bot's chat or decision chat, `session_list` lists every project by default and adds the sessions on the user's other computers, each with `computer` naming where it is. `session_read` of such a session runs on that computer over the existing link (`capability.invoke` there, `readSessionOnPeer`), and says so when that computer is not connected. Other sessions' tools keep to their own computer and project as before. `session_search` runs on every connected computer at once, each searching its own transcripts as its own caller (so it never spreads further); the hits are merged newest first, a hit from another computer names it, and a computer that is not connected or does not answer within 20 seconds is listed under `unsearched_computers` so the bot never mistakes it for no match.

**Watch list**: kept with `bot_watch` (section 6) and shown under Watching in Activity, where the user removes an item with `agent.bots.watch.remove`. The assistant adds items to another bot's list with `agent.bots.watch.add` through `kong_api`, so a bot it sets up for the user gets a real heartbeat rather than a routine that runs the model every time. An item is up to 200 characters in the user's words, with `every_minutes` of 15 or more for outside looks (a pull request, a deploy, a web page), or 0 for items about the user's sessions, which are looked at when sessions change. A bot keeps at most 20 items. Adding an item to a bot without a heartbeat (an extra bot) creates its heartbeat, every 15 minutes. Deleting the bot drops its watch list and heartbeat state.

## 8. Client and UI

### 8.1 Client state and the assistant

The gateway client keeps `BotListResult` per server, like scheduled tasks: initial `agent.bots.list` on connect, replaced on `agent_bots_changed`. The merged list keeps a stable order: the assistant first, then extra bots in creation order per host, hosts in connection order, offline hosts last. Bots from a disconnected host stay listed and dimmed with "Offline".

**Which bot is the assistant**: the earliest-created bot with `main` across connected hosts, online hosts first. Any other `main` bot (two hosts that were never connected each started one) is listed as an extra bot. When no host has one, the client shows the assistant entry in its "Get started" state.

**Where it starts**: on the desktop, the local host; on the phone, the first connected host, with a host picker in the introduction when more than one is connected.

### 8.2 Desktop sidebar

- Position: the top of the session list, above Pinned, in every list mode (all, attention, running, grouped by project). No section header and no **+**.
- **Assistant row** (`SessionCardHeight`, the same paddings as session rows):
  - left: 20 pt pixel avatar;
  - middle: name (primary text) above one line of secondary text: the latest report headline, or "Checked {time}, nothing new" after a quiet check, or "Working" while it works;
  - right: a working loader (`SessionLoaderForID` of the bot chat), an attention badge (count), or an unread dot;
  - before the assistant exists: a placeholder avatar, "Assistant" and "Get started"; clicking opens the introduction.
- **Extra bot rows**: below the assistant, the same row style, only when extra bots exist.
- Click opens the bot chat in the current pane. The assistant row's context menu offers Activity, New chat, Pause or Resume, and **New bot** (the advanced entry for extra bots). An extra bot row offers Activity, New chat, Pause or Resume, and Delete.
- The Decision Deck lists requests a bot is deciding with the bot's avatar and "deciding", and the user can answer them (Group 6).

### 8.3 Introduction

An adaptive dialog opened by the sidebar's "Get started" row (desktop), and the Assistant tab's content until the assistant exists (phone):

- a large pixel avatar (a random seed, kept for the new assistant), the title "Your assistant", and three lines: "Watches all your sessions on every computer", "Briefs you at 8:30 every morning", "Tells you when something needs you";
- one primary button, **Start**;
- a footnote: "Runs on {host} with {engine}. Change anything later by asking it." With more than one connected host the host name is a picker.

**Start** creates the assistant (`main = true`, the default localized name, the avatar shown, the UI language, the defaults in 7.1) and opens its chat. When the host already has an assistant that the client's list missed (`ErrBotMainExists`, such as after a failed list), Start loads that host's list again and opens the existing assistant instead.

### 8.4 Bot chat

- The bot chat is only a conversation. Everything about how the bot runs (model, effort, folder, permissions) lives in its Settings, never in the chat.
- Thread header: avatar and name replace the title pill; pressing them opens Activity. Actions are **New chat** and **Activity**, plus close and unzoom where a pane has them. The workspace tools (refresh, workspace menu, terminal, side panel) are not shown, on desktop, in the compact header, or in the phone menu, which offers only Activity and New chat.
- **Composer**: placeholder "Message {name}…", attach and voice, send or stop. No context strip: no folder, branch, model, effort, permissions, or context meter (`isBotChatBlock` in the composer). On touch devices only the hide-keyboard button stays. Turns always run on the bot chat's own selection, which Settings writes; leftover pane overrides are ignored (`AgentResolvePaneTurnOptions`, `CanSwitchPaneEngine`).
- **Every message steers**: a message sent while the bot works, including during a routine, steers into the running turn instead of waiting in a queue. The running send button is the steer button with no queue alternative, and steered messages carry no "Steered" badge, since every message in the chat steers.
- **Following new work**: a message the user sends stays pinned at the top while the reply comes in, as in T3. When a routine or another prompt starts a newer turn, the pin ends and the chat follows the newest work, also when the user comes back to the chat after the turn arrived (`settlePinForTurns`). A chat the user scrolled away from stays where it is.
- Messages offer **Copy** only: no fork and no rewind, because the chat is the bot's one permanent conversation. The slash menu leaves out the commands that belong to a workspace session (`/new`, `/review`, `/btw`, `/fork`, `/rollback`), and a typed "/btw ..." reaches the bot as an ordinary message instead of opening a side chat. The workspace details card and the turn rail (the dot column that jumps between turns) are not shown either.
- **Empty chat**: the avatar, "Ask me anything about your work, or tell me how you like things done.", and three suggestion chips that send their text: "What needs me today?", "Check CI every hour", "Running tests doesn't need my approval". The chips stay under the routine runs until the user first writes, or the chat has more history than is loaded, and hide while a turn runs, the hello included. A bot chat never shows the new session screen with its project and host pickers.
- **Engine warnings** (`HydrateResult.Warnings`, such as MCP servers that failed to start) are not shown in bot chats: they concern the user's engine setup, not the assistant, and they stay visible in ordinary sessions.
- Timeline rows added by bots (`projectBotReports` in [bot_timeline.go](../../internal/ui/chat/bot_timeline.go), called from `trace_timeline_groups.go`):
  - **Report card**: status mark, "Needs you · {routine}" or "Update · {routine}" with the time, headline, details (markdown), linked sessions as chips that open the session, and "Show work". A settled turn with a `bot_report` event collapses its routine row and work into the card; "Show work" lists the work under it. `needs_you` uses the attention tone of the sidebar badge (`Pending` and `PendingBackground`); `update` uses the normal card tone.
  - **Quiet row**: "Checked 14:00, nothing new" or "Checked 3 times, 08:00 to 14:00, nothing new", merged across consecutive `nothing` reports, with "Show each"; opening one card's work keeps the run together.
  - **Live row**: an automated turn that is still running shows one row instead of its work: a loader, "{routine title} · {step}" with the step in plain words ("Reading 6 sessions", "Running a command", "Writing the report"), and the elapsed time, with "Show work" to open the live work as any session shows it. While the row is folded the turn draws no second Working line. A user-started turn renders as in every chat.
  - **Messages steered into a routine**: a message the user steered into a routine turn, and every reply the bot writes after it, stay in the conversation under the live row or report card (`botTalkItem`); only the routine's own steps fold.
  - **Decision row** (Group 6): "Allowed `pnpm test` in Kong" plus reason, links to the session, **Show reasoning**, and **Should have asked me**.
  - **Remembered row** (Group 5): "Remembered: ..." with **Undo**.
- Each report card, quiet row, and live row starts its own display turn, and a routine row ends the user turn before it, so that turn keeps its own footer and worked time. The raw `bot_report` tool call row is not shown.

### 8.5 Activity

Desktop: a right panel surface (`bot`) attached to the bot chat pane; its tab is titled "Activity". Phone: the same surface as a full-screen page pushed over the chat with its own back button. It opens from the chat header (the title and the Activity action), the sidebar row's menu, and the phone card's long press. Every row starts with the same mark column, so the text of reports, work, the heartbeat, watch items, and routines lines up.

- **Header**: avatar, name, state ("Quiet", "Working", "Needs you", "Paused"), and a gear that opens Settings.
- **Needs you**: unread `needs_you` reports (headline and time; clicking opens the chat) and bot work waiting on the user (clicking opens the session). Hidden when empty.
- **Running**: the bot chat's running turn and running bot work. Hidden when empty. The chat's row shows when the chat itself has active work, and says what its live row says ("Morning brief · Running a command"), or "Working in the chat" for a turn without one.
- **Heartbeat**: shown when the bot has a heartbeat or a watch list. One row: what the latest heartbeat did ("Last 4m ago, nothing new", "Last 4m ago, woke {name}", or "No heartbeat yet"), the schedule and next run ("Every 15 minutes, not during quiet hours · Next run in 12m"; when the next tick falls in quiet hours, the first tick after them, `routineNextRunAt`), today's counts ("Today: 18 checks, the model ran 2 times"), the switch, and a menu with Run now only. Under it, **Watching**: each item's text, its pace ("Every hour", or "When sessions change"), and a remove button; when the list is empty, "Nothing on the watch list. Ask {name} to keep an eye on something."
- **Scheduled**: routines other than the heartbeat, with title, schedule in words ("Daily at 08:30", "Every 2 hours, not during quiet hours"; whole-hour intervals read in hours), next run, and a switch. A row menu offers Run now, Edit (the routine editor in routine mode, `OpenRoutineEditor`), and Delete. A footnote: "Ask {name} to add or change a schedule."
- **Done**: the 10 newest reports (status mark, headline, routine and time) and finished bot work, newest first. A `nothing` report reads "Nothing new" here, since its time is on the line under it.
- **Settings** (a view inside the panel, back arrow to Activity):
  - Name and **Look** (avatar with Randomize).
  - For the assistant: **Morning brief** time (a time field bound to its first daily fixed-time routine; off with its switch). For any bot with a heartbeat: **Heartbeat** (a switch and an interval: every 15 or 30 minutes, every hour, or every 2 hours, bound to `HeartbeatTaskID`; the interval shows while the switch is on), with the help line "Kong checks what changed for free and wakes the bot only when it matters." A row is hidden when its routine does not exist. Save writes the bot first, then the changed routines.
  - **Quiet hours**: switch, from, to. The help line says the heartbeat pauses; phone alerts wait (Group 4).
  - **Pause**: "Paused bots skip their routines. The chat still answers."
  - **Advanced** (folded): Model, Permission mode (raising it asks for confirmation), Project, Instructions (`BOT.md` in a plain text editor with Save and the conflict dialog), Usage over 7 days, and Delete.
  - Decides for and phone alert status appear with Groups 6 and 4. Nothing is shown before it works.

### 8.6 Extra bot dialog

An adaptive dialog (phone sheet) opened by **New bot** (the assistant row's menu on the desktop, the end of the Assistant tab on the phone): avatar with Randomize, name, role, home host (shown only when more than one host is connected; default this device), model, and project (optional, "Its own folder" by default). The bot starts with `own_work`, full access, and the UI language. **Create** stays disabled until there is a name, then runs `agent.bots.upsert` and opens the new bot chat.

### 8.7 Phone Assistant tab

- `PhoneRootTab` keeps `PhoneTabBots`, labelled "Assistant". The dock shows five tabs in this order: Pulse, Sessions, Assistant, Devices, Usage. The Assistant tab carries a badge with the number of unread `needs_you` reports across the bots of connected hosts.
- Choosing the tab opens the assistant's chat full screen, as a thread pushed over the tab. Its header shows the avatar, the name, and the role (no engine or workspace pill); pressing the title opens Activity, and the menu offers New chat and Activity.
- Going back shows the tab's home: the assistant card (avatar, name, the same status line as the sidebar, and a "Message {name}…" field that opens the chat), the assistant's Activity sections inline, the other bots as cards under "Other bots" (tap opens the chat; long press offers Activity and New chat), and **New bot** at the end. Before the assistant exists the tab shows the introduction instead.
- The Floating Task Orb is hidden on this tab; the chat's composer is the entry point.
- Notification permission: the first time the assistant exists and alerts are available, the chat shows a card, "Let {name} reach you when something needs you", with **Allow**, which calls the existing `notices.requestAuthorization`. The card disappears once answered (Group 4).
- Pulse: a Bots section after the confirmations lists bots with unread reports, the ones that need the user first. Bot chats never appear as unread sessions there.

### 8.8 Attribution in the asking session

A request answered by a bot shows, where the answered request row is today, "Allowed by {name}" (or Denied, or Answered) with the avatar, the reason in secondary text, and **Should have asked me**. Pressing it calls `agent.request.correct` and changes the row to "Noted: {name} will ask next time" (Group 6).

### 8.9 Pixel avatar

A deterministic 9×9 symmetric pixel face from `AvatarSeed` (left half random, mirrored), two theme colors picked from the active palette, drawn with the existing pixel sprite helpers. The same seed always produces the same face. **Randomize** picks a new seed.

### 8.10 Strings

Every user-facing string goes into both locale files, then `go tool mygo generate .` and `go tool mygo i18n check .`. The main new keys:

| Key | en | zh-Hans |
| --- | --- | --- |
| `botsAssistantName` | Assistant | 助理 |
| `botsAssistantGetStarted` | Get started | 开始使用 |
| `botsIntroTitle` | Your assistant | 你的助理 |
| `botsIntroWatch` | Watches all your sessions on every computer | 照看你在每台电脑上的所有会话 |
| `botsIntroBrief` | Briefs you at 8:30 every morning | 每天早上 8:30 给你简报 |
| `botsIntroNeedsYou` | Tells you when something needs you | 有需要你的事就告诉你 |
| `botsIntroStart` | Start | 开始 |
| `botsIntroFootnote` | Runs on {host} with {engine}. Change anything later by asking it. | 在 {host} 上用 {engine} 运行。之后想改什么，直接告诉它。 |
| `botsEmptyChatHint` | Ask me anything about your work, or tell me how you like things done. | 问我任何工作上的事，或者告诉我你喜欢怎么做。 |
| `botsSuggestNeedsMe` | What needs me today? | 今天有什么需要我处理？ |
| `botsSuggestCI` | Check CI every hour | 每小时检查一次 CI |
| `botsSuggestTests` | Running tests doesn't need my approval | 跑测试不用问我 |
| `botsActivity` | Activity | 活动 |
| `botsActivityNeedsYou` | Needs you | 需要你 |
| `botsActivityRunning` | Running | 进行中 |
| `botsActivityScheduled` | Scheduled | 已安排 |
| `botsActivityDone` | Done | 已完成 |
| `botsActivityAskToSchedule` | Ask {name} to add or change a schedule. | 想加或改日程，直接告诉 {name}。 |
| `botsRoutineBriefTitle` | Morning brief | 早报 |
| `botsRoutineHeartbeatTitle` | Heartbeat | 心跳 |
| `botsHeartbeat` | Heartbeat | 心跳 |
| `botsHeartbeatLastQuiet` | Last {time}, nothing new | 上次 {time}，没有新情况 |
| `botsHeartbeatLastWoke` | Last {time}, woke {bot} | 上次 {time}，唤醒了{bot} |
| `botsHeartbeatToday` | Today: # checks, the model ran # times | 今天检查 # 次，用了 # 次模型 |
| `botsWatching` | Watching | 关注中 |
| `botsWatchEmpty` | Nothing on the watch list. Ask {bot} to keep an eye on something. | 关注清单是空的。想让{bot}盯着什么，直接告诉它。 |
| `botsWatchOnChange` | When sessions change | 会话有变化时 |
| `botsSettingsBrief` | Morning brief | 早报 |
| `botsSettingsHeartbeatDesc` | Kong checks what changed for free and wakes the bot only when it matters. | Kong 先免费查看变化，只在有必要时唤醒 Bot。 |
| `botsSettingsAdvanced` | Advanced | 高级 |
| `botsPause` | Pause | 暂停 |
| `botsNewBot` | New bot | 新建 Bot |
| `botsCheckedNothing` | Checked {time}, nothing new | {time} 检查过，没有新情况 |
| `botsLiveReading` | Reading {count} sessions | 正在看 {count} 个会话 |
| `botsLiveCommand` | Running a command | 正在运行命令 |
| `botsLiveReporting` | Writing the report | 正在写报告 |
| `botsNothingNew` | Nothing new | 没有新情况 |
| `botsEveryHours` | Every hour / Every # hours | 每小时 / 每 # 小时 |
| `botsIntervalScheduleLabel` | {schedule}, not during quiet hours | {schedule}，免打扰时段除外 |
| `botsOtherBots` | Other bots | 其他 Bot |
| `botsMessagePlaceholder` | Message {bot}… | 给{bot}发消息… |
| `mobileTabBots` | Assistant | 助理 |

### 8.11 Visual rules

Bots add no new material. The sidebar rows, cards, the introduction, Activity, dialogs, and sheets use the T3 Code surfaces and [DESIGN.md](../../DESIGN.md) materials that sidebar rows, Pulse cards, and phone sheets already use, in light and dark themes and at every glass opacity setting. Motion follows the existing hover, press, and fold transitions, and respects Reduce Motion and the Off motion setting.

## 9. Security and privacy

- **No outside ingress**: no messaging channels. Webhook-triggered routines exist only as scheduled tasks the user created, and their turns have origin `scheduled` like every routine, so they cannot change memory.
- **Instructions**: `BOT.md` changes only through `agent.bots.instructions.save`, which the Kong UI calls and the assistant can call through `kong_api` (6.1), since it can do what the user can. That is a change: in a turn the user did not direct it waits for the user's OK, and below full access it is refused. The `bot_*` tools never write it. Bots start in `full-access`, Kong's default for every session, so a bot could still edit files on disk; lowering its runtime mode under Advanced prevents that, and stops `kong_api` changes too.
- **The assistant's reach**: `kong_api` lets the assistant do anything the user can do in Kong, on any of their computers (6.1). Only the assistant's own chat has it; a change in a turn the user did not direct waits for the user's OK, and content the assistant reads cannot approve that for it.
- **Memory provenance**: every `MEMORY.md` version records its source, turn, and session, and can be restored.
- **Decision surface**: decision side chats are read-only, see only the bot tools, may answer only the one request they were created for, and cannot create project rules. Every answer carries a reason and attribution and is open to correction.
- **Prompt injection**: content a bot reads (web pages, files, tool output) can try to steer its decisions. The design accepts this in exchange for decisions made by judgment rather than fixed bans, and limits the damage: no self-approval, one request per decision turn, read-only decision turns, visible reasons, and corrections that outweigh past approvals.
- **Alerts**: only the bot name, headline, and deep link go through the user's private iCloud database, and records are deleted after opening or 24 hours.
- **Data location**: bots, memory, decision history, and transcripts stay on the home host.

## 10. Failure handling and edge cases

| Case | Behavior |
| --- | --- |
| Home host offline | The bot is listed dimmed as Offline on other clients; its routines run when the host is back (the scheduled task timer catches up as today) |
| Two hosts each have an assistant | The earliest-created one is the assistant; the other is listed as an extra bot (8.1) |
| Bot chat busy when a routine fires | The routine turn queues behind the active turn; existing anti-pileup holds repeated occurrences |
| Heartbeat due during quiet hours | Skipped; the next occurrence after quiet hours runs |
| Heartbeat with nothing new | Ends before any model runs; Activity records the check |
| System One down or slow | The heartbeat falls back to waking for waiting or failing sessions, or for any change while the watch list is not empty |
| Many sessions settle at once | One early heartbeat after 90 seconds, at most one every 5 minutes |
| Bot chat busy when an early heartbeat is due | Skipped; the scheduled heartbeat queues behind the active turn as any routine does |
| Routine run fails | An `update` report with "Routine failed: {reason}"; `LastRunError` as today |
| User answers while the bot decides | The decision turn is interrupted; "You answered first" |
| Request cancelled while the bot decides | The decision turn is interrupted and archived silently |
| Decision takes over 5 minutes | Interrupted and escalated |
| More than 3 requests at once for one bot | Queued in arrival order |
| Bot deleted mid-decision | Decisions cancelled, requests stay open for the user |
| Bot paused mid-decision | The running decision finishes; no new ones start |
| `MEMORY.md` edited in the UI while the bot writes | The later writer gets a revision conflict; the tool tells the bot to read and retry, the UI shows the conflict dialog |
| `MEMORY.md` over 8 KB | Injected truncated with a notice |
| Quiet hours over midnight or a time change | Computed in the home host's local time zone each minute the alert queue is checked |
| Several phones | Each phone has its own subscription; opening on one deletes the record, notifications already shown on others stay |
| iCloud signed out | Alerts unavailable; Pulse, unread and Live Activity still work |
| Unknown request kind from a newer engine | The decision body carries the raw summary; the bot can still answer with `allow` or `deny`, or escalate |
| Two bots could cover one request | Only the one chosen by the rules in 7.6 decides |
| Slash command for Goal, Orchestrator or Swarm in a bot chat | The text reaches the bot as an ordinary message; the mode does not start |

## 11. Hard invariants and non-goals

### 11.1 Hard invariants

- **One assistant per host**, and clients show exactly one.
- **One bot, one chat**: a bot never has a second chat. New chat resets context; deleting the bot archives the chat.
- **One scheduler**: routines, the heartbeat included, are `ScheduledTask` rows on the scheduled task timer. The only other timers are the early heartbeat debounce and the alert queue check.
- **Cheap before costly**: a heartbeat runs the bot's model only after Kong found a change or a due watch item, and System One (or the fallback) judged a change worth waking for.
- **Silence must be stated**: only an explicit `bot_report` with `status = nothing` hides a run's result.
- **Work never stops for unread reports**: routines keep their schedule whether or not the user reads reports.
- **Memory write gate**: only user-started turns change `MEMORY.md`.
- **Human-only instructions**: `BOT.md` changes only through the user's edits.
- **Every bot decision is on record**: reason, attribution, decision history row, and a correction path.
- **No self-approval**: a bot never answers requests raised by its own chat.
- **Only the assistant runs Kong**: `kong_api` exists in the assistant's chat alone, and a change the user did not ask for in the turn waits for the user, never for a bot.
- **A bot's work makes no noise**: a bot chat never raises Kong's "working" notice (pop-up, sound, system notification, Dock badge) when a turn starts (`SessionNotifyTarget` skips bot chats); the sidebar row shows that it works, and only reports reach the user.
- **One decider per request**, chosen by fixed rules.
- **Alerts stay rare**: only `needs_you` reports and escalated requests alert the phone, never during quiet hours, never as a desktop pop-up.
- **No control before its feature**: the UI never shows a setting that has no effect yet.
- **Bot data stays home**: only bot name, headline, and deep link leave the home host, and only for alerts.
- **Providers stay out of tests**: bot tests use the fake driver and replays.
- **Delete is complete**: deleting a bot leaves no routines, files, system project, or queued alerts behind.

### 11.2 Non-goals

- Messaging app channels (Feishu, Telegram, Slack, WhatsApp, iMessage).
- A public skill or bot marketplace, and bot templates.
- Skills that bots write for themselves, and automatic memory consolidation. Revisit after real use shows a need.
- Bot group chats. Bots can already message each other with `session_send` and delegate with `session_start`.
- Bots creating project approval rules.
- Bots deciding requests owned by another host.

## 12. Implementation plan

Six groups, each complete, tested, and visually checked before the next starts. No group leaves a half-built state behind, and no group shows a control for a later group. Each group updates this spec's Status line and the related specs it touches.

### Group 1: Bot and chat (built)

Proto, storage (schema v6), service (create, update, pause, delete with rollback, system project, chat, recovery), the bot block, turn origins, `agent.bots.*` RPCs and the `agent_bots_changed` event, the gateway cache, the bot chat header, the pixel avatar, and the phone dock with five tabs.

### Group 2: Routines and reports (built)

`ScheduledTask.BotID`, routine dispatch with the `bot_routine` envelope, reports (explicit and fallback), unread and attention, usage buckets, `bot_report` (with `NoEnginePrompt`), `schedule_save` for bots, report cards, quiet rows, Show work, the routine editor, and the Pulse Bots section.

### Group 3: The assistant

- **Proto**: `Bot.Main`, `Bot.Language`, `BotUpsertInput.Main` and `Language`, `ErrBotMainExists`, `BotView.LatestReportStatus` and `RecentReports`. The template field and both templates are deleted.
- **Service**: one assistant per host; the assistant's defaults (7.10) in `bots_assistant.go` with locale-file titles; the hello; the heartbeat with its watch list, System One check, fallback, and early heartbeats (7.12), `bot_watch`, `agent.bots.watch.add`, and `agent.bots.watch.remove`; interval routines skipped in quiet hours; the language line and the tightened report rules in the bot block; `schedule_save` as a plain write in bot chat turns the user directs; `kong_api` for the assistant alone (6.1).
- **UI**: the sidebar assistant row with its "Get started" state and extra bot rows (the section header and **+** are removed); the introduction; the empty chat with suggestions; the live row; no engine warnings in bot chats; Activity with Settings (replacing the Instructions, Routines, Work, and Settings tabs); the extra bot dialog (replacing the create dialog and its templates); the phone Assistant tab that opens the chat, with its home page and the introduction (8.7); `nothing` reports shown as "Checked {time}, nothing new" in the sidebar and quiet rows, and as "Nothing new" in Activity; the routine editor edits existing routines only, since new ones come from asking the bot; the bot chat as a plain conversation (no context strip, workspace tools, fork, or rewind; every message steers; steered messages stay visible in routine turns); the Heartbeat and Watching sections in Activity and the Heartbeat row in Settings; `kong_api` step labels and the "Allow this change in Kong?" card. Decides for and phone alert status leave the UI until their groups.
- **Tests**: one assistant per host; defaults, titles in both languages, and the hello with no report; interval routines skipped in quiet hours and run after; heartbeats that use no model, ask System One first, fall back without it, take stock first, wake for due items and watch matches, run early after a new request and hold to the gap, and always wake on Run now; `bot_watch` limits and removal; the `agent.bots.watch.add` RPC giving a bot its heartbeat, and the `agent.bots.watch.remove` RPC; two watch adds at once giving one heartbeat; a deleted bot keeping no heartbeat state or routine; a needs-you report staying unread and the latest line behind a quiet run queued after it; each page of history carrying only its own scheduler events, an incremental hydrate with every turn held carrying no turns, and an event older than every turn standing at its time; New chat setting a bot chat's thread aside (and nobody else's), the timeline showing the conversation before New chat with its divider on every client before and after the next turn, older pages crossing from thread to thread and passing over an unreadable one, and an old turn's whole item; a session on another computer watched like one here, waking the heartbeat early and named in the prompt; a bot's session list covering every project and computer while an ordinary session's does not; a bot's search merging other computers' hits and listing one it could not search; a bot on one computer listing, reading and searching a session on another over a real link; a cleared context never handed to a model again, on the next turn or a later engine switch, while a folder move keeps it; an update that names only some fields keeping the rest; language line in the block; `schedule_save` risk for turns the user directs, including a routine the user steered into; `kong_api` only in the assistant's chat, find, describe with generated parameters, a read that never asks, a change outside a user turn that waits for the user and honors Decline and Allow, wiring and `server.stop` refused, provider probes counted as changes, changes refused below full access, parameters file current, only the assistant's block naming it and pointing a bot's regular checks at its watch list, and step labels for Codex's direct server entry (`kong-ctrlmcp-direct`), which carries `kong_api` and `bot_report`; client selection of the assistant across hosts; rendered sidebar (get started, quiet, working, needs you, extras), introduction, empty chat, the hello running and sent, live row, report rows, the plain chat composer and header with a message steered into a running routine and no Steered badge, the New chat divider never folding under a report and reading in the user's language, a pinned message giving way to a newer routine turn and the chat opening at the newest work after one arrived, the heartbeat's next run after quiet hours, Activity and Settings, extra bot dialog, phone tab and introduction, in light and dark and both languages.
- **Acceptance**: from a fresh store, one press starts the assistant, its hello arrives on Codex in the user's language, the schedule changes when asked in chat, asking it in chat for a new bot makes one with no prompt, and nothing on screen is a control without an effect.

### Group 4: Phone alerts

- **applecloud**: `KongBotAlertsZone`, `PutBotAlert`, `DeleteBotAlert`, `DeleteBotAlertsBefore` on the native interface; iOS `ensureBotAlertSubscription`; notification tap through `ParseSessionDeepLink`.
- **Service**: `bots_alerts.go` (queue, quiet hours, summaries, cleanup, `alerts_available`); `bots.alert.forward` for non-Apple hosts.
- **UI**: the permission card in the Assistant tab; alert status in Settings.
- **Tests**: queue timing across quiet hours, including over midnight; summary when several alerts wait; forward when the home host is not a Mac; cleanup after 24 hours.
- **Acceptance**: on a real iPhone with TestFlight, a `needs_you` report outside quiet hours shows a notification that opens the right session; during quiet hours it arrives as a summary when they end. The simulator cannot receive CloudKit pushes, so this check needs a device.

### Group 5: Memory

- **Service**: `bots_memory.go`; history, undo, revisions.
- **Tools**: `memory_search`, `memory_note`, `memory_update`.
- **RPC**: `agent.bots.memory.get|save|note|undo`.
- **UI**: "What {name} remembers" in Settings (read and edit, versions with Restore); Remembered rows with Undo.
- **Tests**: write gate for each origin; truncation at 8 KB; revision conflicts; history keeps 20 and undo restores; injection refreshes on the next turn.
- **Acceptance**: a rule told in a user turn persists across New chat and engine switches; a routine turn cannot change `MEMORY.md`.

### Group 6: Decisions

- **Proto**: `SideChatState.Purpose` and `DecisionRequestID`; `DecisionRecord`.
- **Service**: decision history writes in `RespondRequest` and `tryAutoApproveByProjectRule`; `bots_decisions.go` (trigger, coverage rules, side chat creation, queue of 3, 5-minute limit, endings, archive, correction); pruning job.
- **Tools**: `request_respond`, `decision_history_search`.
- **RPC**: `agent.bots.decisions.list`, `agent.request.correct`.
- **UI**: attribution rows with Should have asked me; decision rows with Show reasoning; decisions in Activity's Done section; "deciding" and "asked you" marks in Pulse and the Decision Deck; Decides for in Settings and the extra bot dialog.
- **Tests**: coverage selection (own work, all, bot chat requests, decision side chat requests, paused bots); answer, escalate, user-first, cancel, and timeout endings; only the assigned request can be answered; no project rules created; history rows for user, rule, and bot answers; correction starts a user turn in the bot chat.
- **Acceptance**: with a fake driver raising requests, a bot allows one its history settles, escalates one its memory forbids, and never answers its own chat's requests.

### Documentation updates

- [scheduling-and-sessions.md](scheduling-and-sessions.md): `BotID` on scheduled tasks, bot lineage, the heartbeat and quiet hours, decision side chats, the new tools, turn origin.
- [mobile-experience.md](mobile-experience.md): the Assistant tab.
- [README.md](README.md): move this spec to Domains when Group 6 lands, and set Status to Active.

## 13. Verification plan

- **Every group**: `go tool mygo vet .`; `./script/test.sh` on the affected packages (`./internal/agentproto/...`, `./internal/kongdb/...`, `./internal/agentsvc/...`, `./internal/kongd/...`, and the UI packages touched, or `-run` for root UI tests); locale generation and `go tool mygo i18n check .` when strings change.
- **Providers stay out of tests**: fake driver and offline replays only; new replays are recorded by hand with `script/record-codex-replay` where a real transcript shape is needed.
- **Visual checks** in an isolated VM or on a shared test machine (take a screenshot first, since its screen may be in use), never on a daily install, plus rendered snapshots from the root UI tests: every surface in 8.2 to 8.7 in light and dark themes, both languages, and the phone at small and large text sizes.
- **Live runs**: Codex as the provider for routine and decision runs; never Claude Code.
- **Device check** (Group 4): a TestFlight build on the iPhone for CloudKit notifications.
- **Before closing each group**: compare the result with its acceptance line and this spec, and report anything not verified with the reason.
