# Repository Scan Coverage

Date: 2026-12-11. Scope: every Go package reported by
`go list ./...` on this tree (143 packages), the non-Go source trees, the four
locally forked SDK modules under `third_party/` that `go.mod` replaces, the
embedded asset trees, and the Tear harness itself. This file records how each
package was covered and where its findings are written down.

## Method

- **Tear models** (`*.tear.ts` in this directory) drive production code
  through `bridge/`, a Go `main` that imports the real packages and speaks
  line-delimited JSON. Each trial gets a fresh bridge process, so package
  state never leaks between trials. Models are run with `--runs`; failures
  shrink to a replay token.
- **Code review sweeps** covered the packages without a model: each package
  was read for state-machine, ordering, error-path, cache-invalidation, and
  concurrency defects, and every candidate was re-read in the current tree
  before being recorded.
- Findings that a model found are declared with `knownBug()` until fixed, so
  the rest of the model keeps running. `--masks run` turns them into
  failures. Findings 1-9 are listed in [README.md](README.md#findings); this
  file adds the findings from the final sweep.

Reproduce everything:

```sh
npm run build:bridge
npm test
```

## Model runs (2026-12-11)

| Model | Production packages exercised | Trials | Result |
| --- | --- | --- | --- |
| `batcher.tear.ts` | `internal/agentsvc` (delta batcher) | 200 | PASS |
| `binop.tear.ts` | `internal/agentsvc` (binary-op machine) | 200 | PASS (masked: finding 1) |
| `screen.tear.ts` | `internal/agentproto` (terminal screen) | 200 | PASS (masked: findings 2, 3) |
| `queue.tear.ts` | `internal/agentsvc` (queue, dedup, steer) | 200 | PASS |
| `stream.tear.ts` | `internal/agentsvc`, `internal/agentproto` | 200 | PASS |
| `sysev.tear.ts` | `internal/agentsvc` (system-event queue) | 200 | PASS |
| `drafts.tear.ts` | `internal/agentsvc` (draft store) | 200 | PASS |
| `citation.tear.ts` | `internal/citation`, `internal/promptref` | 100 | PASS |
| `sessionsearch.tear.ts` | `internal/sessionsearch` | 50 | PASS (masked: finding 8) |
| `agentproto.tear.ts` | `internal/agentproto` (system-event envelope) | 50 | PASS (masked: finding 9) |

## Package coverage

`model` means the package is exercised by a Tear model above. `review` means
the package was read in the sweep described in Method. `embed` means the
package only embeds static assets and has no runtime logic of its own.

### Root, commands, tooling

| Package | Coverage | Result |
| --- | --- | --- |
| `kong` (root) | review | Findings 17, 18, 19; R29 |
| `cmd/appleshare-probe` | review | no defect found |
| `cmd/kong` | review | no defect found |
| `cmd/kong-host` | review | no defect found |
| `internal/archlint` | review | no defect found |
| `script/archlint` | review | no defect found |
| `script/record-acp-replay` | review | dev tool, no defect found |
| `script/record-claude-replay` | review | dev tool, no defect found |
| `script/record-codex-replay` | review | dev tool, no defect found |
| `tear/bridge` | harness | written for this scan |

### Assets, generated code, fixtures

| Package | Coverage | Result |
| --- | --- | --- |
| `build/visual-fixture` | review | fixture tool, no defect found |
| `build/visual-fixture/dump` | review | fixture tool, no defect found |
| `locales` | generated | catalog regeneration is behind the working tree; see Notes |
| `resources` | embed | no logic |
| `resources/brand` | embed | no logic |
| `resources/kubai` | embed | no logic |
| `resources/preview-demos` | embed | no logic |
| `resources/ui` | embed | no logic |

### Agent protocol, citations, search

| Package | Coverage | Result |
| --- | --- | --- |
| `internal/agentproto` | model | Findings 2, 3, 9 |
| `internal/citation` | model | no defect found |
| `internal/promptref` | model | no defect found |
| `internal/sessionsearch` | model | Finding 8 |
| `internal/pathfmt` | review | Finding 10 |
| `internal/redact` | review | Finding 11 |
| `internal/previewfmt` | review | no defect found |
| `internal/protowire` | review | no defect found |
| `internal/agentinspect` | review | Finding 16 |
| `internal/configmeta` | review | no defect found |
| `internal/genui` | review | no defect found |
| `internal/kongproto` | review | no defect found |
| `internal/kongrpc` | review | no defect found |

### Agent services

| Package | Coverage | Result |
| --- | --- | --- |
| `internal/agentsvc` | model | Findings 1, 4-7; related notes R1-R8 |
| `internal/agentsvc/acp` | review | review notes R1, R2 |
| `internal/agentsvc/antigravity` | review | no defect beyond Finding 1 |
| `internal/agentsvc/claude` | review | no defect found |
| `internal/agentsvc/codex` | review | no defect found |
| `internal/agentsvc/ctrlmcp` | review | no defect found |
| `internal/agentsvc/fake` | review | test double, no defect found |
| `internal/agentsvc/mcpapp` | review | no defect found |
| `internal/agentsvc/pi` | review | review note R3 |
| `internal/agentsvc/remote` | review | review note R4 |
| `internal/agentsvc/sched/goal` | review | no defect found |
| `internal/agentsvc/sched/orchestrator` | review | review note R5 |
| `internal/agentsvc/sched/swarm` | review | no defect found |
| `internal/agentsvc/services` | review | review note R6 (downgraded) |
| `internal/agentsvc/worktree` | review | review note R7 |
| `internal/aiprovider` | review | no defect found |

### Server, storage, terminals

| Package | Coverage | Result |
| --- | --- | --- |
| `internal/kongd` | review | review note R8 |
| `internal/kongdb` | review | no defect found |
| `internal/servercli` | review | no defect found |
| `internal/serverui` | review | no defect found |
| `internal/sqlitero` | review | no defect found |
| `internal/termsvc` | review | Finding 15 |
| `internal/wsfs` | review | no defect found |
| `internal/wsfsclient` | review | no defect found |
| `internal/wsfsmount` | review | no defect found |
| `internal/workshopslot` | review | no defect found |
| `internal/creation` | review | review note R9 |
| `internal/workbench` | review | review note R10 |
| `internal/windowchrome` | review | no defect found |
| `internal/resourcediag` | review | no defect found |
| `internal/notices` | review | no defect found |

### Client, devices, gateway

| Package | Coverage | Result |
| --- | --- | --- |
| `internal/client/agentchat` | review | review note R11 |
| `internal/client/cloudmesh` | review | no defect found |
| `internal/client/gateway` | review | review notes R12-R16 |
| `internal/client/hostsys` | review | no defect found |
| `internal/client/mobile` | review | review note R17 |
| `internal/client/openapp` | review | no defect found |
| `internal/client/prefs` | review | no defect found |
| `internal/client/previewfs` | review | review note R18 |
| `internal/client/screenapp` | review | no defect found |
| `internal/client/viewerhtml` | review | no defect found |
| `internal/client/voice` | review | no defect found |
| `internal/clientcache` | review | no defect found |
| `internal/devicesvc` | review | review note R19 |
| `internal/daemonctl` | review | no defect found |
| `internal/binmgr` | review | no defect found |
| `internal/fdlimit` | review | no defect found |
| `internal/liveactivity` | review | part of R17 |
| `internal/mobilekeepalive` | review | no defect found |
| `internal/mobilevoice` | review | no defect found |
| `internal/usagesvc` | review | no defect found |
| `internal/usagesvc/limits` | review | no defect found |
| `internal/speech` | review | no defect found |

### Transports and remote hosts

| Package | Coverage | Result |
| --- | --- | --- |
| `internal/transport/appleshare` | review | review note R20 |
| `internal/transport/meshconn` | review | checked and rejected (see R21) |
| `internal/transport/meshjournal` | review | no defect found |
| `internal/transport/netproxy` | review | no defect found |
| `internal/transport/p2p` | review | no defect found |
| `internal/transport/portfwd` | review | review note R22 |
| `internal/transport/relay` | review | no defect found |
| `internal/transport/remotertp` | review | no defect found |
| `internal/transport/sshagent` | review | no defect found |
| `internal/transport/sshaskpass` | review | no defect found |
| `internal/transport/sshconfig` | review | no defect found |
| `internal/transport/sshtunnel` | review | no defect found |
| `internal/irohp2p` | review | no defect found |
| `internal/nodebridge` | review | no defect found |
| `internal/remotehost` | review | no defect found |
| `internal/remotehost/linuxhost` | review | no defect found |
| `internal/remotehost/winhost` | review | no defect found |
| `internal/remotehostsvc` | review | no defect found |
| `internal/remoteview` | review | no defect found |
| `internal/remoteview/mfdec` | review | no defect found |

### UI

| Package | Coverage | Result |
| --- | --- | --- |
| `internal/ui/browser` | review | no defect found |
| `internal/ui/chat` | review | no defect found |
| `internal/ui/chat/approvals` | review | no defect found |
| `internal/ui/chat/companion` | review | no defect found |
| `internal/ui/chat/gitpanel` | review | Findings 12, 13 |
| `internal/ui/chat/markdown` | review | no defect found |
| `internal/ui/chat/mcpapp` | review | no defect found |
| `internal/ui/chat/media` | review | no defect found |
| `internal/ui/chat/outbox` | review | no defect found |
| `internal/ui/chat/sidebar` | review | no defect found |
| `internal/ui/chat/toolcards` | review | no defect found |
| `internal/ui/chat/translation` | review | review note R23 |
| `internal/ui/chat/voice` | review | Finding 14 |
| `internal/ui/chat/wireinspector` | review | no defect found |
| `internal/ui/chat/worktree` | review | no defect found |
| `internal/ui/creation` | review | no defect found |
| `internal/ui/devices` | review | review notes R24, R25 |
| `internal/ui/explorer` | review | part of R18 |
| `internal/ui/kit` | review | no defect found |
| `internal/ui/orchestrator` | review | no defect found |
| `internal/ui/overview` | review | Finding 17 |
| `internal/ui/remotedesktop` | review | part of R20 |
| `internal/ui/settings` | review | review note R26 |
| `internal/ui/shell` | review | no defect found |
| `internal/ui/shortcuts` | review | no defect found |
| `internal/ui/simdevices` | review | review note R27 |
| `internal/ui/terminal` | review | no defect found |
| `internal/ui/threaddetails` | review | no defect found |
| `internal/ui/usage` | review | review note R28 |
| `internal/ui/workspace` | review | no defect found |

### Other

| Package | Coverage | Result |
| --- | --- | --- |
| `internal/applecloud` | review | no defect found |
| `internal/cosmos` | review | no defect found |
| `internal/customizations` | review | no defect found |
| `internal/imageeditor` | review | no defect found |
| `internal/labelmotion` | review | no defect found |
| `internal/pixelart` | review | no defect found |
| `internal/testpreview` | review | no defect found |
| `internal/testrpc` | review | no defect found |
| `internal/translate` | review | no defect found |

## Non-Go and forked-module coverage

The Go package list above does not include the Xcode/CI scripts, the Windows
driver, the Cloudflare Workers, the iOS Live Activity, or the `third_party/`
SDK forks (each fork is its own Go module, reached through `replace` in
`go.mod`). Those were reviewed separately.

| Path | Coverage | Result |
| --- | --- | --- |
| `App/main.c`, `App/Info.plist` | review | intentional stub replaced by the mygo build phase |
| `ci_scripts/*.sh` | review | Findings 20, 21 (fixed 2026-12-11) |
| `drivers/windows/kong-virtual-display/*` | review | Findings 26, 27 |
| `ios/KongLiveActivity/*.swift` | review | no defect found; attributes match the Go relay structs key for key |
| `services/apns-relay-worker/*` | review | Findings 22, 23 |
| `services/feedback-worker/*` | review | Findings 24, 25 |
| `third_party/acp-sdk-go` | review | Findings 28, 30 |
| `third_party/claude-sdk-go` | review | Findings 29, 30 |
| `third_party/codex-sdk-go` | review | no defect found |
| `third_party/fake-agent-sdk-go` | review | Finding 31 |
| `.github/workflows/ci.yml`, `mygo.json`, `project.yml` | config | build and release configuration; see Findings 20, 21 |
| `docs/`, `design/`, `PRODUCT.md`, `DESIGN.md` | prose | product and design documents, not code |

## Findings from the final sweep

Severity is what a user would feel, not how hard the code is to fix.

10. **A sibling path sharing the home-folder name is shortened as if it were
    the home folder.** `ShortenHomeInText`
    (`internal/pathfmt/pathfmt.go:35-59`) accepts any byte in
    `isHomePathBoundary` (`:88-95`), and that set includes `.`, `:`, `;`, and
    other punctuation. A sibling such as `/Users/name.txt` therefore becomes
    `~.txt`, and `/Users/name:8080` becomes `~:8080`, although the doc
    comment at `:31-34` says siblings are left alone. Medium-low severity:
    wrong paths in logs and error text.

11. **`UserPathsForHome` has no boundary, so the same sibling is corrupted a
    second way.** `internal/redact/redact.go:55-71` does
    `strings.ReplaceAll(out, cleanHome, "~")` (and the URL-escaped variant)
    with no path-name boundary, so `/Users/name.txt` becomes `~.txt`.
    Medium-low severity; it shares the trigger with finding 10.

12. **The branches list stays loading forever when the pane target changes
    during a fetch.** `RefreshPane`
    (`internal/ui/chat/gitpanel/controller.go:151-159`) bumps `gp.gen` and
    resets the diff cache when the root, server, or base ref changes, but it
    does not clear `gp.branchesLoading`. If a `FetchBranches` is in flight,
    its callback fails the `cur.gen != reqGen` guard at `:191` and returns
    before the only `branchesLoading = false` at `:194`. The fetch guard at
    `:184` then never passes again, `branchesRoot` stays at the old root, and
    that pane shows no branches until it is recreated. The fake host in
    `fake_host_test.go` runs callbacks synchronously, so tests cannot see the
    interleaving. High confidence; needs an async host to reproduce.

13. **An invalidated diff can be resurrected by an in-flight fetch.**
    `InvalidateRepo` (`controller.go:205-220`) replaces `gp.FileDiffs` and
    refreshes, but does not bump `gp.gen`. A `FetchDiff` already in flight
    passes the generation check at `:271`, finds no entry for the path in the
    new map, creates one at `:276`, and writes the pre-invalidation parsed
    diff into it at `:285-317`. The forced refresh then sees `Data != nil` at
    `:248` and does not fetch again, so the pane keeps showing stale content
    (for example after a turn changed the file). `FileDiffCache.gen` is
    written at `:253` but never read. Medium-high confidence; the window is
    between `InvalidateRepo` and the next diff fetch.

14. **A failed remote-audio fetch corrupts the active playback state.**
    When `PlayRemoteAudio` fails the RPC or size/stat check
    (`internal/ui/chat/voice/audio.go:306-323`), the error path sets
    `Playback.source` to the failed remote source and `errMsg`, but does not
    stop or clear the player that is still playing the previous audio.
    `AudioPlaybackState` (`playback.go:193-222`) keys on `source`, so the
    failed card reports `active=true, playing=true` with the previous audio's
    position, while the actually playing card reports inactive. Audio keeps
    playing while its card looks stopped; clicking it again restarts instead
    of pausing. High confidence.

15. **A failed terminal restart leaves an attached mirror permanently
    blank.** `Restart` (`internal/termsvc/session_pty.go:581-604`) clears
    `term`, `proc`, and `bridge`, resets the mirrors, and then returns the
    `startProcess` error without closing the session, marking it exited, or
    waking the mirror with a failure state. The mirror pump's `nextFrame`
    (`session_mirror_env.go:159-163`) treats `term == nil` as "wait, ok" and
    returns no frame, and nothing arms the timer; the viewer stream stays
    connected and blank until another successful restart or a disconnect.
    Trigger: the restarted command no longer resolves, or PTY creation fails
    after the old process is already gone. Medium confidence; deterministic
    once that failure happens.

16. **`agentinspect config --category` ignores `--limit`.** The flag help at
    `internal/agentinspect/config.go:50` says "maximum entries for search or
    category", but the category branch at `:83-97` returns every match and
    has no `limit` field, while the search branch at `:99-124` clamps to 50.
    Low severity: output-size contract only.

17. **The session overview consumes its focus-restore flag while it is still
    open, so closing it never restores focus.** `Start`
    (`internal/ui/overview/controller.go:38-48`) sets
    `FocusRestorePending`; `Stop` does not reset it. The main render calls
    `TakeFocusRestore()` (`main.go:746`) on every frame where the overview is
    not fully open (`main.go:693` only returns early at progress >= 0.999),
    so the first frame of the opening transition consumes the flag. Depending
    on whether the overview's `Focus(c)` has applied by then
    (`view.go:101-107`), the workspace composer either steals focus while
    the overview is up, or the flag is gone and the composer never gets focus
    back on close. Medium confidence; either branch is wrong, the branch
    taken depends on focus application timing. `Stop` should also clear
    `FocusHeld`, and the restore should be gated on `!Open`.

18. **A restored creation-snapshot layout installs a partial
    `OnDeleteBlock`.** `restoreCreationUISnapshot`
    (`creation_host.go:398-410`) builds a new `workspaceLayout` whose
    `OnDeleteBlock` only destroys explorer/git/right-panel panes and deletes
    the chat pane map entry. It omits the draft flush
    (`ApplyAgentPaneDraftToSession` + `SavePersistedPaneDraft`), right-panel
    selection and draft-tab cleanup, `paneMaps.paneTD`, and
    `term.DeleteBlock` that `deletePaneBlock` (`main.go:160-184`) performs.
    `workspaceHost.Layout()` only fills the hook when it is nil
    (`workspace_host.go:82-84`), so the partial closure survives for the
    life of that restored layout. Deleting a block then loses the pane draft
    and leaks the terminal PTY. Medium-high confidence.

19. **`RefreshServerStatus` is called off the UI thread from the remote
    permission action.** `TriggerSystemPermission`
    (`permissions_host.go:247-262`) runs `RefreshServerStatus()` in the
    background goroutine, outside the `RunOnMain` block that follows it. The
    function reads and writes `g.srv.Ops.Refreshing` and other `ServerRuntime`
    fields that the UI thread also touches, without a lock
    (`internal/client/gateway/server_reconnect.go:328-344`). Two calls can
    also pass the guard and start two refreshes. Low severity, real data
    race. The other callers are UI or gateway-event paths.

20. **The Xcode Cloud pre-build hook reads a file that no longer exists.**
    **Fixed 2026-12-11.** `ci_scripts/ci_pre_xcodebuild.sh:17` used to run
    `sed ... internal/kongd/protocol_constants.go`, but that file was removed
    in refactor `5265bb7a`; the constant now lives at
    `internal/kongproto/constants.go:96`. Under `set -euo pipefail` the failed
    command substitution aborted the script, so every Xcode Cloud build
    stopped before `xcodebuild` and no archive or TestFlight upload was
    produced. The fix points the extraction at
    `internal/kongproto/constants.go`, adds `|| true` so a future rename
    reaches the explicit check instead of aborting inside the substitution,
    and updates the messages to name `internal/kongproto`. Evidence: running
    `./ci_scripts/ci_pre_xcodebuild.sh` on this tree now prints
    `Kong 0.2.66-beta.4: mygo.json, Info.plist, and internal/kongproto agree`
    and exits 0.

21. **The iOS build and pre-build compare a prerelease version against its
    numeric short version.** **Fixed 2026-12-11.**
    `ci_pre_xcodebuild.sh:19` used to require `mygo.json`'s `version` to
    equal `CFBundleShortVersionString`, and `ci_scripts/build_ios_app.sh:105`
    required the built app's short version to equal the same `version`. The
    current tree has version `0.2.66-beta.4` and short version `0.2.66`, so
    both checks failed for every beta. Both scripts now compare the numeric
    short version: the pre-build hook derives `${version%%-*}`, which matches
    the release pipeline's `RELEASE_VERSION` rule
    (`script/publish-ios-testflight.py:27`), and the post-build check compares
    against the `short_version_cfg` it already computed and used for the
    extension. Evidence: the checks pass on the current `0.2.66-beta.4` tree,
    and the pre-build hook runs end to end with exit 0.

22. **The APNs relay buffers the whole request before enforcing its size
    limit.** `services/apns-relay-worker/src/index.ts:304-307` calls
    `await request.text()` and only then checks `MAX_REQUEST_BYTES`. The
    public, optionally tokenless endpoint can be made to buffer a very large
    body and re-encode it before the 413, risking isolate memory exhaustion.
    The Go relay reads through `http.MaxBytesReader`
    (`internal/transport/relay/apns.go:326`). Medium-low severity; a
    hardening gap rather than a functional break.

23. **The APNs JWT cache fingerprint ignores the key content.**
    `services/apns-relay-worker/src/index.ts:148-150` builds the fingerprint
    from key id, team id, and `pem.length`. P-256 PEM bodies have a fixed
    length, so replacing a wrong `APNS_PRIVATE_KEY_P8` with a correct one (or
    vice versa) while the ids stay the same reuses the cached token until
    `JWT_CACHE_MS` expires, and APNs answers 403 the whole time. Medium
    severity; up to 45 minutes of failed pushes after a secret fix.

24. **The feedback worker has no request-size or attachment-count cap.**
    `services/feedback-worker/src/index.ts:895-901` reads the entire body
    with `request.text()` and `normalizeAttachments` (`:248-286`) accepts any
    number and size of attachments; the only cap is the 15 MiB inline-image
    threshold at `:438`, which switches to a streaming upload rather than
    rejecting. The worker can be deployed without `FEEDBACK_APP_TOKEN`
    (`services/feedback-worker/README.md`), so a public caller can force large
    allocations and many GitHub API writes. Medium-low severity.

25. **Feedback crash dedup only looks at the first page.** The open-issue
    lookup uses `per_page=50` without pagination
    (`services/feedback-worker/src/index.ts:787`) and the incident-marker
    comment lookup uses `per_page=100` (`:819`). Once more than 50 open crash
    issues or 100 comments exist, a matching signature or incident is missed
    and a duplicate issue or comment is created, which the README's automatic
    dedup promise does not disclose. Low-medium severity.

26. **The virtual display never deletes monitor objects.**
    `DepartMonitorSlot` (`drivers/windows/kong-virtual-display/Driver.cpp:679-692`)
    calls `IddCxMonitorDeparture` and drops the handle without
    `WdfObjectDelete`, and the teardown loop at `:585-597` does the same. The
    IddCx contract requires deleting the monitor object after departure; the
    per-monitor context and WDF object therefore accumulate across resolution
    changes and connector hot-plugs for the life of the device. The arrival
    failure path at `:739-744` also calls `IddCxMonitorDeparture` on a monitor
    that never arrived instead of deleting it. Medium severity.

27. **The virtual display ignores device-interface and processor creation
    failures.** `EvtDeviceAdd` discards the status of
    `WdfDeviceCreateDeviceInterface` and `WdfDeviceCreateSymbolicLink`
    while returning `STATUS_SUCCESS` (`Driver.cpp:388-390`), so a failure
    leaves the display undiscoverable by `Winhost.dll` with no error. The
    swapchain processor stores the results of `CreateEventW` and
    `CreateThread` without checking them (`:444-445`); if the thread is not
    created, `Run` never executes the `WdfObjectDelete` for the swapchain at
    `:475` and the display stays black. Low severity; error paths only.

28. **The ACP SDK read-loop teardown waits on the child before failing
    pending calls.** `readStdoutLoop`'s defer
    (`third_party/acp-sdk-go/acp/client.go:664-696`) calls `c.pipes.Wait()`
    first, then `failAllPending`, `close(doneCh)`, and `onDisconnected`. If
    stdout reading stops while the child is still alive (the reachable case
    is a JSON-RPC line over the 16 MiB `MaxJSONRPCLineBytes`), the child can
    block on the now-unread pipe and never exit, so the wait never returns
    and the pending prompt is never failed. Commit `a43fc99f` moved the wait
    ahead of `failAllPending`, so this is a fork regression. High-confidence
    mechanism, lower trigger frequency; the Kong turn freezes until the user
    cancels.

29. **The Claude SDK has the same teardown ordering.**
    `third_party/claude-sdk-go/transport/transport.go:146-157` waits for the
    process before `failAllPending`, `close(doneCh)`, and `onExit`, so a
    bounded-line read error leaves control-request waiters parked and the
    exit callback unfired while the CLI keeps running. Medium confidence;
    same trigger class as finding 28.

30. **ACP and Claude stdin writes cannot be cancelled and block `Close`.**
    `writeJSONLine` holds `writeMu` across a blocking `Stdin.Write`
    (`third_party/acp-sdk-go/acp/client.go:825-838`,
    `third_party/claude-sdk-go/transport/transport.go:215-226`), while
    `Close` must take the same lock before it can close stdin or kill the
    process (`client.go:592-606`, `transport.go:318-336`). If the child stops
    reading stdin, the pipe fills, the write blocks forever holding the lock,
    and `Close` wedges; Kong's ACP close gives up after 5 seconds without
    killing, leaving the engine process and goroutine behind. Medium
    confidence; requires a non-reading child.

31. **The fake agent SDK discards the caller's context.**
    `third_party/fake-agent-sdk-go/fakeagent/client.go:589` derives the turn
    context from `context.Background()` instead of the `ctx` passed to
    `StartTurn`, so cancelling the caller's context is invisible to the
    script, `AwaitSteer`, and `StepDelay`. Tests that rely on turn-context
    cancellation through the fake engine cannot observe it, and cancelled
    turns keep running until `Close`. Low severity, test fidelity only.

### Earlier review notes

These were recorded during the earlier package sweeps. They were verified by
reading the current code at the time; line numbers may have drifted with
concurrent edits. They are kept here so the coverage record is complete.

- R1. `internal/agentsvc/acp/session_turn.go:118-128`: `deliveredDeveloperInstr`
  is set before `client.Prompt`; a failed prompt returns without rolling it
  back, so those instructions are not retried.
- R2. `internal/agentsvc/acp/session_turn_updates.go:19-23,74-90`: cancelled
  turns map to `interrupted` with a synthetic exit code 0, which lets
  `orchestrator_hooks.go:310-343` clear `consecutiveFailures`.
- R3. `internal/agentsvc/pi/driver.go:614-627,835-840`: the prompt-ack flag is
  cleared and the lock released before buffered start events are delivered;
  `SwitchModelInSession` errors are swallowed.
- R4. `internal/agentsvc/remote/driver.go:475-510,539-590`: `StartTurn` writes
  back runtime mode/model/effort/service tier; `SteerTurn` computes them but
  does not persist them, so a steer that changes them affects only that one
  request.
- R5. `internal/agentsvc/sched/orchestrator/orchestrator_hooks.go:91-108,189`:
  plan-mode tool matching compares against the bare `enter_plan_mode` name and
  misses the namespaced `mcp__kong__plan_enter`; phase enforcement in the tool
  handlers limits the impact to invocation counting.
- R6. `internal/agentsvc/services/store.go:54-68` (downgraded): the
  `path+".tmp"` write is not atomic against a crash, but the callers hold the
  manager mutex, so no in-process interleaving was found.
- R7. `internal/agentsvc/worktree/manager.go:478-485` and
  `manager_reclaim.go:274-279`: a lease save failure returns a zero lease
  while the in-memory entry and disk worktree remain, and `Release` deletes
  memory before the save, so a failed save can resurrect a released lease
  after restart (`loadStore` does not prune).
- R8. `internal/kongd/turn_overlays.go:145-181,243-250`: state is marshaled
  under `s.mu` but the file write happens after unlock under `ioMu`, so two
  updates can land out of order and persist an older snapshot.
- R9. `internal/creation/patchstack.go:178-181`: the
  `ActiveWorkingVersion` error is discarded, so a stack can be written for the
  wrong working version.
- R10. `internal/workbench/markdown_normalize.go:60-74,121-142`: fenced code
  detection accepts up to three leading spaces but not a blockquote prefix,
  so links inside a `> ``` ` fence are rewritten as chat links.
- R11. `internal/client/agentchat/scheduled_tasks.go:128-158`: the `timeout`
  parameter is unused (`context.Background()`), so a hung call never times
  out.
- R12. `internal/client/gateway/client_cache.go:529-567`: `CacheDirty` is
  cleared before the async `SaveSession`; save errors are dropped and
  `CloseClientCache` does not flush pending writes.
- R13. `internal/client/gateway/mesh_agent_sync.go:89-113,677-716`: a resync
  snapshot is applied via `RecordServerAgentIndex` without the revision check
  the event path uses (`mesh_events.go:25-38`), so an older snapshot can
  overwrite a newer index.
- R14. `internal/client/gateway/profile_sync.go:161-167` and
  `ApplyServerLive`: `PushMeshProfileAsync` returns when the profile is not
  loaded without setting a dirty flag, and a later `ApplyServerLive` can
  overwrite local preferences.
- R15. `internal/client/gateway/bootstrap_store.go:285-357`: when a host ID
  changes, the token is stored under the new account but the old Keychain
  account is never deleted.
- R16. `internal/client/gateway/cli_runtimes_rpc.go:340-390`: the `timeout`
  argument is ignored (`context.Background()`), and a generation mismatch
  returns before `SetCLIRuntimeReqBusy(driver, false)`, leaving the driver
  marked busy.
- R17. `internal/client/mobile/live_activity.go:435-470,479-496`: `lastSnap`
  is set before `svc.Update`, the error is discarded, and the visible-equal
  check ignores `UpdatedAt`, so a failed update is never retried.
- R18. `internal/client/previewfs/git.go:35-81` and
  `internal/ui/explorer/preview_loader.go:24-32`: the git status cache is
  keyed by path and mtime only; git actions do not change mtime and nothing
  invalidates `filePreviewGitCache`, so the badge can stay stale.
- R19. `internal/devicesvc/service_configure.go:33-42`: settings are mutated
  before `saveSettingsLocked` and not rolled back when the save fails.
- R20. `internal/transport/appleshare/session.go:707-721` and
  `framebuffer.go:175-229`: `Close` can run `zr.close()` while `Run` is
  inside `readZRLE`/`readZlibRaw` with no lock on `zlibStream.r`; the UI calls
  it from a goroutine (`internal/ui/remotedesktop/appleshare_session.go:127`).
- R21. `internal/transport/meshconn`: the parked-datagram-reader suspicion was
  checked and rejected; `peerLink.Done()` returns the current `conn.done`,
  which closes on disconnect, so the loop recovers through
  `linkStateWait`. Not a defect.
- R22. `internal/transport/portfwd/listener.go:274-289`: any `Accept` error
  ends the accept loop and closes `rule.done`, but the rule stays in
  `m.rules` and is still reported by `List()`.
- R23. `internal/ui/chat/translation/rpc.go:118-218`: the models and test
  callbacks have no target guard; a stale target's response writes into the
  shared `TestProbe`/`AutoResolved*` that the new target renders.
- R24. `internal/ui/devices/connections_monitor.go:215-250`: close/reopen has
  no run generation, so an old callback can clear `Loading` and write stale
  ingress/media state.
- R25. `internal/ui/devices/remotehost_settings.go:55-92,110-145`: on a
  generation mismatch the callback returns before clearing
  `BusyPerm`/`UnlockBusy`.
- R26. `internal/ui/settings/binary_runtimes.go:100-170,265-325`: the
  `timeout` argument is ignored and a generation mismatch leaves
  `BinaryLoading`/`BinaryReqBusy`/Agy flags set.
- R27. `internal/ui/simdevices/state.go:507-538`: the forced `device.detail`
  path bypasses dedup and has no per-key token, so an older response can
  overwrite a newer one.
- R28. `internal/ui/usage/controller.go:546-600,636-720`: on a generation
  mismatch the function returns before clearing `SummaryLoading`/`LimitsLoading`;
  later fetches then skip those hosts and the spinner stays forever.
- R29. `mobile_host.go:216-241`: the `hostCards` cache signature mixes only
  `len(rds)`, not the RD identities, so swapping one device for another with
  the same count can reuse stale cards. Low severity.

## Notes

- `go test ./locales` currently fails because `catalog_gen.go` is older than
  the working-tree `locales/en.json` and `zh-Hans.json` (10 missing
  `agentMcpApp*` keys). Those three files are uncommitted edits from a
  concurrent session; this scan did not change or regenerate them.
- Root UI behavior (Findings 17 and 18) was verified by reading the render and
  boot paths. It was not exercised in a running app during this scan.
- The non-Go findings (20-31) were verified by reading the current scripts,
  Worker sources, driver, and SDK forks. The Cloudflare Workers were not
  deployed, the Windows driver was not loaded, and no Xcode Cloud build was
  run; the trigger and failure mechanism are established from the code, not
  from a live reproduction.
- `third_party/acp-sdk-go` and `third_party/claude-sdk-go` are local forks.
  Finding 28 is a regression introduced by a Kong commit (`a43fc99f`), so the
  fix belongs in the fork, not in the upstream project.
- `internal/transport/meshconn` was suspected during the sweep and then
  cleared (R21). It is listed so the same hypothesis is not re-investigated.

