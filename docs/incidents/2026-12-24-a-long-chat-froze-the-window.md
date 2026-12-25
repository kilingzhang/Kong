# Switching to a long chat froze the window

## What happened

Kong stood still for up to 0.9 s when switching to a chat with 23 messages and 1,276 replies, in which the agent had gone on by itself again and again.

## Cause

Two things. The pane kept the height of the chat shown before, so every turn of the new one was drawn on a switch. And everything after one message of the person counts as one turn, which was never left out while off screen, however long it was.

## Why the tests missed it

The benchmark had one message of the person per turn, the shape of a normal conversation. The first fix alone changed nothing for the real chat.

## Fix

Only what is in view is drawn, down to parts of a turn, and showing another chat starts without the old heights. A switch in a chat of the same shape went from 108 ms to 4 ms. Step lists, older history, the overview and diffs follow the same rule.

Added 2026-12-26: a build from before this fix took 100 ms for every frame while the 6,724 steps of a 45 hour turn were open, 0.5 s for the first. With the fix it is 3 ms, but the list still did not open and close like a short one: the animation moved through its whole height, some 200 windows tall, so it was there in one frame when it opened, and stood still for 0.2 s when it closed. It moves through the part that fits in the view now. Each frame of such a turn also copied its lists several times over: 2.9 MB, now 0.7 MB.

## Guard

- `TestSwitchingToALongChatDrawsOnlyWhatIsInView`
- `TestSwitchingToALongChatShowsItAtOnce`
- `TestScrollingUpALongChatDoesNotJump`
- `TestTheOverviewDrawsOnlyTheCardsInView`
- `TestOpeningManyStepsDrawsOnlyWhatIsInView`
- `TestManyStepsOpenAndCloseLikeAFew`

## Not covered

One single message of 1,000 paragraphs or more is still slow.

## Lesson

Measure with the shape of the real data that was slow, not with more of the usual. What is drawn depends on what is in view, never on how much there is.
