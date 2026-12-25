# One slow computer held up everything else

## What happened

A computer that was slow, asleep or away delayed things that had nothing to do with it. The list of the computers came up to 56 seconds late, choosing a computer took up to 3 seconds, search showed nothing before the slowest one had answered, and "Try Again" first waited up to 5 seconds for iCloud.

## Cause

- 77 kinds of requests to all computers shared a single waiting line, so that two changes of the same thing would keep their order.
- Lists and choices waited for every computer before they showed any.
- Computers were asked one after the other, each with its own time limit.

Each was written with one computer in mind that answers at once.

## Why the tests missed it

Their computers all answered at once.

## Fix

A request waits only for those that change the same thing, and long work has a lane of its own. Lists show what is there and take in the rest as it comes. Where any computer will do, all are asked and the first good answer counts. Nothing on the way of a click waits for iCloud.

## Guard

- `TestARequestWaitsOnlyForThoseThatChangeTheSame` and `TestTurnsComeInOrderPerThing`: the order of requests
- `TestLongWorkHoldsUpNoOtherRequest`: the lanes
- `TestFirstIdleComputerIsTaken` and `TestTheFirstComputerToAnswerIsTaken`: choosing a computer
- `TestOneSilentComputerHoldsUpOnlyItsOwnDrafts`: saving drafts, also when Kong quits
- `TestNothingWaitsForICloud`: iCloud

## Not covered

A computer with an older Kong keeps its single waiting line. A phone that moves to another entry computer still starts with empty lists.

## Lesson

With several computers, one is always away. A test of a list, a choice or a queue includes one that never answers.
