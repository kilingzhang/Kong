# Shared folders used every file handle

## What happened

A chat worked in a large project of another computer. In the middle of its work no command started there any more: "too many open files". Kong on that computer could not start a program, open its own log or list a folder. Restarting Kong helped only for minutes, and because nothing could be started there, it could not be looked into or repaired from another computer either.

## Cause

A folder that is lent to a chat on another computer is watched for changes. macOS holds a file handle open for every file in a watched folder. The limit was 4,096 watched folders per chat, and nothing counted the files in them. Each chat that shares a folder also watches it by itself, and keeps doing so between its turns.

Measured: a project of 10,000 files took 10,207 handles for one chat, 20,414 for two and 30,621 for three. A Mac commonly allows one program 61,440.

Seen on the computer itself: the project had 24,441 folders and 258,319 files. Three and a half minutes after the server had started anew it held 65,546 handles, with 65,536 allowed. Nearly all were files of that project, each open twice, for two watches of the same folder. A restart therefore helps only for minutes.

## Why the tests missed it

They counted the single files that are watched, which had a limit, and never the handles of the process. Their projects had a few files and one chat.

## Fix

First, all watches of the process shared one budget of handles, and a folder that did not fit was followed file by file. That ended the failure, but most of a large project was not watched as a whole.

Then the watch itself changed. On macOS all chats in a folder share one stream of FSEvents, which covers a whole tree without a handle for each file. Only the files a chat reads or writes are still watched one by one, with at most a quarter of the handles, because FSEvents says nothing about a file that a program keeps open.

Last, a warning for whatever uses up the handles next. The server counts its open files every 10 seconds. From 80% on, the Devices page and the chats that need that computer say so. It holds 32 handles back for commands from other devices, so it can still be looked into when none is left.

## Guard

- `TestWatchingLeavesHandlesForEverythingElse`
- `TestFilesInUseShareABoundedNumberOfHandles`
- `TestSessionsShareOneWatchOfAProject`
- `TestALogThatStaysOpenIsReported`
- `TestCopiesOfTheProjectStayTrue`
- `TestACommandNamesWhatItChangedLast`
- `TestOthersLearnWhenOpenFilesRunLow`
- `TestAFullComputerStillRunsCommandsFromOthers`
- `TestAChatSaysThatItsComputerRunsOutOfOpenFiles`

## Not covered

- A file that a program keeps open and that the chat has only seen in a listing shows its new size after up to 30 seconds, when the comparison with the disk finds it.
- Something other than watching could still use up the handles. Kong then warns, but frees nothing by itself.
- Something that uses up a fifth of the handles within 10 seconds is faster than the warning.
- When all programs of a computer together use up the files of the whole system, Kong neither warns nor has any held back.

## Lesson

A limit has to count what runs out. Folders were counted, and handles ran out. A limit for one chat is none for the process.
