# The app quit when a second loader began

## What happened

A development build of 0.2.69-beta.7 quit by itself. It could happen whenever something began to move, such as a loader or the light over "Working", while macOS was already playing another such motion. The released 0.2.69-beta.7 does not have the problem.

## Cause

The UI engine hands motions that repeat to macOS as a film, and until a film is drawn it paints the motion itself. It notes for each motion where it stands in the window, with -1 for "nowhere yet". A new motion was noted without that -1, so it stood at 0, the place of the first motion in the window. The engine took it for a second element with the same ID and skipped it. When the motion at place 0 was already playing, the new one was handed to macOS too, without a film, and the app read from an address that was not there.

## Why the tests missed it

Every test of films began all its motions in the same frame. None began one while another was playing.

## Fix

A new motion is noted as standing nowhere (`ui/film.go` in the MyGo fork, commit `fc04e7c1773a`, pinned in `go.mod`). A check for a missing film where macOS plays them was left out: it would have hidden the wrong note, and the new motion would still have been skipped for a frame.

## Guard

None: the engine is a fork, and its tests run there. TestAnimationLoopBeginsWhileAnotherPlays in the fork's `ui/film_test.go` fails without the fix. Run the fork's `ui` tests before pinning a new commit.

## Not covered

The test uses a stand-in for the part that talks to macOS.

## Lesson

When zero is a valid place, a new entry has to say that it has none. A test of something that lasts also begins a second one while the first is under way.
