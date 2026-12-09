//! Keeping the link out of tunnels: which local addresses may be offered as
//! direct paths, when relay names must be resolved over DoH, and the MTU of
//! the physical interface.
//!
//! Direct sockets are pinned to the physical interfaces by `ifaces`, and the
//! patched iroh never offers tailnet or proxy addresses as candidates. This
//! module covers what is published to peers and what QUIC is told about MTU.

use std::collections::HashSet;
use std::net::{IpAddr, Ipv4Addr, SocketAddr};

use crate::ifaces::{self, Iface};

fn is_link_local_addr(ip: &IpAddr) -> bool {
    match ip {
        IpAddr::V4(v4) => v4.is_link_local(),
        IpAddr::V6(v6) => (v6.segments()[0] & 0xffc0) == 0xfe80,
    }
}

/// Keeps the addresses that may be published as direct paths: public
/// reflexive addresses and addresses of physical interfaces. Loopback,
/// link-local, tailnet, proxy, and virtual interface addresses are dropped.
pub(crate) fn filter_direct_addrs_with_ifaces(addrs: &[SocketAddr], list: &[Iface]) -> Vec<SocketAddr> {
    let mut physical: HashSet<IpAddr> = HashSet::new();
    let mut virt: HashSet<IpAddr> = HashSet::new();
    for i in list {
        for net in &i.nets {
            if i.physical {
                physical.insert(net.addr());
            } else {
                virt.insert(net.addr());
            }
        }
    }
    addrs
        .iter()
        .copied()
        .filter(|sa| {
            let ip = sa.ip().to_canonical();
            if ip.is_loopback() || ip.is_unspecified() || ip.is_multicast() || is_link_local_addr(&ip) {
                return false;
            }
            if iroh::endpoint::is_excluded_direct_ip(ip) {
                return false;
            }
            !(virt.contains(&ip) && !physical.contains(&ip))
        })
        .collect()
}

pub(crate) fn filter_direct_addrs(addrs: &[SocketAddr]) -> Vec<SocketAddr> {
    filter_direct_addrs_with_ifaces(addrs, &ifaces::list())
}

pub(crate) const QUIC_MIN_MTU: u16 = 1200;
pub(crate) const QUIC_DEFAULT_UPPER_BOUND: u16 = 1452;
const IPV4_UDP_HEADER_BYTES: u16 = 28;

/// Computes an adaptive QUIC DPLPMTUD upper bound (UDP payload size) from the
/// local interface MTU when known: 1500 B or unknown gives 1452 B; smaller
/// links are clamped to `mtu - 28` so probes never exceed the local ceiling,
/// while DPLPMTUD still finds smaller limits further along each path.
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

/// Reports whether a proxy's Fake-IP TUN (198.18.0.0/15) is active. Then
/// relay names are resolved over DoH, because port-53 DNS answers with fake
/// addresses.
pub(crate) fn fake_ip_tun_active() -> bool {
    ifaces::list().iter().any(|i| i.v4.iter().any(|ip| is_fake_ip_v4(*ip)))
}

/// The MTU of the physical interface direct sockets use.
pub(crate) fn detect_local_ipv4_mtu() -> Option<u16> {
    let index = ifaces::primary_physical()?;
    ifaces::list().into_iter().find(|i| i.index == index)?.mtu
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
    }

    fn iface(name: &str, physical: bool, ip: &str) -> Iface {
        let ip: IpAddr = ip.parse().unwrap();
        Iface {
            name: name.into(),
            index: 1,
            v4: match ip {
                IpAddr::V4(v4) => vec![v4],
                _ => vec![],
            },
            nets: vec![ipnet::IpNet::from(ip)],
            physical,
            has_gateway: false,
            mtu: None,
        }
    }

    #[test]
    fn direct_addrs_keep_physical_and_public_only() {
        let list = vec![
            iface("en0", true, "192.168.1.50"),
            iface("docker0", false, "172.17.0.1"),
            iface("utun4", false, "100.64.0.1"),
            iface("utun3", false, "198.18.0.1"),
            iface("wg0", false, "10.8.0.1"),
            iface("lo0", false, "127.0.0.1"),
        ];
        let raw: Vec<SocketAddr> = [
            "192.168.1.50:41234",
            "203.0.113.10:41234",
            "172.17.0.1:41234",
            "100.64.0.1:41234",
            "198.18.0.1:41234",
            "10.8.0.1:41234",
            "127.0.0.1:41234",
            "[fe80::1]:41234",
        ]
        .iter()
        .map(|s| s.parse().unwrap())
        .collect();
        assert_eq!(
            filter_direct_addrs_with_ifaces(&raw, &list),
            vec!["192.168.1.50:41234".parse::<SocketAddr>().unwrap(), "203.0.113.10:41234".parse().unwrap()]
        );
    }
}
