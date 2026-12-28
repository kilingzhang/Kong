# Sub-sessions waited for an approval, and the chat that led them never knew

## What happened

A chat started five others to review code and ended its turn to wait for them. Four stopped at an approval within a minute. The first chat was not told, and saw them only as "running" when it looked. Everything stood still until the user opened each one and pressed the button.

## Cause

A chat was woken when a chat it had started ended or failed. Waiting for an approval is neither. Approvals were thought of as the user's alone, so no agent was told of them or had a tool for them.

Two things made it likely. The first chat had given the others a lower permission mode than its own, though nobody asked for it. And a command that only looks was not recognized as one because it had `git -C <folder> branch -a` in it.

## Why the tests missed it

The tests of started chats let every one of them run to its end. None had one stop on the way.

## Fix

- The chat that leads another is told of every approval and question at once, on any computer, and settles it with `session_send`.
- The lists say what a chat waits for.
- A started session keeps the mode of the chat that started it, unless the person asked for a lower one. Workflow reviews are no longer read-only either.
- Listing branches, and Git in another folder, count as looking.

## Guard

- `TestTheLeadIsToldAndSettlesWhatItsSessionsWaitFor`
- `TestALeadAtWorkIsToldInItsTurn`
- `TestALeadSettlesWhatItsChatElsewhereWaitsFor`
- `TestWhoMayAnswerForASession`
- `TestAStartedSessionKeepsTheModeOfItsLead`
- `TestSafeCommands`

## Not covered

A computer with an older Kong neither tells the lead nor takes its answer.

## Lesson

Whoever waits for something needs to hear of every way it can stop, not only of its end.
