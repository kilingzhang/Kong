# Bot Runtime: Technical Design

- **Status**: Approved and built on 2026-12-26. All eight steps of section 14 are in the code and pass their tests with a scripted engine, and the whole ran live on Codex on a test server with copies of the three Bots' files. Nothing is installed on a device yet. Section 15 says what is proven, with the numbers, and what is still open.
- **Domain**: How the plan in [bot-runtime.md](bot-runtime.md) is built into Kong: processes, data, code, and the order of work. That file says what a Bot does and why. This one says how.
- **Related Specs**: [bots.md](bots.md), [bot-companion.md](bot-companion.md), [agents.md](agents.md), [chat-home.md](chat-home.md), [scheduling-and-sessions.md](scheduling-and-sessions.md)

Every statement about today's code was read in the code on 2026-12-26. What was tried on a real engine is in section 15, with what is not yet proven.

## 1. Shape

```
Kong apps (Mac, Windows, phone)
  | what is in front, input, lock        | messages, taps on cards and notices
  v                                      v
kongd on the Bot's home host
  agentsvc
    botrt/         new package, pure logic without the service: sizes and cuts of the desk, places, the situation
    bots_talker    the talker's conversation: how it begins, ends, and is summed up
    bots_desk      what a conversation begins with, and the guidance file
    bots_glance    glance, recall, and a line in one of the Bot's files
    bots_helpers   helpers: start, tell, stop, queue, answers, retries
    bots_places    the hook around every tool call: places, headers, traces, the cut for the talker
    bots_digest    digests of sessions
    bots_traces    gathers what the user did, adds it to tool answers, tells running work
    bots_say       the say tool, messages that wait for their moment, taking back
    bots_news      wakes the talker about what happened, without a model
    bots_usage     who used what
  ctrlmcp          tool declarations by role; one wrapper around every tool call of a Bot's session
  kongdb           schema v17, six new tables
  engines          Codex, Claude, ACP agents, Antigravity
       ^
       | session lists with read marks, digests on request, traces of their apps (peer notes)
the user's other computers
```

Nothing new runs outside `kongd`. There is no new process, service, or model.

## 2. Roles

A role is a way to start an ordinary Kong session. No second kind of session is added.

| Role | What it is in code | Today |
| --- | --- | --- |
| **Talker** | The Bot's chat session (`Lineage.Kind = "bot"`, `IsBotChat()`), started with the talker setup of 2.1 | The same session, with all tools and one endless thread |
| **Helper** | A Bot work session (`BotID` set, `Lineage.WakeParentSessionID` = the chat, `IsBotWork()`), with a new `Session.Helper` record | Exists as "work" and "jobs" (`bots_work.go`, `bots_jobs.go`) |
| **Clerk** | One question through `TextGeneratorProvider.GenerateText` on the Bot's engine at low effort | Exists (`askSmall`, `askBot`) |

`Session.Helper` holds the task, what it is about, where the answer goes (`user`, `me`, or nobody), whether the user asked for the work (`ForUser`), the user's message it came from (`Quote`), which helpers it waits for, the ID it waited under (`Was`), the routine and run it belongs to, the subjects it has touched (8.4), and the places it has read up to (6.2).

### 2.1 How the talker is started

| Engine | Setup | Where |
| --- | --- | --- |
| Codex | On `thread/start` and `thread/resume`: `features` off for `shell_tool`, `unified_exec`, `apps`, `plugins`, `image_generation`, `multi_agent`, `multi_agent_v2`, `tool_search`, `tool_suggest`, `skills`, `memories`, `sleep_tool`, `view_image`, `goals`; `web_search: disabled`; the user's own MCP servers disabled; `skills.include_instructions: false` and `agents.enabled: false` (below); `model_reasoning_effort: low`; `model_auto_compact_token_limit: 60000`. Kong's two tool servers stay. On every `turn/start` of the chat: a read-only sandbox and approval `never` | `codex/borrowed_project.go`: `threadConfig`, which every start, resume, fork, and rewind of a thread goes through, asks `Service.TalkerSetup` and builds `talkerThreadConfig` from the `bareThreadConfig` that single questions use. `codex/session.go` `buildTurnStartParams` sets the sandbox and the approval |
| Claude | `--system-prompt` (exists, `claude/driver.go`), `--tools ""` so that no built-in tool is there, Kong's tool server only | `claude/session_lifecycle.go` sets `NoBuiltinTools`, which the launch arguments turn into `--tools ""` |
| ACP agents, Antigravity | They cannot leave out their own tools. They can be helpers, not talkers | New capability `SupportsBareTools` in `agentproto.ProviderCapabilities`; the agent picker of a Bot offers them for **Working** only |

The effort for talking and the one for working are two fields on the Bot (`TalkEffort`, default low; the chat session's own effort stays the one for working). A third field, `OwnEffort`, is the effort of helpers at work no message of the user asked for: routines, and what the Bot begins in a check-in, on news, or to keep a promise (`BotHelper.ForUser` is false). It is medium unless set, one of low, medium, high, or `agent` for the picked effort, and never above the picked one (`Bot.OwnWorkEffort`). A model that has no such effort gets the next one it has, upward first (`FitEffort`, `ownWorkEffort` in `bots_helpers.go`): the model of the owner's Bots lists low, high, max, ultra, and persistent, so its own work runs at high. Where nothing is picked for the Bot, the model's default effort counts as the picked one. Without the list of the agent's models, or for a model the list does not name, nothing is changed: an effort the model does not have would fail the helper. The effort is set while the helper still waits (`setOwnEffort`), so that it is listed the whole time; a helper stopped by the ID it waited with is found by it after it started (`helperStartedAs`). Work a message of the user asked for keeps the picked effort. Each turn of the chat is planned with the talking effort (`talkingSelection` in `bots_talker.go`, used by `scheduler_turn_exec.go` and by a message steered into a running turn). What a turn of the chat ran with is never stored as the Bot's working effort (`workingSelection`): the live run showed the first chat turn turning the working effort into low for every helper after it.

What Codex writes into a thread whatever the features say, and what takes it out again (`bareTables`, tried against the app server of Codex 0.179 and 0.180 with a model list that asks for sub-agents):

| Text | Size on the owner's Mac | Setting |
| --- | --- | --- |
| The list of the user's skills (`<skills_instructions>`). No feature named `skills` exists; nothing without a shell can open a skill | 3,565 characters | `skills.include_instructions: false` |
| "You are `/root`, the primary agent in a team" and the mode that follows it, for a model whose list says `multi_agent_version: v2` | 2,543 characters | `agents.enabled: false` |
| The user's global `AGENTS.md` of Codex | 16,065 characters | None. `project_doc_max_bytes` counts project files only, `instructions` replaces the base instructions, and neither the settings nor the features of 0.180 name the file. A Codex home of its own for these threads would leave it out and take the user's login and settings with it, so the file stays |

The same two settings go with every single question of the clerk, which carried the same texts.

What Codex leaves in a chat's thread whatever the features say, because the model list of the provider asks for it: the tools to start its own sub-agents, `apply_patch`, a clock, and listings of MCP resources and models. They cost some tokens in each request and can change nothing: a patch is refused by the read-only sandbox, and a sub-agent has no shell either, so the only way to work stays `work` (tried live, section 15).

### 2.2 Tools by role

Tools are declared once in `ctrlmcp`. What a talker has is one list, `talkerTools` in `ctrlmcp/bot_policy.go`; every other tool of a Bot is a helper's. A test keeps the descriptions of the talker's tools under 16,000 characters.

| Tool | Talker | Helper | Note |
| --- | --- | --- | --- |
| `work` (start, tell, answer, stop, list) | yes | no | New. A helper cannot start helpers. With `workflow` it starts a run in place of a helper, and `answer` is for runs only ([workflows.md](workflows.md) 17.3) |
| `flow` | no | yes | A run a helper starts belongs to the Bot |
| `say` | yes | yes | New, replaces `bot_report` (section 9) |
| `glance` | yes | no | New. Small reads with an answer of at most 4,000 characters (4.4) |
| `recall` | yes | yes | New. Searches the Bot's own chat |
| `keep` | no | yes | New. Notes and the next look of the task it works for (7.3) |
| `bot_memory`, `routine`, `bot_offer`, `bot_react`, `bot_voice`, `bot_photo`, `bot_life` | yes | no | As today. `bot_memory` gains the action `note`: one line of at most 600 characters into USER.md, AGENTS.md, HEARTBEAT.md, or today's notes |
| `room_open`, `room_say`, `room_read` | yes | yes | Opening a hive hands work to others, as `work` does. The hive's card stands in the Bot's chat, and Kong wakes the chat when the hive has news |
| `kong_api`, `session_*`, `browser`, `hand_over`, `apps`, `app_call`, `secret_*`, `personal_apps`, `remote_exec`, `service_*` | no | yes | Today the chat has them. A card a helper's call needs stands in the Bot's chat |
| The engine's own shell, files, web search | no | yes | Switched off for the talker by 2.1 |
| `bot_progress` | no | yes | As today |

## 3. Data

Schema v17 in `internal/kongdb/schema.go`, added the way v13 to v16 were.

| Table | Lives on | Holds | Kept |
| --- | --- | --- | --- |
| `bot_convs` | Bot's home | One row for each conversation of a talker: thread, start, end, last size in tokens, summary, and what it was told (`told_json`) | For good |
| `bot_places` | Bot's home | `(reader, source) -> mark`. A reader is a Bot, a routine, or `interests`, whose marks say how far the words of each computer were read | With the reader |
| `session_digests` | The session's home | `session_id -> text, up to which position` | With the session |
| `user_traces` | Bot's home | What the user did: time, device, kind, subject, detail | 14 days |
| `bot_sayings` | Bot's home | Everything a Bot wanted to say unasked: text, subject, when, reason, state, how it was taken | 90 days |
| `user_words` (v21) | Every computer | What the user wrote there in chats, without code, addresses, and secrets ([bot-initiative.md](bot-initiative.md) 3) | 14 days |
| `interests` (v21) | Every computer | What the user cares about: the whole list, the same on all their computers | Until it is forgotten, and 60 days more so that every computer hears of it |
| `bot_own_work` (v22) | Bot's home | The pieces of work a Bot took up itself: goal, next step, notes, steps, result, how it was taken ([bot-initiative.md](bot-initiative.md) 4) | 90 days after its end |
| `bot_usage` | Bot's home | Day, Bot, owner kind, owner, calls, input, cached, and output tokens | 90 days |

Changed records:

- `bot_routines.data_json` gains `check`, `notes` (at most 4,000 characters), and `next_look_ms`.
- `agentproto.Session` gains `Helper`.
- `agentproto.Bot` gains `TalkEffort`.
- `ProviderTextGenResult` gains the tokens a question used. Today it returns none, so single questions are not counted at all.
- The usage map inside the bots meta document (`meta.Usage`) moves into `bot_usage` and is deleted.

Subjects are written the same everywhere: `kind:id`, such as `session:…`, `task:…`, `mail:…`, `url:…`, `file:…`, `person:…`.

## 4. The talker's conversation

### 4.1 Beginning

`botrt/desk` builds what a conversation begins with, in the order and sizes of [bot-runtime.md](bot-runtime.md) 4.1. It reads only Kong's own records: helpers under way (the session store), open cards (the asks ledger), promises, offers, today's sayings, and routine names. `composeBotBlock` and its eleven rules are deleted; `botpersona` keeps the character and gets one line for each ability.

### 4.2 Each message

Only what changed on the desk is sent, with the time, the fitting memories, and the user's situation (8.3). The diff logic of `bots_told.go` stays, but its state is the `told_json` of the conversation's row instead of a map in memory. A restart of Kong therefore sends nothing again.

### 4.3 Renewal

Checked in two places: when a turn settles (`handleBotTurnSettled` reads the size of the turn's last model call, `TurnOutcome.ContextTokens`; the tokens of the whole turn count every call and are several times that) and on the Bots timer (30 quiet minutes).

1. `dropProviderThreads(chat, forget)` sets the thread aside. It exists and is what **Start over** uses: the thread goes to `Session.EarlierThreads`, so its turns stay in the visible timeline, and no old turn is handed to a model again.
2. The row in `bot_convs` is closed, with why it ended: quiet, size, or start over.
3. The clerk writes the summary from the rows of `bot_talk` that belong to this conversation, in the background, and it is stored with the closed row.
4. The next message starts a thread with the desk, the summary, and the last 20 messages from `bot_talk`. What was said before is worked out once, when the conversation begins, and stays as it is for all of it.

A conversation begins with its first turn (`noteTalkerTurnBegan`), and its time is that of the message that turn answers.

A chat that ran before Kong followed conversations has a thread no conversation began: weeks of talk. When a chat has no conversation on record at all, the timer makes one of it (`ownOlderThread`, begun when the chat was made), and since it has rested ever since Kong knows, it ends as a quiet one does. The next message begins a short conversation with what the old one came to. Without this the first message after an update was added to the old thread: 71 s and 301,678 tokens for "Are you there?" (section 15.2).

The size is looked at after the turn's reply is kept, so the summary of a conversation that ends for its size holds its last reply. **Start over** ends the conversation the same way, summary included.

`dropProviderThreads` refuses while a turn or background work is under way. A talker has no background work of its own, since helpers are separate sessions, so renewal waits only for a running turn.

### 4.4 `glance` and `recall`

- `glance` looks at one thing: the calendar, reminders, the list of sessions, one session, tasks, devices, a value from the phone, or a file of the Bot. It reads through the handlers of the helpers' tools (`Gateway.ReadForBot`, installed with `Service.SetBotInnerTool`). An answer over 4,000 characters is written to a file in the Bot's folder, and the talker gets its beginning, its size, and the path.
- `recall` searches what the two said, in `bot_talk`, and the summaries of earlier conversations in `bot_convs`. A helper has it too.

### 4.5 Quick answers

`bots_first.go` and `bots_busy.go` stay as they are. They read the desk and the last talk in place of the old block. Like every question of the clerk, they are put to the Bot's own model at low effort. That model is known to work for this Bot, while an engine's default can be missing behind a gateway. On Claude the effort is set for the call itself, since `CLAUDE_CODE_EFFORT_LEVEL` in the user's settings would win over the option.

## 5. Helpers

| Step | How | Existing code |
| --- | --- | --- |
| Start | `work` creates a session through the path `session_start` uses (`executeSessionStart` with `Helper` filled), with the Bot's ID and the chat as wake parent. Its first message is the task, the user's message it came from, the answers of the helpers it comes after, the user's situation, and the time. Its job is written down before its first turn begins, so nothing it says or fails at is lost. A project or computer named in the call may be one of the user's other computers | `session_capabilities.go`, `noteBotJob` |
| Who is answered | `user` when the user's message started the turn that gave the work, nobody when the Bot started the work itself; `me` when the Bot asks for it. A helper that answers nobody decides with `say`; if it ends without deciding, it is asked once, and without an answer nothing is said. An answer for the Bot over 4,000 characters goes back once to be shortened | `startBotHelper`, `reportBotJob` |
| After the start | The answer of `work` says that Kong brings the outcome back, so the chat's turn ends at once instead of waiting. A turn that gave work to a helper or a hive is not asked afterwards whether it promised something (`handedOff`): the promise is that work | `helperNext`, `keepBotPromise` |
| Queue | At most 4 running for a Bot and 8 on a computer. The rest wait in the bots meta document, up to 40 for a Bot, and start as others end or on the Bots timer. One that comes `after` others starts with their answers. Only one start runs at a time | `startWaitingHelpers` |
| Answer to the user | The last message is posted word for word under a quote of what was asked | `reportBotJob`, `queueBotPost` |
| Answer to the talker | A hidden turn of the chat with at most 4,000 characters; the rest is a file | `deliverToBotChat` |
| Milestones | Up to 3, 3 minutes apart | `bot_progress`, unchanged |
| `tell` | A message into the helper's session for 24 hours; later a new helper starts from the answer. Told while it waits, a helper begins with the addition | `session_send`, `isOwnBotWork` |
| `stop` | Ends the helper. Nobody is told, its place is free at once, the run it worked for ends as stopped, and what it read does not count as read | `helperStopped` |
| The agent does not start | Work the user asked for fails at once and says so. Work of a routine is tried again every minute for ten minutes: the first message stays in the helper's queue, and the session that waits is told that the start failed | `helperStartsAgain`, `retryHelperStarts`, `sendFirstPrompt` |
| On another computer | The helper is a chat that lives there, and its end comes back as a peer note | `bots_elsewhere.go`, `PeerNoteWorkEnded` |
| After a restart | A helper Kong cut off goes on once from where it was, in the same session and the same run. Cut off a second time, it fails, and the user is told | `findCutHelpers`, `goOnWithCutHelpers` |

A run of a Workflow (`bots_flows.go`, `bots_routine_flows.go`) takes no place in the queue: the engine of runs starts its sessions. Its news comes back as a hidden turn of the chat: `wakeRunNews` for a run the user asked for, `wakeOwnRunNews` for one the Bot or its routine began.

A helper keeps the visibility of today's Bot work: hidden from the Sessions list, listed in the Bot's profile.

If the gate of [agents.md](agents.md) section 7 is built, the queue of helpers becomes requests to that gate and the two numbers here go away. `SupportsBareTools` then becomes an ability of the agent's description.

## 6. Places, digests, and what is new

### 6.1 Sources

`botrt/places` has one interface: given a mark, return what is newer, the next mark, and how much older there is. Three kinds implement it.

| Kind | For | Mark | Existing code |
| --- | --- | --- | --- |
| List | A session, a chat, a mailbox, a log | Position or ID | `ReadThreadHistory` already takes `after_position` |
| Versions | The session list, tasks, a calendar, a folder | Time of change of each entry | `diffBotSessions`, `bot_session_marks` |
| Text | Anything else: a page, a command, an app's tool | The text of the last look | `readBotWatch`, `diffBotWatchLines` |

### 6.2 The hook after a tool answer

`ctrlmcp.Gateway.executeToolCall` is the one place every Kong tool call of every engine passes. For callers that are a Bot's sessions it runs the handler inside `Service.BotToolCall` (the gateway's `BotToolWrap`):

1. **Place**: a reading tool called without a position starts after the reader's place. The new mark is kept with the helper (`Session.Helper.Places`) and written to `bot_places` only when the helper ends well. A reader is the Bot, or the routine a helper works for.
2. **Header**: "12 new; 340 older, last read yesterday at 18:20".
3. **Traces**: what the user did about the subjects in the answer (8.4).
4. **Size**: for a talker, an answer over 4,000 characters becomes a file.

The hook finds the subjects of an answer in its text: session, task, and web addresses. The Bot's own sessions are no subjects and no entries of a list that changed, since they move with everything the Bot does.

A session on another computer passes the same hook: the read goes to that computer, and the place, the header, and the traces are added on the Bot's home host. A session's subject is `session:<ID>` on every computer, so a trace one computer saw matches what another one reads.

### 6.3 Digests

A digest belongs to its session and is stored on the session's computer. The model call happens on the asking Bot's home host, since that is where its engine is.

A digest is written when somebody asks about a session, from the old digest and the messages since. One that is at most 12 messages behind, or that goes further than asked, is used as it is.

For a session on another computer:

1. `agent.session.digest.get` returns the text and the position it goes up to.
2. If the session has moved, the home host reads only the newer messages and asks its clerk for the next digest from the old one and the new messages.
3. `agent.session.digest.put` stores it, unless a newer one is there already.

### 6.4 What does not pass the hook

A command a helper runs in its engine's own shell does not go through Kong. Its output carries no header and no traces. What the user did about the same subject reaches the helper as an event (8.5).

## 7. Time and senses

### 7.1 One loop

The Bots timer (`bots_engine.go`, `tickBots`) stays the only timer. For each routine that is due:

1. A watch trigger (a page, a command, a Kong event) is checked without a model. Nothing new: no session, no chat entry, no tokens.
2. Something new, or a schedule that is due: a helper starts with the routine's instruction, its notes, and what started it. The helper answers nobody: it decides with `say` what the user hears, also when the user tests the routine.

Runs of Workflows wait for the same things, and this loop looks for them too, also on a computer without a Bot ([workflows.md](workflows.md) 3.4, `flow_senses.go`). On such a computer it looks at the sessions and computers only while a run waits for one of theirs. What a run last saw of a page is kept beside what Bots saw (`bot_places`).

No routine runs in the Bot's chat. By time alone a routine runs at most once an hour, whatever its schedule says (`rested`).

The loop does nothing until the engine of every Bot here is registered (`botEnginesThere`). Kong registers its engines a few seconds after the service starts, and the loop began before: a turn that goes on after a restart then failed for good, and a conversation ended without its summary. An engine that never comes holds the others back for one minute at most. Registering an engine wakes the loop.

### 7.2 Saving a routine

One function validates a routine for the tool, the app, and `kong_api` (`ValidateBotRoutine` in `agentproto`). It gains one rule: a schedule looks at most once an hour (`MinBotScheduleEveryMinutes`); looking more often is a watch, which costs nothing while nothing changes. The refusal says so. Stored routines with a faster schedule are raised to hourly when they are loaded.

### 7.3 `keep`

A helper that works for a routine can call `keep` with notes and a time for the next look. Kong stores both in the routine's record, hands the notes back with the next run, and starts the routine by no schedule or watch before that time. An event, a webhook, or the user still can. This replaces state files and scripts a routine builds for itself today.

A step of the Bot's own work ends with `keep` too: `brought`, and `next_step` (with `next_look` or `wait_for`) or `end` ([bot-initiative.md](bot-initiative.md) 4.2). Such a step is a helper with a `WorkID`. How it ended is no news and no message.

### 7.4 News and check-ins

- `observeBotSessions` and `observeBotDevices` stay. Each event is joined with the user's traces about its session.
- The question to a model that sorts news (`bots_triage.go` `triage`) is deleted. Kong wakes the primary Bot's talker with the gathered lines when a burst is over and something waits for the user or failed that they have not got to (`bots_news.go`). What the user only looked at or settled wakes nobody.
- A check-in is a hidden turn of the talker, as today, with what is new since the last one, HEARTBEAT.md, and what the Bot kept for it with `say`. A routine's message does not count as the Bot's own unanswered word, so it does not hold the next check-in back.
- A check-in or a turn about news ends with `say`: nothing, now, or later (`ownTurnEnds` in `botpersona/initiative.go`). The text of these turns used to ask the Bot to write its message, or nothing at all. Live, the model then wrote "nothing new" in two of two check-ins that had nothing to say; told to decide with `say`, it decided nothing with its reason, and no message appeared (section 15). The cost is one more request in such a turn, the one after the tool's answer.
- A turn of the chat has an origin (`bots_turn.go`). Nobody asked for a check-in (`check_in`) or for what Kong brings on its own (`news`: news of sessions, a message that came back, the answer of work the Bot began itself). A promise kept or the answer of work the user wanted is `follow_up`. What the Bot says in a turn nobody asked for is on record as its own word (section 9).

## 8. Seeing the user

### 8.1 What the apps report

`agent.bots.presence` exists: every open Kong app sends it to every computer with Bots, on change and every 30 seconds. It gains:

| Field | Meaning |
| --- | --- |
| `front` | What is in front in Kong: a session, task, Bot chat, file, or page, and since when |
| `pace` | Whether the user is typing or clicking steadily, in three steps. Never which keys |
| `outside` | Front app and window title outside Kong, only where screen memory is on, which already asks for the permissions |
| `here` | Somebody is at the device, whatever the system says about notifications |
| `same_computer` | The app runs on the computer it reports to |

An app sends `front` and `pace`. `outside` is filled by the server for an app on its own computer, from the screen memory that runs there, and only while Kong is not in front. A Bot's chat in front is the subject `bot:<ID>`: it is talk with the Bot and never an act about anything.

A new call, `agent.user.trace`, reports single acts an app sees and the server does not. Kong's own apps need it for nothing today: reading, marking, answering, and stopping all reach the server as the calls they are, and **Useful** and **Not needed** go through `agent.bots.sayings.react`. A system notification that is swiped away is not reported by macOS or iOS, so `put_away` is a kind other apps may send and Kong's never do.

### 8.2 What the server knows itself

The user wrote in a session, answered or approved a request, marked something read, stopped a turn. Each writes a row to `user_traces` on its own computer and goes to the primary Bot's home host as a peer note, the way screen memory spans travel today (`PeerNoteActivity`).

The read marks change in one place: `isActiveSessionVisibleForAutoRead` also asks whether somebody is at the device (`Host.NobodyHere`), so a session on an empty screen stays unread, and is read when somebody comes back.

A session that waits for an approval keeps its unread badge when the user looks at it. That they looked is known all the same: what was in front for long enough becomes an `opened` trace.

"Somebody is here" is a field of its own (`here`). `InUse` stays what it was: here, and the system lets Kong notify.

### 8.3 The situation

`botrt/traces` keeps the newest state in memory and answers `Situation(now)`: where the user is, what they are on and since when, whether they can be spoken to, what they did lately, and what they opened and left. At most 400 tokens. It is part of a helper's first message and of what a talker hears with each message.

### 8.4 Traces in tool answers

The hook of 6.2 asks `user_traces` for the subjects of an answer and puts the lines in, by time where the answer has times (a session, a chat) and under "What the user did about this" otherwise. Each subject a session reads is added to `Helper.Subjects` (for a talker, to its turn).

### 8.5 While it works

When a trace arrives whose subject a running Bot session has touched, Kong sends "The user has just …" into the running turn with `sendInternalSteer`. That exists and is used for reminders today. It needs `SupportsNonDestructiveSteer`, which Codex, Claude, and Antigravity have. On an engine without it, the line comes with the next tool answer.

### 8.6 Echo

`bot_sayings` records how each unasked message was taken:

| Taken | When |
| --- | --- |
| `opened` | The user opened or read its subject, or read the Bot's chat |
| `answered` | The user wrote in the Bot's chat within 30 minutes of it |
| `acted` | The user wrote in, answered, or stopped the session it was about |
| `left` | A day went by with none of these. It is computed when read, not stored |
| `useful`, `not_needed` | The user said so, under the message (**Why now?**) or in Settings. This wins over what Kong saw |
| `put_away` | Only from an app that reports it |

At night the clerk turns the last days into a few lines of guidance in `<StateDir>/bots/guidance.md`, which every Bot begins with and the user can edit. What the user says in a chat about what they want to hear is written there at once.

## 9. Voice

`say` takes a decision (`nothing`, `now`, `later`), a time or moment for `later`, the text, the subject, and a reason. A turn the user started needs no `say`: the reply is the answer.

| Decision | What Kong does | Existing code |
| --- | --- | --- |
| `nothing` | One row in `bot_sayings`. Nothing in the chat | New |
| `now` | Posts the text as the Bot's message and routes the notice | `queueBotPost`, `routeBotNotice` |
| `later` | Keeps the row and looks on every tick whether its moment has come | New, on the Bots timer |

The code is `bots_say.go`. A message for the next check-in is handed to that check-in, which decides. A message whose moment does not come within a day goes back to its author. A message that waits for a break goes out right after the talker's next answer to the user, the quick first answer included (`sayAfterAnswer`); until then the talker's desk names its helper and subject without the text (`heldSayingLines`). Moments are computed from the situation, without a model: a break (the app in front changed after a long stretch, a meeting ended, input paused, or Kong is in front on their phone; the user has to be there, so being away is no break), away (no computer in use and Kong not in front on the phone), a time, or the next check-in.

Before anything is sent, Kong looks for traces about its subject that are newer than the decision. If there are any, the message is not sent. It goes back to its author with what happened: into the helper's session while that is at most 24 hours old, otherwise as a hidden turn of the talker. Kong never drops a message itself.

A notice is removed from every device once its subject was opened or dealt with (`clearNoticeOfSaying`), as `clearReadBotNotices` does for the Bot's chat. A notice about something newer stays.

The message in the chat carries the decision's ID and the reason (`BotEventDetail.SayingID`, `Why`), so the user can ask **Why now?** under it and call it useful or not needed.

What nobody asked for is said only by a decision. When such a turn, or a helper that answers nobody, ends with plain text and no `say`, Kong asks it once to decide (`askToDecide`, `askHelperToFinish`) and sends what it then decides. Without a decision the text stays in the record with its reason (`reasonEndedWith`) and the user is not disturbed. The user waits for the answer in three cases, which are said as they are: a pat or **Check in now**, a turn they wrote into, and a routine they test.

## 10. Usage

Every model call writes to `bot_usage` with an owner:

| Owner kind | Source |
| --- | --- |
| `talk` | Turns of the talker the user started |
| `work` | Turns of helpers the user's messages led to, and the chat's turn that brings their answer (`TurnOriginWorkDone`) |
| `routine` | Helpers of a routine, by routine |
| `on_its_own` | Check-ins, news, promises |
| `own_work` | Steps of work the Bot took up for an interest, by piece |
| `upkeep` | Helpers the Bot started itself that belong to no routine and no piece |
| `clerk` | `GenerateText`, once it returns tokens |
| `review` | The engine's reviewer of commands |

`agent.bots.usage` returns these rows. There is no limit anywhere.

When Codex resumes a thread, it sends the usage the thread had before. That notice belongs to no running turn, so it sets the session's totals and is no model call (`replaysTokenUsage`, `SyncCodexTokenUsage`); counted as one, the last call before a restart was added to the first turn after it.

Conversations the engine runs beside a session are not Kong's: Codex's reviewer of commands, and the sub-agents Codex starts itself. Kong reads what they used from Codex's own records after each turn (`countBotSides`), follows them down (a sub-agent's review, the sub-agent of a sub-agent), and counts each token once: reviews under `review`, sub-agents under the owner of the session they belong to. A side conversation that began before this computer counted anything (before its `bot_usage` table was made, `BotUsageSinceMs`) is counted from where it stands: what it used until then belongs to no day Kong has a row for.

## 11. Text

| Text | Where | Who writes it |
| --- | --- | --- |
| Character and voice | `botpersona` | Kong, as today |
| One line for each ability | `botpersona/abilities.go`, new | Kong |
| The one rule: ask before writing to other people, spending money, deleting for good | `botpersona` | Kong |
| Guidance: the kinds of situations worth a word, the principle of restraint, what the user cares about | `<StateDir>/bots/guidance.md` | Starts with Kong's text; the user's from then on |
| Knowledge of the user's world | Files in the Bot's folder | The Bot and the user |

`botBlockHowYouWork`, `botBlockStayFree`, `botBlockPrimary`, the check-in texts that name session tools, and `botBusyNote` are deleted.

## 12. Calls for apps and agents

Every one is in `internal/kongproto/methods_table.go` and therefore in `kong_api`.

| Call | Purpose |
| --- | --- |
| `agent.bots.presence` (changed) | Adds `front`, `pace`, `outside` |
| `agent.user.trace` | A single act of the user |
| `agent.bots.attention.get`, `.set`, `.clear` | The situation and the traces; each sense on or off; clear |
| `agent.bots.interests.list`, `.save`, `.remove`, `.read` | What the user cares about; add or change; take off for good; read what they wrote now |
| `agent.bots.own.list` | The work Bots took up themselves, with what each piece used, and when each last looked for some |
| `agent.user.words`, `agent.user.interests` | For the user's other computers: what they wrote here since a mark, and the whole list |
| `agent.bots.guidance.get`, `.set` | The lines of guidance |
| `agent.bots.sayings.list`, `.react` | What was said, held, or left unsaid, with the reason; **Useful** and **Not needed** |
| `agent.bots.work.list`, `.tell`, `.stop` | Helpers |
| `agent.bots.usage` (changed) | Rows by owner |
| `agent.session.digest.get`, `.put` | Digests |
| `agent.bots.upsert` (changed) | `talk_effort`, `own_effort` |

`agent.bots.check_in`, routines, memories, and the rest stay.

Five of these are for apps and for Kong's own servers and are not offered to agents (`kongAPIWiring`): `agent.user.trace` and `agent.bots.sayings.react` say what the user did, which an agent must not say for them, and `agent.user.words`, `agent.user.interests`, and `agent.session.digest.put` go from one server to another.

A helper has `kong_api`. A Bot's chat does not: it asks a helper.

## 13. Code

| | Files |
| --- | --- |
| **New** | `internal/agentsvc/botrt/` (pure and tested without a service), `bots_talker.go`, `bots_desk.go`, `bots_glance.go`, `bots_helpers.go`, `bots_places.go`, `bots_digest.go`, `bots_traces.go`, `bots_say.go`, `bots_news.go`, `bots_usage.go`, `turn_use.go`, `bots_echo.go`, `bots_views.go`, `botpersona/abilities.go`, schema v17, `internal/kongd/bot_runtime_methods.go`, `internal/client/agentchat/bots_attention.go`, `internal/ui/chat/bot_why.go` (**Why now?**), `internal/ui/settings/bots_attention.go` (**What Bots know about you**: the situation, the senses, guidance, and what was said with its reason), **Usage** by source in `internal/ui/settings/bots_usage.go`, a line in the chat for each helper that started |
| **Changed** | `bots_turn.go` (the block becomes the desk), `bots_told.go` (state in the database), `bots_runs.go` and `bots_watches.go` (checks start helpers), `bots_checkin.go`, `bots_events.go`, `bots_jobs.go`, `bots_work.go`, `bots_notify.go`, `bots_report.go`, `ctrlmcp/gateway.go` (the hook), `ctrlmcp/bot_policy.go` (tools by role), `codex/borrowed_project.go`, `claude/session_lifecycle.go`, `agentproto/capabilities.go`, `bot_notices.go` and `internal/client/agentchat/bots_notices.go` (richer presence), `internal/ui/chat/client_index_sync.go` (read marks) |
| **Deleted** | `bots_triage.go`, the tool `bot_report`, `composeBotBlock` with its rule texts, `tendBusyChats` and `botBusyNote`, routine runs through `deliverToBotChat`, `meta.Usage`, the 20,000 character cut of files |
| **Untouched** | Memory, mood, diary, trips, photos, voice, cards, apps, the browser, secrets, modes, incoming messages, screen memory, `bots_first.go`, `bots_busy.go` |

`internal/archlint/layers.go` lists `internal/agentsvc/botrt` with `internal/agentproto` as its only import.

## 14. Order and tests

The eight steps and their numbers are in [bot-runtime.md](bot-runtime.md) section 14. Each step maps to code as follows.

| Step | Code | How it is tested |
| --- | --- | --- |
| 1 Count | `bot_usage`, tokens from `GenerateText`, owners | Fake driver with scripted usage; then one day compared with the engines' own logs on two computers |
| 2 Talker | 2.1, 4 | Fake driver for renewal, restart, and what is sent; Codex on a test server for size and speed |
| 3 Helpers | 5 | Fake driver: queue, answers, failures, restarts |
| 4 Places | 6 | `botrt` unit tests; a session of 1,000 messages in the fake store |
| 5 Time | 7 | A simulated day on the Bots timer with a fake clock |
| 6 Seeing the user | 8, 9 | Recorded situations replayed against the hook; live runs on Codex with and without guidance |
| 7 Screens | UI | Real renders, then the running app on Mac and iPhone |
| 8 The whole | | Copies of the three Bots' files on a test server |

Tests use the fake driver and replays. Live runs use Codex, never Claude Code.

## 15. What is proven, and what is not yet

Tried on 2026-12-26 with Codex 0.180.0 through its app server, each run in a new process:

| Run | Shell used |
| --- | --- |
| New thread, tools on (control) | yes |
| New thread, talker setup | no |
| The same thread resumed with the talker setup | no |
| The same thread resumed without it | yes |
| A thread started with tools, resumed with the talker setup | no |

So the setup holds across a resume, and a thread does not remember it: Kong passes it on every `thread/start` and `thread/resume`. A test with the fake app server fails if one resume of a talker goes out without it.

### 15.1 The whole, live

Run on 2026-12-26 on a test server of its own (no Tailscale, its own state folder), with Codex 0.180.0, the model the first Bot uses, and copies of the three Bots' files. The Bots' real routines and check-in lists were not run: a copy that acts would do real things a second time.

| What | Result | Target |
| --- | --- | --- |
| "Are you there?" to a Bot that is free | Answered by the quick answer alone: 3.2 s, 8,099 tokens, no turn | At most 20,000 tokens, first words within 10 s |
| A request of the talker | 12,700 tokens when its conversation begins, 27,600 after about 30 turns | Begins under 16,000, renewed at 40,000 |
| A request for work ("the last five commits, and the most important one") | First words after 3.8 s; the chat's turn ended after 11.7 s; the helper worked 30 s and its answer was right | The chat stays free |
| A restart of the server | Threads resumed with the same bare tools; the working effort kept | |
| The chat tries to write a file or to start a sub-agent of the engine | The patch is refused by the read-only sandbox; the sub-agent has no shell and could only call `work` | Nothing heavy in the chat |
| A watched command, unchanged | No session, no model call, no disk write, at three checks in a row | 0 tokens |
| The same, changed | Noticed at the next check, a helper told the user in one message | |
| A timed check-in | Begins only after five quiet minutes, and not at all while the Bot's own word of the last three hours is unanswered: no model call | |
| Two sessions wait, the user opened one | The check-in spoke of the other only (24,245 tokens, 5.8 s) | Says what they have not seen |
| The same with the guidance text removed | Spoke only of the one not seen (25,136 tokens) | Works without guidance |
| Everything seen, with and without guidance | `say` nothing, with the reason that the user had looked at it; no message (2 of 2) | Silent |
| A new session waits, unseen, with and without guidance | `say` now, with the Bot's own reason under **Why now?** (2 of 2) | |
| Usage against Codex's own records | Equal to the token for every thread on record, also for the first turn after a restart | Within 2% |

Defects the live run found, none of which a test with the scripted engine had shown. Each is fixed and has a test:

| Defect | Fix |
| --- | --- |
| The first turn of the chat stored the talking effort as the Bot's working effort, so every helper after it worked at low effort | `workingSelection`, `talkingSelection`; `TestTalkingLeavesTheWorkingEffort` |
| After `work`, the chat kept its turn open and polled with the engine's `sleep` | `sleep_tool` off, and the answer of `work` says that Kong brings the outcome back |
| Codex left its own tools in the chat's thread | More features off, a read-only sandbox and approval `never` on every turn of the chat |
| A promise check woke the chat while the helper it had just started was at work, and the chat wrote a pointless line | `handedOff` knows `work` and the hive tools |
| A check-in that just wrote its message left no record, so **Why now?** and the nightly learning missed it | `noteUnaskedMessage`; `TestUnaskedMessagesAreOnRecord` |
| With nothing to say, the model wrote "nothing new" (2 of 2 check-ins) | Turns nobody asked for end with `say` (7.4) |
| Tokens of the sub-agents Codex starts itself were not counted (27,485 in one probe) | `countBotSides`; `TestBotUsageCountsTheEnginesSubAgents` |
| The usage Codex repeats on a resume was counted as a model call (26,789 tokens too many after one restart) | `replaysTokenUsage`; `TestReplayedUsageIsNotCountedAgain` |

What the numbers also say:

- A request of a helper is about 23,000 tokens before it reads anything (Codex's own instructions and tools, most of it cached), and a turn that decides with `say` takes two requests.
- The Bots' working effort today is the highest one. With it, the helper of the changed watch explored for 187 s and used 340,894 tokens; the same change at medium effort took 26 s and 72,885 tokens. The effort is the user's choice. Since 15.2 work nobody asked for has an effort of its own (`OwnEffort`, section 3).
- The targets for a whole day (3 million and 25 million tokens) can only be read from **Usage** once the build runs on the Bots' own computers.

### 15.2 On a real computer

Installed on 2026-12-26 on one of the owner's Macs, which keeps two Bots with weeks of history and the owner's own Codex setup. Nothing there was a copy. The database step from 16 to 17 only adds tables; the store and the app were backed up first.

| What | Result |
| --- | --- |
| "Are you there?" to a Bot that is free | Quick answer alone: 7.2 s, 19,389 tokens with the promise check that follows every answer |
| A work request (the last three commits of a repository) | First word after 6.2 s, chat free after 16 s, the helper done in 78 s, the right answer in the chat 100 s after the request. Chat 46,488 tokens, helper 195,494, the turn that brings the answer 24,901 |
| A conversation that rested 30 minutes | Ended by itself, summary of 399 characters written, the next message began a new thread |
| A tap on the Bot's face | 13 s, 50,262 tokens, no session read. It named one session that had gone wrong on another computer, from its digests |
| News of a finished session, twice | Kept for the next check-in, no model call |
| A request of the talker when its conversation begins | 19,716 and 22,912 tokens, above the 16,000 aimed for. About 5,000 of them are the owner's own global `AGENTS.md` of Codex, which Codex gives every thread; the test server had none |
| A helper a Bot started of its own accord, at the effort `persistent` | 22.5 minutes, more than 169 commands, 12,917,582 tokens (12.6 million read from the cache) for one question about where a limit comes from |

What only the real computer showed, each fixed with a test:

| Found | Fix |
| --- | --- |
| The first message after the update went into the chat's old thread of 140,000 tokens: 71 s, three compactions, 301,678 tokens | `ownOlderThread` (4.3), `TestThreadFromBeforeConversationsIsSetAside` |
| The first count of side conversations put two days of old reviews on today: 5,252,663 tokens under `review` | Counted from where they stand (section 10), `TestSideConversationsFromBeforeCountingStartWhereTheyStand` |
| The chat's turn that brings a helper's answer counted as `on_its_own` | `TurnOriginWorkDone`, `TestTurnOriginAndRefsForPrompt` |
| Right after a restart the loop ran before the engines were registered. A conversation ended without its summary, and a turn cut off by the restart was tried once, failed, and was not tried again: the answer of 22 minutes of work did not reach the chat until the user asked for it | `botEnginesThere` (7.1), `TestBotsWaitForTheirEngines` |

Changed after that run, on the owner's word ("optimize according to your suggestions"):

| What the run showed | Change |
| --- | --- |
| One helper a Bot began itself used 12.9 million tokens at the effort picked for the Bot | Work nobody asked for has its own effort, medium unless set (`OwnEffort`, section 3); `TestWorkNobodyAskedForTakesLessEffort`, `TestOwnWorkEffort`, `TestFitEffort` |
| A request of the talker was 19,716 tokens and more | The list of skills and the team text of Codex are left out of the chat and of single questions (section 3), about 6,100 characters. The global `AGENTS.md` cannot be left out; `TestCodexGivesABotsChatNoToolsOfItsOwn` |

The same computer afterwards, same Bot:

| What | Before | After |
| --- | --- | --- |
| First request of a check-in turn | 25,006 tokens | 22,318 tokens, with a longer event text |
| A quick answer with its promise check | 19,389 tokens | 16,112 tokens, 6.8 s |
| A helper the Bot began itself in that check-in | effort `persistent` | effort `high`: 64 s, 153,029 tokens, answer brought to the chat |

The request of the talker is still above the 16,000 aimed for. What is left above it is the global `AGENTS.md` (about 4,500 tokens), which only its owner can shorten.
| A stop of the idle server fell between a helper's end and the turn that brings its answer | A session counts as at work while its end is on its way to the chat that waits for it (`holdEnding`), so `server.stop` refuses and the app does not see an idle server; `TestEndOnItsWayCountsAsWork`. [Incident](../incidents/2026-12-26-an-update-cut-off-a-helpers-answer.md) |

Not fixed, because they are older than this work or a choice of the owner:

- A Bot that had no turn since the quick answer exists has no turn to hang one on, so its first message after the update is answered by a turn (30 s) and not at once.
- What the user opened is only known from apps that run this build. With one computer updated, the Bots there see where the user is, and nothing of what they opened on their other devices.
- `TestClearedContextIsNeverHandedToAModelAgain` fails about once in twenty runs, with and without this work.

### 15.3 Still open

| Open point | Why it matters | Settled in |
| --- | --- | --- |
| The running app on the Mac and the iPhone | The screens were checked as real renders, light and dark, not in a running app | After an install |
| Claude keeps Kong's tools with `--tools ""` | Claude Code is never used for tests here; the launch arguments are tested, a live run is not | The first Bot on Claude |
| A line sent into a running turn arrives late during one long tool call | The Bot may finish a step the user has just made pointless | Measured with the scripted engine only |
| Subjects found in free text are incomplete | The Bot then sees less of what the user did. It is never told something false | By design |
| The summary a clerk writes at low effort is good enough | The talker depends on it after each renewal | Renewals ran live on a real computer (15.2); how good the summaries are shows over days of use |
| Sessions on other computers | Places and digests were tried live on the Bot's own computer only | After an install on two computers |
| Window titles outside Kong | Need Accessibility, as screen memory does. Without it Kong knows only what is in front inside Kong | Stated in the app |
| Phones | The Bots code runs on computers only. A phone reports presence and traces and shows everything, but hosts no Bot | By design |
