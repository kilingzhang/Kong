# Mesh Network: One Link per Device Pair

- **Status**: Active. Replaced the multi-route design in a single cutover (0.2.59), with no bridging period and no compatibility mode. Since 0.2.60 the iPhone runs the same Rust network crate as the computers. The second round (Groups 8 to 15: the request clock, compression, the breaker, road damping, every relay, complete journals) follows the second audit of 2026-12-09.
- **Domain**: Device identity and introduction, the device-to-device link, path selection, the request / subscription / media session protocol, admission control, restart and version handling, and network evidence across macOS, Windows, and iOS

## 0. Summary

Every two devices share exactly one connection. Everything between them travels on it: requests, live updates, files, and screen video. The connection picks the best road by itself, changes road without dropping, and waits longer before each change the more it has changed lately. Every request has a time to start its answer and can be cancelled; an answer that keeps arriving is never cut off. Replies travel compressed. Important work has its own lane. No feature can flood the network, and a slow line is never taken for a failing device. A restarting device says so and comes back without anyone noticing. Every drop, every change of road with its reason, and every slow request with where its time went is written down, on every device including the phone.

## 1. Why

Audit of 2026-12-08: eight days of logs from four computers plus the phone's system reports.

| Finding | Evidence | Missing piece |
| :--- | :--- | :--- |
| Features flood the network | 3.2 million failed calls in 8 hours on two computers, peak 1,389 per second; 410,000 calls from another feature two days later | No admission control anywhere in the transport |
| Requests hang | 205 forwarded requests on one Mac waited 5 s or more and then failed; median 40 s, worst 23 min | No deadline, no cancel |
| Restarts cut everything | 84 server restarts in 8 days; every restart dropped every link and stranded the requests in flight | No drain, no resume |
| Routes are picked blindly | One pair runs at 13% packet loss; another flips between two paths; route order is fixed LAN, Tailscale, P2P | No measured path choice |
| One pair, many connections | One connection per direction, per route, and per feature; only the P2P pool shares both directions | No concept of a link |
| One pipe carries everything | One ordered stream per connection; a slow receiver is disconnected at 512 frames or 8 MiB; a dead connection is noticed after 20 to 45 s; the connector gives up after five dials | No lanes, no flow control, no liveness owner |
| Nobody can see it | No link history; failures do not say phone or computer; the phone's log never leaves the phone | No evidence layer |

Root cause in one sentence: Kong has routes but no link, and a message pipe but no session rules.

Second audit of 2026-12-09: the journals of all four computers over six hours, after game lost its Tailscale road to dev-remote (a one-way ACL, 3.4), leaving a direct road losing 10 to 39% and a relay with seconds of delay.

| Finding | Evidence | Missing piece |
| :--- | :--- | :--- |
| Opening a session failed on a working line | 64 opens of dev-remote's sessions from game took the full 20 s; dev-remote answered each in 20 to 80 ms; each reply was 430 to 790 KB of uncompressed JSON and was fetched again from the start after each timeout | A time limit that covered the whole transfer; no compression |
| Two time limits, the shorter one wins | The app gave a remote session open 30 s and the method table 20 s; marking read, file checks, draft saves and profile sync carried the app's own 4 to 5 s | One source of time limits |
| A slow line paused a healthy device | The breaker took those timeouts for dev-remote failing and refused 31 opens in 7 min; the app and its server each had one | A breaker that counts only a device that does not answer |
| Bulk transfers had no limit at all | The bulk lane's 15 s no-progress rule was declared but never enforced | A progress rule for every lane |
| The link kept moving between two near-equal roads | 75 path changes in 6 h on that pair: tailnet and direct every 11 s to 11 min, direct and a relay every 13 to 100 s, then two relays every 15 s to 4 min | Each move making the next one wait longer |
| A pair used one relay of three | Each computer held only its nearest relay and listed only that one, so game and dev-remote reached each other only through game's (Guangzhou), losing 30% with 2.7 to 5 s delays from dev-remote, while the US West relay answered dev-remote in about 160 ms | Every computer holding every relay |
| The journals could not say why | A path change named the road it left, not why or what either road measured; a slow request did not say whether the far side or the line took the time | Complete evidence |

Root cause in one sentence: each layer turned "slow" into "failed", and the layer above took that for a broken device.

## 2. Code Ownership

- **Link and paths**: [irohp2p.go](../../internal/irohp2p/irohp2p.go), [lib.rs](../../internal/irohp2p/rust/src/lib.rs), [tun_bypass.rs](../../internal/irohp2p/rust/src/tun_bypass.rs), `internal/transport/meshconn/` (becomes the link manager)
- **Session protocol**: `internal/kongrpc/` (client side), [server_control_ws.go](../../internal/kongd/server_control_ws.go) and [peer_hub_events_routing.go](../../internal/kongd/peer_hub_events_routing.go) (server side and forwarding), `internal/kongproto/` (wire types and the method registry)
- **Device side callers**: [manager.go](../../internal/client/gateway/manager.go) (`CallServerNode`), [controller.go](../../internal/ui/usage/controller.go) and every other repeating caller, [transport.go](../../internal/ui/remotedesktop/transport.go)
- **Lifecycle**: [server_lifecycle.go](../../internal/kongd/server_lifecycle.go), [updater.go](../../internal/ui/shell/updater.go)
- **Evidence**: [peer_link_stats.go](../../internal/kongd/peer_link_stats.go), [server_diagnostics.go](../../internal/kongd/server_diagnostics.go), [diagnostics.go](../../internal/ui/shell/diagnostics.go)
- **Enforcement**: `internal/archlint`

## 3. Architecture

### 3.1 Four layers, one owner each

| Layer | Owns | Never does |
| :--- | :--- | :--- |
| Identity and introduction | Who a device is (its device key) and how two devices learn and trust each other's keys | Carry session traffic |
| Link | Exactly one connection per device pair; its paths, liveness, and reconnection | Know what a request or a feature is |
| Session | Requests, subscriptions, media; deadlines, cancel, lanes, admission, retry | Dial, pick routes, or keep its own heartbeat |
| Lifecycle and evidence | Hello, restart notice, resume, journals | Change behavior of the layers above |

### 3.2 Identity and introduction

- A device is identified by its device key (the Ed25519 key that is also its Iroh endpoint ID). Host IDs derived from a route, such as a tailnet name, are retired.
- Introduction channels exchange signed device descriptors (key, name, kind, build, relay hint) and nothing else: the iCloud registry, a join code or link, LAN discovery, and tailnet membership. Which devices are the user's, and what they may do, is [devices.md](devices.md).
- Tailscale introduces devices and is also one of the roads the link can take (3.4). It is never a second connection.
- A device has one host record, however many channels introduced it. A device added with a code and later introduced by iCloud (or the tailnet) stays one record: the existing record keeps its ID, name, and settings and becomes iCloud-managed, so removing it stays removed. A store that already holds the device twice is merged on the next iCloud sync. A computer added by its device address alone is matched to the saved record by device key. A record reached over SSH is another road to the device and stays apart. Once the server's mesh list is known, a client drops every node that the list and the host records do not name, even one that was online a moment before or that a late event created, so a removed computer's projects and sessions do not stay in the list.

### 3.3 Link

- One QUIC connection per device pair, used for both directions and by every feature. If both sides dial at once, the lower device key keeps its connection. The other one takes no new requests but finishes those already on it: the other device may have sent some before it learned which connection stays. It closes, telling the other side it was replaced, once it has carried nothing for 2 s, and after 10 s at the latest (a subscription still on it resumes on the kept one). A device told "replaced" shows the link as connecting, not down, while the kept connection arrives. A newer connection that is not a simultaneous dial replaces the older one at once, since the older one is most likely half-open.
- One link owner per device: the server on a computer, the app on a phone. The desktop app never dials another device; it reaches other devices only through its own server.
- The session layer is written against one `Link` interface (`OpenStream`, `AcceptStream`, `SendDatagram`, `State`). It has exactly three implementations, and each provides independent, flow-controlled, cancellable streams:

| Link | Used for | A stream is |
| :--- | :--- | :--- |
| QUIC | Every device-to-device pair, phone included | A QUIC stream |
| Local | The app and its own server | One Unix socket connection, authenticated by peer credentials as today |
| SSH | Hosts reached by plain SSH | One SSH channel to the remote server's socket |

- Link states: `Connecting`, `Up`, `Restarting`, `UpdateRequired`, `Down`. Every transition is journaled with its reason.
- A device shows as connecting only while its link is `Connecting` or `Restarting`, or `Up` while a session's events stream reopens on it. A `Down` link shows the device offline, also while a session waits on it for its stream to come back: a Windows PC asleep for hours showed as connecting on every device.
- Liveness belongs to the link and nowhere else. A path that hears nothing for 3 s is dead and the link moves off it; iroh abandons it at 6 s. A link that hears nothing for 10 s is `Down`, however many new paths it opens meanwhile: only a received packet keeps it alive (Kong patch to noq; upstream restarted the idle timer for each new path, which kept a dead link up for up to 45 s). The session layer has no ping.
- Reconnection never stops while the device is in the registry: retry after 0, 1, 2, 5, 15 s, then every 60 s with jitter. A network change, contact from that device, a push, or a registry update retries at once.

### 3.4 Paths

- A path is a road for the one link. There are three kinds: `direct` (a LAN or public address, IPv4 or IPv6), `tailnet` (the same connection carried across the Tailscale network), and `relay`. Paths are interchangeable; nothing above the link knows which one is in use.
- Reach never shrinks: any pair that can connect today by LAN, public address, tailnet, or relay can connect after the cutover. A network where only Tailscale gets through uses the tailnet path.
- Selection is by measurement. Cost of a path is `RTT x (1 + 16 x loss rate)`, both measured over 10 s; the RTT is the lowest RTT sample in that window. A relay's cost counts 1.5 times: a relay is a shared server with little bandwidth (2 to 4 Mbit/s per link on the owner's relays in 2026-12, less than a screen needs), and it carries the link over TCP, where one lost packet holds up everything behind it while QUIC sees no loss. So a direct or tailnet path takes over from a relay while it costs at most 1.2 times as much. Samples only ever run late (a stall, an acknowledgement held behind a lossy path's congestion window or lost on its way back), so the lowest one is the path's own delay and the loss term alone counts what losses cost. The current path's loss is read over at least 20 packets, so a quiet link does not leave on one lost probe. A candidate's loss is read over the last minute and counts in full, so a path that carries only probes does not look cleaner than it is: its ten probes in 10 s showed a line losing 4% as clean most of the time, and dev-remote and game's link moved between two roads on one such line every 15 s to 2 min. What a path lost while it carried the link counts for a minute after the link left it, so the link returns to a recovered path about a minute later than it would otherwise; leaving a lossy one is as fast as before. The smoothed RTT is what the app shows. At 13% loss a path costs about three times its delay, so a clean relay with up to about 1.6 times the delay takes the traffic. The link moves to another path only when it has been at least 20% cheaper for 10 s, and at once when the current path dies. A lapse of up to 5 s in that lead does not restart the wait: when the other side moves first, the return leg every measurement shares changes, and the paths' windows take a few seconds to agree. A path at least 20% cheaper than the one waiting, and seen for 5 s, takes its place in the same wait, so a path that was cheap enough first does not carry the link before the better road. A move does not restart the wait either: when the path just moved to turns out worse than a third one within 5 s (a second address on the same lossy line loses nothing while it carries only probes), the link moves on at the next decision, but never straight back. Each move doubles the hold before the next: 10 s, then 20, 40, 80, and at most 160 s while moves keep coming; it returns to 10 s after 10 minutes without a move. A move off a dead path is not held, but counts; a move onto the LAN neither is held nor counts, because the LAN rule is not a flip-flop between near-equal roads and a lossy LAN is left again as fast as any other path. On 2026-12-09 one pair moved 75 times in 6 hours between roads within a third of each other's cost (tailnet and direct, then direct and a relay, then two relays). Each move restarts the congestion controller's estimate of the new road, so a transfer slows down at every move, while choosing the better of two such roads gains little; a pair whose roads keep trading places makes at most three moves in any five minutes (roads that trade places every minute: three moves, then none until ten quiet minutes have passed, since an 80 s hold outlasts each road's lead), and a steady network still moves within 10 s. The move happens inside the connection, so nothing above it is interrupted. Implemented with Iroh's `PathSelector` and `path_events`.
- Two devices on one LAN keep their traffic on it. While a path to a private address answers and loses less than 6% (one lost probe on a quiet link reads 5%; a path losing 13% reads 9 to 11%), no other path is considered, and the link moves to it once it has answered for 5 s. Every other road between them (the router's public address, the tailnet, a relay) crosses the same LAN and then more, and they differ by a few milliseconds, less than the noise of their samples: chosen by cost, dev and build-pc's link moved between its LAN address, the router and the tailnet 82 times an hour. A LAN path losing 6% or more competes on cost like any other.
- The tailnet is used only as its own declared path: through the embedded Tailscale node, or through a socket bound to the Tailscale interface when the system's Tailscale is used. It joins the connection as an Iroh custom transport, so it is measured and selected exactly like the other paths.
- The tailnet path works under a one-way Tailscale ACL. Only the side that dialed a link opens its paths, and a Tailscale node lets in a packet its ACL refuses only as a reply on a flow the node opened itself. The owner's rules are one-way on purpose (tag:dev may reach tag:remote, tag:remote may not reach tag:dev), and when two devices dial at once the lower key's dial is kept. So dev-remote dialed game, game's node refused dev-remote's tailnet attempts, and the pair lost its only clean road whenever game's Tailscale node restarted (2026-12-09). The side that accepted a link therefore knocks: while the link has no tailnet path it sends a short non-QUIC datagram to the dialer's tailnet addresses at once and every 5 s, which opens the flow on its own node, and the dialer's next attempt comes in as a reply. Receivers drop knocks; older builds' QUIC drops them unanswered.
- The link never enters a tunnel by accident. Direct sockets bind to the physical interface on every platform (today only macOS does), and tailnet addresses (100.64.0.0/10, fd7a:115c:a1e0::/48) or local proxy addresses (198.18.0.0/15) are never direct candidates. That accident is what made one pair flip between two paths in the audit.
- Relays are Iroh relays reached over HTTPS: the owner's deployed relays plus, unless the owner turned them off, the public defaults.
- Every computer holds every one of the owner's relays, not only its nearest: it stays connected to each, and its card lists them all, its home relay (the nearest) first and the rest in the owner's order, so a new latency reading does not change the card. A relay delivers only to a device connected to it, so a link can use a relay only if the other device holds it; the dialer opens a path through every relay on the other device's card, and each is measured and selected like any other path. Before 0.2.61 a computer held only its nearest relay and its card named only that one, so game and dev-remote reached each other only through game's Guangzhou relay, which lost 30% with 2.7 to 5 s delays from dev-remote, while the US West relay dev-remote held answered it in about 160 ms. The nearest relay overall, public or owned, is still held as well. The per-computer fixed relay setting is gone: with every relay held, measurement chooses per pair. A card also names its home relay alone in `relay_url`, the only relay a device before 0.2.61 reads, so old and new devices keep their relay road while some still run the old build; delete that field once none does.
- A relay accelerates; it is not only a backup. The relay path stays open and measured beside the direct path, and it carries the traffic whenever its weighted cost is lower, for example when the direct path works but loses packets. The link returns to the direct path when that becomes cheaper again. Iroh's default selector treats the relay as backup only, which is why a lossy direct line is never left today; Kong's selector replaces that default.
- Every working direct path stays open and measured too, so two devices on one LAN find the LAN path beside the public one and move to it. Iroh closed every direct path but the selected one within a second (Kong patch 7 to iroh), so such a pair talked through its router's public address.
- Congestion control is BBRv3 with Kong's fix to noq (patch 3). It sends at the rate the path carries instead of filling the queue in front of it, so a screen's frames and small requests keep their delay during a transfer: through a 4 Mbit/s relay with a deep queue they waited about 0.9 s behind a transfer under Cubic and 0.05 to 0.1 s under BBRv3, and on a line losing 1 to 3% of its packets Cubic carried under 1 Mbit/s and BBRv3 10 to 14, with frames kept at a 23 ms delay where Cubic's reached seconds. Upstream noq's BBRv3 took the once-a-second probes of a quiet path as its capacity, so it paced the first requests after a pause, or several sent together, at a few kbit/s; the fix keeps a quiet path's measured capacity.

### 3.5 Session: requests

- One request is one stream. The first frame is a header: method, remaining time budget, lane, optional idempotency key, trace ID, caller device kind. The reply is one or more frames; closing the stream ends it.
- A closed stream is given back at once, however it ended. Until 2026-12-22 a stream whose other end had asked it to stop was given back only when Go's garbage collector ran, minutes later on an idle device; a connection allowed 100, so a link then stood still with its road alive. One connection now allows 4096, which only has to be more than the lanes ever use: they are what limits requests.
- Every request has a budget: the time until its reply starts. It covers admission, the lane queue, the trip, and the handler. The method's entry in the registry (section 4) sets it and nothing else does: the client honours the cancel of a caller's context and ignores its deadline, so no caller can quietly shorten a method's limit. The budget travels with the request and shrinks at every hop; the handler's context ends with it. The caller fails at the budget with `deadline_exceeded` when no reply has started, whatever the other side does.
- A reply that has started is never cut off for taking long. It fails only when no byte of it arrives for 15 s plus 16 round trips of its road (15 s when the road's round trip is not known, at most 175 s), with `stalled`. A sender whose flight was lost waits twice, four times, eight times the round trip before it sends again, so a reply on a live road that loses a third of its packets goes silent for 13 s at a 1 s round trip; a road that really died is ended by the link within 10 s whatever this allows. A large reply on a slow line then succeeds slowly instead of failing at a fixed time and being fetched again from the start. Every hop applies the same rule: a server forwarding a reply passes it on under it. A reply that ends without being whole JSON was cut on its way: the caller that reads it takes it for a lost link (`link_lost`, repeated once like any request whose stream broke), so half a document never reaches a decoder and never shows as a JSON error.
- Cancel is a stream reset. It reaches the handler as a cancelled context, through every hop.
- Forwarding joins two streams. The local server pairs the app's stream with a link stream and passes bytes, budget, cancel, and flow control straight through. It holds no queue of its own.
- Replies are compressed with zstd when the caller offers it (`Accept-Encoding`), which every request to another device does; a reply under 1 KiB goes as it is. One open of a remote session was 650 KB of JSON and 110 KB compressed. The frames of an events stream to another device are compressed the same way, each flushed as it is written. A device from before this rule ignores the offer and replies uncompressed; nothing else depends on it. A forwarding server passes the compressed bytes through untouched. The level is the one that brings base64 back to the size of the file it carries; the faster default left pictures a third larger.
- Requests are compressed as well. Every reply of a server offers it (`Accept-Encoding`), and a client on a link compresses a request over 1 KiB once the last reply did. The 16 MiB limit of a request applies to its decompressed size.
- Whole files travel over the direct routes `/api/fs/download` and `/api/fs/upload` as plain bytes. A whole text file is compressed on the way down when the caller offers zstd; a part of a file and anything that is not text go as they are.
- History loads as it is needed, newest first, a page at a time (owner, 2026-12-22). Opening a session sends its latest turns, for every provider: up to 50 of them, and no more than 2 MiB of JSON (a few hundred kilobytes compressed). Turns travel whole, except one too large for a page by itself: it travels as its prompt and newest steps (at least 20, at most 500), and marks the oldest step it carries (`earlier_steps_before`). Older history loads the same way through `agent.session.older_turns`: the turns before the oldest one held, up to 24 at a time and 2 MiB, as the person scrolls up, or, with `before_item_id`, the steps of one large turn before that step, as the person scrolls up through the open turn. Paging back from the end reaches every turn and every step once. A provider that reads turn by turn (Codex) lists turns from the newest, to open and to scroll up, and reads steps only as far as the page goes. It stops taking older turns after 5 s so the reply starts within its budget, leaves off a turn whose steps did not all arrive, and reports a history it could not read as an error, never as an empty page. A session that spans agents is read from each of them; if one does not answer in time, opening, scrolling up or rewinding reports the error instead of showing or cutting the history without it. What stays folded does not travel: a finished command's output over 4 KiB is left out until its step is opened, unless the person ran the command themselves. A step sent in short, whether for that or past the per-item caps on text and output, loads whole in one reply. Older pages drop tool results and diffs altogether, but keep running steps whole and short tool results, which cards such as charts are drawn from. The reason is the cost of a break: a reply that has to cross a slow road in one piece is lost whole when the road breaks or a hop gives up, and a session of heavy turns made that a 10 MB reply (2.7 MB compressed) that no slow road finished. A page is small enough that either costs one page, and every page that arrives is kept. The request journal's reply size is the bytes that crossed the line.
- Every reply states how long its handler ran (`Kong-Handler-Ms`), so the caller's journal tells a slow device from a slow line.
- Errors from the transport are a closed set: `deadline_exceeded`, `stalled`, `cancelled`, `link_lost`, `restarting`, `overloaded` (with `retry_after_ms`), `unsupported_by_peer`, `update_required`.
- Long work is never a long request. Starting a turn returns once the turn is accepted; progress arrives on a subscription.

### 3.6 Session: subscriptions

- One subscription is one long-lived stream, declared as a topic plus a cursor.
- Two kinds. A state topic (session list, presence, usage, host status) keeps only the latest value per key for a slow receiver. A log topic (turn items, terminal output) is ordered and resumes from its cursor out of the store; if the cursor is older than what is kept, the stream starts with a `reset` marker and a snapshot.
- The set of subscriptions is state owned by the subscriber's link layer. When the link comes up, every declared subscription is reopened from its cursor. One that cannot be reopened is reported to its owner as `failed` with the reason and retried on the reconnect schedule. Nothing is lost silently.
- A slow receiver slows only its own streams. No client is ever disconnected for being slow.

### 3.7 Lanes

| Lane | Carries | Concurrent per link | Default budget (until the reply starts) |
| :--- | :--- | :--- | :--- |
| Interactive | Send message, approvals, start or stop a turn, input control | 64 | 10 s |
| Normal | Lists, file info and previews, opening a session, git info | 32 | 15 s |
| Background | Usage checks, sync, presence, prefetch, journal upload, marking read, drafts | 4, and at most 2 new per second | 60 s |
| Bulk | File content, images, update bundles, port forwards, long jobs | 4 | None while the link is up |

- In every lane a reply that has started fails only after 15 s plus 16 round trips of its road without a byte (3.5).
- Background work is what nobody waits on, so it waits patiently: a narrow lane and a long budget, never a short limit. Marking a session read went last in line with 5 s to spare and failed whenever the line was busy.
- Lanes map to stream priority, so a higher lane is always sent first.
- Screen video and audio travel as datagrams on the same link, and the encoder adapts to the link's own measurements. The desktop app receives them from its server over the local link.

### 3.8 Admission and retry

- **Admission**: the caller's link layer checks the lane limits before opening a stream. A request over its lane's limit waits in a short queue (16 per lane per link) within its own deadline; when that queue is full it is answered `overloaded` at once, with when to try again. The receiver enforces the same limits per caller and target device as a second defence, with a 2x margin for the time between the caller admitting a request and it arriving.
- **Sharing**: identical in-flight calls to the same device for a method marked `shared` use one stream and one answer.
- **Breaker**: five calls in a row for one device and method that the device did not answer stop further calls for 5 s: no reply started within the budget, or the device replied `overloaded` or with an internal error. A slow reply, a stall, a lost link (a call that ran out of budget while the link was down or moving counts as one), a restart, a request that never got a stream (the device never saw it), the caller's own cancel and the method's own errors never count: the link handles a lost road, and a slow line is not a failing device. Any answer from the device, an error of its method included, starts the count again; a cancel, a lost link or a restart leaves it as it was. Calls in the window fail locally with `overloaded`. After the window one trial call goes through: success closes the breaker, failure opens it again for twice as long, up to 30 s. When the link to that device changes road or comes up again, its breakers close at once. The breaker sits on the hop that crosses the network, the link of the server or the phone to the device; a client that reaches a device through its own server has none, so one device's failures never pause its calls twice. Each opening is journaled as `paused`.
- **Retry has one owner**: the link layer retries a request once, only for methods marked `idempotent` or carrying an idempotency key, only after `link_lost` or `restarting`, and only inside the original deadline. The receiver remembers idempotency keys for 10 min and returns the first result. Feature code never retries a failed call in a loop. The file client of a mounted project repeats a lookup or read once after `deadline_exceeded` or `stalled`, because the program that reads the file sees only an I/O error and has nobody to ask again.
- **Polling has one owner**: every repeating call, and every wait for a condition, runs on one shared scheduler that applies interval, 10% jitter, backoff after failure (doubling up to 5 min, never sooner than an `overloaded` reply asks), and pauses a job while it reports it is not ready (its link is not `Up`, or its surface is not visible). `internal/archlint` (`ARCH-POLL`) rejects, in the app and its clients, a loop that waits on a timer and makes a call, and a timer callback that makes a call and schedules itself again.
- **Alarm**: more than 100 refused calls in a minute for one device and method, by a lane limit or an open breaker, write `flood_detected` with the calling feature. An open breaker alone is not a flood; it is journaled as `paused`.

### 3.9 Lifecycle

- **Hello**: the first exchange on a new link states protocol number, build, device kind, and the methods the device serves. A call to a method the other side does not serve fails locally with `unsupported_by_peer`. A different protocol number closes the link as `UpdateRequired`, shown on the device card; nothing else is attempted.
  - The hello travels on the link's control stream: the first stream of each connection, opened by the side that dialed, carrying one JSON line per frame. A device that sends no hello is a build from before it and needs an update.
  - A client of a server learns the server's hello from its link, or from the events welcome when it has no link (the desktop app on the same computer). A node client asks its node with `server.hello`. What a third device serves is judged by the server that forwards to it.
  - Feature code reads `unsupported_by_peer`; there is no API revision number.
- **Restart notice**: before a planned stop the device sends `going_away` with a reason (`restart`, `shutdown`, `suspend`) and when it expects to be back. It stops accepting requests, lets requests in flight finish for up to 3 s, then closes.
  - A server restart says it is back in 10 s; a device that does not say is waited for 15 s.
  - `shutdown` and `suspend` take the link `Down` at once instead of `Restarting`: nobody expects the device back soon, so requests fail at once rather than wait out their deadline. The device that left dials again itself when it returns.
- **Other side**: the link becomes `Restarting`. New requests wait, within their own deadline, instead of failing. Redial runs every 250 ms until the expected return, then on the normal schedule. Subscriptions resume from their cursors. The app shows the device as restarting, not as an error (an update is one kind of restart).
  - A planned restart hands every client's session to the next server process: identity, epoch, the events it keeps for resume, and the sessions it follows, here and on other computers. A client that returns within its grace period resumes from its cursor; one that does not is released as usual. The session list's revision is kept across the restart, and the next process sends each returning client the list and terminals whole, so nothing it holds goes stale.
  - What is on a phone's screen stays while its computer restarts. Should its session not survive, the client fetches everything again, as after any reset.
- **Updates restart only when idle**: no running turn, no background task, no pinned provider service, no screen viewer, no held control. Detached session services survive the restart and do not block it. "Restart now" overrides.
  - The server refuses a stop without `force` while any of these holds; the app's automatic update asks without it, "Restart now" with it.
  - With updates set to install automatically, the app needs no click: it restarts into the downloaded update once the computer is left alone for 5 minutes, or at once when its screen is locked. It waits while a session runs, somebody is on this computer's screen, or another computer's screen is open in Kong. It comes back as it was: a closed window stays closed. A version that did not install is not tried again without a click.
  - A server from before this protocol (0.2.58 and older) still on the computer after the app updates takes no request, but its `/api/status` page states its build, running turns, screen viewers, and held control. The app and `kong server stop` read that page, apply the same rules, and end its process instead of calling `server.stop`.
- **Phone**: when iOS suspends the app the link closes with `going_away(suspend)`; a push or foreground return reopens it and subscriptions resume.
  - Only when background keep-alive is off: with it on, the app keeps running and its links stay up.

### 3.10 Evidence

- **Link journal**, always on, on every device: `up` (with the other device's build and kind from its hello), `down`, `path_changed`, `measured` (delay or loss moved noticeably), `restarting` (the other device's restart notice), `update_required`, `paused` (a breaker opened, with the method and for how long), `flood_detected` (with the method), each with reason, path kind, RTT, and loss. The start of a dial is not journaled; the `up` or `down` that ends it is.
  - A `path_changed` says why the link moved: `dead` (the road heard nothing for 3 s), `cheaper` (it cost at least 20% less for the whole hold), `lan` (a LAN road answered), or `first`. It names the road left and the road taken, each with its RTT and loss as the selector measured them when it decided, and the hold that applied. Without the why, the 2026-12-09 audit could not tell a dying road from two near-equal ones trading places.
  - Metadata only, in memory, the last 1000 entries. The same event and reason for the same device in a row fold into one entry with a count and the last time, so a device that stays off does not push everything else out.
- **Request journal**: every request the other device's method never answered (budget passed, stalled, link lost, restarting, overloaded, update required) and every request slower than 2 s or half its budget, with device, device kind, method, lane, duration, budget, outcome, and path. Each entry also says where the time went: how long it waited for its lane, how long for a stream on the link, when its reply started (never, for one that got no answer), how long the other device's handler ran by its own account, and how many bytes the reply carried. A quick error of the method itself, such as `not_found`, is not a stall and is not journaled, and a bulk transfer, which takes as long as its size needs, is journaled only when it fails. The last 1000 entries.
  - Every client a computer's server opens to another computer journals its requests there; a request routed through that computer to another one names the final device.
- **Phone**: keeps the same two journals of its own links and requests. While its session with the computer it is connected to is open, it uploads both on the background lane: once when the session opens, then after new entries settle (5 s), at most every 30 s. Each upload carries the whole journal and replaces the previous one, so a lost upload costs only the wait for the next. Its own uploads are not journaled. The computer names the journal by the key of the link the upload came on, and keeps the latest 16 phones.
- **Reading it**: `mesh.links.stats` (live) and `mesh.links.journal` (history, with the phones' uploads) on every computer; `mesh.links.stats` names each device by its key, as the journals do.
  - `kong mesh doctor` starts from any computer and reads every other computer through it: every pair with state, path, delay, and loss, then drops, path changes, hung and slow requests, and floods over the window (`--since`, 1 h by default); then every request that stalled or failed, newest first, with its pair, method, lane, time against its deadline, outcome, and path. `--json` prints what each computer reported.
  - Device cards show the link's state, path, delay, and loss, such as "Relay · 180 ms · Loss 1.3%"; loss appears once the link loses packets. A restarting computer shows "Restarting…", one running a Kong it cannot talk to "Needs update".
  - A request that fails for the network says so in words, with the road and its delay when the link is up: "dev-remote did not answer in time (Relay · 2.7 s)", "The reply from dev-remote stopped arriving", "Calls to dev-remote are paused for 10 s". The error code stays in the details, not in the sentence.

## 4. Method Registry

Every RPC method is declared once, in one table ([methods_table.go](../../internal/kongproto/methods_table.go)), with: lane, budget (when it differs from its lane's), `idempotent`, `shared`, and `ordered`. Admission, budgets, retry, sharing, help output, and the hello method list are all read from this table, and it is the only source of a request's budget: the client ignores a deadline on the caller's context and honours only its cancel, and callers carry no timeouts of their own around calls. The server refuses a method that is not declared, `RegisterMethod` panics on one, and `internal/archlint` fails the build when code calls or dispatches a method name the table does not declare.

## 5. Intention Groups

All groups land on one branch as separate commits. Nothing ships until every group passes Group 7. No release contains both the old and the new protocol.

1. **[Preparatory Refactor: Declare every method in one registry]**
   - **Scope**: Replace per-call registration arguments with a registry entry per method (lane, deadline, `idempotent`, `shared`, kind).
   - **Invariant**: Metadata only; runtime behavior and existing tests are unchanged.
2. **[Link Layer: One connection per device pair]**
   - **Scope**: `Link` interface with QUIC, Local, and SSH implementations; link manager with states, liveness, reconnection, and simultaneous-dial resolution; path selector, the tailnet path, excluded address ranges, and physical-interface binding on all platforms. Deletes the multi-route connector, its dial plan, stagger, rescue thresholds, LAN cooldown, and the P2P connection pool.
   - **Invariant**: At any moment there is at most one connection between two devices; killing the active path moves traffic to another path within 6 s without a link state change; with direct paths blocked and only Tailscale reachable, the link comes up on the tailnet path; with a direct path at 13% loss beside a clean relay, traffic moves to the relay path and returns when the direct path recovers.
3. **[Session Protocol: Streams for requests, subscriptions, and media]**
   - **Scope**: Stream-per-request with header, budget, cancel, and lanes; subscription streams with cursors and the two topic kinds; forwarding by joining streams; media datagrams over the device's link. Deletes the WebSocket control channel between devices and inside QUIC, its keepalive loops, the outbound event queue and its overflow disconnect, and best-effort re-subscription.
   - **Invariant**: No request outlives its deadline on the caller; a cancelled request's handler observes cancellation; a stalled receiver on one stream does not delay any other stream.
4. **[Admission and Retry: One owner for limits, retries, and polling]**
   - **Scope**: Lane limits, sharing, breaker, idempotency keys, the single retry rule, the shared polling scheduler, the `flood_detected` alarm, and the archlint check. Deletes every private retry loop and polling timer in feature code.
   - **Invariant**: A caller that issues 10,000 background calls per second produces at most 2 streams per second per device and one `flood_detected` record, while interactive latency stays within its target.
5. **[Lifecycle: Hello, restart notice, resume]**
   - **Scope**: Hello with protocol, build, kind, and method list; `going_away` and drain; `Restarting` behavior on the other side; update-when-idle for the server; phone suspend and resume. Deletes the API revision constants and wire-level `method_not_found` handling for missing peer features.
   - **Invariant**: A planned restart loses no subscription event and fails no idempotent request; a method the peer lacks never reaches the wire.
6. **[Evidence: Journals, whole-mesh view, device card states]**
   - **Scope**: Link and request journals, phone upload, `mesh.links.journal`, `kong mesh doctor`, device card state, path, delay, and loss. Deletes the split outbound and return route rows and the false small-MTU warning for the Tailscale adapter. Locale keys are kept in sync in `locales/en.json` and `locales/zh-Hans.json`.
   - **Invariant**: Any stall longer than 2 s on any device, phone included, can be attributed to a device pair, a path, and a method from a computer without touching the other device.
7. **[Verification Gate: Mesh test under bad conditions]**
   - **Scope**: An automated mesh of in-process devices with injected delay, loss, path death, a Tailscale-only network, a lossy direct path beside a clean relay, link death, restart, and a flooding caller, run by the release script.
   - **Invariant**: Every row of section 7 passes; a failing row blocks the release.
   - **Implemented** as `script/mesh-gate.sh`, which `script/publish-release.sh --publish` runs before the full suite. Each row runs alone, since CPU load from other tests upsets timing; a row that fails every attempt, or whose test skips, fails the gate. The rows whose assertion is a wall-clock deadline or latency bound repeat up to three times and pass on their best run, so unrelated machine load alone cannot block a release; functional rows stay a single hard run. In-process there is no relay server, so the tailnet road stands in for the clean relay of row 3: both are a second, separately measured path of the one connection. Of the bullets under the table, zero work at rest is a gate check; "nothing waits on iCloud" and "no network call on the UI thread" are not yet checked automatically.

Second round (0.2.61), from the second audit. Same rules: one branch, one commit per group, nothing ships until Group 15 passes, and no device runs half of it.

8. **[Evidence: Say why and where the time went]**
   - **Scope**: The selector records why it moved and what both roads measured; `path_changed` carries it. The request journal records lane wait, reply start, the handler's own time (`Kong-Handler-Ms`), and reply size. `paused` replaces `flood_detected` for an opened breaker.
   - **Invariant**: From one computer, every road change of every pair names its reason and both roads' cost, and every journaled request splits its time into waiting, the other device's handler, and the line.
9. **[Session: The request clock]**
   - **Scope**: The budget runs until the reply starts; a started reply fails only after 15 s plus 16 round trips of its road without a byte (`stalled`), in every lane and on every forwarding hop. The client ignores the deadline of a caller's context. Background budget 60 s. Deletes the app's own timeouts around calls (remote session open, mark read, file checks, draft saves, profile sync and the rest) and the unused bulk idle constant.
   - **Invariant**: A 650 KB reply over a path with a 1 s round trip and 30% loss arrives whole on the first try; a reply that stops arriving fails within 16 s on a road under 60 ms, and within 15 s plus 16 round trips on a slower one; no caller's timeout shortens a method's budget.
10. **[Session: Compression, no size cap]**
   - **Scope**: zstd replies and events frames on requests that offer it, offered by every request to another device; a forwarding server passes them through. Deletes the hydrate trimming and its 450 KiB budget.
   - **Invariant**: A session open's reply crosses the link at most a quarter of its JSON size; a device from before this group still gets plain replies.
11. **[Admission: A breaker for devices that do not answer]**
   - **Scope**: Counts only no reply within the budget, `overloaded` from the device, and its internal errors; at most 30 s open; closed when the link changes road or comes up; only on the client whose link crosses the network. The flood alarm counts refusals only.
   - **Invariant**: A device that answers slowly, or whose replies stall, is never paused; one that stops answering is paused within five calls and called again within 30 s, or at once when its link changes road.
12. **[Paths: Each move makes the next one wait longer]**
   - **Scope**: The selector's hold doubles per move up to 160 s and returns to 10 s after 10 quiet minutes.
   - **Invariant**: Two roads whose costs trade places every few seconds cause at most 3 moves in 5 minutes; a clearly better road on a steady network still takes over within 12 s.
13. **[Paths: Every relay]**
   - **Scope**: Iroh patch: every owner's relay is held like the home relay and published; cards list every held relay, the home relay first; the dialer opens a path through each. Deletes the fixed relay setting, its preference, CLI flag, UI and locale keys.
   - **Invariant**: Two devices that hold the same three relays have three measured relay paths, and the link takes the cheapest.
14. **[Evidence: Network failures in words]**
   - **Scope**: Transport errors shown to people as sentences with the road and delay, in English and Chinese; the code stays in the details.
   - **Invariant**: No screen shows a bare `deadline_exceeded (504)` or `overloaded (503)`.
15. **[Verification Gate: The second audit's conditions]**
   - **Scope**: Gate rows for a large reply over a slow lossy path, a slow device not being paused, two roads trading places, and the tailnet under a one-way ACL.
   - **Invariant**: Every row of section 7 passes.
   - **Implemented** as rows 14 to 17 of `script/mesh-gate.sh`. The large reply crosses a real link between two in-process devices through Kong's own client, compressed as a session open is; it took 8 to 21 s in trials, so the old 20 s cut would have failed some. Roads trading places is checked on the path selector itself.

## 6. Removed

| Removed | Replaced by |
| :--- | :--- |
| Separate LAN and Tailscale connections, each with its own protocol | `direct` and `tailnet` paths of the one QUIC link |
| The `kong relay serve` stream forwarding and its `relay` route, which no device uses (its push forwarding stays) | The deployed Iroh relays, as the `relay` path |
| Per-direction and per-feature connections; remote desktop's own dialing | One link per pair, owned by the server or the phone app |
| Fixed route order, 250 ms stagger, RTT rescue thresholds, LAN cooldown | Measured path cost |
| WebSocket control channel and 15 s keepalive loops | Streams; liveness in the link |
| 512 frame / 8 MiB outbound queue and slow-client disconnect | Per-stream flow control and state topics |
| Park offline after five dials | Reconnection that never stops |
| API revision check and `method_not_found` at runtime | Hello with method list |
| Feature-level retry loops and polling timers | One retry rule, one scheduler |
| Tailnet-derived host IDs | Device keys |
| Callers' own timeouts around calls; a deadline covering the whole transfer | The method's budget until the reply starts, then the progress rule |
| The 450 KiB hydrate trimming | Compressed replies with no size cap |
| A breaker that counted slow replies and lost links, open up to 5 min, in both the app and its server | A breaker for devices that do not answer, up to 30 s, on the hop that crosses the network |
| `flood_detected` for an opened breaker | `paused`; `flood_detected` only for refused calls |
| One relay per computer, and the fixed relay setting | Every owner's relay held and listed; measurement chooses per pair |

## 7. Hard Invariants and Acceptance

| Measure | 2026-12-08 | Required |
| :--- | :--- | :--- |
| Connections between two devices | One per direction, route, and feature | 1 |
| Pairs that can connect | Whichever separate route works | Every pair reachable today stays reachable, Tailscale-only networks included |
| Direct path at 13% loss beside a clean relay | Stays on the direct path; the relay is backup only | Traffic is on the relay within 20 s and returns when the direct path recovers |
| Requests alive past their deadline | 205 in a week on one Mac, worst 23 min | 0 |
| Calls one feature can put on the wire | 1,389 per second | Lane limit; `flood_detected` within 60 s |
| Dead path noticed | 20 to 45 s | 6 s, link `Down` at 10 s |
| Planned restart | All links cut, requests stranded | Other devices resume within 5 s of return; no lost subscription event |
| Interactive round trip during a 1 GiB transfer plus a background flood, through an 8 Mbit/s bottleneck with a deep queue | Queues behind both | At most 1.5 x path RTT + 50 ms at p95 |
| Path switches on a steady network | 3 in 200 s on one pair | At most 1 per minute |
| 16 small requests sent together, on a quiet link or a busy one | 10 to 37 round trips | At most 4 round trips |
| Two devices on one LAN | Talk through the router's public address | On the LAN path within 20 s, and never off it while it works |
| A clean direct path about as fast as the relay in use | Stays on the relay, 2 to 4 Mbit/s | On the direct path within 12 s |
| Explaining a stall | Manual log reading per device; phone unreadable | One command, every device |
| A 650 KB reply over a path with a 1 s round trip and 30% loss | Cut at 20 s and fetched again, every time | Arrives whole on the first try |
| A device that answers in 50 ms over a slow line | Paused by the breaker after five timeouts | Never paused |
| Two roads whose costs trade places every few seconds | A move every 11 s to 2 min | At most 3 moves in 5 minutes |
| A tailnet under a one-way ACL, dialed from the refused side | No tailnet road | On the tailnet road |
| 4,700 requests on one link, read whole, left halfway or cancelled | Stands still after 100 until the garbage collector runs | Each gets its stream at once |

- **Zero work at rest**: with every link `Up` and no activity, the only traffic is path keepalive. A device that is not in the registry is never dialed.
- **Nothing waits on iCloud**: it introduces devices; no link or request depends on it being reachable.
- **No network call on the UI thread**: the client API is asynchronous and context-bound.

## 8. Cutover

1. The release is pushed to every device over the existing links while all devices still run the old version.
2. Each device restarts into the new version. From that moment it speaks only the new protocol.
3. A device that missed the push shows `UpdateRequired` on the others and updates through its own updater, which uses HTTPS and does not depend on the mesh.
4. Rollback is the previous release on every device, pushed the same way. The two protocols never run side by side.

## 9. Non-Goals

- Who is one of the user's devices, and what it may do: [devices.md](devices.md).
- Agent turns surviving a server restart belongs to `internal/agentsvc`.
- App freezes, memory pressure, and low disk space are separate work; this spec only guarantees that the network does not cause them and is not blamed for them.
- No routing through a third device. Every pair links directly or through a relay.
- No changes to the Apple Screen Sharing protocol; its connections become bulk streams and datagrams on the link.
- **Diff hygiene**: no unrelated renames or formatting; pure refactors stay separate from behavior changes.

## 10. Decisions

Taken:

- QUIC is the only device-to-device transport. A second protocol stack is what made a pair have many connections.
- Tailscale is a road, not a second connection. Some networks only get through on Tailscale, so it stays as a path of the one link. What is removed is the separate Tailscale connection with its own protocol, and the accidental use of tailnet addresses as direct paths.
- The relay accelerates. It is chosen by measurement whenever it is clearly the better road, not only when the direct road fails; its cost counts 1.5 times for its small bandwidth and TCP stalls.
- The server owns the link on a computer, media included, so control and video share one congestion view and one path choice.
- Single cutover. A compatibility mode would keep both stacks alive, which is the problem being removed.
- Admission waits briefly before it refuses. Refusing at once dropped legitimate one-shot calls (a mesh profile sync, a fifth bulk transfer) that a short wait serves; a full queue still refuses at once, so a flood cannot build up.
- Status reads a person waits for (`server.status`, `management.status`, provider status and lists, `hosts.discover`, port and capture lists, and the like) are on the Normal lane, not Background. Background is for work nobody watches: sync, presence, prefetch, journal upload, marking read.
- A time limit measures whether an answer is coming, not how big it is. Raising the limits instead would hide a dead device for longer and bring back the multi-minute hangs of the first audit; the budget until the reply starts stays short, and progress decides after that.
- The method table is the only source of a request's budget. Two sources combined by "the shorter wins" turned 30 s into 20 s without anyone noticing.
- Nothing is cut away to fit a time limit; that is what failed. History is paged (owner, 2026-12-22), and no reply has a size cap (owner, 2026-12-09): compression and the progress rule carry the large ones.
- Compression is negotiated per request, so devices of either version keep talking without a protocol change.
- The breaker stays, narrowed: the floods of the first audit (1,389 calls a second) were real, and a device whose method keeps failing must not be hammered; but only a device that does not answer is paused, and never for long.
- Relay placement (owner, 2026-12-09): three relays are deployed, in Shenzhen, Guangzhou and US West. Every computer holds all of them and the link measures each per pair, instead of adding a relay near dev-remote.

Needs the owner:
- **Dependency**: Iroh's path selector and custom transports (used for the tailnet path) are behind its `unstable-custom-transports` feature in 1.6. Iroh and its QUIC state machine, noq-proto, carry Kong's patches and are upgraded together and deliberately. They live in Kong's own forks, [kilingzhang/iroh](https://github.com/kilingzhang/iroh) and [kilingzhang/noq](https://github.com/kilingzhang/noq): branch `kong-1.6` is the upstream 1.6.0 tag plus one commit per change, and each commit Kong builds against is tagged `kong-1.6.N` and pinned by commit in `internal/irohp2p/rust/Cargo.toml` and `Cargo.lock`. The `KONG-PATCHES.md` at the root of each fork lists the patches and the rules for keeping it: push the fork before the Kong commit that pins it, never move or delete a tag Kong pinned (`kong-1.5` stays for releases built on 1.5.0), and upgrade by starting a branch from the new upstream tag and cherry-picking the patches onto it. To edit a patch from Kong, clone the fork beside Kong and put `[patch.crates-io]` entries with `path` pointing at the clone's crates (`iroh`, `iroh-base`, `iroh-dns` and `iroh-relay`, or `noq-proto`) into `internal/irohp2p/rust/.cargo/config.toml`, which git ignores; Cargo then builds the clone and rewrites `Cargo.lock` to match it. Commit and push the clone, tag it, pin the new commit in `Cargo.toml`, delete the override, and build once so `Cargo.lock` holds the pinned commits again. The mesh gate checks that every pinned commit carries a tag in its fork. The tailnet path is built and proven first in Group 2, because the design depends on it.

## Execution and Review Contract

- Implement the Intention Groups in order and verify each group's invariant before the next. One commit per group.
- A required change outside these groups, or to a shared contract not named here, becomes a new Intention Group. It is not folded into an existing one.
- Each group deletes what it replaces in the same commit, including fields, RPCs, locale keys, and retired tests.
