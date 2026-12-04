# Mesh Networking, Single Client Kernel & SQLite Store

- **Status**: Active
- **Domain**: Multi-device networking, control-plane admission, client state model, and local persistence

## 1. Code Ownership

- **SQLite Store (`<StateDir>/kong.db`)**: [db.go](../../internal/kongdb/db.go), [schema.go](../../internal/kongdb/schema.go)
- **Server Mesh & Control Plane**: `internal/kongd` (`server.go`, `peer_hub.go`, `hosts.go`, `mesh_registry.go`, `tailnet_mesh.go`, `pairing.go`), `internal/transport/{p2p,relay,ssh*}`
- **Native P2P Transport**: `internal/irohp2p`
- **Control Protocol & Shared Transport Client**: `internal/kongrpc` (`client.go`, `types.go`, `ws.go`), `internal/transport/{meshconn,remotertp}`, `internal/daemonctl`
- **Unified Client Kernel**: [client.go](../../internal/client/gateway/client.go), [manager.go](../../internal/client/gateway/manager.go), [mesh.go](../../internal/client/gateway/mesh.go)
- **Device-Local Client Preferences**: [device.go](../../internal/client/prefs/device.go), [client_prefs_store.go](../../internal/client/gateway/client_prefs_store.go)

## 2. Architecture & State Boundaries

1. **Single SQLite Store per Node & Disposable Client Mirror Cache**:
   - Every persistent daemon and session record on a host lives in `<StateDir>/kong.db` (`internal/kongdb`), covering node identity, `MeshProfile`, `NodeConfig`, encrypted `NodeSecrets`, `WorkspaceLayout`, `peer_nodes` (plus debounced peer `AgentIndex` snapshots for instant offline display and incremental reconnect), projects, sessions, engine history caches, composer drafts, and extension overlays.
   - Desktop and mobile clients maintain only one disposable, one-way SQLite mirror cache (`<UserDataDir>/client-cache.db`, `internal/clientcache`, zstd-compressed, LRU-bounded) storing server-delivered node `AgentIndex` snapshots and settled session `HydrateResult`s so cold starts render immediately and bootstrap/attach requests fetch only incremental deltas. Business state, preferences, drafts, and credentials never live in `client-cache.db` and deleting it never loses user data.
   - Settings that belong to one installation (window and layout geometry, density, notifications, shortcuts, update automation, terminal interaction, viewer options, last session project) live in `<ClientDataDir>/client-preferences.json` (0600, atomic rename) and never enter `MeshProfile`. Account-wide settings (language, themes, fonts, model choices, follow-up and archive policy, usage view, mesh relays) stay server-owned in `MeshProfile`. A legacy profile that still carries moved fields is captured once under the server config key `device_preferences_legacy` and adopted by each installation on its next bootstrap.
   - `client-preferences.json` is the only client-owned settings file. Do not introduce other standalone `.json` or `.toml` state files under `<StateDir>` or client user-data directories.
2. **One Stateless Rendering Client Across Desktop and Mobile**:
   - Desktop (`macOS`) and mobile (`iOS` / `iPadOS`) share one `gateway.Client` (`internal/client/gateway`) implementation. Platform differences are limited to OS window/lifecycle shells and how the initial ingress `kongd` connection is established (local Unix socket on macOS; paired remote gateway on mobile).
   - The client renders state and dispatches actions over `kong.control.v1` without maintaining parallel local-vs-remote settings state tables or holding provider/translation secrets in client preferences. It stays stateless for server-owned business data; only the installation-local rendering preferences in `client-preferences.json` persist on the client.
3. **Server-Mediated Peer Mesh Across Five Transports**:
   - Each `kongd` node connects to peer nodes over five transport paths while preserving native transport security: local Unix domain socket, LAN mDNS, Tailscale (`tsnet` / `tailscaled`), managed SSH tunnels (`internal/transport/sshtunnel`), and Iroh QUIC P2P (`internal/irohp2p`) with optional end-to-end TLS 1.3 relay fallback (`kong relay serve` / TURN).
   - Mutual `kongd` peers over Iroh P2P share one persistent listening/dialing `irohp2p.Endpoint` per daemon and coalesce `A <-> B` traffic onto a single bidirectional QUIC connection per remote EndpointID (authenticated via `mesh_peer` + `p2p_bidirectional`, with deterministic EndpointID glare resolution and stream send-priority isolation).
   - Remote node operations route through the ingress `kongd`'s `PeerHub` (`node_id` targeting) so mobile clients can reach SSH-connected Linux hosts and peer Macs through one connection.
   - Each execution device owns its hardware description and custom labels. It caches static hardware attributes and publishes them with its labels in its `NodeCard`. Authorized label edits persist on the owning device. Available memory, workspace disk space, and running turn counts are sampled on demand for placement. Idle devices need no resource polling.
4. **Two-Tier Admission Boundary**:
   - Control-plane authorization distinguishes local kernel-verified same-UID Unix peers from authenticated external paired/mesh peers, with explicit capability checks for device management and desktop control.
   - Devices on the same iCloud account connect automatically. The paired devices page lists connected iCloud apps by device name, with no separate account row or controls. Multiple connections from the same running app count once. Manually paired devices remain listed and manageable.
   - Pairing again by QR code or PIN replaces the same Kong installation’s old manual pairing and ends its old access. The match requires a device key, not a display name. An older pairing can be linked to that key when the device reconnects using its existing credential. Unidentified records and iCloud access are left alone.

## 3. Hard Invariants & Non-Goals

- **Same-account iCloud discovery reads current state, never history**: the local account scope derives from the CloudKit user record on every platform, so one account yields the same scope value everywhere and all of its devices meet in the one `KongMesh` zone. Every sync runs one paginated query for the zone's current `KongMeshItem` node cards and replaces the cached set, so a cold install converges in one request no matter how much zone change history exists, and a card deleted on another device disappears by not matching. The query relies on the `kind` Queryable index deployed to the Production schema; no change token, history replay, or directory record exists.
- **Zero background polling when unconfigured or offline**: iCloud mesh signaling, Tailscale sync, and relay probes stay idle when signed out or when no peers are configured. When a peer stops (`server_stopping` / mDNS goodbye / CloudKit `stopped`), sleeps (`os-will-sleep`), or exhausts the finite reconnect ladder (`HostBackoffSchedule`), its connector parks in `HostStateOffline` with zero background timers and wakes strictly on peer-online signals (CloudKit push, inbound peer dial, Tailscale peer online edge, or explicit user probe).
- **Dirty-checked broadcasts**: `mesh_profile_changed`, `network_changed`, and `agent_index_delta` events emit only when visible values change.
- **Non-Goals**: No dual-write JSON compatibility layers, no desktop ingress-gateway switching UI, and no separate SSH host registry outside `peer_nodes`.
