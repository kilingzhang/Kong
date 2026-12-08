//! Fault injection for Kong's in-process mesh tests: loss, blocking and delay
//! per road and destination address. Nothing is installed until a test sets
//! rules; production never does.

use std::net::{IpAddr, SocketAddr};
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::{Arc, RwLock};
use std::time::Duration;

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum Road {
    Direct,
    Tailnet,
}

#[derive(Debug, Clone, PartialEq)]
pub(crate) struct Rule {
    pub road: Road,
    /// Destination IP the rule applies to; None applies to every IP.
    pub ip: Option<IpAddr>,
    /// Destination port the rule applies to; 0 applies to every port.
    pub port: u16,
    pub loss_permille: u32,
    pub blocked: bool,
    pub delay: Duration,
}

/// What happens to one packet.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum Verdict {
    Pass,
    Drop,
    Delay(Duration),
}

static RULES: RwLock<Vec<Rule>> = RwLock::new(Vec::new());
static COUNTER: AtomicU64 = AtomicU64::new(0);

/// Replaces every rule. An empty list removes fault injection.
pub(crate) fn set(rules: Vec<Rule>) {
    let direct = rules.iter().any(|r| r.road == Road::Direct);
    *RULES.write().unwrap() = rules;
    if direct {
        iroh::endpoint::set_ip_send_filter(Some(Arc::new(|dst: SocketAddr| {
            match judge(Road::Direct, dst) {
                Verdict::Pass => iroh::endpoint::SendVerdict::Pass,
                Verdict::Drop => iroh::endpoint::SendVerdict::Drop,
                Verdict::Delay(d) => iroh::endpoint::SendVerdict::Delay(d),
            }
        })));
    } else {
        iroh::endpoint::set_ip_send_filter(None);
    }
}

/// Decides one packet. Loss is spread evenly (every n-th packet), so tests
/// see the configured rate without randomness.
pub(crate) fn judge(road: Road, dst: SocketAddr) -> Verdict {
    let rules = RULES.read().unwrap();
    let Some(rule) = rules
        .iter()
        .find(|r| {
            r.road == road && r.ip.is_none_or(|ip| ip == dst.ip()) && (r.port == 0 || r.port == dst.port())
        })
    else {
        return Verdict::Pass;
    };
    if rule.blocked {
        return Verdict::Drop;
    }
    if rule.loss_permille > 0 {
        let n = COUNTER.fetch_add(1, Ordering::Relaxed);
        // Drop when this packet crosses a loss boundary.
        let before = (n * rule.loss_permille as u64) / 1000;
        let after = ((n + 1) * rule.loss_permille as u64) / 1000;
        if after > before {
            return Verdict::Drop;
        }
    }
    if !rule.delay.is_zero() {
        return Verdict::Delay(rule.delay);
    }
    Verdict::Pass
}

/// Whether any rule exists for a road; a cheap check before `judge`.
pub(crate) fn active(road: Road) -> bool {
    RULES.read().unwrap().iter().any(|r| r.road == road)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn loss_rate_is_exact_and_blocking_drops_all() {
        let dst: SocketAddr = "127.0.0.1:5000".parse().unwrap();
        set(vec![Rule { road: Road::Tailnet, ip: None, port: 5000, loss_permille: 130, blocked: false, delay: Duration::ZERO }]);
        let dropped = (0..1000).filter(|_| judge(Road::Tailnet, dst) == Verdict::Drop).count();
        assert_eq!(dropped, 130);
        assert_eq!(judge(Road::Tailnet, "127.0.0.1:5001".parse().unwrap()), Verdict::Pass);
        set(vec![Rule { road: Road::Tailnet, ip: None, port: 0, loss_permille: 0, blocked: true, delay: Duration::ZERO }]);
        assert_eq!(judge(Road::Tailnet, dst), Verdict::Drop);
        let ip = Some("127.0.0.2".parse().unwrap());
        set(vec![Rule { road: Road::Tailnet, ip, port: 0, loss_permille: 0, blocked: true, delay: Duration::ZERO }]);
        assert_eq!(judge(Road::Tailnet, dst), Verdict::Pass);
        assert_eq!(judge(Road::Tailnet, "127.0.0.2:5000".parse().unwrap()), Verdict::Drop);
        set(Vec::new());
        assert_eq!(judge(Road::Tailnet, dst), Verdict::Pass);
        assert!(!active(Road::Tailnet));
    }
}
