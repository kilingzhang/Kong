# A video loaded and never played

## What happened

Over a slow line, a film of 135 MB stayed on "Buffering". After more than 30 MB, half a minute of film, there still was no picture. Closing it threw away all that had arrived.

## Cause

Apple's player waits until it expects to play to the end without a stop. Over a line four times too thin for the film, that is after three quarters of it. Kong left that decision to the player. And players read files past everything Kong keeps, so each opening began at zero.

## Why the tests missed it

The first fix added a lighter version of the film and was tested with a computer that could make it. Nobody watched the original over a slow line, which is what plays while the other computer has no lighter version. A test player without a picture output plays the sound alone and looks fine.

## Fix

The app starts the player as soon as 3 s are loaded, at first and after each stop. Everything that arrives is kept on the device's disk by parts and used first the next time.

## Guard

- `TestWhatArrivedBeforeTheRoadBrokeIsKept`
- `TestMediaGoesOnFromWhatIsHere`
- `TestServeFileAnswersAPlayer`

The start of the player is guarded in the MyGo fork (TestPlaysWhatIsThere in ui/video), with a server that stops halfway through the film.

## Not covered

The iPhone's player has the same rule and no test of it. Windows has a player of its own, which was not watched over a slow line.

## Lesson

Watch the plain case on a line that is too slow, with a picture, before building a better one beside it.
