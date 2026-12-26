# Everything that moves ran at half speed

## What happened

From 0.2.69-beta.7 on, Kong no longer looked smooth on the computer or on the phone. A reply that streamed in, the light that runs over "Working" and a printing terminal were drawn 30 times a second. In a chat with an agent at work nothing else moves, so the whole window looked slow.

## Cause

A change to save energy did two things at once. It made a frame of these motions cheap, by painting them without building the window, and it halved how many there are. The first saved most of the energy. The second was what people saw.

In a streaming reply it was worse than an even 30. Text that arrives between two steps moves the next one, so the gaps went from one refresh of the display to three.

## Why the tests missed it

The tests of that change asked for few builds of the window and at least 24 steps a second. No test said how smooth a motion has to be, and the test driver draws at every refresh whatever rate a drawing asks for.

## Fix

These motions are drawn 60 times a second again, and still without building the window where they were before. The light on a running step and a long name that slides by on the phone had run at 30 for longer, and follow the same rule.

Slow frames were the first suspect and were not the cause: on the sizes of a computer and a phone, with 1,500 chats, scrolling, switching chats and opening panels all fit into a frame.

## Guard

- `TestLettersComeInAtSixtyFramesASecond`
- `TestShimmerMovesAtSixtyFramesASecond`
- `TestPrintingTerminalSendsAsManyPicturesAsNeeded`

## Not covered

The tests check the rates that are asked for, not what a display shows. That takes a real window with `MYGO_FRAME_STATS=all`, looking at the time between frames.

## Lesson

Save energy by making a frame cheaper, not by showing fewer of them. A change that lowers a rate somebody can see needs the user's agreement first.
