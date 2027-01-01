# A Hive That Is Led: One Lead Owns a Job Until It Is Done

- **Status**: Proposal (2026-12-31). The user confirmed the direction the same day ("That's what I mean") and asked for the complete plan. Building is not approved, and nothing is built. Section 14 lists what the user has to decide.
- **Domain**: Who thinks about a hive's job as a whole, how its parts get a chat of their own, how the job keeps moving for days without the user, and what may take the user's attention.
- **Product link**: [PRODUCT.md](../../PRODUCT.md) section 1 ("so your attention stays truly free", "drives it forward autonomously") and problem 2 (manual orchestration).
- **Changes**: [hive.md](hive.md), which describes what is built today. Section 12 says what it replaces there and what goes.
- **Related Specs**: [tasks.md](tasks.md), [workflows.md](workflows.md), [scheduling-and-sessions.md](scheduling-and-sessions.md), [worktrees.md](worktrees.md), [agents.md](agents.md) (proposal), [session-list.md](session-list.md) (where the workers' chats are found)

## 1. Why

The user on 2026-12-31: "our hive mechanism feels really unintelligent", and "I hope the Hive owner can help me continuously push my tasks forward, continuously monitor my task progress, and free up my attention."

### 1.1 What the code does today

| Finding | Where |
| --- | --- |
| Nobody judges after the split. Of the 18 places that wake a member, none tells the lead that a part finished, failed, or conflicted. Only a hive with a Goal wakes it, once, at the end | `wakeLocked` in `internal/agentsvc/sched/room` |
| A finished part is final. No agent can accept it, send it back, cancel it, or give it to another | `applyTask` in `task_rules.go` |
| Members are chats fixed at the start. Every later part goes into the same few chats | `startMembers`, `organizeLocked` |
| A free part goes to the first idle member of the list, and the lead stands first | `organizer.go` |
| The final review goes to whoever did the fewest parts, not to who knows what was wanted | `reviewerLocked` in `review.go` |
| The hive stops for the user after 60 wakes, however well it goes | `maxRounds` |

### 1.2 What real hives did

Three hives of December 2026, read from their records and the logs of their agents:

- **Three members, 8 minutes.** Two crashed at the start. The user gave one of them a working agent, and Kong refused it work five more times. One of three parts was done when the user stopped it. They gave the same words to one ordinary chat 7 seconds later.
- **Two members.** Both chats ran out of room within about 13 minutes, one of them while it wrote the final report. The review found and corrected a wrong number.
- **Three members, over two hours.** The lead did 8 parts itself and ran out of room 4 times. The member that mostly checked kept finding real bugs in the work of the others.

### 1.3 What others found

- **Cursor** ([January](https://cursor.com/blog/scaling-agents) and [February 2026](https://cursor.com/blog/self-driving-codebases)): equal agents with a shared list took small, safe changes, and nobody owned the whole. A lead that planned, worked, merged, and judged was overwhelmed, did work itself, and claimed to be done too early. What held: a lead that writes no code, workers that know only their part and work in their own copy, and a handoff with concerns and findings that wakes the lead. A separate gate that all work had to pass became a bottleneck.
- **Anthropic** ([March 2026](https://www.anthropic.com/engineering/harness-design-long-running-apps)): agents praise their own work, so another one has to judge it, and what "done" means is agreed before the work begins.
- **Multica** (read at commit `f49c6daa9`): a new issue gets a new session, and the same issue goes on in its own. Its lead is woken with the user's request and told to check for itself. Its weak spot: the lead has to remember to set its own wake-up, and a crashed worker does not wake it.

## 2. Principles

1. **The lead owns the job until it is over.** Not until its turn ends, and not until the first round of work is done.
2. **Kong watches, the lead judges.** Whatever a fact can settle costs no model. Whatever needs judgement goes to one agent that knows what was wanted.
3. **A job is never at rest without a reason.** When nothing works on it, what it waits for is on record. Kong sees to that and does not count on the lead to remember.
4. **Once a job is split, the lead does no part itself**, so it is free for the user and its chat stays short.
5. **A part gets a chat of its own**, which starts empty and keeps the part until it is accepted.
6. **Whoever did a part does not have the last word on it.**
7. **The user is asked only what only they can settle**, once, with a recommendation, while everything else goes on.
8. **No limit on time or rounds.** A job stops for lack of progress, never for having run long.

## 3. The parts of a hive

| | Is | Does | Does not |
| --- | --- | --- | --- |
| **Lead** | The chat the user is in | Plans, judges, answers, reports | Change files or do a part, once the job is split |
| **Worker** | A fresh chat for one part | Does the part and hands it in | See the whole plan, talk to the user |
| **Checker** | A fresh chat that did none of the work, and whose changes never count | Tries to show that a result does not hold | Repair it |
| **Kong** | Code, no model | Starts and ends chats, makes copies, merges, records checks, watches, retries | Judge what needs understanding |

**The agents a hive may use** replace its fixed members. The user picks agents on computers in the row of the message box, as today. The lead uses each as often as the job needs, and picks for a part by what the user said about them, what the agent and its computer can do, and how it did earlier in this job. The list is also the user's word that Kong may change to another of them when one cannot go on.

**One chat or several.** The first thing the lead settles is whether the job splits at all. A second agent is worth its cost only where two things can go on side by side.

- **It does not split**: the lead's own chat does the job as its only part, with "done when" like any other, and a checker looks at it in the end. Everything of section 6 holds for it too.
- **It splits**: others do all the parts, and the lead none.
- **It turns out larger than thought**: what the lead has so far is committed to the hive's branch, it lets go of the work, and the rest becomes parts. The two are never mixed.

**How this is held to**, by Kong and not by asking the agent:

- With own copies, the lead of a split job and every checker look at a copy of the hive's branch that is only for looking and trying. Nothing from it is ever merged, so a file changed there changes nothing. They can run tests in it, which a read-only mode would forbid.
- In a shared folder Kong records which chat changed which file, as today. A file the lead or a checker changed there is named to the final checker as work nobody handed in.

## 4. A part

### 4.1 What it says

| Field | Meaning |
| --- | --- |
| Title | At most four words, for the user |
| What to do | Everything the worker needs, since it starts empty |
| **Done when** | One to seven points, each with what shows it: a check, a file, a picture, or what a checker looks at. A part without one is refused |
| Needs | Parts that have to be accepted first |
| Agent | One of the hive's, or left to Kong |
| Changes | In a shared folder only, as today |
| Check first | A checker looks at it before the lead does. For parts where a mistake is costly |

**When to split.** Only into parts that can each be checked without the others, and that touch different files or need another agent or computer. Never by layer, such as one for the server and one for the screen of the same feature. The lead is told this in two sentences. Kong shows it the parts whose files overlap.

### 4.2 Its life

| State | Next |
| --- | --- |
| **Waiting** | Its needs are accepted and there is a place: Kong starts a chat |
| **Working** | It hands in, asks, or cannot go on |
| **Handed in** | The lead accepts it, sends it back, or changes the plan |
| **Accepted** | Its work is merged, and what needs it may start |
| **Cancelled** | With the reason. Its work stays on its branch |

- **Handing in** names every point of "done when" with what shows it, what was done differently and why, what worries the worker, and what it found that others should know. Kong adds what it saw itself: the checks that ran and how they ended, and the files changed. Where the two differ, the lead is told so first.
- **Sent back** goes to the same chat, which knows the work and gets only what is missing.
- **A worker's chat ends with its part.** It moves to Archive and can still be opened and read. When a flaw shows up in an accepted part, the part opens again in that chat, or in a fresh one when that chat is nearly full.
- **A worker sees** the user's request in the lead's words, its part, and what the parts it needs left for it. It does not see the plan or the talk of the group.

### 4.3 Its files

- With own copies, every part has a branch and a copy of its own, made from the hive's branch when it starts.
- **Work is merged when it is accepted**, not when it is handed in as today. What was sent back never reaches the others.
- A merge that conflicts goes back to the worker with the files, without the lead. The lead hears of it when it failed twice.
- In a shared folder a part is accepted where it stands, and two parts that change the same files never run at once, as today.

## 5. The lead's moments

### 5.1 When it is woken

| Moment | What the lead decides |
| --- | --- |
| The job begins | The parts, what "done" means for each, and who does it |
| A part is handed in | Accept, send back, or change the plan because of what was found |
| The same check fails twice, or two rounds bring no progress (6.3) | Another way, another agent, or a smaller part |
| A worker asks | Answers when the user's words settle it, otherwise asks the user |
| A part cannot go on, and no other agent could take it | What to do without it |
| Something it waits for came, or is overdue | What follows from it |
| The user writes | Answers, and changes what has to change |
| Every part is accepted and checked | Whether it is what the user asked for |

News that comes within a few seconds, or while the lead is in a turn, makes one wake.

### 5.2 What it is given

At most 4 KiB, put together when the wake is delivered, so it is never out of date:

- the user's request, word for word, and what they decided since;
- the plan, one line for each part with its state;
- the news in full, not its first line;
- what the job waits for.

It is told to look for itself before it accepts. It can read a part's changes, its checks, and its chat.

**Everything the lead needs is on record**, not only in its chat. So a lead whose chat was shortened, that changed to another agent, or that a restart cut off goes on with the same picture.

### 5.3 What it can do

Accept, send back with what is missing, add, change, or cancel a part, correct a worker in its running turn, stop one, give a part to another agent, name what the job waits for, ask the user, and report. Approvals and questions of its workers come to it, as those of any chat it started ([scheduling-and-sessions.md](scheduling-and-sessions.md)).

It cannot take a part of a split job, answer for the user, or do what reaches others without the user's yes (7.2).

### 5.4 When it does not decide

- A turn of the lead has to settle every part that was handed in. If one is left open, Kong asks once more.
- **The others never wait for it.** Parts that do not need the open one go on.
- When it leaves one open twice, or cannot go on for 10 minutes, a part whose checks all hold counts as accepted and is marked **not looked at**. The final check begins with those. A part whose checks do not hold goes back to its worker.
- **A lead at its limit or signed out**: the chat goes on with another agent of the hive's list, and one gray line says so. With none left, the job waits for the reset time, or for the user.

## 6. Keeping it moving

### 6.1 Never at rest without a reason

Whenever something in the job ends, Kong looks, at no model cost: is a chat of this job working, about to start, or waiting for the lead? If not, the job has to be waiting for one of these:

| It waits for | Goes on when |
| --- | --- |
| **A fact**: the checks of a pull request, its review or merge, a build, a page, a file, another session or task | It is true, or turned out the other way |
| **A time** | It has come |
| **The user** | They answered |
| **An agent's limit**, or **a computer that is away** | It is back, or another one takes the part |

These are the senses Workflows and Bots already have ([workflows.md](workflows.md) 3.4). Kong looks at them, not a model.

**If it waits for nothing, that is a fault and not a rest.** Kong wakes the lead with "Nothing works on this and it waits for nothing: what is next?" If its turn ends the same way, another agent of the list takes the lead's turn once with the same picture. After that the user is told in one sentence what stands still.

A fact the lead waits for has a time by which it expected it. When that passes, the lead is woken to look, and not the user.

### 6.2 When something breaks

| What | Kong does, before anybody is asked |
| --- | --- |
| The connection to the model drops | Tries again in the same chat, up to three times |
| An agent does not start, is signed out, or fails twice | Gives the part to another agent of the list, with the work so far |
| An agent reaches its limit | Another agent of the list, or waits for the reset time when there is none |
| A computer goes away | Waits 30 minutes, then starts the part elsewhere from the last work Kong has |
| A worker ends its turn without handing in | Asks it to go on, twice. Then a fresh chat takes the part |
| Kong or the computer restarts | Goes on where it stood. Every step has an ID, so none is done twice |

An agent that failed is tried again for the next part once Kong's cheap look says it is ready. An agent the user repaired or changed is ready at once.

### 6.3 Progress instead of a limit

The rule of Workflows ([workflows.md](workflows.md) 6.2) replaces the pause after 60 wakes. There is progress when the job stands where it has not stood before: a point more is met, a failure is gone, a part is accepted. Without progress in two rounds of a part, a fresh chat on another agent gets it with what was tried. If that brings none, the lead finds another way. If the new way brings none, the user is asked, with what holds, what does not, and what was tried.

### 6.4 After the work is done

A result is not the end of a job. Once the parts are accepted, a checker looks at the whole, and the lead compares it with the user's request and reports. Then the lead stays:

- The user says what is still wrong: that becomes new parts.
- The work became a pull or merge request: Kong watches its checks and its review. A failed check or a remark wakes the lead, which has it repaired.
- It is merged, and the task has no open point: Kong asks the user whether the task is done, as today ([tasks.md](tasks.md) 4.3).

**The job is over** when the user says so, closes the task, or ends the hive. A lead that only waits costs nothing.

## 7. The user's attention

### 7.1 What reaches them

| Reaches the user | How |
| --- | --- |
| A question only they can settle | A message with answers to press, and a notification |
| A yes for something that reaches others | The same |
| The result | A message with what they have now, what proves it, and what is still open, and a notification |
| Work that stands still and that nobody in the hive could free | One sentence, and a notification |

**Nothing else interrupts.** Parts that start, end, fail, or change hands are gray lines for whoever looks.

- **Questions are gathered.** The lead asks what it can foresee at the start, and later sends what came up together, with the answer it would pick and why. Everything that does not depend on the answer goes on.
- **No answer is not a yes.** A choice that can be taken back may be made by the lead when the job would otherwise stand still for an hour. It says so in the report. Anything else waits without an end, and shows under **Waiting for you**. It does not ask twice.

### 7.2 What needs a yes

Merging into the user's branch, pushing, deploying, sending, spending, and deleting for good, as decided for Workflows on 2026-12-26. The user can give a yes ahead for one job, such as "open the request, and merge it when it is green". Kong keeps their words and checks them before the step. An agent cannot give one.

### 7.3 Seeing how it goes without asking

- **One line** on the hive, its task, and its row in the sidebar, worked out by Kong: what is being done, what it waits for, and whether something is needed from the user. For example "2 of 5 done · waits for the build · nothing needed from you".
- **Since you looked**: the first time the user opens the job after being away, one short message says what changed, from the records and without a model.
- **Asking the lead** "how is it going?" gets an answer at once, since it does no part itself.

## 8. Several tasks at once

- **A task is handed to a hive** from its page, its menu, or in words, as it can be handed to a Workflow today. Several can be picked in the list and handed over together. Each gets a lead of its own, in its own chat and on its own branch.
- **They take turns by themselves.** What does not fit now waits in the order of the tasks' priority, then their age. So the user can hand over ten tasks and leave.
- **The list of tasks is the overview.** It already groups them by Waiting for you, Working, In review, Blocked, and Stopped. A task a lead owns can no longer be Stopped: it works, or it says what it waits for. A task nobody owns shows **Hand over** in the group Stopped.
- **A Bot** can tell about all of them and pass on answers in the user's own words, as it does for Workflows. There is no lead above the leads.
- **Kong picks no task by itself.** That stays as the user decided on 2026-12-26.

**A hive or a Workflow?** A Workflow when the way is known and the same each time. A hive when the way has to be found. A node of a Workflow can still be done by a hive.

## 9. How many at once

- At most **4 workers at a time on one computer**, over all hives, and none new while the system is short of memory. The number is a guess and is set by measuring (section 13). The user can change it.
- A part goes to the computer its agent is on. When that one is full and the list has the same agent on another computer that is free, it goes there.
- The lead's turns and the user's own messages take no place and never wait for one.
- When the gate of [agents.md](agents.md) 7 exists, it does this for all work.

## 10. How it looks and is used

The group chat stays: one conversation, this chat leads, no panels. What is new goes in a message, a gray line, or behind the ring. Pictures from Kong's real screens are in `/Users/dev/hive-review/owner` on the user's Mac, outside the repository.

### 10.1 Three distances

| The user | Sees |
| --- | --- |
| **Passes by** (sidebar, phone, task list, notification) | One line: how far it is, what it waits for, or in the accent color what it needs from them |
| **Talks** (the conversation) | The plan, what was handed in, questions, the result |
| **Looks closely** (the ring, then a worker's chat) | Every part with its points and what showed them, then every step |

Each leads to the next with one press. Nobody has to go closer than they want.

### 10.2 On the way

- **Starting** is the message box, as today. The first in the row leads and has a character. The others are agents it may use, shown by their logo and computer, since they are no persons yet. **Until done** is gone: every hive goes on until it is done.
- **What is allowed ahead** is said in words in the message, not set with a switch. The lead's plan repeats it, with **Take back**.
- **The plan** is a message with the parts, what "done" means for each, and who does it. Its marks move along. A press on a part opens it behind the ring. It is changed by saying so.
- **What is handed in** is one message of the worker. When the lead accepts it, that is three words at its foot and no message of its own. Only what was sent back is a message of the lead, since it says something new.
- **A question** is a message of the lead with answers to press, the recommended one first and marked. Under it stands what goes on meanwhile. Several questions stand in one message.
- **At rest** the last line says what the job waits for and for how long. Nothing moves.
- **Coming back** after more than an hour: the chat opens at its end, with the result or the question. The last line sums up what happened meanwhile, with **Show from there**. It goes when the user writes.
- **The result** lists the points of the job with what showed them, who checked, and **View changes** and **Close task**. Without a yes ahead, **Merge** stands there too.
- **Behind the ring** are **Parts** and **Agents it may use**. They are called parts because a hive now works on a task. An open part offers **Stop**, **Give to another agent**, and **Open full chat**.

### 10.3 Stepping in

- **A plain message** goes to the lead, which is always free to answer. `@name` still reaches a worker directly, and the lead gets the same words, so its picture stays whole.
- **Pause** stops everybody at once, as today.
- Agents are added and removed at any time, in the message box or behind the ring.

### 10.4 Phone and several tasks

- **Phone**: the same conversation. A notification for a question carries its answers, so it can be answered without opening Kong.
- **Tasks**: **Hand over** on a task, and on several picked in the list. Each row then shows the one line of its hive.

**Each on their own** stays: every agent of the row gets the same question in a fresh chat, and the lead writes the conclusion.

Every state is agreed with the user from real renders before the interface is built. Still to be drawn: handing over several tasks, a notification with answers, a job that stands still, and dark mode.

## 11. Data and tools

- **Records** (`room_records`): a part gets `done_when` and `check_first`. New actions of a part are `hand_in`, `accept`, `return`, `change`, and `cancel`. `take`, `give`, and `drop` go. A `member` record names the part its chat was started for. New kinds are `wait` (what the job waits for, and until when it expected it) and `yes` (what the user allowed ahead, in their words).
- **The rules** refuse a part without "done when", a lead that takes a part, an acceptance by the one that did the work, and a rest without a reason.
- **Tools**: `room_plan` for the lead (add, change, cancel, accept, return, correct, stop, wait), `room_part` for a worker (step, hand in, ask, stuck) and for a checker (verdict), and `room_read` for both. `room_say` stays for the lead and for the user's words to a worker. `room_task` and `room_invite` go. `room_open` names agents the hive may use, not members.
- **Code**: the rules, the starting of chats, the waiting, and the lead's brief are files of their own in `internal/agentsvc/sched/room`.
- **What is there already and is used**, so that Kong has one of each:

  | For | Used |
  | --- | --- |
  | Starting a chat for a part, here or on another computer | `StartRoomMember`, `StartRoomMemberOn` |
  | Copies, merging, what changed | `room_copies.go`, and the same worktree calls as Workflows |
  | Telling progress from standing still | `Sign` and `Digest` in `internal/agentsvc/flow/progress.go`, moved to a package both use |
  | Waiting for a request, a page, a file, a session, a time | the loop in `internal/agentsvc/flow_senses.go`, which Bots share today |
  | Popups of the workers | `internal/agentsvc/lead.go` |
  | Checks that ran, and how they ended | `evidence.go` |

- **Computers with an older Kong** cannot hold a worker. The row says so beside the agent, as it does today for a computer that lacks something.
- **Hives from before**: finished and ended ones open and read as they were. One that is at work when Kong updates ends with a message, and its work stays on its branch.

## 12. What it replaces

In [hive.md](hive.md), in the change that builds each group:

| Today | Becomes |
| --- | --- |
| "It gets no say over the others", "There is no boss agent whose stall stops everybody" (1.1, 2.1, 3) | The lead judges. Its stall stops nobody (5.4) |
| "Members take work themselves", offers, passing on, giving once (4.4) | Kong starts a chat for a part that is ready |
| Members fixed at the start, `room_invite` (4.1) | Agents the hive may use |
| Merging at the end of a part (4.5) | Merging at its acceptance |
| The review by the member with the fewest parts (4.6) | A checker that did none of them, then the lead |
| The pause after 60 wakes (4.8) | Progress (6.3) |
| Finished once reviewed (4.6), and a Goal for going on (4.11) | The lead goes on until the job is over. **Until done** leaves the message box |
| The stand-in, trouble, and being stuck (4.3) | Another agent for the part, or for the lead's chat |

In [tasks.md](tasks.md) 13, "splitting a task among sessions" is no longer left out: a hive does it.

**Kept as it is**: hives a Bot opens, whose lead is a chat Kong starts, recorded checks, own copies and the merge without a checkout, the shared folder, members' chats on other computers, asks between ordinary chats, the user stopping everything with one press, and a hive on a node of a Workflow.

**Deleted**: the offers, passes, and reminders of `organizer.go`, `reviewerLocked`, `maxRounds`, `secondLookLocked` as a wake between members, `Trouble` and `Stuck` with their rules, `goal.go` of rooms, their strings, and their tests.

## 13. Built and proven

| Group | What | Holds when |
| --- | --- | --- |
| 1. Rules | Parts, handing in, judging, waiting, a yes ahead | The same records always give the same hive. In random runs no job is ever at rest without a reason |
| 2. Fresh chats | Starting, copies, places, ending, and 6.2 | Whatever is made to crash, every part ends accepted, cancelled, or as a question |
| 3. The lead | Its moments, its brief, its tools, and 5.4 | A lead that never answers stops no part that does not need it |
| 4. Going on | Senses shared with Workflows, progress, after the work is done | A request whose check fails is repaired and reported without a word of the user |
| 5. Attention | Questions gathered, yes ahead, the one line, since you looked | In a run of a day, the user hears only of the four things of 7.1 |
| 6. Tasks | Handing over one or several, their order | Ten tasks handed over together all end in Waiting for you or In review |
| 7. Interface | After the renders are agreed. They are made first, while groups 1 to 4 are built | Checked in the running app on the Mac, and on a real iPhone |

Groups 1 to 3 land together with the deletions of section 12, so no release holds both kinds of hive. Nothing is released before the comparison below.

**Size of it** (2026-12-31): the package of hives is 11,500 lines with its tests, the interface 7,800. `organizer.go`, `review.go`, and `goal.go` (993 lines) are written anew or go. `state.go` and `task_rules.go` (1,069) change deeply. Copies, other computers, Bots, and storage stay for the most part.

**What could go wrong**

| Risk | What is done about it |
| --- | --- |
| The lead judges badly, or waves everything through | The checker comes in fresh and starts with what was not looked at. The comparison counts wrong results, not only finished ones |
| More chats cost more | One chat where the job does not split. Tokens are part of the comparison |
| The lead is slow and holds the others up | Only parts that need the open one wait for it (5.4) |
| The computer gets slow | Places (section 9), and none new when memory is short |
| Agents keep trying without getting anywhere | The progress rule (6.3) |
| It asks too often after all | Measured in the run of a day (group 5): every message to the user is held against 7.1 |

**Before and after.** The three jobs of 1.2 are rebuilt as jobs in a test project and run on today's hive, on the new one, and in one ordinary chat, with Codex, three times each. Measured: how often the user had to act, how long nothing happened although something could have, parts accepted, chats that ran out of room, time, and tokens. The new hive has to beat today's on the first four. Where one ordinary chat does as well for less, the lead has to learn not to split, and 3 is changed until it does.

**What it costs.** Every worker reads into the project anew, and the lead has a short turn for each bundle of news. In return no chat carries the whole job through every step. Which weighs more is measured and not assumed.

## 14. For the user to decide

1. **Does the lead begin at once, or wait for a yes to its plan?** Proposed: it begins at once and shows the plan, which can be changed at any time. All work is in copies, and nothing reaches the user's branch without a yes. It waits only when it has a question whose answer changes the plan. A Workflow waits for the yes, as decided on 2026-12-26. That could hold here too, at the price of one more thing to look at for every job.
2. **Is this to be built?**

The refusal of a repaired member (1.2) goes with `Trouble`, so it needs a repair of its own only if this is not built.

Settled here and open to change: 4 workers at a time (9), 10 minutes without a lead (5.4), an hour before the lead makes a choice that can be taken back (7.1), and merging at acceptance (4.3).

## 15. Not included

- A lead above the leads, and workers that lead workers of their own. A part that is too large goes back to the lead.
- Kong picking tasks by itself.
- Learning from job to job which agent does what best. Within one job the lead sees it.
- Friends' devices and other people's agents.
