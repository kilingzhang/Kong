# Windows dropped clicks without a word

## What happened

An agent on a Windows PC stopped at a firewall question and asked the user to press the button by hand. When remote control was tried live on Windows for such popups, more turned up: clicks into the window of a program with administrator rights did nothing, clicks into ordinary windows beside it did nothing either, the question for administrator rights and the lock screen could be neither seen nor pressed, and a PC that had just been locked counted as open. Kong said "done" to all of it.

## Cause

Windows ranks programs and keeps input away from a higher one. `SendInput` still reports success, and Kong took that as proof. Two things about the rank were not known: it counts for the window in front, whatever window the click is meant for, and a program of another account does not even tell its rank. The lock screen was taken for a separate desktop, but its clock lies on the ordinary one; only the password field is elsewhere, on the desktop that it shares with the question for administrator rights.

## Why the tests missed it

They ran on Macs against a stand-in for Windows, or on a PC that is set to never ask for administrator rights. Nobody had pressed a real Windows popup through Kong.

## Fix

- Before input goes out, Kong checks the rank of the window it is meant for and of the one in front. What Windows would drop goes through Kong's helper ([reach.go](../../internal/remotehost/reach/reach.go)), which is installed the first time it is needed. Without the helper such a step is an error, never a "done".
- Whether the PC is locked is what Windows says about the session.

## Guard

- `TestTheHelperComesWhenAWindowNeedsIt`, `TestANoToTheHelperHoldsForAWhile` and `TestAnAgentHearsThatItsClickWasRefused` in `internal/kongd`.
- `TestBothSidesUseOneName` in `internal/remotehost/reach`, because the two ends of the helper are written in different languages.

## Not covered

What Windows itself does with a click has no automatic test. It was tried by hand on Windows 11 24H2 with its strict settings: firewall question, "Windows protected your PC", question for rights with and without a password, credentials window in both forms, lock screen in both forms, windows of an administrator and of another account.

## Lesson

A call that reports success on Windows has not pressed anything yet. Try each kind of popup on a Windows with the settings it ships with, not on a PC where somebody has turned the questions off.
