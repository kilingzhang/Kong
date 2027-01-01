# Chat Home (a chat lives on the computer that runs its agent)

- **Status**: Approved by the owner on 2026-12-22 and built on 2026-12-23, all seven groups. Not released yet. Section 17 says what was tried and what was not.
- **Domain**: which computer holds a chat whose agent and project are on two different computers, how that computer gets the project, and how everything else in Kong reaches the chat
- **Product link**: [PRODUCT.md](../../PRODUCT.md) section 1, work delegated to the best-suited machines on hand
- **Related Specs**: [remote-attached-workspaces.md](remote-attached-workspaces.md), [scheduling-and-sessions.md](scheduling-and-sessions.md), [hive.md](hive.md), [bots.md](bots.md), [worktrees.md](worktrees.md), [devices.md](devices.md), [mesh-network.md](mesh-network.md), [rollback.md](rollback.md)

## 1. The rule

**A chat lives on the computer that runs its agent.** The project's computer lends its folder and runs the commands. When both are the same computer, nothing changes.

| On the agent's computer | On the project's computer |
| --- | --- |
| The chat: messages, sent pictures, drafts, queue, approvals, settings | The files, Git, and worktrees |
| The agent's process and its own saved session | Commands, builds, search, and dev servers |
| Goal, which belongs to the chat | Project settings: scripts, saved approval rules, worktree rules, outside folders |
| | The project's hives |

Bots and scheduled tasks stay on the computer where the user set them up. The chats they start follow the rule.

Two terms are used below. The **chat's computer** runs the agent and holds the chat. The **project's computer** holds the files. They replace "agent runner" and "workspace host".

## 2. Why

Until this change a chat whose agent runs elsewhere was stored on the project's computer, and the agent's computer ran a hidden second session that was never saved. That came from the first design of attached workspaces, which was written for borrowing an agent on a computer that must keep nothing. The user's computers are all their own and all have full access ([devices.md](devices.md)), so the reason was gone and the cost remained:

| Problem before | Cause |
| --- | --- |
| The agent forgets. After Settle, a restart, or a break it continues from a summary of at most 16,000 bytes. | Its own session is never saved: `NoSessionPersistence` for Claude, `Ephemeral` for Codex, files deleted on close for Antigravity |
| While the project's computer is off, a device shows only what it saved from an earlier visit to the chat, though the agent's computer is on | The chat is stored there |
| An agent's session tools answer "session not found" for a chat on another computer | They look only in the local store. Only Bots look further. |
| Compacting, code review, hooks, and stopping one background task are missing in these chats | They need the agent's process, and only turns travel between the computers |
| Project rules, skills, hooks, and tools do not load for Claude | Claude is started with user settings only, so that nothing of the project starts on the wrong computer |
| Each feature needs its own remote case | Two sessions stand for one chat: `isRemoteTargetServerID`, `IsRunnerCopy`, `RunsForWorkspaceHost`, and others |

With one session on the agent's computer, the agent, its memory, and the chat are always together. Every feature that works in a local chat works here for the same reason.

## 3. Records

### 3.1 The chat

`agentproto.Session` has `project_host`, the device ID of the project's computer. Empty means this computer. Who else follows the chat (section 8) is in what it already says about itself: its Bot (`bot_id` with `bot_host`), its scheduled task, its hive, and the chat that started it.

A chat does not select a computer: its agent runs where the chat is, and its provider threads name no computer. A scheduled task, a hive invitation, and a request to start a chat still name the computer on which to create it (`server_id`).

### 3.2 The project on the chat's computer

The chat's computer keeps a **project reference**: the project's ID, name, folder path, and operating system as the project's computer reports them, and that computer's device ID. It is a row in `projects` marked as a reference. No project list, search, or picker shows it as a project of this computer. It exists so that `FindSession` keeps its rule that a chat has a project, and so that the chat can name its project while that computer is off.

The project's settings are never edited or stored for good in the reference. They are read from the project's computer when a folder is taken (section 4) and sent again when they change.

### 3.3 The lent folder on the project's computer

The project's computer keeps one row per chat elsewhere that uses one of its projects, in `lent_workspaces`: the chat's computer, session, project, worktree lease, and state (`in_use`, `settled`, `archived`), and when it was last heard of. It is written when the folder is first taken and removed when the chat is deleted or leaves the project. It is what every rule on that computer that asks "who uses this?" reads in addition to the local chats (4.4).

### 3.4 Naming a chat

`agentproto.SessionRef{device, session_id}` names a chat on any computer. An empty `device` means the computer that holds the record, and a sender fills in its own ID before it sends one. Every stored link between chats that can cross computers uses it: asks, wakes, started-by and forked-from links, hive members, scheduled task bindings, and Bot work.

Session IDs stay as they are and are unique across computers, so an agent or a link may still give the bare ID.

## 4. Lending the project

### 4.1 Who asks

The chat's computer asks the project's computer for the folder, with `workspace.attach`:

- **Request**: session, project, access mode, and the checkout to use (the project folder, an existing worktree, or a new worktree with its options). When an agent has to start, its name.
- **Answer**: the lease (`WorkspaceAttachment`), the real path of the checkout, system and shell, saved approval rules, project scripts, and for an agent that starts the project configuration of section 6.

It is declared in `methods_table.go`. It is safe to repeat: asking again for the same chat and directories returns the same lease with a fresh life. The rest of the mount stays as it is: `wsfs.*`, `workspace.exec`, `workspace.search`, `workspace.git`, the change stream, the cache, and the three mount shells.

### 4.2 Life of the mount

- The mount path stays fixed per chat. It is derived from the project's computer and the session. This is also what lets each agent find its own saved session again, since several of them file sessions by folder.
- The chat's computer takes the folder before a turn and keeps it while a turn, a queued message, or background work needs it.
- **A message does not wait for what is there** (`internal/agentsvc/borrowed_folder.go`): while the folder is mounted for the same checkout and access mode, and its computer was heard within the last 20 seconds, a message goes to the agent at once. The project's computer is asked beside it, at most every 5 seconds, so that it knows the chat is at work and the chat hears of a changed branch. If that answer is a refusal, the next message asks first and shows the reason. A message whose agent has to start waits for one answer, which brings the folder and the settings together; settings older than 30 seconds are asked for again.
- One question is under way per chat. Whoever needs the folder meanwhile waits for the same answer, and the question goes on when nobody waits any more. A folder that was given back in the meantime is given back again.
- The message is translated while its folder is on the way. When it has to wait longer, the translation is finished and remembered.
- **A message reads nothing of the folder** unless it names a skill. What an agent knows of the project, its skills, commands, agents, and settings, is read when it starts, and those files are fetched together beside the mounting. Until 2026-12-24 every message looked through all of them, one trip after another: on a bad road that was most of the 2 to 32 seconds it took to hand a message over.
- **A slow road when a message is sent**: when the project's computer does not lend the folder within 1.5 seconds, the message waits in the chat's queue, also over a restart, and Kong asks again until the folder is there. A new chat opens meanwhile. The chat says which computer it waits for, and the user can take the message back or press Stop. **Send now** puts that message first and asks again at once. The same happens when the folder stops answering while the agent starts; after five such starts the agent's error is shown. A computer that is known to be off still refuses a new message (10). A hive member's turn does not wait here, since its hive decides about it.
- **Settle** takes the mount away and closes the agent's process. The chat, the agent's saved session, and the lent row stay. The next message takes the folder again at the same path.
- The chat's computer renews every 90 seconds, says in the renewal whether a turn is running, and the project's computer stays awake while one is. A renewal goes before file data on the link, so a large read on a slow road does not hold it back.
- After a restart of either computer, the chat's computer asks again. The project's computer notices and rebuilds nothing.
- **The project's computer drops out during a turn**: Kong never stops the turn for it, however long it takes. File and command calls fail meanwhile, the agent is told which computer does not answer and to try again, and the chat says that this computer is offline. Kong keeps asking, and the turn goes on with the same mount once the computer is back. Only the user stops a turn, or the project's computer when it no longer shares the folder.

### 4.3 One way to reach a project's files

The agent service reaches a project's files through one interface, `Workspace`, with two implementations: a local folder, and a lent one that asks the project's computer. It covers the checkout, branch and change status, worktree creation, setup, sync, restore and removal, project scripts, skills and rules, file reads for previews, and the file snapshots of [rollback.md](rollback.md) 4.5.

Worktree work runs on the project's computer, as it must, and reports its progress to the chat, so the setup card, **Cancel**, and **Work locally** behave the same ([worktrees.md](worktrees.md) 2).

No code outside `Workspace` asks whether a project is on another computer.

### 4.4 Worktrees and services in use by a chat elsewhere

The project's computer decides from its own chats which worktrees and services are in use. A chat on another computer is not among them, so without a rule its worktree would look abandoned.

- `sessionsInCheckout`, the retention rules, the archive and delete rules, startup reclaim, and the one busy rule all count lent rows as occupants.
- Before an automatic cleanup removes a worktree with a lent row, the project's computer asks the chat's computer whether the chat still needs it. **No answer means keep.** A worktree held by a removed computer stays until that computer is back or the user removes the worktree in Settings.
- Services are recorded with a `SessionRef`. Startup stops a service whose chat is gone only after the chat's computer said so. Archiving or deleting a chat stops its services there, as today.
- The number of running services reaches the chat's computer with the answer to `workspace.attach` and with a note whenever it changes, so the chat shows it and idle reclaim respects it.

### 4.5 Paths

One boundary on the chat's computer translates paths, with `internal/mountpath` as today:

- What is stored or shown names the project's real file.
- What the agent gets names its mount.

It is `internal/agentsvc/mount_paths.go`. Live events, questions and approvals, history loaded from the agent's own session, and calls of Kong's tools cross it on the way out; messages, instructions, answers, and tool results cross it on the way in. A reply that is still being written is held back where a path may have begun and not ended. A message is shown as it was written. A picture sent with a message is an ordinary local file for the agent, and a picture the agent made is an ordinary local file for the chat, so neither is copied to another computer any more. A client reads a file inside the project from the project's computer and any other file from the chat's computer.

## 5. What the agent remembers

- The agent saves its session as in any local chat.
- After Settle, a break, or a restart, the agent resumes that session. The summary is used only where it is used in a local chat: another engine, or a saved session that cannot be resumed.
- Rollback, fork, compaction, native review, hooks, and stopping one background task use the engine's own support, because the process and the chat are on one computer.
- A saved agent session whose folder is a Kong mount belongs to its chat. Importing external sessions skips it and never makes a project out of a mount path.
- Forks and side chats are created on the chat's computer, because they copy the agent's own session.
- Work outside a turn (compaction, review, a fork, the list of hooks) borrows the folder first and gives it back afterwards when the chat is settled. The agent has Kong's tools in it as in a turn, so a reviewer sees the changes on the project's computer.

## 6. Project rules, hooks, and tools

One rule for every engine: **the agent reads the project's text by itself, and the project's programs run on the project's computer.**

| Project content | Behavior |
| --- | --- |
| `CLAUDE.md`, `AGENTS.md`, rules, skills, commands, subagents | The agent finds them in the mounted folder, as in a local chat |
| Files that make an agent start programs | Not shown in the mounted folder (6.1) |
| Project hooks | Run on the project's computer, in the project's real folder (6.2) |
| Project tool servers (MCP) | Run on the project's computer and reach the agent through Kong (6.3) |
| Project permissions and other settings that start nothing | Read by the project's computer and handed to the agent (6.4) |
| The user's own hooks, tool servers, skills, and settings | Those of the chat's computer, where the agent is |

`internal/projectsetup` holds what is known about each engine's project files. It runs on the project's computer, which is the only one that sees all of them.

### 6.1 Files that are held back

An agent that finds `.mcp.json` or `.claude/settings.json` in its folder starts what the file names, on the computer it runs on. Not every engine can be told to ignore such files, and an option differs between engines and versions. The folder itself is Kong's, so the lease leaves these files out for the other computer: the settings files of Claude Code, Codex, Cursor, Grok, Kimi, Antigravity, OpenCode, and Pi that name hooks, tool servers, or plug-ins, and the folders with their plug-ins. The list is the same for every engine, since several read each other's files.

- For the agent the file does not exist. Creating or replacing one is refused, since the project still has it.
- `workspace_exec`, `workspace_search`, and `workspace_git` run on the project's computer and see every file. The agent is told so, with the names, so it can still change one of these files when asked.
- A Claude Code skill, command, or subagent whose head names hooks or tool servers of its own is held back too. The agent is told its path, so it can read and follow the text.
- Shell commands written inside a skill (`` !`command` ``) are not run while the skill loads (`disableSkillShellExecution`). The agent runs them with `workspace_exec`.
- The app shows the files of the project's computer, so the user sees all of them.

### 6.2 Hooks

When an agent process starts, the chat's computer gets the setup from the project's computer, with the folder (4.2) or on its own (`workspace.setup`). It gets each hook with its event, matcher, and time limit, and with an ID made from what the hook says. The command comes along only as text for the user to read. The agent gets the same hook with a Kong command (`kong __internal project-hook`) in place of the project's.

When the hook fires, that command sends the input to the project's computer (`workspace.hook`). That computer looks the ID up in the project's files again, so only a hook that the project has now can run, and runs it in the real folder with the project's `env`. Input and output cross the path boundary of 4.5, and the exit code, output, and error text go back unchanged. Hooks run under a read-only loan as well: the project chose them, not the agent.

- A hook for `Bash` also covers `workspace_exec` and `workspace_git`, and one for `Grep` or `Glob` covers `workspace_search`. The hook is told the name and input it knows, as in a local chat.
- Lines that a hook writes to `CLAUDE_ENV_FILE` are kept with the chat, on its own computer, and go in front of its later `workspace_exec` commands.
- A hook that cannot be reached refuses what it guards (`PreToolUse`, `PermissionRequest`, `UserPromptSubmit`) and is reported as failed otherwise. A hook the project no longer has does the same, and the agent is opened again with the present ones at its next turn.
- A hook that calls an address calls it from the project's computer. A hook that asks the model (`prompt`, `agent`, `mcp_tool`) is passed on as it is.
- Claude Code gets the hooks with `--settings`. Codex gets them in the thread's configuration. Codex asks the user to approve each project hook, and does so here, showing the project's own command: the approval is kept with the project on the chat's computer and given to Codex with each thread. A changed hook has another ID, so it needs a new approval.

### 6.3 Tool servers

Each tool server of the project is offered to the agent under its own name, so permission rules that name it keep working. The agent starts a Kong command (`kong __internal project-server`), which connects through both Kongs to the server on the project's computer. Each agent process has its own server process, as in a local chat, and it ends with the connection. Messages cross the path boundary of 4.5 in both directions.

- A server on the internet (`https`) is given to the agent as it is, with the headers filled in on the project's computer, and signing in works as usual. Servers on the project's computer or its local network are reached from there.
- The same servers start as in a local chat there. Claude Code's `disabledMcpjsonServers` counts, and so do servers the user added for this project only.
- Pi gets the project's servers, and Kong's own tools, from a small extension that Kong starts it with. Its own `bash`, `powershell`, `grep`, and `find` are off. This needs a Pi that can register tool servers; an older one says so instead of starting.
- Pi uses what a project brings only in a folder the user trusts. The trust the user gave on the project's computer counts. A server whose environment or headers name a command to run (`!command`) is left out, since Pi would run it on the chat's computer.
- Cursor, Grok, and Kimi start a project's servers only after the user trusted the folder in the agent's own app. Kong cannot know that, so it does not start them.

### 6.4 Permissions and settings

Claude Code gets the project's permission rules with `--settings`, with paths that start at the project made to start at the mount. OpenCode gets the project's settings in `OPENCODE_CONFIG_CONTENT`, where the user's own entries win. A permission mode in the project's settings is not passed on, since Kong sets the mode.

An agent applies rules for commands to its own shell only, so Kong applies them to `workspace_exec` and `workspace_git`: what the project denies is refused, and what it allows is not asked again.

A command on the project's computer is asked about where the agent would ask about one of its own. In Claude Code and Codex, a command that only looks (`agentsvc.SafeCommand`) runs without a question, also in a read-only chat, and any other is shown as a command and asked about each time.

Other settings are passed on only when they are known to start nothing (`internal/projectsetup` lists them). Instruction files in folders above the project, up to the root of its repository, are read by the project's computer and added to the instructions.

`workspace_exec`, `workspace_search`, and `workspace_git` stay as they are, and so does the instruction to use them.

## 7. Reaching any chat

One Go interface, the **session directory**, answers for all of the user's computers: find, list, search, read, send, start, follow, interrupt, settle, and wake. It takes a `SessionRef` or a bare session ID. A chat on this computer is served from the local store. Any other goes over Kong's network to the computer that holds it, one hop, with the method that computer already offers.

- The session tools and the CLI use it for every agent, Bots included.
- What an agent may do does not change: root chats get the tools that write, side chats and hive members read only, and a chat never starts one with a looser mode than its own. The chat's computer sends the caller's mode along, and the target applies the same rules as for a local caller.
- Results name the computer. `session_list` and `session_search` say which computers did not answer.
- An unreachable chat gives a reason, not "session not found": "That chat is on {device}, which is offline."

**Starting a chat** creates it on the computer that will run the agent, with the project's reference. The app, `session_start`, the CLI, hives, Bots, and scheduled tasks all use this one call. **Let Kong Pick** and `device_requirements` choose the computer first and then create the chat there.

`session_start` names the agent and the model for the new chat, as `session_targets` lists them for that computer. What it leaves out is the caller's. An agent that is not installed there, or a model that belongs to another agent, is refused with what would work, so nothing runs on the wrong agent. A chat that borrows its project can start one on the project's computer: that one works in the project's own folder, never through the borrowed one.

**An answer that gets lost.** When another computer took a request that changes something and its answer did not come back, the agent hears that it may have been done and to check first. It is never told that nothing happened.

**Notes that must arrive.** Some messages between computers must not be lost when one is off: a finished turn for an owner, an answer to an ask, a removed project, a deleted chat, what a chat records about a task ([tasks.md](tasks.md) 9.3). They are stored in `peer_notes` on the sending computer, sent in order with an ID, and deleted once the receiver confirms. The receiver ignores an ID it has seen. Notes for a removed computer wait until it is added back. This is the only store-and-forward path; no feature builds its own.

## 8. Hives, Bots, and scheduled tasks

Each of them watches chats that may be on another computer. They share one mechanism, the **owner link** (`owner_link.go`). A chat has owners: a hive, a Workflow run, a Bot, a scheduled task, or a chat that asked it something. The chat's computer calls each owner's computer at four moments:

| Moment | What the owner does | When the owner cannot be reached |
| --- | --- | --- |
| Before a turn | Adds its part to the message, such as a hive member's brief | Hive: the turn waits, since the files are on the same computer. Others: the turn starts with what the owner last sent. |
| An approval or question | A Bot may answer within its mode. A hive, a scheduled task, and an asker never approve anything. | It goes to the user |
| A step was observed | Notes files changed and commands run | Sent later, as a note |
| The turn settled | Frees or finishes a task, wakes a member, records the run, wakes the asker | Sent later, as a note (section 7) |

Local owners are called directly through the same interface, so there is one path to test.

- **Hives** stay on the project's computer, with the organizer as the only writer ([hive.md](hive.md) 4.9). A member's chat, the lead's included, lives on that member's computer. A member's hive tools go to the hive with its `SessionRef`. Starting a hive from a chat elsewhere creates it on the project's computer, and the chat stays its home. A turn or a wake that a restart or a lost connection cuts off is made up for once; when that is lost too, the member's task is free for others. What the hive's records say has happened, such as merging a finished task, goes on though the member that said so is cut off. Files that a brief, a message, or an answer names are copied to the computer that reads it, unless it has them in the lent folder.
- **Bots**: a Bot's own chat is on the Bot's computer. Work it starts elsewhere has an owner link back, so approvals, reports, and "how is it going?" work as they do now. A hive it opens is with the project it names, also when that is on another computer; the Bot's computer keeps a list of those hives and hears of them by note. A member goes to the project's computer unless the Bot names another, and the setting for Bots of each computer that gets one applies.
- **Workflow runs** stay on the project's computer ([workflows.md](workflows.md) 8.1), and the chats of their nodes live with their agents. A run is an owner of those chats in both directions: before a turn it adds the node's brief, and the turn waits for it; how a turn ended comes back as a note; and what a node's agent says with the `flow` tool is done on the run's computer, with the user's words looked up where the chat is. The chat or the Bot a run belongs to may be on a third computer: it is told of every change in how the run stands, keeps the last word of it, and is woken by its own computer.
- **Scheduled tasks** keep their timer and settings where they were made. A run creates or continues a chat on the chosen computer, and the settled note completes the run. One that starts a Workflow asks the computer of the project to start it, and has done its part once that runs.
- **Asks** store both sides as a `SessionRef`, and the answer is a note.
- **Tasks** ([tasks.md](tasks.md)) are not owners. A chat keeps on its own record which task it works on, so a turn starts without asking the task's computer, and what it has to tell the task goes as a note.

## 9. In the app

- A chat still appears under its project and keeps the two-part capsule: the agent with its computer, then the folder with its computer. `qualifyAgentSessionStruct` qualifies the session with the chat's computer and the project with `project_host`, and the interface takes the computer from those two IDs.
- Whatever is about the chat goes to the chat's computer: sending, approvals, drafts, pictures, agent and model lists, side chats. Whatever is about the folder goes to the project's computer: files, changes, terminal, Git, worktrees, ports, services.
- A file that a chat names may be on either one: in the folder, or among what the agent and Kong keep with the chat. The path decides (`Controller.FileServers`): what is inside the project folder is only ever read from the project's computer, also when the chat's computer has a copy of the project in the same place. Anything else is asked of the project's computer first and then of the chat's. A file or folder opened before that is known moves to the computer that turns out to have it. A file is never read from the device in hand in place of another computer, except for an attachment that has not been sent yet.
- A click on a link in a chat or a Markdown preview opens it in the side panel. With Control or Command held it opens in the default browser of the computer in hand, and a file in its default app (`kit.OpensOutside`). A Mac sends a Control-click as a secondary click, so the link's menu gives way to it. A file or a localhost address of another computer still opens in Kong, since nothing outside Kong reaches it.
- A terminal beside a chat runs on the project's computer unless another is picked, and carries the chat's `SessionRef`, so it is listed with the chat and closed when the chat is gone.
- When the agent runs on another computer than the project's, the side panel's launcher and its "+" menu name the project's computer beside Terminal, Files and Remote Desktop. For Terminal and Remote Desktop the name is a menu that opens them on the agent's computer instead, once: the default stays the project's. Such a terminal starts in the home folder there, and its tab names the computer.
- The new chat screen sends `agent.session.create` to the picked computer, with the project's computer and the checkout. Pictures and files of the first message go there too.
- **Let Kong Pick** asks `mesh.device.pick` for a computer that meets the requirements, and creates the chat on the one it names. Any computer can be picked, this one included, also when the project is on another.
- A scheduled task remembers the computer of its last run (`last_run_session_host`), so that **Open** finds the chat.
- A strip above the message box names the computer that is missing: the agent's, or the one with the files.
- The device page and its counts show the chats whose agent runs there.
- The controls for compaction, review, hooks, and background tasks are offered in these chats too.
- The iPhone and iPad run the same interface and get the same behavior.

No new screens are added.

## 10. When a computer is off or removed

| Situation | What the user sees |
| --- | --- |
| The project's computer is off | The chat opens and can be read and searched. A new message is not sent, its text stays in the message box, and Kong says which computer has the files and that it is off. |
| The chat's computer is off | The chat stays in the lists, a device can show what it saved from an earlier visit, and the chat cannot be continued until that computer is back, like any chat on an offline computer today ([devices.md](devices.md) 3.8) |
| The chat's computer is removed | Its chats leave the lists. They stay on its disk. Adding it back brings them back, with the agent's memory. |
| The project's computer is removed | Chats on the agent's computer stay readable and continue once it is added back |
| A computer is removed that a hive or scheduled task uses | The hive or task keeps its settings and shows the computer as unavailable |

**Removing a computer only disconnects it.** Nothing is deleted, moved, or converted because of it, on either side. Lent rows, project references, owner links, and notes stay and work again after **Add Back**.

**Removing a project** archives its chats on every computer, as it does today on one. Computers that are off are told by a note.

## 11. Versions

All computers, and the iPhone and iPad, need the version that has this. A computer says on its card that it has it (`chat_home`). One that does not shows "Update Kong on it first" where the user would pick it and is never picked by Kong, and a call that still reaches one is refused (`ErrUnsupportedByPeer`). There is no path that keeps working with an older version.

The records need version 11 of the database, so a computer cannot go back to an older Kong without losing what it wrote since.

## 12. Security and privacy

- The chat's computer now stores the conversation and the agent's saved session, which can quote project code. This replaces the rule that the agent's computer keeps nothing. Every one of the user's devices already has full access, so it opens nothing new.
- **Project files are still never written to the chat's computer.** The mount keeps its cache in memory only and goes away on Settle.
- `workspace.attach` is allowed for devices in the user's list, as every request is ([devices.md](devices.md) 2.5). The lease keeps its scope, its token, and its enforcement of the access mode on the project's computer.
- Project programs start only on the project's computer (section 6).
- Deleting a chat deletes its messages, its pictures, and the agent's saved session where the engine allows it.

## 13. Limits

- **One full copy.** A chat exists in full only on its agent's computer. If that disk dies or its data is wiped, the chat cannot be restored. This is the same as for every local chat. Backups are not part of this plan.
- A computer whose Kong data was wiped counts as a new device ([devices.md](devices.md) 2.4). Chats elsewhere whose project it held stay readable and do not reconnect by themselves.
- File access and commands cross the network, as today.
- The agent still has to be told to use `workspace_*` for commands, except Claude and Pi, where the built-in ones are off.
- Project hooks run for Claude Code and Codex. Cursor, Grok, and Antigravity have no way to be given a hook for one chat, and plug-ins of OpenCode and Pi run inside the agent, so neither runs in a chat whose project is on another computer.
- A hook gets the path of the agent's saved session (`transcript_path`), but the file is on the chat's computer, so a hook that reads it finds nothing.
- Permission rules that OpenCode's settings give to one agent (`agent.<name>.permission`) do not apply to `workspace_*`. The project's general rules do.

## 14. What was deleted, and what changed in other specs

**Deleted in the code**

- `internal/agentsvc/remote`, and its following and recovery of a remote session
- The hidden second session: `EphemeralProjectPrefix`, `IsRunnerCopy`, `RunsForWorkspaceHost`, `withoutRunnerCopies`, `CreateEphemeralAttachedSession`, and the exceptions for it in the store, search, lists, and index
- `remote_native`, `workspace_attach_mode`, and `server_id` in provider threads and in the selection of a chat. The field stays where a request names a computer (3.1).
- The history namespaces for remote sessions.
- `isRemoteTargetServerID` and every special case that used it
- The hive's name in the lease, and tool forwarding through it
- Copying pictures between the two computers before and after a turn
- The session search and read path that only Bots have

**Changed in other specs, in the same change**

| Spec | What changed |
| --- | --- |
| [remote-attached-workspaces.md](remote-attached-workspaces.md) | 1 (constraint 3), 2, 3.1, 4.1 (who asks, session copy), 4.3 (forwarding, pictures, paths), 7, 8.1 to 8.5, 9.1 (data on disk, approvals), 9.2. Sections 4.2, 5, and 6 stay. |
| [devices.md](devices.md) | 3.8: a chat runs where its agent is; the project's computer lends the folder |
| [hive.md](hive.md) | 3 (Room, Home), 4.9, 8.1 (member references), 9 |
| [bots.md](bots.md) | Work on other computers, and session tools that reach every computer |
| [scheduling-and-sessions.md](scheduling-and-sessions.md) | Code ownership (the remote driver), 2.5, 2.6, 2.7, session services, session search |
| [worktrees.md](worktrees.md) | Occupants include chats on other computers; an unreachable one means keep |
| [rollback.md](rollback.md) | 4.2: forking the session on the other computer is no longer needed, since the agent and the chat are together |

Two mismatches in remote-attached-workspaces.md were settled in the same change, the spec following the code: `*` mounts under `.kong-extra/*`, and Linux mounts under `<stateDir>/ws`.

## 15. Intention groups

The groups ship together in one release.

1. **Chat home**: `project_host`, the project reference, creating a chat on the agent's computer, and its place in the lists (3, 9).
   - *Invariant*: a chat opens and is searchable with the project's computer off, and a chat with both on one computer behaves exactly as before.
2. **Lending the project**: `workspace.attach`, `Workspace`, lent rows, worktree and service ownership, and the path boundary (4).
   - *Invariant*: no worktree or service in use by a chat elsewhere is ever cleaned up, also when that chat's computer is off or removed.
3. **Agent memory**: saved sessions, resuming at the same path, and removal of the remote special cases (5).
   - *Invariant*: after Settle, a break, and a restart of either computer, the agent recalls a detail that was never in a summary.
4. **Reaching any chat**: `SessionRef`, the session directory, and `peer_notes` (7).
   - *Invariant*: every session tool works on a chat of any connected computer, for every agent, and a note is applied exactly once.
5. **Hives, Bots, scheduled tasks**: the owner link (8).
   - *Invariant*: a hive with agents on two computers finishes a job, including when either computer restarts in the middle.
6. **Project rules, hooks, and tools**, and the controls that are missing today (6).
   - *Invariant*: each works as in a one-computer chat, and no project program starts on the chat's computer.
7. **Switch**: the app creates chats the new way, the old code is deleted, and the other specs are updated (14).
   - *Invariant*: no chat is lost or duplicated, and nothing listed in section 14 is left in the code.

A shared contract that turns out to need a change not listed here becomes its own group and is reported before it is built.

## 16. Acceptance

- **Each group's invariant**, with a test that fails without the change.
- **Off and on**: the project's computer off, then the agent's; each during a turn, between turns, and at an approval.
- **Restart**: kill Kong on each computer while creating a chat, taking the folder, running a turn, and settling.
- **Remove and add back**: remove a test computer and add it back. Every chat, link, and worktree returns, and the agent still remembers.
- **Systems**: Windows, macOS, and Linux in each role, with paths checked in both directions.
- **App**: Mac, iPhone, and iPad, with the real screens inspected: new chat, capsule, offline banners, setup card, approvals, and the device page.
- **Speed**: opening a chat and sending a message are no slower than today, measured before and after on the same two computers.
- **Live agents**: Codex, on separate test copies of Kong with their own data. The owner's computers are used only after asking. Claude is never used in tests: it is covered by stand-ins, and its part of section 6 gets a final check in one of the owner's real chats.

### Tried by 2026-12-23

Everything ran on one Mac. Two servers with their own data stood in for the two computers.

- **Between two servers, with stand-in agents**: a chat's whole life, a worktree and its setup, forks and side chats, files going back, project tool servers and hooks (started as a program or reached at an address), and questions. Also a restart of each server between turns, a project's computer that stays away during a turn, and a computer that is removed and added back.
- **Codex 0.179.0, with a stand-in model and a real macOS mount**: it read and wrote the project's files, and went on in the same saved session after settling and after a restart of each server.
- **Pi 1.11.0, and Codex's hooks and tool servers**: against the real programs.
- **App**: the lists, panels, terminals, links, and setup card, in tests that draw the real interface without a screen. Pictures of the chat, the new chat screen, the offline strip, and the setup card were looked at, the chat and the strip also in dark mode and at phone size.
- **Systems**: Kong builds for macOS, Windows, Linux, and iOS. Paths of all three systems are checked in both directions by tests.

### Not tried yet

- Two real computers, and Windows or Linux in either role.
- Speed before and after.
- Claude, and OpenCode and Antigravity with their real programs.
- The app on a real screen, on a Mac, iPhone, or iPad.
- Two computers of which only one has this version.
- Killing Kong in the middle of creating a chat, taking the folder, or settling. Only the stops named above were tried.

## 17. Defaults chosen here

The owner approved the plan. These details were not discussed and can be changed without touching the design:

- A worktree held by a removed computer is kept until the user removes it (4.4).
- A Bot's or scheduled task's turn starts even when its owner cannot be reached; a hive's waits (8).

## 18. Not included

- Moving a chat to another computer by hand. It may come later; `project_host` does not stand in its way.
- Copying a project's files to another computer.
- Backups of chats, or a second copy on another computer.
- Changes to how devices connect or how they are trusted.
- Running an agent on a phone or iPad.
