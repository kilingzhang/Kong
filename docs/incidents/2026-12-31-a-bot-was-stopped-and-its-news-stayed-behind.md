# A Bot was stopped for being silent, and its news stayed behind

## What happened

A Bot's chat showed "Turn timed out and auto-stopped after 45m0s without response". Below it stood a notice, "Work you began yourself has answered", with the promise that it runs when the current turn ends. No turn was under way, and it never ran. The row had no button to send it. Until the user wrote to the Bot, nothing else reached it either: later answers and news queue behind a waiting notice, and check-ins wait while one is there.

## Cause

- The automatic stop of silent turns was made for a chat a person sits in front of, who sees the reason and presses Retry. It applied to Bots as well, which work while nobody looks.
- After a failed or stopped turn, a chat keeps what is queued, so that the user can decide about their own messages. Kong's notices share that rule. In an ordinary chat a waiting message or answer has a button; a Bot's news has none, so nobody could decide.
- When Codex itself died in a turn, the chat went on counting as busy. Every notice after that waited for a turn that was gone, until the user wrote something. This was found while testing the fix, not seen by the user.
- One way for a turn to be silent for good was Kong's own doing. A Bot's conversation is renewed after 30 quiet minutes, in the same round that begins its check-ins. Renewing looked for a turn that runs or has reached the agent, and missed one that had only just begun. It closed the agent under that turn and stopped listening to it, so the turn never ended. Before, the automatic stop hid this after 45 minutes.

## Why the tests missed it

Turns in the Bot tests that failed had nothing waiting behind them, and the tests with waiting notices ended every turn well. The closed agent did show: `TestNewsWaitsForTheMorning` failed in about 1 of 100 runs, which looked like a slow computer.

## Fix

Bots, their helpers, and what those start are warned about and never stopped. In a Bot's chat, what waits goes on however the turn ended. A notice whose turn could not start is tried again when the next one comes.

An agent is taken from a chat only when no turn has begun there, and both are checked in one step (`takeProviderAtRest`). Renewing a conversation, clearing the context, and giving a borrowed folder back all go through it.

A turn whose agent died gives its place back, in every chat (`OnCodexDaemonExited`).

What the user waits for no longer queues behind a Bot's turn at all: it goes into the turn, and comes back to the queue if that turn breaks off (`joinBotTurn`).

## Guard

- `TestABotIsNeverStoppedForBeingSilent`
- `TestASilentBotTurnRunsToItsEnd`
- `TestClaudeBackgroundTaskOfABotIsNeverStopped`
- `TestAntigravityNeverStopsABotsWork`
- `TestWhatWaitsForABotGoesOnHoweverItsTurnEnded`
- `TestABotsNoticeThatCouldNotStartGoesWithTheNext`
- `TestWhenAQueueGoesOn`
- `TestAnEngineIsNotTakenFromATurnThatIsStarting`
- `TestNothingWaitsForATurnTheEngineDiedIn`
- `TestANoticeComesBackFromATurnThatBrokeOff`
- `TestANoticeClaudeDidNotReadGoesBack`
- `TestANoticeJoinsABotsAntigravityTurn`

## Not covered

- Whether the closed agent was behind the 45 silent minutes the user saw is not proven: the logs of that computer were not read. A turn that hangs for another reason now holds the Bot up until someone presses Stop on the warning.
- Waiting notices are kept in memory, so a restart of Kong still loses them.
- In an ordinary chat, notices without a button (a goal's relay, a worktree handoff, a hive's wake) still wait after a failed turn until the next turn that ends well.

## Lesson

A rule that leaves a decision to the user needs a place where the user can make it. A test that fails once in a hundred runs is a report of a fault until the cause is known. Same family: [a turn was stopped although the project's computer was answering](2026-12-23-turn-stopped-while-its-computer-answered.md), [a chat stayed "running" and its next message never went out](2026-12-26-a-chat-stayed-running-after-its-turn.md).
