# Repository Scan Coverage

Date: 2026-12-11, expanded 2026-12-12. Scope: every Go package reported by
`go list ./...` on this tree (143 packages), the non-Go source trees, the four
locally forked SDK modules under `third_party/` that `go.mod` replaces, the
embedded asset trees, and the Tear harness itself. This file records how each
package was covered and where its findings are written down. The
2026-12-12 expansion added direct models for six more stateful packages
(portfwd, clientcache, profilesync, worktree, termsvc, gitpanel); a second
2026-12-12 pass added the scheduler modules (goal, orchestrator) and the
offline outbox controller.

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
- Every finding recorded here except R6 (downgraded) and R21 (rejected) was
  fixed on 2026-12-12; each entry below states the fix and its evidence.

Reproduce everything:

```sh
npm run build:bridge
npm test
```

## Model runs (2026-12-11)

| Model | Production packages exercised | Trials | Result |
| --- | --- | --- | --- |
| `batcher.tear.ts` | `internal/agentsvc` (delta batcher) | 200 | PASS |
| `binop.tear.ts` | `internal/agentsvc` (binary-op machine) | 200 | PASS (finding 1, fixed 2026-12-12) |
| `screen.tear.ts` | `internal/agentproto` (terminal screen) | 200 | PASS (findings 2, 3, fixed 2026-12-12) |
| `queue.tear.ts` | `internal/agentsvc` (queue, dedup, steer) | 200 | PASS |
| `stream.tear.ts` | `internal/agentsvc`, `internal/agentproto` | 200 | PASS |
| `sysev.tear.ts` | `internal/agentsvc` (system-event queue) | 200 | PASS |
| `drafts.tear.ts` | `internal/agentsvc` (draft store) | 200 | PASS |
| `citation.tear.ts` | `internal/citation`, `internal/promptref` | 100 | PASS |
| `sessionsearch.tear.ts` | `internal/sessionsearch` | 50 | PASS (finding 8, fixed 2026-12-12) |
| `agentproto.tear.ts` | `internal/agentproto` (system-event envelope) | 50 | PASS (finding 9, fixed 2026-12-12) |

On 2026-12-12 every `knownBug()` mask was removed and each model was rerun
at 50 trials: all ten models above pass unmasked, `smoke.tear.ts` passes,
and the models now assert the fixed behavior directly.

## Model runs (2026-12-12 coverage expansion)

| Model | Production packages exercised | Trials | Result |
| --- | --- | --- | --- |
| `portfwd.tear.ts` | `internal/transport/portfwd` (listener manager) | 100 | PASS |
| `clientcache.tear.ts` | `internal/clientcache` (mirror store) | 50 | PASS |
| `profilesync.tear.ts` | `internal/client/gateway` (ProfileSync) | 50 | PASS |
| `worktree.tear.ts` | `internal/agentsvc/worktree` (lease manager) | 30 | PASS |
| `termsvc.tear.ts` | `internal/termsvc` (terminal service) | 30 | PASS |
| `gitpanel.tear.ts` | `internal/ui/chat/gitpanel` (changes controller) | 30 | PASS |

The expansion models found no new product defects. `profilesync.tear.ts` was
rewritten during the expansion to track the ProfileSync server base separately
from the projected client profile and the fake gateway, which made the dirty
reconciliation and zero-revision pre-hydration predictions exact; the earlier
approximation had produced a model-side failure at 50 trials.

## Model runs (2026-12-12 scheduler and outbox expansion)

| Model | Production packages exercised | Trials | Result |
| --- | --- | --- | --- |
| `orchestrator.tear.ts` | `internal/agentsvc/sched/orchestrator` (phase machine, gates) | 100 | PASS |
| `goal.tear.ts` | `internal/agentsvc/sched/goal` (goal lifecycle, budgets, routing) | 100 | PASS |
| `outbox.tear.ts` | `internal/ui/chat/outbox` (offline queue controller) | 100 | PASS |

These models found no new product defects; three mismatches were defects in
the throwaway bridge reply shapes (a missing resume start prompt and two
classification fields), not in the production packages. The goal model now
also covers swarm deferral and `ResumeOnWake`, and the outbox model reproduces
Go slice-range aliasing while `DrainForAllConnected` removes entries during
synchronous dispatch. `orchestrator.tear.ts` covers slot combinations, soft
gates (two failures, cadence, user interjection, force review), `plan_enter` /
`plan_exit` payloads, executor/planner prompt selection (including the
`plan_review_user` trigger), approval interception, and crash healing.

## Package coverage

`model` means the package is exercised by a Tear model above. `review` means
the package was read in the sweep described in Method. `review + model` means
a model directly exercises part of the package and the rest was read in the
sweep. `embed` means the package only embeds static assets and has no runtime
logic of its own.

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
| `internal/agentsvc/sched/goal` | review + model | PASS (`goal.tear.ts`) |
| `internal/agentsvc/sched/orchestrator` | review + model | PASS (`orchestrator.tear.ts`); review note R5 |
| `internal/agentsvc/sched/swarm` | review | no defect found |
| `internal/agentsvc/services` | review | review note R6 (downgraded) |
| `internal/agentsvc/worktree` | model | PASS (`worktree.tear.ts`); review note R7 |
| `internal/aiprovider` | review | no defect found |

### Server, storage, terminals

| Package | Coverage | Result |
| --- | --- | --- |
| `internal/kongd` | review | review note R8 |
| `internal/kongdb` | review | no defect found |
| `internal/servercli` | review | no defect found |
| `internal/serverui` | review | no defect found |
| `internal/sqlitero` | review | no defect found |
| `internal/termsvc` | model | PASS (`termsvc.tear.ts`); Finding 15 |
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
| `internal/client/gateway` | review + model | PASS (`profilesync.tear.ts`); review notes R12-R16 |
| `internal/client/hostsys` | review | no defect found |
| `internal/client/mobile` | review | review note R17 |
| `internal/client/openapp` | review | no defect found |
| `internal/client/prefs` | review | no defect found |
| `internal/client/previewfs` | review | review note R18 |
| `internal/client/screenapp` | review | no defect found |
| `internal/client/viewerhtml` | review | no defect found |
| `internal/client/voice` | review | no defect found |
| `internal/clientcache` | model | PASS (`clientcache.tear.ts`); no defect found |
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
| `internal/transport/portfwd` | model | PASS (`portfwd.tear.ts`); review note R22 |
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
| `internal/ui/chat/gitpanel` | model | PASS (`gitpanel.tear.ts`); Findings 12, 13 |
| `internal/ui/chat/markdown` | review | no defect found |
| `internal/ui/chat/mcpapp` | review | no defect found |
| `internal/ui/chat/media` | review | no defect found |
| `internal/ui/chat/outbox` | review + model | PASS (`outbox.tear.ts`); `render.go` reviewed |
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
    the home folder.** **Fixed 2026-12-12.** `ShortenHomeInText`
    (`internal/pathfmt/pathfmt.go`) used to accept any byte in
    `isHomePathBoundary`, including `.`, `:`, `;`, and other punctuation, so
    a sibling such as `/Users/name.txt` became `~.txt` and
    `/Users/name:8080` became `~:8080`, although the doc comment says
    siblings are left alone. The boundary check now accepts punctuation only
    when it ends the path (end of text, whitespace, or a hard boundary), and
    the exported `ReplaceHomeInText` shares the rule with callers. Tests
    cover `home+".txt"` and `home+":8080"`. Medium-low severity: wrong paths
    in logs and error text.

11. **`UserPathsForHome` has no boundary, so the same sibling is corrupted a
    second way.** **Fixed 2026-12-12.** `internal/redact/redact.go` used to do
    `strings.ReplaceAll(out, cleanHome, "~")` (and the URL-escaped variant)
    with no path-name boundary, so `/Users/name.txt` became `~.txt`.
    Redaction now applies the same end-of-path boundary rule as finding 10;
    the rule is inlined because the layer rules forbid importing
    `internal/pathfmt` from `internal/redact`.
    `TestUserPathsLeavesLongerSiblingNamesIntact` covers it. Medium-low
    severity; it shares the trigger with finding 10.

12. **The branches list stays loading forever when the pane target changes
    during a fetch.** **Fixed 2026-12-12.** `RefreshPane`
    (`internal/ui/chat/gitpanel/controller.go`) used to bump `gp.gen` and
    reset the diff cache when the root, server, or base ref changed without
    clearing `gp.branchesLoading` or `branchesRoot`. A `FetchBranches` in
    flight then failed the generation guard and returned before the only
    `branchesLoading = false`, so the pane showed no branches until it was
    recreated. The root-change path now resets the branch state, and the test
    host can hold and flush callbacks so the interleaving is covered.
    High confidence; needs an async host to reproduce.

13. **An invalidated diff can be resurrected by an in-flight fetch.**
    **Fixed 2026-12-12.** `InvalidateRepo` (`controller.go`) used to replace
    `gp.FileDiffs` and refresh without bumping `gp.gen`, so a `FetchDiff`
    already in flight passed the generation check, recreated an entry in the
    new map, and wrote the pre-invalidation parsed diff into it; the forced
    refresh then saw `Data != nil` and kept showing stale content. The
    callback now checks the entry identity before writing, and the unused
    `FileDiffCache.gen` field was removed. Medium-high confidence; the window
    is between `InvalidateRepo` and the next diff fetch.

14. **A failed remote-audio fetch corrupts the active playback state.**
    **Fixed 2026-12-12.** When `PlayRemoteAudio` failed the RPC or size/stat
    check (`internal/ui/chat/voice/audio.go`), the error path used to point
    `Playback.source` at the failed remote source without stopping the player
    that was still playing the previous audio, so the failed card reported
    `active=true, playing=true` while the actually playing card looked
    stopped. `PlaybackState` now keeps a bounded `errs` map keyed by source;
    an error is attached to the failed source and no longer overwrites the
    active playback state. High confidence.

15. **A failed terminal restart leaves an attached mirror permanently
    blank.** **Fixed 2026-12-12.** `Restart`
    (`internal/termsvc/session_pty.go`) used to clear `term`, `proc`, and
    `bridge`, reset the mirrors, and return the `startProcess` error without
    closing the session, marking it exited, or waking the mirror with a
    failure state; the mirror pump treats `term == nil` as "wait", so the
    viewer stayed connected and blank. The error path now calls
    `markSpawnFailed`, which marks the session exited and wakes the mirror
    with the failure. `session_restart_test.go` covers it. Medium confidence;
    deterministic once that failure happens.

16. **`agentinspect config --category` ignores `--limit`.** **Fixed
    2026-12-12.** The flag help at `internal/agentinspect/config.go` says
    "maximum entries for search or category", but the category branch used to
    return every match with no `limit` field, while the search branch clamped
    to 50. The category branch now applies the same `clampLimit` (cap 50) and
    reports `count`, `total`, and `limit`. Low severity: output-size contract
    only.

17. **The session overview consumes its focus-restore flag while it is still
    open, so closing it never restores focus.** **Fixed 2026-12-12.**
    `Start` (`internal/ui/overview/controller.go`) sets
    `FocusRestorePending`, and the main render called `TakeFocusRestore()` on
    every frame where the overview was not fully open, so the first frame of
    the opening transition consumed the flag. `TakeFocusRestore` now returns
    false while `Open`; the flag survives the opening transition and is
    consumed once after `Stop`. Medium confidence; either branch of the old
    timing was wrong.

18. **A restored creation-snapshot layout installs a partial
    `OnDeleteBlock`.** **Fixed 2026-12-12.** `restoreCreationUISnapshot`
    (`creation_host.go`) built a new `workspaceLayout` whose `OnDeleteBlock`
    only destroyed explorer/git/right-panel panes and deleted the chat pane
    map entry. It omitted the draft flush, right-panel selection and
    draft-tab cleanup, `paneMaps.paneTD`, and `term.DeleteBlock` that
    `deletePaneBlock` performs. `workspaceHost.Layout()` only fills the hook
    when it is nil, so the partial closure survived for the life of that
    layout, and deleting a block lost the pane draft and leaked the terminal
    PTY. The restored layout now installs the same
    `ParkSideChatPanesForClosingBlock` and `deletePaneBlock` hooks as the
    normal layout. Medium-high confidence.

19. **`RefreshServerStatus` is called off the UI thread from the remote
    permission action.** **Fixed 2026-12-12.** `TriggerSystemPermission`
    (`permissions_host.go`) ran `RefreshServerStatus()` in the background
    goroutine, outside the `RunOnMain` block that follows it, although the
    function reads and writes `ServerRuntime` fields that the UI thread also
    touches without a lock, and two calls could pass the guard and start two
    refreshes. The refresh now runs inside `RunOnMain` after
    `runRemotePermissionAction`, matching the other callers. Low severity,
    real data race.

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
    limit.** **Fixed 2026-12-12.** `services/apns-relay-worker/src/index.ts`
    called `await request.text()` and only then checked
    `MAX_REQUEST_BYTES`, so the public, optionally tokenless endpoint could
    be made to buffer a very large body before the 413. The Worker now reads
    through `readBodyWithinLimit`, which rejects a declared oversized
    `content-length` and streams the body with a running byte cap, cancelling
    the reader once the cap is passed, mirroring the Go relay's
    `http.MaxBytesReader`. Medium-low severity; a hardening gap rather than a
    functional break.

23. **The APNs JWT cache fingerprint ignores the key content.** **Fixed
    2026-12-12.** `services/apns-relay-worker/src/index.ts` built the
    fingerprint from key id, team id, and `pem.length`. P-256 PEM bodies
    have a fixed length, so replacing a wrong `APNS_PRIVATE_KEY_P8` with a
    correct one (or vice versa) while the ids stayed the same reused the
    cached token until `JWT_CACHE_MS` expired, and APNs answered 403 the
    whole time. The fingerprint now includes a SHA-256 digest of the PEM.
    Medium severity; up to 45 minutes of failed pushes after a secret fix.

24. **The feedback worker has no request-size or attachment-count cap.**
    **Fixed 2026-12-12.** `services/feedback-worker/src/index.ts` read the
    entire body with `request.text()`, and `normalizeAttachments` accepted any
    number and size of attachments; the only limit was the 15 MiB
    inline-image threshold, which switched to a streaming upload rather than
    rejecting. The body now goes through `readBodyWithinLimit` with
    `MAX_FEEDBACK_JSON_BYTES`, and `normalizeAttachments` enforces
    `MAX_INLINE_ATTACHMENTS` plus per-attachment and total inline byte caps,
    rejecting oversized input. Medium-low severity.

25. **Feedback crash dedup only looks at the first page.** **Fixed
    2026-12-12.** The open-issue lookup used `per_page=50` without
    pagination, and the incident-marker comment lookup used `per_page=100`.
    Once more than 50 open crash issues or 100 comments existed, a matching
    signature or incident was missed and a duplicate issue or comment was
    created. Both lookups now page through GitHub results
    (`GITHUB_PER_PAGE = 100`, `MAX_GITHUB_LIST_PAGES` cap, following the
    `Link` header or the next numbered page while the current page is full).
    Low-medium severity.

26. **The virtual display never deletes monitor objects.** **Fixed
    2026-12-12.** `DepartMonitorSlot`
    (`drivers/windows/kong-virtual-display/Driver.cpp`) called
    `IddCxMonitorDeparture` and dropped the handle without
    `WdfObjectDelete`, and the teardown loop did the same, so the per-monitor
    context and WDF object accumulated across resolution changes and
    connector hot-plugs. `DepartMonitorSlot` now captures the monitor,
    clears the slot, calls `IddCxMonitorDeparture`, and then deletes the
    object; the teardown loop goes through the same helper. The arrival
    failure path deletes a monitor that never arrived instead of calling
    departure on it. Not compiled on macOS (no WDK); verified by reading the
    code. Medium severity.

27. **The virtual display ignores device-interface and processor creation
    failures.** **Fixed 2026-12-12.** `EvtDeviceAdd` discarded the status of
    `WdfDeviceCreateDeviceInterface` and `WdfDeviceCreateSymbolicLink` while
    returning `STATUS_SUCCESS`, leaving the display undiscoverable with no
    error; both statuses are now checked and a failure fails device add. The
    swapchain processor creates its worker only after `CreateEventW` succeeds
    and exposes `IsValid()`; `AssignSwapChain` deletes the swap chain when the
    processor is invalid, so a failed thread creation no longer leaves the
    display black and the swapchain leaked. Not compiled on macOS. Low
    severity; error paths only.

28. **The ACP SDK read-loop teardown waits on the child before failing
    pending calls.** **Fixed 2026-12-12.** `readStdoutLoop`'s defer called
    `c.pipes.Wait()` first, then `failAllPending`, `close(doneCh)`, and
    `onDisconnected`. If stdout reading stopped while the child was still
    alive (a JSON-RPC line over `MaxJSONRPCLineBytes`), the child could block
    on the now-unread pipe and never exit, so the wait never returned and the
    pending prompt was never failed; commit `a43fc99f` introduced this fork
    regression. The teardown now fails pending calls, closes `doneCh`, and
    notifies `onDisconnected` before reaping the child asynchronously,
    recording the exit status in `closeErr` when this side owns the child.
    `TestPendingCallsFailBeforeProcessWait` covers the order. High-confidence
    mechanism, lower trigger frequency; the Kong turn freezes until the user
    cancels.

29. **The Claude SDK has the same teardown ordering.** **Fixed 2026-12-12.**
    `third_party/claude-sdk-go/transport/transport.go` waited for the process
    before `failAllPending`, `close(doneCh)`, and `onExit`, so a bounded-line
    read error left control-request waiters parked and the exit callback
    unfired while the CLI kept running. It now fails pending calls, closes
    `doneCh`, and fires `onExit` before reaping the process, matching the ACP
    SDK. `TestControlCallsFailBeforeProcessWait` covers it. Medium
    confidence; same trigger class as finding 28.

30. **ACP and Claude stdin writes cannot be cancelled and block `Close`.**
    **Fixed 2026-12-12.** `writeJSONLine` held `writeMu` across a blocking
    `Stdin.Write` (`third_party/acp-sdk-go/acp/client.go`,
    `third_party/claude-sdk-go/transport/transport.go`), while `Close` had to
    take the same lock before it could close stdin or kill the process. If
    the child stopped reading stdin, the pipe filled, the write blocked
    holding the lock, and `Close` wedged; Kong's ACP close gave up after 5
    seconds without killing, leaving the engine process and goroutine behind.
    `Close` now uses `writeMu.TryLock`; when a stuck write holds the lock, it
    takes the kill path instead of waiting.
    `TestCloseDoesNotBlockOnStuckWrite` covers it in both modules. Medium
    confidence; requires a non-reading child.

31. **The fake agent SDK discards the caller's context.** **Fixed
    2026-12-12.** `StartTurn`
    (`third_party/fake-agent-sdk-go/fakeagent/client.go`) derived the turn
    context from `context.Background()` instead of the `ctx` passed to
    `StartTurn`, so cancelling the caller's context was invisible to the
    script, `AwaitSteer`, and `StepDelay`. The turn context is now derived
    from the caller's `ctx` through `context.WithCancel`, with a nil guard;
    `TestStartTurnPropagatesCallerCancellation` covers it. Low severity, test
    fidelity only.

### Earlier review notes

These were recorded during the earlier package sweeps. They were verified by
reading the current code at the time; line numbers may have drifted with
concurrent edits. They are kept here so the coverage record is complete.
Every note except R6 and R21 was fixed on 2026-12-12.

- R1. `internal/agentsvc/acp/session_turn.go`: `deliveredDeveloperInstr` was
  set before `client.Prompt`, and a failed prompt returned without rolling it
  back, so those instructions were not retried. **Fixed 2026-12-12:** the flag
  is rolled back when the prompt was not sent.
- R2. `internal/agentsvc/acp/session_turn_updates.go`: cancelled turns mapped
  to `interrupted` with a synthetic exit code 0, which let
  `orchestrator_hooks.go` clear `consecutiveFailures`. **Fixed 2026-12-12:**
  the exit code is now derived from the outcome (completed → 0, failed → 1,
  interrupted → nil).
- R3. `internal/agentsvc/pi/driver.go`: the prompt-ack flag was cleared and
  the lock released before buffered start events were delivered, and
  `SwitchModelInSession` errors were swallowed. **Fixed 2026-12-12:** buffered
  start events drain behind a `flushingStartEvents` flag before the ack is
  cleared, and `releaseUnstartedTurn` frees a turn whose model switch failed.
- R4. `internal/agentsvc/remote/driver.go`: `StartTurn` wrote back runtime
  mode/model/effort/service tier, while `SteerTurn` computed them but did not
  persist them. **Fixed 2026-12-12:** `SteerTurn` now persists all four; the
  driver test covers it.
- R5. `internal/agentsvc/sched/orchestrator/orchestrator_hooks.go`: plan-mode
  tool matching compared against the bare `enter_plan_mode` name and missed
  namespaced names such as `mcp__kong__plan_enter`. **Fixed 2026-12-12:**
  `orchestratorControlToolBase` strips the `mcp__kong__`, `mcp__kong-ctrlmcp__`,
  `kong-ctrlmcp:`, `kong-ctrlmcp/`, `kong-ctrlmcp.`, and `mcp_kong-ctrlmcp_`
  prefixes; `TestNamespacedControlToolsMatchPhaseGuards` covers it.
- R6. `internal/agentsvc/services/store.go` (downgraded): the `path+".tmp"`
  write is not atomic against a crash, but the callers hold the manager
  mutex, so no in-process interleaving was found. Not changed.
- R7. `internal/agentsvc/worktree/manager.go` and `manager_reclaim.go`: a
  lease save failure returned a zero lease while the in-memory entry and disk
  worktree remained, and `Release` deleted memory before the save, so a
  failed save could resurrect a released lease after restart (`loadStore` does
  not prune). **Fixed 2026-12-12:** acquire removes the unpersisted lease and
  its worktree, `Release` restores the lease in memory when the save fails,
  and the reclaim path restores removed leases when the store write fails.
- R8. `internal/kongd/turn_overlays.go`: state was marshaled under `s.mu` but
  the file write happened after unlock under `ioMu`, so two updates could
  land out of order and persist an older snapshot. **Fixed 2026-12-12:** the
  snapshot carries a revision taken under `mu`, and `writePluginFile` drops a
  write whose revision is older than the last one written for that plugin
  (tracked under `ioMu`).
- R9. `internal/creation/patchstack.go`: the `ActiveWorkingVersion` error was
  discarded, so a stack could be written for the wrong working version.
  **Fixed 2026-12-12:** `computeStackedTree` propagates the error.
- R10. `internal/workbench/markdown_normalize.go`: fenced code detection
  accepted up to three leading spaces but not a blockquote prefix, so links
  inside a `> ``` ` fence were rewritten as chat links. **Fixed 2026-12-12:**
  both fence parsers strip the blockquote prefix first; tests cover links and
  nested fences inside blockquoted fences.
- R11. `internal/client/agentchat/scheduled_tasks.go`: the `timeout` parameter
  was unused (`context.Background()`), so a hung call never timed out.
  **Fixed 2026-12-12:** `callTaskNodeRPC` derives a `context.WithTimeout`
  when a positive timeout is given.
- R12. `internal/client/gateway/client_cache.go`: `CacheDirty` was cleared
  before the async `SaveSession`, save errors were dropped, and
  `CloseClientCache` did not flush pending writes. **Fixed 2026-12-12:** save
  errors re-set `CacheDirty`, and close synchronously flushes each pending
  session save before stopping the timers;
  `TestCloseClientCacheFlushesPendingSessionSave` covers it.
- R13. `internal/client/gateway/mesh_agent_sync.go`: a resync snapshot was
  applied via `RecordServerAgentIndex` without the revision check the event
  path uses, so an older snapshot could overwrite a newer index. **Fixed
  2026-12-12:** the revision guard now lives at the top of
  `RecordServerAgentIndex` and covers resync and event paths;
  `TestRecordServerAgentIndexIgnoresStaleSnapshot` covers it.
- R14. `internal/client/gateway/profile_sync.go` and `ApplyServerLive`:
  `PushMeshProfileAsync` returned when the profile was not loaded without
  setting a dirty flag, and a later `ApplyServerLive` could overwrite local
  preferences. **Fixed 2026-12-12:** an unloaded push marks the profile dirty;
  `ApplyServerLive` projects the local preferences into a client profile,
  marks the state loaded, and pushes before reconciling.
- R15. `internal/client/gateway/bootstrap_store.go`: when a host ID changed,
  the token was stored under the new account but the old Keychain account was
  never deleted. **Fixed 2026-12-12:** `Put` migrates the token and deletes
  the old account only after the new one is stored;
  `TestBootstrapStoreHostIDChangeMovesKeychainToken` covers it.
- R16. `internal/client/gateway/cli_runtimes_rpc.go`: the `timeout` argument
  was ignored (`context.Background()`), and a generation mismatch returned
  before `SetCLIRuntimeReqBusy(driver, false)`, leaving the driver marked
  busy. **Fixed 2026-12-12:** both the primary and fallback calls use
  `context.WithTimeout` when a timeout is given, and the generation-mismatch
  path clears the busy flag.
- R17. `internal/client/mobile/live_activity.go`: `lastSnap` was set before
  `svc.Update`, the error was discarded, and the visible-equal check ignored
  `UpdatedAt`, so a failed update was never retried. **Fixed 2026-12-12:** a
  failed update or end clears the visible-equal snapshot so the next sync
  retries; `TestLiveActivityRetriesFailedUpdate` covers it.
- R18. `internal/client/previewfs/git.go` and
  `internal/ui/explorer/preview_loader.go`: the git status cache was keyed by
  path and mtime only; git actions do not change mtime and nothing
  invalidated `filePreviewGitCache`, so the badge could stay stale. **Fixed
  2026-12-12:** `GitCache.InvalidatePrefix` drops cached entries for a repo,
  and the chat git RPC invalidates the explorer cache through
  `InvalidatePreviewGitCacheForRepo`; `TestGitCacheInvalidatePrefix` covers
  it.
- R19. `internal/devicesvc/service_configure.go`: settings were mutated
  before `saveSettingsLocked` and not rolled back when the save failed.
  **Fixed 2026-12-12:** the previous settings are captured and restored in
  memory when the save fails.
- R20. `internal/transport/appleshare/session.go` and `framebuffer.go`:
  `Close` could run `zr.close()` while `Run` was inside `readZRLE` /
  `readZlibRaw` with no lock on `zlibStream.r`; the UI calls it from a
  goroutine (`internal/ui/remotedesktop/appleshare_session.go`). **Fixed
  2026-12-12:** zlib reader ownership moved to the reader goroutine, which
  closes it on exit; `Close` no longer touches it.
- R21. `internal/transport/meshconn`: the parked-datagram-reader suspicion was
  checked and rejected; `peerLink.Done()` returns the current `conn.done`,
  which closes on disconnect, so the loop recovers through
  `linkStateWait`. Not a defect.
- R22. `internal/transport/portfwd/listener.go`: any `Accept` error ended the
  accept loop and closed `rule.done`, but the rule stayed in `m.rules` and was
  still reported by `List()`. **Fixed 2026-12-12:** transient accept errors
  retry with capped exponential backoff; a persistent failure or a closed
  listener retires the rule, cancelling it and closing its listener and
  connections; `TestAcceptLoopRetiresRuleAfterListenerFailure` covers it.
- R23. `internal/ui/chat/translation/rpc.go`: the models and test callbacks
  had no target guard; a stale target's response wrote into the shared
  `TestProbe`/`AutoResolved*` that the new target renders. **Fixed
  2026-12-12:** both callbacks compare `EffectiveSettingsTarget()` against
  the request target, and a mismatch releases the loading flags and drops the
  data.
- R24. `internal/ui/devices/connections_monitor.go`: close/reopen had no run
  generation, so an old callback could clear `Loading` and write stale
  ingress/media state. **Fixed 2026-12-12:** `ConnMonitorState.Gen` guards
  the UI callback.
- R25. `internal/ui/devices/remotehost_settings.go`: on a generation mismatch
  the callback returned before clearing `BusyPerm`/`UnlockBusy`. **Fixed
  2026-12-12:** the callback clears the busy flag when it still belongs to its
  own request.
- R26. `internal/ui/settings/binary_runtimes.go`: the `timeout` argument was
  ignored, and a generation mismatch left
  `BinaryLoading`/`BinaryReqBusy`/Agy flags set. **Fixed 2026-12-12:** status
  and RPC calls use `binaryStatusTimeout`, and generation mismatches clear
  the loading and busy flags.
- R27. `internal/ui/simdevices/state.go`: the forced `device.detail` path
  bypassed dedup and had no per-key token, so an older response could
  overwrite a newer one. **Fixed 2026-12-12:** a per-key `detailSeq` token
  drops superseded responses.
- R28. `internal/ui/usage/controller.go`: on a generation mismatch the
  function returned before clearing `SummaryLoading`/`LimitsLoading`; later
  fetches then skipped those hosts and the spinner stayed forever. **Fixed
  2026-12-12:** per-host sequence tokens clear the loading flag only for the
  latest request.
- R29. `mobile_host.go`: the `hostCards` cache signature mixed only
  `len(rds)`, not the RD identities, so swapping one device for another with
  the same count could reuse stale cards. **Fixed 2026-12-12:** the signature
  hashes the sorted resident-desktop identities. Low severity.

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

### Fix verification (2026-12-12)

- Findings 1-3, 8, and 9: the Tear bridge was rebuilt with `-race` and every
  model was rerun unmasked at 50 trials (including `smoke.tear.ts`); all
  pass and assert the fixed behavior.
- Findings 10-19 and R1-R5, R7-R20, R22-R29: fixes were verified with
  `go tool mygo vet .` and scoped `./script/test.sh` runs over the touched
  packages. Regression tests cover findings 10-17 and R10, R12, R13, R14,
  R15, R17, R18, R19, R22, plus the usage stale-response path (R28); R9 is
  covered by the creation suite. The remaining findings and notes (18, 19,
  R11, R16, R20, R23, R24-R27, R29) were verified by inspection and the
  package builds, not by a dedicated test.
- Findings 22-25 (Cloudflare Workers): the Worker suites pass (APNs 3/3,
  feedback 15/15); the Workers were not deployed.
- Findings 26-27 (Windows driver): not compiled, because the host is macOS
  and has no WDK. The changes were verified by reading the code.
- Findings 28-31 (SDK forks): `go build`, `go test`, `go test -race`, and
  `go vet` pass for `third_party/acp-sdk-go`, `third_party/claude-sdk-go`,
  and `third_party/fake-agent-sdk-go`.
- The full `go test ./internal/kongd/` suite takes about 18 minutes on this
  host and exceeded Go's default 10-minute timeout. Rerun with
  `-timeout 3000s`, it reports two failures that pass when run alone
  (`TestSessionRequestEndsAtItsBudget` and
  `TestSSHTunnelForwardAndZeroReauthStdioAndInstall`), so they are
  load-sensitive integration tests rather than R8 regressions. The scoped
  overlay tests pass, including under `-race`, and R8's lock ordering has no
  nesting between `mu` and `ioMu`.
- R19 and R20 have no direct concurrency test: R19's rollback is covered by
  `TestConfigureRestoresSettingsWhenSaveFails` (the settings store is closed
  under the service), and R20's reader-ownership change is covered by the
  appleshare package tests passing under `-race`.
- The appleshare `-race` run also exposed a pre-existing test-only race in
  `black_display_test.go`: cleanup rewrote the package-level
  `blackDisplayWait` while a background `reviveBlackDisplay` goroutine could
  still read it, and the goroutine could be left blocked on the unbuffered
  pipe. The tests now drain the follow-up frame update request and wait for
  the goroutine before returning.

