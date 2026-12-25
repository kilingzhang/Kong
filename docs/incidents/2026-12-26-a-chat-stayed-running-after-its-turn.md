# A chat stayed "running" and its next message never went out

## What happened

A message that waited behind another one was not sent, and the chat kept saying that the agent works although no turn was under way. Only a restart of Kong or a new turn could have freed it. A test found it during the release of 0.2.69-beta.7; no report of a user is known.

## Cause

Two gaps in how the queue starts a turn, both only open when the turn is over within milliseconds, as when an agent refuses at once.

- When a turn ends with more to do, its end is held back so that the chat does not flicker to idle. The queue, once it had started a turn, let go of whatever end was held, meant for the turn before. By then it could be the end of the new turn. The chat became idle first, and the new turn's own bookkeeping then wrote "running" over it, for good.
- The end of a turn asks the queue for the next message. While the queue was still busy starting that very turn, the question was dropped.

## Why the tests missed it

Turns in tests do end at once, but nearly all tests send one message and wait. The gap had been there for months. Storing that a message no longer waits for its folder made it wide enough for a new test to fail about once in ten runs.

## Fix

The queue only lets go of a held end when it started no turn. A question that comes while a turn is being started is remembered and asked again afterwards.

## Guard

- `TestTurnsThatEndAtOnceEmptyTheQueue`
- `TestSendNowKeepsAWaitingMessage`

## Not covered

The first test finds the old fault in about four of ten runs, not in each: it depends on which of two threads is first.

## Lesson

A test that fails once in a while is a question about the product before it is one about the test. This one looked like a slow computer and was a chat that would have hung for good.
