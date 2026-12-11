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
| `bridge/main.go` | Go bridge: `--target batcher`, `binop`, `screen`, `queue`, `stream`, `sysev`, `drafts`, `citation`, `sessionsearch`, `agentproto` |
| `bridge/queue.go` | Hermetic `agentsvc.Service`, mock Claude driver, queue/dedup ops |
| `bridge/stream.go` | Session event replay ring: emit, last seq, replay from a cursor |
| `bridge/sysev.go` | System event channel, unified drain, failure/interleave hooks |
| `bridge/drafts.go` | Composer draft store with an injectable clock and service restart |
| `bridge/citation.go` | Citation codec: serialize/collect, rewrite paths, selector ranges |
| `bridge/sessionsearch.go` | Codex rollout ingest: incremental append vs single pass |
| `bridge/agentproto.go` | System event envelope format/parse round trips |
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
```

`npm test` runs all ten. `--seed N` reruns a search; a failure prints its own
`--replay tpbt1_…` command. Known bugs found by a model are declared with
`knownBug(...)`, so a normal run skips them and keeps exploring; add
`--masks run` to fail on them and print a replay token. The binop, screen,
sessionsearch and agentproto models use `knownBug` for findings 1-3 and 8-9;
the queue, stream, sysev, drafts and citation models have no masked bugs since
findings 4-7 were fixed and the citation model found none.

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

## Findings

These were found by the models in this directory. Findings 1-3 are
deliberately left unfixed (the Tear workflow reports before changing product
code) and are declared with `knownBug` so the rest of the model keeps running.
Findings 4-7 were fixed on 2026-12-11; the queue, sysev and drafts models now
assert the fixed behavior directly, and the Go tests named below keep them
from regressing. Findings 8-9 were found by the later models and are also left
unfixed; [SCAN.md](SCAN.md) indexes those and the findings from the rest of the
repository scan.

1. **A deadline without a timeout string is reported as a cancellation.**
   `BinaryOpTracker.FinishErr` (`internal/agentsvc/bin_op_machine.go:121`)
   only maps `context.DeadlineExceeded` to `failed` when `TimeoutDetail` is
   non-empty; otherwise it falls through to `cancelled` with error kind
   `cancelled`. The codex and antigravity package-update paths
   (`agent_bin_install.go:254`, `antigravity/bin_install.go:424`) call it
   without `TimeoutDetail`, while their `opCtx` does have a timeout
   (`agent_bin.go:671`, `antigravity/bin.go:739`). A timed-out update is shown
   to the user as "cancelled" instead of a failure. The external-CLI path
   passes `TimeoutDetail`, so the behavior is inconsistent as well.
   Replay: `knownBug("deadline-timeout-reported-as-cancel")`.

2. **ANSI escapes split across writes leak or disappear.**
   `TerminalOutputScreenState.Write` (`internal/agentproto/terminal_screen.go`)
   keeps no carry-over state for an incomplete escape sequence. Writing
   `"\x1b["` and then `"32mred"` renders `32mred`, while writing
   `"\x1b[32mred"` at once renders `red`. Command output arrives in streaming
   deltas (`CommandOutputHub.Append`, `command_output_screen.go:34`), so a
   color code split at a delta boundary becomes visible text.
   Replay: `knownBug("chunk-split-escape")`.

3. **Cursor-column escapes are not clamped, so short output expands to
   unbounded memory.** `handleCSI` (`terminal_screen.go:169`) accepts any
   positive `CSI n G` parameter and `putRune` pads the line with spaces up to
   that column. An 8-byte input `ESC[8193Gx` produces a line of 8193 columns;
   `ESC[1000000000Gx` would try to allocate gigabytes. Line count is capped at
   4096 but columns are not.
   Replay: `knownBug("unbounded-cursor-columns")`.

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
   resumed turn.** `internal/sessionsearch/index.go:267` rebuilds the parser
   state on every incremental pass as
   `&rolloutParseState{currentTurnID: seg.CursorTurnID, turnSeq: make(map[string]int)}`,
   so the per-turn sequence counter restarts at zero while `CursorTurnID`
   still names the last turn it saw. The first new user message then gets the
   same ID as the cursor turn (`parser.go:132-144`), and `MergeTurn`
   (`internal/sessionsearch/outline.go:206-216`) finds that ID already has a
   `User` and silently drops the new prompt. Minimal counterexample: a rollout
   with `turn_context t1`, user `alpha`, assistant `reply`, then a second
   append with user `beta`. Ingesting the two chunks with a resume yields
   `[{t1 alpha reply}]` and `Search("beta")` finds nothing, while a single
   pass yields `[{t1 alpha reply},{t1~2 beta ""}]` and finds the session. In
   production this is a live tail of an active Codex session: the first prompt
   typed after the index catches up is missing from search and outline until a
   full rebuild. Found by `sessionsearch.tear.ts` (replay token
   `tpbt1_VFBCVAEBsxiADk5zZUMBAAABAAEAAgACAAABAwABAAMqr2g` with
   `--masks run`).

9. **A system event body containing a line-start close tag makes the envelope
   unparseable, and can inject a second envelope.** `FormatSystemEventPrompt`
   (`internal/agentproto/system_event_envelope.go:44-79`) writes `Body`
   verbatim between the tags, while `parseSystemEventMultiStrict`
   (`:133-158`) ends the block at the first `"\n</kong_system_event>"`. A
   session message whose text carries `</kong_system_event>` on its own line
   (the body is the raw prompt, `system_event_queue.go:354-367`) produces a
   prompt the strict parser rejects, so the receiver's
   `normalizeSystemEventTurnItem` (`system_event_normalize.go:15`) and
   `SystemEventFromPrompt` fall through and the event renders as an ordinary
   user message instead of a notification; in a batch the whole prompt fails
   to parse. A body that continues with `\n<kong_system_event>` after the
   close tag is additionally parsed as a second, attacker-shaped event and
   shown as a separate notification card. Found by `agentproto.tear.ts`
   (masked in 43 of 50 trials).

The queue model also pins down two deliberate behaviors rather than bugs: a
retry after its queued item was removed by the user re-enqueues the message once
`findQueuedTurn` no longer finds it, and records expire after the 24-hour
`clientTurnReplayTTL`, after which the same key is treated as a new send. The
model drives the clock with `advance` to cover expiry. A steered item leaves the
queue the same way, but its record now moves to the steer's turn (finding 5).

The `batcher.tear.ts` model was also verified against a planted bug (dropping
the first byte of every coalesced delta): it failed with `delta-prefix` in two
steps, and passed again after the plant was reverted.
