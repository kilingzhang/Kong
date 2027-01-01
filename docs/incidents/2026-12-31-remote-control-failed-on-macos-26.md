# Remote control failed on macOS 26

## What happened

A phone that opened the desktop of a Mac with macOS 26.5 got no picture. Kong's server on that Mac quit a few seconds after each connection, started again, and quit again; everything else that ran on it was cut off each time. The phone only said that it was reconnecting. Once that was mended, apps opened on the phone with letters a quarter of their size.

## Cause

Two faults that nobody had met on the Mac where Kong is made, which has macOS 27.2.

- The sound encoder takes packets from the front of a `Data` and emptied it with `removeAll(keepingCapacity: true)`. On macOS 26 that call stops the whole program when `removeFirst` has just emptied the `Data`. The first full packet was enough, silence too.
- A short-lived helper sets the size of the screen that Kong makes for the phone. It used `CGDisplaySetDisplayMode`, which macOS takes back when the process that called it ends. The helper reported success and ended, so the screen fell back to 2160 x 3840 points.

## Why the tests missed it

No test gave the encoder any sound, and on the Mac that runs the tests the call is fine. The helper's answer was taken as proof of the size; nobody read the size again afterwards.

## Fix

The encoder starts a new `Data` when nothing is left. The helper changes the size for the whole login session. A change to a real screen still goes back when the server ends.

## Guard

None: the first fault shows only on macOS 26, and the second only with a screen that Kong adds to a real login session. The Swift test `testSoundGoesOnWhenAPacketEmptiesTheRing` in `internal/remotehost/swift` stops there without the fix. After a change to the encoder or to `VirtualDisplay.swift`, open an app from a phone against a VM with macOS 26.

## Not covered

macOS 13 to 15 were not tried, nor whether macOS 27 takes the size back as well: that would have added a screen to a Mac in use. The log says nothing when native code stops the server: the crash report of macOS names the wrong thread, and the one that failed is the one asleep in `usleep` inside `kong`.

## Lesson

Try remote control on the oldest macOS at hand as well. Read a setting back instead of trusting the call that made it.
