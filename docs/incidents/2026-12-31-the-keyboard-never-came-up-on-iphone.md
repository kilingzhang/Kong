# The keyboard never came up on the iPhone

## What happened

A web page of another Mac has a keyboard button on the iPhone. Since 24 November 2026 a press on it changed the button and nothing else: no keyboard came up, so nobody could type into such a page. Nobody reported it. It was found when remote control moved to the same keyboard and showed none either.

## Cause

The view that draws the other computer's picture takes the letters itself and becomes the first responder for that. iOS then asks it for a keyboard, and when it has none of its own, everything around it, up to the window. MyGo's surface lies around every native view. Since that day it answers with an empty keyboard while none of MyGo's own fields is edited, so that a tap on it brings nothing up. The empty one won.

Whoever wrote that answer thought of the surface as the one that is asked. It is also asked on behalf of all views inside it.

## Why the tests missed it

They checked that Kong asks the native view for the keyboard, and it did. Whether iOS shows one was never looked at. The simulator hides its keyboard while it believes that a real one is connected, so a missing keyboard looks normal there.

## Fix

The view that takes the letters sends iOS straight to the window for whatever it does not answer itself, past MyGo's surface. The surface keeps its answer for itself.

## Guard

- `testNoViewAroundItTakesTheKeyboardAway` in the Swift tests of `internal/remoteview/swift`. It needs an iPhone simulator: `xcodebuild test -scheme Remoteview -destination id=<simulator>`.
- `TestTheViewOfThePictureHoldsTheKeyboard` in `internal/ui/remotedesktop` for the part before it.

## Not covered

Remote control was tried live after the fix, a page of another Mac only through the view they share. Another native view that wants a keyboard of its own has to step past the surface in the same way.

## Lesson

A view that answers iOS on its own behalf also answers for everything inside it. After a change to the keyboard, look at a phone or a simulator without a hardware keyboard, for every place that takes letters: MyGo's fields, remote control, and pages of another computer.
