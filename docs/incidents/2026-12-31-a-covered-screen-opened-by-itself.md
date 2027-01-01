# A covered screen opened by itself

## What happened

A phone that controls a computer nobody sits at has the computer cover its own screen. The cover came off as soon as the phone's connection broke, and the unlocked desktop lay open to whoever stood there. Escape pressed three times on the computer opened it as well, without a password. Nobody is known to have looked at a screen this way. It was found by comparing Kong with another remote control app.

## Cause

The cover was tied to the number of connected viewers, so a broken connection and a finished visit were the same thing. Taking it off came before locking everywhere, even in "Lock the computer", because the two features were built one after the other. Stopping all sessions, removing a device and stopping the server did not think of the cover at all.

## Why the tests missed it

They asked for exactly this: one test required the cover to be off before the lock. None looked at what a person at the computer could see in between.

## Fix

- The cover outlasts the last viewer by 30 seconds, for whatever reason it left. Then the computer locks, and the cover comes off once it is locked.
- A computer that Kong could not unlock again from afar keeps its cover instead. Locking always was tried on paper and dropped: Windows, and a Mac with Screen Sharing off, would have shut their users out after the first visit from a phone. (Corrected the same day: a Mac [never needed Screen Sharing](2026-12-31-kong-asked-for-screen-sharing-it-did-not-need.md) for that.)
- Escape at the computer, a stopping server and a crash lock it first. Unlocking from afar puts the cover under the lock screen before it opens.

## Guard

- `TestTheCoverOutlivesABrokenConnection`, `TestTheComputerLocksBeforeTheCoverComesOff`, `TestAComputerNobodyCanUnlockFromAfarStaysCovered`, `TestTheCoverStaysWhenLockingFails`, `TestAStoppingServerLocksACoveredScreen`, `TestLockingFromAfarHidesTheDesktopFirst` and `TestUnlockingFromAfarShowsNoDesktop` in `internal/kongd`.
- `TestOnlyACrashLocksACoveredScreen` in `internal/remotehostsvc`.
- `TestAComputerThatLockedMeanwhileOpensCovered` in `internal/ui/remotedesktop`.
- Escape is native code that no test presses. After a change to `PrivacyScreen.swift` or `win_privacy.rs`, press it on a real login session and watch the order of lock and cover.

## Not covered

When the server crashes, the curtain is gone before its guard process has locked the computer. The person in control may still uncover an open desktop on purpose.

## Lesson

What hides something must know what lies behind it when it goes. Before a rule locks people out of their own computer, check on each system that they can get back in.
