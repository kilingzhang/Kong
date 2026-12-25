# Any web page could control the simulator

## What happened

While Kong showed a simulator, any web page open in a browser on that computer could have controlled it. A review found it; no misuse is known. In a similar way a page could have read a dev server that Kong showed a preview of.

## Cause

Kong opens a port on the computer itself for such views. The simulator's helper refuses foreign pages, but Kong's port took requests from any page, added the ticket the server asks for, and the server replaced the page's origin with an accepted one. The preview told the dev server the name `localhost`, whatever name the page had used. "Only reachable from this computer" was taken for "only reachable by Kong".

## Why the tests missed it

They asked the port the way Kong's own page does. None asked as a stranger.

## Fix

The simulator's port answers only the page it served itself. The preview answers only under a name of this computer, and the dev server still sees the page's real origin. The other local ports were checked: each asks for a secret, or passes bytes on unchanged.

## Guard

- `TestDeviceViewerAnswersOnlyItsOwnPage`
- `TestPreviewPortRefusesABorrowedName`

## Not covered

Nothing finds a new port that lacks such a check. A port forwarded by hand is as open as the program behind it.

## Lesson

Every page in every browser can reach a local port. A proxy that adds a secret or rewrites who is asking takes over the check it bypasses. Test a port as a stranger too.
