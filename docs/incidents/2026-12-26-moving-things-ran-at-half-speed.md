# Everything that moves ran at half speed

## What happened

From 0.2.69-beta.7 on, Kong no longer looked smooth on the computer or on the phone. A reply that streamed in, the light that runs over "Working" and a printing terminal were drawn 30 times a second. In a chat with an agent at work nothing else moves, so the whole window looked slow.

## Cause

A change to save energy did two things at once. It made a frame of these motions cheap, by painting them without building the window, and it halved how many there are. The first saved most of the energy. The second was what people saw.

In a streaming reply it was worse than an even 30. Text that arrives between two steps moves the next one, so the gaps went from one refresh of the display to three.

## Why the tests missed it

The tests of that change asked for few builds of the window and at least 24 steps a second. No test said how smooth a motion has to be, and the test driver draws at every refresh whatever rate a drawing asks for.

## Fix

The motions of a chat are drawn 60 times a second again, and the light on a running step and a long name that slides by on the phone, which had run at 30 for longer, follow the same rule. Twice the frames must not take more energy than before, so each costs less than half:

- The text of a reply is taken into the window 5 times a second instead of 10 (`internal/ui/chat/text_pace.go`). Its letters are painted in between, those of a code block too, and a table row, which comes in whole, no longer builds the window while it waits.
- The light over a working label and the loaders are handed to macOS, which plays them by itself (`Painter.AnimationSweep`, `Painter.AnimationLoop`). Kong then draws no frames for them. Every loader has a period after which it is where it began.
- Where macOS cannot play it, the light is drawn in strips that grow with the label. A long running step had been drawn in more than a hundred.

A terminal that prints with nobody working in it went back to 30. All of its rows change in every picture, so 60 took about 70% more, and text that jumps by whole lines looks no smoother for it. For a second after a key it gets every refresh, as before.

Slow frames were the first suspect and were not the cause: on the sizes of a computer and a phone, with 1,500 chats, scrolling, switching chats and opening panels all fit into a frame.

## Guard

- `TestLettersComeInAtSixtyFramesASecond`
- `TestShimmerMovesAtSixtyFramesASecond`
- `TestTextOfAReplyWaitsForItsTurn`
- `TestCodeIsPaintedAsItComesIn`
- `TestTableRowsAreNotLaidOutAtEveryStep`
- `TestLoadersEndWhereTheyBegin`
- `TestPrintingTerminalSendsAsManyPicturesAsNeeded`

## Not covered

The tests check the rates that are asked for, not what a display shows. That takes a real window with `MYGO_FRAME_STATS=all`, looking at the time between frames. What macOS plays by itself is not in that log: capture the window to see it move.

No test watches the energy. Compare the instructions a process runs (`proc_pid_rusage`) in a real window, the old and the new build side by side.

## Lesson

Save energy by making a frame cheaper, not by showing fewer of them. A change that lowers a rate somebody can see needs the user's agreement first.
