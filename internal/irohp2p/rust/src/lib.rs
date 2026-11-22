//! Rust implementation of Kong's `internal/irohp2p` hybrid P2P transport using `iroh`.
//!
//! Provides Ed25519-authenticated end-to-end encrypted QUIC connections with:
//! - Instant relay connectivity (default n0 relays or a custom `iroh-relay` URL)
//! - Automatic UDP hole punching & seamless relay-to-direct path upgrade
//! - Network handoff (`network_changed`) and clean Go `net.Conn` stream bridging

mod mygo;

use iroh::endpoint::{presets, Connection, RecvStream, SendStream};
use iroh::{Endpoint as IrohEndpoint, EndpointAddr, EndpointId, RelayMode, RelayUrl, SecretKey, Watcher};
use mygo::*;
use std::net::SocketAddr;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex, OnceLock};
use std::time::Duration;
use tokio::runtime::{Builder as RuntimeBuilder, Runtime};
use tokio::sync::{Mutex as AsyncMutex, Notify};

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
/// the future resolves (zero thread spawn, zero exit stall) while polling Go's
/// `ctx.is_canceled()` periodically when blocked.
fn block_with_ctx<T: Send>(
    ctx: &Context,
    fut: impl std::future::Future<Output = Result<T, Error>> + Send,
) -> Result<T, Error> {
    if ctx.is_canceled() {
        return Err(Error::Canceled);
    }
    let rt = tokio_rt()?;
    rt.block_on(async move {
        tokio::pin!(fut);
        let mut cancel_poll = tokio::time::interval(Duration::from_millis(50));
        cancel_poll.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Skip);
        cancel_poll.tick().await;
        loop {
            tokio::select! {
                biased;
                res = &mut fut => return res,
                _ = cancel_poll.tick() => {
                    if ctx.is_canceled() {
                        return Err(Error::Canceled);
                    }
                }
            }
        }
    })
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
    let direct_addrs = addr.ip_addrs().map(|a| a.to_string()).collect();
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

struct NativeEndpoint {
    inner: Mutex<Option<IrohEndpoint>>,
}

impl NativeEndpoint {
    fn get(&self) -> Result<IrohEndpoint, Error> {
        self.inner
            .lock()
            .unwrap()
            .clone()
            .ok_or(Error::Closed)
    }
}

impl Endpoint for NativeEndpoint {
    fn start(&self, ctx: &Context, cfg: EndpointConfig) -> Result<EndpointInfo, Error> {
        // Close any previously running endpoint first.
        let prev = self.inner.lock().unwrap().take();
        if let Some(old) = prev {
            if let Ok(rt) = tokio_rt() {
                let _ = rt.block_on(async {
                    let _ = tokio::time::timeout(Duration::from_secs(2), old.close()).await;
                });
            }
        }

        let ep = block_with_ctx(ctx, async move {
            let custom_relays: Vec<RelayUrl> = cfg
                .relay_url
                .split(|c: char| c == ',' || c == ';' || c.is_whitespace())
                .map(str::trim)
                .filter(|s| !s.is_empty())
                .map(|raw| {
                    raw.parse::<RelayUrl>().map_err(|e| {
                        Error::other(format!("invalid iroh relay URL {raw:?}: {e}"))
                    })
                })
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

            if !custom_relays.is_empty() {
                builder = builder.relay_mode(RelayMode::custom(custom_relays.clone()));
            } else if cfg.disable_default_relays {
                builder = builder.relay_mode(RelayMode::Disabled);
            } else {
                builder = builder.relay_mode(RelayMode::Default);
            }

            let proxy_raw = cfg.proxy_url.trim();
            if !proxy_raw.is_empty() {
                let purl: url::Url = proxy_raw
                    .parse()
                    .map_err(|e| Error::other(format!("invalid proxy URL {proxy_raw:?}: {e}")))?;
                builder = builder.proxy_url(purl);
            } else if custom_relays.is_empty() {
                // Only inherit system HTTP(S) proxy for global default relays;
                // user-specified custom (e.g. domestic/private) relays connect directly
                // so overseas proxy exits do not add latency or interfere with hole punching.
                builder = builder.proxy_from_env();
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

            builder
                .bind()
                .await
                .map_err(|e| Error::other(format!("bind iroh endpoint: {e}")))
        })?;

        let info = endpoint_info(&ep);
        *self.inner.lock().unwrap() = Some(ep);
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
        let ep = self.get()?;
        let conn = block_with_ctx(ctx, async move {
            let Some(incoming) = ep.accept().await else {
                return Err(Error::Closed);
            };
            incoming
                .await
                .map_err(|e| Error::other(format!("accept iroh connection: {e}")))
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

    fn network_changed(&self) -> Result<(), Error> {
        let ep = self.get()?;
        let rt = tokio_rt()?;
        rt.spawn(async move {
            ep.network_change().await;
        });
        Ok(())
    }

    fn close(&self) -> Result<(), Error> {
        let prev = self.inner.lock().unwrap().take();
        if let Some(ep) = prev {
            if let Ok(rt) = tokio_rt() {
                rt.block_on(async {
                    let _ = tokio::time::timeout(Duration::from_secs(2), ep.close()).await;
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

        if let Some(sel) = paths.iter().find(|p| p.is_selected()) {
            if sel.is_ip() {
                path_kind = "direct".to_string();
            } else if sel.is_relay() {
                path_kind = "relay".to_string();
            }
            if let Some(rtt) = self.conn.rtt(sel.id()) {
                rtt_ms = rtt.as_millis() as i64;
            }
        } else if paths.iter().any(|p| p.is_ip()) {
            path_kind = "direct".to_string();
        } else if paths.iter().any(|p| p.is_relay()) {
            path_kind = "relay".to_string();
        }

        Ok(ConnInfo {
            remote_id: self.conn.remote_id().to_string(),
            path_kind,
            rtt_ms,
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
        let cap = (max_bytes.clamp(1, 65536)) as usize;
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
