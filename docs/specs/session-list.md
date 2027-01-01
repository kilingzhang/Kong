# The Session List: What the User Opened

- **Status**: Built 2026-12-31, after the user said to build it. Not released yet.
- **Domain**: Which chats stand in the sidebar and on the phone's Sessions tab, where a chat lives that something else opened, how it reaches the user, and when it goes.
- **Product link**: [PRODUCT.md](../../PRODUCT.md) section 1 ("so your attention stays truly free")
- **Related Specs**: [scheduling-and-sessions.md](scheduling-and-sessions.md) (8), [mobile-experience.md](mobile-experience.md), [hive.md](hive.md) 7.3, [bots.md](bots.md) 5, [workflows.md](workflows.md), [hive-lead.md](hive-lead.md) (proposal, opens a chat for every part)

## 1. Why

The user on 2026-12-31: automation opens more and more chats, the sidebar and its folders keep growing, and "users can't find the sessions they opened themselves".

**What four computers held that day**

| Opened by | All | Last 7 days | In the list before | In the list now |
| --- | --- | --- | --- | --- |
| The user, forks included | 1,581 | 133 | Yes | Yes |
| An engine's own subagents | 2,703 | 516 | No | No |
| Bots | 190 | 178 | No, on the Bot's page | The same |
| Chats, Workflows, schedules, and hives | 79 | 22 | Yes | Through their owner |

One chat of a machine stood there for every six of the user's. [hive-lead.md](hive-lead.md) would turn that around: a fresh chat for every part and every check makes 30 a day, where the user opens 19.

Before, a folder opened by itself as soon as a helper worked, asked, or failed. Every helper counted in Attention, Running, and Pulse, had a row of its own in Settled, and asked to be read. Every run of a schedule had a row. Helpers were put away only together with their parent.

## 2. Principles

1. **The list holds what the user opened or wrote in.** Its length follows what they do, never what machines do.
2. **Every other chat has one owner**, and is found there.
3. **What needs the user always reaches the list**, through its owner's row.
4. **A helper cleans up after itself.** Nothing is deleted.
5. **One rule for every origin.**

## 3. Who owns a chat

A **helper** is a chat that works for something else than the user and was not taken into their list.

| Opened by | Owner | Where it is found |
| --- | --- | --- |
| The user: New, a fork, a side chat made a chat, a proposal they pressed **Start** on, an import | Itself | The list |
| A chat whose agent waits for the result | That chat | **Helpers** in its card |
| A hive | The chat the hive is in | Behind the ring while it goes, then **Helpers** |
| A node of a Workflow | The run, and through it the chat, the schedule, or the Bot that started it | The run's page, and **Helpers** of the chat |
| A schedule | The schedule | One row in **Scheduled**, the schedule's page |
| A Bot | The Bot | Its Sessions page |
| An engine's own subagent | The chat it runs in | **Helpers** of that chat only |

- **A chat that reports to nobody is a row of its own**, also when an agent opened it. Nobody else would tell the user what came of it. An agent says so by opening it with or without `wake_when_done`, and Kong notes that on the chat (`Lineage.ReportsBack`). A chat that an agent only asks something stays what it was.
- **Helpers of helpers** belong to the topmost owner. An engine's own subagent is found only at the chat it runs in.
- **A schedule that goes on in a chat of the user** has that chat as its row. Once the user writes in it, it stands in Recents.
- **An owner that is archived or deleted** takes its helpers along. Restoring it brings back its folder, not its helpers.
- **A fork an agent makes** stays in the folder of its source, unless it reports back.

**Making one your own.** The user writes in a helper's chat, pins it, or picks **Show in My List** in its menu. Then it has a row until it is settled. **Take Out of My List** puts it back and unpins it. Answering a card is no writing. A Bot's work comes into the list only by the menu, since the user talks to it on the Bot's page ([bots.md](bots.md) 3).

## 4. In the list

- **A chat is one row, always of the same height.** While helpers work, its second line says so in place of the branch: "2 of 6 helpers at work". Beside a question mark it is "2/3", with the words in the tooltip, and nothing for a single helper. The preview card beside the row says the same, not "New result". When all are done it goes. The number counts one batch: those at work, and those that finished since the first of them began.
- **When a helper needs the user**, the owner's row carries the mark, and pressing it opens the question. Once that is open, a press leads to the owner. The leading chat still settles first what it can (`lead.go`). The Decision Deck shows the question as a card of its own.
- **A chat that needs the user stands on top of Recents**, also while it works. It goes back to Working once answered.
- **Attention, Running, Pulse, the overview, the menu bar, badges, and pickers** go over rows, never over helpers.
- **Unread** is only what the owner has to say, and it waits until the helpers are done. A helper that is done marks nothing and sends no notice.
- **Scheduled** has one row for each schedule, which opens the newest run. A waiting run marks that row, and so does an earlier unread one, unless the newest was read after it. A row that needs the user stays there.
- **Settled** and the **archive** have one row for each job. The preview card of a row offers no Settle while helpers work.
- **Without an owner in the list**, as a run started from the Workflow page, what needs the user has a row of its own until it is answered.
- **Folders** are only what the user put together: forks, and groups they made by dragging. One opens by itself only for the open chat, for a chat in it that waits for the user, and where a filter is on.

Pinned, Recents, Working, Scheduled, Older, and Settled stay, as do the grouping by project, the compact rows, and the open chat never hiding in a folded drawer. The row that holds the open chat is marked, also when that is a helper. The phone follows the same rules on all three pages.

## 5. Helpers in the chat's card

**Helpers** in the card has everything that works for the chat:

- Three groups: needs you, working, finished. Finished is folded and shows its number, and how many failed.
- One line per helper: its character, its name, and a word where the user should look. Pressing it opens it beside the chat.
- **A helper has one character everywhere**: in the chat's own lines, here, and on its page, on every device ([DESIGN.md](../../DESIGN.md) 5.2). It moves only while it works or waits for the user.
- It shows a few at first and more on demand, so 500 helpers cost no more than 5.
- Helpers in the archive are there too, under Finished, read in pages from the computers that keep them. Opening one restores it until it settles again.
- Its menu: Open beside this chat, Show in My List, Stop.
- The card of a helper, and of the row of a schedule, says what it is part of and leads there. For a schedule it lists the earlier runs.

A hive that goes takes the whole pane of its chat, so its members are behind the ring and not in the card.

## 6. Finding one again

1. **From its owner**: the card, the run, the schedule, the Bot.
2. **By search**: the user's chats come first, then helpers, then what Bots work on, each with its owner ("in Refunds and export"). It stands on the second line of a row in place of the project's name, whose badge stays, and beside the title where a row has one line. A filter says who opened them: me, agents, or all. Helpers that settled by themselves are found without asking for settled ones; the archive needs the scope All. An engine's own subagents are not searched.
3. **From the helper**: a bar over its chat names the owner and leads there. It is left out where the chat stands beside its owner. An owner on a computer that is off is said to be there.

There is no page with all automatic chats. Search with that filter is one.

## 7. Cleaning up

- A helper **settles by itself** once its result has arrived where it was awaited. It stays open while it works, asks, waits for another chat, runs a server, or holds changes that are merged nowhere. Whether it is done is read from how things stand, so a restart, a failure, or an owner that is gone needs no rule of its own (`helper_settle.go`).
- From there the user's own setting for settled chats moves it to the archive, after 3 days unless changed.
- This holds for Bots too, except for the chats the user took into the list.
- **What a schedule opened** settles a day after it was last used, once its run is over.
- A failed helper settles as well. Its owner is told, and says what it does about it.
- **Settling a helper** that the user had taken into the list ends that. Reopening one brings it back.
- **From before**: once, Kong looks through the chats that agents opened earlier and notes who waited for them, by their first message, and which chat the members of older hives belong to (`agent.helpers_noted`).

## 8. Code

**One place decides**: `internal/agentproto/session_owner.go`. `OwnerOf` returns the owner, `InUserList` whether a chat has a row by what it is, and `RowsOf` the rows of a whole list, with whose row every other chat is in and how its helpers stand. The list, the phone pages, filters, badges, notices, the menu bar, search, pickers, and `session_list` all ask it. Folders ask `FolderParentID`.

- **The client counts the helpers**, over the chats of all computers it has, once for each change of the list. A server knows only its own.
- **The archive stays on the computers**: `agent.index.archived.list` takes an owner and answers in pages. `ArchiveRows` says which archived chats have a row there.
- **The hook for "the user wrote here"** is at the calls of the app that start, queue, or steer a turn, so a message from an agent never counts.
- **The iPhone's Live Activity**: each computer reports its own chats, grouped by the owner's row, and opens the chat that asks.
- **Agents** can do the same: `session_list` filters by `opened_by` (`all`, `user`, `agents`) and `owner`, and `session_update` moves a chat in and out of the list. A chat that something else opened has it in `session_list` and `session_read`.

**Proof**

| | Shown by |
| --- | --- |
| The list does not grow | `TestTheListDoesNotGrowWithHelpers`; `TestManyHelpersAreAFewLines` for the card |
| Every origin lives with its owner | `TestWhoOwnsAChat`, `TestARowForEveryJob`, `TestAScheduleIsOneRow`, `TestMembersOfOldHivesFindTheirChat`; over two computers `TestAnOwnerOnAnotherComputer`, `TestAChatFollowsItsRunOnTheProjectsComputer` |
| Nothing that needs the user gets lost | `TestAHelpersQuestionIsInTheRowOfItsOwner`, `TestAHelperOfASettledChatAsks`, `TestARowLeadsToTheQuestionOfItsHelper`, and the incident guards of [2026-12-28](../incidents/2026-12-28-sub-sessions-waited-and-nobody-knew.md) |
| Helpers put themselves away | `TestHelpersPutThemselvesAway`, `TestAHelperKeepsWorkThatIsMergedNowhere`, `TestAHelperTheUserMakesTheirOwn`, `TestOldHelpersAreNoted` |
| Nothing is lost for good | `TestSearchFindsHelpersAfterTheUsersChats`, `TestAnArchivedHelperOpensFromTheCard`, `TestTheRowsOfTheArchive`, `TestAScheduleListsItsRuns`, `TestTheBotsPageListsItsArchivedWork` |
| It looks right | Real renders of `helpers_ui_test.go`: light, dark, compact rows, search, phone |
| It works in the running app | On 2026-12-31 in a virtual machine, with Codex: three helpers, a fourth that asked for an approval, writing in its chat, taking it out again, search, three runs of a schedule, a small hive, and a restart |

**It is not slower.** 5,000 chats, of which 1,600 are the user's, best of five rounds in turn on one busy Mac:

| | Before | Now |
| --- | --- | --- |
| A frame at rest | 1.54 ms | 1.65 ms |
| A frame while scrolling | 8.27 ms | 8.43 ms |
| A frame after a change in the list | 9.70 ms | 9.38 ms |
| Memory for such a change | 12.1 MB | 8.8 MB |
| Height of the list | 10,387 pt | 6,499 pt |

The first two differ by less than the rounds did among themselves.

## 9. Not included

- **The user's own chats.** They opened 133 in a week. Recents, Older, and Settled keep those in order as before.
- **Sorting or naming by a model.** The rule needs none.
