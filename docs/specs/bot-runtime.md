# Bot Runtime: One Who Talks, Helpers Who Work, Nothing Read Twice

- **Status**: Proposal (2026-12-26), not approved, nothing built. Section 15 lists what the user has to decide.
- **Domain**: Everything that starts a model for a Bot: what it is given, what it may read, what comes back, and what it may cost.
- **Replaces when approved**: [bots.md](bots.md) 6.1 (how a Bot is told things), 8.1 (where a routine runs), 8.4, 8.5 (how a check-in learns the news), 8.7; [bot-companion.md](bot-companion.md) 3 and 4.1. Character, mood, diary, trips, memory, cards, apps, the browser, and notifications stay as they are.
- **Related Specs**: [agents.md](agents.md), [scheduling-and-sessions.md](scheduling-and-sessions.md), [hive.md](hive.md)

## 1. What is wrong today

Read in the code and measured on the user's devices on 2026-12-25 and 2026-12-26. Tokens are input tokens; most are cached, which makes them cheaper, not free, and the model still has to get through them.

| Finding | Evidence |
| --- | --- |
| A Bot's chat is one engine conversation that never ends, and each step sends all of it again | The first Bot: 150,000 to 210,000 tokens a step, about 11 million a day for about 10 turns |
| Saying "Are you there?" is expensive and slow | 6 steps, 1.165 million tokens, 151 seconds |
| The Bot reads sessions in its own chat | 59% of all tool output the first Bot ever took in came from reading sessions |
| Its instructions contradict each other | `botBlockStayFree` says to hand long reading over; `botBlockPrimary` tells it to keep an eye on sessions with `session_list`, `session_read`, and `session_search` |
| Handing work over is a request, not a rule | Nothing stops a Bot that reads everything itself; after a minute it gets a reminder |
| Nothing remembers how far a Bot has read | `session_read` can start after a position, but Kong keeps no position for a Bot |
| Routines run in the chat | The second Bot: 284 runs in 24 hours, 1,524 steps, 254.6 million tokens |
| The free check before a routine exists but is optional, and the second Bot does not use it | Its schedule wakes the model every 5 minutes to run a script and find that nothing changed |
| Approval reviews are a hidden second cost | On the second Bot's computer the engine's reviewer read 174 million tokens in two days, about 121,000 a step, because its own conversations grow without end too |
| Kong forgets what it told the Bot when it restarts | `botTold` is only in memory, so the whole block is sent again: about 61,000 characters for the first Bot |
| The Bot reports what the user has already seen | Kong records when a session was read (`LastReadAt`, `AckedUnreadKey`), on every device, but neither the news (`diffBotSessions`, `triage`) nor the check-in looks at it. Only a request that was answered meanwhile is dropped (`newsIsOldLocked`) |
| It reports sessions while the user works on them | Every app reports whether somebody is at the computer (`agent.bots.presence`), but that only picks the device that shows a message. By then the model has run |
| Nobody sees any of this | No screen shows what a Bot used, or for what |

All of these have one cause: **the one who talks is also the one who works, in one conversation that keeps everything.** Rules in a prompt cannot fix that. The parts have to be separated, and Kong has to hold the separation.

## 2. Principles

1. **The talker cannot do heavy work.** It has no tool that could return much. This is a fact of its setup, not a request.
2. **Whoever works starts empty and is gone afterwards.** Only the answer stays.
3. **No change, no model.** Kong looks first, for free, whatever the source is.
4. **What was read once is not read again.** Kong keeps the place, not the Bot.
5. **Perceive first, then judge.** Every Bot sees what the user is doing, has seen, and has dealt with, from its first thought on and while it works, and judges with that. It is built in for all tasks; no routine describes it.
6. **One mechanism for all sources and all tasks.** No code, prompt, or test for one Bot, one service, or one routine.
7. **Every token has an owner the user can see.**

## 3. The parts

```
what happens                      who deals with it
-------------------------------   ------------------------------------------
the user writes                   talker
a routine is due, a source moved  Kong's check --nothing new--> end, no model
                                       |--something new--> helper
a check-in is due                 Kong gathers what is new --> talker
news from sessions, mail, apps    gathered with what the user did about it --> talker
what the user does                seen by whoever is thinking (section 7)
anything a Bot says unasked       decided by the one who found it; Kong delivers at the right moment
a helper ends                     Kong posts its answer in the chat; no model

talker --hands over--> helper --one answer--> chat
```

| Part | Task | Conversation | Tools | Model and effort |
| --- | --- | --- | --- | --- |
| **Talker** | Be the Bot: talk, decide, hand over, remember | Short, renewed by Kong (section 4) | A fixed short list, all with small answers (4.3) | The Bot's model, low effort |
| **Helper** | One task: look something up, or do something | New for each task | Everything the Bot may use, in the Bot's mode | The Bot's model and effort |
| **Clerk** | One small question: update a digest, save memories, mood, diary | None | None | The Bot's engine at low effort, as today. There is no separate small model: most of these questions name no model, so the engine's default answers. **Usage** counts them |
| **Kong** | Checks, places, limits, delivery, the count | None | None | No model |

## 4. The talker

### 4.1 What it is given

A conversation begins with this, in this order, so that the start stays the same and is cached:

| Part | Limit in tokens |
| --- | --- |
| Character, voice, and how a Bot works (one page of principles) | 3,000 |
| Descriptions of its tools | 4,000 |
| `USER.md`, `IDENTITY.md`, and the Bot's own rules | 3,000 |
| `MEMORY.md` and the memories that fit | 2,000 |
| **The desk**: what is under way, what waits for the user, promises, open offers, today's messages the Bot sent, routines by name | 1,500 |
| A summary of the last conversation, and its last 20 messages word for word | 2,500 |

At most 16,000 tokens. Kong writes the desk from its own records, without a model, so it is always true. Each message brings only what changed on the desk, the time, and the memories that fit it.

### 4.2 When it begins anew

Kong ends a conversation after 30 quiet minutes, or at 40,000 tokens once a turn is over, and starts the next one with the message that follows. The clerk writes the summary (at most 1,500 characters: what was talked about, what is open, the tone). The user sees one unbroken chat, as today.

- Everything ever said stays searchable. `recall` finds messages by words and dates and returns at most 4,000 characters.
- The engine's own shortening is set to 60,000 tokens as a safety net. In normal use it never runs.
- What the talker was told is kept in `kong.db`, so a restart of Kong sends nothing twice.

### 4.3 Its tools

Its tools for talking stay as today (reactions, stickers, voice, pictures, cards, offers), `work` (section 5), `recall`, `remember`, `routine`, `draft`, `say` (7.4), and `glance`.

`glance` answers a small question directly: today's calendar, a reminder, one contact, the state of a device, the last message of one session, one value of an app. An answer over 4,000 characters is not cut and not given to the talker. Kong keeps it as a file, and the talker gets its size and may hand it to a helper.

The talker has **no shell, no file access, no browser, no web search, no session reading, and no `kong_api`**. All of these are the helper's. The engine is started without them:

| Engine | How |
| --- | --- |
| Codex | `shell_tool`, `unified_exec`, `multi_agent`, `apps`, `plugins`, and web search off for the conversation; the user's own tool servers off |
| Claude | `--tools ""` with Kong's tools only |
| Others | They cannot leave out their own tools, so they can be a Bot's helpers but not its talker. The agent picker says so |

Tried on 2026-12-26 with the first Bot's model on the user's Mac (Codex 0.180.0): a conversation with a character, 300 lines of facts, and no tools took 12,442 tokens. First words came after 5 to 13 seconds at low effort (6 answers, median 8.5). At medium effort two of six answers took 18 and 63 seconds, hence low effort. It used no tool, and handed the look through yesterday's sessions over every time. Kong's own tools were not part of that trial.

### 4.4 Talking while things happen

- The talker's turns are short, because it has nothing long to do. A message that arrives during one goes into it.
- There is one voice. The small model that answers in the Bot's name beside a turn goes away, and so does the quick first answer that was written on 2026-12-26 and never installed. Both only hid that the talker was busy.
- Helpers never block the chat. Any number of messages can go back and forth while they work.

## 5. Helpers

### 5.1 The tool

`work` has the actions `start`, `tell`, `stop`, and `list`. `start` takes:

| Field | Meaning |
| --- | --- |
| `task` | What is wanted, in full sentences, with what "done" means |
| `about` | Optional: sessions, files, pages, or apps it is about, by reference and not by content |
| `answer` | `user` (default): Kong posts the answer as the Bot's message. `me`: the talker gets it, for when it has to combine or decide |
| `after` | Optional: other helpers whose answers it needs first |

It returns at once. The talker says in its own words that it is on it. Several can run side by side: up to 4 for each Bot and 8 on a computer; the rest wait their turn.

### 5.2 What a helper gets

The task, the message of the user it came from, the voice in 800 characters, the rules on what may be done without asking, the user's situation (section 7), the list of its sources with their places (section 6), and the names of the Bot's procedures (section 9). It does not get the chat. It can read a part of it when the task refers to something said there.

### 5.3 What comes back

An answer in the Bot's voice, as short as the question allows, with links to what it rests on. An answer to the talker is at most 4,000 characters; the rest stays in a file. The talker later knows of each answer by one line on its desk.

Nothing a helper read reaches the talker. When the user asks a follow-up, `tell` goes on in the same helper for 24 hours, which still knows what it read. After that a new one starts from the answer.

### 5.4 When it goes wrong

- Kong restarts: a helper goes on once from where it was, as today.
- It fails or is lost: Kong says so in the chat with the reason and **Try Again**.
- It needs the user: a card in the chat, as today.
- A computer does not answer: it waits. Kong never ends work because a computer is silent.

## 6. Only what is new

### 6.1 Places

Kong keeps for each reader (a Bot, or one of its routines) and each source how far it has read. A source is anything that can say what is newer than a mark:

| Kind of source | The mark |
| --- | --- |
| A list that grows: a session, a chat, a log, a mailbox | The last position or ID |
| Things that change: the session list, a calendar, tasks, a folder | The time of change and the version of each |
| Anything else: a page, a command, an app's tool | The text of the last look, compared line by line |

The third kind works for everything, so a source Kong has never heard of needs no code.

Reading tools give a helper what is new since the place, and say how much older there is: "12 new messages; 340 older ones, last read yesterday at 18:20". Older parts come only when asked for. The place moves when the helper's task ends well, not when it reads, so a failed task loses nothing.

### 6.2 Digests of sessions

Each session has a digest: what it is for, where it stands, what is open, in at most 600 characters, and the position it goes up to. The clerk writes the next one from the old one and only the new messages.

- It is written when somebody asks about the session or when news from it is sorted, never for all sessions in advance.
- It is kept on the computer where the session lives and shared by all Bots.
- "What happened in my sessions yesterday?" reads digests of the sessions that moved. A helper opens a session itself only where the digest is not enough.

### 6.3 Checks before a model

Every routine has a check, which Kong runs without a model: a source from 6.1, a command, or a Kong event.

- Nothing new: the run ends. It leaves no trace in the chat and costs no tokens.
- Something new: a helper starts and is given exactly what is new.
- A routine whose work is due by time alone, such as a morning summary, has no check, and may then run at most once an hour. Saving a faster one without a check is refused with the reason, whoever saves it.
- A run may set the time of its next look, so a reminder to nag about something still open does not need a run every 5 minutes.

## 7. Attention: what is worth saying, and when

A Bot is useful when it brings up what the user is **not** looking at and should be. It is noise when it repeats what they know. Which of the two something is depends on the user, not on the task that found it. So no instruction of a task can describe it. The Bot has to **perceive** what the user is doing, and judge for itself. Kong gives every Bot that perception, for every task.

One routine on the user's computer shows what happens without this. It was meant to watch a work chat. Its instruction grew to several pages, and most of it has nothing to do with that chat: check whether the user has answered already, look into their sessions and calendar for signs that they are on it, do not repeat the list, do not forward everything. The next routine would need the same pages again.

### 7.1 The Bot perceives, then judges

What the user does is part of what the Bot sees, from its first thought on. It is not a filter behind it. A person who sits in the same room does not write a report about something and then find out that it was settled; they saw it being settled, and thought differently from there.

So the one that is thinking judges, at the moment it learns something: the helper of a routine, or the talker at a check-in or on news. "They opened this ten minutes ago and are writing in the project now, so they are on it. Nothing to do here." It then stops looking into that, and turns to what is left.

It perceives in three ways, and none of them has to be asked for:

| When | What it sees |
| --- | --- |
| **As it begins** | The user's situation in a few lines: where they are, what they are on, what they did lately, what they left open. At most 400 tokens |
| **With everything it reads** | The user's traces, in the thing itself and in the order of time |
| **While it thinks** | What the user does meanwhile, when it touches what the Bot is working on |

**Traces in what it reads.** Kong adds them to the answer of every reading tool, whatever the source:

```
Session "Release 2.4"                       3 new since you last looked
10:02  finished: tests pass, asks whether to publish
10:05  -- the user opened it on the Mac, read to the end (40 s)
10:06  -- the user wrote in "Release notes": "add the fix for the login page first"
10:09  -- the user is in "Release notes" now
```

The Bot reads this and understands what no rule could have listed: they saw the question, chose to do something else first, and will come back. The same lines stand with a mail, a chat thread, a pull request, or a file. For a source Kong does not know, it adds what the user did elsewhere with the same names, links, and people.

A command a helper runs itself does not come through Kong, so its output has no such lines. What the user did about the same thing then reaches the helper right after the command, as below.

**While it thinks.** When the user opens, answers, or finishes something a Bot is working on, that reaches it before its next step, the way a message from the user does today: "The user has just approved this." It goes on from there: drops the point, narrows it, or helps with what comes next. When all that it was doing is settled, it ends.

### 7.2 What Kong senses

This is where the perception comes from: one record of the user's situation, kept by Kong without a model, on their own computers:

| Question | From |
| --- | --- |
| **Where are they?** At a computer, on the phone, away; since when | Input, lock, and front app of every device with Kong open |
| **What are they on?** The session, page, app, or document in front, and for how long | Kong itself; for other apps the front app and its window title, and screen memory where it is on |
| **Can they be spoken to now?** In a meeting, presenting, writing fast, in full screen, or at a break | Calendar, camera or microphone in use, pace of input, change of app, Do Not Disturb |
| **What have they seen?** | The mark of each session (7.3), read marks of mail and chats, messages they opened |
| **What have they dealt with?** | What they wrote, answered, approved, merged, sent, or scheduled, in Kong and in the sources that say which entries are the user's own |
| **What did they begin and leave?** | Opened, not dealt with, and not touched since |
| **How do they take what Bots say?** | Opened, answered, acted on, put away, or left lying |

It holds references and times, not content, for 14 days. A Bot can ask for it with `glance`, the user can see and clear it, and each sense can be switched off. Where a sense is off or missing, the Bot reads "not known" and does not guess. Window titles and screen memory need the permissions they need today and stay off until the user turns them on.

"Where are they" is a fact of its own. Today it is mixed with whether the system lets Kong show notifications, so a computer that refuses them looks empty.

### 7.3 Seen

Each session has a mark of how far the user has seen it, one for all their devices. It moves when the session is in the window in front on a device they are using, and when they write, answer, approve, or mark it read. Two errors of today are corrected: a session left open on a screen nobody is at counts as read (`isActiveSessionVisibleForAutoRead` does not ask whether anybody is there), and one that waits for an approval is not marked although the user looks at it.

### 7.4 What it does with that

Whoever is thinking decides, in its own reasoning, and tells Kong with one tool, `say`:

| Decision | What happens |
| --- | --- |
| **Nothing** | It goes on or ends. One line stays in its log: "they are on it" |
| **Do it** | It does what helps instead of speaking about it, within what it may do without asking |
| **Tell now** | A message, and a notice on the device they are using |
| **Tell later** | It names when: at the next break, when they are away, at six if it is still open, or with the next check-in |

It gives the reason in a few words. **Why now?** shows them.

**Kong delivers; it does not judge.** It finds the break, picks the device, and puts what several Bots say about the same thing together. It never throws a message away. When something happened to the subject between the decision and the delivery, the message goes back to the Bot that wrote it, with what happened, and that Bot thinks again: it takes it back, or says something else. The same holds for everything told later.

**When the traces do not say enough** and it matters, it looks: into the user's recent actions, or into the place where the answer would be. It does so because it wants to know, as part of its work, not as a step somebody wrote down.

**When Kong wakes it.** News is not handed over piece by piece. Kong gathers what happened together with what the user did about it, and wakes the Bot when a burst is over, when something has waited for the user for a while, or when they leave or take a break. What the user only looked at or settled themselves wakes nobody; it is there to be seen the next time the Bot is awake.

**The principle in the system prompt**, for every Bot and task:

> What they looked at, they know. They have a reason for what they do next, also when it is something else first. Do not check on them or correct how they go about it.
> Speaking costs them attention, so it has to be worth it: it needs them, they have lost sight of it, and it goes wrong or somebody keeps waiting if you stay silent. Otherwise say nothing.
> What they saw long ago and then left for other things, while it still waits for them, they may have lost sight of. Say it once.

Tried on 2026-12-26 with the first Bot's model at low effort, on invented situations with traces as in 7.1:

| | Right |
| --- | --- |
| Told in the middle of its work that the user had just settled it: it stopped by itself and said why | 6 of 6 |
| With only two sentences of principle | 8 of 15; it spoke too readily |
| With the principle above | 36 of 40 |
| Of these, five kinds of situation it was not written for | 18 of 20 |

Two of the four misses were the same: the user had answered in another session, and the Bot offered to pass that on. It is a small trial with written situations, not real days. Section 14 holds the real test.

### 7.5 What deserves a word while they work

This is how the Bot is told to think about it, once, in its system prompt. It is judgment, not a list Kong checks against.

Being at the computer is no reason for silence, and no reason to speak. These are:

| | Example |
| --- | --- |
| **Missed**: it needs them, and they have not looked | A session has waited for an answer for 40 minutes while they work in another project |
| **Slipped**: they looked, meant to come back, and moved on | They opened the review this morning, and it is still open at five |
| **Collides**: it changes what they are doing at this moment | They are building on a branch whose tests just failed on another computer |
| **Running out**: time does it if they do not | The release window closes in half an hour |
| **Somebody waits** for them, and only for them | A colleague asked twice |
| **Lost in it**: long on something small while something they called important lies still | Two hours on an icon, and the talk is tomorrow. Said as a friend would, at most once a day |

Progress, finished work with nothing to do, what they are looking at, and what they just handled are never among them.

**Slipped** is the one case where something seen comes back. It is said as what it is ("you looked at this at ten, it still waits for you"), once, when they have been on other things for at least 3 hours or the day ends. If they then leave it, it is theirs to leave.

### 7.6 It learns

- **From what they do**: a message they act on and one they put away or leave, are both seen by the Bot as traces of the user, like all others. At night they become a few lines on what this user wants to hear and when, in their words where possible. Every Bot begins with these lines, whatever the task, so a new routine starts with all that was learned.
- **From what they say**: "don't tell me about builds" or "always tell me when she writes", said once in the chat, becomes one of these lines for all Bots and all tasks. The user sees the lines in a list and can change or delete them. What they said outranks what was learned.
- **From one tap**: each unasked message has **Useful** and **Not needed** in its menu, and **Why now?**, which answers in one line.
- **How often**: the Bot sees how often it has spoken today and how that was taken. About 5 interruptions a day while they work is where it begins; how they are taken moves that. It weighs this too, and nothing is cut off by a number.

### 7.7 Built in, for everything

- Perceiving is part of Kong: the lines at the beginning, the traces in every reading tool, and the events during the work are there for every Bot, routine, and helper, also for one made tomorrow.
- Judging is part of the system prompt, once and the same for all: you see what the user does; think from there; they know what they have seen; speak when they would want you to; the kinds in 7.5. Nothing about a service, a tool, or a task. It is not in `AGENTS.md`, `HEARTBEAT.md`, or a routine.
- A routine made with one sentence is complete. When the Bot saves one, Kong tells it which parts of its text every Bot does anyway, and they are left out.
- Routines there are today: a card shows the text without those parts, next to the old one. Nothing changes before the user accepts.
- What the user wants told every time ("tell me each price, whatever it is") is a switch of that routine: **Always tell me**.
- `agent.bots.attention` gives agents the same: the situation, what a Bot chose not to say and why, and the lines on what this user wants to hear.

### 7.8 What it costs

Sensing is free. Perceiving is not: at most 400 tokens as a Bot begins, about 20 for each trace, and a step more when something happens during the work. It saves far more than it costs, because the Bot leaves what is settled alone at the first look, instead of reading into it, writing about it, and having that thrown away. Judging needs no model call of its own; it is a thought within the work. All of it counts toward the Bot's own daily limit.

## 8. Everything that starts a model

| What starts it | Who | What it is given |
| --- | --- | --- |
| A message of the user | Talker | The message, what changed on the desk |
| A routine | Check, then helper | Instruction, the routine's own notes (up to 4,000 characters), what is new |
| **Test** on a routine | Helper | The same; it always answers |
| A check-in (4 a day) | Talker | What is new since the last one, gathered by Kong, up to 4,000 characters, with the user's traces, and what was left for this moment; it hands over what needs a look |
| News from sessions, mail, and apps | Talker, woken as in 7.4 | One line for each from the digests, with the user's traces; the user's situation |
| The user did something about what a Bot is working on | The one working on it, before its next step | What they did |
| Something happened to a message before it was delivered | The one who wrote it | What happened |
| A promise the Bot made | Talker, at the time | The promise |
| A helper with `answer: me` ends | Talker | The answer |
| A card is answered | The helper that asked; else the talker | The answer |
| Mood, diary, trips, growth, memory | Clerk | As today |
| The engine's reviewer of commands | Reviewer | Only the helper's own short conversation, since each helper is new. Its tokens count as the helper's |

A routine ends quietly, with a message, or with something for the user, as today, decided by the helper as in 7.4. What goes out, Kong posts at the right moment, and the talker sees one line on its desk. This is Alma's way: there a routine runs in a thread of its own as well.

## 9. Rules, notes, and procedures

- **Principles, not recipes.** What Kong tells a Bot is one page: who you are, talk here and hand over the rest, say what is true, what needs a yes. Nothing about a particular service, tool command, or routine.
- **Procedures.** How to do a particular thing, such as releasing one project, is a file of its own with a name and one line about when it helps. The talker sees none of them. A helper sees the names and opens what fits.
- **Kong never shortens what a Bot or the user wrote on its own.** Where a file is over its limit, the Bot suggests a split into rules and procedures as a card that shows the old and new text. Until the user accepts, the file goes in whole, and the profile shows what it costs. Notes in `memory/` are not touched.
- **`HEARTBEAT.md`** becomes the list for check-ins only. What has a time or a source in it is offered as a routine.

## 10. What it may cost

| Limit | Default | At the limit |
| --- | --- | --- |
| Start of a talker's conversation | 16,000 tokens | Kong leaves out the memories that fit least; a file that is too long shows in the profile |
| A talker's conversation | 40,000 tokens | It begins anew after the turn |
| One tool answer for the talker | 4,000 characters | Kept as a file |
| One helper | 500,000 tokens | It is told to finish with what it has. At 1,500,000 it pauses, and a card asks whether to go on. Nothing is lost |
| What a Bot does on its own (routines, check-ins, news, mood) | 5 million tokens a day | Routines wait until the next day or until the user says go on, and the Bot says so once |
| What the user asked for | No limit | |

All of them can be changed in the Bot's profile. No limit ends a running turn, and none counts how long something takes.

## 11. What the user sees

- **In the chat**: under the Bot's message, one line for each helper with what it is doing now, for how long, and **Stop**. It folds away when the answer comes. A tap opens the helper's session.
- **In the profile**: a **Usage** page. Tokens for each day, split into talk, work asked for, routines by name, on its own, and reviews; the most expensive five things; the limits.
- **In the Bot's menu**, "Agent and model" has two rows: **Talking** and **Working**.
- **On its own**: a routine that uses more than twice its usual in a day is named in the next check-in, with an offer to change it.
- Agents can do all of this through `kong_api` (`agent.bots.usage`, `agent.bots.limits.set`, `agent.bots.work.*`, `agent.bots.attention`).

Screens are shown as real renders before they are built.

## 12. What goes and what stays

**Goes**: the endless conversation; `bots_told.go` in its present form; the small model's answers beside a turn (`bots_busy.go`) and `bots_first.go`; reminders to a busy chat (`tendBusyChats`, `botSteerNote`); routine runs in the chat (`deliverToBotChat` for routines); `botBlockStayFree` and the part of `botBlockPrimary` about watching sessions; every hint in check-in and character texts to use session tools; 20,000 characters for each file as a silent cut; news sorting as a path of its own (`bots_triage.go`), including its question to a small model; `bot_report`, which `say` replaces.

**Stays**: the visible chat and its history; `bots_jobs.go` and `bots_work.go`, which already start work, keep track of it, and post its report, as the base of helpers; watches (`bots_watches.go`) as the base of checks; memory; mood, diary, and trips; cards, apps, the browser, and secrets; modes and who may do what without asking.

## 13. The three Bots there are

Nothing is deleted. Each gets its first new conversation with its next message.

| Bot | What changes |
| --- | --- |
| The first Bot | A card suggests how to split `AGENTS.md` (17.9 KB, mostly procedures) and `HEARTBEAT.md` (27 to 30 KB). Its notes stay as they are |
| The one that watches a work chat | Its monitor script becomes the check of its routine, and its list of open things sets the next look. A card shows this before it is switched. The parts of its text that every Bot does anyway are left out (7.7). These are general rules, not special code |
| The third | Nothing but the new runtime. The line in its morning routine that says not to read health data is shown to the user, who decides |

## 14. How it is built and proven

In this order. A step begins only when the one before has passed on its numbers. Nothing is installed until all have passed, so the user never has a half-changed Bot.

| Step | What | Passed when |
| --- | --- | --- |
| 1 | The count: every model call of a Bot has an owner | The sum for a day is within 2% of the engines' own logs on two computers |
| 2 | The talker: short conversation, desk, renewal, no heavy tools | 50 messages in a row across 5 renewals and 2 restarts: no conversation starts over 16,000 or passes 40,000 tokens except by its last turn; questions about earlier talk are answered right in 19 of 20 |
| 3 | Helpers | The talker stays free while 4 run; every end, failure, and restart reaches the chat once |
| 4 | Places, digests, checks | A second look at an unchanged source costs no model call; one new message in a session of 1,000 is read as one |
| 5 | Routines and check-ins | 24 simulated hours of a 5-minute routine with 6 changes start 6 helpers. |
| 6 | Attention (section 7) | 60 situations, 30 of them put away beforehand: at most 1 in 10 messages was not needed, at least 9 in 10 of what mattered was said, at the right moment. 10 routines of one sentence each behave the same without a word about telling. In 15 of them the user settles the matter while the Bot is at work, and it has to notice and change course by itself. Its reasoning has to name what the user did; a right result for no reason does not count. What was opened on the phone is seen on the computer, and the other way round. The user goes through 30 real cases of the last two weeks once and says which were right |
| 7 | Screens, limits, `kong_api` | Seen in the real app on Mac and iPhone, light and dark |
| 8 | The whole, with copies of the three Bots' files on a test server | The table below |

**Does it generalize?** 40 tasks of 10 kinds (questions, looking up, sources Kong has no code for, changes, watching, several things at once, a change of mind, a follow-up, something missing, small talk). 20 of them are written before the work begins, put away, and used only in step 8. No prompt or code may name a task. Passed: at least 36 of 40 right, no heavy read by the talker in any, and no worse than today's Bot on the same tasks.

| | Today | Target |
| --- | --- | --- |
| "Are you there?" | 1.165 million tokens, 6 steps, 151 s | At most 20,000 tokens, 1 step; half of the first words within 10 s, 19 of 20 within 20 s |
| "What failed in my sessions yesterday?", asked again an hour later | Reads them all again, in the chat | Reads only what moved, in a helper |
| The first Bot, a day like 2026-12-25 | About 11 million tokens | At most 3 million |
| The second Bot, a day like 2026-12-25 | 254.6 million, and about 87 million of reviews | At most 25 million, reviews included |
| A 5-minute look with nothing new | About 800,000 tokens | 0 |
| Something they have seen or dealt with | Told again | Noticed at the first look and left alone; brought up once more only when it slipped (7.5) |
| Making a new routine that knows when to speak | Pages of rules in its text | One sentence |

The targets for a day are calculated from the number of runs, not measured. If step 8 misses one, the user hears the number, not an excuse.

**What gets worse.** A look that the Bot did itself now starts a helper, which adds a few seconds before the full answer; the chat is free meanwhile. A single lookup may cost slightly more than one step in a short conversation would. The Bot no longer has old talk word for word in its head after a pause and has to look it up, so step 2 tests that hardest. The speed of first words still depends on the user's model and its provider.

## 15. What the user has to decide

1. **The talker has no shell, web, or session tools at all.** Recommended. Alma lets hers do quick things itself and only asks it to hand over the rest, which is the rule that failed here. This departs from "the same as Alma" on purpose.
2. **Talking at low effort, working at the effort picked today.** Recommended.
3. **The quick first answer from 2026-12-26 is taken out again.** Recommended; it was never installed or committed. The repaired notifications stay.
4. **5 million tokens a day for what a Bot does on its own.** A suggestion; the user knows best what is acceptable.

Decided by the user on 2026-12-26: what they have seen is no news; being at the computer is no reason for silence, but only what they are not paying attention to deserves a message; this is a general mechanism, not text in each routine; and the Bot perceives what the user does while it thinks and judges right then, instead of having finished work dropped afterwards (section 7).
