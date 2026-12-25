# Time limits cut off work that was going well

## What happened

On a slow line, uploads ended after 5 minutes and pictures after 25 seconds although data kept arriving. A model running through another computer was cut off after 10 seconds, and the half answer looked complete. Commands in a project on another computer stopped after 10 seconds.

## Cause

Limits meant to notice a dead line counted the whole duration. Such a limit cannot tell slow from dead, and each caller had made up its own number. One check of silence was wrong too: it looked only when a full buffer had arrived, so bytes that trickled in counted as nothing.

## Why the tests missed it

They ran on one computer, where everything is over in milliseconds. It showed only on a slow line or with long work, and looked like bad luck.

## Fix

A request has a limit for its reply to start, and after that only for silence. Sending a file gets time in proportion to its size. Commands have a budget longer than the longest one allowed. An answer that broke off ends as broken.

## Guard

- `TestStartedReplyIsNotCutAtTheBudget` and `TestSlowReplyThatKeepsArrivingIsNotStalled`: a slow reply arrives whole
- `TestModelReplyOutlastsTheRequestBudget`: a model may write for longer than the budget
- `TestWatchEndsOnlyOnSilence`: only silence ends a transfer
- `TestFileSendBudgetGrowsWithTheFile` and `TestProjectCommandsHaveTimeForTheirOwnLimit`: the budgets themselves

## Not covered

Kong still stops a turn or background task of an agent that has been quiet for 45 to 60 minutes.

## Lesson

Limit the start and the silence, never the whole duration. Test with a sender that is slower than the limit and never stops.
