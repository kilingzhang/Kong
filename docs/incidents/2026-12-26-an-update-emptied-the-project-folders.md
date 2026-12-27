# An update emptied the project folders of working chats

## What happened

Chats on a Mac worked on projects of a Windows computer. Kong.app was updated on the Mac while they ran. From that moment every one of these chats had an empty project folder: the agent could not open a single file or picture of the project and said so, and its instruction files were gone too. It stayed that way for the rest of the turn and for every later message, almost an hour, although the other computer was online the whole time. The agent worked around it through other tools.

Two agents wrote scripts into their empty folder in that time. The files landed on the Mac, not in the project, and a later mount would have hidden them.

## Cause

The project of another computer is mounted through a file system extension inside Kong.app. When the app is replaced, macOS ends every running copy of that extension and removes the mounts it answered. The server keeps running through such an update and was never told.

The server decided that a folder was usable from its own records: there is a mount on file and its connection to the other computer is alive. It never looked whether the system still had the mount. So it handed the empty folder to the agent again with every message.

The same update left the extension turned off in the system for 55 minutes, until somebody turned its switch on again in System Settings. Two earlier updates that day ejected the mounts as well and left the switch on. Why this one turned it off is not known.

The folder a project is mounted on was an ordinary folder the agent may write to, so without the mount its files went to the wrong computer and nothing said so.

## Why the tests missed it

The server tests mount nothing: a mount is a folder that cannot go away. The tests with a real mount always removed the mount through Kong itself, never from outside.

## Fix

A mount can now tell whether the system still has it, from the system's own list of mounts, and can be made again at the same path.

- A message checks the real mount. A folder the system removed is mounted anew before the agent starts, and a mount that cannot be made refuses the message with the reason.
- The server compares its mounts with the system's list every 5 seconds and puts back what is gone, so a running turn has its folder again within seconds. While nothing can be mounted it tries again after a wait that doubles up to a minute.
- Nothing can be written into the folder a project is mounted on while its mount is away: a program gets an error instead of leaving its files on the wrong computer.

- A chat whose computer has the extension turned off says so above the message box, on every device, with Set Up, which opens the switch on that computer. It shows while the agent works, not only once a message was refused, and goes away when the switch is on again. The app next to a server now hears at once when that server's own abilities change.
- `kong update install` and `kong update push` wait until no chat on the computer works in a folder of another computer, and say what they wait for. `--now` installs at once. The server's status carries the count as `folders_in_use`.
- A change to the extension's source now counts as a change of the server: the two are built into the same identity, so an update that brings a new extension restarts the server instead of leaving an old server with a new extension.

A mount is treated as gone only when the list showed it once and no longer does. A wrong "gone" would take the folder from under a working agent.

## Guard

- `TestAFolderTheSystemRemovedIsMountedAgain`
- `TestAVolumeIsGoneOnlyWhenTheListSaysSo`
- `TestRealFSKitMountComesBack` (skipped by default: it needs Kong.app installed and the extension on, see the spec)
- `TestTheStatusCountsChatsWorkingInAMountedFolder`
- `TestAnInstallWaitsForChatsInFoldersOfOtherComputers`
- `TestAChatSaysThatItsComputerCannotOpenTheFiles`
- `TestThisComputerSaysAtOnceThatItCannotOpenTheFiles`

## Not covered

- While the extension is off in the system, nothing can be mounted. The chat says so, and somebody still has to turn the switch on: Kong cannot do that itself. Outside of such a chat nothing on that computer points it out.
- The wait of an install needs a server that reports `folders_in_use`. A server older than this fix reports nothing, and the install goes ahead as before.
- Files that were written into a folder before this fix stay in it, and a subfolder made then can still be written to while the mount is away. Nothing deletes them, because under a mount that did not go away the same path is the project itself.
- On Linux a mount removed from outside is not noticed. Nothing there removes one by itself: it takes a command by hand.
- A program that was started inside the folder before it went away, such as a shell that stays open, keeps the folder that is gone. Programs started afterwards see the project again.
- Nobody replaced Kong.app under a running server in a test. The removal from outside stands in for it.

## Lesson

What the system can take away has to be asked from the system. A record that Kong made a thing says nothing about whether it is still there.
