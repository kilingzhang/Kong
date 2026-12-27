# An update cut off a helper's answer

## What happened

A Bot's helper worked for 22 minutes on a question. The moment it finished, Kong on that computer switched to a new build that had been waiting. The Bot never said a word about the answer: the chat stayed silent until the user asked what had become of it. The answer itself was kept, so asking brought it within seconds, but nobody would have known to ask.

## Cause

Two things, one after the other.

**The stop fell into a gap.** A waiting update restarts the server as soon as nothing is at work, and the server refuses a stop while a turn runs. When a session ends whose end another chat waits for, Kong reads what it answered, writes it down, and then starts a turn in the waiting chat. Between the end of the first turn and the start of the second, about a tenth of a second, no turn ran anywhere. The server counted as idle, the stop was let through, and the turn that was to bring the answer started into a server that was shutting down.

**The turn was not picked up again.** A turn of a Bot that a restart cut off is started again once. That one try ran in the first second of the new server, before Kong had registered its agents, failed with "no such agent", and was never tried again. The same early start ended a conversation without writing its summary.

The assumption behind both: "no turn runs" means "nothing is under way". Work that is being handed from one session to another is under way and is no turn.

## Why the tests missed it

The tests start the service with its agents already registered, so nothing ever ran before them. No test stopped a server at the moment one session hands its end to another: the tests that stop a server do it while a turn runs or while nothing happens at all.

## Fix

- A session counts as at work while its end is on its way to the chat that waits for it (`holdEnding`): from the end of its turn until the waiting chat has its turn or has it queued. The server's count of active turns includes it, so `server.stop` refuses and the app sees a busy server. This holds for every session that wakes another, not only for Bots.
- The Bots' loop does nothing until the agent of every Bot is registered, at most one minute, and registering an agent wakes it (`botEnginesThere`).

Tried and dropped: letting only the Bot's turn after a restart wait for its agent. Everything else the loop does in that first second needs the agent as well.

## Guard

- `TestEndOnItsWayCountsAsWork`
- `TestBotsWaitForTheirEngines`

## Not covered

- A stop that the user confirms (`force`) cuts whatever runs, as before.
- A crash or a power cut in the same gap can still lose the hand-over. What the helper answered stays readable in its own session.
- The small questions Kong asks a model without a turn, such as the quick first answer. A stop in the middle of one loses that answer and the turn that follows gives the full one.

## Lesson

"Idle" is a claim about everything under way, not about turns. Whatever hands work on in steps has to stay counted between the steps, or the check that protects running work lets a stop through at the worst moment.
