# Kong patches to noq-proto 1.5.0

This is noq-proto 1.5.0 from crates.io (MIT / Apache-2.0, see `LICENSE-MIT`
and `LICENSE-APACHE`), the QUIC state machine under iroh, with its tests and
benches removed and the patch below. It is used through `[patch.crates-io]`
in `internal/irohp2p/rust/Cargo.toml`. Upgrade it together with iroh: copy
the new release over `src/` and `Cargo.toml`, drop `src/tests` and the
`[[bench]]` target, then reapply the patch.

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
