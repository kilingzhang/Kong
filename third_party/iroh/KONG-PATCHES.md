# Kong patches to iroh 1.5.0

This is iroh 1.5.0 from crates.io (BSD-3 / MIT / Apache-2.0, see `LICENSE-BSD3`),
with its examples, tests and benches removed and the patches below. It is used
through `[patch.crates-io]` in `internal/irohp2p/rust/Cargo.toml`. Upgrade it
deliberately: copy the new release over `src/`, then reapply these patches.

1. **Path selection runs every second** (`src/socket/remote_map/remote_state.rs`,
   `RESELECT_INTERVAL`). Upstream asks the `PathSelector` only when a path opens
   or closes. Kong's selector measures RTT and loss over time and must be able
   to move the link to the relay while a lossy direct path is still open. The
   same tick pings every open path (`ping_all_paths`): each side sends on the
   path it selected, and noq's per-path keepalive restarts on every received
   packet, so without it the side receiving data on a path never sends on it
   and the other side sees that busy path as silent and idles it out.
2. **Tailnet and proxy addresses are never direct candidates**
   (`src/socket/kong.rs`, used by `local_candidates` in `remote_state.rs`):
   100.64.0.0/10, fd7a:115c:a1e0::/48 and 198.18.0.0/15. The tailnet is Kong's
   own custom transport path.
3. **A socket hook on every IP transport bind** (`src/socket/kong.rs`, used by
   `IpTransport::bind` in `src/socket/transports/ip.rs`), so Kong pins direct
   sockets to the physical interface on every platform, including after the
   rebinds iroh does on a major network change.
4. **Every relay and custom road is a measured path** (`open_measured_roads` in
   `src/socket/remote_map/remote_state.rs`). Upstream opens a relay path beside
   a direct first path, and a custom-transport address only when it is the
   first path or gets selected, so the selector could never compare the
   tailnet with direct. Each client connection now opens a path to every known
   relay and custom address when it starts and when addresses are learned, and
   retries one with no open path every 5 s (`ROAD_RETRY_INTERVAL`) so a road
   that comes back is measured again. Direct paths still come from
   holepunching.
5. **A send filter for mesh tests** (`src/socket/kong.rs`, asked by
   `IpSender::poll_send`): when set, it can drop or delay IP packets by
   destination and size, which Kong's in-process mesh test uses to inject
   loss, delay and a bottleneck and to block direct paths. It is never set in
   production, where the check is one atomic load.

6. **Which connection a path candidate belongs to**
   (`PathSelectionData::path_key` in `src/socket/remote_map/remote_state.rs`).
   The selector sees each network path once per connection to the remote,
   with that connection's own counters. While two connections to one device
   overlap (both dialed at once, and the losing one finishes its requests),
   Kong's selector adds up each one's progress; without telling them apart,
   switching from one connection's counters to the other's read as packets
   received on a dead path and kept it selected until iroh abandoned it.

7. **Every open direct path stays open** (`apply_selected_path` in
   `src/socket/remote_map/remote_state.rs`). Upstream kept one IP path per
   connection and closed the others as soon as a path was selected, so a
   second direct path, such as the LAN beside a public address, was closed
   within a second of opening, before Kong's selector (which moves only after
   a path has been cheaper for 10 s) could choose it. Two Macs on one LAN
   talked through their router's public address because of it. A path that
   stops answering is still abandoned by its own idle timeout. With more paths
   open, Kong raises the connection's path limit from iroh's 8 to 16
   (`max_concurrent_multipath_paths` in `internal/irohp2p/rust/src/lib.rs`).

Public additions: `iroh::endpoint::set_ip_socket_configurator`,
`iroh::endpoint::set_ip_send_filter`, `iroh::endpoint::SendVerdict`,
`iroh::endpoint::is_excluded_direct_ip` and `PathSelectionData::path_key`.
