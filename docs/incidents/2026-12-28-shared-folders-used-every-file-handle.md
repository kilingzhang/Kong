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

All watches of the process share one budget: folders take at most half of the handles Kong may have, and single files a quarter. A folder that does not fit is not watched as a whole, and one that grows too large is given up. Both are followed the way build output always was: file by file as the chat uses them, and by comparison.

## Guard

- `TestWatchingLeavesHandlesForEverythingElse`
- `TestProcessWatchBudgetKeepsAQuarterFree`
- `TestWSFSGivesUpAFolderThatGrowsTooLarge`
- `TestWSFSCountsAFileThatWentAwayNoLonger`

## Not covered

- Chats that share the same folder still watch it once each. When the budget is used up, a chat that comes later asks its host more often, which is slower over a long way.
- Something other than watching could still use up the handles.

## Lesson

A limit has to count what runs out. Folders were counted, and handles ran out. A limit for one chat is none for the process.
