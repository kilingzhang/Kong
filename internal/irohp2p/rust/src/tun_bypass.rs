//! Automatic macOS Fake-IP TUN bypass for Iroh UDP sockets.
//!
//! When proxy tools (Clash / Mihomo / Stash / Surge) run in TUN Fake-IP mode,
//! macOS routes all default traffic (including UDP QAD and P2P hole-punching)
//! into a virtual `utun` interface (`198.18.0.0/15`). That causes two fatal
//! failures for P2P hole punching:
//! 1. Relay domains resolve to `198.18.x.x` Fake-IPs, inflating QAD RTT past
//!    Iroh's 3s probe timeout or returning the proxy server's exit IP instead
//!    of the host's real NAT IP.
//! 2. Outbound hole-punching UDP packets to peers' real public IPs are still
//!    captured by `utun`, rewriting source IP/port and breaking NAT traversal.
//!
//! On macOS, setting `IP_BOUND_IF` on a UDP socket bound to a physical
//! interface (e.g. `en0`) forces the kernel to transmit directly out that
//! physical NIC, bypassing `utun` completely while keeping LAN and loopback
//! sockets untouched.

use std::collections::HashSet;
use std::net::{IpAddr, Ipv4Addr, SocketAddr};

/// Excludes virtual container, tunnel, bridge, and loopback interfaces across
/// Linux and macOS (matching `kongproto.IsVirtualOrNonLANInterface`).
pub(crate) fn is_virtual_iface_name(name: &str) -> bool {
    let lower = name.trim().to_ascii_lowercase();
    if lower.is_empty() {
        return true;
    }
    for prefix in [
        "docker", "br-", "veth", "virbr", "zt", "tailscale", "wg", "cni", "flannel", "podman",
        "tun", "tap", "lo", "utun", "awdl", "llw", "bridge", "ap", "gif", "stf", "anpi",
        "pdp_ip", "ipsec", "ppp", "vmnet", "vmenet", "feth", "cali", "cilium", "kube",
        "wireguard", "vboxnet", "vmware", "vethernet", "colima", "orb",
    ] {
        if lower.starts_with(prefix) {
            return true;
        }
    }
    false
}

fn is_link_local_addr(ip: &IpAddr) -> bool {
    match ip {
        IpAddr::V4(v4) => v4.is_link_local(),
        IpAddr::V6(v6) => (v6.segments()[0] & 0xffc0) == 0xfe80,
    }
}

/// Filters candidate `DirectAddrs` using observed `(interface_name, ip)` pairs
/// so Linux container/bridge/tunnel NICs (`docker`, `br-`, `veth`, `virbr`,
/// `zt`, `tailscale`, `wg`, `cni`, `flannel`, `podman`, `tun`, `tap`, `lo`, `utun`)
/// are not broadcast to peers, while preserving physical LAN and public QAD IPs.
pub(crate) fn filter_direct_addrs_with_ifaces(
    addrs: &[SocketAddr],
    ifaces: &[(String, IpAddr)],
) -> Vec<SocketAddr> {
    let mut physical_ips: HashSet<IpAddr> = HashSet::new();
    let mut virtual_ips: HashSet<IpAddr> = HashSet::new();
    for (name, ip) in ifaces {
        if is_virtual_iface_name(name) {
            virtual_ips.insert(*ip);
        } else {
            physical_ips.insert(*ip);
        }
    }

    addrs
        .iter()
        .copied()
        .filter(|sa| {
            let ip = sa.ip();
            if ip.is_loopback() || ip.is_unspecified() || ip.is_multicast() || is_link_local_addr(&ip) {
                return false;
            }
            if virtual_ips.contains(&ip) && !physical_ips.contains(&ip) {
                return false;
            }
            true
        })
        .collect()
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct PhysicalIface {
    pub name: String,
    pub if_index: u32,
    pub ip: Ipv4Addr,
    pub prefix_len: u8,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct PhysicalBypassPlan {
    pub primary: PhysicalIface,
    pub secondary: Vec<PhysicalIface>,
}

pub(crate) const QUIC_MIN_MTU: u16 = 1200;
pub(crate) const QUIC_DEFAULT_UPPER_BOUND: u16 = 1452;
const IPV4_UDP_HEADER_BYTES: u16 = 28;

/// Computes an adaptive QUIC DPLPMTUD upper bound (UDP payload size) from the
/// active local interface MTU when known:
/// - Standard 1500B Ethernet/Wi-Fi or unknown -> 1452B (fits IPv4 & IPv6 1500B)
/// - Tunnel/VPN/cellular interfaces (e.g. 1420B LTE, 1280B WireGuard) ->
///   clamped to `iface_mtu - 28` so probes never exceed the local link ceiling,
///   while RFC 8899 DPLPMTUD still discovers downstream ISP bottlenecks (such as
///   1454B IPv4-over-IPv6 / IPoE or 1492B PPPoE) per-path automatically.
pub(crate) fn adaptive_quic_mtu_upper_bound(local_iface_mtu: Option<u16>) -> u16 {
    let Some(mtu) = local_iface_mtu else {
        return QUIC_DEFAULT_UPPER_BOUND;
    };
    if mtu <= QUIC_MIN_MTU + IPV4_UDP_HEADER_BYTES {
        return QUIC_MIN_MTU;
    }
    (mtu - IPV4_UDP_HEADER_BYTES).clamp(QUIC_MIN_MTU, QUIC_DEFAULT_UPPER_BOUND)
}

pub(crate) fn is_fake_ip_v4(ip: Ipv4Addr) -> bool {
    let octets = ip.octets();
    octets[0] == 198 && (octets[1] == 18 || octets[1] == 19)
}

#[cfg(target_os = "macos")]
mod macos {
    use super::{is_fake_ip_v4, PhysicalBypassPlan, PhysicalIface};
    use std::collections::HashMap;
    use std::ffi::CStr;
    use std::net::{Ipv4Addr, SocketAddr, SocketAddrV4, TcpStream};
    use std::os::fd::AsRawFd;
    use std::time::Duration;

    const IP_BOUND_IF: libc::c_int = 25;
    const PROC_PIDLISTFDS: libc::c_int = 1;
    const PROX_FDTYPE_SOCKET: u32 = 2;

    #[repr(C)]
    #[derive(Clone, Copy)]
    struct ProcFdInfo {
        proc_fd: i32,
        proc_fdtype: u32,
    }

    extern "C" {
        fn proc_pidinfo(
            pid: libc::c_int,
            flavor: libc::c_int,
            arg: u64,
            buffer: *mut libc::c_void,
            buffersize: libc::c_int,
        ) -> libc::c_int;
    }

    fn is_cgnat_v4(ip: Ipv4Addr) -> bool {
        let o = ip.octets();
        o[0] == 100 && (o[1] & 0b1100_0000) == 64
    }

    fn is_virtual_iface_name(name: &str) -> bool {
        super::is_virtual_iface_name(name)
    }

    pub(super) fn prefix_len_from_mask(mask: Ipv4Addr) -> u8 {
        let bits = u32::from(mask);
        let ones = bits.leading_ones() as u8;
        if ones == 0 {
            24
        } else {
            ones
        }
    }

    fn iface_sort_key(name: &str) -> (u8, u32, &str) {
        if let Some(rest) = name.strip_prefix("en") {
            if let Ok(num) = rest.parse::<u32>() {
                return (0, num, name);
            }
        }
        (1, u32::MAX, name)
    }

    /// Probes whether `iface` can establish a direct TCP connection to a public
    /// DoH endpoint (`223.5.5.5:443` or `1.1.1.1:443`) when pinned via `IP_BOUND_IF`.
    /// Only invoked when 2+ physical IPv4 interfaces are simultaneously active.
    fn probe_iface_internet_egress(iface: &PhysicalIface) -> bool {
        let targets = [
            SocketAddrV4::new(Ipv4Addr::new(223, 5, 5, 5), 443),
            SocketAddrV4::new(Ipv4Addr::new(1, 1, 1, 1), 443),
        ];
        for target in targets {
            let fd = unsafe { libc::socket(libc::AF_INET, libc::SOCK_STREAM, 0) };
            if fd < 0 {
                continue;
            }
            let ok = (|| -> bool {
                let idx = iface.if_index;
                let rc = unsafe {
                    libc::setsockopt(
                        fd,
                        libc::IPPROTO_IP,
                        IP_BOUND_IF,
                        (&idx as *const u32).cast::<libc::c_void>(),
                        std::mem::size_of::<u32>() as libc::socklen_t,
                    )
                };
                if rc != 0 {
                    return false;
                }
                let flags = unsafe { libc::fcntl(fd, libc::F_GETFL, 0) };
                if flags < 0 {
                    return false;
                }
                unsafe {
                    libc::fcntl(fd, libc::F_SETFL, flags | libc::O_NONBLOCK);
                }
                let mut sa: libc::sockaddr_in = unsafe { std::mem::zeroed() };
                sa.sin_len = std::mem::size_of::<libc::sockaddr_in>() as u8;
                sa.sin_family = libc::AF_INET as libc::sa_family_t;
                sa.sin_port = target.port().to_be();
                sa.sin_addr = libc::in_addr {
                    s_addr: u32::from(*target.ip()).to_be(),
                };
                let c_rc = unsafe {
                    libc::connect(
                        fd,
                        (&sa as *const libc::sockaddr_in).cast::<libc::sockaddr>(),
                        std::mem::size_of::<libc::sockaddr_in>() as libc::socklen_t,
                    )
                };
                if c_rc == 0 {
                    return true;
                }
                let err = std::io::Error::last_os_error();
                if err.raw_os_error() != Some(libc::EINPROGRESS) {
                    return false;
                }
                let mut pfd = libc::pollfd {
                    fd,
                    events: libc::POLLOUT,
                    revents: 0,
                };
                let prc = unsafe { libc::poll(&mut pfd, 1, 350) };
                if prc <= 0 || (pfd.revents & libc::POLLOUT) == 0 {
                    return false;
                }
                let mut so_err: libc::c_int = 0;
                let mut len = std::mem::size_of::<libc::c_int>() as libc::socklen_t;
                let grc = unsafe {
                    libc::getsockopt(
                        fd,
                        libc::SOL_SOCKET,
                        libc::SO_ERROR,
                        (&mut so_err as *mut libc::c_int).cast::<libc::c_void>(),
                        &mut len,
                    )
                };
                grc == 0 && so_err == 0
            })();
            unsafe {
                libc::close(fd);
            }
            if ok {
                return true;
            }
        }
        // Keep TcpStream import quiet on platforms/lints.
        let _ = (std::marker::PhantomData::<TcpStream>, Duration::ZERO);
        false
    }

    pub(crate) fn detect_fake_ip_tun_plan() -> Option<PhysicalBypassPlan> {
        let mut ifap: *mut libc::ifaddrs = std::ptr::null_mut();
        if unsafe { libc::getifaddrs(&mut ifap) } != 0 || ifap.is_null() {
            return None;
        }

        let mut fake_ip_tun_active = false;
        let mut candidates: Vec<PhysicalIface> = Vec::new();
        let mut seen_ips: HashMap<Ipv4Addr, usize> = HashMap::new();

        unsafe {
            let mut cur = ifap;
            while !cur.is_null() {
                let ifa = &*cur;
                cur = ifa.ifa_next;

                let flags = ifa.ifa_flags as i32;
                if (flags & libc::IFF_UP) == 0 || (flags & libc::IFF_RUNNING) == 0 {
                    continue;
                }
                if ifa.ifa_addr.is_null() || ifa.ifa_name.is_null() {
                    continue;
                }
                if i32::from((*ifa.ifa_addr).sa_family) != libc::AF_INET {
                    continue;
                }
                let name = match CStr::from_ptr(ifa.ifa_name).to_str() {
                    Ok(s) => s,
                    Err(_) => continue,
                };
                let sin = &*(ifa.ifa_addr.cast::<libc::sockaddr_in>());
                let ip = Ipv4Addr::from(u32::from_be(sin.sin_addr.s_addr));

                if is_fake_ip_v4(ip) {
                    fake_ip_tun_active = true;
                    continue;
                }
                if (flags & libc::IFF_LOOPBACK) != 0
                    || ip.is_loopback()
                    || ip.is_link_local()
                    || ip.is_unspecified()
                    || is_cgnat_v4(ip)
                    || is_virtual_iface_name(name)
                {
                    continue;
                }
                if seen_ips.contains_key(&ip) {
                    continue;
                }
                let if_index = libc::if_nametoindex(ifa.ifa_name);
                if if_index == 0 {
                    continue;
                }
                let prefix_len = if !ifa.ifa_netmask.is_null()
                    && i32::from((*ifa.ifa_netmask).sa_family) == libc::AF_INET
                {
                    let mask_sin = &*(ifa.ifa_netmask.cast::<libc::sockaddr_in>());
                    prefix_len_from_mask(Ipv4Addr::from(u32::from_be(mask_sin.sin_addr.s_addr)))
                } else {
                    24
                };
                seen_ips.insert(ip, candidates.len());
                candidates.push(PhysicalIface {
                    name: name.to_string(),
                    if_index,
                    ip,
                    prefix_len,
                });
            }
            libc::freeifaddrs(ifap);
        }

        if !fake_ip_tun_active || candidates.is_empty() {
            return None;
        }

        candidates.sort_by(|a, b| iface_sort_key(&a.name).cmp(&iface_sort_key(&b.name)));

        let primary_idx = if candidates.len() == 1 {
            0
        } else {
            candidates
                .iter()
                .position(probe_iface_internet_egress)
                .unwrap_or(0)
        };
        let primary = candidates.remove(primary_idx);
        Some(PhysicalBypassPlan {
            primary,
            secondary: candidates,
        })
    }

    pub(crate) fn pin_bound_udp_sockets(
        bound_sockets: &[SocketAddr],
        plan: &PhysicalBypassPlan,
    ) -> usize {
        let mut target_ifaces: HashMap<(Ipv4Addr, u16), u32> = HashMap::new();
        for sa in bound_sockets {
            let SocketAddr::V4(v4) = sa else {
                continue;
            };
            let ip = *v4.ip();
            let port = v4.port();
            if port == 0 {
                continue;
            }
            if ip == plan.primary.ip {
                target_ifaces.insert((ip, port), plan.primary.if_index);
            } else if let Some(sec) = plan.secondary.iter().find(|s| s.ip == ip) {
                target_ifaces.insert((ip, port), sec.if_index);
            }
        }
        if target_ifaces.is_empty() {
            return 0;
        }

        let pid = unsafe { libc::getpid() };
        let needed = unsafe { proc_pidinfo(pid, PROC_PIDLISTFDS, 0, std::ptr::null_mut(), 0) };
        if needed <= 0 {
            return 0;
        }
        let cap = (needed as usize / std::mem::size_of::<ProcFdInfo>()) + 32;
        let mut fds = vec![
            ProcFdInfo {
                proc_fd: 0,
                proc_fdtype: 0,
            };
            cap
        ];
        let bytes = unsafe {
            proc_pidinfo(
                pid,
                PROC_PIDLISTFDS,
                0,
                fds.as_mut_ptr().cast::<libc::c_void>(),
                (fds.len() * std::mem::size_of::<ProcFdInfo>()) as libc::c_int,
            )
        };
        if bytes <= 0 {
            return 0;
        }
        let count = (bytes as usize) / std::mem::size_of::<ProcFdInfo>();

        let mut pinned = 0usize;
        for entry in &fds[..count] {
            if entry.proc_fdtype != PROX_FDTYPE_SOCKET {
                continue;
            }
            let fd = entry.proc_fd;

            let mut so_type: libc::c_int = 0;
            let mut type_len = std::mem::size_of::<libc::c_int>() as libc::socklen_t;
            let trc = unsafe {
                libc::getsockopt(
                    fd,
                    libc::SOL_SOCKET,
                    libc::SO_TYPE,
                    (&mut so_type as *mut libc::c_int).cast::<libc::c_void>(),
                    &mut type_len,
                )
            };
            if trc != 0 || so_type != libc::SOCK_DGRAM {
                continue;
            }

            let mut storage: libc::sockaddr_storage = unsafe { std::mem::zeroed() };
            let mut slen = std::mem::size_of::<libc::sockaddr_storage>() as libc::socklen_t;
            let nrc = unsafe {
                libc::getsockname(
                    fd,
                    (&mut storage as *mut libc::sockaddr_storage).cast::<libc::sockaddr>(),
                    &mut slen,
                )
            };
            if nrc != 0 || i32::from(storage.ss_family) != libc::AF_INET {
                continue;
            }
            let sin = unsafe { &*((&storage as *const libc::sockaddr_storage).cast::<libc::sockaddr_in>()) };
            let ip = Ipv4Addr::from(u32::from_be(sin.sin_addr.s_addr));
            let port = u16::from_be(sin.sin_port);

            if let Some(&if_index) = target_ifaces.get(&(ip, port)) {
                let rc = unsafe {
                    libc::setsockopt(
                        fd,
                        libc::IPPROTO_IP,
                        IP_BOUND_IF,
                        (&if_index as *const u32).cast::<libc::c_void>(),
                        std::mem::size_of::<u32>() as libc::socklen_t,
                    )
                };
                if rc == 0 {
                    pinned += 1;
                }
            }
        }
        let _ = std::marker::PhantomData::<fn(&std::net::UdpSocket) -> i32>;
        pinned
    }

    pub(crate) fn detect_local_ipv4_mtu(plan: Option<&PhysicalBypassPlan>) -> Option<u16> {
        let mut ifap: *mut libc::ifaddrs = std::ptr::null_mut();
        if unsafe { libc::getifaddrs(&mut ifap) } != 0 || ifap.is_null() {
            return None;
        }
        let mut link_mtus: HashMap<String, u16> = HashMap::new();
        let mut active_v4_ifaces: Vec<String> = Vec::new();
        unsafe {
            let mut cur = ifap;
            while !cur.is_null() {
                let ifa = &*cur;
                cur = ifa.ifa_next;
                let flags = ifa.ifa_flags as i32;
                if (flags & libc::IFF_UP) == 0
                    || (flags & libc::IFF_RUNNING) == 0
                    || (flags & libc::IFF_LOOPBACK) != 0
                {
                    continue;
                }
                if ifa.ifa_addr.is_null() || ifa.ifa_name.is_null() {
                    continue;
                }
                let Ok(name) = CStr::from_ptr(ifa.ifa_name).to_str() else {
                    continue;
                };
                if is_virtual_iface_name(name) {
                    continue;
                }
                let family = i32::from((*ifa.ifa_addr).sa_family);
                if family == libc::AF_LINK && !ifa.ifa_data.is_null() {
                    let data = &*(ifa.ifa_data.cast::<libc::if_data>());
                    let mtu = data.ifi_mtu;
                    if (576..=65535).contains(&mtu) {
                        link_mtus.insert(name.to_string(), mtu as u16);
                    }
                } else if family == libc::AF_INET {
                    let sin = &*(ifa.ifa_addr.cast::<libc::sockaddr_in>());
                    let ip = Ipv4Addr::from(u32::from_be(sin.sin_addr.s_addr));
                    if !is_fake_ip_v4(ip)
                        && !ip.is_loopback()
                        && !ip.is_link_local()
                        && !ip.is_unspecified()
                        && !is_cgnat_v4(ip)
                        && !active_v4_ifaces.iter().any(|n| n == name)
                    {
                        active_v4_ifaces.push(name.to_string());
                    }
                }
            }
            libc::freeifaddrs(ifap);
        }
        if let Some(p) = plan {
            if let Some(&mtu) = link_mtus.get(&p.primary.name) {
                return Some(mtu);
            }
        }
        active_v4_ifaces.sort_by(|a, b| iface_sort_key(a).cmp(&iface_sort_key(b)));
        for name in active_v4_ifaces {
            if let Some(&mtu) = link_mtus.get(&name) {
                return Some(mtu);
            }
        }
        None
    }

    #[cfg(test)]
    pub(super) fn get_bound_if_for_socket(sock: &std::net::UdpSocket) -> u32 {
        let mut idx: u32 = 0;
        let mut len = std::mem::size_of::<u32>() as libc::socklen_t;
        let rc = unsafe {
            libc::getsockopt(
                sock.as_raw_fd(),
                libc::IPPROTO_IP,
                IP_BOUND_IF,
                (&mut idx as *mut u32).cast::<libc::c_void>(),
                &mut len,
            )
        };
        if rc == 0 {
            idx
        } else {
            0
        }
    }
}

#[cfg(target_os = "macos")]
pub(crate) use macos::{detect_fake_ip_tun_plan, detect_local_ipv4_mtu, pin_bound_udp_sockets};

#[cfg(target_os = "linux")]
mod linux_ifaces {
    use std::ffi::{c_char, c_int, c_void, CStr};
    use std::net::{IpAddr, Ipv4Addr, Ipv6Addr};

    const AF_INET: u16 = 2;
    const AF_INET6: u16 = 10;
    const IFF_UP: u32 = 0x1;
    const IFF_RUNNING: u32 = 0x40;

    #[repr(C)]
    struct SockAddr {
        sa_family: u16,
        sa_data: [u8; 14],
    }

    #[repr(C)]
    struct SockAddrIn {
        sin_family: u16,
        sin_port: u16,
        sin_addr: [u8; 4],
        sin_zero: [u8; 8],
    }

    #[repr(C)]
    struct SockAddrIn6 {
        sin6_family: u16,
        sin6_port: u16,
        sin6_flowinfo: u32,
        sin6_addr: [u8; 16],
        sin6_scope_id: u32,
    }

    #[repr(C)]
    struct IfAddrs {
        ifa_next: *mut IfAddrs,
        ifa_name: *mut c_char,
        ifa_flags: u32,
        ifa_addr: *mut SockAddr,
        ifa_netmask: *mut SockAddr,
        ifa_ifu: *mut c_void,
        ifa_data: *mut c_void,
    }

    extern "C" {
        fn getifaddrs(ifap: *mut *mut IfAddrs) -> c_int;
        fn freeifaddrs(ifa: *mut IfAddrs);
    }

    pub(super) fn enumerate_iface_ips() -> Vec<(String, IpAddr)> {
        let mut out = Vec::new();
        let mut ifap: *mut IfAddrs = std::ptr::null_mut();
        if unsafe { getifaddrs(&mut ifap) } != 0 || ifap.is_null() {
            return out;
        }
        unsafe {
            let mut cur = ifap;
            while !cur.is_null() {
                let ifa = &*cur;
                cur = ifa.ifa_next;
                if (ifa.ifa_flags & IFF_UP) == 0 || (ifa.ifa_flags & IFF_RUNNING) == 0 {
                    continue;
                }
                if ifa.ifa_name.is_null() || ifa.ifa_addr.is_null() {
                    continue;
                }
                let Ok(name) = CStr::from_ptr(ifa.ifa_name).to_str() else {
                    continue;
                };
                match (*ifa.ifa_addr).sa_family {
                    AF_INET => {
                        let sa = &*(ifa.ifa_addr.cast::<SockAddrIn>());
                        out.push((name.to_string(), IpAddr::V4(Ipv4Addr::from(sa.sin_addr))));
                    }
                    AF_INET6 => {
                        let sa6 = &*(ifa.ifa_addr.cast::<SockAddrIn6>());
                        out.push((name.to_string(), IpAddr::V6(Ipv6Addr::from(sa6.sin6_addr))));
                    }
                    _ => {}
                }
            }
            freeifaddrs(ifap);
        }
        out
    }
}

#[cfg(target_os = "linux")]
pub(crate) fn filter_direct_addrs(addrs: &[SocketAddr]) -> Vec<SocketAddr> {
    let ifaces = linux_ifaces::enumerate_iface_ips();
    let filtered = filter_direct_addrs_with_ifaces(addrs, &ifaces);
    if !filtered.is_empty() {
        return filtered;
    }
    // Keep loopback-only fallback when running in an offline test container with no non-lo NICs.
    addrs.iter().copied().filter(|sa| sa.ip().is_loopback()).collect()
}

#[cfg(not(target_os = "linux"))]
pub(crate) fn filter_direct_addrs(addrs: &[SocketAddr]) -> Vec<SocketAddr> {
    addrs.to_vec()
}

#[cfg(target_os = "linux")]
pub(crate) fn detect_local_ipv4_mtu(_plan: Option<&PhysicalBypassPlan>) -> Option<u16> {
    let ifaces = linux_ifaces::enumerate_iface_ips();
    let mut best: Option<u16> = None;
    for (name, ip) in ifaces {
        if ip.is_loopback() || is_virtual_iface_name(&name) {
            continue;
        }
        let Ok(raw) = std::fs::read_to_string(format!("/sys/class/net/{name}/mtu")) else {
            continue;
        };
        if let Ok(mtu) = raw.trim().parse::<u16>() {
            if mtu >= 576 {
                best = Some(match best {
                    Some(prev) => prev.min(mtu),
                    None => mtu,
                });
            }
        }
    }
    best
}

#[cfg(not(any(target_os = "macos", target_os = "linux")))]
pub(crate) fn detect_local_ipv4_mtu(_plan: Option<&PhysicalBypassPlan>) -> Option<u16> {
    None
}

#[cfg(not(target_os = "macos"))]
pub(crate) fn detect_fake_ip_tun_plan() -> Option<PhysicalBypassPlan> {
    None
}

#[cfg(not(target_os = "macos"))]
pub(crate) fn pin_bound_udp_sockets(
    _bound_sockets: &[SocketAddr],
    _plan: &PhysicalBypassPlan,
) -> usize {
    0
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_adaptive_quic_mtu_upper_bound() {
        assert_eq!(adaptive_quic_mtu_upper_bound(None), 1452);
        assert_eq!(adaptive_quic_mtu_upper_bound(Some(1500)), 1452);
        assert_eq!(adaptive_quic_mtu_upper_bound(Some(9000)), 1452);
        assert_eq!(adaptive_quic_mtu_upper_bound(Some(1492)), 1452);
        assert_eq!(adaptive_quic_mtu_upper_bound(Some(1454)), 1426);
        assert_eq!(adaptive_quic_mtu_upper_bound(Some(1420)), 1392);
        assert_eq!(adaptive_quic_mtu_upper_bound(Some(1280)), 1252);
        assert_eq!(adaptive_quic_mtu_upper_bound(Some(1220)), 1200);
        assert_eq!(adaptive_quic_mtu_upper_bound(Some(576)), 1200);
    }

    #[test]
    fn test_is_fake_ip_v4() {
        assert!(is_fake_ip_v4(Ipv4Addr::new(198, 18, 0, 1)));
        assert!(is_fake_ip_v4(Ipv4Addr::new(198, 19, 255, 254)));
        assert!(!is_fake_ip_v4(Ipv4Addr::new(198, 20, 0, 1)));
        assert!(!is_fake_ip_v4(Ipv4Addr::new(192, 168, 1, 1)));
        assert!(!is_fake_ip_v4(Ipv4Addr::new(120, 230, 136, 30)));
    }

    #[test]
    fn test_linux_virtual_nic_filtering_in_direct_addrs() {
        for vnic in [
            "docker0", "br-0123abcd", "veth1a2b3c", "virbr0", "zt0", "tailscale0",
            "wg0", "cni0", "flannel.1", "podman0", "tun0", "tap0", "lo", "utun3",
        ] {
            assert!(is_virtual_iface_name(vnic), "expected {vnic} to be filtered as virtual NIC");
        }
        for pnic in ["eth0", "enp3s0", "eno1", "wlan0", "wlp2s0", "en0"] {
            assert!(!is_virtual_iface_name(pnic), "expected {pnic} to be kept as physical NIC");
        }

        let ifaces = vec![
            ("eth0".to_string(), IpAddr::V4(Ipv4Addr::new(192, 168, 1, 50))),
            ("docker0".to_string(), IpAddr::V4(Ipv4Addr::new(172, 17, 0, 1))),
            ("br-88aa".to_string(), IpAddr::V4(Ipv4Addr::new(172, 18, 0, 1))),
            ("veth99".to_string(), IpAddr::V4(Ipv4Addr::new(172, 19, 0, 2))),
            ("virbr0".to_string(), IpAddr::V4(Ipv4Addr::new(192, 168, 122, 1))),
            ("zt0".to_string(), IpAddr::V4(Ipv4Addr::new(10, 147, 20, 5))),
            ("tailscale0".to_string(), IpAddr::V4(Ipv4Addr::new(100, 64, 0, 1))),
            ("wg0".to_string(), IpAddr::V4(Ipv4Addr::new(10, 8, 0, 1))),
            ("cni0".to_string(), IpAddr::V4(Ipv4Addr::new(10, 244, 0, 1))),
            ("flannel.1".to_string(), IpAddr::V4(Ipv4Addr::new(10, 244, 1, 0))),
            ("podman0".to_string(), IpAddr::V4(Ipv4Addr::new(10, 88, 0, 1))),
            ("tun0".to_string(), IpAddr::V4(Ipv4Addr::new(10, 99, 0, 1))),
            ("tap0".to_string(), IpAddr::V4(Ipv4Addr::new(10, 98, 0, 1))),
            ("lo".to_string(), IpAddr::V4(Ipv4Addr::LOCALHOST)),
            ("utun3".to_string(), IpAddr::V4(Ipv4Addr::new(198, 18, 0, 1))),
        ];

        let raw = vec![
            "192.168.1.50:41234".parse().unwrap(),
            "203.0.113.10:41234".parse().unwrap(), // QAD reflexive public IP
            "172.17.0.1:41234".parse().unwrap(),   // docker0
            "172.18.0.1:41234".parse().unwrap(),   // br-
            "172.19.0.2:41234".parse().unwrap(),   // veth
            "192.168.122.1:41234".parse().unwrap(),// virbr0
            "10.147.20.5:41234".parse().unwrap(),  // zt0
            "100.64.0.1:41234".parse().unwrap(),   // tailscale0
            "10.8.0.1:41234".parse().unwrap(),     // wg0
            "10.244.0.1:41234".parse().unwrap(),   // cni0
            "10.244.1.0:41234".parse().unwrap(),   // flannel.1
            "10.88.0.1:41234".parse().unwrap(),    // podman0
            "10.99.0.1:41234".parse().unwrap(),    // tun0
            "10.98.0.1:41234".parse().unwrap(),    // tap0
            "127.0.0.1:41234".parse().unwrap(),    // lo
            "198.18.0.1:41234".parse().unwrap(),   // utun3
        ];

        let filtered = filter_direct_addrs_with_ifaces(&raw, &ifaces);
        assert_eq!(
            filtered,
            vec![
                "192.168.1.50:41234".parse().unwrap(),
                "203.0.113.10:41234".parse().unwrap(),
            ]
        );
    }

    #[cfg(target_os = "macos")]
    #[test]
    fn test_pin_bound_udp_sockets_sets_ip_bound_if() {
        let sock = std::net::UdpSocket::bind("127.0.0.1:0").expect("bind loopback udp");
        let addr = sock.local_addr().expect("local_addr");
        let lo_idx = unsafe { libc::if_nametoindex(c"lo0".as_ptr()) };
        assert!(lo_idx > 0, "lo0 interface index must be non-zero");

        let plan = PhysicalBypassPlan {
            primary: PhysicalIface {
                name: "lo0".to_string(),
                if_index: lo_idx,
                ip: Ipv4Addr::LOCALHOST,
                prefix_len: 8,
            },
            secondary: Vec::new(),
        };

        let pinned = pin_bound_udp_sockets(&[addr], &plan);
        assert_eq!(pinned, 1, "expected exactly 1 UDP socket to be pinned");
        assert_eq!(macos::get_bound_if_for_socket(&sock), lo_idx);
    }
}
