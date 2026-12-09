//! The tailnet path: the one link carried across the Tailscale network.
//!
//! It joins the connection as an iroh custom transport, so it is measured and
//! selected exactly like the direct and relay paths. Two modes:
//!
//! - **Bind**: the system's Tailscale is used. A UDP socket is bound to this
//!   device's tailnet address and pinned to the Tailscale interface.
//! - **Gateway**: Kong's embedded Tailscale node is used. Packets go through a
//!   loopback UDP socket to the Go side, which owns the node. Each datagram
//!   carries the tailnet address it is for (to the gateway) or from (from the
//!   gateway) in front of the QUIC packet: family (4 or 6), address, port.
//!
//! Only the side that dialed a link opens its paths, and a Tailscale node
//! admits a packet its ACL refuses only as a reply on a flow the node opened
//! itself. With a one-way ACL (tag:dev may reach tag:remote, tag:remote may
//! not reach tag:dev), a link dialed from the refused side would never get a
//! tailnet path. So the side that accepted a link knocks: while the link has
//! no tailnet path it sends [`KNOCK`] to the dialer's tailnet addresses, which
//! opens the flow on its own node, and the dialer's next path attempt comes
//! in as a reply. Receivers drop knocks.
//!
//! A tailnet address of a peer is a `CustomAddr` with `TAILNET_TRANSPORT_ID`
//! and the socket address as data (address bytes, then the port big-endian).

use std::collections::HashMap;
use std::io;
use std::net::{IpAddr, Ipv4Addr, Ipv6Addr, SocketAddr};
use std::num::NonZeroUsize;
use std::sync::{Arc, Mutex, RwLock};
use std::task::{Context, Poll};

use bytes::Bytes;
use iroh::endpoint::transports::{CustomEndpoint, CustomSender, CustomTransport, RecvInfo, Transmit};
use iroh_base::{CustomAddr, EndpointId};
use tokio::net::UdpSocket;
use tokio::runtime::Runtime;
use tokio::sync::mpsc;
use tokio::task::AbortHandle;

/// The custom transport id of the tailnet path ("kongtn").
pub(crate) const TAILNET_TRANSPORT_ID: u64 = 0x6b6f_6e67_746e;

const RECV_QUEUE: usize = 1024;
const MAX_PACKET: usize = 65_535;

/// The knock: too short to be a QUIC packet (an older receiver's QUIC drops
/// it unanswered: 11 bytes is below the smallest packet it would answer with
/// a stateless reset) and with the QUIC fixed bit clear.
pub(crate) const KNOCK: &[u8] = b"\x00kong-knock";

/// Encodes a tailnet socket address as a custom address.
pub(crate) fn encode_addr(sa: SocketAddr) -> CustomAddr {
    let mut data = Vec::with_capacity(18);
    write_sockaddr(&mut data, sa);
    CustomAddr::from_parts(TAILNET_TRANSPORT_ID, &data[1..])
}

/// Decodes a tailnet custom address.
pub(crate) fn decode_addr(addr: &CustomAddr) -> Option<SocketAddr> {
    if addr.id() != TAILNET_TRANSPORT_ID {
        return None;
    }
    let d = addr.data();
    match d.len() {
        6 => Some(SocketAddr::new(
            IpAddr::V4(Ipv4Addr::new(d[0], d[1], d[2], d[3])),
            u16::from_be_bytes([d[4], d[5]]),
        )),
        18 => {
            let mut b = [0u8; 16];
            b.copy_from_slice(&d[..16]);
            Some(SocketAddr::new(
                IpAddr::V6(Ipv6Addr::from(b)),
                u16::from_be_bytes([d[16], d[17]]),
            ))
        }
        _ => None,
    }
}

/// Writes the gateway header: family, address bytes, port.
fn write_sockaddr(out: &mut Vec<u8>, sa: SocketAddr) {
    match sa.ip() {
        IpAddr::V4(v4) => {
            out.push(4);
            out.extend_from_slice(&v4.octets());
        }
        IpAddr::V6(v6) => {
            out.push(6);
            out.extend_from_slice(&v6.octets());
        }
    }
    out.extend_from_slice(&sa.port().to_be_bytes());
}

/// Reads the gateway header, returning the address and the payload offset.
fn read_sockaddr(b: &[u8]) -> Option<(SocketAddr, usize)> {
    match *b.first()? {
        4 if b.len() >= 7 => Some((
            SocketAddr::new(
                IpAddr::V4(Ipv4Addr::new(b[1], b[2], b[3], b[4])),
                u16::from_be_bytes([b[5], b[6]]),
            ),
            7,
        )),
        6 if b.len() >= 19 => {
            let mut a = [0u8; 16];
            a.copy_from_slice(&b[1..17]);
            Some((
                SocketAddr::new(IpAddr::V6(Ipv6Addr::from(a)), u16::from_be_bytes([b[17], b[18]])),
                19,
            ))
        }
        _ => None,
    }
}

/// How the tailnet path reaches the Tailscale network.
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) enum Mode {
    Off,
    /// Bind to this device's tailnet address (system Tailscale).
    Bind { local: SocketAddr },
    /// Send through the embedded node's gateway; `local` is this device's
    /// tailnet address, which peers send to.
    Gateway { gateway: SocketAddr, local: SocketAddr },
}

impl Mode {
    /// Parses the endpoint configuration: a bind address, or a gateway with
    /// the advertised tailnet address. Empty means off.
    pub(crate) fn parse(bind: &str, gateway: &str, advertised: &str) -> Result<Mode, String> {
        let bind = bind.trim();
        let gateway = gateway.trim();
        if !gateway.is_empty() {
            let gw: SocketAddr = gateway.parse().map_err(|e| format!("tailnet gateway {gateway:?}: {e}"))?;
            let local: SocketAddr = advertised
                .trim()
                .parse()
                .map_err(|e| format!("tailnet address {advertised:?}: {e}"))?;
            return Ok(Mode::Gateway { gateway: gw, local });
        }
        if !bind.is_empty() {
            let local: SocketAddr = bind.parse().map_err(|e| format!("tailnet bind {bind:?}: {e}"))?;
            return Ok(Mode::Bind { local });
        }
        Ok(Mode::Off)
    }
}

#[derive(Debug)]
struct Packet {
    from: SocketAddr,
    data: Bytes,
}

#[derive(Debug)]
struct Active {
    sock: Arc<UdpSocket>,
    gateway: Option<SocketAddr>,
    reader: AbortHandle,
}

impl Drop for Active {
    fn drop(&mut self) {
        self.reader.abort();
    }
}

#[derive(Debug)]
struct Shared {
    addrs: n0_watcher::Watchable<Vec<CustomAddr>>,
    active: RwLock<Option<Active>>,
    deliver: Mutex<Option<mpsc::Sender<Packet>>>,
    local: Mutex<Option<CustomAddr>>,
    /// The tailnet addresses of every device the endpoint was told about.
    peers: Mutex<HashMap<EndpointId, Vec<SocketAddr>>>,
}

/// The tailnet transport of one endpoint.
#[derive(Debug, Clone)]
pub(crate) struct Tailnet {
    shared: Arc<Shared>,
}

impl Tailnet {
    pub(crate) fn new() -> Self {
        Tailnet {
            shared: Arc::new(Shared {
                addrs: n0_watcher::Watchable::new(Vec::new()),
                active: RwLock::new(None),
                deliver: Mutex::new(None),
                local: Mutex::new(None),
                peers: Mutex::new(HashMap::new()),
            }),
        }
    }

    /// Records the tailnet addresses of a device; none forgets it.
    pub(crate) fn set_peer(&self, id: EndpointId, addrs: Vec<SocketAddr>) {
        let mut peers = self.shared.peers.lock().unwrap();
        if addrs.is_empty() {
            peers.remove(&id);
        } else {
            peers.insert(id, addrs);
        }
    }

    /// The tailnet addresses of a device, if it has any.
    pub(crate) fn peer_addrs(&self, id: &EndpointId) -> Vec<SocketAddr> {
        self.shared.peers.lock().unwrap().get(id).cloned().unwrap_or_default()
    }

    /// Sends a knock to `dst`, which opens the flow on this device's
    /// Tailscale node. Nothing is sent while the tailnet is off.
    pub(crate) fn knock(&self, dst: SocketAddr) {
        let guard = self.shared.active.read().unwrap();
        let Some(active) = guard.as_ref() else {
            return;
        };
        if crate::faults::active(crate::faults::Road::Tailnet) {
            let src = self.shared.local.lock().unwrap().as_ref().and_then(decode_addr);
            if crate::faults::judge_from(crate::faults::Road::Tailnet, src, dst, KNOCK.len())
                == crate::faults::Verdict::Drop
            {
                return;
            }
        }
        let _ = send_now(active, dst, KNOCK);
    }

    /// Switches the mode. Returns this device's tailnet address, and the
    /// loopback address of this side when the mode is Gateway, which the
    /// gateway accepts packets from.
    pub(crate) fn configure(
        &self,
        rt: &Runtime,
        mode: Mode,
    ) -> io::Result<(Option<SocketAddr>, Option<SocketAddr>)> {
        let (bind_addr, gateway, advertised) = match &mode {
            Mode::Off => {
                *self.shared.active.write().unwrap() = None;
                *self.shared.local.lock().unwrap() = None;
                self.shared.addrs.set(Vec::new()).ok();
                return Ok((None, None));
            }
            Mode::Bind { local } => (*local, None, *local),
            Mode::Gateway { gateway, local } => {
                let loopback = if gateway.is_ipv4() {
                    SocketAddr::new(IpAddr::V4(Ipv4Addr::LOCALHOST), 0)
                } else {
                    SocketAddr::new(IpAddr::V6(Ipv6Addr::LOCALHOST), 0)
                };
                (loopback, Some(*gateway), *local)
            }
        };
        let std_sock = bind_socket(bind_addr, gateway.is_none())?;
        let _guard = rt.enter();
        let sock = Arc::new(UdpSocket::from_std(std_sock)?);
        let own = sock.local_addr()?;
        let shared = Arc::clone(&self.shared);
        let reader_sock = Arc::clone(&sock);
        let reader = rt
            .spawn(async move { read_loop(shared, reader_sock, gateway).await })
            .abort_handle();
        *self.shared.active.write().unwrap() = Some(Active { sock, gateway, reader });
        // Bound directly, the socket's own address is what peers send to
        // (a configured port 0 becomes the port the system chose).
        let advertised = if gateway.is_none() { own } else { advertised };
        let local = encode_addr(advertised);
        *self.shared.local.lock().unwrap() = Some(local.clone());
        self.shared.addrs.set(vec![local]).ok();
        Ok((Some(advertised), gateway.map(|_| own)))
    }
}

fn bind_socket(addr: SocketAddr, pin_to_tailscale: bool) -> io::Result<std::net::UdpSocket> {
    use socket2::{Domain, Protocol, Socket, Type};
    let domain = if addr.is_ipv4() { Domain::IPV4 } else { Domain::IPV6 };
    let sock = Socket::new(domain, Type::DGRAM, Some(Protocol::UDP))?;
    if pin_to_tailscale {
        if let Some(index) = crate::ifaces::index_for_ip(addr.ip()) {
            let _ = if addr.is_ipv4() {
                crate::ifaces::pin_v4(&sock, index)
            } else {
                crate::ifaces::pin_v6(&sock, index)
            };
        }
    }
    let _ = sock.set_recv_buffer_size(4 << 20);
    let _ = sock.set_send_buffer_size(4 << 20);
    sock.set_nonblocking(true)?;
    sock.bind(&addr.into())?;
    Ok(sock.into())
}

async fn read_loop(shared: Arc<Shared>, sock: Arc<UdpSocket>, gateway: Option<SocketAddr>) {
    let mut buf = vec![0u8; MAX_PACKET];
    loop {
        let (n, src) = match sock.recv_from(&mut buf).await {
            Ok(v) => v,
            Err(e) if e.kind() == io::ErrorKind::ConnectionReset => continue,
            Err(_) => {
                tokio::time::sleep(std::time::Duration::from_millis(50)).await;
                continue;
            }
        };
        let (from, data) = match gateway {
            Some(gw) => {
                if src != gw {
                    continue;
                }
                let Some((from, off)) = read_sockaddr(&buf[..n]) else { continue };
                (from, Bytes::copy_from_slice(&buf[off..n]))
            }
            None => (src, Bytes::copy_from_slice(&buf[..n])),
        };
        // A knock has done its work by leaving the sender's node.
        if data.as_ref() == KNOCK {
            continue;
        }
        let tx = shared.deliver.lock().unwrap().clone();
        if let Some(tx) = tx {
            // A full queue drops the packet, as a full socket buffer would.
            let _ = tx.try_send(Packet { from, data });
        }
    }
}

impl CustomTransport for Tailnet {
    fn bind(&self) -> io::Result<Box<dyn CustomEndpoint>> {
        let (tx, rx) = mpsc::channel(RECV_QUEUE);
        *self.shared.deliver.lock().unwrap() = Some(tx);
        Ok(Box::new(TailnetEndpoint {
            shared: Arc::clone(&self.shared),
            rx,
        }))
    }
}

#[derive(Debug)]
struct TailnetEndpoint {
    shared: Arc<Shared>,
    rx: mpsc::Receiver<Packet>,
}

impl CustomEndpoint for TailnetEndpoint {
    fn watch_local_addrs(&self) -> n0_watcher::Direct<Vec<CustomAddr>> {
        self.shared.addrs.watch()
    }

    fn create_sender(&self) -> Arc<dyn CustomSender> {
        Arc::new(TailnetSender {
            shared: Arc::clone(&self.shared),
        })
    }

    fn poll_recv(
        &mut self,
        cx: &mut Context,
        bufs: &mut [io::IoSliceMut<'_>],
        metas: &mut [noq_udp::RecvMeta],
        recv_infos: &mut [RecvInfo],
    ) -> Poll<io::Result<usize>> {
        let n = bufs.len().min(metas.len()).min(recv_infos.len());
        if n == 0 {
            return Poll::Ready(Ok(0));
        }
        let mut packets = Vec::with_capacity(n);
        match self.rx.poll_recv_many(cx, &mut packets, n) {
            Poll::Pending => return Poll::Pending,
            Poll::Ready(0) => return Poll::Pending,
            Poll::Ready(_) => {}
        }
        let local = self.shared.local.lock().unwrap().clone();
        let mut count = 0;
        for p in packets {
            let buf = &mut bufs[count];
            if buf.len() < p.data.len() {
                continue;
            }
            buf[..p.data.len()].copy_from_slice(&p.data);
            metas[count].len = p.data.len();
            metas[count].stride = p.data.len();
            recv_infos[count] = RecvInfo::new(encode_addr(p.from), local.clone());
            count += 1;
        }
        if count == 0 {
            cx.waker().wake_by_ref();
            return Poll::Pending;
        }
        Poll::Ready(Ok(count))
    }

    fn max_transmit_segments(&self) -> NonZeroUsize {
        NonZeroUsize::MIN
    }
}

#[derive(Debug)]
struct TailnetSender {
    shared: Arc<Shared>,
}

impl CustomSender for TailnetSender {
    fn is_valid_send_addr(&self, addr: &CustomAddr) -> bool {
        addr.id() == TAILNET_TRANSPORT_ID
    }

    fn poll_send(
        &self,
        cx: &mut Context,
        dst: &CustomAddr,
        src: Option<&CustomAddr>,
        transmit: &Transmit<'_>,
    ) -> Poll<io::Result<()>> {
        let Some(dst) = decode_addr(dst) else {
            return Poll::Ready(Err(io::Error::other("not a tailnet address")));
        };
        let guard = self.shared.active.read().unwrap();
        // With the tailnet off the packet is dropped, as on a dead network.
        let Some(active) = guard.as_ref() else {
            return Poll::Ready(Ok(()));
        };
        if crate::faults::active(crate::faults::Road::Tailnet) {
            let src = src
                .and_then(decode_addr)
                .or_else(|| self.shared.local.lock().unwrap().as_ref().and_then(decode_addr));
            match crate::faults::judge_from(crate::faults::Road::Tailnet, src, dst, transmit.contents.len()) {
                crate::faults::Verdict::Pass => {}
                crate::faults::Verdict::Drop => return Poll::Ready(Ok(())),
                crate::faults::Verdict::Delay(d) => {
                    let sock = Arc::clone(&active.sock);
                    let gateway = active.gateway;
                    let payload = transmit.contents.to_vec();
                    let seg = transmit.segment_size.unwrap_or(payload.len()).max(1);
                    if let Ok(rt) = crate::tokio_rt() {
                        rt.spawn(async move {
                            tokio::time::sleep(d).await;
                            for chunk in payload.chunks(seg) {
                                let _ = match gateway {
                                    None => sock.try_send_to(chunk, dst),
                                    Some(gw) => sock.try_send_to(&frame(dst, chunk), gw),
                                };
                            }
                        });
                    }
                    return Poll::Ready(Ok(()));
                }
            }
        }
        let seg = transmit.segment_size.unwrap_or(transmit.contents.len()).max(1);
        let mut chunks = transmit.contents.chunks(seg);
        let first = chunks.next().unwrap_or(&[]);
        let res = send_one(cx, active, dst, first);
        if res.is_pending() {
            return Poll::Pending;
        }
        for chunk in chunks {
            let _ = send_now(active, dst, chunk);
        }
        // UDP semantics: a send error drops the packet; QUIC recovers.
        Poll::Ready(Ok(()))
    }
}

fn frame(dst: SocketAddr, payload: &[u8]) -> Vec<u8> {
    let mut f = Vec::with_capacity(19 + payload.len());
    write_sockaddr(&mut f, dst);
    f.extend_from_slice(payload);
    f
}

fn send_one(cx: &mut Context, a: &Active, dst: SocketAddr, payload: &[u8]) -> Poll<io::Result<usize>> {
    match a.gateway {
        None => a.sock.poll_send_to(cx, payload, dst),
        Some(gw) => a.sock.poll_send_to(cx, &frame(dst, payload), gw),
    }
}

fn send_now(a: &Active, dst: SocketAddr, payload: &[u8]) -> io::Result<usize> {
    match a.gateway {
        None => a.sock.try_send_to(payload, dst),
        Some(gw) => a.sock.try_send_to(&frame(dst, payload), gw),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn addr_roundtrip() {
        for s in ["100.101.102.103:7843", "[fd7a:115c:a1e0::1]:7843"] {
            let sa: SocketAddr = s.parse().unwrap();
            let ca = encode_addr(sa);
            assert_eq!(ca.id(), TAILNET_TRANSPORT_ID);
            assert_eq!(decode_addr(&ca), Some(sa));
            let mut f = Vec::new();
            write_sockaddr(&mut f, sa);
            f.extend_from_slice(b"quic");
            let (got, off) = read_sockaddr(&f).unwrap();
            assert_eq!(got, sa);
            assert_eq!(&f[off..], b"quic");
        }
        assert_eq!(read_sockaddr(&[4, 1, 2]), None);
        assert_eq!(decode_addr(&CustomAddr::from_parts(1, &[1, 2, 3, 4, 0, 1])), None);
    }

    #[test]
    fn mode_parse() {
        assert_eq!(Mode::parse("", "", "").unwrap(), Mode::Off);
        assert_eq!(
            Mode::parse("100.64.1.2:7843", "", "").unwrap(),
            Mode::Bind { local: "100.64.1.2:7843".parse().unwrap() }
        );
        assert_eq!(
            Mode::parse("", "127.0.0.1:5000", "100.64.1.2:7843").unwrap(),
            Mode::Gateway {
                gateway: "127.0.0.1:5000".parse().unwrap(),
                local: "100.64.1.2:7843".parse().unwrap()
            }
        );
        assert!(Mode::parse("", "127.0.0.1:5000", "").is_err());
    }

    #[test]
    fn a_knock_is_never_a_quic_packet() {
        // QUIC v1 sets the fixed bit (0x40) in every packet's first byte, and
        // the knock is shorter than the smallest packet a QUIC endpoint
        // answers with a stateless reset (21 bytes).
        assert_eq!(KNOCK[0] & 0x40, 0);
        assert!(KNOCK.len() <= 21);
    }

    #[test]
    fn peers_are_remembered_and_forgotten() {
        let tn = Tailnet::new();
        let id = iroh_base::SecretKey::from_bytes(&[7u8; 32]).public();
        let addr: SocketAddr = "100.64.0.3:7843".parse().unwrap();
        tn.set_peer(id, vec![addr]);
        assert_eq!(tn.peer_addrs(&id), vec![addr]);
        tn.set_peer(id, Vec::new());
        assert!(tn.peer_addrs(&id).is_empty());
        // With the tailnet off a knock sends nothing and does not fail.
        tn.knock(addr);
    }
}
