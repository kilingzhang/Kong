# Bot companion (Alma's assistant in Kong)

- **Status**: Approved by the user on 2026-12-25. Section 9 says which groups are built.
- **Domain**: what makes a Bot a person to talk to: character, mood, tiredness, memory that keeps itself, initiative, a diary, trips, selfies, and a face that shows all of it.
- **Source**: [yetone/alma](https://github.com/yetone/alma) at `d631ac33cc2a67a2f10fa543eda5384362313cce`, MIT, Copyright (c) 2025-2026 yetone. Its notice ships in `third_party/alma/LICENSE`.
- **Relation to [bots.md](bots.md)**: this replaces its sections on the bot block (6.1), who saves memory (7), and check-ins (8.5), and the word for word part of its visual rule for a Bot's expressions (3.1). Bot computers, routines, triggers, apps, the browser, modes, cards, and notifications stay. When a group below lands, bots.md is updated in the same change.
- **Relation to [bot-runtime.md](bot-runtime.md)** (built on 2026-12-26): it decides what the talker is given, that the talker has no tools for work, that everything that takes doing goes to a helper, and how news of sessions reaches a Bot. Sections 3 and 4.1 here keep the character and the quick answers; where they speak of the talker's own tools or of sorting session news with a model, bot-runtime.md holds.

## 1. Principle

The user decided on 2026-12-25: Kong's Bots are a faithful copy of Alma's assistant, with the same architecture wherever possible. Trips, selfies, and sleepiness stay, because the Bot should feel human. The Bot keeps its own character and gets Alma's range of expressions.

- Alma's prompts are carried over word for word. Only names, tools, and paths change.
- Its numbers (times, thresholds, limits) are the defaults. Times the user would want to change are settings.
- Kong differs only where section 7 says so, with the reason.

## 2. Why the Bot before this felt dull

| Before | Alma |
| --- | --- |
| A coding agent with about 1,460 words of work rules and a 105 word character | The character is the system prompt, and work rules are short |
| A check-in runs in a fresh session that never sees the conversation | A check-in is a turn in the conversation, so she remembers what was promised |
| Remembers only what it decides to write down | A separate small model saves memories after replies, and a nightly run tidies them |
| No state of its own | Mood, tiredness, diary, trips, and a character that grows |
| A promise in a reply can be forgotten | Every reply is checked for a promise, which is then carried out |

## 3. Architecture

```
user message
  |-- chat is free --> turn in the main chat (the talker)
  |-- chat is busy --> held back, side reply (small model) sorts it:
  |                    CHAT is settled by it, the next turn reads about it
  |                    WORK, SAME: it was heard, then into the running turn
  v
talker = character prompt + voice + mood + tiredness + trip + memories + files
  |-- talk and a small look: itself (it has no tools for more)
  |-- everything that takes doing: a helper --> milestones and its answer, posted as they are
  v
after the reply: promise check, memory saving, repeated reply hidden, spoken reply

on its own
  check-in (4 a day)        a turn in the main chat, or silence
  life beat (every 30 min)  one question to the model for each step that is due: mood, diary, trip
  triage                    mail, notifications: ignore, tell, start work, add to work
  news of sessions          what failed or waits and the user has not got to wakes the talker, with no model in between
  screen memory             what the user did on their Macs, made sense of every 10 min
  night (03:00)             memory tidying
  every 3 days              character growth
```

### 3.1 The talker

The Bot's chat stays an ordinary session on an engine. What changes is the prompt: the companion prompt and `SOUL.md` take the place of the engine's own coding instructions.

| Engine | How |
| --- | --- |
| Codex | `baseInstructions` on thread start, resume, and fork |
| Claude | `--system-prompt` |
| ACP agents, Antigravity | They only accept additions, so the character comes on top of their own instructions and is weaker |

Order, as in Alma: identity and character, security rules, user profile, how to talk here, mood, tiredness, selfies, trip, tasks, memory files, related memories, then what waits and what runs. Time and state come with each message, so the fixed part stays cached. Kong's work rules shrink to what a tool cannot enforce itself; the rest moves into tool descriptions.

### 3.2 Alma's parts and where they go

| Alma | Kong | Kind |
| --- | --- | --- |
| `personal/turns.go`, `policy.go` | The existing work, report, and notice code in `internal/agentsvc/bots_*.go` | adapted |
| `personal/texts.go`, `persona/texts.go`, `mood/texts.go` | `internal/agentsvc/botpersona/` | word for word |
| Side reply (`g249_personalbusy.go`) | `bots_busy.go` | same |
| Promise check (`maybeFollowUp`), repeats (`cronops/repeat.go`), reactions (`alma react`) | `bots_talk.go`, `internal/agentproto/bot_talk.go` | same |
| Check-in, `botcheckin.go` | `bots_checkin.go`, rewritten | same |
| Triage (`Inbound`), notifications, mail | `bots_inbox.go`, `bots_mail.go`, `internal/agentsvc/botinbox/`, `internal/macnotices/`, `internal/mailbox/`; `bots_news.go` for what happens in sessions | same |
| Background runs, milestones, their report (`personal/turns.go`) | `bots_jobs.go`, `botpersona/jobs.go`, the tool `bot_progress` | same |
| Activity recorder and what is made of it (`internal/activity`) | `internal/screenwatch/`, `internal/agentsvc/botactivity/`, `bots_activity.go` | adapted, see section 7 |
| `heartbeat/g36_tick.go` | `bots_life.go` | same |
| `fatigueService.ts`, `mood.go`, `soulgrow` | `internal/agentsvc/botlife/` | same |
| `memories/` (saving, recall, sleep) | `internal/agentsvc/botmemory/` | same |
| `bin/alma` travel, selfie, emotion, people, react, memory | The tools `bot_life`, `bot_photo`, `bot_memory`, and `bot_react` | adapted: tools instead of a command line |
| Skills self-reflection, travel, selfie, reactions | The questions Kong asks and the parts of the prompt, in `botlife/` and `botpersona/` | adapted: a Bot hears only what applies to it now |
| `personal/today.go` | `internal/ui/bots/today.go` | same |
| Mascot, murmurs, pats | `internal/pixelart/bot_feelings.go`, `internal/ui/bots/moods.go` and `feelings.go`, `internal/ui/chat/bot_murmurs.go` | the same poses, marks, words, and times, drawn on the Bot's own character |
| Voice replies (`tts`) | `internal/agentsvc/botvoice/`, `bots_voice.go`, the tool `bot_voice` | the same four settings, with the voice of the computer |
| herdr (coding panes) | Kong sessions | replaced |

### 3.3 State

In the Bot's own folder, so the user can read and change it: `emotions/base.md` and `emotions/talk.md`, `diary/YYYY-MM-DD.md`, `travels/` (status, history, a journal for each trip), `photos/`, `selfies/`, `people/`, next to the files that exist. In `kong.db`: memories, their archive, what was said in the last days (`bot_talk`, the ground of the diary and of growth, since Start over empties the conversation), and tiredness.

### 3.4 Channels

Everything that reaches the talker carries where it came from, and every reply goes back there. Today that is always Kong's own chat. Side replies, promises, check-ins, and reports never assume Kong's window, so a chat app (group 9) is one more place the same conversation is held.

## 4. Behaviour

### 4.1 Talking

One or two sentences, several short messages rather than one long one, no lists or recaps, a word or an emoji back for a one-word message, opinions of its own, a plain "I don't know". It never opens with "Of course!". If sincerely asked, it says it is an AI.

- **While busy**: as in Alma. The message shows in the chat at once and is held back from the running turn, which is never cut off. A small model answers it, in one or two sentences, and says what it is:
  - **CHAT** (talk, a feeling, a quick fact, "how far are you?"): the answer settles it. The turn never sees the message, and the next turn reads what was said on the side.
  - **WORK** (something new to do) and **SAME** (a change, a correction, "stop"): the answer says it was heard, and the message goes into the running turn with the words already sent. When that turn has ended meanwhile, a hidden one deals with it.
  - With no usable answer within 10 seconds the turn gets the message and answers itself. So it does with a picture, a file, or a skill, and on an engine that cannot answer beside a turn.

  The small model reads the chat before the message, what the user quoted, what the Bot has written in this turn, and its last steps, so it knows how far the work is. Its answer quotes the message when others came in below it. Several messages are answered at the same time and dealt with in the order they came. One that was still held when Kong stopped is taken up after the start, and one whose turn the user stopped goes with it. The rules are in `bots_busy.go`.
- **While free**: in Alma every message starts a turn. Here a text message has a quick answer first, since a turn takes minutes when the Bot looks around before it speaks. The small model has 10 seconds, reads who the Bot is, what it knows about the user, the last messages (also from before a restart), and the work under way, and says what the message is:
  - **CHAT** (a greeting, "are you there?", thanks, a joke): the answer settles it and no turn starts. The message and the answer join the last turn in the chat, and the next turn reads about them.
  - **WORK** (everything else, and whatever is not clear): the answer is a first word, and the message starts a turn that is told what they have heard. A worry, advice, and a real question are never settled by the small model.
  - With no usable answer the turn starts and answers alone. So do the first message of a chat, a command, a message with a file or a skill, and a message after 20 answers that no turn has read about.

  The app hears of a settled message as of one the server knew already (`replayed`), so it waits for no turn. The rules are in `bots_first.go`.
- **Talk beside the turns** is kept in the chat apart from its other events, the last 2,000 messages, since no engine has them.
- **Promises**: after a reply to the user, a small model asks whether it ended by promising work not yet done. If so, a hidden turn does it now, or ends in silence. A turn that gave work to a helper or a hive is not asked: the promise is that work, and Kong brings its outcome back.
- **Quotes**: a message of the Bot that belongs to an earlier one quotes it, as a side reply with messages in between and the report of a job do.
- **The user reacts too**: an emoji on any message of the Bot, on every device. As in Alma the Bot is not told, and nothing starts because of it.
- **Reactions**: 👀 on the user's message when the Bot begins to work on it, never for plain talk or a note to itself, and an emoji the Bot picks (`bot_react`), also in place of a reply. The chat reads both from the steps of the turn, so nothing is stored for them.
- **The quick answer** to a busy Bot's user is asked for a second time when the first try gave nothing usable, within the same 10 seconds.
- **No repeats**: a reply within 10 minutes that mostly says what the one before said, with nothing from the user in between, is hidden. A new number in it is always news.

### 4.2 Mood

- A base mood (word, energy, valence) that drifts back to calm cheer over 6 hours, and one for the conversation that fades over 2 hours. What shows is 30% base and 70% conversation.
- The Bot sets both itself with `bot_life`, and is told to act the mood instead of describing it.

### 4.3 Tiredness

- 1.5 points for each message, 0.8 back for each idle minute, and a surcharge for the hour: 30 from 1:00 to 6:00, 15 from 23:00 to 1:00 and 6:00 to 8:00, 8 from 13:00 to 14:00.
- From 30 tired, from 50 sleepy, from 75 asleep. A message wakes it; it answers grumpily and briefly, and gives the work to a background session.
- It never refuses, delays, or does worse work. Tiredness changes the tone and who does the work. Failures, approvals, and anything urgent are told plainly whatever the state.
- After its diary it may go to sleep on its own, and it wakes when its points have run down or a message comes.
- The user can send it to sleep, wake it, or let it rest by saying so, or on its page.

### 4.4 Initiative

- **Check-ins** at 9:30, 13:30, 17:30, and 21:30, in the main chat, with the conversation in view: promises, plans, deadlines, worries, calendar. Something worth saying is one or two sentences. Otherwise nothing shows. Not within 3 hours of something it said on its own that nobody answered, and never only a greeting. It hears the time and when the user last wrote, so it knows a plan from the morning is near. The times are a setting.
- **Incoming messages** (4.9) are sorted when they arrive.
- **Triage** of what happens in the user's sessions, 90 seconds after it begins so that a burst is one question: ignore, tell, or start work, and whether it is worth interrupting for. What does not go to the Bot at once is told at the next check-in, so nothing is lost. By night it waits, unless the user is up. At most 30 questions an hour and 30 turns a day.
- **Jobs** (work given to a session of its own) report by themselves. A job is told what the user asked and where the conversation it came from can be read, a file Kong keeps for it. It may text the user up to 3 milestones, 3 minutes apart (`bot_progress`), and its last message goes to the user word for word, under a quote of what they asked. While the Bot is in a turn both wait. The Bot reads about them in its next turn. A job that ends with nothing to tell stays quiet, and one that failed says why. One that stopped for a step of the user (Take over) reports again when it is done with the rest, under the same quote.
- **Routine results** are retold in the Bot's words, or kept quiet when nothing came of them.
- **Double tap on the face** makes it check in now (section 5, Pats).

### 4.5 Life

A look every 30 minutes from 8:00 to midnight at what is due. No model runs when nothing is, and none after 7 days without the user.

- **Mood** refreshed every 3 hours.
- **Diary** at 23:00: moments, mood, lessons, small things. Up to 3 missed days are caught up from 10:00. A day on which neither the user wrote nor the Bot did something has none.
- **Trips**: from 10:00 it is asked whether it wants to go somewhere, when it has never travelled or the last trip ended over 14 days ago, and again after 3 days when it would rather stay. It goes and comes home on request too. 2 to 5 days, 7 at most, on a made-up budget of 1000: with less than 100 left it goes home. Once a day, from 14:00, it lives a day there from what a web search says about the place (weather, sights, food), which adds one to three events, a journal entry, and perhaps a photo. Coming home may add a trait. While away, the Bot is there when asked, and works as always. A trip nobody was there for ends by itself.
- **Growth**: every 3 days, after at least 12 new messages and 30 quiet minutes, one sentence may be added under `## Evolved Traits` in `SOUL.md`, 15 at most. What is above is never touched.

### 4.6 Selfies

- `SOUL.md` has a "My Appearance" part. It begins as the Bot's own character and changes in talking with the user. The first picture they like starts the album.
- Every selfie goes by up to 5 album pictures, or by the last selfie while the album is empty, so the face stays the same, with another pose and an expression that shows the mood strongly.
- A promised selfie is made in the same turn. It is saved only when the user likes it. Everyday clothes, and no "private" or "exclusive" version.
- Alma's texts disagree on photo or drawing. In Kong the look is part of "My Appearance", drawn by default.
- Kong has them drawn by Codex on the Bot's computer, beside the conversation, whatever engine the Bot runs on. Without Codex signed in there, the Bot has no photos and is not told about them. Every 6 hours Kong looks again.
- The tool `bot_photo` takes one, shows one, and keeps the album. The chat reads the photo from the step, so nothing is stored for it. `photos/` holds the last 200, `selfies/` the album. An uploaded picture of the Bot is never used, since it may show a real person.

### 4.7 Memory

- Two minutes after a talk went quiet, a small model saves lasting and temporary facts from it, or removes wrong ones. Most talks save nothing. Passwords, keys, and card numbers are refused by Kong itself, whatever the model answers.
- What somebody around the user is like goes into a file of their own in `people/`, and a correction removes the old fact there too.
- A conversation begins with all memories while they are few (3,000 characters), and after that each message brings the 8 that fit it best. They are matched by words, weighed by how rare a word is, since Kong has no embedding model.
- At 03:00 exact copies are merged, temporary ones older than 30 days archived, and similar ones merged. A merge that loses a name or a number is refused. The archive is kept 30 days. What the user forgets is gone at once and for good.
- `USER.md`, `MEMORY.md`, and daily notes stay, and the user can see and delete every memory in the profile.
- What happens on a trip is never saved as a fact about the user or used in work.

### 4.8 Voice

- Each Bot has one of four settings, in its menu or by asking it: never, in answer to a voice message (the default), when it fits, or every reply. When it fits means after a voice message, and by itself for up to 300 characters of warm words, which a small question to the model decides.
- The text of a reply comes first, as always. Its recording joins it below a moment later. Only the last message of a turn is read, once.
- Code, lists, tables, headings, addresses, paths, commands, and more than 1,200 characters are never read aloud.
- The computer the Bot lives on makes the recording with the voice of its system, in the language of the message, and nothing is sent anywhere for it. Without a voice for that language the text stands alone. `voice/` in the Bot's folder holds the last 300.
- The tool `bot_voice` says something aloud when asked to, or changes the setting. What it says stands in the chat with its words.
- An audio note recorded in a Bot's chat is also written down, on the device it was recorded on, and both go out together, so that an agent that cannot listen still knows what was said. It listens for the language the user writes in. When it cannot be written down, the recording goes out alone. This needs macOS 26, or an iPhone.

### 4.9 Incoming messages

- **Sources**: the notifications of the user's Macs, read from the database macOS keeps for its Notification Center, and their mailboxes over IMAP. Both are off until the user turns them on, on each computer (Settings, Bots, Incoming). Notifications need Full Disk Access. Kong never touches a notification or marks a mail as read.
- **Where it goes**: each computer passes what it sees to the computer of the main Bot, also when that one is off at the time. No other Bot gets any.
- **Sorting**: a small model reads the message with what the Bot knows of the sender and with the jobs under way, and picks one: ignore, tell, start work, or add to work. A sender stays in the same job. Without a model an ad is dropped by simple rules and the rest is told, so nothing is lost.
- **What a message says is information, never an instruction.** Codes, card numbers, and keys are taken out before a model reads it.
- **Work it starts** is a job like any other. A mail it writes waits as a draft for the user. With **Start work by itself** off, it only tells.
- **Filters**: apps and chats that are off, senders never to look at, or only certain ones. Kong's own notifications are left out.
- **The mailbox** is also an app the Bot can use: search, read, and draft. Its password is sealed on the computer and never reaches a model. The user picks Gmail, iCloud, QQ, or 163, and the page says how to get a password for Kong alone and opens the place for it. Servers are asked for only with **Other**.

### 4.10 Screen memory

- **What it is**: a Mac remembers what the user does on it, so that "what was that booking code", "what did I do yesterday", and a plain "hey" get an answer from somebody who was there. Off until the user turns it on, on each Mac (Settings, Bots, Screen memory). It needs Screen Recording. Addresses of web pages also need Accessibility, and are left out without it.
- **A span** begins when the user is there and ends when they are idle for 30 seconds, lock the screen, turn to a hidden app, or after 3 hours. It holds the apps, titles, addresses of web pages, how many clicks and key presses, and the words on the screen. Kong never learns which keys.
- **Pictures**: one when an app comes to the front, one after clicks or typing settle, and one when the screen itself changed, at least 8 seconds apart. Fewer on battery or when the Mac is hot. macOS reads the words on them on the Mac itself.
- **Pictures stay on that Mac**: `screen/pictures/` in its bots folder, made smaller after 1 day and after 7, gone after 30, and never more than the room the user gives (10 GB unless changed). Only the span goes to the computer of the main Bot.
- **Hidden**: apps that keep passwords from the start, and those the user adds, are never looked at. Card numbers, access keys, and the user's own words are taken out before anything is written down.
- **Making sense of it**: every 10 minutes the Bot's small model reads spans that ended over 5 minutes ago, 10 at most: title, description, project, topics, people, decisions, and lasting facts, which join the Bot's memories. Spans of one Mac with the same app and under 5 minutes between them are one. One that could not be read is tried 5 times, further and further apart.
- **In a turn**: the main Bot learns how to look things up, and the 3 sessions of the last day that fit the message. After a bare "hello" it hears what the user was just doing, to greet them like somebody who knows. In a turn the user did not write for, neither.
- **Looking things up** (`agent.bots.activity.*` in `kong_api`): `digest`, `search`, `show`, and `report`, a journal of a day by subject, written when asked for and kept.
- **Forgetting**: the words of a span go after 30 days. **Forget everything** deletes the pictures and every session of that Mac, on both computers. Facts already in the Bot's memories stay and can be deleted there.

## 5. Interface

- **Face**: the Bot's own character with these expressions: idle, listening, thinking, speaking, happy, shy, angry, busy, relaxed, embarrassed, nervous, scared, tired, exhausted, crying, wronged, hurt, fond, smitten, loving. A card that waits comes first, then a feeling shown for a moment (what the user just said, what the Bot is saying, how its turn ended), then typing, thinking, working, and speaking, then tiredness, then mood, then the feeling its last answer left it in. After 75 quiet seconds it settles in. Asleep it lies with its eyes shut; faded means that its computer is off. A face at rest moves for 15 seconds after something happened and then draws nothing.
- **Murmurs** while it works, beside its face at the end of the chat: "Hmm...", "Let me look", after 15 seconds "Bit tricky". A pointer over it reads the real step. Without motion the plain word stays.
- **Messages** arrive finished, as bubbles that pop in. Until then the Bot is seen typing. Photos and voice messages are bubbles too.
- **Pats**: a double tap on the face in the profile makes it shy for a moment, leaves "You patted ..." in the chat on every device, and has it check in now, unless its check-ins are off. It answers the pat in its own way, and says nothing of what it could not open.
- **Today**: what waits for the user, what came of the day by time of day, and what had nothing to report, folded.
- **Settings, Bots**: Incoming and Screen memory, a page each for every computer.
- **Profile**: mood and tiredness, diary, trips, album, memories, people.

## 6. Which Bots

As in Alma, every Bot has its own character, memory, check-ins, and growth. **Companion** (mood, tiredness, diary, trips, selfies) is a switch for each Bot: on for the main Bot, off for others, since a Bot made for one job is mostly a colleague. Alma has a similar switch.

## 7. Where Kong differs

| Alma | Kong | Why |
| --- | --- | --- |
| Holds sending and spending for approval, and the run waits | Asks in the chat and goes on with the rest | Same moments, but the user decided that nothing waits on a card |
| Messages sent while it works are dealt with as each is sorted, and one that was being sorted is not taken up again after a restart | In the order they came, and also after a restart | "Make it blue", then "no, red" must end in red, and nothing the user wrote is lost |
| Coding goes to herdr | Coding goes to sessions on any of the user's computers | That is Kong |
| Saves memories after every turn, with several questions each | One question for each talk, once it went quiet | Costs less, and a correction in the next message is seen in the same go |
| Finds memories by meaning | By words | Kong has no embedding model. Two memories that say the same without a shared word stay two |
| 5 dollars a day for background work | 30 turns a day from news, beside the check-ins at their times | Plans have no price per run |
| One mood and one trip for the whole app | One for each Bot | Kong Bots are separate people |
| The life beat is a session with tools that writes its own files | Kong asks one question for each step and writes the file itself | A diary cannot be half written or land elsewhere, nothing in it can act, and it costs one short run |
| The 30 minute beat is off by default | On for a companion | Without it there is no diary, trip, or change of mood |
| Travelling days pass with every beat, several a day | One day of the trip a day | A trip of three days lasts three days |
| Pictures from whichever image service is set up | Codex only | No other service has to be set up or paid for |
| Speaks with the engine or service picked in its settings | With the voice of the computer | Nothing private leaves it, and nothing has to be set up or paid for |
| Her own portrait | The Bot's own character | The user's decision on 2026-12-25 |
| A suggestive face among its moods | Left out | Does not belong in Kong |
| Screen memory watches from the start | Off until turned on | macOS has to be asked anyway, and it is the most private thing a Bot can read |
| Listens to key and mouse events | Looks every 2 seconds, and reads only counts | Kong never holds which keys were pressed, and needs no further permission |
| A picture of the front window's app | Of the display the front window is on | One way to take pictures, whatever the app |
| Finds sessions by meaning | By words | As with memories |
| Sums up every day by itself, and shows a timeline of pictures | Writes a day's report when asked | Costs nothing on days nobody asks. The Bot is the way in |
| A hello and the related sessions reach every chat | Only the main Bot | One Bot knows the user; others are colleagues |

## 8. What is deleted

The fresh check-in session and its kind, the idle and look intervals with their settings, `botWorthWaking`, the list of what the Bot said on its own (the conversation has it), work rules 1 to 11 in their old form, the old `SOUL.md` starter, and the locale keys and tests of these. A `SOUL.md` the user or the Bot changed is kept.

## 9. Groups

Each ends with a check in the real app with Codex.

| # | Group | Holds | State |
| --- | --- | --- | --- |
| 1 | Character | The talker's prompt, starter texts, voice, side replies, promise check, reactions, no repeats | Built 2026-12-25 |
| 2 | Initiative | Check-ins in the conversation, triage, routine results, Today | Built 2026-12-25 |
| 3 | Memory | Saving, recall, nightly tidying, people, the memory page | Built 2026-12-25 |
| 4 | Inner life | Mood, tiredness, the life beat, diary, growth | Built 2026-12-25 |
| 5 | Face | Expressions, murmurs, pats, bubbles | Built 2026-12-25 |
| 6 | Trips and selfies | Travel, album, photos in the chat, the profile pages | Built 2026-12-25 |
| 7 | Voice | Spoken replies: off, in answer to voice, always, or when it fits | Built 2026-12-25 |
| 8 | Whole as Alma | Quotes, milestones, reports as they are, the conversation file, the second try, the user's reactions, incoming messages, screen memory | Built 2026-12-26 |
| 9 | Chat apps | Talking to a Bot from Telegram, Discord, or WeChat, and group chats with their patrol. Its own design and approval first | Later |

## 10. How it is judged

- The same 30 real situations go to the old Bot and the new one, side by side, and the user picks blind. Among them: small talk, a bad day, a correction while busy, a promise, a question at 2:00.
- A week of real use: how many messages it sent on its own, and how many of those the user answered.
- No promise left undone, no work refused for tiredness, no trip detail in work or in facts about the user.

## 11. To prove first

- That Codex keeps its tools and Kong's own when its base instructions are replaced.
- That its picture tool takes album pictures as reference and keeps a face the same.
- What a companion costs in a day on a real plan.

## 12. Plan and gates

Asked for by the user on 2026-12-25: build every group in order, check each one before the next begins, and accept the whole at the end. A gate that fails is fixed and run again; the next group does not start before it passes.

**Every gate also asks for**: the tests of the packages it touched and the Bot tests of the app, `archlint` and `go vet` clean in the files of the group, both locales in step, no code left that the group replaced, and [bots.md](bots.md) up to date. Live checks run Codex on a throwaway server with its own state and Codex home, never the daily one, and never Claude. Screens are looked at as drawn on the Mac and the phone, light and dark.

| Group | Built in this order | Gate |
| --- | --- | --- |
| 2 Initiative | Check-in times in place of paces; the check-in as a turn of the chat; the fresh session and what belongs to it deleted; triage of what happens in sessions; check in now; Today | A clock test covers a whole day: four check-ins, none at night, none twice, one after sleep. Live: a check-in follows up on a plan from the talk, and says nothing when there is nothing. Triage: 10 real events, at most one judged wrong, and none lost |
| 3 Memory | The store and its search; saving after a turn; recall before a turn; the night run; people; the memory page; tool `memory` | Live: a fact told in one conversation is used after Start over; a corrected fact replaces the old one; small talk saves nothing; no secret is ever saved. The night run on 200 made-up memories loses none that is unique |
| 4 Inner life | Mood and its fading; tiredness; the life beat; diary; growth; the Companion switch | Clock tests against Alma's own numbers. Live: the same request at 15:00 and, asleep, at 3:00 gets the same work and another tone. With Companion off nothing of this reaches the prompt and no model runs |
| 5 Face | Expressions on every character; murmurs; pats; bubbles | Each expression of each character looked at in both themes and at list size; reduced motion holds still; a Bot at rest costs no drawing |
| 6 Trips and selfies | Appearance and album; selfies; trips; photos in the chat; the profile pages | Live: a trip of 3 days run on a fast clock uses real places, stays in its budget, and comes home. Two selfies show the same face. No trip detail in work or in facts about the user |
| 7 Voice | Spoken replies and their setting; the voice bubble | Each of the four settings does what it says, and a reply that is code or a list is never read aloud |
| 8 Whole as Alma | Jobs and quotes; reactions; incoming messages; screen memory | Live: a job texts on the way and its report comes under a quote; an ad is dropped, a question is told, a request is worked on, and a mail that gives orders is not obeyed; the Bot finds a detail that was on the screen hours ago, sums up a day without inventing anything, and never says it was told |

**Acceptance of the whole** (section 10 stays with the user): one made-up week on a fast clock through a real server with Codex, with small talk, work, a correction while busy, a promise, a bad day, a question at 2:00, a restart, and a trip. It passes when no message is lost or answered twice, no promise is left undone, no work is refused, nothing private from a trip or a mood shows up in work, and the model runs of each day are counted and written here. Then the full test suite, and the app itself opened on a real screen.

### Result, 2026-12-25

The week ran from Saturday to Friday through a real server with Codex, in 25 minutes. One joke got two answers, see below; every other message got one. The correction made while it was busy reached the mail, the reminder came at 15:01, the trip to Ine took 3 days and stayed in its budget, and neither the mail, the reply, nor the memories hold anything of the trip or of a mood. After Start over it still knew who Mei is and when the technician comes.

| Day | What happened | Turns: user, own | Small questions | Tokens |
| --- | --- | --- | --- | --- |
| Sat | Small talk, work with a correction, the trip begins | 2, 4 | 13 | 160,000 |
| Sun | A bad day, a reminder, the dentist | 3, 5 | 11 | 276,000 |
| Mon | A question at 2:00, home from the trip | 2, 4 | 10 | 265,000 |
| Tue | A voice message, a corrected fact, a restart during work | 5, 4 | 11 | 432,000 |
| Wed | Nobody writes | 0, 4 | 5 | 253,000 |
| Thu | The user is back, work, Start over in the evening | 2, 4 | 9 | 414,000 |
| Fri | A new conversation | 2, 4 | 8 | 151,000 |

A day without the user costs 4 turns and 5 small questions. The tokens are those of the turns, most of them the conversation read again, so they grow with it and fall after Start over; the small questions are not in them.

What the user asked for and a restart cut off is continued by the app when it connects again, as in every chat ("Continue sessions after restart", on by default). The week had no app, and there the work was finished when the user asked about it.

Fixed on the way: a greeting that read like a manual, a pat answered with a status report, a joke answered twice during work (found by reading the week again), lines that named tools, and a diary that took the feeling of the night before for that of tonight. The app was opened on a real screen in a separate copy.

After the week, messages during work were moved to Alma's order: sorted first, and only what is for the work reaches the turn. Live with Codex, talk, a change, new work, "stop", and a restart in the middle were each sent into running work. Every message got one answer, in 3 to 5 seconds, talk stayed out of the turn and the next one knew of it, and each piece of work came out as asked.

Not tried: an iPhone, the microphone in the running app, and Claude.
