# Hive (agents working together)

- **Status**: Built on `main` (2026-12-20), not released yet. All eleven groups of section 10 are built: rooms with own copies or one shared folder, merging, recorded checks, a second member after two failures, the review and its conclusion, Each on their own, members on other computers, asks between sessions, the room as a group chat in the app on the Mac, the iPhone, and the iPad, Have another agent check, and rooms a Bot opens for the person. Swarm is deleted (section 11). Checked with live Codex agents through the tools, also across two computers; the interface is checked in rendered tests, not yet on a real phone or iPad.
- **Group 12, "Agent on a computer"**: built on `main` (2026-12-22), not released yet. Members are picked as an agent on a computer; kinds of work, **Let Kong pick** in rooms, and the Researcher and Verifier slots are deleted.
- **Group 13, "The hive is a group chat"**: built on `main` (2026-12-22), not released yet. It replaces the cards of 7.2 as they were: the rounds and their folds, the conclusion card, Who's doing what and Tasks above the composer, and the To chip. How the hive works is unchanged, except that one message may name several members (4.3). Checked in rendered tests, not yet on a real phone or iPad.
- **Group 14, "A hive starts in the message box"**: built on `main` (2026-12-22), not released yet. It replaces the opening sheet of 7.1, for starting a hive and for bringing somebody in, and the empty message box says whom a plain message goes to when that is not the lead (7.2). Checked in rendered tests, frame by frame where things move, not yet on a real phone or iPad.
- **Domain**: How agent sessions of any engine, on any of the user's computers, ask each other for help and do one job together from a shared task list, with Kong's own code keeping the work moving and the user in charge.
- **Product link**: [PRODUCT.md](../../PRODUCT.md) section 1 ("Kong breaks it down, delegates the work to the best-suited machines and models on hand, and drives it forward autonomously"), core scenarios 1 and 4, and core problems 1, 2, and 4.
- **Related Specs**: [scheduling-and-sessions.md](scheduling-and-sessions.md), [worktrees.md](worktrees.md), [remote-attached-workspaces.md](remote-attached-workspaces.md), [mesh-network.md](mesh-network.md), [devices.md](devices.md), [bots.md](bots.md), [mobile-experience.md](mobile-experience.md)

## 1. Principle and sources

### 1.1 The principle

Hive is the one way agents work together in Kong. It has two parts:

- **Asking**: one agent asks another agent something and gets the answer back, without waiting inside its turn.
- **Rooms**: a few agents do one job together from a shared task list.

In the app a room is called a **hive** (Chinese: 蜂群): every screen, menu, and status line says hive, and the old words room and group are not used. Room stays the name in the code, the records, and the agents' tools (`room_open`, `room_say`, ...).

Kong's own code runs a room: it hands out tasks, wakes whoever has something to do, notices who stalled, brings finished work together in one place, and asks for a final check. That code never calls a model, so keeping the work moving costs nothing; agents spend tokens only on the work itself. There is no boss agent whose stall stops everybody. The user is a member of every room: what they say wakes the members it is for, stopping one member pauses the room, and only they make the calls the agents leave to them.

### 1.2 Sources

- **DSH Go Hive**, version 2.1.2 (commit `f5fd6e51f`, 2026-12-19): `docs/design/agent-hive.md`, `runtime/bridge/dsh-go-bridge/lib/hive/{feed,node,room}.js`, and `lib/agents/{peers,peer-tools,rooms,neighbours}.js`. Its rules for running a room are taken over nearly unchanged; its transport between computers is not (2.1).
- **Kong Swarm** as of `5925b819`: `internal/agentsvc/sched/swarm` and its board in the app. Its worktree isolation, remote workers, failed-check tracking, wake watermarks, and rate limit carry over; its lead agent, plan file, channels, modes, and model slots per kind of work do not.

Visual design stays Kong's (T3 Code surfaces and [DESIGN.md](../../DESIGN.md)). Hive's honeycomb map and its look are not copied.

## 2. The synthesis

### 2.1 What comes from where

| Topic | DSH Go Hive | Kong Swarm | Kong Hive | Why |
| --- | --- | --- | --- | --- |
| Who keeps the job moving | Host code at no model cost; the first member splits the job | A lead agent (Coordinator) writes the plan and is woken to manage | Kong's code at no model cost; the member that opens the room splits the job, and the next member takes over when it cannot | A lead agent stalls everybody and spends tokens on managing |
| Task list | Shared list: add, take, steps, done, drop, depends on, for one member, ask the person, files made | A plan only the lead writes | Hive's list (4.2) | Members pick up work themselves; nothing waits for a manager |
| Waking | The person's words wake those they are for; an agent's word to everybody wakes nobody; `@member` wakes one | `@name`, `@all`, and `@#channel` wake; 20 posts per 10 s | Hive's rules; channels dropped; Swarm's rate limit kept (4.3) | Fewer needless wakes, fewer tokens |
| Stalls | Remind once, then free the task; when nobody takes it, give it to one; then the person | An idle detector wakes the lead | Hive's rules, read from Kong's one busy rule (4.4) | No model is needed to notice a stall |
| Files | One shared folder; members are asked to keep to different files | An own worktree per editing worker; nothing brings them together | An own copy per member, and Kong merges each finished task into the room's copy; one shared folder with file claims where copies are impossible (4.5) | Real isolation without a manual merge at the end, and very large projects still work |
| Checking | The first member reviews the whole | A verify kind of worker; two failed checks promote a worker to plan review | Evidence from the commands members really ran; two failures in a row bring in a second member; the final review goes to fresh eyes (4.6) | "Done" should not rest on the model's word (PRODUCT.md problem 4) |
| Models | The person picks agents | A model slot per kind of work (researcher, executor, planner, verifier) | Whoever opens the room names each member as an agent on a computer, with that computer's own models (4.1) | Each computer has its own agents and models, so a choice made from another computer's settings can name what is not there |
| Other computers | Every host keeps a copy of the room; hosts reach each other only through the phone app | The board stays on the project's computer; remote workers mount the project | The room lives on the project's computer; members may be on any computer on Kong's network; the room is never copied (4.9) | The files are on that computer anyway, so a copy of the room elsewhere buys nothing |
| Asking outside a room | `send`, `wait` up to 150 s, `read`; a tree of asks; 20 asks per request | `session_start` with `wake_when_done`; `session_send` brings nothing back | `session_start` and `session_send` both take `wake_when_done`, and the answer comes back as a wake; Hive's tree and limits (5) | One path, and no agent ever blocks waiting for another |
| Independent opinions | "Each on their own", then one member combines the answers | None | Kept (4.7) | Cross-checking between engines (PRODUCT.md scenario 4) |
| Runaway limit | 60 rounds without the person, then ask | A post rate limit | Both (4.3, 4.8) | |
| Storage | Append-only files, renames, commit markers | `plan.json`, `members.json`, `board.jsonl` | Rows in `kong.db`, one transaction per batch (8.2) | Atomic for free; nothing is ever half written |
| Permissions | Messages carry no permission | A started session never exceeds its starter's mode | Both (4.8) | |
| Names | Each member gets a name from one theme per room | The lead names workers | Hive's themed names | Members and rooms are easy to tell apart and to `@` |

### 2.2 Drawbacks removed

- **From Hive**: computers no longer need the phone app open to reach each other; members no longer share one folder on trust; a room's state is not copied and reconciled across computers; a member's word is no longer the only evidence that work is done.
- **From Swarm**: no lead agent to stall or to pay for; members claim work themselves; parallel edits come together automatically instead of staying in separate worktrees; one task list instead of a plan, a board, and channels.

## 3. Concepts

- **Ask**: a question from one agent session to another. Its answer is the last message of the turn the question started. Every ask ends with an answer, a failure, or a withdrawal.
- **Room** (a group, in the interface): one job some agents do together. It belongs to one project and lives on that project's computer, and in one chat, its home.
- **Home**: the session a room lives in, the first member's. A room opened from a chat makes that chat a group: same sidebar row, title and history, and every agent that joins belongs to it. A room started from a new chat has the first member Kong started as its home. A Bot's room has no home (7.6).
- **Lead**: the first member still in the room, the agent of its home: the chat the person is in is always the lead, and everybody else is a helper that joins it. The person's plain messages go to it. It gets no say over the others: Kong's code keeps the work moving (4.4). The interface marks it **This chat · leads**, and only **Leads** where it is not the person's chat yet (a new chat before it is sent) or not at all (a Bot's room). The lead never changes while the room lives in its chat.
- **Stand-in**: while the lead is stuck (4.3), the next member that is not hears the person's plain messages.
- **Member**: one agent session in a room, with its own name, engine, model, and computer. A member is a session, not an engine, so a room can hold two Codex members.
- **Opener**: the member that works out how the job splits. By default the first member, the lead.
- **Task**: one part of the job, on the room's task list.
- **Organizer**: Kong's code that keeps a room moving. It never calls a model.
- **Room branch and own copies**: when the project allows it, the room works on a branch of its own (the room branch), and each member works in its own copy of that branch (4.5).
- **The person**: the user. They are a member of every room, under the name `you`.

## 4. How a room runs

### 4.1 Opening

- **Ways to open**: `/hive <goal>` in any session's composer (that session becomes the first member, the opener and the lead, and the chat becomes the group; in a chat that is a group already, `/hive` goes back to the group with what was typed waiting in its composer); `/goal /hive <goal>`, in either order, for a hive that keeps going until done (4.11); **Start a hive** on the new chat screen, and the hive button in any message box; an agent with `room_open` (6); the Bot (7.6).
- **Choosing members**: a member is an agent on a computer. The person sees and changes each one in the message box before anything starts (7.1, 7.2); an agent that opens a room names them with `with`, from what `session_targets` lists (6). Kong does not pick members, and rooms do not read the model slots in Settings.
  - **Agent and model** come from the member's own computer: the agents installed there, and the models that agent lists there. With no model named, the agent's default on that computer is used. Effort and speed, when chosen, go with the model.
  - **Computer**: the project's own unless another is named (4.9 says which can be).
  - **The opener's own**: an agent that names none gets its own, with its own model and effort on its own computer, and that agent's default elsewhere.
  - **Nothing is swapped silently**: an agent, model, effort, speed, or computer that is not available is refused with what is, so what the person saw before starting is what starts. Every member is checked before any starts, so a refusal leaves no sessions behind.
- **A member that cannot start**: one whose first turn cannot start counts as finished with a failure, so the room never waits on it.
- **Id and names**: the person's device picks the room's id, and the members' names follow from it (`agentproto.NewRoomID`, `RoomMemberNames`). So the hive shows at once under the names it will have, and the same characters stay with it on every device. An id that is taken or malformed is refused, and an older Kong that gives the room an id of its own still works. A hive that does a node of a Workflow takes the names its members have in the drawing, and their characters with them (`Room.NamesFrom`).
- **Title**: a room is named after the goal's first phrase, about 32 characters at most, with no model call. An agent that opens one gives it a title.
- **How the job is done**: **Split the work** (the default) or **Each on their own** (4.7).
- **Who starts**: the opener alone, by default. An agent that opens a room may name more starters. They are woken together: the opener splits the job and puts the parts on the list; the others read up meanwhile, take a part as soon as there is one for them, and change no files before they have taken one.
- **The person's task**: a room works on the task ([tasks.md](tasks.md) 8) of the chat it lives in, and a new hive can be started with one. Members are told the task's title and address with the goal. A room a Bot opens works on the task its goal names.
- **What the opener is told**: if the job splits into parts, put them on the list and take one, and the others are woken for the rest. If it does not split, do it alone, and before finishing have another member look over the result.
- **When an agent opens one**: `room_open` tells agents to open a room rather than use their own subagents when the person asks for several agents to work together, or when the job needs different agents or another computer. Quick lookups inside an agent's own work stay with its own subagents, since a room starts sessions and costs more.
- **An agent opening a room**: an agent gets a room's tools only when a turn starts, so the turn in which it calls `room_open` has none of them. `room_open` tells it to end that turn at once, and Kong wakes it as soon as the turn ends, with the tools and the room's brief.
- **Adding members later**: at any time, the person from the composer, the @ card, the ring or the details (7.2), or the opener with `room_invite`.

### 4.2 The task list

A task has:

- `title`: what it is, for the person: at most four words, in the language they wrote in.
- `details`: for whoever takes it: what exactly, which files it may change, and how to tell it is done. Shown only to the member holding it or able to take it.
- `steps`: optional stages. A member's own plan or to-do list, while it holds a task, becomes that task's steps; it reports nothing separately.
- `needs`: tasks whose result it uses. It is free only once they are done.
- `for`: one member only. It stays with that member until the member cannot go on or is out of reach.
- `changes`: in a shared folder only (4.5): the files and folders it changes, or `none`.

States: `open` (free), `doing` (held by one member), `asking` (waiting for the person's answer, with optional choices), and `done` (with a result whose first line says what came of it). A member takes a task, reports steps, finishes it, or gives it back with a reason. Every task ends up `done`, `asking`, or `open` and offered to everybody.

### 4.3 Waking

Every wake is a Kong system event (`<kong_system_event>`): it renders as a notification row, waits in `PendingSystemEvents` while the member is busy, and drains with the others as one wakeup turn. Event-sequence watermarks keep one settled turn from waking anybody twice.

- What the person says goes to the lead unless they name someone. A plain message wakes the lead alone; a message that names members with `@name` wakes each of them; a message to **Everyone**, which the person picks on purpose since each member spends a turn, wakes every member, and a member it is not for answers only `PASS`, which is not shown. The woken member's last message goes back to the person. Members a message did not wake read it with the next thing they do, worded as said to the lead or to those members, and the lead passes on with `room_say` what is for others.
- **A stuck lead**: a member that could not go on (its turn failed, for want of quota or anything else) is stuck until it does something in the room, gets through a turn, or the person turns to it: by name, with a message to Everyone, or with a plain one that has nobody else to go to. While the lead is stuck its stand-in hears the plain messages, is told so, and the record names it as whom the message was for. Being stuck is worked out from the records and is apart from being in trouble (4.4), which any word of the person ends for everybody, so the lead is still offered work and is back as soon as it does some. When everybody is stuck, the lead is tried again.
- A finished room stays finished when the person talks to the lead or to one member; a message to Everyone, or a new task, takes the room up again.
- What an agent says to everybody wakes nobody; members see it with the next thing they do. `@member` in the text, or `room_say` to one member, wakes that member. The app and the server find names in a text by one rule (`agentproto.RoomMentions`), so what shows bold in a message is who it wakes.
- A wake carries what is new for that member since it last looked, at most 12 messages and a count of the rest. It is built when it is delivered, so it is never stale. An offer or a review that went stale before delivery is dropped.
- A member may send at most 20 room messages in 10 seconds (Swarm's rate limit).
- Members write as people do in a group chat, since that is how the person reads the room: the point first, one to three short sentences, plain words, tasks by their titles and never by an id such as `t1`. What the chat shows by itself (a task taken, finished with its result, or given back) they do not say again. A long report goes in a file the message names. A task title longer than 60 characters is refused, as the chat names tasks in lines of their own.
- A wake's event says who woke the member, for its row in the member's chat (7.4): the detail is `<name>: <what they said>` for the person (`you`) or a member, and `kong/<reason>[: <task or member>]` for Kong's own wakes, whose reasons the app words in the person's language. The body is what the member reads: the room's news and Kong's instruction.

### 4.4 The organizer's rules

- A free task is offered to one idle member at a time, each member once, and kept for it until its turn ends. A member that ends its turn without taking it lets it go to the next. A member working on a task is not offered another; one waiting on the person's answer is, and can work on it meanwhile.
- When everybody has let a task go by and nobody is busy, it is given to one member, once. If that member cannot do it either, it waits for the person, and the room shows "stopped at" that task.
- When a member stops while holding a task, it is reminded once. If it stops again, the task is freed.
- When a member stops and the room stands still (no task on the list, nobody working or about to, and no word from a member since Kong or the person last acted), it is reminded once to put the job's parts on the list or finish the room. If it stops again the same way, Kong pauses the room for the person, so a room never shows Working with nothing going on.
- A member that cannot go on (an error it cannot get past, its computer out of reach, its session gone) says why in the room, and its tasks are freed for the others. If the opener cannot go on before the job is split, the next member splits it.
- A member whose action the person did not allow is told so, then finds another way or asks the person. The room does not stop.
- When a member finishes a task, members that have not seen the free tasks since get a fresh look.
- The review starts only once every member the person last spoke to has ended that turn, so a conclusion after a question to everybody sees every answer.
- A member that has nothing to do and looks for work is told what it holds, what is free, and to end its turn; it is woken when there is something for it.
- Nothing here calls a model.

### 4.5 Files: own copies and the room copy

Kong decides how members share files when the room opens, and the person may change it before the room starts.

**Own copies**, when the project is a Git repository with at least one commit, its Git can merge without a checkout (2.38 or later), and Kong's worktree engine runs:

- The room gets its own branch, `kong/<id>`, from what the opening session has checked out (the project folder when the person opens the room). The room remembers where it started (`base_branch`: a branch name, or a commit).
- Every member gets its own copy on its own branch, `kong/<id>-<member>`, made from the room branch when the room opens (or when the member is invited), before anybody is woken. A member's branch sits beside the room branch, not below it, because Git cannot keep a branch and branches below it at once. The copy is a lease of Kong's worktree engine with the origin `room` ([worktrees.md](worktrees.md)), and the member's session is moved into it. A member whose copy cannot be made cannot go on, and says why.
- An agent that opens a room with `room_open` during its turn is moved into its copy too. That turn still runs where it started, so it is told to change no files in it, and its next turn (4.1) runs in its copy.
- When a member takes or is given a task, and before it is woken for a free task, its copy moves up to the room branch (a fast-forward), so a task that `needs` another always starts from that task's merged result. When it cannot move up, the member is told to bring the room's work in with `git merge` first: in the reply of the call, or, when it was woken, in the brief of that turn, which then does not say its copy moved up.
- When a member finishes a task, Kong commits whatever it left uncommitted and merges the member's branch into the room branch as one commit named after the task, without a checkout (`git merge-tree`, `commit-tree`, and an `update-ref` that refuses if the room branch moved meanwhile). Then the member's copy moves up to the new room branch. This is plain Git, not a model. The member's `done` call says how the merge went.
- A clean merge is recorded on the task with its commit and the files it changed. A conflict leaves the room branch as it was and gives the task back to the same member, with the conflicting files, to bring the room branch into its copy, resolve, and finish again.
- When Kong cannot merge at all (not a conflict), it notes why on the task and pauses the room; once the person lets the room go on, Kong merges again. A task that `needs` another, and the final review, wait until that work is merged.
- What a task changed is the real diff of its merge, not a list the member gives.
- At the end the room's result is the room branch. `agent.room.diff` returns its files and patch against where it started (cut at 512 KiB). **View changes** shows them one file at a time, each picked by its name. The person brings it in with **Merge into <branch>** (`agent.room.bring`, the person only): Kong merges the room branch into the checkout of the branch the room started from, as one merge commit, and refuses while a turn runs in that checkout or while a finished task is not merged yet. A merge that does not go through is undone and its files are listed. A merge that goes through is a `brought` record, so the room shows what came in instead of the button until a member's work is merged after it, after a restart too; a word, a pause, or the end of the room does not bring the button back. What the room changed can still be read then: the diff compares with what the branch had before the room's work first went in. Kong never changes the person's branch on its own.

**One shared folder**, when the project is not a Git repository, its worktrees are off, it is attached directly without copies, or the person chose it:

- Everybody works in the project folder, or in the worktree of the chat that opened the room when it has one.
- Every task names what it `changes`. The organizer never has two tasks in progress whose changes overlap, by file or folder. A member's task must name its files or say it changes none, or Kong refuses to add it. A task the person adds without naming anything counts as changing everything, so it runs only while no other changing task is in progress.
- What a task changed is taken from the file changes Kong observes in its member's turns (the `changed` record of 8.1), relative to the project folder: each change goes to the task its member held when it made it.

Rooms that change no files, such as Each on their own, work in the project folder and are told to change nothing.

### 4.6 Checks and finishing

- **Evidence**: Kong records the check commands members actually run on a task (tests, builds, linters, the project's scripts), and whether they passed, from the command items of each settled turn and their exit codes, and from the `workspace_exec` calls with which a member on another computer runs commands on the project's computer (4.9). A shell around a command (`zsh -lc '…'`), environment settings, and wrappers such as `rtk`, `env`, `time`, and `timeout` are looked through. A check is known by its check commands alone, after the folder it changed into, so `gofmt -w . && go test ./...` and `go test ./...` are the same check. A command whose exit code could hide a failing check is not recorded: a check piped into another command without `pipefail`, or followed by `;` or `||` and more commands. A failure stands until the check runs again, in the same form or one that covers it (other flags, or without what narrowed it to a file or a test): from then on the later run counts, and when that one hides how it came out, none does. Members are told to run a check on its own, so Kong sees whether it passed. A command counts for the task its member held when the command ran (after a restart, the task it holds), and what the reviewer runs during the final review counts for the whole room. A failing check keeps the end of its output. A task shows its checks beside its result, and the reviewer sees the last run of each.
- **Two failures**: when the same check fails twice in a row on one task, the organizer asks another member, preferring one on a different engine and with nothing to do, to look at the approach with fresh eyes: a wake with the task and the failing output, asking it to tell the holder what it sees and not to take the task over. Kong notes this on the task. It happens once per task. This replaces Swarm's promotion to plan review.
- **The final review**: when every task is done (and, with own copies, merged), one member checks the whole, in its own copy moved up to the room branch (in a shared folder, in the project folder): it puts right what does not hold together, runs the project's checks, and finishes with `room_task done` and no task, its conclusion as the result: the point in one sentence on a line of its own, then what the person needs to know. With own copies, what the reviewer put right is merged into the room branch first.
- **Who reviews**: the reachable member that did the fewest tasks, preferring one on a different engine from the member that did the most. A reviewer that stops without finishing is reminded once; when it stops again, the review is handed to the next member. A reviewer that cannot go on, goes out of reach, or whose session is gone hands it on too. With nobody left to review, the room pauses for the person, and the review starts again when they let it go on. A task added, or a merge that conflicts, during the review takes the room back to work, and the review starts over once everything is done again.
- **Finished**: once the review is done the room is finished. It shows its conclusion, its checks, and its diff, and waits for the person. The task it works on gets the conclusion as a comment, and the checks.

### 4.7 Each on their own

Every member gets the same question and works it out alone: no asking the others and no file changes. When the room opens, Kong puts one task per member on the list ("<name>'s answer", for that member, changing nothing) and gives it to that member, and every member starts at once. Until all answers are in, members may say things only to the person, and the answers are kept from the other members: in their wakes, in `room_read`, and in the task list. Then the opener gets them all (each cut at 3,000 characters, with `room_read` for the rest) and writes one conclusion as the final review: the answer in one sentence, where they agree, where they differ and who is right there (checked), and what it advises. This is the room form of cross-checking between engines.

### 4.8 The person in the room

- They talk to the lead, to one member, or to everybody (4.3), attach images and files, add members at any time, add tasks, give a task to a member, and answer the questions members ask.
- Questions from tasks (`asking`), approvals members wait for, and "stopped at" tasks are the room's **Waiting on you** items. They show in the room, in the overview, and on the phone.
- Stopping any member pauses the whole room until the person speaks again. While a room is paused Kong offers no tasks and starts no review, but members' words still wake the members they name, and members are told so.
- Removing a member gives its tasks back to the list and stops the turn it is in, so it changes nothing more; the room goes on. Its session stays an ordinary session. A reviewer hands its review to another member first. The lead cannot be removed while the room lives in its chat; ending the room hands the chat back instead.
- Ending a room stops the turns its members are in, the lead's too. Deleting it does the same.
- When a room with own copies ends or is deleted, its chat leaves its copy and works again in the checkout the room started from: the project's folder, or the worktree the chat had before. It then sees what the person merged, like any chat. While its turn still runs it stays, and goes back once it rests. A copy with work that is not on the room branch (uncommitted, or not merged) keeps its chat, so that work stays in reach. The other members' chats keep their copies.
- A chat alone is no room: when the person removes the last helper, the room ends with it, and its chat is an ordinary chat again. The app asks first when finished work is not in the person's branch yet (7.2). A Bot's room lives in no chat and goes on.
- After 60 wakes and asks without the person saying anything, the room pauses and asks whether to go on. The person speaking resets the count, lets members that gave up try again, and has every free task offered afresh.
- No message carries permission. Every member keeps its own permission mode, a room never gives a member a looser mode than the session or person that added it, and no agent can approve anything for the person.

### 4.9 Members on other computers

- The room, its records, and its organizer live on the project's computer. A member's chat, the lead's included, lives on the computer that runs its agent and keeps its memory there ([chat-home.md](chat-home.md) 8). The two reach each other over Kong's network ([mesh-network.md](mesh-network.md)). There is no copy of the room anywhere else, so there is nothing to reconcile.
- A member on another computer is a session created there for the room's project, whose folder that computer borrows ([remote-attached-workspaces.md](remote-attached-workspaces.md)). `with` names the computer by name or id.
- **Which computers can hold a member**: the project's own, and any computer in reach that can mount the project, as its card reports (`attached_workspace_status`). It needs no copy of the project. A phone or iPad cannot hold one. Computers that cannot mount are shown with the reason, and `room_open` and `room_invite` refuse them with it.
- **What is on a computer**: the project's computer asks the member's computer for its installed agents and their models before starting the member there. It never answers from its own list.
- **What passes between the two** (`sched/room/elsewhere.go`): before a turn, the member's computer asks the room for the member's part of it, the brief, and waits up to 30 seconds. Without an answer the turn does not start. What the member did and how its turn ended goes to the room as a note that also arrives later, and so does what the room has for the member. A turn or a wake that a restart or a lost connection cut off is made up for once; when that is lost too, the member's task is free for others.
- The member's room tools run on the project's computer, which only takes them from the computer that has the member's chat. Files that a brief, a message, or an answer names are copied to the computer that reads it, unless it has them in its folder. Its brief says it works in its own copy through the folder it is in, never a path on the project's computer.
- Whether a member's computer is reachable comes from Kong's live connections to the user's computers ([devices.md](devices.md)). A member out of reach is offered no tasks, is not given one, is not asked for a fresh look, and is not picked to review. After 30 minutes out of reach, its tasks are freed, asks waiting on it fail with that reason, and a review it held is handed on. The organizer looks at such rooms every minute, so this happens even when nothing else moves in the room.
- A result that arrives late from a member whose task has meanwhile moved to another member is kept as a note on the task, not as its result, and that member is told the task moved.
- While the project's computer is off, the room waits. Members elsewhere could not reach the files anyway.

### 4.10 Restarts

Rooms and their member sessions survive a Kong restart. Stopping Kong leaves the members' own copies in place ([worktrees.md](worktrees.md)); one that is missing comes back from its branch before the member's next turn or Git step. The organizer rebuilds every room from its records; the count of rounds without the person (4.8) starts over. Wakes still waiting are delivered after the restart (`PendingSystemEvents`). A member whose turn the restart interrupted is reminded of its task once, like any member that stopped. Otherwise a room stays still until somebody speaks or something changes. Each member's last-read position is stored, so a restart does not deliver old news again.

### 4.11 Rooms and other features

- A session running a Goal that opens a room sleeps while the room has work: Goal's pending-work check reads rooms.
- **Keep going until done**: the person may open a room with a Goal on its lead, by writing `/goal` and `/hive` together or turning on **Until done** in the message box. The room's goal is the Goal's objective, budget flags such as `--max-turns` apply to the Goal, and it is set before the lead is woken.
  - `goal_complete` is refused for a lead while its room has tasks and is not finished. A lead that split nothing does the job alone and may complete it.
  - When another member finishes the room and the lead's Goal is active, Kong wakes the lead to check the result against it. The lead adds tasks, which takes the room up again, or calls `goal_complete`.
  - Ending or deleting the room pauses the Goal. A Goal the person paused stays paused when the room wakes its lead.
  - The room view shows the Goal above its composer with Pause, Resume, and Clear, and `/goal` typed there goes to the lead's chat.
- **Workflows** ([workflows.md](workflows.md) 3.3): a node of a run can be done by a room. The Workflow engine opens it around the node's chat, which is its lead and home (`internal/agentsvc/sched/room/node.go`), brings its work into the run's folder when it has finished and every member rests, and ends it. When the node comes round again it opens a new room, with the members of the last one in their places where agent and model still fit. The room itself is like any other: the person opens it, talks in it, and stops it.
- **Tasks**: the room's list is for its members; the person's task ([tasks.md](tasks.md)) has the room as a link, with how it stands. The details panel shows the task under Works on.
- A scheduled task or a Bot routine opens a room through the tools; rooms have no scheduling of their own.
- Finished rooms follow the normal retention of their member sessions. Nothing is deleted on its own.

## 5. Asking another agent

- **One path**: `session_start` already takes `wake_when_done`; `session_send` gets it too. Either one with `wake_when_done` is an ask: the asker ends its turn and is woken with the answer, which is the last message of the turn the ask started.
- **Asked together, woken once**: asks sent in one turn wake the asker once, when all have answered or any has failed.
- **No waiting inside a turn**: there is no `wait` tool. An agent never blocks on another, so two agents cannot hold each other up.
- **A tree of asks**: an ask belongs to the turn that sent it, and the asks its answerer sends belong to it in turn.
- **Limits**: one message from the person can lead to at most 20 asks in all. An ask lends its answerer half of what is left, and what the answerer does not use comes back when it answers, is withdrawn, or fails. When the limit is reached, the agent stops and tells the person.
- **Every ask gets a result**: an answer, a failure with its reason, a withdrawal, or "out of reach" (4.9). None is lost silently. An answer longer than 4,000 characters is cut with a note on how to read the rest (`session_read`).
- **Messages lead with the point**: every ask, answer, and room message puts its conclusion in the first line, and Kong shows that line as its summary.
- **Have another agent check**: the menu of an agent's last reply offers **Have another agent check**. The person picks an agent, or lets Kong pick: an agent of a different engine installed on this computer, with its default model, passing over one that is signed out; when there is no other, the same agent in a new session. The checker works in the session's permission mode and is told to change nothing. The session asks that agent to check its reply, and when the answer comes back it tells the person what the other agent found and what it makes of it.
- **An answer is final**: an answerer that is still waiting for answers of its own does not answer yet; the turn that brings them back answers instead. Once it has answered, it asks nothing more for that request until the person speaks to it.
- **Who can ask**: root sessions and room members. Side chats keep their read-only session tools. A Bot's sessions report back to the Bot as before ([bots.md](bots.md)).
- **A new request**: the person's message in a session's chat, or in a room the session is a member of, starts a new request with its own 20 asks.

## 6. Tools and commands

Declared once in `ctrlmcp.Gateway`; the CLI exposes the same set as `kong room <action>`.

| Tool | Does | Who has it |
| --- | --- | --- |
| `room_open` | Open a room: `title`, `goal`, `with` (each an `agent` with an optional `model`, `reasoning_effort`, `service_tier`, `name`, and `computer`; without `agent`, the opener's own), `mode` (`split` or `each`), `starters`, `files` (`own` or `shared`; own copies when the project can have them); a Bot chat also names the `project_id` | Root sessions, Bot chats |
| `room_invite` | Add members, given the same way as `with` | The opener |
| `room_say` | Say something to the room or to one member (`to`), with optional files. A Bot chat names the `room`; its word goes to the lead, to one member with `to`, or to every member with `to: everyone`, and with `task` on a question the person was asked it answers it | Members; Bot chats, for rooms they opened |
| `room_task` | `add` tasks, `take` one, report a `step`, finish it with `done`, give it back with `drop` and why, `ask` the person with optional `options`; the reviewer finishes the review with `done` and no task | Members |
| `room_read` | Read the room's recent messages, one task in full, or a cut message in full. A Bot chat names the `room`, and with nothing else gets where the room stands | Members; Bot chats, for rooms they opened |

`session_targets` lists, for each computer, its installed agents with their models and whether it can mount the project, so an agent that opens a room chooses from what is there. Each computer answers for itself, within five seconds; one that does not lists no agents. A long list of models is cut at 30 with a count of the rest.

Every reply of `room_task` returns the member's task, what is free, and what is new since it last looked. `room_read` is a `read` risk; the others are `write`. A Bot's `room_open` starts sessions, which take the Bot's mode ([bots.md](bots.md) 9.2); the steps of a room are its own work.

## 7. Interface

Kong's look throughout (T3 Code surfaces, [DESIGN.md](../../DESIGN.md)). English and Chinese strings stay in step.

### 7.1 Opening a room

A hive starts where any message starts: in the message box. There is no form. The hive button in the box, or `/hive`, puts the row of people at the top of the box, and the next message is the hive's job. The button carries the word **Hive** on the new chat screen and whenever it is on, and is the picture alone in a chat that goes on; nothing else on the screen offers a hive. The same button, or Escape, takes it back to one agent, with the text untouched; going to the hive again finds the people and the choices as they were. In a chat, that chat's agent is the first of the row and keeps everything said so far; its history stays. A chat that is in a hive which has not ended offers no other one: the line over it leads to the hive, and so does `/hive`.

- **The row of people**: each member's character and name, and what it runs on. The first one is marked **Leads**, or **This chat · leads** in a chat that goes on. A click opens a card over the box: who that is and what leading means, its agent, model, effort and speed, its computer, and **Let <name> lead** (a new chat only). The card of the chat's own agent only says who that is. Everybody but that agent has a cross beside the name, always in sight, that takes them out at once; the card has the same as **Remove <name>**. With one person left the box is an ordinary chat's again, text untouched, and going back to the hive finds the last people. The plus adds somebody with one click: from a list, or at once when only one agent on one computer could join. On the phone the row is one line that scrolls to whoever comes in, with the plus always in reach. Escape closes a card first, and the row next. The names are none that another hive going on uses. A hive starts with two to eight members.
- **How they work** stands among the box's buttons: **Split the work** or **Each on their own**, with how they share files in the same card (own copies or one folder, Kong's choice first, and a sentence saying why), and **Until done** (4.11). On the phone all of it is in one card.
- **Who is there at first**, all on the project's computer, passing over agents that are signed out, and following what that computer says it has until the person changes somebody: in a chat, its agent and one more, on a different engine when one is installed; in a new chat, the agent the box is set to and one more likewise.
- **A computer that cannot hold a member** stays in the card with the reason, as in Run on Another Device ([devices.md](devices.md) 3.8). Where Kong can fix it, it can be picked: a line under the row then says what is missing beside **Set Up**, and nothing starts until that is done. The others are dimmed. After **Set Up** the line says that the system on that computer now asks the person there; that computer tells the others as soon as file access is on, and the line clears by itself.
- **The row never keeps an agent the computer lacks.** One filled in before the computer said what it has goes over to an agent that is there. The simulated agent of the developer sandbox is never listed.
- **Sending** turns the pane into the hive at once: the message box glides to its place at the foot of the hive, the characters fly into the hive's picture, and the message, who joined, and the first member's typing come up line by line. All of that is there before the computer has answered (4.1); until then nothing more can be sent. A hive that cannot start gives the message back in the box, with the row as it was and the reason under it.
- A hive takes no attachments with its first message: the ways to attach and dictate keep their places, dimmed, with the reason, so no button moves when the hive goes on or off. A phone has no room for that: there the hive button stands beside Send, where it stays under the finger, and dictating goes on working. The box says so while it holds an attachment, and Send waits.
- What opens or closes moves what is around it along with it (`kit.Reveal`), and nothing moves when the system or Kong asks for less motion.

### 7.2 The room view

A group shows in the pane of its chat. Opening the chat any way (its sidebar row, search, a link) shows the group, and the pane's title is the chat's. **Open full chat** (the bar's menu, the phone header's menu, a member's menu, and **Earlier in this chat** at the top of the conversation) shows the lead's own transcript, whose room line offers **Back to the group**. Ending the group hands the chat back to that transcript.

The view is a group chat: people talking, one conversation from top to bottom, and nothing stacked over the composer.

- **The conversation** shows everything said, in order; no part of it folds away when a job is done. Above its start, **Earlier in this chat** leads to what was said in the chat before it became a group.
  - The person's messages are bubbles on the right, with the person's picture (`bots.md` 3); members' are bubbles on the left, each with the member's **character** and its name in the character's color. Several in a row from one member keep one picture and one name. The computer stands by the name when the hive spans several. The time stands in the middle where the talk paused. What Kong itself says there (why a hive paused, why a member stopped, why nobody could take a task) is in the person's language, though the records keep it in English for the members. A member that is out of quota says only that; its own chat has what its agent said about it. One that stops again for the same reason, as whenever the person speaks while it is stuck, says it once.
  - **Characters**: every member has its own pixel character and color, worked out from the hive and the member's place in it (`kit.HiveLook`), so it is the same on every device and after a restart, and ten members in a row differ in color. Which agent a member runs is in the member list, not in the conversation.
  - `@name` in a message shows bold. A character or a name opens **Talk to** (puts `@name` in the message), **See work**, **Open full chat** and **Remove**. A message shows its time and **Reply** beside it under the pointer; on a touch screen a long press offers **Copy** and **Reply**.
  - **The words can be selected and copied** as in any chat, within a message or across several, and in the details and a member's page too. What only stands beside the messages (names, times, gray lines) is not copied with them. The selected text gets the same bar as in a chat; its **Cite** puts the text as a quote into the hive's message box, with the `@` taken off the names in it, so a quote calls nobody. While text is selected, what comes in does not move the conversation. An ended hive has no message box and so no **Cite**. On a touch screen a long press copies the whole message.
  - The lines a person broke stay as they were typed. In a member's message, where lines may be wrapped by hand, only lines ending in Chinese, Japanese or Korean do. A task's title stands in quotes wherever a sentence names it.
  - A long message shows its start, cut at a line or sentence end, with **Show all**; the last word of a job shows more of its start than others.
  - Joins and changes to the task list are one small gray line in the middle, however many happened between two messages ("Jade added 2 tasks · Lyra started Sum by category"). A member finishing a task is a message of that member: the task, what came of it, whether its checks passed, and how many files changed.
  - **A question to the person** is a message with its answers as buttons in it. A tap answers. The buttons go away once it is answered, by whichever device.
  - **The last word** of a finished job is a message like the others, with the hive's checks, the number of changed files, **View changes**, and **Merge into <branch>** (own copies) at its foot. The person merges; once merged and nothing new came, the button goes away and a gray line says so.
  - **Whoever works is typing**: at the end of the conversation each member at work has a bubble with three moving dots, what it does right now, and for how long. A tap opens its chat. An idle member shows nothing, and neither does one whose question stands in the chat, one that said its piece within the last minute and is on nothing more, or anybody in a paused hive. In the same place stand what waits on the person to act: a member that cannot go on or waits for an approval, with **Open session**; a paused hive, with who paused it and **Go on**; and a task nobody could take.
  - Only the messages in view are drawn, so a hive that said thousands of things opens and scrolls as fast as a short one. The conversation opens at its end and stays there as more comes, until the person scrolls away; coming back from another hive finds it at its end, or where the person had scrolled to.
  - A conversation scrolled away from its end floats a button back to it, which counts what members said, asked or concluded since. Opening a long message lets go of the end, so what opened reads from its start.
- **The composer** is the message box of a chat: the text, formatted while it is typed, and under it a plus and Send.
  - **An `@` is the one way to say whom a message is for.** With none it goes to the lead. The empty box says so when somebody else hears a plain message: **Reply to Orin, or type @ to name someone** when that member asked last, and while the lead is stuck who hears it instead and why: **To Lyra · Jade is out of quota**. Naming the lead tries it again.
  - Typing an `@` opens the **@ card** right above the box: the members, each with what it does; **Everyone** (all N wake up, each one spends a turn); **Show <name>'s question** while one is being answered; and **Add members**. It opens after any character, anywhere in the message, and for the full-width `＠` of a Chinese input method; right after a Latin word, where it may be an email address, only the start of a name keeps it open. A pick puts `@name` in the message, and one message may name several. Typing after the `@` filters the card. Up and Down move, Enter, Tab or a click pick, and Escape closes it until more is typed.
  - **What the person says is in the conversation at once**, and whoever it goes to starts typing there, "Reading your message", until it has said something or taken up the work. A message that did not get there goes back in the box.
  - **Add members**, as the plus, puts the row of people of 7.1 over the box with one more person in it, and **Bring in** and **Cancel**. Taking out the last one closes the row. The hive goes on meanwhile.
  - **Taking a member out** is as easy as adding one: the cross at the end of its line in any list of members, always in sight, **Remove** in the menu of its character, or on its page. A member that does nothing goes at once. One that holds a task or is at work is asked about first, naming the task: it stops, and the task goes back on the list. Taking out the last helper asks when finished work is not merged yet, with how many files: **Merge into <branch> and remove**, **Not now**, which leaves the work on the hive's branch, or **Cancel**; work that does not go in keeps the member and says why. After it the pane shows the chat as it was before the hive. The lead of a hive that lives in a chat is that chat, and has no such way. A finished hive lets members go too, as it can be taken up again; an ended one does not.
  - The Goal of a hive that keeps going until done (4.11) stands above the message box, folded to one line when it would wrap, as it is also the chat's first message. It has no **Pause** of its own: the bar's holds the goal with the hive, which then shows as paused, and **Go on** takes up both. Once the hive is done its last word says how the goal came out, and the goal leaves the box. A goal that is itself paused or stopped offers **Continue**.
- **The bar** above the conversation: the hive's picture (its members' characters in one tile) with one line on how it goes, naming whoever types in the conversation (the sidebar counts them when there are more than two), which opens the details; the **progress ring**; **Pause** or **Go on**; and a menu with **Open full chat**, **End hive** and **Delete hive**. On the phone the header stands in for it (7.6).
  - **The ring** fills as tasks finish, with "4/5" beside it. It opens the tasks (steps and who holds what; the person can add a task or give one to a member; a task that needs others done first says which instead, as nobody can start it; a task opens to all it says: details, result, checks, changed files, merge, and **View in hive**) and the members (agent, model, computer, and what each does), with **Add members**. A hive without tasks shows its members there.
- **Waiting on the person** covers questions, approvals, "stopped at", and a member whose word to the person, or to everybody, is the hive's last while nobody works ("Jade waits for your answer"). It is the line in the bar and in the sidebar, in the accent color. Pausing and going on, a member's trouble, and merging say nothing, so such a question stands through them; anything else said or done in the hive answers it. A hive the person paused waits on nobody but them, and the sidebar does not flag it for that.
- **A member's page** in the details panel, from a click on its line in any list of members or **See work** in the menu of its character: who it is, what it does now, **Message**, **Open full chat** and **Remove**, its tasks, and what it said in the hive lately. The lead's page says that it is the chat itself, remembers what was said in it and so cannot be removed, and has **End hive** in place of **Remove**.
- **The details panel** on the right, over the conversation in a window narrower than 860 points and across the whole screen on the phone: **Waits for you**, what waits on the person and tasks in conflict, each a line that goes to where it comes from; the goal; the tasks; members (each opens its page, and has its cross, except the lead); files and images shared in the room; checks; the room's diff and **Merge into <branch>** (own copies); and a thin timeline of the room, whose lines go to their moment in the conversation.
- **Going to a moment** (a timeline line, a task's or a wake's **View in hive**, **Show <name>'s question**, a line under **Waits for you**) scrolls there and tints the message itself in its member's color for a moment.
- A busy member with no activity for over 90 seconds shows "no activity for N minutes" wherever it appears.

### 7.3 Member sessions

A member's session is an ordinary session. In the sidebar a group is its chat's one row, from the moment its first message is sent: the hive's picture, the chat's title, and one line on how the group goes (what waits on the person, in the accent color; else who is working and how far the tasks got; or Done and the conclusion's first line). The right end of the row is that of any chat's: how long the member longest at work has been at it, with the moving sign of work, or else how long ago something happened; the pin; what waits on the person as a count; and the lead's agent with its computer. The menu pins it as any chat. The other members' sessions show nowhere else in the sidebar. A member's session shows a line with its character, naming its room and its task, and can be opened, steered, and stopped like any session. Stopping it pauses the room (4.8). A room speaks for its members, which belong to its chat ([session-list.md](session-list.md)): the sidebar's Attention counts the room once, when something waits on the person or a member waits for an approval, and never for a member's unread reply or finished turn. When a room finishes or ends, the member line shows how it came out: Finished or Ended and the conclusion's first line. An ended room is no longer organized and its members are unbound; its chat's row is the chat's own again, the members' chats are under **Helpers** in that chat's card, and the overview and a Bot's card still show it whole, as Ended.

**Delete room** (the room's menu, or the room's row in the sidebar, after a confirmation) removes a room that is not a Bot's, going or not: its records go, its members are unbound, and the sessions Kong started for it move to Archive. The chat that opened it and the room branch stay.

### 7.4 Messages from other agents

In any session, an ask or a room wake from another agent shows as one clean row: the sender's logo (in a hive, its character), its name, and the message, without protocol text. The room tasks and unread count it carries fold into a thin note under it. The back-and-forth of one turn collapses into one exchange row.

- A room wake reads from its event's detail (4.3): a member's character and name, **You** with the person's picture, or **Kong** with the room sign and its reason in the person's language ("Every task is done: check the whole result and write the conclusion"). A leading `@name` for the member whose chat it is is dropped. The row is one line and opens to the whole message; wakes that wait while the member is busy show the same rows. Code and emphasis marks are dropped. An opened row offers **View in room**, which goes to what the wake came from: the message or answer, the task or review Kong names, or else the moment of the wake. When only room wakes wait, their list is titled "Waiting until <name> is free (N)". The room's title and Kong's instructions to the agent stay out of sight. A wake whose detail Kong cannot read shows as Kong's general line.
- Hooks the agent's engine runs, such as a Stop hook, are the engine's setup, not the agent's work: one that ran fine is not shown. One that failed adds "N hook(s) failed" to the turn's "Worked for" line, and shows inside its work when that opens.

### 7.5 The overview

The existing session overview shows rooms beside sessions: one card for each room, which stands for its members, whose own cards are left out, also once the room finished or ended. It shows the title, progress, each member's current activity, and Waiting on you, and opens the room. Every busy session there gets the same activity line as in the room view.

### 7.6 Phone, iPad, and the Bot

- **iPhone and iPad**: the same group chat, its details, and what waits on the person, with the same actions. A room opened from the phone runs on the project's computer.
- On the iPhone a room has one bar: the header shows its chat's title over its state and progress, tapping the title opens the details, which hold the tasks and members the ring opens on the Mac, and the header's menu starts with **Pause** or **Go on**, **Details** and **Open full chat**, and ends with **End hive** and **Delete hive**, away from what is used often. The cards of 7.1 open as sheets, and the row of people is one line that scrolls beside its plus. The composer and the @ card are the same as on the Mac. A Bot's room keeps the room's bar, which holds the way back to the chat.
- **The Bot**: a Bot can open rooms and ask agents for the user, with `room_open`, `room_say`, `room_read`, and `wake_when_done`. A room a Bot opens is Bot work ([bots.md](bots.md) 8.7):
  - Kong starts every member in the project the Bot names, as sessions of the Bot's in its permission mode, on the project's computer unless the Bot names another; the first one opens the room. Computers the user does not let Bots use freely are asked about or refused as for any Bot work ([bots.md](bots.md) 10.3). The Bot's chat is no member, so it stays free for the user.
  - The room shows only as a card in the Bot's chat, where the Bot opened it: its state, what waits on the person, what each member does, the progress, or once finished the conclusion (four lines of plain words, ending in an ellipsis when it says more; tapping it opens the room), and **Open room**. It is in no list of the sidebar or the overview. The room opens in place of the Bot's chat, so the sidebar stays on the Bots; the room's back button, or picking the Bot again, returns to the chat.
  - The Bot speaks in it for the person. Kong wakes the Bot's chat, one wake for news that comes within two seconds, when a member says something to the person, asks the person, cannot go on, or a task waits for them; when the room pauses; and when it ends. The Bot tells the user and passes their answer on with `room_say`. A room's wakes count against an hourly limit of 20, except its end. Approvals of its members come as cards in the Bot's chat, like those of all Bot work.
  - The Bot block lists the Bot's rooms at work, so it answers "how is it going?" without looking.

## 8. Data model and storage

### 8.1 Records

A room is its records, in order. Its state is worked out from them by fixed rules, so the same records always give the same room. The rules refuse any record they do not allow, such as taking a task that is not free or a member leaving while it holds one, and a refused record is never stored, so every stored room is well formed. The organizer on the project's computer is the only writer, so a record is numbered by its position and no logical clocks are needed.

| Record | Holds |
| --- | --- |
| `open` | title, goal, mode, file sharing, base branch and room branch, starters |
| `member` / `member_left` | id, name, session, agent, model, computer / who left and why |
| `say` | text, to whom, files (described, never their bytes), the task it answers, whether the person opened the room with it |
| `task_add` | id, title, details, steps, needs, for, changes |
| `task` | what happens (`take`, `give`, `step`, `done`, `drop`, `ask`, `answer`, `wait`, `note`, or `changed`, the files Kong saw a task change in a shared folder), the member, step or steps, result, question and options, answer, reason, note, files |
| `merged` / `conflict` | task, commit, files changed / task, conflicting files |
| `check` | task (none: the whole, in the final review), member, command, passed, the end of a failing check's output |
| `pause` / `trouble` | on or off, by whom, why / member, why, or that it can go on again |
| `review` / `finished` | reviewer and the task list it reviews / the conclusion line, or that the person ended the room |
| `brought` | the commit and files of the person bringing the room's work into their checkout; the one record a room takes after it ended |

### 8.2 Storage

- `kong.db` tables `rooms` (one row per room: project, title, state, times) and `room_records` (room, sequence, time, author, kind, body as JSON). A batch of records is one transaction.
- Files the person attaches are stored under `<StateDir>/rooms/<id>/files/` on the project's computer and travel to a member's computer with the wake that mentions them. Images go as image input to engines that take images.
- Each member's last-read position is stored with the room (`room_reads`) and only moves forward.
- Open asks, answers not yet brought back, and each session's remaining asks are kept in this computer's `configs` table (`agent.asks`), so a restart loses none of them. After a restart, an ask whose message was never read fails, and an answerer the restart stopped gets the same 15 seconds as any interrupted session to start again before its ask fails.

### 8.3 Wire

- `agentproto`: `Room`, `RoomRecord` (with one body per kind), `RoomTask`, `RoomMember`, `RoomDelta`, `RoomDiff`, and the lineage kind `room_member` in place of `swarm_child`.
- `kongd`: `agent.room.list`, `agent.room.open`, `agent.room.say`, `agent.room.task` (add, assign, answer), `agent.room.members` (invite, remove), `agent.room.pause`, `agent.room.resume`, `agent.room.end`, `agent.room.delete` (7.3; every client hears it as `agent_room_changed` with the state `deleted`), `agent.room.delta` (records after a position, at most 512 KiB per frame), `agent.room.diff` (4.5), and `agent.room.bring` (4.5, the person only, never through `kong_api`); `agent.session.check` (Have another agent check: the session, and optionally the agent and model to check with).

## 9. Code ownership

- **Records, rules, organizer**: `internal/agentsvc/sched/room`, a scheduler module at Swarm's place in the hook order (Goal 10, Room 20, Workflow 40), with the turn hooks and idle observer Swarm uses now.
- **Asks**: `internal/agentsvc/asks.go` (the ask tree, its limits, answers, and Have another agent check), called from `session_capabilities.go`; the tool text in `internal/agentsvc/ctrlmcp/session_policy.go`.
- **Copies and merging**: the Git steps in `internal/agentsvc/worktree/roomgit.go` (room branch, commit, merge without a checkout, fast-forward, diff, bringing in); leases and moving sessions into their copies in `internal/kongd/room_copies.go`.
- **Other computers**: which computers are in reach, from Kong's live connections, in `internal/kongd/room_computers.go`.
- **Tools**: `internal/agentsvc/ctrlmcp`; the CLI in `internal/servercli`.
- **RPC**: `internal/kongd`.
- **Interface**: `internal/ui/room` (the room view and its details, the row of people a hive starts with, the member line, the overview card, and the Bot's card), `internal/ui/overview`, `internal/ui/chat` (agent message rows, the message box that starts a hive in `composer_hive.go`, Have another agent check, and the Bot chat's room card), and `internal/ui/chat/sidebar`. The iPhone and iPad run the same interface.
- **Bots**: `internal/agentsvc/sched/room/bot.go` (rooms a Bot opens, what it is told) and `internal/agentsvc/bots_rooms.go` (waking its chat).

## 10. Implementation plan

Built in this order on `main`, each group with its checks. Group 11 landed before any release that contains rooms, so no release has both Swarm and rooms.

| Group | What | Checks |
| --- | --- | --- |
| 1. Records and task list | 8.1, 8.2, and the `agentproto` types of 8.3; the rules that work out a room's state | The same records always give the same room; a failed batch leaves none of its records |
| 2. Organizer | 4.1 to 4.4, 4.8, 4.10, 4.11, for members whose sessions exist | Every task ends `done`, `asking`, or `open`; the organizer makes no model call; one settled turn never wakes anybody twice; the 60-round pause holds |
| 3. Tools and commands | 6, and the `kongd` calls of 8.3; sessions Kong starts for the members it picks, with the lineage kind `room_member` | The tools and `kong room` give the same results; a member sees `details` only for tasks it holds or may take |
| 4. Asking | 5 | Every ask ends with a result; asks sent together wake once; the 20-ask limit holds across several hops |
| 5. Own copies and merging | 4.5 | A finished task's commit lands on the room branch or goes back with its conflicts; Kong never changes the person's branch; in a shared folder two tasks never change the same file at once |
| 6. Checks and finishing | 4.6, 4.7, and the steps a member's own plan gives its task (4.2), all from what Kong observes in member turns | The checks shown are the commands that ran; two failures bring in another member once; the review goes to the member with the fewest tasks; Each on their own keeps answers hidden until all are in |
| 7. Other computers | 4.9 | A member out of reach gets no offers; after 30 minutes its tasks are free; a late result never replaces the new holder's |
| 8. Desktop interface | 7.1 to 7.5 | Checked in the running app, in light and dark, in every state a room can be in |
| 9. Phone and iPad | 7.6 | Checked on a device: the room, its cards, and Waiting on you |
| 10. The Bot | 7.6 | A Bot's room shows only through its chat, and the Bot reports its end |
| 11. Swarm removed | 11 | No Swarm code, tool, call, command, string, or spec text remains; Goal tests pass unchanged |
| 12. Agent on a computer | 4.1, 4.9, `with` and `session_targets` in 6, the sheet and the @ card in 7.1 and 7.2. Deleted with it: kinds of work in rooms (`work` in `with`, in `RoomWith`, and in the `member` record), **Let Kong pick** in the @ card and the sheet, their strings, and the Researcher and Verifier slots with their preference for another vendor, which only rooms and Have another agent check used | A member never starts with an agent or model its computer does not list; a computer that cannot mount is refused with the reason; what the sheet shows, effort and speed included, is what starts; a room stored with a kind of work still opens |
| 13. The hive is a group chat | 7.2, with the characters in 7.3 and 7.4, and several names in one message (4.3). Deleted with it: rounds and their folds, the conclusion card, the two cards above the composer, the line under a sent message, the To chip, and their strings | Checked in rendered tests, light and dark, on the Mac's and the phone's sizes: working, asking, answering, paused, finished, merged, and after a jump |
| 14. A hive starts in the message box | 7.1, the composer in 7.2, and the id and names in 4.1. Deleted with it: the opening sheet and its rows, starters picked by the person, the placeholder and line that said who answers, the summary in the details, and their strings | Checked in rendered tests on the Mac's and the phone's sizes: starting from a new chat and from a chat, changing, adding and removing people, a hive that cannot start, a message that does not arrive, and bringing somebody in |

Tests never start live agents ([scheduling-and-sessions.md](scheduling-and-sessions.md) section 4). Rooms are tested with the fake driver and recorded replays, including random runs in which members drop out and computers go out of reach.

## 11. Swarm, deleted

Rooms replaced Swarm. Deleted with it:

- `internal/agentsvc/sched/swarm` and its tests; `internal/agentsvc/ctrlmcp/swarm_auth.go`; the `swarm_manage`, `swarm_post`, `swarm_board`, and `swarm_wait` tools.
- `agent.swarm.start`, `agent.swarm.stop`, `agent.swarm.post`, `agent.swarm.mode`, `agent.swarm.member.kill`, `agent.swarm.member.model`, and `agent.swarm.board.delta`; the Swarm types in `agentproto`; `LineageKindSwarmChild`; Swarm's names in the hook chain (`SwarmPendingInspector`, `TurnOutcome.SwarmHasPending`, `SettledDeferredToSwarm`, `OrderSwarm`), now `PendingWorkInspector`, `TurnOutcome.PeerWorkPending`, `SettledDeferredToPeers`, and `OrderRoom`.
- `/swarm` and its composer entries; its board and panels; Swarm's strings in `locales/en.json` and `locales/zh-Hans.json`.
- Swarm's mentions in [scheduling-and-sessions.md](scheduling-and-sessions.md), [worktrees.md](worktrees.md), [remote-attached-workspaces.md](remote-attached-workspaces.md), [remote-desktop-and-permissions.md](remote-desktop-and-permissions.md), and [bots.md](bots.md), which now describe rooms.
- Existing Swarm boards are not converted. Their sessions remain ordinary sessions, and their board files stay on disk, no longer shared with other devices, for the planned storage cleanup.
- Antigravity's own built-in swarm (`internal/agentsvc/antigravity/trajectory_swarm_inspect.go`) is a feature of that engine and stays.

## 12. Invariants

- **Organizing costs nothing**: the organizer never calls a model.
- **One home, one writer**: a room lives on its project's computer, and its organizer is the only writer of its records.
- **Every task ends somewhere**: done, waiting on the person, or free and offered to everybody.
- **Every ask gets a result**, and no agent waits inside its turn for another.
- **A word wakes whom it is for**: the person's plain message wakes the lead alone, a word to one member wakes that member, and only a word to Everyone wakes every member.
- **One chat, one group**: a chat holds at most one group that has not ended, and shows it in its own pane and sidebar row.
- **The person decides**: their words wake members, stopping one member pauses all, 60 rounds without them pause the room, no agent approves anything for them, and a room never loosens a member's permission mode.
- **The person's branch is theirs**: Kong merges members' work into the room branch, never into the person's branch.
- **No overlapping edits**: with own copies, members never share a working folder; in a shared folder, two tasks that change the same file are never in progress at once.
- **A member runs what its computer has**: its agent and model come from the computer it runs on, never from another computer's settings.
- **Evidence over word**: what a task changed and which checks passed come from what Kong observed, not from the member's report alone.

## 13. Not included

- Hive's honeycomb map and its replay slider.
- Friends' devices and anybody else's agents.
- Copies of a room on several computers, and copying the project to a member's computer.
- Placing members by how busy a computer is.
- Changes to Goal beyond reading rooms instead of Swarm.
- Merging a room's result into the person's branch without them.
