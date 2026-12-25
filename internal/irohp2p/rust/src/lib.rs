//! Rust implementation of Kong's `internal/irohp2p` link transport using `iroh`.
//!
//! One Ed25519-authenticated, end-to-end encrypted QUIC connection per device
//! pair. Its paths are chosen by `path_select` (measured cost, relay as an
//! accelerator), the tailnet joins as a custom transport (`tailnet`), and
//! there is one direct socket on each physical interface, pinned to it
//! (`ifaces`).

mod faults;
mod filler;
mod ifaces;
mod large_data;
mod mygo;
mod path_select;
mod tailnet;
mod tun_bypass;

use iroh::address_lookup::memory::MemoryLookup;
use iroh::dns::{DnsResolver, NameserverConfig};
use iroh::endpoint::{
    presets, Connection, ConnectionError, QuicTransportConfig, RecvStream, SendStream, VarInt,
};
use iroh::{
    Endpoint as IrohEndpoint, EndpointAddr, EndpointId, RelayConfig, RelayMode, RelayUrl,
    SecretKey, TransportAddr, Watcher,
};
use mygo::*;
use noq_proto::congestion::Bbr3Config;
use noq_proto::MtuDiscoveryConfig;
use iroh::endpoint::transports::FourTuple;
use filler::Filler;
use large_data::{LargeStreams, Outgoing};
use path_select::KongPathSelector;
use std::collections::HashMap;
use std::net::{IpAddr, Ipv4Addr, SocketAddr};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex, OnceLock};
use std::time::Duration;
use tokio::runtime::{Builder as RuntimeBuilder, Runtime};
use tokio::sync::{mpsc, watch, Mutex as AsyncMutex, Notify, Semaphore};

const MAX_CONCURRENT_HANDSHAKES: usize = 64;
/// How many streams the other device may have open on one connection.
const MAX_LINK_STREAMS: u32 = 4096;
const ACCEPT_QUEUE_CAPACITY: usize = 32;
/// Bytes a road gets at once before anything is known of it. The usual ten
/// packets make the first page of a chat, or the first picture of a screen, wait
/// two more round trips. 32 packets take a fifth of a second at 1.5 Mbit/s.
const FIRST_WINDOW: u64 = 32 * 1200;
/// Bytes of datagrams the link holds, each way.
const DATAGRAM_BUFFER: usize = 4 * 1024 * 1024;
const INCOMING_HANDSHAKE_TIMEOUT: Duration = Duration::from_secs(15);
const ACCEPT_ENQUEUE_TIMEOUT: Duration = Duration::from_secs(5);

/// Every path is probed this often when idle, so loss and death are measured.
const PATH_KEEPALIVE: Duration = Duration::from_secs(1);
/// A path with no traffic for this long is abandoned.
const PATH_IDLE_TIMEOUT: Duration = Duration::from_secs(6);
/// A link that hears nothing for 10 s is down. QUIC restarts this timer with
/// the first keepalive sent after the last packet heard, up to one
/// `PATH_KEEPALIVE` later, so it is set that much shorter.
const LINK_IDLE_TIMEOUT: Duration = Duration::from_secs(9);
/// The close code that says another connection between the same two devices
/// takes this one's place.
const CLOSE_REPLACED: u32 = 1;

/// How often the side that accepted a link knocks on the dialer's tailnet
/// addresses while the link has no tailnet path (see `tailnet`). The dialer
/// tries a road with no path again about as often (iroh patch 4).
const TAILNET_KNOCK_INTERVAL: Duration = Duration::from_secs(5);

static TOKIO_RT: OnceLock<Result<Runtime, String>> = OnceLock::new();

fn tokio_rt() -> Result<&'static Runtime, Error> {
    let res = TOKIO_RT.get_or_init(|| {
        RuntimeBuilder::new_multi_thread()
            .worker_threads(2)
            .thread_name("kong-iroh")
            .enable_all()
            .build()
            .map_err(|e| format!("create tokio runtime: {e}"))
    });
    match res {
        Ok(rt) => Ok(rt),
        Err(msg) => Err(Error::other(msg)),
    }
}

fn speed_control() -> Bbr3Config {
    let mut config = Bbr3Config::default();
    config.initial_window(FIRST_WINDOW);
    config
}

/// Runs an async future on the shared Tokio runtime, returning immediately when
/// the future is already ready (zero timer allocation on queued QUIC datagrams)
/// and falling back to exponential-backoff cancellation polling when pending.
fn block_with_cancel<T: Send>(
    is_canceled: impl Fn() -> bool + Sync,
    fut: impl std::future::Future<Output = Result<T, Error>> + Send,
) -> Result<T, Error> {
    if is_canceled() {
        return Err(Error::Canceled);
    }
    let rt = tokio_rt()?;
    rt.block_on(async move {
        tokio::pin!(fut);
        // Fast-path ready futures (e.g. already-queued QUIC datagrams) before
        // allocating and registering a Tokio sleep timer on every packet.
        let mut immediate = None;
        std::future::poll_fn(|cx| {
            if let std::task::Poll::Ready(res) = fut.as_mut().poll(cx) {
                immediate = Some(res);
            }
            std::task::Poll::Ready(())
        })
        .await;
        if let Some(res) = immediate {
            return res;
        }
        let mut poll_ms: u64 = 50;
        loop {
            tokio::select! {
                biased;
                res = &mut fut => return res,
                _ = tokio::time::sleep(Duration::from_millis(poll_ms)) => {
                    if is_canceled() {
                        return Err(Error::Canceled);
                    }
                    poll_ms = (poll_ms * 2).min(500);
                }
            }
        }
    })
}

fn block_with_ctx<T: Send>(
    ctx: &Context,
    fut: impl std::future::Future<Output = Result<T, Error>> + Send,
) -> Result<T, Error> {
    block_with_cancel(|| ctx.is_canceled(), fut)
}

fn parse_custom_relay_entry(raw: &str) -> Result<(RelayUrl, Option<String>), Error> {
    let mut parsed = url::Url::parse(raw)
        .map_err(|e| Error::other(format!("invalid iroh relay URL {raw:?}: {e}")))?;
    let mut auth_token: Option<String> = None;
    let mut kept_pairs: Vec<(String, String)> = Vec::new();
    for (k, v) in parsed.query_pairs() {
        if k == "token" && !v.trim().is_empty() && auth_token.is_none() {
            auth_token = Some(v.into_owned());
        } else {
            kept_pairs.push((k.into_owned(), v.into_owned()));
        }
    }
    if auth_token.is_some() {
        if kept_pairs.is_empty() {
            parsed.set_query(None);
        } else {
            let mut serializer = url::form_urlencoded::Serializer::new(String::new());
            for (k, v) in kept_pairs {
                serializer.append_pair(&k, &v);
            }
            parsed.set_query(Some(&serializer.finish()));
        }
    }
    let relay_url = parsed
        .as_str()
        .parse::<RelayUrl>()
        .map_err(|e| Error::other(format!("invalid iroh relay URL {raw:?}: {e}")))?;
    Ok((relay_url, auth_token))
}

fn build_adaptive_mtu_discovery_config(local_iface_mtu: Option<u16>) -> MtuDiscoveryConfig {
    let upper = tun_bypass::adaptive_quic_mtu_upper_bound(local_iface_mtu);
    let mut cfg = MtuDiscoveryConfig::default();
    cfg.upper_bound(upper)
        .minimum_change(16)
        .black_hole_cooldown(Duration::from_secs(20))
        .interval(Duration::from_secs(300));
    cfg
}

fn build_relay_mode(
    custom_relays: &[(RelayUrl, Option<String>)],
    disable_default_relays: bool,
) -> RelayMode {
    if custom_relays.is_empty() {
        return if disable_default_relays {
            RelayMode::Disabled
        } else {
            RelayMode::Default
        };
    }
    let map = if disable_default_relays {
        iroh::RelayMap::empty()
    } else {
        // Merge custom relays with n0 default global relays so endpoints benchmark
        // all relays concurrently and automatically select the lowest-RTT home relay
        // (e.g. domestic relay in CN, global relays overseas).
        iroh::defaults::prod::default_relay_map()
    };
    for (url, token) in custom_relays {
        let mut cfg = RelayConfig::from(url.clone());
        if let Some(tok) = token {
            cfg = cfg.with_auth_token(tok.clone());
        }
        map.insert(url.clone(), Arc::new(cfg));
    }
    RelayMode::Custom(map)
}

fn build_bypass_fake_ip_dns_resolver() -> DnsResolver {
    // When a local Fake-IP TUN (198.18.0.0/15, e.g. Clash/Mihomo/Stash/Surge)
    // hijacks port-53 DNS, resolve relay hostnames over DoH (TLS 443) so relays
    // resolve to real public IPs instead of 198.18.x.x Fake-IPs.
    DnsResolver::builder()
        .add_nameserver_config(
            NameserverConfig::https(IpAddr::V4(Ipv4Addr::new(223, 5, 5, 5)))
                .with_tls_server_name("dns.alidns.com"),
        )
        .add_nameserver_config(
            NameserverConfig::https(IpAddr::V4(Ipv4Addr::new(1, 1, 1, 1)))
                .with_tls_server_name("cloudflare-dns.com"),
        )
        .add_nameserver_config(
            NameserverConfig::https(IpAddr::V4(Ipv4Addr::new(8, 8, 8, 8)))
                .with_tls_server_name("dns.google"),
        )
        .fallback_nameserver_configs([
            NameserverConfig::https(IpAddr::V4(Ipv4Addr::new(223, 6, 6, 6)))
                .with_tls_server_name("dns.alidns.com"),
            NameserverConfig::https(IpAddr::V4(Ipv4Addr::new(9, 9, 9, 9)))
                .with_tls_server_name("dns.quad9.net"),
        ])
        .build()
}

/// Builds the address of a peer from its roads. Tailnet and proxy addresses
/// are never direct roads; the tailnet is reached by its own path.
fn peer_endpoint_addr(peer: &PeerAddr) -> Result<EndpointAddr, Error> {
    let id_str = peer.endpoint_id.trim();
    let peer_id: EndpointId = id_str
        .parse()
        .map_err(|e| Error::other(format!("invalid iroh endpoint id {id_str:?}: {e}")))?;
    let mut addr = EndpointAddr::new(peer_id);
    // Every relay the device holds: the link opens a path through each.
    for raw in &peer.relays {
        let raw = raw.trim();
        if raw.is_empty() {
            continue;
        }
        let rurl: RelayUrl = raw
            .parse()
            .map_err(|e| Error::other(format!("invalid peer relay URL {raw:?}: {e}")))?;
        addr = addr.with_relay_url(rurl);
    }
    for raw in &peer.direct_addrs {
        if let Ok(sa) = raw.trim().parse::<SocketAddr>() {
            if !iroh::endpoint::is_excluded_direct_ip(sa.ip()) {
                addr = addr.with_ip_addr(sa);
            }
        }
    }
    for sa in peer_tailnet_addrs(peer) {
        addr = addr.with_addrs([TransportAddr::Custom(tailnet::encode_addr(sa))]);
    }
    Ok(addr)
}

fn peer_tailnet_addrs(peer: &PeerAddr) -> Vec<SocketAddr> {
    peer.tailnet_addrs
        .iter()
        .filter_map(|raw| raw.trim().parse::<SocketAddr>().ok())
        .collect()
}

/// Knocks on the dialer's tailnet addresses while an accepted link has no
/// tailnet path, so a Tailscale ACL that refuses the dialer still lets its
/// path in as replies. Ends with the connection.
fn spawn_tailnet_knocker(rt: &Runtime, tailnet: tailnet::Tailnet, conn: &Connection) {
    let peer = conn.remote_id();
    let weak = conn.weak_handle();
    rt.spawn(async move {
        loop {
            let Some(conn) = weak.upgrade() else { return };
            if conn.close_reason().is_some() {
                return;
            }
            let has_tailnet_path = conn.paths().iter().any(|p| {
                matches!(p.remote_addr(), TransportAddr::Custom(c) if tailnet::decode_addr(c).is_some())
            });
            drop(conn);
            if !has_tailnet_path {
                for dst in tailnet.peer_addrs(&peer) {
                    tailnet.knock(dst);
                }
            }
            tokio::time::sleep(TAILNET_KNOCK_INTERVAL).await;
        }
    });
}

/// The relays an endpoint holds: the home relay, the nearest overall, first,
/// then each of the owner's relays. The order stays put while latencies move
/// (iroh changes its home relay only when another is clearly nearer), so a
/// device's card does not change with every network check.
fn held_relays(ep: &IrohEndpoint) -> Vec<RelayInfo> {
    let mut latency: HashMap<RelayUrl, Duration> = HashMap::new();
    if let Some(report) = ep.net_report().get() {
        for (_, url, d) in report.relay_latency.iter() {
            latency
                .entry(url.clone())
                .and_modify(|best| *best = (*best).min(d))
                .or_insert(d);
        }
    }
    let mut relays: Vec<RelayInfo> = Vec::new();
    for st in ep.home_relay_status().get().into_iter().chain(ep.held_relay_status()) {
        let url = st.url().to_string();
        if relays.iter().any(|r| r.url == url) {
            continue;
        }
        relays.push(RelayInfo {
            latency_ms: latency.get(st.url()).map(|d| d.as_millis().max(1) as i64).unwrap_or(0),
            connected: st.is_connected(),
            error: if st.is_connected() {
                String::new()
            } else {
                st.last_error().map(|e| e.to_string()).unwrap_or_default()
            },
            url,
        });
    }
    relays
}

fn endpoint_info(ep: &IrohEndpoint) -> EndpointInfo {
    let addr = ep.addr();
    let raw_addrs: Vec<SocketAddr> = addr.ip_addrs().copied().collect();
    let direct_addrs = tun_bypass::filter_direct_addrs(&raw_addrs)
        .into_iter()
        .map(|a| a.to_string())
        .collect();
    EndpointInfo {
        endpoint_id: ep.id().to_string(),
        relays: held_relays(ep),
        direct_addrs,
    }
}

pub fn make_faults() -> Result<Arc<dyn Faults>, Error> {
    Ok(Arc::new(NativeFaults))
}

struct NativeFaults;

impl Faults for NativeFaults {
    fn set(&self, rules: Vec<FaultRule>) -> Result<(), Error> {
        let mut out = Vec::with_capacity(rules.len());
        for r in rules {
            let road = match r.road.as_str() {
                "direct" => faults::Road::Direct,
                "tailnet" => faults::Road::Tailnet,
                other => return Err(Error::other(format!("unknown road {other:?}"))),
            };
            let ip = match r.ip.as_str() {
                "" => None,
                ip => Some(ip.parse().map_err(|_| Error::other(format!("bad IP {ip:?}")))?),
            };
            out.push(faults::Rule {
                road,
                ip,
                port: u16::try_from(r.port).map_err(|_| Error::other("port out of range"))?,
                loss_permille: r.loss_permille.clamp(0, 1000) as u32,
                loss_burst: r.loss_burst.clamp(0, 1000) as u32,
                blocked: r.blocked,
                delay: Duration::from_millis(r.delay_ms.max(0) as u64),
                jitter: Duration::from_millis(r.jitter_ms.max(0) as u64),
                rate_kbps: u32::try_from(r.rate_kbps.max(0)).unwrap_or(u32::MAX),
                queue: Duration::from_millis(r.queue_ms.max(0) as u64),
                replies_only: r.replies_only,
            });
        }
        faults::set(out);
        Ok(())
    }
}

pub fn make_endpoint() -> Result<Arc<dyn Endpoint>, Error> {
    Ok(Arc::new(NativeEndpoint {
        inner: Mutex::new(None),
    }))
}

struct AcceptQueue {
    rx: Arc<AsyncMutex<mpsc::Receiver<Connection>>>,
    shutdown_rx: watch::Receiver<bool>,
}

struct EndpointSlot {
    ep: IrohEndpoint,
    memory_lookup: MemoryLookup,
    tailnet: tailnet::Tailnet,
    selector: Arc<KongPathSelector>,
    shutdown_tx: watch::Sender<bool>,
    shutdown_rx: watch::Receiver<bool>,
    accept_queue: Option<AcceptQueue>,
}

fn spawn_accept_pump(
    rt: &Runtime,
    ep: IrohEndpoint,
    shutdown_rx: watch::Receiver<bool>,
) -> AcceptQueue {
    let (tx, rx) = mpsc::channel::<Connection>(ACCEPT_QUEUE_CAPACITY);
    let mut pump_shutdown = shutdown_rx.clone();
    let handshake_sem = Arc::new(Semaphore::new(MAX_CONCURRENT_HANDSHAKES));
    rt.spawn(async move {
        loop {
            if *pump_shutdown.borrow() {
                break;
            }
            let incoming = tokio::select! {
                biased;
                _ = pump_shutdown.changed() => break,
                res = ep.accept() => match res {
                    Some(inc) => inc,
                    None => break,
                }
            };

            let Ok(permit) = handshake_sem.clone().try_acquire_owned() else {
                // Shed excess concurrent half-open handshakes instead of blocking the pump.
                drop(incoming);
                continue;
            };

            let tx_clone = tx.clone();
            let mut hs_shutdown = pump_shutdown.clone();
            tokio::spawn(async move {
                let _permit = permit;
                if *hs_shutdown.borrow() {
                    return;
                }
                let conn_opt = tokio::select! {
                    biased;
                    _ = hs_shutdown.changed() => None,
                    res = tokio::time::timeout(INCOMING_HANDSHAKE_TIMEOUT, incoming) => {
                        match res {
                            Ok(Ok(conn)) => Some(conn),
                            Ok(Err(_)) | Err(_) => None,
                        }
                    }
                };
                let Some(conn) = conn_opt else {
                    return;
                };
                if *hs_shutdown.borrow() {
                    conn.close(0u32.into(), b"closed");
                    return;
                }
                let sent = tokio::select! {
                    biased;
                    _ = hs_shutdown.changed() => false,
                    res = tokio::time::timeout(ACCEPT_ENQUEUE_TIMEOUT, tx_clone.send(conn.clone())) => {
                        res.is_ok_and(|r| r.is_ok())
                    }
                };
                if !sent {
                    conn.close(0u32.into(), b"closed");
                }
            });
        }
    });
    AcceptQueue {
        rx: Arc::new(AsyncMutex::new(rx)),
        shutdown_rx,
    }
}

struct NativeEndpoint {
    inner: Mutex<Option<EndpointSlot>>,
}

impl NativeEndpoint {
    fn get(&self) -> Result<IrohEndpoint, Error> {
        self.inner
            .lock()
            .unwrap()
            .as_ref()
            .map(|slot| slot.ep.clone())
            .ok_or(Error::Closed)
    }

    fn tailnet(&self) -> Result<tailnet::Tailnet, Error> {
        let guard = self.inner.lock().unwrap();
        guard.as_ref().map(|slot| slot.tailnet.clone()).ok_or(Error::Closed)
    }

    fn selector(&self) -> Result<Arc<KongPathSelector>, Error> {
        self.inner
            .lock()
            .unwrap()
            .as_ref()
            .map(|slot| Arc::clone(&slot.selector))
            .ok_or(Error::Closed)
    }

    fn get_accept_queue(&self) -> Result<(Arc<AsyncMutex<mpsc::Receiver<Connection>>>, watch::Receiver<bool>), Error> {
        let mut guard = self.inner.lock().unwrap();
        let slot = guard.as_mut().ok_or(Error::Closed)?;
        if *slot.shutdown_rx.borrow() {
            return Err(Error::Closed);
        }
        if slot.accept_queue.is_none() {
            let rt = tokio_rt()?;
            slot.accept_queue = Some(spawn_accept_pump(
                rt,
                slot.ep.clone(),
                slot.shutdown_rx.clone(),
            ));
        }
        let q = slot.accept_queue.as_ref().unwrap();
        Ok((Arc::clone(&q.rx), q.shutdown_rx.clone()))
    }
}

impl Endpoint for NativeEndpoint {
    fn start(&self, ctx: &Context, cfg: EndpointConfig) -> Result<EndpointInfo, Error> {
        // Close any previously running endpoint first.
        let prev = self.inner.lock().unwrap().take();
        if let Some(old) = prev {
            let _ = old.shutdown_tx.send(true);
            if let Ok(rt) = tokio_rt() {
                let _ = rt.block_on(async {
                    let _ = tokio::time::timeout(Duration::from_secs(2), old.ep.close()).await;
                });
            }
        }

        let has_alpn = !cfg.alpn.trim().is_empty();
        let memory_lookup = MemoryLookup::new();
        let ml_for_builder = memory_lookup.clone();
        let tailnet = tailnet::Tailnet::new();
        let selector = Arc::new(KongPathSelector::default());
        let tailnet_for_builder = tailnet.clone();
        let selector_for_builder = Arc::clone(&selector);
        let ep = block_with_ctx(ctx, async move {
            let custom_relays: Vec<(RelayUrl, Option<String>)> = cfg
                .relay_url
                .split(|c: char| c == ',' || c == ';' || c.is_whitespace())
                .map(str::trim)
                .filter(|s| !s.is_empty())
                .map(parse_custom_relay_entry)
                .collect::<Result<Vec<_>, _>>()?;

            let mut builder = if cfg.disable_default_relays
                && cfg.disable_discovery
                && custom_relays.is_empty()
            {
                IrohEndpoint::builder(presets::Minimal)
            } else {
                IrohEndpoint::builder(presets::N0)
            };

            if cfg.disable_discovery {
                builder = builder.clear_address_lookup();
            }
            // Always attach in-memory lookup so the registry, LAN discovery and
            // tailnet membership can inject each device's roads.
            builder = builder.address_lookup(ml_for_builder);
            builder = builder
                .add_custom_transport(Arc::new(tailnet_for_builder))
                .path_selector(selector_for_builder);
            // One direct socket on each physical interface, each pinned to
            // it, so devices on every network this computer is on are
            // reached directly and nothing enters a VPN or proxy TUN.
            if cfg.pin_physical {
                builder = builder.direct_interfaces(Arc::new(ifaces::PhysicalInterfaces));
            }

            builder = builder
                .relay_mode(build_relay_mode(&custom_relays, cfg.disable_default_relays))
                .hold_relays(custom_relays.iter().map(|(url, _)| url.clone()));

            let proxy_raw = cfg.proxy_url.trim();
            if !proxy_raw.is_empty() {
                let purl: url::Url = proxy_raw
                    .parse()
                    .map_err(|e| Error::other(format!("invalid proxy URL {proxy_raw:?}: {e}")))?;
                builder = builder.proxy_url(purl);
            }
            // Do not auto-inherit HTTP_PROXY/ALL_PROXY into Iroh relays: local proxy
            // exits skew QAD/STUN external address detection and break direct UDP hole punching.

            // With a proxy's Fake-IP TUN active (198.18.0.0/15), port-53 DNS answers
            // with fake addresses, so relay names are resolved over DoH. Direct sockets
            // are pinned to the physical interfaces either way.
            let relays_enabled = !cfg.disable_default_relays || !custom_relays.is_empty();
            if relays_enabled && tun_bypass::fake_ip_tun_active() {
                builder = builder.dns_resolver(build_bypass_fake_ip_dns_resolver());
            }

            let key_hex = cfg.secret_key_hex.trim();
            if !key_hex.is_empty() {
                let raw = hex::decode(key_hex)
                    .map_err(|e| Error::other(format!("invalid iroh secret key hex: {e}")))?;
                let bytes: [u8; 32] = raw
                    .try_into()
                    .map_err(|_| Error::other("iroh secret key must be exactly 32 bytes"))?;
                builder = builder.secret_key(SecretKey::from_bytes(&bytes));
            }

            let alpn = cfg.alpn.trim();
            if !alpn.is_empty() {
                builder = builder.alpns(vec![alpn.as_bytes().to_vec()]);
            }

            // Tune QUIC for real-time desktop media + high-BDP mesh transfers + mobile/CN NATs:
            // - BBRv3 congestion control, with Kong's fix to noq (patch 3). It
            //   sends at the rate the path carries instead of filling the queue
            //   in front of it, so screen frames and small requests keep their
            //   delay during a transfer. Through a 4 Mbit/s relay with a deep
            //   queue, a transfer made them wait about 0.9 s under Cubic and
            //   0.05 to 0.1 s under BBRv3. On a line losing 1 to 3% of its
            //   packets Cubic carried under 1 Mbit/s and BBRv3 10 to 14, and
            //   frames kept a 23 ms delay under BBRv3 where Cubic's reached
            //   seconds.
            // - Adaptive RFC 8899 DPLPMTUD starts safely at 1200B and binary-searches
            //   up to the local NIC ceiling (<=1452B) with 16B precision and 20s black-hole
            //   recovery so LAN 1500B, IPoE 1454B, PPPoE 1492B, and VPN/cellular 1280B
            //   each converge automatically without hardcoding a single MTU.
            // - Liveness belongs to the link: every path is probed each second, a
            //   silent path is abandoned after 6 s, and the link is down after 10 s
            //   without a live path. Nothing above the link keeps a heartbeat.
            // - Up to 16 paths per connection: every relay, the tailnet and every
            //   working direct address stay open and measured (iroh's default of 8
            //   assumed all but one direct path were closed).
            // - 4 MiB datagram send/recv buffers prevent 150 KB+ HEVC / 4:4:4 IDR
            //   keyframes from overflowing and dropping packets inside QUIC.
            // - 8 MiB stream_receive_window / 32 MiB send_window sustain full wire
            //   speed even across 300-400ms relays.
            // - The lanes limit how many requests a link carries, so the stream
            //   limit only has to be out of their way: noq's default of 100 is
            //   below the lanes' sum. It is a counter and reserves no memory.
            let local_mtu = tun_bypass::detect_local_ipv4_mtu();
            let mtu_discovery = build_adaptive_mtu_discovery_config(local_mtu);
            let transport_cfg = QuicTransportConfig::builder()
                .congestion_controller_factory(Arc::new(speed_control()))
                .max_concurrent_multipath_paths(16)
                .max_concurrent_bidi_streams(VarInt::from_u32(MAX_LINK_STREAMS))
                .initial_mtu(tun_bypass::QUIC_MIN_MTU)
                .min_mtu(tun_bypass::QUIC_MIN_MTU)
                .mtu_discovery_config(Some(mtu_discovery))
                .keep_alive_interval(PATH_KEEPALIVE)
                .default_path_keep_alive_interval(PATH_KEEPALIVE)
                .default_path_max_idle_timeout(PATH_IDLE_TIMEOUT)
                .max_idle_timeout(Some(
                    LINK_IDLE_TIMEOUT
                        .try_into()
                        .expect("valid idle timeout"),
                ))
                .datagram_receive_buffer_size(Some(DATAGRAM_BUFFER))
                .datagram_send_buffer_size(DATAGRAM_BUFFER)
                .stream_receive_window(VarInt::from_u32(8 * 1024 * 1024))
                .send_window(32 * 1024 * 1024)
                .build();
            builder = builder.transport_config(transport_cfg);

            builder
                .bind()
                .await
                .map_err(|e| Error::other(format!("bind iroh endpoint: {e}")))
        })?;

        let info = endpoint_info(&ep);
        let (shutdown_tx, shutdown_rx) = watch::channel(false);
        let accept_queue = if has_alpn {
            let rt = tokio_rt()?;
            Some(spawn_accept_pump(rt, ep.clone(), shutdown_rx.clone()))
        } else {
            None
        };
        *self.inner.lock().unwrap() = Some(EndpointSlot {
            ep,
            memory_lookup,
            tailnet,
            selector,
            shutdown_tx,
            shutdown_rx,
            accept_queue,
        });
        Ok(info)
    }

    fn info(&self) -> Result<EndpointInfo, Error> {
        let ep = self.get()?;
        Ok(endpoint_info(&ep))
    }

    fn wait_online(&self, ctx: &Context) -> Result<EndpointInfo, Error> {
        let ep = self.get()?;
        block_with_ctx(ctx, async move {
            ep.online().await;
            Ok(endpoint_info(&ep))
        })
    }

    fn accept(&self, ctx: &Context) -> Result<Arc<dyn Conn>, Error> {
        let (rx, mut shutdown_rx) = self.get_accept_queue()?;
        let conn = block_with_ctx(ctx, async move {
            if *shutdown_rx.borrow() {
                return Err(Error::Closed);
            }
            let mut rx_guard = tokio::select! {
                biased;
                _ = shutdown_rx.changed() => return Err(Error::Closed),
                g = rx.lock() => g,
            };
            if *shutdown_rx.borrow() {
                return Err(Error::Closed);
            }
            tokio::select! {
                biased;
                _ = shutdown_rx.changed() => Err(Error::Closed),
                res = rx_guard.recv() => res.ok_or(Error::Closed),
            }
        })?;
        spawn_tailnet_knocker(tokio_rt()?, self.tailnet()?, &conn);
        Ok(Arc::new(NativeConn::new(conn, self.selector()?)))
    }

    fn connect(&self, ctx: &Context, peer: PeerAddr, alpn: String) -> Result<Arc<dyn Conn>, Error> {
        let ep = self.get()?;
        let selector = self.selector()?;
        let addr = peer_endpoint_addr(&peer)?;
        self.tailnet()?.set_peer(addr.id, peer_tailnet_addrs(&peer));
        let alpn_bytes = alpn.trim().as_bytes().to_vec();
        let conn = block_with_ctx(ctx, async move {
            ep.connect(addr, &alpn_bytes)
                .await
                .map_err(|e| Error::other(format!("iroh connect: {e}")))
        })?;
        Ok(Arc::new(NativeConn::new(conn, selector)))
    }

    fn add_peer_addr(&self, peer: PeerAddr) -> Result<(), Error> {
        let lookup = {
            let guard = self.inner.lock().unwrap();
            guard
                .as_ref()
                .map(|slot| slot.memory_lookup.clone())
                .ok_or(Error::Closed)?
        };
        let addr = peer_endpoint_addr(&peer)?;
        self.tailnet()?.set_peer(addr.id, peer_tailnet_addrs(&peer));
        lookup.add_endpoint_info(addr);
        Ok(())
    }

    fn set_tailnet(&self, _ctx: &Context, cfg: TailnetConfig) -> Result<TailnetInfo, Error> {
        let tn = self.tailnet()?;
        let mode = tailnet::Mode::parse(&cfg.bind, &cfg.gateway, &cfg.addr).map_err(Error::other)?;
        let (addr, local) = tn
            .configure(tokio_rt()?, mode)
            .map_err(|e| Error::other(format!("tailnet path: {e}")))?;
        Ok(TailnetInfo {
            addr: addr.map(|a| a.to_string()).unwrap_or_default(),
            local_socket: local.map(|a| a.to_string()).unwrap_or_default(),
        })
    }

    fn network_changed(&self) -> Result<(), Error> {
        let ep = self.get()?;
        let rt = tokio_rt()?;
        // iroh rebinds its sockets on a major change, listing the physical
        // interfaces again: a socket opens on each new one and closes on
        // each one gone.
        rt.spawn(async move {
            ep.network_change().await;
        });
        Ok(())
    }

    fn close(&self) -> Result<(), Error> {
        let prev = self.inner.lock().unwrap().take();
        if let Some(slot) = prev {
            let _ = slot.shutdown_tx.send(true);
            if let Ok(rt) = tokio_rt() {
                rt.block_on(async {
                    let _ = tokio::time::timeout(Duration::from_secs(2), slot.ep.close()).await;
                });
            }
        }
        Ok(())
    }
}

struct NativeConn {
    conn: Connection,
    selector: Arc<KongPathSelector>,
    large: Arc<LargeStreams>,
    filler: Arc<Filler>,
}

impl NativeConn {
    fn new(conn: Connection, selector: Arc<KongPathSelector>) -> Self {
        let large = LargeStreams::new(conn.clone(), selector.clone());
        let filler = Filler::new(conn.clone(), large.clone(), DATAGRAM_BUFFER);
        Self { conn, selector, large, filler }
    }
}

/// Kind and printable address of a path's remote end, or None for a path
/// that may never carry the link.
fn describe_remote(addr: &TransportAddr) -> Option<(path_select::PathKind, String)> {
    match addr {
        TransportAddr::Ip(sock) if !iroh::endpoint::is_excluded_direct_ip(sock.ip()) => {
            Some((path_select::PathKind::Direct, sock.to_string()))
        }
        TransportAddr::Relay(url) => Some((path_select::PathKind::Relay, url.to_string())),
        TransportAddr::Custom(c) => {
            tailnet::decode_addr(c).map(|sa| (path_select::PathKind::Tailnet, sa.to_string()))
        }
        _ => None,
    }
}

/// Kind, address, RTT and loss of one end of a move, for the journal.
fn move_end(path: &FourTuple, m: &path_select::Measured) -> (String, String, i64, i64) {
    let addr = describe_remote(&TransportAddr::from(path.remote())).map(|(_, a)| a).unwrap_or_default();
    (
        m.kind.as_str().to_string(),
        addr,
        m.rtt.as_millis() as i64,
        (m.loss * 1000.0).round() as i64,
    )
}

impl Conn for NativeConn {
    fn info(&self) -> Result<ConnInfo, Error> {
        let mut out = ConnInfo {
            remote_id: self.conn.remote_id().to_string(),
            ..Default::default()
        };
        for p in self.conn.paths().iter() {
            let Some((kind, addr)) = describe_remote(p.remote_addr()) else {
                continue;
            };
            let measured = self.selector.measured_remote(p.remote_addr());
            let info = PathInfo {
                kind: kind.as_str().to_string(),
                addr: addr.clone(),
                rtt_ms: p.rtt().as_millis() as i64,
                loss_permille: measured.as_ref().map(|m| (m.loss * 1000.0).round() as i64).unwrap_or(0),
                selected: p.is_selected(),
                alive: measured.as_ref().is_none_or(|m| m.alive),
            };
            if info.selected {
                out.path_kind = info.kind.clone();
                out.rtt_ms = info.rtt_ms;
                out.selected_addr = addr;
            }
            out.paths.push(info);
        }
        if let Some(m) = self.selector.last_move(&self.conn.remote_id()) {
            out.move_reason = m.reason.as_str().to_string();
            out.move_ago_ms = m.at.elapsed().as_millis() as i64;
            out.move_hold_ms = m.hold.as_millis() as i64;
            if let Some((path, measured)) = &m.left {
                (out.move_from_kind, out.move_from_addr, out.move_from_rtt_ms, out.move_from_loss_permille) =
                    move_end(path, measured);
            }
            (out.move_to_kind, out.move_to_addr, out.move_to_rtt_ms, out.move_to_loss_permille) =
                move_end(&m.taken.0, &m.taken.1);
        }
        Ok(out)
    }

    fn stats(&self) -> Result<ConnStats, Error> {
        let info = self.info()?;
        let cs = self.conn.stats();
        let mut current_mtu: i64 = 0;
        let mut black_holes: u64 = 0;
        let (mut bandwidth_bps, mut window_bytes, mut rtt_sample_us) = (0, 0, 0);
        if let Some(sel) = self.conn.paths().iter().find(|p| p.is_selected()) {
            let ps = sel.stats();
            current_mtu = ps.current_mtu as i64;
            black_holes = ps.black_holes_detected;
            bandwidth_bps = ps.bandwidth_estimate.unwrap_or(0);
            window_bytes = ps.cwnd;
            rtt_sample_us = ps.rtt_sample.as_micros() as i64;
        }
        Ok(ConnStats {
            path_kind: info.path_kind,
            rtt_ms: info.rtt_ms,
            selected_addr: info.selected_addr,
            sent_packets: cs.sent_packets,
            lost_packets: cs.lost_packets,
            sent_bytes: cs.sent_bytes,
            lost_bytes: cs.lost_bytes,
            udp_bytes_tx: cs.udp_tx.bytes,
            udp_bytes_rx: cs.udp_rx.bytes,
            current_mtu,
            black_holes_detected: black_holes,
            bandwidth_bps,
            window_bytes,
            rtt_sample_us,
            datagram_backlog_bytes: self.filler.others_wait() as i64,
        })
    }

    fn open_stream(&self, ctx: &Context) -> Result<Arc<dyn BiStream>, Error> {
        let conn = self.conn.clone();
        let (send, recv) = block_with_ctx(ctx, async move {
            conn.open_bi().await.map_err(|e| conn_error("open_bi", e))
        })?;
        Ok(Arc::new(NativeStream::new(send, recv, self.large.clone())))
    }

    fn accept_stream(&self, ctx: &Context) -> Result<Arc<dyn BiStream>, Error> {
        let conn = self.conn.clone();
        let (send, recv) = block_with_ctx(ctx, async move {
            conn.accept_bi().await.map_err(|e| conn_error("accept_bi", e))
        })?;
        Ok(Arc::new(NativeStream::new(send, recv, self.large.clone())))
    }

    fn send_datagram(&self, data: Vec<u8>) -> Result<(), Error> {
        self.large.others(data.len() as i64);
        self.conn
            .send_datagram(bytes::Bytes::from(data))
            .map_err(|e| Error::other(format!("iroh send_datagram: {e}")))
    }

    fn read_datagram(&self, ctx: &Context) -> Result<Vec<u8>, Error> {
        let conn = self.conn.clone();
        block_with_ctx(ctx, async move {
            loop {
                match conn.read_datagram().await {
                    Ok(datagram) if filler::is_nothing(&datagram) => continue,
                    Ok(datagram) => return Ok(datagram.to_vec()),
                    Err(e) => return Err(Error::other(format!("iroh read_datagram: {e}"))),
                }
            }
        })
    }

    fn max_datagram_size(&self) -> Result<i64, Error> {
        Ok(self.conn.max_datagram_size().map(|n| n as i64).unwrap_or(0))
    }

    fn fill_road(&self, ms: i64, bps: i64) -> Result<(), Error> {
        self.filler.fill(Duration::from_millis(ms.max(0) as u64), bps as f64 / 8.0);
        Ok(())
    }

    fn carry_screen(&self, bps: i64, carries: i64) -> Result<(), Error> {
        self.large.carry_screen(bps as f64 / 8.0, (carries > 0).then_some(carries as f64 / 8.0));
        Ok(())
    }

    fn close_replaced(&self) -> Result<(), Error> {
        self.conn.close(CLOSE_REPLACED.into(), b"replaced");
        Ok(())
    }

    fn close(&self) -> Result<(), Error> {
        self.conn.close(0u32.into(), b"closed");
        Ok(())
    }
}

/// A connection's end as Go sees it: the other device's replaced close is
/// ErrReplaced, anything else says what happened.
fn conn_error(op: &str, e: ConnectionError) -> Error {
    match &e {
        ConnectionError::ApplicationClosed(close)
            if close.error_code == VarInt::from_u32(CLOSE_REPLACED) =>
        {
            Irohp2pError::Replaced.into()
        }
        _ => Error::other(format!("iroh {op}: {e}")),
    }
}

/// The halves are empty once the stream is closed. Go releases this object when
/// its garbage collector runs, which an idle process does minutes later, and
/// until then a half would hold one of its stream slots.
struct NativeStream {
    send: Arc<AsyncMutex<Option<SendStream>>>,
    recv: Arc<AsyncMutex<Option<RecvStream>>>,
    read_wake: Arc<Notify>,
    write_wake: Arc<Notify>,
    closed: Arc<AtomicBool>,
    out: Arc<Outgoing>,
}

impl NativeStream {
    fn new(send: SendStream, recv: RecvStream, link: Arc<LargeStreams>) -> Self {
        Self {
            out: Outgoing::new(link, send.clone()),
            send: Arc::new(AsyncMutex::new(Some(send))),
            recv: Arc::new(AsyncMutex::new(Some(recv))),
            read_wake: Arc::new(Notify::new()),
            write_wake: Arc::new(Notify::new()),
            closed: Arc::new(AtomicBool::new(false)),
        }
    }
}

/// Ends a half that is closed on this side, and stays with it until the other
/// device has all of it. What was written may still wait here for seconds, and
/// a device that no longer wants it can only say so: noq leaves the rest to
/// whoever holds the half. A picture somebody had left long ago was sent to its
/// end, and the next one waited behind it.
async fn deliver(mut send: SendStream) {
    let _ = send.finish();
    let delivered = send.stopped().await;
    if let Ok(Some(code)) = delivered {
        let _ = send.reset(code);
    }
}

impl BiStream for NativeStream {
    fn read(&self, max_bytes: i64, timeout_ms: i64) -> Result<Vec<u8>, Error> {
        if self.closed.load(Ordering::Acquire) {
            return Err(Error::Closed);
        }
        let cap = (max_bytes.clamp(1, 262_144)) as usize;
        let rt = tokio_rt()?;
        let recv_arc = self.recv.clone();
        let wake = self.read_wake.clone();
        let closed = self.closed.clone();

        rt.block_on(async move {
            let mut recv = recv_arc.lock().await;
            if closed.load(Ordering::Acquire) {
                return Err(Error::Closed);
            }
            let Some(recv) = recv.as_mut() else {
                return Err(Error::Closed);
            };
            let mut buf = vec![0u8; cap];
            if timeout_ms >= 0 {
                let dur = Duration::from_millis(timeout_ms as u64);
                tokio::select! {
                    biased;
                    _ = wake.notified() => {
                        if closed.load(Ordering::Acquire) {
                            Err(Error::Closed)
                        } else {
                            Err(Irohp2pError::Woken.into())
                        }
                    }
                    _ = tokio::time::sleep(dur) => Err(Irohp2pError::Timeout.into()),
                    res = recv.read(&mut buf) => match res {
                        Ok(Some(n)) => {
                            buf.truncate(n);
                            Ok(buf)
                        }
                        Ok(None) => Err(Irohp2pError::EOF.into()),
                        Err(e) => {
                            if closed.load(Ordering::Acquire) {
                                Err(Error::Closed)
                            } else {
                                Err(Error::other(format!("iroh stream read: {e}")))
                            }
                        }
                    }
                }
            } else {
                tokio::select! {
                    biased;
                    _ = wake.notified() => {
                        if closed.load(Ordering::Acquire) {
                            Err(Error::Closed)
                        } else {
                            Err(Irohp2pError::Woken.into())
                        }
                    }
                    res = recv.read(&mut buf) => match res {
                        Ok(Some(n)) => {
                            buf.truncate(n);
                            Ok(buf)
                        }
                        Ok(None) => Err(Irohp2pError::EOF.into()),
                        Err(e) => {
                            if closed.load(Ordering::Acquire) {
                                Err(Error::Closed)
                            } else {
                                Err(Error::other(format!("iroh stream read: {e}")))
                            }
                        }
                    }
                }
            }
        })
    }

    fn write(&self, data: Vec<u8>, timeout_ms: i64) -> Result<i64, Error> {
        if self.closed.load(Ordering::Acquire) {
            return Err(Error::Closed);
        }
        if data.is_empty() {
            return Ok(0);
        }
        let rt = tokio_rt()?;
        let send_arc = self.send.clone();
        let wake = self.write_wake.clone();
        let closed = self.closed.clone();

        // Counted before any of it can be sent. What the stream does not take
        // yet waits as well, in the caller.
        let bytes = data.len() as i64;
        self.out.count(bytes);
        let took = rt.block_on(async move {
            let mut send = send_arc.lock().await;
            if closed.load(Ordering::Acquire) {
                return Err(Error::Closed);
            }
            let Some(send) = send.as_mut() else {
                return Err(Error::Closed);
            };
            if timeout_ms >= 0 {
                let dur = Duration::from_millis(timeout_ms as u64);
                tokio::select! {
                    biased;
                    _ = wake.notified() => {
                        if closed.load(Ordering::Acquire) {
                            Err(Error::Closed)
                        } else {
                            Err(Irohp2pError::Woken.into())
                        }
                    }
                    _ = tokio::time::sleep(dur) => Err(Irohp2pError::Timeout.into()),
                    res = send.write(&data) => match res {
                        Ok(n) => Ok(n as i64),
                        Err(e) => {
                            if closed.load(Ordering::Acquire) {
                                Err(Error::Closed)
                            } else {
                                Err(Error::other(format!("iroh stream write: {e}")))
                            }
                        }
                    }
                }
            } else {
                tokio::select! {
                    biased;
                    _ = wake.notified() => {
                        if closed.load(Ordering::Acquire) {
                            Err(Error::Closed)
                        } else {
                            Err(Irohp2pError::Woken.into())
                        }
                    }
                    res = send.write(&data) => match res {
                        Ok(n) => Ok(n as i64),
                        Err(e) => {
                            if closed.load(Ordering::Acquire) {
                                Err(Error::Closed)
                            } else {
                                Err(Error::other(format!("iroh stream write: {e}")))
                            }
                        }
                    }
                }
            }
        });
        self.out.count(took.as_ref().map_or(0, |n| *n) - bytes);
        took
    }

    fn wake_read(&self) {
        self.read_wake.notify_one();
    }

    fn wake_write(&self) {
        self.write_wake.notify_one();
    }

    fn set_priority(&self, priority: i64) -> Result<(), Error> {
        if self.closed.load(Ordering::Acquire) {
            return Err(Error::Closed);
        }
        let rt = tokio_rt()?;
        let send_arc = self.send.clone();
        let prio = priority.clamp(i32::MIN as i64, i32::MAX as i64) as i32;
        rt.block_on(async move {
            let send = send_arc.lock().await;
            send.as_ref()
                .ok_or(Error::Closed)?
                .set_priority(prio)
                .map_err(|e| Error::other(format!("iroh set_priority: {e}")))
        })
    }

    fn reset(&self, code: u32) -> Result<(), Error> {
        let rt = tokio_rt()?;
        let send_arc = self.send.clone();
        let write_wake = self.write_wake.clone();
        let out = self.out.clone();
        write_wake.notify_waiters();
        rt.block_on(async move {
            // Nothing is left of the half, so there is nothing for `deliver` to wait for.
            let mut send = send_arc.lock().await.take().ok_or(Error::Closed)?;
            out.over(false);
            send.reset(VarInt::from_u32(code))
                .map_err(|e| Error::other(format!("iroh stream reset: {e}")))
        })
    }

    fn stop_sending(&self, code: u32) -> Result<(), Error> {
        let rt = tokio_rt()?;
        let recv_arc = self.recv.clone();
        let read_wake = self.read_wake.clone();
        read_wake.notify_waiters();
        rt.block_on(async move {
            let mut recv = recv_arc.lock().await;
            recv.as_mut()
                .ok_or(Error::Closed)?
                .stop(VarInt::from_u32(code))
                .map_err(|e| Error::other(format!("iroh stream stop: {e}")))
        })
    }

    fn close_write(&self) -> Result<(), Error> {
        let rt = tokio_rt()?;
        let send_arc = self.send.clone();
        let out = self.out.clone();
        rt.block_on(async move {
            if let Some(send) = send_arc.lock().await.as_mut() {
                let _ = send.finish();
                out.ends();
            }
        });
        Ok(())
    }

    fn close(&self) -> Result<(), Error> {
        self.closed.store(true, Ordering::Release);
        // A permit reaches a read or write that is about to wait as well as
        // one that waits already, so each gives its half back at once.
        self.read_wake.notify_one();
        self.write_wake.notify_one();
        if let Ok(rt) = tokio_rt() {
            let send_arc = self.send.clone();
            let recv_arc = self.recv.clone();
            let out = self.out.clone();
            rt.spawn(async move {
                let send = send_arc.lock().await.take();
                if let Some(send) = send {
                    out.ends();
                    deliver(send).await;
                }
            });
            rt.spawn(async move { drop(recv_arc.lock().await.take()) });
        }
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_build_relay_mode_merges_custom_with_defaults() {
        let cn: RelayUrl = "https://relay-cn.example.com".parse().unwrap();
        let entry = (cn.clone(), Some("tok-1".to_string()));

        assert!(matches!(build_relay_mode(&[], false), RelayMode::Default));
        assert!(matches!(build_relay_mode(&[], true), RelayMode::Disabled));

        match build_relay_mode(std::slice::from_ref(&entry), true) {
            RelayMode::Custom(map) => {
                assert_eq!(map.len(), 1);
                assert!(map.contains(&cn));
                assert_eq!(
                    map.get(&cn).and_then(|c| c.auth_token.clone()).as_deref(),
                    Some("tok-1")
                );
            }
            other => panic!("expected Custom with only custom relay, got {other:?}"),
        }

        match build_relay_mode(std::slice::from_ref(&entry), false) {
            RelayMode::Custom(map) => {
                let defaults = iroh::defaults::prod::default_relay_map();
                assert_eq!(map.len(), defaults.len() + 1);
                assert!(map.contains(&cn));
                for url in defaults.urls::<Vec<_>>() {
                    assert!(map.contains(&url), "missing default relay {url}");
                }
            }
            other => panic!("expected merged Custom RelayMap, got {other:?}"),
        }
    }

    #[test]
    fn parse_custom_relay_entry_extracts_and_redacts_token() {
        let (clean, tok) =
            parse_custom_relay_entry("https://198.51.100.20:7842/?token=my-secret-42").unwrap();
        assert_eq!(clean.as_str(), "https://198.51.100.20:7842/");
        assert_eq!(tok.as_deref(), Some("my-secret-42"));

        let (plain, none_tok) = parse_custom_relay_entry("https://203.0.113.10:7842/").unwrap();
        assert_eq!(plain.as_str(), "https://203.0.113.10:7842/");
        assert_eq!(none_tok, None);
    }

    #[test]
    fn block_with_cancel_fast_path_and_cancellation() {
        let ready = block_with_cancel(|| false, async { Ok::<_, Error>(42u32) }).unwrap();
        assert_eq!(ready, 42);

        let canceled = Arc::new(AtomicBool::new(false));
        let flag = Arc::clone(&canceled);
        let handle = std::thread::spawn(move || {
            std::thread::sleep(Duration::from_millis(20));
            flag.store(true, Ordering::Release);
        });
        let err = block_with_cancel(
            || canceled.load(Ordering::Acquire),
            std::future::pending::<Result<u32, Error>>(),
        )
        .unwrap_err();
        assert!(matches!(err, Error::Canceled));
        handle.join().unwrap();
    }
}
