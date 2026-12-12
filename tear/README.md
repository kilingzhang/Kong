# Kong Tear models

Model-based tests for Kong's stateful internals, written with
[Tear](https://github.com/anomalyco/tear) (`@anomaly/tear` 0.3.1).

Kong is a Go codebase, so `bridge/main.go` is a small Go program that imports the
real production packages and serves them over line-delimited JSON on stdin and
stdout. Each `*.tear.ts` file starts a fresh bridge process as a Tear local host,
draws seeded action sequences, and checks invariants at quiet. Tear shrinks any
failure to a minimal sequence and prints a `tpbt1_…` replay token.

[SCAN.md](SCAN.md) records how every module in the repository was covered
(each model, review sweep, non-Go source tree, or embed-only tree) and
indexes the findings from the full repository scan.

## Layout

| Path | Purpose |
|---|---|
| `bridge/main.go` | Go bridge: `--target batcher`, `binop`, `screen`, `queue`, `stream`, `sysev`, `drafts`, `citation`, `sessionsearch`, `agentproto`, `portfwd`, `clientcache`, `profilesync`, `worktree`, `termsvc`, `gitpanel`, `orchestrator`, `goal`, `outbox` |
| `bridge/queue.go` | Hermetic `agentsvc.Service`, mock Claude driver, queue/dedup ops |
| `bridge/stream.go` | Session event replay ring: emit, last seq, replay from a cursor |
| `bridge/sysev.go` | System event channel, unified drain, failure/interleave hooks |
| `bridge/drafts.go` | Composer draft store with an injectable clock and service restart |
| `bridge/citation.go` | Citation codec: serialize/collect, rewrite paths, selector ranges |
| `bridge/sessionsearch.go` | Codex rollout ingest: incremental append vs single pass |
| `bridge/agentproto.go` | System event envelope format/parse round trips |
| `bridge/portfwd.go` | Port-forward listener manager with loopback echo streams |
| `bridge/clientcache.go` | Client mirror cache: session/node persistence, LRU, reopen |
| `bridge/profilesync.go` | Mesh profile sync against a scripted inline gateway |
| `bridge/worktree.go` | Worktree leases over a throwaway git repository |
| `bridge/termsvc.go` | Real terminal service with `/bin/sh` children and closed history |
| `bridge/gitpanel.go` | Git changes controller with a scripted async host |
| `bridge/schedhost.go` | Shared fake `SchedulerHost` for the orchestrator and goal targets |
| `bridge/orchestrator.go` | Planner/executor phase module with fixed clock and scripted steps |
| `bridge/goal.go` | Goal module with fixed clock, budgets, progress steps, and swarm state |
| `bridge/outbox.go` | Outbox controller in synchronous mode with a file-backed fake host |
| `lib/bridge.ts` | Spawns the bridge and speaks its request/reply protocol |
| `batcher.tear.ts` | `agentsvc.DeltaBatcher`: coalescing, flushes, chunking, close |
| `binop.tear.ts` | `agentsvc.BinaryOpTracker`: install/update/check/remove lifecycle |
| `screen.tear.ts` | `agentproto.TerminalOutputScreenState`: ANSI/CR screen reducer |
| `queue.tear.ts` | Queue ordering, `client_message_id` replay, drain/steer record upgrade |
| `stream.tear.ts` | Event replay: seq assignment, ring wraparound, eviction gaps |
| `sysev.tear.ts` | System event priority, batch caps, failed-dispatch restore |
| `drafts.tear.ts` | Composer draft store: stale/equal/empty puts, cap, restart |
| `citation.tear.ts` | Quote and file citations: wire form, href, rewrite, readability |
| `sessionsearch.tear.ts` | Rollout resume: an appended chunk must match a single pass |
| `agentproto.tear.ts` | Envelope round trip, header sanitizing, close tags in bodies |
| `portfwd.tear.ts` | Forward rules, stream totals, echo/EOF, dial failures, close-all |
| `clientcache.tear.ts` | Session/node mirror, cascade delete, oversized drop, 64-entry LRU |
| `profilesync.tear.ts` | Hydration, live apply, dirty reconcile, push retry, gateway reset |
| `worktree.tear.ts` | Lease acquire/release, dirty protection, reclaim rules, reload |
| `termsvc.tear.ts` | Create/resize/restart failures, binds, close counts, history ring |
| `gitpanel.tear.ts` | Pane refresh, async branch/diff guards, invalidation, selection |
| `orchestrator.tear.ts` | Phase machine, soft gates, plan handoffs, approvals, crash healing |
| `goal.tear.ts` | Goal lifecycle, budgets, token accounting, transient retries, routing |
| `outbox.tear.ts` | FIFO draining, retryable failures, gateway filters, disk reload |
| `smoke.tear.ts` | Minimal in-process sanity test for the Tear setup |

## Run

```sh
cd tear
npm install
npm run build:bridge      # go build -race -o .bin/kong-tear-bridge ../tear/bridge
npx tear test batcher.tear.ts --runs 200
npx tear test binop.tear.ts --runs 200
npx tear test screen.tear.ts --runs 200
npx tear test queue.tear.ts --runs 200
npx tear test stream.tear.ts --runs 200
npx tear test sysev.tear.ts --runs 200
npx tear test drafts.tear.ts --runs 200
npx tear test citation.tear.ts --runs 100
npx tear test sessionsearch.tear.ts --runs 50
npx tear test agentproto.tear.ts --runs 50
npx tear test portfwd.tear.ts --runs 100
npx tear test clientcache.tear.ts --runs 50
npx tear test profilesync.tear.ts --runs 50
npx tear test worktree.tear.ts --runs 30
npx tear test termsvc.tear.ts --runs 30
npx tear test gitpanel.tear.ts --runs 30
npx tear test orchestrator.tear.ts --runs 50
npx tear test goal.tear.ts --runs 50
npx tear test outbox.tear.ts --runs 50
```

`npm test` runs all nineteen. `--seed N` reruns a search; a failure prints its own
`--replay tpbt1_…` command. Tear also supports `knownBug(...)` declarations,
which mark a known finding without hiding the rest of the model; a normal run
skips them and `--masks run` fails on them. No model currently uses
`knownBug`: every finding recorded here is fixed and asserted directly.

The queue target builds a real `agentsvc.Service` in `.bin/queue-state` with a
mock Claude driver, so `DrainNextQueuedTurn` and `SteerQueuedTurn` start turns
synchronously without a provider binary. Each Tear trial starts a fresh bridge
process, which resets the state directory. The mock's `SteerTurn` succeeds when
a turn is active, so the model covers both steer outcomes: a live steer merged
into the running turn, and the fallback that starts a fresh turn.

The stream target drives `EmitSessionEvent`, `SessionLastSeq` and
`ReplayEventsSince` across three session ids. Payloads range from a few bytes
to over the 2 MiB per-event cap, so the ring wraps, evicts and caches; the
model checks seq assignment, the last-seq bookkeeping, and that a replay from a
cursor returns exactly the retained contiguous suffix, or an honest gap.

The sysev target runs a real `agentsvc.Service` with a caller session and a
target session, so `HandleSessionSendMCP` produces real `session_message`
system events through `FormatSystemEventPrompt`. It covers priority ordering,
the 20-event / 128 KiB batch caps, direct dispatch on an idle session, the
user-turn queue as the competing channel, and failed starts: the mock driver
can fail the next start and optionally send a new system or user message from
inside that failing start, which pinned down the restore order (finding 6).

The drafts target drives `PutDraft`, `GetDraft`, `ListDrafts` and `DeleteDraft`
in `.bin/drafts-state` with an injectable clock. The model tracks the exact
draft map and timestamps, so it covers stale-write rejection, identical-content
no-ops, empty-draft deletion, `sess:`/`proj:` key derivation, the 256-entry cap,
and persistence across a service close and reopen. A 260-draft burst fills the
store so trim behavior can be probed from both the oldest and newest sides.

The citation target drives `FormatHref`/`ParseHref`, `Serialize`/`Collect`,
`Selector`/`FindRange`, `ExpandForProvider`/`SplitProviderBlock`/
`RestoreInPrompt`, and `RewriteFilePaths` over quote citations and file
citations (plain files, folders, diffs, images, unicode paths, and media-only
citations). It compares the decoded wire form of every generated citation with
what Go produced, and checks that any rewritten upload path still collects back
to exactly one file citation. It also checks the display transformations:
`PromptDisplayText` must never leak a wire href, session reference tag or
provider block, keeps malformed references from showing their payload, and
`ToPlainText`/`RenderAsText` replace every collected link with the quote or
file location.

The sessionsearch target writes a Codex rollout JSONL in a temp Codex home and
ingests it twice: once as two appended chunks with a resume in between, and
once in a single pass. Both runs must produce the same turns, outline and
`Search` hits, which is the invariant a watcher relies on when it only reads
the tail of a growing rollout file.

The agentproto target formats and parses `<kong_system_event>` prompts,
including hostile bodies (embedded close tags, blank headers, CRLF, oversized
comments) and multi-block prompts, and checks that formatting sanitizes header
values while a body round-trips unchanged.

The portfwd target owns a real `portfwd.ListenerManager` plus a loopback echo
server. It opens rules over generated local ports, refuses duplicate rule ids,
invalid binds, and targets the validator rejects, connects through accepted
streams to check the echoed payload and per-rule stream totals, replaces the
tunnel dial with an error to observe the EOF path, and asserts that close,
close-all, and an independent snapshot agree with the model.

The clientcache target runs `clientcache.Open` over a temp store and tracks
exact session/node rows. It covers empty and empty-hydrate saves (no rows),
node upserts, node deletion cascading to sessions by server id, silently
dropped entries over the 4 MiB single-entry cap, reopening the store, and the
64-entry LRU whose survivor set is computed from the model's access ticks.

The profilesync target drives `gateway.ProfileSync` against an inline fake
gateway that accepts (next revision), fails, or ignores the pushed field like
an older server. The model tracks the projected client profile, the private
server base, and the fake server separately, so it can predict dirty
reconciliation (including the zero-revision pre-hydration projection), the
conditional push, applyReconciled outcomes, failed pushes that stay dirty, and
gateway-switch reset.

The worktree target runs a real `agentsvc/worktree.Manager` against a throwaway
git repository with isolated git config. It covers acquire refusals (invalid
project id, missing root, branch already checked out), dirty release
protection, force release, record-only branch updates, orphan reclamation that
preserves session/creation and dirty leases, status sampling from real
`git worktree list` output, and reload from the persisted lease store.

The termsvc target creates real `/bin/sh` PTY sessions through a
`termsvc.Service`. It checks create/list/get ordering and defaults, duplicate
id, invalid command, and bad cwd refusals, resize bounds, clear, restart
command reuse and replacement, bad-cwd restarts that still replace the stored
command, spawn failures that leave an exited session with code -1, agent
binding, close-by-project/agent counts, the 16-entry closed-history ring with
oldest eviction, and shutdown behavior.

The gitpanel target drives the real `gitpanel.Controller` with a scripted host
that can hold and flush branch/diff callbacks. It tracks summary mode
(ok/async/error), the early-return rules, selection fallback, diff payload
states (text, binary, error), stale generation and stale cache-entry guards,
pane destroy/recreate, and `InvalidateRepo` clearing diffs before the forced
refresh. The model owns the fake gateway counters and pending queues, so every
fetch and invalidation is checked.

The orchestrator target drives the real planner/executor module over a shared
fake `SchedulerHost` with a fixed clock. It tracks the persisted session fields
(phase, slots, active plan, invocation counts, consecutive command failures),
the runtime gate/pending state, and the fake gateway's gate calls. Choices cover
all slot combinations, `plan_exit`/`plan_enter` payloads (empty plans fail with
`invalid_args`), step counting with excluded control and message items, command
outcome dedup including probe commands and the two-failure escalation, review
cadence gates, user interjections, force review, compaction re-anchoring for a
non-Codex executor slot, interrupted and crashed turns, and approval
interception for control tools, file changes, and user input.

The goal target drives the real goal module with a fixed clock plus an
`advance` op, so turn, token, and deadline budgets are exercised exactly. The
model owns the tracker that production keeps in memory (per-turn token
watermarks, transient failure streak, `(goal, stateSeq)` fingerprint) and the
session's goal state, and checks set/pause/resume/clear, budget aborts at turn
start and after settlement, token deltas from both `TokensDelta` and
`TotalTokens` steps, rate-limited versus transient versus hard failures, swarm
deferral with `ResumeOnWake`, watermark dedup, orchestrator review routing, and
`goal_complete` authorization and exposure.

The outbox target runs the controller in its synchronous test mode
(`RuntimeReady=false`, no send hook, one-hour retry delay) so a dispatch result
finishes inside the same request. Entries are observed from the on-disk outbox
file, which is written on every mutation and normalized on read like
`parseOutboxDiskEntries`. The model reproduces Go slice-range aliasing while
`DrainForAllConnected` removes entries during synchronous dispatch. It covers
FIFO one-per-session draining, success cascades, retryable versus terminal and
translation errors, `Attempts`, retry/edit/remove (including edit payload
restore and remove-after-edit), gateway-host filtering, offline server gating,
platform enablement including `ForceEnabled`, list filtering, and reload from
disk including `sending`-to-`queued` normalization.

## Findings

These were found by the models in this directory. Findings 1-3, 8 and 9 were
fixed on 2026-12-12; their `knownBug` masks are gone and the models assert the
fixed behavior directly. Findings 4-7 were fixed on 2026-12-11; the queue, sysev
and drafts models assert those too, and the Go tests named below keep them from
regressing. [SCAN.md](SCAN.md) indexes the findings from the rest of the
repository scan.

The 2026-12-12 coverage expansion (portfwd, clientcache, profilesync,
worktree, termsvc, gitpanel) found no new product defects. Each new model
passes at the trial counts recorded in [SCAN.md](SCAN.md#model-runs-2026-12-12-coverage-expansion).

The later 2026-12-12 pass (orchestrator, goal, outbox) also found no new
product defects at 100 trials each. Its three mismatches were in the throwaway
bridge replies (a missing resume start prompt and two classification fields),
which were fixed in `bridge/goal.go` and the models. Trial counts are in
[SCAN.md](SCAN.md#model-runs-2026-12-12-scheduler-and-outbox-expansion).

1. **A deadline without a timeout string is reported as a cancellation.**
   **Fixed 2026-12-12.** `BinaryOpTracker.FinishErr`
   (`internal/agentsvc/bin_op_machine.go`) checked `ctxErr`/`Err` for
   cancellation before looking at `TimeoutDetail`, so a deadline without a
   detail string became `cancelled`. It now maps `context.DeadlineExceeded`
   to `failed` with `ErrorKind`/`TimeoutDetail` first and only then handles
   cancellation. `binop.tear.ts` runs unmasked and asserts the failed
   deadline state.

2. **ANSI escapes split across writes leak or disappear.**
   **Fixed 2026-12-12.** `TerminalOutputScreenState.Write`
   (`internal/agentproto/terminal_screen.go`) keeps an incomplete escape
   sequence in a bounded `pending` buffer and prepends it to the next write
   (capped at `maxPendingEscape` bytes). `screen.tear.ts` runs unmasked and
   asserts that split writes render the same as a single write.

3. **Cursor-column escapes are not clamped, so short output expands to
   unbounded memory.** **Fixed 2026-12-12.** `handleCSI` clamps `CSI n G` to
   `maxScreenColumns` (4096) and `putRune` drops runes written past that
   column, so an `ESC[1000000000Gx` input can no longer allocate a huge line.
   `screen.tear.ts` covers the clamped behavior.

4. **Concurrent retries with the same `client_message_id` can queue the message
   twice.** **Fixed 2026-12-11.** `runClientTurnOnce`
   (`internal/agentsvc/client_turn_dedup.go`) used to call `ExistingClientTurn`
   before taking `turnRT.runtimeMu`, then check the in-flight map and register a
   new flight. If the leader finished its whole run (`EnqueueTurn`,
   `storeClientTurnResult`, then deleting the flight) between a follower's
   replay check and its lock, the follower saw neither the stored record nor
   the flight and ran `EnqueueTurn` again. Both calls created a queue entry for
   the same key, so a double-submit or two overlapping weak-network retries
   queued the same message twice. The fix reads the replay record under
   `runtimeMu` in the same critical section as the flight check and
   registration (a completed run stores its record before removing its flight),
   and rechecks once after resolving a record whose queued item was removed.
   Evidence: the stress action sending the same non-empty key from 8 goroutines
   produced two queue items in 44 of 200 model trials before the fix and none
   after. `TestClientMessageIDConcurrentEnqueueSingleEntry`
   (`internal/agentsvc/client_turn_dedup_test.go`) fails on the old code
   (two entries at round 15 in the verification run) and passes after.

5. **A successful live steer forgets its `client_message_id`, so a retry
   queues the message again.** **Fixed 2026-12-11.** `SteerQueuedTurn` removes
   the queue item (`internal/agentsvc/queue.go`) and then calls
   `SteerTurnDetailed`. When the live provider merged the message into the
   running turn, `SteerTurnDetailed` returned without upgrading the client-turn
   record, so the record still pointed at the removed queue item and
   `ExistingClientTurn` treated the key as missing. After the user steered a
   queued message into the running turn, a late weak-network retry or outbox
   replay was accepted as a new send and queued again. The fix records the
   client message id against the steer's turn id on the `psSteered` path
   (`composer_turn_ops.go`), which also covers direct `agent.turn.steer` sends
   that carry the same key. The fallback steer (no active turn) already
   upgraded the record. Evidence: the model's 4-step counterexample (enqueue
   `k2`, enqueue `k1`, drain `k2`, steer `k1` live) reported `steered: true`
   with `steerTurnID` set but no `ExistingClientTurn` result for `k1`, and a
   direct bridge retry re-enqueued `k1`; both now replay the turn.
   `TestSteerQueuedTurnUpgradesClientMessageReplay` keeps this fixed.

6. **A failed dispatch restore buried messages that arrived while the start
   was failing, including priority ones.** **Fixed 2026-12-11.**
   `drainPendingSystemEvents` (`internal/agentsvc/system_event_queue.go`) pops
   the candidate batch, tries to start the turn, and on failure used to
   restore the queue as `batch + cur`. `DrainNextQueuedTurn`
   (`internal/agentsvc/queue.go`) did the same with `[qt] + cur` for the user
   channel. A message that landed between the pop and the restore sat at the
   head of `cur`, so the rejected work was put back in front of it. For a
   `priority: true` send this violated the documented contract "enqueue ahead
   of normal queued turns" (`internal/agentsvc/ctrlmcp/session_policy.go:34`):
   the priority message waited behind the work that just failed to start.
   Minimal counterexample: queue one normal system event, then drain while the
   start fails and one priority system event arrives during it. The queue ended
   up `[normal, priority]` instead of `[priority, normal]`; the user channel
   had the same behavior. Found by `sysev.tear.ts` (2-step shrink, replay token
   `tpbt1_VFBCVAEBAxkeFdZKI4UCAAAJAAEAAgABAAABAAAKCwAAAQAAAACm85o4` with
   `--masks run`). The fix snapshots both queues under `queueMu` right after
   the pop and, on restore, keeps the items that appeared ahead of that
   snapshot (`leadingArrivalCount`) in front of the restored batch or turn.
   That preserves the original order when nothing arrives, which matters for
   pre-existing priority items behind the popped candidate.
   `TestSystemEventBatchDrainAndRestore/failed_system_drain_keeps_priority_arrival_ahead`
   and `.../failed_user_drain_keeps_priority_arrival_ahead`
   (`internal/agentsvc/system_event_queue_test.go`) fail on the old restore
   order (`[normal, priority]`) and pass after the fix; the sysev model now
   asserts the order directly.

7. **A draft put into a full store was evicted in the same call even though
   the API reported it saved.** **Fixed 2026-12-11.** `PutDraft`
   (`internal/agentsvc/drafts.go:262`) stores the incoming draft and then
   called `trimLocked` (`drafts.go:126`), which sorts by `UpdatedAtMs`
   descending and deletes every entry past `draftsMaxEntries` (256). A put
   whose timestamp was older than the 256 stored drafts was inserted and
   immediately deleted, yet the call returned that draft with `changed=true`
   (`drafts.go:319`), `draft.put` replied `saved: true`
   (`internal/kongd/draft_methods.go:94`), and `onDraftChanged` broadcast a
   put event for a key `GetDraft` could not return. The desktop client checks
   only the RPC error (`internal/ui/chat/composer_drafts_sync.go:144`), so it
   dropped the mutation from its queue and the draft remained only in local
   UI state. This is reachable when a device with a behind clock, or a
   mutation replayed after being offline, flushes an old draft to a server
   whose store other devices or sessions have filled. Minimal counterexample
   (2 steps): burst 260 drafts with `updatedAtMs` 1..260 (the store keeps the
   newest 256), then put `{key:"late", text:"late", updatedAtMs:1}`; the put
   reported `changed=true` while an immediate `get late` reported
   `found=false`. Found by `drafts.tear.ts` (replay token
   `tpbt1_VFBCVAEB2oQN9tTHx08CAAgJAAABAAAAAAABCQAAAQAAAAAIhg12` with
   `--masks run`). Because `saveLocked` (`drafts.go:307`) ran when trim
   removed entries, the database kept only the survivors as well. The fix
   passes the written key to `trimLocked`, which skips it and evicts the
   oldest other entries instead, so a changed put stays readable while the
   store still caps at 256. `TestPutDraftAtCapacityKeepsWrittenDraft`
   (`internal/agentsvc/drafts_test.go`) fails on the old behavior at the
   readability check and passes after; the drafts model now asserts
   `put-readable` directly, and the old counterexample replay passes.

8. **Resuming a growing Codex rollout drops the first user prompt of the
   resumed turn.** **Fixed 2026-12-12.** The resume cursor now persists the
   per-turn sequence counters (`cursor_turn_seq`, `cursor_local_seq` on the
   rollout segment in `internal/sessionsearch/outline.go`), and the index
   restores them instead of starting `turnSeq` at zero. Ingesting the split
   rollout now yields the same outline as a single pass.
   `sessionsearch.tear.ts` runs unmasked.

9. **A system event body containing a line-start close tag makes the envelope
   unparseable, and can inject a second envelope.** **Fixed 2026-12-12.** The
   strict parser (`internal/agentproto/system_event_envelope.go`) now treats a
   close marker inside a body as body text unless the remaining suffix is empty
   or itself parses as envelopes, with memoized failed suffixes. A body that
   contains `</kong_system_event>` round-trips as one event and no longer
   creates a second card. `agentproto.tear.ts` runs unmasked.

The queue model also pins down two deliberate behaviors rather than bugs: a
retry after its queued item was removed by the user re-enqueues the message once
`findQueuedTurn` no longer finds it, and records expire after the 24-hour
`clientTurnReplayTTL`, after which the same key is treated as a new send. The
model drives the clock with `advance` to cover expiry. A steered item leaves the
queue the same way, but its record now moves to the steer's turn (finding 5).

The `batcher.tear.ts` model was also verified against a planted bug (dropping
the first byte of every coalesced delta): it failed with `delta-prefix` in two
steps, and passed again after the plant was reverted.
