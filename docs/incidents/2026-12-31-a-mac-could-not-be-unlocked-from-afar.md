# A Mac could not be unlocked from afar

## What happened

Kong offered to unlock a locked Mac through its Screen Sharing, and said "The password was accepted, but the screen is still locked" every time. It was found while the cover of a screen learned to lock the computer ([a covered screen opened by itself](2026-12-31-a-covered-screen-opened-by-itself.md)), which would have shut people out of their own Macs.

## Cause

Two habits of macOS that nothing documents. Its Screen Sharing service quits after 15 idle seconds, and drops every key that the first viewer after a start sends ("ignore key event" in the log of `screensharingd`). Kong was nearly always that first viewer. And once a connection has opened the lock screen, macOS locks the screen again as soon as that connection closes. Kong closed it at once.

The start of a picture also unlocked by itself, without a cover, and undid a lock somebody had made on purpose.

## Why the tests missed it

The stand-in for Screen Sharing took every key and did nothing when a viewer left. On a real Mac the records of what Kong did held no unlock at all, and nobody had looked.

## Fix

- Kong signs in, leaves, signs in again, and types only then.
- It keeps that connection until the visit is over or the screen locks for another reason. A Mac found locked is left locked, also when the server crashes.
- Only a viewer that asks for it unlocks.
- Later the same day it failed again, on a Mac whose screen had been asleep for minutes: Screen Sharing took longer than the 4 seconds it got, or dropped the password although it was not the first viewer's. Kong now wakes the screen first and gives a sign-in 10 seconds. While the lock screen checks a password it lets go of the keyboard. As long as it has not done so it never took the password, and only then does Kong type it again, up to three times.
- The list of apps on a phone no longer hides the words that the computer is locked, with the button that opens it.

Corrected the same day: Kong no longer goes through Screen Sharing at all, see [Kong asked for Screen Sharing it did not need](2026-12-31-kong-asked-for-screen-sharing-it-did-not-need.md).

## Guard

- `TestAMacOpenedFromAfarStaysOpenUntilTheVisitEnds`, `TestAMacOpenedAtTheComputerStaysOpenAfterTheVisit` and `TestAPictureAloneUnlocksNothing` in `internal/kongd`.
- `TestAMacOpensWithThePasswordTypedOnce` in `internal/kongd`: again only when the lock screen missed it, so that a password never lands in the app behind it.
- `TestALockedComputerOpensFromTheListOfApps` in `internal/ui/remotedesktop`.
- Each new macOS may change these habits. Lock a Mac, wait 20 seconds, unlock it from a phone, and see that it stays open.

## Not covered

Tried on macOS 26 in a virtual machine only. Screen Sharing that was switched on from the command line instead of System Settings may look but not type, and Kong cannot tell.

## Lesson

A stand-in that is kinder than the real thing proves nothing. When a rule comes to depend on an older feature, try that feature for real first.
