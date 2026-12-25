# The link between two computers stood still while it was alive

## What happened

Pictures and files of a project on another computer failed to open with a time-out, again and again, on a line that worked. Everything else on the same link waited as well.

## Cause

A link carries a limited number of streams at once, 100 at the time. Closing a stream in Go did not close both halves in the Rust library: a half lived on until Go's garbage collector ran. After about 100 requests, no new stream could open until a collection happened to come by. Closing was taken to mean "given back", and nobody had checked it.

## Why the tests missed it

They never opened more streams than the limit allows while the garbage collector stayed away.

## Fix

Closing a stream drops both halves at once, however it ended. The limit is 4,096.

## Guard

- `TestLinkStreamsAreFreeOnceClosed`: more streams than the limit, ended in every way, with the garbage collector off

## Not covered

Both ends leak on their own, so a computer with an older Kong still does.

## Lesson

Whatever has a limit is given back when it is closed, never when the garbage collector finds it. A test for a limited resource uses up more than the limit, and leaves things halfway.
