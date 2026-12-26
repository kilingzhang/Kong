# A message waited 30 seconds for a busy folder

## What happened

A chat worked on a project of a Windows computer. A message sent just after Kong restarted there waited 30 seconds, until the request for the folder ran out and a second one worked. The network was fine. Files in the project were changing at that moment.

## Cause

Before a folder is lent, every folder in it is watched for changes. On Windows the thread that begins a watch is also the one that delivers the changes. During the first walk nobody took the changes yet. After about 50 of them the thread waited for someone to take one, the walk waited for the thread, and both waited for good.

The same trap was known: changes are taken into a queue at once for this reason. The queue only began after the first walk.

## Why the tests missed it

No test changed files while a folder was being lent, and the tests run on a Mac, where beginning a watch does not wait for the delivery.

## Fix

The queue begins before the first watch.

## Guard

- `TestLeaseIsReadyWhileFilesChange` (it can only fail on Windows: build the package's tests for Windows and run them there after a change to the watcher)

## Not covered

The automatic tests do not run on Windows, so they do not notice if this comes back.

## Lesson

Whoever starts something that reports must take the reports from the first moment on, not once the preparation is done.
