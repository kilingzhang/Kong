# A turn was stopped although the project's computer was answering

## What happened

An agent worked on a project that lives on another computer. Kong stopped the turn because that computer seemed to be gone. It had answered lookups and commands the whole time.

## Cause

The agent's computer renews its hold on the project folder now and then. That renewal travelled in the lane with the lowest priority, so on a slow line its reply waited behind the file data of the same computer. Nine renewals in a row ran out of time, and Kong took silence on one kind of request for the absence of the computer.

## Why the tests missed it

They tested a computer that is there and one that is gone, not one that is there and busy on a slow line.

## Fix

The automatic stop is gone. While the computer is away, the agent's calls fail with a text that names it and says to try again, and the turn goes on. The renewal goes before file data.

## Guard

- `TestATurnGoesOnWhileTheProjectsComputerIsAway`
- `TestTheRenewalOfALentFolderGoesBeforeItsFiles`

## Not covered

The project's computer decides the lane of its reply, so it needs the fix as well.

## Lesson

Kong does not throw away work because something is silent; the person decides that. A sign of life must not wait behind the traffic it vouches for. Same family: [time limits that cut off good work](2026-12-23-time-limits-cut-off-good-work.md).
