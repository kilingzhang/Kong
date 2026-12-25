# A command on another computer ran twice

## What happened

During an update of Kong, a script sent to another computer ran a second time ten seconds after the first.

## Cause

A request whose connection breaks is sent once more, and the receiver recognises it by its key. The receiver kept those keys in memory. Kong restarted there, the memory was gone, and the repeat looked new.

## Why the tests missed it

None restarted the receiver between a request and its repeat, although a restart is the one moment a connection is sure to break.

## Fix

The repeat says how long ago the request was first sent. A receiver that started after that cannot know whether it ran, and refuses the methods that must not run twice: commands and Git actions.

## Guard

- `TestARestartedKongDoesNotRunACommandASecondTime`
- `TestRetryAfterABrokenStreamSaysWhenItWasFirstSent`

## Not covered

With an older Kong on either side a command can still run twice. Until both have the fix, write scripts that restart Kong so that a second run does no harm.

## Lesson

Protection kept in memory ends with a restart. For whatever must happen only once, ask what the receiver knows after it restarted; when it does not know, it refuses and says so.
