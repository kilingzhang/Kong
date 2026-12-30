# Rollback

- **Status**: Group 1 (memory) is built (2026-12-22). Groups 2 and 3 (files, 4.5 and 4.6) were approved on 2026-12-23 and are built, limited to worktrees by the owner's decision. Not tried on a real iPhone. With the project on another computer it was tried between two test servers only.
- **Domain**: undoing messages in a chat: what the agent remembers, the files it changed, and what the user is told

## 1. Goal

After a rollback, the chat and the agent's memory are back at the chosen message. In a worktree that only this session uses, its files can go back too. Everywhere else a rollback never touches files.

A rollback must not do anything the user does not expect. It never changes another session's work: it restores all files it lists, or none.

One rollback path serves every agent. The agent's own rewind comes first, a branch is the fallback, and a summary is the last resort. Undo is offered only where it comes for free. Files are recorded and restored by Kong for every agent; an agent's own file restore is not used.

## 2. What was wrong before

| Problem | Cause | Evidence |
| --- | --- | --- |
| Claude can still remember removed messages | The cut point is found by counting turns (`resolveClaudeResumeAtFromTurnsAndHeads`). If Claude's saved conversation is shorter than the chat, the count is clamped to the newest saved answer, which can be the one being removed. | Reproduced with a stand-in: after one unsaved reply, and after the saved conversation was deleted |
| An agent forgets a message that is still visible | In a chat that switched agents, the handoff that told the agent about the other agent's turn was inside the removed turn. It is rebuilt only when the active agent's thread was dropped. | Reproduced: Codex, Claude, Codex, then undo the third message; and the same with the two swapped |
| Files never go back | No driver restores files, and Kong keeps no per-turn copy | Reproduced with real Codex |
| The changed-files list is incomplete | It lists only `file_change` items, so files changed by commands are missing | Code reading |
| Grok, Antigravity, and Pi did not really rewind | Their rewind was a stub. The next message started a new conversation with a summary, though all three offer something better. | Stand-ins for Grok and Antigravity, code reading for Pi |

Forking a chat used the same counting and now shares the exact positions below.

## 3. What each agent offers

| Agent | Own rewind | Branch the conversation at a message | Own file restore |
| --- | --- | --- | --- |
| Codex | `thread/revert` with `beforeTurnId` | `thread/fork` with `lastTurnId` | None |
| Claude | `--resume` with `--resume-session-at` | The same with `--fork-session` | File checkpoints, `rewindFiles(<user message id>)`: Write, Edit, and NotebookEdit only |
| Grok | `_x.ai/rewind/execute`, `mode: conversation_only` | `x.ai/session/fork` with `targetPromptIndex` | `_x.ai/rewind/execute`, `mode: files_only`; without `force` it is a dry run |
| Antigravity (1.5.28 or later) | None found | `session/fork` with `_meta: {jetbrains: {air: {fork: {messageId}}}}` | None found |
| Pi | None found | RPC `fork` at a user message's session entry; the branch ends just before that message | None found |
| Any ACP agent that advertises it | Not used by Kong | Draft `session/fork` with a cursor | None |
| OpenCode | Not over ACP | Its ACP fork copies only the whole conversation. Its separate server API can go back to a message, but Kong does not use that API. | Not over ACP |
| Kimi, Cursor | None over ACP | None over ACP | None |

Codex was run for real on 2026-12-22 (0.179.0): a branch, and a branch of that branch, knew only the kept messages, also after a restart. The original stayed complete, each fork took 0.03 s, and an unknown turn id was refused. Pi 1.11.0 and Antigravity 1.6.1 passed the same check on the same day: the branch knew only the kept messages, the original stayed complete, and an unknown position was refused. Antigravity ignores a `_meta` it does not recognize and then copies the whole conversation, so the driver must probe once with an impossible id and expect the error before it trusts the call. The other rows come from docs, changelogs, and source. Each must be checked against the real agent before its driver claims the capability, except Claude, which the owner excludes from testing: it is covered by stand-ins and a transcript check.

## 4. Design

### 4.1 Native rewind first

For each agent that loses a message, Kong takes the first of these that works:

1. **The agent's own rewind**, in the same conversation. Codex, Claude, and Grok have one. A chat lives on the computer that runs its agent ([chat-home.md](chat-home.md)), so this is the same when its project is on another one.
2. **A branch** that ends at the last kept message. The chat moves to it. This is the normal way for Pi and Antigravity, and the fallback for the others. **Fork chat** uses the same operation.
3. **A new conversation** that starts from a summary of the kept messages.

After a rewind, the driver checks that the conversation ends at the last kept message. If it does not, Kong goes on to the next method. Rolling back to the first message always opens a new conversation.

Codex holds the only copy of its messages, and the chat shows that copy. A new conversation would hide the kept messages, so step 3 does not apply to Codex: if both its rewind and a branch fail, the rollback is refused and the chat stays as it is.

A rewind by Codex or Grok cannot be reversed, so no undo is offered, even if Kong had to fall back. Claude keeps the removed messages in its saved conversation, and a branch leaves the original as it was, so undo stays available there. Undo is never a reason to prefer a branch.

Grok's rewind also restores files unless told otherwise. Kong always asks for the conversation only; files belong to 4.5.

A replaced thread is recorded on the session and archived once undo is no longer possible, never deleted: Codex refuses to delete a thread that a branch refers to. Deleting the chat removes all of them.

### 4.2 One coordinator

`internal/agentsvc/rollback.go` owns every rollback, on this computer or another. "Undo last message" and "roll back to here" differ only in the target. A target that is no longer in the chat is refused, and so is a rollback whose history cannot be read.

1. **Plan** which turns each agent keeps. A reply that is still running counts, although most agents' histories get it only when it ends. The preview stops here.
2. **Stop** the running reply, subagents, and background tasks, and wait up to 10 s. No message can start until the rollback ends.
3. **Take back** each agent that loses a turn, in the order of 4.1.
4. **Record** what a restart needs, and mark the rollback unfinished.
5. **Switch** the histories and then the session, which clears the mark.

If an agent rewinds itself, step 4 comes before step 3. A server that stops in between cannot know whether the agent still remembers the removed messages. At the next start it therefore finishes the rollback, and that agent continues in a new conversation from a summary. The chat says so. Codex on this computer is the exception: it stays on its thread. The chat shows that thread, so the two agree whether or not Codex had removed the messages. If they are still there, the user can roll back again.

Without a rewind of that kind, the record holds the old state. A server that starts and finds the mark restores it, and undo restores the same record. Undo works until the next message is sent; then the record is deleted.

A rollback that removes every message also outdates a title made from them ([scheduling-and-sessions.md](scheduling-and-sessions.md), session titles). A title still being written is stopped.

### 4.3 Exact anchors, no counting

Each turn stores the agent's own position when it happens: Codex turn id, Claude message ids, Grok prompt index, Antigravity `messageId`, Pi entry id, or ACP cursor, with the native thread it belongs to. After a branch, kept turns are re-anchored to the new thread where the agent changes its ids.

The driver confirms that an anchor exists before using it. A missing anchor means a new conversation with a summary of the kept messages, never a nearby position. The same applies to Kimi, Cursor, OpenCode, and older agent versions. The preview says so.

Drivers use what the running agent reports, not what its name suggests.

### 4.4 Chats with several agents

Each agent goes back to its own last kept anchor. The next message then hands the agent every kept turn it has not seen.

### 4.5 Files, only in a session's own worktree

**When it is offered.** All of these must hold, and the server checks them again right before it writes:

- the session works in a worktree, and the computer that holds the project can be reached
- no other session changed anything in that worktree since the first removed message, side chats and hive members included, and none is working there now. A turn that left every file as it was does not count.
- a snapshot exists for each removed message, which also means that it ran in that worktree
- the worktree still continues from the commit it was on. New commits and a new branch are fine, a switch to another branch is not.
- no file that has to go back was changed again later in the same place

Otherwise only the messages can be rolled back, and the dialog says why. A shared folder is never offered, because Kong cannot tell there who made a change, above all for changes made by commands.

**Record.** `internal/agentsvc/filehistory` snapshots the worktree before and after each turn into a private Git store in `<StateDir>/file-history`, one per repository. This covers every agent and changes made by commands. Nothing is written to the project's own repository, and files return byte for byte. A journal per worktree lists the turns of every session there.

- A worktree's first snapshot reads every file. It starts as soon as Kong has made the worktree, next to the setup script, and otherwise with the first message, while the agent starts. Files that are already in the store, or that can be copied from the project's own Git data, are not compressed again.
- The agent gets the message only after the "before" snapshot. If that fails or takes more than a minute, the turn runs without a record and its files stay.
- The "after" snapshot does not hold up the end of the turn, but the next turn waits for it.
- If background work goes on after the turn, the turn ends in the record when the next one begins.
- A turn whose beginning was not recorded is still noted, so nobody takes its changes for their own.
- A turn that the agent starts by itself begins where the session's last turn ended.

**A project on another computer.** The computer that holds the project has the worktree, so it also keeps the journal and the snapshots, and it writes the files. The computer that holds the chat has the messages, so it decides when: it asks for each step over `workspace.files` (`internal/agentsvc/lent_files.go`), one after another for each chat. The agent gets its message after the other computer has the "before" snapshot. The first snapshot starts there by itself, as soon as the worktree is made or the folder is lent.

**Restore.** Kong reverses what each removed turn changed, newest first, with a three-way merge. It first works out the whole result without touching the worktree. Edits the user made between turns stay. If one of them overlaps a change that has to be reversed, no file is restored and the dialog names the file. Edits made by hand while a reply was running count as part of that reply, so the user sees the full list before confirming. If the files change after the list was shown, the rollback is refused and the list is made again. Changes of turns that an earlier rollback removed without their files go back as well.

An ignored file is never overwritten or deleted, also when a removed turn changed the ignore rules.

**All or nothing.** The files go back first, because they can be put back and a rewound agent cannot. The journal is saved before the first write. If a file cannot be written, or the messages cannot go back, the files are put back at once. A server that stops in between makes the files agree with the messages at the next start: rolled back if the messages are, otherwise as they were. A file edited in the meantime is left alone.

With the project on another computer, the chat's computer notes a rollback or an undo as unsettled before it asks for the first change, and keeps that note until the other one has confirmed that the files are as the messages say. If the link breaks or either computer stops in between, it says again what became of the messages: when the computers reach each other, or before the next message, whichever comes first. A rollback without an answer counts as failed, and the files are put back. An undo whose plan was confirmed counts as done, and the files follow.

**Undo.** The file restore can be reversed until the next message, for every agent. If the agent cannot take its messages back, only the files return.

**Retention.** Records are deleted with their worktree and otherwise kept for 30 days. The server clears them when it starts.

**Measured** on the dev Mac, while it was busy, with 41,000 files: about 0.15 s before a message. The first snapshot of a new worktree took 7 to 13 s; since 2026-12-23 it takes 2.1 to 2.4 s, against 12.2 s for the old way on the same files (39,000 files, 627 MB). A project whose files are converted on checkout, for example to other line endings, still takes the longer time once.

### 4.6 What the user sees

The dialog offers **Messages only** and **Messages and files**. The second one is selected where it is possible, and lists every file that will change with its diff. Where it is not possible it is disabled, with the reason, for example "Files can only be restored in a worktree." or "The computer that has the files cannot be reached." The rollback cannot start before the server has checked the files. If the removed turns changed no files, the dialog says so and there is no choice.

The bar above the composer says how many messages and files went back. Its button is **Undo**, or **Undo file rollback** when the agent cannot take its messages back.

## 5. Limits, stated in the product

- Files outside a worktree are never restored, and neither are files of a worktree that is too large to record within a minute.
- Commits, pushes, installed packages, databases, and messages already sent to other chats are not undone. A commit stays; the files go back as uncommitted changes.
- Files ignored by Git, files outside the worktree, and files inside a nested repository or submodule are not restored.
- Turns from before this ships have no snapshot, and may have no anchor.

## 6. Intention groups

1. **Memory** (built): anchors, native rewind, `BranchAt`, the coordinator, undo where it is free, and its dialog note and bar, for every agent and for fork (4.1 to 4.4). It is complete without group 2.
2. **Files**: snapshots, eligibility, restore, and its undo, in worktrees only (4.5).
3. **File preview and result** (4.6): desktop, iPhone, and iPad, in both languages.

Codex, Pi, and Antigravity branch calls are confirmed on the real agents. Codex's `thread/revert` was checked through Kong with the real Codex 0.179.0 on 2026-12-22: several messages, twice in a row, the first message, a running reply, a fork, and stopping the server at 10 moments around the rewind all left Codex knowing exactly what the chat showed. Files were checked with it on 2026-12-23: taking back edits, a deletion, a new file, and a commit's files; undoing that; a stopped reply; refusal in a shared worktree and in a project folder; and stopping the server at 18 moments, after which files and messages always agreed. Grok is not installed on any of the owner's computers, so its call is built from its source and stays marked as untested. An agent whose call fails uses the next method in 4.1. Claude Code 2.1.355 was checked for real once, with the owner's permission (2026-12-22): removing two messages, undo, rolling back a running reply, and rolling back a fork all left Claude knowing exactly what the chat showed.

## 7. Acceptance

- The three reproduced memory failures pass: an unsaved reply, a deleted saved conversation, and switching agents both ways.
- For each agent: undo one, several, twice in a row, the first message, while replying, and after a server restart; then undo the rollback where that is offered. The agent is asked about the removed content and does not know it.
- Files, in a worktree: edited, created, deleted, renamed, and changed by a command all return, and the user's own edits between turns stay. An overlap restores nothing. In a shared folder, or in a worktree another session used, no file is ever touched.
- Killing the server at each step leaves either the old state or the finished rollback after restart.
- The same runs pass with the project on another computer.
- Sending a message is not noticeably slower: after the first one in a worktree, snapshots stay under 0.3 s with 41,000 files.
- Real agents are used where the owner allows it, with Codex first. Claude uses stand-ins only.

## 8. Sources

- Codex app-server schema 0.179.0: `thread/fork`, and `thread/revert`, which "does not revert local file changes"
- Claude Agent SDK: file checkpointing and `rewindFiles`
- `xai-org/grok-build`: `session/acp_session_impl/rewind.rs`, `session/fork.rs`, `session/storage/jsonl/copy.rs`
- `google-antigravity/antigravity-cli`: changelog 1.5.28
- `anomalyco/opencode`: `packages/cli/src/acp/service.ts`
- Agent Client Protocol drafts: session rewind, session fork, cursors
- `pingdotgg/t3code`: `CheckpointRollbackService`, `CheckpointRestoreSafety`, `claudeAutoMemoryRollback`, and the Pi adapter. T3 refuses to restore files outside an isolated worktree, and Kong follows that rule.
- Compared on 2026-12-23: Gemini CLI reverses each edit's diff but skips conflicts and ignores commands; Claude Code restores whole files and can discard another session's changes; OpenCode and Cline restore snapshots without checking for other sessions.
