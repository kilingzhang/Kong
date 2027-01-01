# Clicks under the cover did nothing

## What happened

While Kong's cover hid the screen of a Mac, every click from afar was dropped, by a person and by an agent alike. The picture kept moving and nothing said why. It was found when an agent opened a locked Mac, which happens under the cover, and could not press the question that waited there.

## Cause

Nobody may press the windows of Kong Server from afar: its menu, its questions, the button that stops remote control. Before each click Kong looks for the window at that place, from front to back, and refuses when it is one of its own. The cover is one of its own, and it lies in front of everything. macOS lets a click through it to the program below, but the check stopped the click before it got there.

## Why the tests missed it

The check and the cover were tested apart. The refused click was counted and written nowhere a person looks. The cover itself had been tried live for what it hides and how it leaves, not for whether one could still work under it.

## Fix

The cover's windows are left out when Kong looks for the window that a click is meant for. All other windows of Kong Server stay out of reach. A refused click is now an error for the agent that sent it.

## Guard

- `testAClickUnderTheCoverIsMeantForTheProgramBelow` and `testNobodyReachesKongsOwnWindowsFromAfar` in the Swift tests of `internal/remotehost/swift`.
- `TestAnAgentHearsThatItsClickWasRefused` in `internal/kongd`.

## Not covered

A person who controls a computer still gets no notice when a click is refused.

## Lesson

A rule about "our own windows" needs the list of windows it means. Whoever adds a window that covers everything tries the ordinary things under it: a click, a key, a scroll.
