# Kong patches to noq-proto 1.5.0

This is noq-proto 1.5.0 from crates.io (MIT / Apache-2.0, see `LICENSE-MIT`
and `LICENSE-APACHE`), the QUIC state machine under iroh, with its tests and
benches removed and the patches below. It is used through `[patch.crates-io]`
in `internal/irohp2p/rust/Cargo.toml`. Upgrade it together with iroh: copy
the new release over `src/` and `Cargo.toml`, drop `src/tests` and the
`[[bench]]` target, then reapply the patches.

1. **Each path's raw RTT sample** (`RttEstimator::sample` in
   `src/connection/paths.rs`, `PathStats::rtt_sample` in
   `src/connection/stats.rs`, filled by `Connection::path_stats`). It is the
   most recent RTT sample less the peer's ack delay, exactly as the smoothed
   RTT takes it. Kong's path selector (`internal/irohp2p/rust/src/path_select.rs`)
   uses the lowest sample of the last 10 s as a path's delay: the smoothed
   RTT of a path that carries only a probe a second keeps late samples for
   many seconds, and acknowledgements that come back over a lossy path run
   late most of the time, so judged by the smoothed RTT the link stayed on a
   lossy road or missed a recovered one.
2. **Only a received packet keeps the connection alive**
   (`Connection::permit_conn_idle_reset` in `src/connection/mod.rs`, used by
   the packet builder in `src/connection/packet_builder.rs`). RFC 9000
   §10.1 restarts the idle timer with the first ack-eliciting packet sent
   since the last one received. Upstream tracked that per path, and every
   new path starts allowed, so each path iroh opened on a dead link (its
   road retries, holepunching) restarted the connection's idle timer: a
   link whose every road had died stayed up for up to 45 s instead of
   10 s. The connection-wide permission is now one flag, set on receive and
   cleared by the first ack-eliciting send on any path; each path's own
   idle timer still restarts per path.
3. **A quiet path keeps its measured capacity**
   (`Bbr3::on_end_acks` in `src/congestion/bbr3/mod.rs`, with the unit test
   `quiet_path_keeps_its_bandwidth`). BBRv3 ignores the delivery rate of
   packets sent while the sender had too little data to fill the path
   (application limited). Upstream cleared that mark once the marked data
   was delivered and set it again only on the next acknowledgement, so on a
   path carrying only a probe a second every other probe went out unmarked,
   its rate of a packet a second became the path's capacity within a few
   seconds, and the first requests after a pause, or several sent together,
   were paced at a few kbit/s and took 10 to 37 round trips. The mark is
   now set again in the same acknowledgement batch while the path is still
   short of data, as the draft's `CheckIfApplicationLimited` does before
   every send.
