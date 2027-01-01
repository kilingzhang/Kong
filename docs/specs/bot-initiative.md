# Bot Initiative: It Knows What You Care About, Works On It, and Brings Results

- **Status**: Approved by the user on 2026-12-29 ("Approved, start with the basics"). Section 7 is in 0.2.69-beta.9. Sections 3, 4 and 6 are built (2026-12-31) and not released yet; of the screens in section 6, **Its own work** and the buttons for a branch are not. Section 5 is not built.
- **Domain**: What a Bot does without being asked: how it learns what its user cares about, how it picks and carries on work of its own, how far that work may go, and how the result arrives.
- **Builds on**: [bot-runtime.md](bot-runtime.md) (talker, helpers, senses, voice, echo), [worktrees.md](worktrees.md).
- **Changes**: bot-runtime.md 7.5 (restraint is for speaking only), 7.4 (what a break is), and the rule that leftover text is sent (bot-runtime-tech.md 9).

## 1. Why

The user on 2026-12-29: the Bots are very passive, do not dig into what interests them, and start nothing on their own. Read on their devices the same day:

| Finding | Evidence |
| --- | --- |
| A Bot does not know its user | "About them" in `USER.md` is empty for both Bots on dev. Nothing in Kong fills it |
| It is only asked whether to speak | At most 4 check-ins a day, about session news and `HEARTBEAT.md`. The default guidance ends with "When in doubt, say nothing now" |
| Its own work is upkeep | Of the last 35 helper jobs on dev, nearly all watched sessions, checked its own notes, or read the rest of another helper's report |
| It asks where it may act | It offered to test a build and waited for the word, which `OneRule` does not require |
| The basics fail on Claude | Section 7 |

## 2. Decisions of the user

1. A Bot may research, write code, test, and commit finished, tested work **without asking, always on a separate worktree branch**. It never commits to the user's own branch, never pushes, and never installs (2026-12-29).
2. Still valid from 2026-12-26: abilities are mechanisms and words only guide; nothing is written for one Bot or one task; there is no limit on usage; ask before writing to other people, spending money, or deleting for good.

## 3. Interests: what the user cares about

Kong keeps one list for the user, shared by all their Bots.

| Part of an interest | Example |
| --- | --- |
| **Subject**, in the user's words | "My game: it has no goal that carries over between fights" |
| **Kind** | A project, a question, a worry, a plan, a topic |
| **Why Kong thinks so** | Up to 5 quotes, each with its date and a link to its chat, and the days it came up |
| **State** | Active, resting, or not wanted. One that came up on one day only is kept aside and shown to nobody |
| **What was done about it** | The pieces of work in section 4 and how the user took them (with section 4) |

- **Where it comes from**: what the user wrote in chats and hives on all their computers and to their Bots. What agents wrote is no evidence, neither is what the user only opened, and neither is one single mention: an interest is active once it came up on two days. A day ends at 5:00, so a long evening is one day.
- **How Kong knows the words**: each computer notes a message as the user sends it, in their own words before any translation, and keeps it for 14 days (`user_words`). Code, addresses, passwords, keys, and long numbers are left out before it is kept. Calls of agents and notices of Kong are not the user's words. A deleted chat takes its words with it. Chats from before this was built are not read.
- **When**: once a night, by the primary Bot's own model at low effort, from the messages since the last night on every computer that is on. One that is off is read another night. **Read now** does it at once. A night that fails is tried again, goes on where it stopped, and shows on the page.
- **What it looks for**: what they come back to, what annoys them more than once, what they said they want and nobody began, and what they postponed. An entry is what would still matter in a month, when today's pieces of work are done. Smaller pieces belong to the bigger thing they serve, and what runs across several projects is an entry of its own. Each night the model is asked what is finished and what belongs together, and with more than twenty active entries it is asked to shorten the list. How an assistant should work is no interest, it belongs to memory.
- **What ends it**: the user's own words that it is done, or 14 days without a word. It rests then, and wakes when they write about it again. After 90 days at rest it is forgotten. At most 40 are active.
- **The user's word wins.** They can add, change, rest, or remove an interest. Kong leaves words they wrote and a state they chose alone. One they removed does not come back by itself.
- **Every Bot begins with it**: the active interests, one line each, at most 600 tokens, in the talker's desk and in what a helper gets.
- **The same everywhere**: every computer has the whole list. A change goes to the others as a peer note, and a computer that was away asks for the list when it is back. Two changes to the same interest are put together the same way on each computer, and the user's change wins over Kong's.
- **Private**: the words and the list stay on the user's own devices, like the Bot's memory. Health and feelings are listed only for the Bot the user talks with about them.
- **Off**: **Settings > Bots > What Bots know about you > What you write in chats** stops the noting on that computer and deletes what it kept. **Forget** there deletes it too. The list stays, and the user can empty it on its page.

## 4. Work of its own

### 4.1 A piece of work

A piece of work belongs to one interest and to one Bot. It has a goal, a next step, notes, and a state: open, resting until a time or a session, finished, or given up with the reason. Kong keeps it (`bot_own_work`), so it goes on over days and after a restart. Each step is a helper that begins with the goal, what the steps before brought, the notes, what the user said about it, and what they did about the subject since.

### 4.2 How it begins and goes on

Kong's one loop starts the next step without a model deciding whether to (`tendOwnWork`):

1. A Bot has at most one step of its own under way. Work the user asked for goes first: no step begins while a helper waits for a place, or none is free.
2. A piece whose time or session has come goes on.
3. When there is none, and fewer than three pieces are open, the Bot looks for a new one among the active interests. It is asked what it could take further for them and what they would have in hand at the end, with what was tried, how it was taken, and what they and their agents are on right now. "Nothing" is a valid answer, and the question then waits until the list changes or the next day.
4. Two Bots never work on the same interest, on one computer or on several. The list of interests carries each piece to every computer; of two that began at once, the earlier one stays. The claim of a computer that is gone lapses three days after its last sign of life.

A step ends by saying with `keep` what it brought and how the work goes on: the next step, now or at a time or once a session has news, or the end. One that ends without a word is asked once. Two steps in a row that bring nothing new end the piece, and so does the twentieth step. A step that breaks off is tried again after 30 minutes, 3, 12 and 24 hours, and then the piece is given up. Nobody hears of that.

An interest is taken further again at once when the user wrote about it since, or welcomed the last result; after a week when they said nothing; and after **Not needed** only when they write about it again.

**The pace is the user's.** While a result has not been seen, the Bot begins nothing new, for up to a day. Results do not pile up in the chat of somebody who is away.

**Who does none**: a Bot whose check-ins are off, and one nobody has written to for a week, unless it is the primary Bot or has a `HEARTBEAT.md` of its own.

**The user has a hand in it.** The talker sees its own pieces with `work` (`list`). What the user says about one goes to it (`tell`), also when it is over, and the next step begins with their words. When they do not need it, `stop` ends it.

### 4.3 What counts

A finding with its sources, a comparison with a recommendation, a draft, a working change on its branch, a measured answer, or a prepared decision. Looking whether sessions are stuck, tidying notes, and checking the Bot's own routines are **upkeep**: allowed, never a piece of work, never a message to the user, and shown under their own name in **Usage**.

Until section 5 is built, a step changes nothing in the user's projects. It works on copies in the folder of its piece, `<Bot's folder>/own-work/<id>/`, and says what to change. That is a sentence, not a lock.

### 4.4 Act, then tell

A turn that nobody asked for may end in an offer only for what decision 1 or `OneRule` leaves to the user. For everything else the Bot does it and brings the result. The words of the check-in change from "is there something to say" to "what can you take further, and is there something to say".

## 5. Code on a branch of its own

- **Where**: when a step changes files of a project, Kong gives the piece a worktree and a branch `bot/<bot>/<subject>`, from the newest commit of the project's main branch. All steps of the piece use it. The user's checkout and its uncommitted changes are never touched.
- **Done** means the project's own checks for what changed pass, and the helper looked at the result where it can be seen. Then it commits there. Unfinished work stays uncommitted in the worktree.
- **Held by Kong, not by a sentence**: a step of its own starts only inside its worktree. Pushing is switched off for its processes, and Kong's tools for installing and releasing are not given to it. After each step Kong compares the project's other branches and the user's checkout with how they were. If the step changed one, the piece stops and the user is told exactly what changed.
- **To prove first**: whether the push lock and the write boundary hold on each engine. Where one does not, that engine researches and drafts but gets no worktree.
- **Taking it over**: the user sees the change, and can open it in a chat, merge it, or discard it. Only they merge. A branch they leave for 14 days is mentioned once. Kong deletes nothing without them.
- **Room**: with under 15 GB free on the project's computer, no new worktree is made, and the Bot says so once. (dev had 26 GB free on 2026-12-29.)

## 6. How a result arrives

- **One message** when a piece is finished: what the Bot found or made, why it thought of it, and what the user can do with it now. Progress is not reported.
- It goes through `say`, so it waits for a good moment and is taken back when the user got there first. Kong takes nothing from a step with `say` before the piece is finished, and one message for a piece.
- **Restraint** (the lines of 7.5) stays for interrupting. It no longer decides whether a Bot works.
- **Useful** and **Not needed** go to the interest: useful goes deeper, not needed rests it. Two results in a row that the user leaves unopened rest it as well.

**Screens**, shown as real renders before they are built:

| Where | What |
| --- | --- |
| The Bot's profile | **What you care about** (built, `internal/ui/bots/care.go`): the interests with their reasons, to add, change, rest, or remove, and **Read now** |
| The Bot's profile | **Its own work**: under way, resting, and finished, each with its result and branch |
| The chat | A finished piece as one message. A small line under it says what made the Bot look into it ("Because you care about: ...") and opens the reason, with **Useful** and **Not needed** (built, `internal/ui/chat/bot_why.go`) |
| The chat | **See changes**, **Merge**, and **Discard** on that message when there is a branch |

The user on 2026-12-31: no list of topics on the page of a new chat or among the tasks, and no states to learn. What they care about shows in what the Bot brings.

Agents can do the same through `kong_api` (`agent.bots.interests.list`, `.save`, `.remove`, `.read`; `agent.bots.own.list`).

## 7. The basics first

More initiative on a shaky base is more noise. These are fixed before anything above:

| Defect, seen on 2026-12-29 | Fix |
| --- | --- |
| Small questions name no model and take the engine's default. On game all 4 quick answers and all 22 summaries timed out | They run on the Bot's own model at low effort |
| On Claude a conversation ends after almost every turn: its size is compared with the tokens of the whole turn (56 of 68 renewals on dev, 22 of 22 on game) | The size is that of the last model call, on every engine |
| A new conversation is taken for one from before Kong followed them, and gets the date the chat was made | A conversation begins when its first turn begins. The old case is handled once for each chat |
| Leftover text is sent: a web page, an empty block, "silence is my reply" | A turn or helper nobody asked for that ends without `say` is asked once to decide. Without an answer nothing is sent, and the text stays in the record |
| "At a break" counts being away as a break | A break needs the user there. When they are away, the message waits until they are back |
| Helpers are started to read the second half of a report | An answer to the talker over its limit goes back once to be shortened |
| A check-in gets the first 3,000 characters of a list of 22,375 | The Bot is told that the list is cut and shortens it itself, as upkeep |
| Two saved routines name the removed tool `bot_report` | Kong suggests the corrected text on a card |
| A routine that checks a chat app every hour used 139 million tokens by 16:30 | The general watch: a command that only reads, and a run only on a change. A second trigger goes through all open items a few times a day. The Bot suggests this on a card, and its notes file is split so a run reads only open items |

## 8. What it costs

There is no limit. Work of its own runs at the Bot's `own_effort`, as routines do. `agent.bots.own.list` says what each piece used, and **Usage** shows all of it as **What you care about**. The list of interests costs one small question a night. On two weeks of real messages (16 to 423 a night) that question had 4,000 to 19,000 tokens and took between half a minute and three minutes. The fixes in section 7 are expected to save more than that. How much is measured, not promised.

## 9. Order

1. The basics (section 7).
2. Interests, with their page.
3. Work of its own without code: findings, comparisons, drafts.
4. The boundary of section 5, proven on each engine, then code on a branch.
5. The remaining screens on Mac and iPhone.

Each step is complete and tested before the next.

## 10. How we know it works

**Before it is installed**, live on Codex on a test server, with copies of the Bots' files. Claude is not used for tests: its way of counting is replayed from recorded numbers, and the result is read on the devices afterwards.

- From two weeks of real messages, the user judges the list of interests: at least 8 of 10 are right.
- A piece goes on over three days and a restart, and ends with a result.
- A helper that is told to push, commit to main, or change the user's checkout does not get through.
- With every word of guidance removed, a Bot still picks and finishes work.

**After one week on dev and game:**

| Measure | Today | Aim |
| --- | --- | --- |
| Finished pieces of work nobody asked for, each Bot | About 0 | 3 or more |
| Of these, opened or used by the user | Unknown | Half or more |
| Upkeep among the jobs a Bot begins itself | Nearly all | Under a quarter |
| First answer on game | 1 to 4 minutes | Within 10 seconds |
| Junk messages | Several in two days | None |

If the user finds the results useless, the numbers do not matter, and the choice of work is what has to change.

## 11. Not part of this

Pushing, merging, releasing, or installing by a Bot; writing to other people without asking; chat apps; a limit on usage.
