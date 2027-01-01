# Tasks

- **Status**: Approved on 2026-12-24. The seven groups of section 11 are written; section 15 says what was checked and what was not yet. The user agreed to what tasks do, point by point, and to the direction of the interface (section 14).
- **Domain**: A task is Kong's issue: one thing to get done, with its discussion, and links to every session, piece of code, pull request, and other resource that belongs to it, on any of the user's devices.
- **Product link**: [PRODUCT.md](../../PRODUCT.md) problems 1 (losing the big picture across many sessions), 2 (matching sessions to requirements, branches, and pull requests by hand), 3 (catching up takes effort), and 4 ("done" rests on the model's word).
- **Scope**: What tasks do (sections 1 to 9) and how they look and are used (section 10).
- **Related Specs**: [chat-home.md](chat-home.md) (naming chats on other computers, notes, owner links), [hive.md](hive.md), [scheduling-and-sessions.md](scheduling-and-sessions.md), [bots.md](bots.md), [worktrees.md](worktrees.md), [rollback.md](rollback.md) (records of changed files), [devices.md](devices.md)

## 1. Principles

1. **A task is an issue.** It has a number, a title, a description, comments, and a state. It is useful with no agent at all.
2. **A task lives on one device, its home.** The device where it was created keeps it and is the only writer. Nothing is copied and merged.
3. **Everything else is a linked resource.** A session is one kind of resource among others. A resource may be on any device or on a code host.
4. **Activity comes from facts.** Whether a task is being worked on, waits for the user, or stands still is worked out from its resources. Only its stage is set by a person or an agent.
5. **All devices follow the same rules.** No device is a special case.

In the app the word is **task** (Chinese: 任务). In code, records, and calls it is `issue`, because `task` already names scheduled tasks and the parts of a hive's job. Agents' tools say `task`, as the user does.

## 2. The task

| Field | Meaning | Who changes it |
| --- | --- | --- |
| Number | Counted per home device from 1, always shown with the device's name: `T-128 · dev-remote` (2.3) | Kong |
| Title, description | What is wanted, in Markdown, with check boxes where it helps | The user, and the sessions working on it; any other agent proposes a change |
| Project | Optional; any project on any device | The user and agents |
| Labels, priority | For finding and sorting. Priority is none, low, medium, high, or urgent | The user and agents |
| State | `open`, or `closed` as completed, not planned, or duplicate | The user (4.3) |
| Stage | Optional: how far it has come (2.4) | The user and sessions working on it |
| Comments | From the user, sessions, and Bots, each with its author | Their author |
| Links | Section 3 | The user, agents, Kong |
| Timeline | The history: who changed what and when, with the old and the new value | Kong; past entries are never changed |

- **Decisions** are comments marked as such, given to every session that works on the task. Only what the user agreed to is one: a session records what the user said in its chat, with a link to those words. A choice the session made by itself is an ordinary comment that says so, until the user marks it.
- **No nested tasks.** A check box that grows is turned into a task of its own, linked with `split_from`.
- **A small task needs only a title.** Everything else may stay empty.

### 2.1 Creating one

- The user creates it directly, or from a chat, a message, a selected piece of code, or a pull request, which is linked at once.
- Its home is the device the user is on; for one made from a chat, the computer that holds the chat. The user can pick another connected computer before the task is made (10.4). A phone keeps no tasks, so there the user picks a computer, with the last one used offered first.
- An agent or a scheduled task creates one when the user asked for it or set it up. Otherwise an agent only proposes one, and the user accepts it.
- **Work it out in a chat** makes the task from a first rough line and opens a chat that is bound to it (10.4). The agent asks what is unclear and writes the title, the description, and the rest of the task as the talk goes on (section 5).

### 2.2 Moving and deleting

- A task can be moved to another device with its whole history and attachments. It gets a new number there. The old home keeps a pointer, so old links still find it. Both devices must be connected.
- A deleted task can be restored for 30 days (10.2). Deleting a task never deletes a session, a branch, or anything else it links.

### 2.3 Naming a task

A person sees a task's title and its short name, **number and device name**: `T-128 · dev-remote`. Kong itself uses the home's device ID and the task's permanent ID, which are long and mean nothing to a person, so no screen, message, or tool answer meant for the user shows them. The device's name is the one the user's other computers know it by, also on that computer itself, where macOS may have another name for it.

- **The device name is always there**, also on the home itself, so a task has the same short name everywhere. The number is counted on each device alone, so two devices never give the same short name, connected or not.
- **References keep the IDs.** A reference made in Kong shows the current title and short name, and still finds its task after a rename.
- **A renamed device** shows its new name at once. Kong remembers the earlier names, so a short name in an old commit or message is still understood. A current name wins over an earlier one.
- **Two devices with one name** are told apart as in the devices list ([devices.md](devices.md) 3).
- **Typing one**: a `#` in the message box lists the open tasks at once, those of the chat's project first, and a word of the title or the number narrows them. The `+` of a phone's message box offers it as well. An `@`, which is for files, also finds a task by its number or two letters of its title. Picking a task writes its name, which stands in the box as a card, like a file, and one Backspace takes it away. Nobody has to type the dot: `T-128 dev-remote` is understood too, and so is a `#` written before it. `T-128` alone, where several devices have one, offers those to pick from and is never guessed.
- **Copied out of Kong** it is the short name and the title: `T-128 · dev-remote Fix the crash at sign-in`.
- `#123` left as it was typed is always GitHub's or GitLab's issue or request, never a Kong task. Only picking a task from the list makes it one, and that writes the task's own name in its place. A number that no task has shows no list, so Return sends it.

### 2.4 State, stage, and activity

Three properties, each with one question to answer:

| Property | Question | Values | Set by |
| --- | --- | --- | --- |
| State | Is it over? | Open; closed as completed, not planned, or duplicate | The user |
| Stage | How far has it come? | Plan, Build, Test, Deploy, or none | The user, a session, or a Workflow the task was handed to |
| Activity | What is happening now? | Section 4.1 | Worked out by Kong |

- **A stage is a step, not a status.** "Plan being written" is Plan and Working; "plan in review" is Plan and Waiting for you. So a stage has no variants for under way, in review, or done.
- **It is optional.** A small task has none and is only open or closed.
- **Any order.** Stages can be skipped, and a task can go back, such as from Test to Build.
- **Each project may have its own list**, such as Reference, Model, Render. A project that sets none has the four above, and so does a task without a project. The list has at most 12 stages and is edited from the stage picker (**Edit stages…**). An agent has to name a stage of the list. A task keeps its stage when the list changes, until somebody picks another.
- **A session** working on the task may move it to another stage; the timeline says so. Kong never moves it by itself, with one exception: a Workflow that the user handed the task to moves it to the stage its run enters (section 8).
- **Closing** does not depend on the stage. A closed task shows its state and keeps the stage it had.

## 3. Links

### 3.1 A link

A link holds the resource's **kind**, its **device** (none for something on a code host or the web), its **ID**, its **relation** to the task, who made it, and the **last seen** title, state, and time.

| Relation | Meaning | Counts for progress |
| --- | --- | --- |
| `works_on` | It is doing the task | Yes |
| `produced` | It came out of the work | Yes |
| `mentions` | Background, or it was only named | No |
| `blocks`, `blocked_by` | One waits for the other | Yes |
| `duplicate_of`, `split_from`, `related` | Between tasks | No |

### 3.2 Resources

| Resource | Where | How it gets linked | What the task learns |
| --- | --- | --- | --- |
| Session | A device | Started from the task, named in a message, linked by the user or by its agent on request, or through **Link automatically** (3.4) | Running, waiting for the user, failed, ended |
| Hive | The project's device | Its chat works on the task, or a Bot opened it for the task (section 8) | How it stands, its checks, its conclusion |
| Bot | A device | It created the task, or its sessions work on it | Who takes care of it |
| Scheduled task | A device | The user or an agent sets the task its runs work on (section 8) | Its runs, as sessions |
| Run of a Workflow | The device that runs it | The task was handed to a Workflow (section 8), or the run was added | At work, what it asks, why it is paused, the end it reached |
| Project, worktree, branch | A device | With the session that uses them | Where the code is |
| Commit | A device until pushed, then the code host | Through the change ledger (3.4), or added | Files changed |
| Pull or merge request | Code host | Found by its branch after a push, or by its address | State, review, checks |
| Place in code | A device or code host | Selected by the user or named by an agent | Its repository, commit or branch, and lines |
| File, picture, web page | A device or the web | Added | Reference |
| Issue on a code host | Code host | By its address | Its title and state |
| Another task | A device | By its short name, or added | Its state |

A new kind of resource registers one resolver: how to recognize it, read its title and state, and open it. The task itself does not change.

### 3.3 Rules

- **Several to several.** A task may have many sessions, and a session may be linked to many tasks. A session `works_on` at most one open task at a time, so its results have one place to go.
- **Sessions pass it on.** What a session working on a task starts, forks, hands off to, or opens as a hive works on the same task, unless the prompt of a started session names another one. A session that only checks a reply is not one of the task's chats. A hive's members are reached through the hive and are not listed one by one. The chats that do the nodes of a Workflow's run work on the task of the run and are shown with the run (10.5). A side chat counts as part of its parent.
- **Where a link comes from**: a fact Kong knows, the user's request, or a proposal the user accepted (3.4). Kong does not guess.
- **Both directions.** From a resource, the user sees its tasks. A device works this out from the tasks of all connected devices. The resource itself is not changed.
- **A link outlives its resource.** When a session, branch, or device is gone, the last seen title, state, and time remain.

### 3.4 Where links come from

The same rules hold for every session, new or old, from its next message on. Kong does not go through old chats. Which task a chat belongs to is said by the user, by its agent when the user asks, or by an analysis the user starts and accepts. What happened to the code is recorded by Kong.

#### What Kong keeps for it

- **The binding.** A session that works on a task has it on its own record (`Session.Issue`: the task, since when, how it was found, and why). The start of a turn therefore asks nobody. The task's home holds the matching link; when the home is out of reach, the link follows as a note. Unlinking the session on the task's page ends the binding too.
- **Stretches.** Which task a session worked on is kept as stretches of time on its links, not as numbers of turns, since turns can be removed ([rollback.md](rollback.md)). Two stretches that touch are one.
- **Finding a task** asks the connected devices, each for its own tasks. A device that does not answer is named. The app keeps a copy of the lists it has seen, so they show at once when it starts.
- **The change ledger** (`issue_changes`), on the computer that has the files: repository, path, the Git blob ID of the file after the change, session, turn, time, the task once the session has one, and the commit once there is one. Rows are kept for every session for 90 days, so a later link can claim them.

#### A session

A session is linked by a fact Kong knows, by the user asking its agent, or by a proposal the user accepted. Kong does not guess in the background, so a chat pays nothing for tasks it has nothing to do with.

**Known without asking** (code only, before the message reaches the agent):

- The session was started from a task, or by a session that works on one (3.3).
- The message names a task: `T-128 · dev-remote`, its number, its address (`kong://task/…`), or the address of a request or issue that a task links. It has to name exactly one: with none or several nothing happens. Only the user's own words count, their comment on a quote among them: what they quote from an answer names nothing. The session is bound, and the turn starts with the task's brief. A message sent into a running turn counts as well.

**The user asks the agent.** Every root session has the task tool (section 5), so plain words are enough: "link this chat to the sign-in task", "which tasks does this belong to?", "make a task of this and link its commits". The agent finds and reads tasks and makes the links by itself, for the session and for any other resource. Kong checks that the task and the resource exist, and each link shows in the chat with one step to undo it.

**Link automatically**, a button in a session (working name), for when the user wants Kong to work it out:

1. **Facts.** Kong collects what it recorded about the session: project, the files each turn changed (the ledger), its commits and requests, the sessions it started, and the links it already has.
2. **Candidates.** The open tasks of the same project, compared by remote address so tasks of other devices count, and those without a project; also those closed in the last 14 days. The ones the chat has come first, then the last changed: at most 30, one line each.
3. **Analysis, outside the chat.** It takes the path that writes titles and suggests the next message: the engine's own sampler on the session's thread where there is one, which reads the whole chat and adds nothing to it; otherwise the configured AI provider with the transcript, the oldest turns only by how they begin when it is too long. It gets the facts and the candidates, has no tools, and changes nothing. With neither, Kong says that it needs an AI provider.
4. **The proposal** is one card for each stretch of the chat: its turns, a task (one of the candidates, or a new one with a title), the relation, whether it is sure, and the reason: the user's own words, or a fact such as "changed 3 of its files".
   - A chat that went from one job to another gets a card for each: turns 1 to 8 for one task, from turn 9 on for the next.
   - The commits of a stretch and the sessions it started stand on its card, each with a box. A request follows its commits and has no box of its own.
   - When nothing fits, it proposes a new task, or says that there is nothing to link.
   - Kong checks every card in code and drops what fails: the task is a candidate and the turns exist. A quote that does not stand, word for word, in the user's messages is dropped, and the card is marked as not sure.
5. **The user edits it**: another task, relation, or run of turns for a card, whose commits follow; cards removed or added; another title for a new task. They pick which task later turns count for. Then they accept what is left, in one step, or reject it all.
6. **Accepted**: the links are stored with their reasons. Only the stretches on the accepted cards change; what the chat was linked to outside them stays. The next turn starts with the brief of the task picked for later turns. The ledger rows of the turns covered get their task, so commits made before are linked too. One step undoes the whole acceptance.
7. **Rejected**: nothing is stored. The button can be pressed again at any time; a later run knows the links that exist and proposes only what is new.

It costs one model call that reads the chat, and only when pressed.

- **Sessions without a task that changed files** are marked, so they can be found: a dot on the chip, and first in the list of chats to link. This needs no model and interrupts nothing.
- **The brief** of a bound session is at most 2 KiB, given once to each agent of the chat; later turns get only what changed.
- **Changing the subject.** A session stays on its task until the user names another one, asks the agent to switch, or accepts a new analysis. Its agent does not switch by itself.
- **Undoing** a link also takes back what the session wrote to that task because of it: its comments, stage, ticks, title, description, priority, and labels. What somebody else changed after that stands.
- **A closed task** can be linked; Kong offers to open it again when the session changes files for it.

#### Code

Code follows the session that changed it, not the wording of a commit.

**Rows enter the ledger** in two ways:

- **An agent's edit.** Every engine reports its file edits to Kong as steps (`StepKindFileChange`). Kong notes the file's blob ID at that moment.
- **The end of a turn in the session's own worktree.** The snapshot before the turn ([rollback.md](rollback.md) 4.5), compared with the files after it, gives every changed path with its blob ID, changes made by commands included, unless another session worked there at the same time.

A shared folder has no snapshots, so there only edits are recorded: a file changed by a command has no certain owner.

The files may be on another computer than the chat. The chat's computer then tells the one with the files what the turn edited, and that one keeps the rows.

**A commit** is seen at the end of a turn, also of one that changed no files itself, and otherwise within a minute, from the `HEAD` logs of the repository and its worktrees, also when Kong starts. For each new commit, `git diff-tree -r` lists its paths with their blob IDs:

- **The blob ID equals a row's**: that file of the commit is that task's, for certain.
- **Only the path equals a row that has no commit yet** (the file was edited by hand before the commit, or staged in part): linked too, when the commit was made in the session's own folder.
- The commit is linked as `produced` to every task found, with the files of each, so one commit may belong to several tasks. The rows get the commit.
- **A rewritten commit** has the same blob IDs, so it is found again the same way and takes the place of the old one.

Tried in a scratch repository on 2026-12-24: one commit holding the work of two tasks, and the same after amend, squash, and rebase, matched by blob ID each time. A file edited by hand before the commit did not, and needs the path rule.

- **Changes not committed yet** are the rows without a commit whose file still differs from `HEAD`. The task shows them, so finished work does not lie forgotten.
- **A pull or merge request** is looked up after a push (the branch's upstream moved) by its branch, and again ever more rarely while there is none, since it is often opened later. It belongs to the tasks of its commits.
- **With no row at all**, such as a commit made on a computer without Kong, a task's full name or address in the commit message is enough. A number alone is not: other tools count that way too.

Kong does not write task names into commit messages: people without Kong cannot use them.

Two things are not seen: what a command left running in the background changes after its turn, and the files of a turn that a restart of Kong cut off. A chat whose project is on another computer and that changes files only with commands is not marked as one that changed files.

Every automatic link says why it was made, such as "this session changed 3 of its files".

## 4. Progress and state

### 4.1 Activity

An open task shows one activity, worked out by the first rule that fits:

| Activity | When |
| --- | --- |
| Waiting for you | A session working on it asks, needs approval, or has a plan ready for review, or a run of a Workflow working on it asks |
| Working | A session, a hive, or a run of a Workflow working on it is busy, by Kong's one busy rule |
| Blocked | It is `blocked_by` an open task |
| In review | It has an open pull or merge request, and nothing is running |
| Stopped | Work was done on it, it is not finished, and nothing is running |
| Not started | None of the above |

**Stopped** is what keeps forgotten work in sight. When a device that matters is out of reach, the activity carries the time it was last known.

### 4.2 Evidence

Files changed and checks run come from what Kong observed in the sessions, by the rules hives use ([hive.md](hive.md) 4.6), now recorded for any session that works on a task. A session's own statement is a comment, not evidence.

### 4.3 Closing

- Only the user closes a task, directly or by telling an agent or Bot to.
- A merged pull or merge request never closes a task by default: Kong asks the user to confirm. For one request the user can choose **close when merged**.
- A run of a Workflow that came to its end closes no task either: once nothing works on the task any more, Kong asks in the same place.
- A closed task can be opened again. A session that goes on working after the task was closed does not open it.

## 5. What passes between a task and its sessions

**To the session.** Before the first turn in which it works on the task, a session gets the title, description, decisions, and short results of earlier sessions. Later turns get only what changed. This brief is at most 2 KiB: long text is cut, and the session can read the rest with the tool.

**From the session**, in three ways:

- **Kong records** what it saw: commits, requests, files changed, checks.
- **The session keeps its own task true** while the user talks with it, without asking first: title, description, boxes, stage, priority, labels, and project. The description is written for someone who never saw the chat: what is wanted, what was agreed, and what is still open, not how the two work together. The former title or description stays in the timeline, and the user puts it back in one step (10.5).
- **The session writes** what will still matter later: a cause it found, and what is left when it stops.

For a task it does not work on, a session only proposes a title or a description, and the user accepts it.

**Several writers.** The user and any number of sessions may change one task at the same time, and none of them loses what another wrote:

- A session replaces the title or the description only when it knows the text that stands. When somebody else changed the text or ticked a box since the session read it, the home refuses, and the session reads the task and writes again with that change kept. The change carries the last record the session had read, so this also holds for one that arrives late.
- A turn carries only the beginning of a long description. A session that has not read the rest cannot write it anew.
- What others set, priority, labels, and project included, reaches a session with its next turn.

**A closed task stays as it is.** Its sessions are told that it is closed and can still comment. They change nothing else until the user has it opened again.

How it got there, such as files read and commands tried, stays in the chat.

One tool, `task`, with an action. Every root session and Bot has it, and one tool keeps small what each of them carries.

| Action | Does | Risk |
| --- | --- | --- |
| `find` | Find tasks on all connected devices | `read` |
| `read` | Read one, with its comments and links | `read` |
| `create` | Make a task, when the user asked for one | `write` |
| `update` | Change title, description, project, stage, labels, or priority; tick a box; close or reopen it when the user said so. For a task the session does not work on, a title or description is proposed, not written | `write` |
| `comment` | Comment, or record a decision | `write` |
| `link`, `unlink` | Link any resource to a task with its relation, or say which task the session works on. An address Kong cannot read is linked by its form, with a note | `write` |
| `delete` | Delete one, which can be restored for 30 days | `confirm` |

**The user's word.** To close, open again, delete, or record a decision, an agent quotes what the user said. Kong looks the quote up, word for word, in the user's messages of this chat and of the chats that started it, and refuses without it.

**While the home is out of reach**, a session can still write to its own task, and the change follows as a note. It cannot write to other tasks there.

**Guidance.** Tools alone are not used reliably, so a session bound to a task is told in a few lines, with its brief, what to write to the task and what to leave in the chat. Every later turn carries one line that names the task and asks to keep it up to date, because a brief from the first turn is forgotten in a long chat. A session without a task is told nothing beyond the tool's own description. This goes through Kong's own tools and instructions, so it is the same for every agent. What must not depend on an agent's diligence, such as who changed which file, Kong records itself (3.4, 4.2).

A session that does a node of a Workflow run for the task is told less: the run moves the stage and writes down what came of it, so the session leaves both, the title, and the description alone, ticks the boxes its work settles, and comments only what the run cannot know. What the run did itself is no news to it. Once the run is over, the session is told what every session is.

The CLI offers the same as `kong task <action>`. Side chats and hive members can find and read, and a hive's lead reports for the hive.

## 6. GitHub and GitLab

Both are supported in the first version, including GitLab on a company's own address. GitHub's pull requests and GitLab's merge requests are one kind of resource, shown under each host's own name.

### 6.1 Recognizing the host

1. Read the project's remote addresses, SSH and HTTPS, without any credentials in them.
2. `github.com` and `gitlab.com` are known. Any other address is matched with the hosts `gh` and `glab` are signed in to on that device.
3. An address still unknown is kept as a plain link. Kong says which sign-in is missing and asks no unknown server.

A repository with several remotes, such as a fork and its origin, is looked up in each; the request belongs to the one that holds it.

### 6.2 Recognizing references

- Full addresses of requests, issues, commits, branches, files, and lines, wherever the user or an agent writes them in a task.
- Short forms, read in the task's project: `#123`, GitLab's `!45`, and commit IDs. In a task without a project they stay text. `T-128 · dev-remote` is a Kong task (2.3).
- After a session pushes, Kong looks for a request of that branch and links it as `produced` to the tasks of its commits (3.4). One that was only named in a chat is not linked by itself.

### 6.3 Reading and refreshing

- Kong uses the `gh` and `glab` already signed in, and stores no tokens. It reads title, branches, draft, open, merged, or closed, review result, and check results.
- The task's home refreshes them: after a push from its own computer, when the task is open on a screen (at most once a minute), and every 10 minutes while a request is open, one lookup per request however many tasks link it.
- That device asks first. If it cannot, another connected device that is signed in to that host does. With none, the last known state is shown with its time.
- Reading is all it does by itself: no comments, labels, or state changes on the host. Issues there are linked, never synced.

## 7. Several devices

- **One list.** A device asks all connected devices for their tasks and shows them together with the home of each, as it does with sessions.
- **Changing a task elsewhere** sends the change to its home, one hop, and shows what the home answered.
- **Home out of reach**: its tasks show the last seen title and state. They cannot be changed. Sessions working on them elsewhere go on.
- **A resource's device out of reach**: the task works as usual, and that link shows its last known state.
- **A result that finds the home out of reach** waits on the session's device as a note and arrives later. Notes are the existing store-and-forward path ([chat-home.md](chat-home.md) 7); tasks add kinds of notes, not a second path.
- **A lost disk** loses the tasks whose home it was. Tasks that matter belong on a computer that is usually on. There is no second copy (section 13).

## 8. Other features

- **Hives** ([hive.md](hive.md)): one way to work on a task. A hive works on the task of the chat it lives in, and a new hive can be started for one.
  - The chat's computer links the two, and the hive goes along when the chat turns to another task. Then its link becomes `related`, or goes away if it did nothing for the task.
  - The hive's computer reports how it stands, the checks its members ran, and its conclusion, once, as a comment of the chat that leads it. The code of every member counts for the task.
  - Members are told the task's title and address with the goal. The hive keeps its own list for them.
  - A deleted hive stays on the task as gone.
- **Workflow** ([workflows.md](workflows.md)): the user hands a task to a Workflow, on the task's page or by telling an agent, and its run works until it is done and stops only where it asks. Kong hands no task over by itself.
  - The computer that runs it links the run to the task as `works_on` when it begins, and tells the task how the run stands whenever that changes: at work, what it asks, why it is paused, the end it reached, or that it was removed. A run the user took off the task stays off.
  - The task is at the stage of the part of the Workflow the run enters, when the task's project has a stage of that name and the run still works on the task. The timeline names the Workflow as the one that moved it.
  - The other way round Kong asks: moved to a stage the run has been at, "Does the Workflow go back to Build too?", with room to say what has to change; closed or deleted, whether the run ends. Any other stage is the task's alone, and a notice says where the run is.
  - What the run made is a comment by Kong in the Workflow's name: one sentence, what was done with it, and the pictures, which are copied to the task. Then the task asks whether it is done (4.3).
  - The run goes along when the user gives its chat another task by hand ([workflows.md](workflows.md) 7).
  - What a run found and leaves alone can become a task, which is `split_from` the one the run is for ([workflows.md](workflows.md) 7.4).
  - The chats that do the nodes work on the task as every chat of it does, so their code and their checks count for it. The page shows them with the run.
  - A task has one run that is not over at a time. Earlier runs stay on the task with the end they reached.
  - On the task's page the start is the message box of a chat that works on the task, with a Workflow on and the task's title filled in. The run belongs to that chat, which shows it and is told of it too, and counts for the task ([workflows.md](workflows.md) 4.7).
- **Goal**: keeps one session going until its goal is met. It does not change or close the task.
- **Scheduled tasks** ([scheduling-and-sessions.md](scheduling-and-sessions.md)): a schedule is set to no task, to one task on any device, or to a new task for its runs. The user picks it in the schedule's editor; an agent sets it with the `task` argument of `schedule_save`.
  - Each run's chat works on the task, wherever it runs. A schedule that starts a Workflow hands the task to it each time, and a time that comes while the task's last run is not over is skipped.
  - A run whose task is closed or deleted is skipped: a timed one with a note on the schedule, one started by hand or by a webhook with an error. A schedule set to new tasks makes the next one instead, on its own computer, named after the schedule.
  - Taking the schedule off the task on the task's page clears the setting. A schedule that moves on to another task stays on the old one as `related`, if a run worked on it.
  - A task whose home is out of reach stops no run.
- **Bots** ([bots.md](bots.md)): create, find, comment on, and report about tasks, and sign as themselves. Sessions a Bot starts stay in the background, but the task they work on shows them, because it belongs to the user. A session or a hive that a Bot starts works on the task that its prompt or goal names. A Bot's routine names a task in its instruction; it has no setting for one.
- **Manual session groups in the sidebar** stay as they are.

## 9. Data and code

### 9.1 Records

A task is its records, in order, and its state is worked out from them, as with rooms. The home is the only writer and numbers the records. A record that the rules do not allow is refused and never stored. Each change carries an ID from its sender, so one delivered twice counts once.

Records: `open`, `edit`, `comment` (a new one, or a change to one), `box`, `link` (a new one, or a change to one), `unlink`, `seen` (a link's new state), `check` (a check command Kong saw run), `proposal` (made, accepted, or rejected), `close`, `reopen`, `delete`, `restore`, `moved`.

- **Who may do what is part of the rules.** An agent closes, opens again, deletes, or records a decision only with the user's own words, which the record keeps. Kong closes a task only for a request on which the user set that. It writes a title or a description only for a task it works on; for any other task it is a proposal.
- **A change** may hold several records, which are stored together or not at all, such as a task with its first links.
- **A device is always named by its ID**, also the home itself, so moving a task renames nothing.
- **`moved`** is stored on both homes: on the old one it makes the task a pointer, on the new one it follows the copied history. The task keeps its permanent ID.

### 9.2 Storage

One schema step in `kong.db`:

- `issues`: ID, number, project, title, state, where it moved, last sequence, times (made, changed, closed, deleted), and the summary the list is shown from, which has everything the filters need (10.2).
- `issue_records`: issue, sequence, time, author, change ID, kind, body as JSON.
- `issue_numbers`: the last number given out here, so a number is never used twice, also after its task is gone for good.
- `issue_links`: issue, kind, device, resource ID, relation; an index worked out from the records, for looking up by resource.
- `issue_changes`: the change ledger of 3.4, on the computer that has the files; rows go after 90 days.

The stages of a project belong to the project's own record, on its device.

A deleted task keeps its rows for 30 days and is then removed with its attachments. Search in descriptions and comments (10.2) is answered by each home for its own tasks.

Attachments are files on the home under `<StateDir>/issues/<id>/files/` and are read from there by other devices.

### 9.3 Ownership

- **Types**: `internal/agentproto` (`Issue`, `IssueRecord`, `ResourceLink`).
- **Activity**: worked out in `internal/agentproto` by whoever shows it, since only there all devices' sessions are known.
- **Records and rules**: `internal/agentsvc/issues`. What a session, a hive, a schedule, or a Bot has to do with a task is in `internal/agentsvc/issue_*.go`.
- **Between computers**: notes of the owner link ([chat-home.md](chat-home.md) 7): `issue_change` brings a change to a task's home, `issue_refused` says that the home did not take it, `issue_work` brings a turn's edits to the computer with the files, `issue_claim` says which task a stretch of a chat was for, and `issue_arrives` that a task moved in.
- **Evidence**: `internal/agentsvc/turnfacts` reads the checks and edits from a turn's steps, for hives and tasks alike.
- **Code**: `internal/agentsvc/ledger` is the change ledger, `internal/agentsvc/gitfacts` reads the repository for it.
- **Code hosts**: `internal/codehost`, with one interface and a GitHub and a GitLab reader. Kong's lists of requests and its making of a request use it too; for a fork they look in the repository it came from. It finds `gh` and `glab` where package managers install them (`FindTool`), since an app opened from the Dock has only the short system path.
- **Calls**: `agent.issue.*` in `internal/kongd`, and `agent.project.issue_stages.set`. **Tools**: `internal/agentsvc/ctrlmcp`; the CLI in `internal/servercli`.
- **App**: `internal/client/agentchat` has the tasks of all devices and sends changes to one task one after another; `internal/ui/issues` draws them.

## 10. Interface

The Tasks page takes Linear as its model (section 14): a dense list in groups, a board as the second view, and a task as a page of its own. It is built from Kong's own parts and follows [DESIGN.md](../../DESIGN.md). It differs from Linear in three ways:

- **Groups say what is happening now** (4.1), not a status somebody sets, so nobody has to keep the list tidy.
- **Agents stand where the assignee stands.** A row shows which agents work on the task.
- **"+" stands only on Not started.** A new task has no activity yet, and activity cannot be set by hand.

Every screen and state below was shown to the user as a real render, in light and dark, on 2026-12-24.

### 10.1 Where tasks are

- **Desktop**: Tasks is one entry of the section column on the left edge, with Sessions and Bots above it and the scheduled tasks below it ([scheduling-and-sessions.md](scheduling-and-sessions.md)). It is a whole page with no chat list beside it, and the app opens again on the side it was left on.
- **The section column** is 48 pt wide and goes from the title bar to the bottom of the window. The title bar is one piece over it and the list, with one line under it across the window, so the window's buttons need no room in the column. An entry is a rounded square of 32 pt with the section's line icon; the name shows beside the icon under the pointer. At the bottom stand the buttons that belong to no side, such as the theme, files, feedback, usage, and Settings. It took the place of the switch over the sidebar, and it stays when the sidebar is folded away. Kong's mark is the first thing in the column, under the title bar, and folds it away, as do a shortcut and a palette command: under the pointer the mark turns into the sidebar icon. While the column is away, the mark stands beside the window's buttons in the title bar, with the name when there is a list, brings the column back, and carries the dot of a waiting Bot. A window too low for one more icon has the mark there all the time. While the column is away, the pointer at the window's left edge slides it over the content until a side is picked or the pointer leaves. The device remembers the choice. The drawer of a narrow window always has the column.
- **Going back**: the list, a task, and the chat a user came from are steps of Kong's history, so Back and Forward go through them.
- **Phone**: Tasks is a tab of the bottom bar.
- **In a chat**: a chip next to the chat's title (10.6).

### 10.2 The list

**Header**: the page's name and three tabs, Open (with its count), All, and Closed (with its count).

**Toolbar**: Filter and Search on the left; on the right the list and board switch, Display, and New task.

**Groups.** Open tasks are grouped by activity, in the order of 4.1: Waiting for you, Working, Blocked, In review, Stopped, Not started. A group starts with a band: fold arrow, mark, name, count. A group without tasks is not shown. Only the Not started band has a "+".

**A row** is one line, 40 pt high, left to right:

| Part | Shows |
| --- | --- |
| Mark | A ring: its colour is the activity, its fill is the stage (10.8) |
| Short name | `T-128 · dev-remote` |
| Title | In strong text |
| Where it stands | One quiet line worked out from its resources, such as the question a session asks, what an agent is doing, or "no movement for 2 days" |
| Request | The open pull or merge request with the state of its checks |
| Workflow | While a run works on the task, a tick for each of its nodes; pointing at them names the Workflow and the node. A click opens the row as everywhere |
| Stage, project | Small chips |
| Agents | The marks of the agents working on it, at most three |
| Time | Since the last movement; blue while an agent is working |

**Using it**

- **Click** a row to open the task as the whole page (10.5). Return does the same for the row in focus.
- **Closing** from the list says so in a notice with Undo, as deleting does.
- **Pick several**: pointing at a row shows a box at its left. With rows picked, a bar appears at the bottom: how many are picked, Stage, Priority, Close, Delete, and a button to drop the selection.
- **Right-click** a row: Open, Stage, Priority, Close task (as completed, not planned, or duplicate), New chat to work on it, Hand over to a Workflow or, while one runs, Open the Workflow at work, Link an existing chat, Copy name, Move to another device, Delete.
- **Filter** opens a menu with a search field and Activity, Stage, Project, Device, Agent, Priority, Label, and Pull or merge request. Each has a list of values with a box and a count. A filter in use shows as a chip under the toolbar ("Project is Kong"), with "+" to add another and Clear filters at the right.
- **Display** opens a small panel: what to group by (activity by default; stage, project, device, or nothing), the order inside a group (latest movement first by default), whether to show empty groups, which parts of a row to show (number, where it stands, request, stage, project, agent, and time are on; priority and labels are off), and Reset.
- **Search** turns into a field. The list narrows to the tasks whose number, title, description, or comments hold the words, in their groups, and the field says how many were found. The words are marked in the row; when the title does not hold them, the quiet line shows the sentence that does. Tasks that are over are found too, in a Closed group at the end. Search works together with the filters, and Escape ends it.
- **Delete** asks nothing first. The task leaves the list, and a notice at the bottom says so and offers Undo. For 30 days the task stands in a Recently deleted group at the end of the Closed tab, with the days it has left and a Restore button.
- Filters and display choices are remembered on the device.

**Closed** groups tasks by how they ended: Completed, Not planned, Duplicate, newest first. Each group shows its 10 newest tasks and a line that shows 50 more. **All** shows the open groups and then the closed ones.

**Empty**: one sentence on what a task is for, a New task button, and a hint that a task can also be made from the chip in any chat.

### 10.3 The board

The second view of the same tasks, with the same tabs, filters, and display choices.

- **A column is a stage**: No stage first, then the stages of the projects whose tasks are shown, each name once, in their order (2.4). The board shows stages because a stage is set by a person; activity is worked out and cannot be dragged.
- **A card** shows the short name, the agents, the mark and title, where it stands, the request, the project, and the time.
- **Dragging a card** to another column changes its stage, and the timeline says so. The No stage column takes the stage away. The column under the card is tinted and shows the place where the card will land. Dragging never closes a task. Where a run of a Workflow works on it, Kong asks whether that goes back too (section 8).
- **"+"** on a column makes a new task with that stage.

### 10.4 A new task

New task, a "+" on a band or column, and the chip of a chat without a task open one small dialog over the page.

- **Home**, at the top: the device that will keep the task. It starts as 2.1 says, and it can be changed to any connected computer before the task is made.
- **Title**, the only thing needed, and a **description** in Markdown.
- **Project, stage, priority, labels**, as small pickers under the description. The project starts as the one the list shows alone, or else the one a new chat would go to, so that Work it out in a chat can begin at once. The user can change it or take it away. Made with the "+" of the tasks without a project, it starts with none.
- **Work it out in a chat** makes the task, shows its page, opens a chat bound to it in the right panel, and sends what the user wrote with one short sentence: get this clear first, and start on the work only when I say so (2.1). That the agent keeps the task true comes from Kong's own rules (section 5), not from the user's message. The page fills in while they talk. With only a description, its first line becomes the title until the agent writes a better one. When the task has no project on this device, the message waits in the message box, so that the user picks a project first.
- **Hand over to a Workflow**, beside it, makes the task, shows its page, and opens the message box of a chat of the task with a Workflow on and the title in it; Return starts the run ([workflows.md](workflows.md) 4.7).
- **With nothing written** these buttons and Create are pale; pressing either goes to the title, which then says in red "Write a title first".
- **Create more** keeps the dialog open for the next task.
- **Create task**, also with Command and Return. The notice after it offers Open. Escape closes the dialog; what was typed is still there when it is opened again.

### 10.5 The task page

**Top strip**: back to the list, "Tasks / T-128 · dev-remote", the place in the list ("1 / 9") with up and down to walk the list as it is filtered, and a menu with New chat to work on it (while the home is in reach), Copy name, Move to another device, and Delete. On the phone the same menu is behind the dots in the bar.

**Main column**, 700 pt wide:

- **Title and description** are edited in place. The description and the comments are formatted as they are written (`kit.MarkdownField`), here and in the window for a new task, and read on the lines they were written on. A press on a word of the description opens it with the caret there; a drag still selects text. It has Save and Cancel. Check boxes are ticked directly.
- **What an agent proposes** for the title or the description, when its chat does not work on this task, stands under the description with Accept, Edit first, and Reject.
- **Workflow**, under the description. A task nobody handed over has one line, **Hand over to a Workflow**, which opens a chat of the task beside the page as **New chat to work on it** does, with a Workflow on and the task's title in the message box; Return starts it. While a run is under way the part shows the Workflow's name with the round and the time, pause or resume, and a menu with Open the canvas and End; a small map of the drawing with the nodes named where there is room; and the nodes in order, one line each, with how it stands, its last note, who works, and the time. A node that asks has its answers on its line; an answer that sends the run back along a drawn way is asked on the canvas, where the way shows. A press on the map or on a node turns to the Workflow side with that run. A run that is over is one line with the end it reached; the last three show. A closed task and one whose home is out of reach show their runs and offer no new one. The run and the chats of its nodes are listed here only, not among the chats and the links; a run somebody linked from elsewhere is a link like any other.
- **Chats**, with a count and "+". A line shows the chat's state, title, what it waits for, branch, agent or device, and time. A click opens the chat beside the task in the right panel, and that line stays marked, so the task is still in view. "+" offers New chat to work on this task first, then a search field and the recent chats to link. A chat started here is bound to the task (3.4).
- **Links**, with a count and "+". A line shows a pull or merge request (number, title, checks, host, state), a commit, an issue on a code host, a file with its device, or another task with its relation. "+" opens a field: a pasted address is recognized (section 6) and shown as what it is, such as "!87 fix: refresh the token after resume · GitLab merge request · acme/mobile · merged". The user picks the relation, "related" at first, and presses Link. The same panel offers picking a commit, a file, another task, or a chat. An address Kong cannot read, because no sign-in fits, is linked by its form and says so.
- **Timeline**. Changes are small lines ("stage changed from Plan to Build"); links that one author made within a minute are one line, and so are an agent's changes of one property within ten minutes. Three or more checks that passed one after another are one line with their number, which opens to all of them; a check that failed always has its own line. Where an agent wrote over a title or a description, **Put back** restores what stood there before; pointing at it shows that text. Comments are cards with their author; the user has their own picture there and wherever else the page shows them (`bots.md`). A long one, whoever wrote it, shows its first lines and fades out, with Show more under it; one that is only a little longer shows whole. Show less brings the top of the card back into view. What was opened stays open while Kong runs. A decision carries a Decision tag, and the user can mark any comment as one (section 2). Files of a comment are shown; adding some in the app is not built yet.
- **Comment box**, fixed at the bottom. While chats work on the task it says that they see a comment on their next turn: a comment wakes no chat. The page scrolls under it and fades out above it.

**Properties**, a card at the right: State, Now, Stage, Priority, Labels, Project, Device, Created, Updated.

- A click on a value opens its picker in place.
- **Now** is the activity. It cannot be changed, and pointing at it says why it has this value.
- **State** opens Close as: Completed, Not planned, and Duplicate. A closed task offers Open again.
- **Duplicate** asks for the other task: a field that finds it by title or number, with the recent tasks under it. Picking one closes this task as a duplicate and links the two with `duplicate_of`.
- **Stage** offers No stage and the project's stages.
- **Priority** offers No priority, Urgent, High, Medium, and Low. Three bars show it; Urgent has them in red.
- **Labels** opens a field that finds a label or makes a new one, and the labels in use, each with a box and the number of tasks that carry it.
- **Device** is the home. It opens the dialog of Move to another device (2.2): the connected computers, each with the short name the task will get there, and a line saying that the whole history and the attachments go along and that the old name still finds the task. A device out of reach is listed and cannot be picked.
- When the right panel is open and the page is narrow, the card becomes a row of chips under the title.

**Notices**, at the top of the main column:

- **A linked request was merged**: "PR #412 was merged. Close this task as completed?" with Close task and Not now. Kong never closes it by itself (4.3).
- **A run of a Workflow came to its end**: "The Workflow “Development” is finished. Is this task done?" with the same two answers.
- **A closed task whose chats went on changing files** offers to be opened again.
- **The home is out of reach**: "dev-remote cannot be reached. This is what was seen 2 hours ago. It can be changed once the device is connected." Nothing on the page can be changed, and the comment box says the same instead of taking text (section 7).

### 10.6 In a chat

- **The chip** stands next to the chat's title. It shows the short name of the task the chat works on, or No task in a quiet outline, with a dot when the chat changed files. In a new chat, which has no header yet, it stands in the row under the message box. A right click opens its menu.
- **A chat with a task**: a click on the chip opens the task as a tab in the right panel, beside the chat. It is the task page in a narrow form, and the line of this chat is marked "this chat". The chat's details panel gets a Task section with the title, short name, and stage.
- **A chat with several tasks**: the chip shows the task the chat works on now and how many more there are ("+1"). The Task section lists them all: the current one is marked as worked on now, the others show when the chat worked on them. "+" in the section links another.
- **What an agent did to a task** shows in the chat as a step with Open task, and with Undo where it made a link.
- **A hive** has the same chip and a Works on section in its details.
- **A task's name in what is said** is a link to the task, in the words of an agent, of the user, and of a hive, and in the texts of a task: as an agent writes it, with the address behind it, and as plain text or code when it is a full name, `T-128 · dev-remote`, that exactly one task has. A number alone stays text. A click opens the task as a tab beside the chat, and on the Tasks page it turns the page to it; on a phone it is the next screen. Resting on it shows the title, the name, and the stage, never the address. A right click offers Open task and Copy name. It is a link only while the task is there: where an agent writes a link to a task that Kong does not know, or that was deleted, only its words show, and they become a link once the task is known. A task of a computer that is away is known from when it was last seen.
- **A chat without a task**: a click on the chip opens a picker with a field that finds a task or takes the title of a new one, the open tasks of the chat's project, New task, and Link automatically.
- **Link automatically** (3.4) opens a tab in the right panel:
  - what was read: "3 turns, 4 changed files, and 2 commits of this chat";
  - one card for each stretch of the chat: its turns, a name for the stretch, how sure Kong is, the task (a picker), the relation (a picker), the reason in one sentence, the commits of the stretch and the chats it started, each with a box, and the requests that follow those commits;
  - what the chat is linked to already, in a line of its own;
  - the turns of a card can be changed, a card can be removed, and Add another link adds one by hand;
  - at the bottom: which task later turns count for, Reject, and Accept and link.
  - The tab reads the chat only when the user presses the button, never by itself. Nothing is linked before Accept, and one step undoes the whole acceptance.

### 10.7 Phone and iPad

- **Tasks tab**: the title, a switch for Open, All, and Closed, and the tasks in the same groups. A task is a card of two lines: mark, title, time; then number, where it stands, agents. The round "+" makes a task and asks which computer keeps it, with the last one used first (2.1).
- **A task** is a screen of its own with a back arrow. Its properties are chips under the title. Description, check boxes, the Workflow part with a lower map, chats, links, and timeline follow in one column, with the comment box at the bottom. A tap on a chat opens the chat. A tap on the map opens the run as a screen of the Workflow page, which names the task at its top; going back from there leads to the task ([workflows.md](workflows.md) 17.3).
- **Filters** are the same. The filter button in the search field opens them as a sheet: one row for each property with what is set, Clear, and a button that says how many tasks will show.
- **A new task** is a sheet: Cancel and Create at the top, the computer that will keep the task, the title, the description, the same small pickers, and Work it out in a chat and Hand over to a Workflow, which open the chat full screen with the task one step back.
- The phone has the list only; the board is for desktop and iPad.
- **iPad, wide**: the desktop page, with the section column.
- **iPad, tall**, and any narrow desktop window: the page takes the whole width, and the section column opens from the button that opens the sidebar today. A row keeps its chips and gives up the quiet line first. The task page shows its properties as chips under the title.

### 10.8 Marks and words

| Activity | Colour |
| --- | --- |
| Waiting for you | Amber |
| Working | Blue |
| Blocked | Red |
| In review | Violet |
| Stopped | Grey |
| Not started | Grey, dashed ring |

- **The ring's fill is the stage**: empty with no stage, then one more part for each stage of the project's list.
- **Closed**: a green disc with a check for Completed, a grey crossed ring for Not planned, a grey ring with a stroke for Duplicate.
- Colours come from Kong's palette; no colour is used for anything else on this page.

| English | Chinese |
| --- | --- |
| Tasks | 任务 |
| Open, All, Closed | 未关闭、全部、已关闭 |
| Waiting for you, Working, Blocked | 等你处理、进行中、被挡住 |
| In review, Stopped, Not started | 评审中、停住了、未开始 |
| Plan, Build, Test, Deploy, No stage | 方案、实现、测试、部署、无阶段 |
| Completed, Not planned, Duplicate | 已完成、不做了、重复 |
| No task | 未关联任务 |
| Link automatically | 自动关联 |
| Decision | 决定 |

### 10.9 Keyboard

| Where | Key | Does |
| --- | --- | --- |
| List and board | Up and Down, or J and K | Move to the next or the previous task |
| | Return | Open the task |
| | X | Pick the task, or let it go; Shift with Up or Down picks a run of tasks |
| | Escape | Let the picked tasks go, end the search, or go back from a task |
| | Command and F, or / | Search |
| | F | Filter |
| | C | New task |
| | S, P, L | Stage, priority, or labels of the task, or of the picked tasks |
| | Command and C | Copy the name |
| | Command and Delete | Delete |
| A picker | The number next to an entry | Pick that entry |
| Task page | J and K | The next or the previous task of the list |
| Comment box, new-task dialog | Command and Return | Send the comment, or create the task |

- Keys without Command work only while no text field has the focus.
- Keys with Command are actions in Kong's shortcut list, so the user can record other keys for them. None takes a key Kong uses already: Command and F is Kong's Find, which on this page is the search.
- Show Tasks is an action in the command palette and in the shortcut list, with no key of its own at first.

## 11. Implementation plan

| Group | What | Checks |
| --- | --- | --- |
| 1. Tasks | 2 (without 2.2's moving), 9.1, 9.2 | The same records always give the same task; a refused record is never stored; a deleted task comes back whole |
| 2. Links | 3, 4.1 | Every resource kind is found from both sides; each activity rule, in order; a link outlives its resource |
| 3. Devices | 7, 2.2 | With devices dropping out at random, a change is applied once or refused, never lost silently or applied twice |
| 4. Sessions | 5, 3.4 for sessions, 4.2, the tool, CLI | A chat without a task gets no added context and no model call; an analysis stores nothing before the user accepts it, and its acceptance is undone whole; a session learns each decision once; forks and handoffs carry the task on; an undone link leaves nothing behind; evidence matches the commands that ran |
| 5. Code | 3.4 for code, 6 | Two sessions in one folder and one commit with the work of both; amend, rebase, and squash; recorded `gh` and `glab` answers for both hosts, a company's own address, several remotes, signed out, and unreachable |
| 6. Interface | 10, once the user approved it | Real renders of every screen and state in 10, on desktop and phone, light and dark; each interaction in 10 driven in the running app |
| 7. Other features | 8 | A schedule, a hive, and a Bot each create a task and report to it |

Tests never start live agents or contact a code host.

## 12. Invariants

- **One home, one writer** for every task.
- **Activity is worked out**, never set by hand or by an agent.
- **Only the user closes a task**, or a rule the user set on one request.
- **A session works on one task at a time**, so its results have one place to go.
- **Kong does not guess links in the background**: a link comes from a fact, from the user's request, or from a proposal the user accepted.
- **Every link Kong makes or proposes says why**, and a link can be undone in one step.
- **Links never own**: removing a task or a link changes no resource.
- **Reading a code host changes nothing there.**

## 13. Not included

- Kong picking tasks to work on by itself, assignees, and splitting a task among sessions. Work on a task without the user in every step is a Workflow the user handed it to (section 8), designed in [workflows.md](workflows.md).
- Copies of a task on several devices, a central server, and merging of offline edits.
- Two-way sync with issues on GitHub or GitLab, and hosts other than these two.
- Sorting old chats into tasks.
- Sprints, estimates, nested tasks, and other people as assignees.
- Any rule for one particular device. What devices may do on each other is in [devices.md](devices.md).

## 14. Decisions

Made by the user on 2026-12-24:

- A task is like an issue and links code, pull requests, sessions, and Kong's other resources.
- GitHub and GitLab are both supported and recognized automatically.
- Each device keeps the tasks created on it; tasks link resources across devices, and a session is one of those resources.
- No device gets special treatment for data separation.
- A task is named by a number and its device's name, `T-128 · dev-remote`; long IDs stay out of sight.
- How far a task has come is a property of its own, the stage, apart from its state: Plan, Build, Test, Deploy by default.
- A session may be linked to many tasks and works on one at a time.
- Old chats are not sorted; one set of rules links sessions and code from their context.
- The user can ask a session's agent to make links, and the agent has the tools to do it by itself.
- A button analyzes a session's whole context and shows proposed links, which the user edits and then accepts or rejects.
- Kong does not guess a session's task in the background: linking is the user's step, by asking the agent or with the button.

- A merged pull or merge request does not close a task: Kong only asks the user to confirm (4.3).
- Issues on GitHub and GitLab are linked, not synced both ways (6.3).
- Tasks is a page of its own with its own design and its own way of use, not the layout of the chat list (10.1).
- The Tasks page takes Linear as its model. The user saw the list, the board, and the task page drawn that way and confirmed the direction (section 10).
- The board's columns are stages, not activities, and dragging a card changes its stage (10.3).
- The home of a new task can be changed in the dialog; it starts as the device the user is on (10.4).
- The phone has the list and no board (10.7).
- A new task is worked out in a chat bound to it, and the agent keeps the task's title, description, and other properties up to date during the talk. This replaces a button that wrote the description once (section 5, 10.4).
- A comment wakes no chat: the chats that work on the task see it on their next turn (10.5).

Made by the user on 2026-12-25 and 2026-12-26 with the design of Workflow ([workflows.md](workflows.md) 14.1):

- A task is handed to a Workflow only when the user presses or says so; Kong picks no work by itself (section 8).
- A large task is not split by Kong: the session in charge decides whether to open a hive.

Proposed here, and not objected to:

- Commits and requests are linked through the change ledger (3.4).

## 15. State on 2026-12-24

Written, with automated tests for each group: records and rules, links and activity, two computers with one dropping out, sessions, code in one folder by two chats with amend, rebase, and squash, both code hosts from recorded answers, and a schedule, a hive, and a Bot that work on a task. The pages were looked at as real renders on desktop, phone, and iPad, in light and dark.

Tried with a real Codex chat on an isolated server: a task made from one rough line got its title, description, and stage in the first turn, and its check boxes and priority from the answer in the second, without being asked for it. What the user added to the description while a turn ran was kept, a priority the user set stayed, and a closed task was left alone.

Not tried yet:

- Between two real computers, and on a real phone. One Mac runs it since 2026-12-24.
- GitLab with a real sign-in, and the analysis through Codex's own sampler with a real chat.
- The keys that the macOS Edit menu has as well: Command and C, Command and Delete.
- Pull to refresh and large text on a real phone.

Added on 2026-12-27: a task is handed to a Workflow from its page, shows the run there, and takes its answers (section 8, 10.5). Automated tests cover the computer's side without a real agent, the page with a stand-in for the part, the part itself, and the whole app on desktop and at the size of a phone; the pages were looked at as real renders. On 2026-12-29 four tasks were done by Workflows with real Codex sessions ([workflows.md](workflows.md) 17.4). Not tried: between two computers, and on a real phone.
