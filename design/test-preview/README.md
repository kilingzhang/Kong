# MyGo test live picture-in-picture

## Usage

Run from the repository root:

```sh
./script/test.sh -v
```

The script runs `go test -count=1 ./...` so Go's test cache cannot skip
execution. You can also run `go test -count=1 -v .` directly.

On macOS, tests open the system picture-in-picture window by default; no extra
switch is needed. The first run compiles the helper app with `xcrun swiftc`;
later runs reuse the cache based on source hashes. This requires macOS 15 or
later and Xcode Command Line Tools; the current verification ran on macOS 27.
CI and other operating systems keep the assertions and do not try to create a
macOS window.

The system picture-in-picture window shows the current test name, action, frame
number, and rendered test image. Clicks and drag pointers are marked with blue
circles. The system play button pauses and resumes test advancement. The window
closes and the connection is cleaned up when the test ends; closing the window
manually fails the current desktop preview test. Pausing is still bounded by
`go test -timeout`.

## Implementation boundaries

- `preview_test.go` manages the preview process lifecycle.
- `internal/testpreview.Tester` wraps the public Tester API of MyGo v0.9.0.
  Existing assertions, hit testing, and state logic remain unchanged.
- `Advance` samples at 60 Hz over the same virtual interval and waits on
  wall-clock time so the frames are watchable. It does not inject wall-clock
  time into MyGo; slower machines may play below real time, and it does not
  promise 60 FPS.
- Frames travel over a per-run Unix socket. Each frame has a sequence number and
  acknowledgement, and no network service is involved.
- The Swift helper creates the system picture-in-picture window through Apple's
  `PiP.framework`. The window is hosted by `com.apple.PIPAgent`, not by a custom
  always-on-top `NSPanel`.
- `PiP.framework` is a private system framework and may need adaptation after
  system updates. This dependency is only for the local test tool; it is not
  linked into the Kong product and does not modify the MyGo module cache or
  dependency versions.
- Frames come from the MyGo software renderer. Real window glass, system input,
  font composition, and GPU behavior still need separate validation in the
  native app.

New tests use `testpreview.NewTester(t, view, width, height)` and call
`testpreview.Run(m.Run)` in `TestMain`. Unwrapped MyGo mutating methods can
still be called, but they should be followed immediately by
`tt.Show("action name")` to publish a checkpoint; read-only queries do not
publish another frame. A single `Click` keeps MyGo's internal hit check and
shows the frame after the action. Use `Press` and `Release` when both press and
release states need to be observed.

## Verification and failure notes

The initial `AVPictureInPictureController` and `AVSampleBufferDisplayLayer` path
produced frames normally, but the system window showed a black rectangle and
clipping. That path has been removed. The failed code and input frames are kept
in `evidence/failed-sample-buffer.swift.txt` and
`evidence/first-frame-debug.png`; they are not evidence of a pass. The WebKit
path could not enter PiP automatically and was also removed; the prototype is
kept as a failure record.

Final acceptance inspected the system `Picture in Picture` window directly, not
the `PIPPanel` host placeholder in the helper app. Both expanded and collapsed
sidebar states were observed, along with continuously updating frame numbers.
Test output is in `evidence/final-tests.txt`. Transport and clock regressions
cover line spans, error acknowledgements, close errors, pause/resume, animation
target-time consistency, and the existing click checks.
