# Picking a chat in the overview crashed Kong

## What happened

Kong quit the moment someone picked a chat in the session overview. Two charts in one chat had the same fault.

## Cause

While the overview fades, the same chat is drawn twice: in its card and in its pane. The scroll state of its boxes was kept per chat, so two controls shared one handle, and the interface engine ends the app when that happens. Charts kept their handle on the window, under a key that could repeat.

## Why the tests missed it

The overview tests ran with motion switched off, so the fade was never drawn.

## Fix

Scroll state belongs to the pane or card that shows it, and a chart's handle to its own element. Kong now also looks for crash records when it starts and while it runs.

## Guard

- `TestSessionOverviewFadeDrawsAnOpenChatTwice`
- `TestChartsAtTheSamePlaceOfTwoAnswers`
- `TestCrashInMyGoLogIsFound`: a crash gets noticed

## Not covered

Nothing checks new screens for state kept under a key that can repeat.

## Lesson

Anything can be on the screen twice, at least during a transition. Keep handles on the element or pane, never on the window or per chat. Test transitions with motion on.
