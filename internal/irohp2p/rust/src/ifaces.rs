//! Physical interfaces, and pinning sockets to them.
//!
//! Direct sockets live on the physical interfaces on every platform, one
//! socket pinned to each, so the link never enters a VPN, a proxy's TUN or
//! the Tailscale interface by accident and reaches devices on every network
//! the computer is on. The tailnet path pins its own socket to the Tailscale
//! interface.

use std::io;
use std::net::{IpAddr, Ipv4Addr};
use std::sync::Mutex;

use ipnet::IpNet;
use iroh::endpoint::DirectInterface;
use netwatch::IpFamily;

/// One network interface with its addresses.
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct Iface {
    pub name: String,
    pub index: u32,
    pub v4: Vec<Ipv4Addr>,
    /// Every address with its prefix length.
    pub nets: Vec<IpNet>,
    pub physical: bool,
    pub has_gateway: bool,
    pub mtu: Option<u16>,
}

/// Reports whether an interface name is a tunnel, bridge, VM or container
/// interface rather than a physical one. Cellular (`pdp_ip`) is physical.
pub(crate) fn is_virtual_name(name: &str) -> bool {
    let lower = name.trim().to_ascii_lowercase();
    if lower.is_empty() {
        return true;
    }
    const PREFIXES: &[&str] = &[
        "docker", "br-", "veth", "virbr", "zt", "tailscale", "wg", "cni", "flannel", "podman",
        "tun", "tap", "lo", "utun", "awdl", "llw", "bridge", "ap", "gif", "stf", "anpi", "ipsec",
        "ppp", "vmnet", "vmenet", "feth", "cali", "cilium", "kube", "wireguard", "vboxnet",
        "vmware", "vethernet", "colima", "orb", "wintun", "meta", "clash", "mihomo", "sing",
        "hyper-v", "virtualbox", "npcap", "bluetooth", "isatap", "teredo",
    ];
    PREFIXES.iter().any(|p| lower.starts_with(p))
        || lower.contains("virtual")
        || lower.contains("tailscale")
        || lower.contains("loopback")
}

fn usable_v4(ip: Ipv4Addr) -> bool {
    !(ip.is_loopback()
        || ip.is_link_local()
        || ip.is_unspecified()
        || iroh::endpoint::is_excluded_direct_ip(IpAddr::V4(ip)))
}

fn sort_key(i: &Iface) -> (u8, u8, u32, String) {
    let n = i.name.as_str();
    let class = if let Some(rest) = n.strip_prefix("en") {
        rest.parse::<u32>().map(|_| 0).unwrap_or(2)
    } else if n.starts_with("pdp_ip") {
        1
    } else {
        2
    };
    let digits: u32 = n
        .trim_start_matches(|c: char| !c.is_ascii_digit())
        .parse()
        .unwrap_or(u32::MAX);
    (u8::from(!i.has_gateway), class, digits, n.to_string())
}

/// Physical interfaces with a usable IPv4 address, best first.
pub(crate) fn physical() -> Vec<Iface> {
    let mut out: Vec<Iface> = list()
        .into_iter()
        .filter(|i| i.physical && i.v4.iter().any(|ip| usable_v4(*ip)))
        .collect();
    out.sort_by_key(sort_key);
    out
}

/// The interface holding `ip`, if any.
pub(crate) fn index_for_ip(ip: IpAddr) -> Option<u32> {
    let ip = ip.to_canonical();
    list()
        .into_iter()
        .find(|i| i.nets.iter().any(|n| n.addr() == ip))
        .map(|i| i.index)
}

fn usable_v6(ip: std::net::Ipv6Addr) -> bool {
    !(ip.is_loopback()
        || ip.is_unspecified()
        || ip.is_multicast()
        || (ip.segments()[0] & 0xffc0) == 0xfe80
        || iroh::endpoint::is_excluded_direct_ip(IpAddr::V6(ip)))
}

/// The physical interfaces among `ifaces` with networks of `family` that
/// direct sockets use: `primary` first, then the others best first, each
/// with its usable networks of that family.
fn direct_list(ifaces: Vec<Iface>, primary: Option<u32>, family: IpFamily) -> Vec<DirectInterface> {
    let mut ifaces: Vec<Iface> = ifaces.into_iter().filter(|i| i.physical).collect();
    ifaces.sort_by_key(sort_key);
    if let Some(pos) = primary.and_then(|p| ifaces.iter().position(|i| i.index == p)) {
        let first = ifaces.remove(pos);
        ifaces.insert(0, first);
    }
    ifaces
        .into_iter()
        .filter_map(|i| {
            let nets: Vec<IpNet> = i
                .nets
                .into_iter()
                .filter(|n| match (n, family) {
                    (IpNet::V4(n), IpFamily::V4) => usable_v4(n.addr()),
                    (IpNet::V6(n), IpFamily::V6) => usable_v6(n.addr()),
                    _ => false,
                })
                .collect();
            (!nets.is_empty()).then_some(DirectInterface { index: i.index, nets })
        })
        .collect()
}

/// The physical interfaces an endpoint's direct sockets use: one socket on
/// each, pinned to it, the transport's own on the one that reaches the
/// internet.
#[derive(Debug)]
pub(crate) struct PhysicalInterfaces;

impl iroh::endpoint::DirectInterfaces for PhysicalInterfaces {
    fn list(&self, family: IpFamily) -> Vec<DirectInterface> {
        direct_list(list(), primary_physical(), family)
    }

    fn pin(&self, socket: netwatch::SocketRef<'_>, family: IpFamily, index: u32) -> io::Result<()> {
        let sock = socket2::SockRef::from(&socket);
        let res = match family {
            IpFamily::V4 => pin_v4(&sock, index),
            IpFamily::V6 => pin_v6(&sock, index),
        };
        // A socket that cannot be pinned still works; it only loses the
        // guarantee, which the journal's path data shows.
        let _ = res;
        Ok(())
    }
}

/// The physical interface direct sockets are pinned to, remembered across
/// binds so the egress probe runs only when the candidates change.
static PRIMARY: Mutex<Option<(Vec<u32>, u32)>> = Mutex::new(None);

/// Picks the physical interface for direct sockets. With more than one, the
/// first that reaches the internet when pinned wins.
pub(crate) fn primary_physical() -> Option<u32> {
    let cands = physical();
    let indexes: Vec<u32> = cands.iter().map(|i| i.index).collect();
    match cands.len() {
        0 => return None,
        1 => return Some(cands[0].index),
        _ => {}
    }
    if let Some((prev, chosen)) = PRIMARY.lock().unwrap().as_ref() {
        if *prev == indexes {
            return Some(*chosen);
        }
    }
    let chosen = cands
        .iter()
        .find(|i| probe_egress(i.index))
        .unwrap_or(&cands[0])
        .index;
    *PRIMARY.lock().unwrap() = Some((indexes, chosen));
    Some(chosen)
}

/// Whether a TCP connection pinned to `index` reaches a public address.
fn probe_egress(index: u32) -> bool {
    use socket2::{Domain, Protocol, SockAddr, Socket, Type};
    use std::time::Duration;
    for target in ["223.5.5.5:443", "1.1.1.1:443"] {
        let Ok(sock) = Socket::new(Domain::IPV4, Type::STREAM, Some(Protocol::TCP)) else {
            continue;
        };
        if pin_v4(&sock, index).is_err() {
            continue;
        }
        let addr: std::net::SocketAddr = target.parse().unwrap();
        if sock
            .connect_timeout(&SockAddr::from(addr), Duration::from_millis(350))
            .is_ok()
        {
            return true;
        }
    }
    false
}

/// Pins an IPv4 socket's traffic to the interface `index`.
pub(crate) fn pin_v4(sock: &socket2::Socket, index: u32) -> io::Result<()> {
    platform::pin(sock, index, false)
}

/// Pins an IPv6 socket's traffic to the interface `index`.
pub(crate) fn pin_v6(sock: &socket2::Socket, index: u32) -> io::Result<()> {
    platform::pin(sock, index, true)
}

/// Lists the interfaces that are up.
pub(crate) fn list() -> Vec<Iface> {
    platform::list()
}

#[cfg(unix)]
mod platform {
    use super::{is_virtual_name, Iface};
    use ipnet::IpNet;
    use std::collections::HashMap;
    use std::ffi::CStr;
    use std::io;
    use std::net::{IpAddr, Ipv4Addr, Ipv6Addr};

    /// The prefix length of the netmask at `mask`, of the address family
    /// `family`; a host prefix when there is none.
    unsafe fn prefix_len(mask: *const libc::sockaddr, family: i32) -> u8 {
        let full = if family == libc::AF_INET { 32 } else { 128 };
        if mask.is_null() || i32::from((*mask).sa_family) != family {
            return full;
        }
        let ones = if family == libc::AF_INET {
            u32::from_be((*mask.cast::<libc::sockaddr_in>()).sin_addr.s_addr).leading_ones()
        } else {
            u128::from_be_bytes((*mask.cast::<libc::sockaddr_in6>()).sin6_addr.s6_addr).leading_ones()
        };
        ones as u8
    }

    pub(super) fn list() -> Vec<Iface> {
        let mut ifap: *mut libc::ifaddrs = std::ptr::null_mut();
        if unsafe { libc::getifaddrs(&mut ifap) } != 0 || ifap.is_null() {
            return Vec::new();
        }
        let mut by_name: HashMap<String, Iface> = HashMap::new();
        #[allow(unused_mut)]
        let mut mtus: HashMap<String, u16> = HashMap::new();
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
                let Ok(name) = CStr::from_ptr(ifa.ifa_name).to_str() else {
                    continue;
                };
                let family = i32::from((*ifa.ifa_addr).sa_family);
                #[cfg(any(target_os = "macos", target_os = "ios"))]
                if family == libc::AF_LINK && !ifa.ifa_data.is_null() {
                    let data = &*(ifa.ifa_data.cast::<libc::if_data>());
                    if (576..=65535).contains(&data.ifi_mtu) {
                        mtus.insert(name.to_string(), data.ifi_mtu as u16);
                    }
                    continue;
                }
                let ip = match family {
                    libc::AF_INET => {
                        let sin = &*(ifa.ifa_addr.cast::<libc::sockaddr_in>());
                        IpAddr::V4(Ipv4Addr::from(u32::from_be(sin.sin_addr.s_addr)))
                    }
                    libc::AF_INET6 => {
                        let sin6 = &*(ifa.ifa_addr.cast::<libc::sockaddr_in6>());
                        IpAddr::V6(Ipv6Addr::from(sin6.sin6_addr.s6_addr))
                    }
                    _ => continue,
                };
                let Ok(net) = IpNet::new(ip, prefix_len(ifa.ifa_netmask, family)) else {
                    continue;
                };
                let entry = by_name.entry(name.to_string()).or_insert_with(|| Iface {
                    name: name.to_string(),
                    index: libc::if_nametoindex(ifa.ifa_name),
                    v4: Vec::new(),
                    nets: Vec::new(),
                    physical: (flags & libc::IFF_LOOPBACK) == 0
                        && (flags & libc::IFF_POINTOPOINT) == 0
                        && !is_virtual_name(name)
                        || name.starts_with("pdp_ip"),
                    has_gateway: false,
                    mtu: None,
                });
                if let IpAddr::V4(v4) = ip {
                    entry.v4.push(v4);
                }
                entry.nets.push(net);
            }
            libc::freeifaddrs(ifap);
        }
        by_name
            .into_values()
            .filter(|i| i.index != 0)
            .map(|mut i| {
                i.mtu = mtus.get(&i.name).copied().or_else(|| sys_mtu(&i.name));
                i
            })
            .collect()
    }

    #[cfg(any(target_os = "linux", target_os = "android"))]
    fn sys_mtu(name: &str) -> Option<u16> {
        let raw = std::fs::read_to_string(format!("/sys/class/net/{name}/mtu")).ok()?;
        raw.trim().parse::<u16>().ok().filter(|m| *m >= 576)
    }

    #[cfg(not(any(target_os = "linux", target_os = "android")))]
    fn sys_mtu(_name: &str) -> Option<u16> {
        None
    }

    #[cfg(any(target_os = "macos", target_os = "ios"))]
    pub(super) fn pin(sock: &socket2::Socket, index: u32, v6: bool) -> io::Result<()> {
        let idx = std::num::NonZeroU32::new(index);
        if v6 {
            sock.bind_device_by_index_v6(idx)
        } else {
            sock.bind_device_by_index_v4(idx)
        }
    }

    #[cfg(any(target_os = "linux", target_os = "android"))]
    pub(super) fn pin(sock: &socket2::Socket, index: u32, _v6: bool) -> io::Result<()> {
        let mut buf = [0u8; libc::IF_NAMESIZE];
        let p = unsafe { libc::if_indextoname(index, buf.as_mut_ptr().cast()) };
        if p.is_null() {
            return Err(io::Error::last_os_error());
        }
        let name = unsafe { CStr::from_ptr(p) }.to_bytes();
        sock.bind_device(Some(name))
    }

    #[cfg(not(any(target_os = "macos", target_os = "ios", target_os = "linux", target_os = "android")))]
    pub(super) fn pin(_sock: &socket2::Socket, _index: u32, _v6: bool) -> io::Result<()> {
        Ok(())
    }
}

#[cfg(windows)]
mod platform {
    use super::{is_virtual_name, Iface};
    use ipnet::IpNet;
    use std::io;
    use std::net::{IpAddr, Ipv4Addr, Ipv6Addr};
    use std::os::windows::io::AsRawSocket;
    use windows_sys::Win32::NetworkManagement::IpHelper::{
        GetAdaptersAddresses, GAA_FLAG_INCLUDE_GATEWAYS, GAA_FLAG_SKIP_ANYCAST,
        GAA_FLAG_SKIP_DNS_SERVER, GAA_FLAG_SKIP_MULTICAST, IP_ADAPTER_ADDRESSES_LH,
    };
    use windows_sys::Win32::Networking::WinSock::{
        setsockopt, AF_INET, AF_INET6, AF_UNSPEC, IPPROTO_IP, IPPROTO_IPV6, SOCKADDR_IN,
        SOCKADDR_IN6, SOCKET,
    };

    const IP_UNICAST_IF: i32 = 31;
    const IPV6_UNICAST_IF: i32 = 31;
    const IF_TYPE_ETHERNET_CSMACD: u32 = 6;
    const IF_TYPE_IEEE80211: u32 = 71;
    const IF_TYPE_WWANPP: u32 = 243;
    const IF_TYPE_WWANPP2: u32 = 244;
    const IF_OPER_STATUS_UP: i32 = 1;

    fn wide(p: *const u16) -> String {
        if p.is_null() {
            return String::new();
        }
        let mut len = 0usize;
        unsafe {
            while *p.add(len) != 0 {
                len += 1;
            }
            String::from_utf16_lossy(std::slice::from_raw_parts(p, len))
        }
    }

    pub(super) fn list() -> Vec<Iface> {
        let flags = GAA_FLAG_SKIP_ANYCAST
            | GAA_FLAG_SKIP_MULTICAST
            | GAA_FLAG_SKIP_DNS_SERVER
            | GAA_FLAG_INCLUDE_GATEWAYS;
        let mut size: u32 = 16 * 1024;
        let mut buf: Vec<u8> = Vec::new();
        for _ in 0..4 {
            buf.resize(size as usize, 0);
            let rc = unsafe {
                GetAdaptersAddresses(
                    AF_UNSPEC as u32,
                    flags,
                    std::ptr::null(),
                    buf.as_mut_ptr().cast::<IP_ADAPTER_ADDRESSES_LH>(),
                    &mut size,
                )
            };
            if rc == 0 {
                break;
            }
            if rc != 111 {
                // ERROR_BUFFER_OVERFLOW is 111; anything else is a failure.
                return Vec::new();
            }
        }
        let mut out = Vec::new();
        let mut cur = buf.as_ptr().cast::<IP_ADAPTER_ADDRESSES_LH>();
        unsafe {
            while !cur.is_null() {
                let a = &*cur;
                cur = a.Next;
                if a.OperStatus != IF_OPER_STATUS_UP {
                    continue;
                }
                let name = wide(a.FriendlyName);
                let desc = wide(a.Description);
                let mut iface = Iface {
                    name: name.clone(),
                    index: a.Anonymous1.Anonymous.IfIndex,
                    v4: Vec::new(),
                    nets: Vec::new(),
                    physical: matches!(
                        a.IfType,
                        IF_TYPE_ETHERNET_CSMACD | IF_TYPE_IEEE80211 | IF_TYPE_WWANPP | IF_TYPE_WWANPP2
                    ) && !is_virtual_name(&name)
                        && !is_virtual_name(&desc),
                    has_gateway: !a.FirstGatewayAddress.is_null(),
                    mtu: u16::try_from(a.Mtu).ok().filter(|m| *m >= 576),
                };
                let mut ua = a.FirstUnicastAddress;
                while !ua.is_null() {
                    let u = &*ua;
                    ua = u.Next;
                    let sa = u.Address.lpSockaddr;
                    if sa.is_null() {
                        continue;
                    }
                    let ip = match (*sa).sa_family {
                        AF_INET => {
                            let sin = &*(sa.cast::<SOCKADDR_IN>());
                            let ip = Ipv4Addr::from(u32::from_be(sin.sin_addr.S_un.S_addr));
                            iface.v4.push(ip);
                            IpAddr::V4(ip)
                        }
                        AF_INET6 => {
                            let sin6 = &*(sa.cast::<SOCKADDR_IN6>());
                            IpAddr::V6(Ipv6Addr::from(sin6.sin6_addr.u.Byte))
                        }
                        _ => continue,
                    };
                    let full = if ip.is_ipv4() { 32 } else { 128 };
                    let prefix = if u.OnLinkPrefixLength <= full { u.OnLinkPrefixLength } else { full };
                    if let Ok(net) = IpNet::new(ip, prefix) {
                        iface.nets.push(net);
                    }
                }
                out.push(iface);
            }
        }
        out
    }

    pub(super) fn pin(sock: &socket2::Socket, index: u32, v6: bool) -> io::Result<()> {
        let raw = sock.as_raw_socket() as SOCKET;
        // IPv4 takes the index in network byte order, IPv6 in host order.
        let (level, opt, val) = if v6 {
            (IPPROTO_IPV6, IPV6_UNICAST_IF, index)
        } else {
            (IPPROTO_IP, IP_UNICAST_IF, index.to_be())
        };
        let rc = unsafe {
            setsockopt(
                raw,
                level,
                opt,
                (&val as *const u32).cast::<u8>(),
                std::mem::size_of::<u32>() as i32,
            )
        };
        if rc == 0 {
            Ok(())
        } else {
            Err(io::Error::last_os_error())
        }
    }
}

#[cfg(not(any(unix, windows)))]
mod platform {
    use super::Iface;
    use std::io;
    pub(super) fn list() -> Vec<Iface> {
        Vec::new()
    }
    pub(super) fn pin(_sock: &socket2::Socket, _index: u32, _v6: bool) -> io::Result<()> {
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn iface(name: &str, index: u32, physical: bool, nets: &[&str]) -> Iface {
        let nets: Vec<IpNet> = nets.iter().map(|n| n.parse().unwrap()).collect();
        Iface {
            name: name.into(),
            index,
            v4: nets
                .iter()
                .filter_map(|n| match n {
                    IpNet::V4(v4) => Some(v4.addr()),
                    IpNet::V6(_) => None,
                })
                .collect(),
            nets,
            physical,
            has_gateway: true,
            mtu: None,
        }
    }

    #[test]
    fn direct_interfaces_put_the_internet_one_first() {
        // dev: wired on one home network, Wi-Fi on another, a proxy TUN and
        // Tailscale beside them.
        let all = vec![
            iface("en0", 4, true, &["192.168.199.179/24", "fe80::1/64", "240e:1::5/64"]),
            iface("en1", 9, true, &["192.168.31.241/24", "169.254.3.3/16"]),
            iface("utun4", 20, false, &["198.18.0.1/16"]),
            iface("utun7", 21, false, &["100.101.102.103/32"]),
            iface("lo0", 1, false, &["127.0.0.1/8"]),
        ];
        let v4 = direct_list(all.clone(), Some(9), IpFamily::V4);
        assert_eq!(
            v4,
            vec![
                DirectInterface { index: 9, nets: vec!["192.168.31.241/24".parse().unwrap()] },
                DirectInterface { index: 4, nets: vec!["192.168.199.179/24".parse().unwrap()] },
            ]
        );
        let v4 = direct_list(all.clone(), Some(4), IpFamily::V4);
        assert_eq!(v4.iter().map(|i| i.index).collect::<Vec<_>>(), vec![4, 9]);
        // IPv6 only where the interface has a routable address.
        let v6 = direct_list(all, Some(9), IpFamily::V6);
        assert_eq!(v6, vec![DirectInterface { index: 4, nets: vec!["240e:1::5/64".parse().unwrap()] }]);
    }

    fn direct(index: u32, nets: &[&str]) -> DirectInterface {
        DirectInterface { index, nets: nets.iter().map(|n| n.parse().unwrap()).collect() }
    }

    fn ip(s: &str) -> IpAddr {
        s.parse().unwrap()
    }

    #[test]
    fn packets_leave_on_the_interface_of_their_network() {
        use iroh::endpoint::interface_for;
        // Wired reaches the internet; Wi-Fi is on another home network.
        let dev = [direct(4, &["192.168.199.179/24"]), direct(9, &["192.168.31.241/24"])];
        // New flows go where the destination lives, the internet out the first.
        assert_eq!(interface_for(&dev, None, ip("192.168.31.179")), 1);
        assert_eq!(interface_for(&dev, None, ip("192.168.199.169")), 0);
        assert_eq!(interface_for(&dev, None, ip("1.1.1.1")), 0);
        assert_eq!(interface_for(&dev, None, ip("::ffff:192.168.31.179")), 1);
        // A reply leaves from the interface it was addressed to.
        assert_eq!(interface_for(&dev, Some(ip("192.168.31.241")), ip("192.168.31.179")), 1);
        assert_eq!(interface_for(&dev, Some(ip("192.168.199.179")), ip("203.0.113.56")), 0);
        // An address no interface holds goes out the first.
        assert_eq!(interface_for(&dev, Some(ip("10.0.0.5")), ip("192.168.31.179")), 0);
        assert_eq!(interface_for(&[], None, ip("192.168.31.179")), 0);

        // Wired and Wi-Fi on one home network: the first keeps the traffic,
        // a narrower network wins.
        let shared = [
            direct(4, &["192.168.1.10/24"]),
            direct(9, &["192.168.1.11/24"]),
            direct(12, &["192.168.1.12/25"]),
        ];
        assert_eq!(interface_for(&shared, None, ip("192.168.1.200")), 0);
        assert_eq!(interface_for(&shared, None, ip("192.168.1.20")), 2);
        assert_eq!(interface_for(&shared, Some(ip("192.168.1.11")), ip("192.168.1.200")), 1);
    }

    /// Two interfaces for an endpoint: the transport's own socket holds no
    /// network, a second socket holds loopback.
    #[derive(Debug)]
    struct LoopbackOnSecondSocket;

    impl iroh::endpoint::DirectInterfaces for LoopbackOnSecondSocket {
        fn list(&self, family: IpFamily) -> Vec<DirectInterface> {
            match family {
                IpFamily::V4 => vec![direct(1001, &[]), direct(1002, &["127.0.0.1/8"])],
                IpFamily::V6 => Vec::new(),
            }
        }

        fn pin(&self, _: netwatch::SocketRef<'_>, _: IpFamily, _: u32) -> io::Result<()> {
            Ok(())
        }
    }

    fn ip_paths(conn: &iroh::endpoint::Connection) -> Vec<std::net::SocketAddr> {
        conn.paths()
            .iter()
            .filter_map(|p| match p.remote_addr() {
                iroh::TransportAddr::Ip(sa) => Some(*sa),
                _ => None,
            })
            .collect()
    }

    #[test]
    fn a_second_interface_socket_carries_its_network() {
        use iroh::endpoint::presets;
        use iroh::{Endpoint, EndpointAddr, RelayMode};
        use std::sync::Arc;
        use std::time::Duration;
        const ALPN: &[u8] = b"kong/ifaces-test";

        let rt = crate::tokio_rt().unwrap();
        rt.block_on(async {
            tokio::time::timeout(Duration::from_secs(20), async {
                let a = Endpoint::builder(presets::Minimal)
                    .relay_mode(RelayMode::Disabled)
                    .alpns(vec![ALPN.to_vec()])
                    .direct_interfaces(Arc::new(LoopbackOnSecondSocket))
                    .bind()
                    .await
                    .unwrap();
                let b = Endpoint::builder(presets::Minimal)
                    .relay_mode(RelayMode::Disabled)
                    .alpns(vec![ALPN.to_vec()])
                    .bind()
                    .await
                    .unwrap();

                // A offers loopback with its second socket's port only.
                let a_addr = loop {
                    let ips: Vec<_> = a.addr().ip_addrs().copied().collect();
                    if !ips.is_empty() {
                        assert_eq!(ips.len(), 1, "{ips:?}");
                        break ips[0];
                    }
                    tokio::time::sleep(Duration::from_millis(50)).await;
                };
                assert_eq!(a_addr.ip(), ip("127.0.0.1"));
                let b_port = loop {
                    if let Some(sa) = b.addr().ip_addrs().find(|sa| sa.is_ipv4()) {
                        break sa.port();
                    }
                    tokio::time::sleep(Duration::from_millis(50)).await;
                };
                let b_addr = std::net::SocketAddr::new(ip("127.0.0.1"), b_port);

                // B dials A: A reads the second socket and answers from it,
                // so B only ever hears A at that address.
                let a_accept = a.clone();
                let echo = tokio::spawn(async move {
                    let conn = a_accept.accept().await.unwrap().await.unwrap();
                    let (mut send, mut recv) = conn.accept_bi().await.unwrap();
                    let got = recv.read_to_end(64).await.unwrap();
                    send.write_all(&got).await.unwrap();
                    send.finish().unwrap();
                    conn.closed().await;
                });
                let conn = b
                    .connect(EndpointAddr::new(a.id()).with_ip_addr(a_addr), ALPN)
                    .await
                    .unwrap();
                let (mut send, mut recv) = conn.open_bi().await.unwrap();
                send.write_all(b"ping").await.unwrap();
                send.finish().unwrap();
                assert_eq!(recv.read_to_end(64).await.unwrap(), b"ping");
                let paths = ip_paths(&conn);
                assert!(!paths.is_empty() && paths.iter().all(|p| *p == a_addr), "{paths:?}");
                conn.close(0u32.into(), b"done");
                let _ = echo.await;

                // A dials B on loopback: the packets leave on A's second
                // socket, so B hears A at the address A offers.
                let b_accept = b.clone();
                let heard = tokio::spawn(async move {
                    let conn = b_accept.accept().await.unwrap().await.unwrap();
                    let (_send, mut recv) = conn.accept_bi().await.unwrap();
                    let _ = recv.read_to_end(64).await;
                    let paths = ip_paths(&conn);
                    conn.close(0u32.into(), b"done");
                    paths
                });
                let conn = a
                    .connect(EndpointAddr::new(b.id()).with_ip_addr(b_addr), ALPN)
                    .await
                    .unwrap();
                let (mut send, _recv) = conn.open_bi().await.unwrap();
                send.write_all(b"hello").await.unwrap();
                send.finish().unwrap();
                let paths = heard.await.unwrap();
                assert!(!paths.is_empty() && paths.iter().all(|p| *p == a_addr), "{paths:?}");
                a.close().await;
                b.close().await;
            })
            .await
            .expect("timed out");
        });
    }

    #[test]
    fn listed_interfaces_carry_their_prefixes() {
        let all = list();
        let lo = all
            .iter()
            .find(|i| i.nets.iter().any(|n| n.addr().is_loopback() && n.addr().is_ipv4()))
            .expect("no IPv4 loopback");
        let net = lo.nets.iter().find(|n| n.addr().is_ipv4()).unwrap();
        assert_eq!(net.prefix_len(), 8, "{lo:?}");
    }

    #[test]
    fn virtual_names() {
        for n in ["utun3", "Tailscale", "tailscale0", "wg0", "docker0", "vEthernet (WSL)", "Meta", "Wintun Userspace Tunnel", "Hyper-V Virtual Ethernet Adapter", "lo0", "bridge100"] {
            assert!(is_virtual_name(n), "{n}");
        }
        for n in ["en0", "en7", "pdp_ip0", "Wi-Fi", "Ethernet", "eth0", "wlan0"] {
            assert!(!is_virtual_name(n), "{n}");
        }
    }
}
