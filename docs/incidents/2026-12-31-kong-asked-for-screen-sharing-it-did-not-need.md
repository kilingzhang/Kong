# Kong asked for Screen Sharing it did not need

## What happened

"Auto-unlock when locked" was on, with the password saved, on two Macs. Kong nevertheless treated both as computers it could not open: it told agents that macOS opens a locked Mac from afar only while Screen Sharing is on, and never locked them again after a visit. It gave that reason for a wrong password too, and once for a Mac that opened a moment later. The settings said "Enabled" all the while. The owner did not believe it, and was right.

## Cause

Kong knew two ways to open a lock screen: through macOS's Screen Sharing, and with its own keys. A comment said that its own keys only work before anybody has signed in, and nobody had checked. So everything asked for Screen Sharing, and whatever else went wrong was reported as "Screen Sharing is off".

Its own keys do work on a locked Mac. They failed now and then only because Kong typed before the password field was there, on a screen that had just woken up, and gave up after 2.5 seconds.

## Why the tests missed it

A test required the wrong answer: "Screen Sharing is off" for every failure without it. A trial on a virtual Mac had shown the truth earlier, but its system protection was off, and the result was set aside instead of repeated with the protection on.

## Fix

- Kong opens every Mac with its own keys. The way through Screen Sharing is gone, with its setting, its button and its messages. It was slower, dropped passwords, and opened a port of the Mac to the network for something that needs none. The earlier trouble with it is in [a Mac could not be unlocked from afar](2026-12-31-a-mac-could-not-be-unlocked-from-afar.md).
- Kong waits for the password field, and asks macOS whether the password is right before it types it, once. An earlier version of this fix read that from the field: on macOS 26 it gives the keyboard away while it checks. macOS 27 mostly does not, and Kong typed a wrong password three times there. A Mac lets nobody in for a while after a few of those.
- What Screen Sharing did on the side, locking the Mac again after the visit and after a crash, Kong and its guard process do now.

## Guard

- `TestAMacOpensWithThePasswordTypedOnce` and `TestThePasswordWaitsForItsField` in `internal/kongd`.
- `TestTheGuardKnowsAComputerThatKongOpened` and `TestAViewerHearsHowTheCoverEnds` in `internal/kongd`.
- No test sees a real lock screen. After a new macOS, lock a Mac that has its system protection on and Screen Sharing off, and open it from another device: at once, after the screen slept, and with a wrong password, also twice in a row. Done on macOS 26.5 and 27.3.

## Not covered

Without the Accessibility permission Kong cannot type, and such a Mac stays covered instead of locking. After a restart nobody is signed in, and FileVault asks for the password before Kong runs.

## Lesson

A limit that was never tried is a guess. When the owner of the computer doubts it, try it before repeating it.
