# The server stayed off after "Quit & Reopen"

## What happened

Found in a test machine while Kong moved to MyGo 1.0. macOS offers "Quit & Reopen" after Kong Server was allowed to record the screen. Pressing it ended the server, and it did not come back. The window said nothing: the chat looked normal, a new message waited with "Waiting for connection", and the computer was gone for every other device. When the server was started by hand, the window still did not use it, and the message went on waiting until Kong was opened again.

## Cause

Three faults in a row:

- The server ended with 0 however it was quit. launchd starts it again only after another exit code, and macOS cannot open it again with what it was started with.
- The window took the end for a stop somebody wanted. It looked for a new server for 4.5 seconds and then held on to "stopped", even when its own connection to a running server came back.
- When the connection came back with everything it had missed, the window did not send the messages that had waited for it.

## Why the tests missed it

The tests stop the server the way Kong does. None ended it from outside, and none started it later than the few seconds in which the window looks.

## Fix

A server that neither its menu nor Kong ended tells the other devices that it restarts, and ends with an exit code that has launchd start it again. The window connects anew to a server that runs again, however late. What waits goes out after every way a connection comes back.

## Guard

- `TestAServerQuitByTheSystemStartsAgain`
- `TestTheWindowTakesAStoppedServerBack`
- `TestWhatWaitsGoesOutWhenTheStreamIsBack`

## Not covered

No test presses the button of macOS. After `kong server stop` the window still does not say that the server is off.

## Lesson

"It ended" and "somebody wanted it to end" are two things. Whoever decides to stay off needs a sign of the wish, not only of the end.
