//! Rust implementation of Kong's `internal/irohp2p` hybrid P2P transport using `iroh`.
//!
//! Provides Ed25519-authenticated end-to-end encrypted QUIC connections with:
//! - Instant relay connectivity (default n0 relays or a custom `iroh-relay` URL)
//! - Automatic UDP hole punching & live relay-to-direct path upgrade
//! - Network handoff (`network_changed`) and clean Go `net.Conn` stream bridging

mod mygo;
mod tun_bypass;

use iroh::address_lookup::memory::MemoryLookup;
use iroh::dns::{DnsResolver, NameserverConfig};
use iroh::endpoint::{
    presets, BindOpts, Connection, QuicTransportConfig, RecvStream, SendStream, VarInt,
};
use iroh::{
    Endpoint as IrohEndpoint, EndpointAddr, EndpointId, RelayConfig, RelayMode, RelayUrl,
    SecretKey, TransportAddr, Watcher,
};
use mygo::*;
use noq_proto::congestion::Bbr3Config;
use noq_proto::MtuDiscoveryConfig;
use std::net::{IpAddr, Ipv4Addr, Ipv6Addr, SocketAddr, SocketAddrV4, SocketAddrV6};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex, OnceLock};
use std::time::Duration;
use tokio::runtime::{Builder as RuntimeBuilder, Runtime};
use tokio::sync::{mpsc, watch, Mutex as AsyncMutex, Notify, Semaphore};

const MAX_CONCURRENT_HANDSHAKES: usize = 64;
const ACCEPT_QUEUE_CAPACITY: usize = 32;
const INCOMING_HANDSHAKE_TIMEOUT: Duration = Duration::from_secs(15);
const ACCEPT_ENQUEUE_TIMEOUT: Duration = Duration::from_secs(5);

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

fn endpoint_info(ep: &IrohEndpoint) -> EndpointInfo {
    let addr = ep.addr();
    let mut relay_url = addr
        .relay_urls()
        .next()
        .map(|u| u.to_string())
        .unwrap_or_default();
    let statuses = ep.home_relay_status().get();
    let mut relay_connected = false;
    let mut relay_error = String::new();
    for st in &statuses {
        if st.is_connected() {
            relay_connected = true;
            if relay_url.is_empty() {
                relay_url = st.url().to_string();
            }
        } else if relay_error.is_empty() {
            if let Some(err) = st.last_error() {
                relay_error = format!("{}: {err}", st.url());
            }
        }
    }
    let raw_addrs: Vec<SocketAddr> = addr.ip_addrs().copied().collect();
    let direct_addrs = tun_bypass::filter_direct_addrs(&raw_addrs)
        .into_iter()
        .map(|a| a.to_string())
        .collect();
    EndpointInfo {
        endpoint_id: ep.id().to_string(),
        relay_url,
        relay_connected,
        relay_error,
        direct_addrs,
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
    bypass_plan: Arc<Mutex<Option<tun_bypass::PhysicalBypassPlan>>>,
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
        let (ep, bypass_plan) = block_with_ctx(ctx, async move {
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
            if cfg.clear_ip_transports {
                builder = builder.clear_ip_transports();
            }
            // Always attach in-memory lookup so LAN multicast discovery and mesh
            // roster updates can inject direct UDP coordinates dynamically.
            builder = builder.address_lookup(ml_for_builder);

            builder = builder.relay_mode(build_relay_mode(&custom_relays, cfg.disable_default_relays));

            let proxy_raw = cfg.proxy_url.trim();
            if !proxy_raw.is_empty() {
                let purl: url::Url = proxy_raw
                    .parse()
                    .map_err(|e| Error::other(format!("invalid proxy URL {proxy_raw:?}: {e}")))?;
                builder = builder.proxy_url(purl);
            }
            // Do not auto-inherit HTTP_PROXY/ALL_PROXY into Iroh relays: local proxy
            // exits skew QAD/STUN external address detection and break direct UDP hole punching.

            // On macOS with an active Fake-IP TUN (198.18.0.0/15, e.g. Clash/Mihomo/Stash/Surge),
            // bind Iroh's IPv4 UDP sockets to real physical interfaces (pinned via IP_BOUND_IF)
            // and resolve relays over DoH so QAD discovers the host's real NAT IP and P2P hole
            // punching bypasses the virtual TUN interface cleanly.
            let mut active_bypass_plan: Option<tun_bypass::PhysicalBypassPlan> = None;
            let relays_enabled = !cfg.disable_default_relays || !custom_relays.is_empty();
            if relays_enabled {
                if let Some(plan) = tun_bypass::detect_fake_ip_tun_plan() {
                    let mut b = builder.clear_ip_transports();
                    b = b
                        .bind_addr_with_opts(
                            SocketAddrV4::new(Ipv4Addr::LOCALHOST, 0),
                            BindOpts::default()
                                .set_prefix_len(8)
                                .set_is_default_route(false)
                                .set_is_required(false),
                        )
                        .map_err(|e| Error::other(format!("bind loopback iroh addr: {e}")))?;
                    for sec in &plan.secondary {
                        b = b
                            .bind_addr_with_opts(
                                SocketAddrV4::new(sec.ip, 0),
                                BindOpts::default()
                                    .set_prefix_len(sec.prefix_len.clamp(1, 32))
                                    .set_is_default_route(false)
                                    .set_is_required(false),
                            )
                            .map_err(|e| Error::other(format!("bind secondary iroh addr: {e}")))?;
                    }
                    b = b
                        .bind_addr_with_opts(
                            SocketAddrV4::new(plan.primary.ip, 0),
                            BindOpts::default()
                                .set_prefix_len(plan.primary.prefix_len.clamp(1, 32))
                                .set_is_default_route(true)
                                .set_is_required(true),
                        )
                        .map_err(|e| Error::other(format!("bind primary iroh addr: {e}")))?;
                    b = b
                        .bind_addr_with_opts(
                            SocketAddrV6::new(Ipv6Addr::UNSPECIFIED, 0, 0, 0),
                            BindOpts::default()
                                .set_is_default_route(true)
                                .set_is_required(false),
                        )
                        .map_err(|e| Error::other(format!("bind ipv6 iroh addr: {e}")))?;
                    b = b.dns_resolver(build_bypass_fake_ip_dns_resolver());
                    active_bypass_plan = Some(plan);
                    builder = b;
                }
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
            // - BBRv3 prevents single datagram losses on high-RTT links from
            //   collapsing cwnd (unlike default loss-based Cubic).
            // - Adaptive RFC 8899 DPLPMTUD starts safely at 1200B and binary-searches
            //   up to the local NIC ceiling (<=1452B) with 16B precision and 20s black-hole
            //   recovery so LAN 1500B, IPoE 1454B, PPPoE 1492B, and VPN/cellular 1280B
            //   each converge automatically without hardcoding a single MTU.
            // - 8s keep-alive keeps aggressive ISP/corporate NAT UDP mappings warm even
            //   on static screens; 20s max idle timeout detects dead peers promptly.
            // - 4 MiB datagram send/recv buffers prevent 150 KB+ HEVC / 4:4:4 IDR
            //   keyframes from overflowing and dropping packets inside QUIC.
            // - 8 MiB stream_receive_window / 32 MiB send_window sustain full wire
            //   speed even across 300-400ms relays.
            let local_mtu = tun_bypass::detect_local_ipv4_mtu(active_bypass_plan.as_ref());
            let mtu_discovery = build_adaptive_mtu_discovery_config(local_mtu);
            let transport_cfg = QuicTransportConfig::builder()
                .congestion_controller_factory(Arc::new(Bbr3Config::default()))
                .initial_mtu(tun_bypass::QUIC_MIN_MTU)
                .min_mtu(tun_bypass::QUIC_MIN_MTU)
                .mtu_discovery_config(Some(mtu_discovery))
                .keep_alive_interval(Duration::from_secs(8))
                .max_idle_timeout(Some(
                    Duration::from_secs(20)
                        .try_into()
                        .expect("valid idle timeout"),
                ))
                .datagram_receive_buffer_size(Some(4 * 1024 * 1024))
                .datagram_send_buffer_size(4 * 1024 * 1024)
                .stream_receive_window(VarInt::from_u32(8 * 1024 * 1024))
                .send_window(32 * 1024 * 1024)
                .build();
            builder = builder.transport_config(transport_cfg);

            let ep = builder
                .bind()
                .await
                .map_err(|e| Error::other(format!("bind iroh endpoint: {e}")))?;

            if let Some(ref plan) = active_bypass_plan {
                let pinned = tun_bypass::pin_bound_udp_sockets(&ep.bound_sockets(), plan);
                if pinned > 0 {
                    // Re-trigger QAD net_report immediately over the newly IP_BOUND_IF-pinned
                    // physical NIC socket so the real public reflexive IP is discovered right away.
                    ep.network_change().await;
                }
            }

            Ok((ep, active_bypass_plan))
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
            bypass_plan: Arc::new(Mutex::new(bypass_plan)),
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
        Ok(Arc::new(NativeConn { conn }))
    }

    fn connect(&self, ctx: &Context, peer: PeerAddr, alpn: String) -> Result<Arc<dyn Conn>, Error> {
        let ep = self.get()?;
        let id_str = peer.endpoint_id.trim();
        let peer_id: EndpointId = id_str
            .parse()
            .map_err(|e| Error::other(format!("invalid iroh endpoint id {id_str:?}: {e}")))?;
        let mut addr = EndpointAddr::new(peer_id);
        let relay_raw = peer.relay_url.trim();
        if !relay_raw.is_empty() {
            let rurl: RelayUrl = relay_raw
                .parse()
                .map_err(|e| Error::other(format!("invalid peer relay URL {relay_raw:?}: {e}")))?;
            addr = addr.with_relay_url(rurl);
        }
        for raw_ip in &peer.direct_addrs {
            if let Ok(sa) = raw_ip.trim().parse::<SocketAddr>() {
                addr = addr.with_ip_addr(sa);
            }
        }
        let alpn_bytes = alpn.trim().as_bytes().to_vec();
        let conn = block_with_ctx(ctx, async move {
            ep.connect(addr, &alpn_bytes)
                .await
                .map_err(|e| Error::other(format!("iroh connect: {e}")))
        })?;
        Ok(Arc::new(NativeConn { conn }))
    }

    fn add_peer_addr(&self, peer: PeerAddr) -> Result<(), Error> {
        let lookup = {
            let guard = self.inner.lock().unwrap();
            guard
                .as_ref()
                .map(|slot| slot.memory_lookup.clone())
                .ok_or(Error::Closed)?
        };
        let id_str = peer.endpoint_id.trim();
        let peer_id: EndpointId = id_str
            .parse()
            .map_err(|e| Error::other(format!("invalid iroh endpoint id {id_str:?}: {e}")))?;
        let mut addr = EndpointAddr::new(peer_id);
        let relay_raw = peer.relay_url.trim();
        if !relay_raw.is_empty() {
            if let Ok(rurl) = relay_raw.parse::<RelayUrl>() {
                addr = addr.with_relay_url(rurl);
            }
        }
        for raw_ip in &peer.direct_addrs {
            if let Ok(sa) = raw_ip.trim().parse::<SocketAddr>() {
                addr = addr.with_ip_addr(sa);
            }
        }
        lookup.add_endpoint_info(addr);
        Ok(())
    }

    fn network_changed(&self) -> Result<(), Error> {
        let (ep, bypass_plan) = {
            let guard = self.inner.lock().unwrap();
            let slot = guard.as_ref().ok_or(Error::Closed)?;
            (slot.ep.clone(), Arc::clone(&slot.bypass_plan))
        };
        let rt = tokio_rt()?;
        rt.spawn(async move {
            let next_plan = tun_bypass::detect_fake_ip_tun_plan();
            if let Ok(mut guard) = bypass_plan.lock() {
                *guard = next_plan.clone();
            }
            ep.network_change().await;
            if let Some(ref plan) = next_plan {
                let _ = tun_bypass::pin_bound_udp_sockets(&ep.bound_sockets(), plan);
            }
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
}

impl Conn for NativeConn {
    fn info(&self) -> Result<ConnInfo, Error> {
        let paths = self.conn.paths();
        let mut path_kind = "p2p".to_string();
        let mut rtt_ms: i64 = 0;
        let mut selected_addr = String::new();
        let mut relay_url = String::new();

        for p in paths.iter() {
            if let TransportAddr::Relay(url) = p.remote_addr() {
                relay_url = url.to_string();
                break;
            }
        }

        if let Some(sel) = paths.iter().find(|p| p.is_selected()) {
            match sel.remote_addr() {
                TransportAddr::Ip(sock) => {
                    path_kind = "direct".to_string();
                    selected_addr = sock.to_string();
                }
                TransportAddr::Relay(url) => {
                    path_kind = "relay".to_string();
                    let u = url.to_string();
                    selected_addr = u.clone();
                    relay_url = u;
                }
                other => {
                    selected_addr = format!("{other:?}");
                }
            }
            if let Some(rtt) = self.conn.rtt(sel.id()) {
                rtt_ms = rtt.as_millis() as i64;
            }
        } else if let Some(ip_path) = paths.iter().find(|p| p.is_ip()) {
            path_kind = "direct".to_string();
            if let TransportAddr::Ip(sock) = ip_path.remote_addr() {
                selected_addr = sock.to_string();
            }
        } else if let Some(relay_path) = paths.iter().find(|p| p.is_relay()) {
            path_kind = "relay".to_string();
            if let TransportAddr::Relay(url) = relay_path.remote_addr() {
                let u = url.to_string();
                selected_addr = u.clone();
                relay_url = u;
            }
        }

        Ok(ConnInfo {
            remote_id: self.conn.remote_id().to_string(),
            path_kind,
            rtt_ms,
            selected_addr,
            relay_url,
        })
    }

    fn stats(&self) -> Result<ConnStats, Error> {
        let info = self.info()?;
        let cs = self.conn.stats();
        let mut current_mtu: i64 = 0;
        let mut bw_estimate: u64 = 0;
        let mut black_holes: u64 = 0;
        if let Some(sel) = self.conn.paths().iter().find(|p| p.is_selected()) {
            let ps = sel.stats();
            current_mtu = ps.current_mtu as i64;
            bw_estimate = ps.bandwidth_estimate.unwrap_or(0);
            black_holes = ps.black_holes_detected;
        }
        Ok(ConnStats {
            path_kind: info.path_kind,
            rtt_ms: info.rtt_ms,
            selected_addr: info.selected_addr,
            relay_url: info.relay_url,
            sent_packets: cs.sent_packets,
            lost_packets: cs.lost_packets,
            sent_bytes: cs.sent_bytes,
            lost_bytes: cs.lost_bytes,
            udp_bytes_tx: cs.udp_tx.bytes,
            udp_bytes_rx: cs.udp_rx.bytes,
            current_mtu,
            bandwidth_estimate: bw_estimate,
            black_holes_detected: black_holes,
        })
    }

    fn open_stream(&self, ctx: &Context) -> Result<Arc<dyn BiStream>, Error> {
        let conn = self.conn.clone();
        let (send, recv) = block_with_ctx(ctx, async move {
            conn.open_bi()
                .await
                .map_err(|e| Error::other(format!("iroh open_bi: {e}")))
        })?;
        Ok(Arc::new(NativeStream::new(send, recv)))
    }

    fn accept_stream(&self, ctx: &Context) -> Result<Arc<dyn BiStream>, Error> {
        let conn = self.conn.clone();
        let (send, recv) = block_with_ctx(ctx, async move {
            conn.accept_bi()
                .await
                .map_err(|e| Error::other(format!("iroh accept_bi: {e}")))
        })?;
        Ok(Arc::new(NativeStream::new(send, recv)))
    }

    fn send_datagram(&self, data: Vec<u8>) -> Result<(), Error> {
        self.conn
            .send_datagram(bytes::Bytes::from(data))
            .map_err(|e| Error::other(format!("iroh send_datagram: {e}")))
    }

    fn read_datagram(&self, ctx: &Context) -> Result<Vec<u8>, Error> {
        let conn = self.conn.clone();
        block_with_ctx(ctx, async move {
            conn.read_datagram()
                .await
                .map(|b| b.to_vec())
                .map_err(|e| Error::other(format!("iroh read_datagram: {e}")))
        })
    }

    fn max_datagram_size(&self) -> Result<i64, Error> {
        Ok(self.conn.max_datagram_size().map(|n| n as i64).unwrap_or(0))
    }

    fn close(&self) -> Result<(), Error> {
        self.conn.close(0u32.into(), b"closed");
        Ok(())
    }
}

struct NativeStream {
    send: Arc<AsyncMutex<SendStream>>,
    recv: Arc<AsyncMutex<RecvStream>>,
    read_wake: Arc<Notify>,
    write_wake: Arc<Notify>,
    closed: Arc<AtomicBool>,
}

impl NativeStream {
    fn new(send: SendStream, recv: RecvStream) -> Self {
        Self {
            send: Arc::new(AsyncMutex::new(send)),
            recv: Arc::new(AsyncMutex::new(recv)),
            read_wake: Arc::new(Notify::new()),
            write_wake: Arc::new(Notify::new()),
            closed: Arc::new(AtomicBool::new(false)),
        }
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

        rt.block_on(async move {
            let mut send = send_arc.lock().await;
            if closed.load(Ordering::Acquire) {
                return Err(Error::Closed);
            }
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
        })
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
            send.set_priority(prio)
                .map_err(|e| Error::other(format!("iroh set_priority: {e}")))
        })
    }

    fn reset(&self, code: u32) -> Result<(), Error> {
        let rt = tokio_rt()?;
        let send_arc = self.send.clone();
        let write_wake = self.write_wake.clone();
        write_wake.notify_waiters();
        rt.block_on(async move {
            let mut send = send_arc.lock().await;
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
            recv.stop(VarInt::from_u32(code))
                .map_err(|e| Error::other(format!("iroh stream stop: {e}")))
        })
    }

    fn close_write(&self) -> Result<(), Error> {
        let rt = tokio_rt()?;
        let send_arc = self.send.clone();
        rt.block_on(async move {
            let mut send = send_arc.lock().await;
            let _ = send.finish();
        });
        Ok(())
    }

    fn close(&self) -> Result<(), Error> {
        self.closed.store(true, Ordering::Release);
        self.read_wake.notify_waiters();
        self.write_wake.notify_waiters();
        if let Ok(rt) = tokio_rt() {
            let send_arc = self.send.clone();
            let recv_arc = self.recv.clone();
            rt.spawn(async move {
                if let Ok(mut s) = tokio::time::timeout(Duration::from_millis(200), send_arc.lock()).await {
                    let _ = s.finish();
                }
                if let Ok(mut r) = tokio::time::timeout(Duration::from_millis(200), recv_arc.lock()).await {
                    let _ = r.stop(0u32.into());
                }
            });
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
