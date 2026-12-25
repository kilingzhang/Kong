//! Fault injection for Kong's in-process mesh tests: loss, blocking, delay, a
//! bottleneck with a queue, and a Tailscale ACL that refuses the sender, per
//! road and destination address. Nothing is installed until a test sets
//! rules; production never does.

use std::collections::{HashMap, HashSet};
use std::net::{IpAddr, SocketAddr};
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::{Arc, Mutex, RwLock};
use std::time::{Duration, Instant};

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
    /// Mean length of a run of lost packets, which then come at random; 0
    /// spreads the loss evenly (every n-th packet).
    pub loss_burst: u32,
    pub blocked: bool,
    pub delay: Duration,
    /// Up to this much more delay per packet, at random. Packets keep their
    /// order, as behind a router whose queue grows and shrinks.
    pub jitter: Duration,
    /// Bottleneck rate in kbit/s, each destination with its own queue; 0 for none.
    pub rate_kbps: u32,
    /// The longest a packet waits in the bottleneck queue; a packet that would
    /// wait longer is dropped. Zero for a queue without limit.
    pub queue: Duration,
    /// A packet passes only on a flow its destination opened: after the
    /// destination sent to the sender. This is what a Tailscale node does
    /// with a packet its ACL refuses. Tailnet road only.
    pub replies_only: bool,
}

impl Default for Rule {
    /// A rule for every direct packet that changes nothing.
    fn default() -> Self {
        Self {
            road: Road::Direct,
            ip: None,
            port: 0,
            loss_permille: 0,
            loss_burst: 0,
            blocked: false,
            delay: Duration::ZERO,
            jitter: Duration::ZERO,
            rate_kbps: 0,
            queue: Duration::ZERO,
            replies_only: false,
        }
    }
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
/// When each destination's bottleneck is next free.
static QUEUES: Mutex<Option<HashMap<SocketAddr, Instant>>> = Mutex::new(None);
/// When the last packet to each destination of a rule with jitter arrives.
static ARRIVALS: Mutex<Option<HashMap<SocketAddr, Instant>>> = Mutex::new(None);
/// The destinations in the middle of a run of lost packets, and since when.
static LOSING: Mutex<Option<HashMap<SocketAddr, Instant>>> = Mutex::new(None);
/// The longest a run of lost packets lasts.
const LONGEST_RUN: Duration = Duration::from_millis(10);
/// State of the random numbers of loss and jitter, the same in every run.
static RANDOM: AtomicU64 = AtomicU64::new(0x9e37_79b9_7f4a_7c15);
/// Every (sender, destination) pair a tailnet packet was sent on while rules
/// are set, which `replies_only` reads as the flows each node opened.
static FLOWS: Mutex<Option<HashSet<(SocketAddr, SocketAddr)>>> = Mutex::new(None);

/// Replaces every rule. An empty list removes fault injection.
pub(crate) fn set(rules: Vec<Rule>) {
    let direct = rules.iter().any(|r| r.road == Road::Direct);
    *RULES.write().unwrap() = rules;
    *QUEUES.lock().unwrap() = None;
    *ARRIVALS.lock().unwrap() = None;
    *LOSING.lock().unwrap() = None;
    *FLOWS.lock().unwrap() = None;
    if direct {
        iroh::endpoint::set_ip_send_filter(Some(Arc::new(|dst: SocketAddr, len: usize| {
            match judge(Road::Direct, dst, len) {
                Verdict::Pass => iroh::endpoint::SendVerdict::Pass,
                Verdict::Drop => iroh::endpoint::SendVerdict::Drop,
                Verdict::Delay(d) => iroh::endpoint::SendVerdict::Delay(d),
            }
        })));
    } else {
        iroh::endpoint::set_ip_send_filter(None);
    }
}

/// Decides one send of `len` bytes. Loss is spread evenly (every n-th
/// packet), so tests see the configured rate without randomness. A bottleneck
/// delays each send by its wait in the destination's queue plus the time the
/// rate takes to carry it, so sends leave in order.
pub(crate) fn judge(road: Road, dst: SocketAddr, len: usize) -> Verdict {
    judge_from(road, None, dst, len)
}

/// Decides one send of `len` bytes from `src`, when the sender knows its own
/// address, and records the flow for `replies_only` rules.
pub(crate) fn judge_from(road: Road, src: Option<SocketAddr>, dst: SocketAddr, len: usize) -> Verdict {
    let mut opened_by_dst = false;
    if let Some(src) = src {
        let mut flows = FLOWS.lock().unwrap();
        let flows = flows.get_or_insert_with(HashSet::new);
        flows.insert((src, dst));
        opened_by_dst = flows.contains(&(dst, src));
    }
    let rules = RULES.read().unwrap();
    let Some(rule) = rules
        .iter()
        .find(|r| {
            r.road == road && r.ip.is_none_or(|ip| ip == dst.ip()) && (r.port == 0 || r.port == dst.port())
        })
    else {
        return Verdict::Pass;
    };
    if rule.blocked || (rule.replies_only && !opened_by_dst) {
        return Verdict::Drop;
    }
    if rule.loss_permille > 0 && rule.loss_burst > 0 {
        // A run of losses ends after each packet with 1 / burst, and starts
        // so often that the configured share is lost on average. What
        // disturbs a road passes within moments, also when few packets come.
        let (loss, burst) = (rule.loss_permille.min(999) as f64 / 1000.0, rule.loss_burst as f64);
        let mut losing = LOSING.lock().unwrap();
        let losing = losing.get_or_insert_with(HashMap::new);
        let now = Instant::now();
        let since = losing.get(&dst).copied().filter(|since| now - *since < LONGEST_RUN);
        let lose = match since {
            Some(_) => random() >= 1.0 / burst,
            None => random() < loss / (burst * (1.0 - loss)),
        };
        if lose {
            losing.insert(dst, since.unwrap_or(now));
            return Verdict::Drop;
        }
        losing.remove(&dst);
    } else if rule.loss_permille > 0 {
        let n = COUNTER.fetch_add(1, Ordering::Relaxed);
        // Drop when this packet crosses a loss boundary.
        let before = (n * rule.loss_permille as u64) / 1000;
        let after = ((n + 1) * rule.loss_permille as u64) / 1000;
        if after > before {
            return Verdict::Drop;
        }
    }
    let mut delay = rule.delay;
    if rule.rate_kbps > 0 {
        let now = Instant::now();
        let carry = Duration::from_secs_f64(len as f64 * 8.0 / (rule.rate_kbps as f64 * 1000.0));
        let mut queues = QUEUES.lock().unwrap();
        let free = queues.get_or_insert_with(HashMap::new).entry(dst).or_insert(now);
        let wait = free.saturating_duration_since(now);
        if !rule.queue.is_zero() && wait > rule.queue {
            return Verdict::Drop;
        }
        *free = now + wait + carry;
        delay += wait + carry;
    }
    if !rule.jitter.is_zero() {
        let now = Instant::now();
        let mut arrivals = ARRIVALS.lock().unwrap();
        let last = arrivals.get_or_insert_with(HashMap::new).entry(dst).or_insert(now);
        *last = (*last).max(now + delay + rule.jitter.mul_f64(random()));
        delay = *last - now;
    }
    if !delay.is_zero() {
        return Verdict::Delay(delay);
    }
    Verdict::Pass
}

/// A random number in 0..1 (splitmix64).
fn random() -> f64 {
    let mut z = RANDOM.fetch_add(0x9e37_79b9_7f4a_7c15, Ordering::Relaxed);
    z = (z ^ (z >> 30)).wrapping_mul(0xbf58_476d_1ce4_e5b9);
    z = (z ^ (z >> 27)).wrapping_mul(0x94d0_49bb_1331_11eb);
    ((z ^ (z >> 31)) >> 11) as f64 / (1u64 << 53) as f64
}

/// Whether any rule exists for a road; a cheap check before `judge`.
pub(crate) fn active(road: Road) -> bool {
    RULES.read().unwrap().iter().any(|r| r.road == road)
}

#[cfg(test)]
mod tests {
    use super::*;

    /// The rules are global, so the tests take turns, also after one failed.
    fn turn() -> std::sync::MutexGuard<'static, ()> {
        static TURN: Mutex<()> = Mutex::new(());
        TURN.lock().unwrap_or_else(|failed| failed.into_inner())
    }

    #[test]
    fn loss_rate_is_exact_and_blocking_drops_all() {
        let _turn = turn();
        let dst: SocketAddr = "127.0.0.1:5000".parse().unwrap();
        let rule = || Rule { road: Road::Tailnet, ..Rule::default() };
        set(vec![Rule { port: 5000, loss_permille: 130, ..rule() }]);
        let dropped = (0..1000).filter(|_| judge(Road::Tailnet, dst, 100) == Verdict::Drop).count();
        assert_eq!(dropped, 130);
        assert_eq!(judge(Road::Tailnet, "127.0.0.1:5001".parse().unwrap(), 100), Verdict::Pass);
        set(vec![Rule { blocked: true, ..rule() }]);
        assert_eq!(judge(Road::Tailnet, dst, 100), Verdict::Drop);
        let ip = Some("127.0.0.2".parse().unwrap());
        set(vec![Rule { ip, blocked: true, ..rule() }]);
        assert_eq!(judge(Road::Tailnet, dst, 100), Verdict::Pass);
        assert_eq!(judge(Road::Tailnet, "127.0.0.2:5000".parse().unwrap(), 100), Verdict::Drop);
        set(Vec::new());
        assert_eq!(judge(Road::Tailnet, dst, 100), Verdict::Pass);
        assert!(!active(Road::Tailnet));
    }

    #[test]
    fn bottleneck_queues_in_order_and_drops_past_its_limit() {
        let _turn = turn();
        let dst: SocketAddr = "127.0.0.1:6000".parse().unwrap();
        // 100 kbit/s carries 1250 bytes in 100 ms; the queue holds 350 ms.
        set(vec![Rule {
            road: Road::Tailnet,
            delay: Duration::from_millis(5),
            rate_kbps: 100,
            queue: Duration::from_millis(350),
            ..Rule::default()
        }]);
        let delays: Vec<Verdict> = (0..5).map(|_| judge(Road::Tailnet, dst, 1250)).collect();
        let ms = |v: &Verdict| match v {
            Verdict::Delay(d) => d.as_millis(),
            other => panic!("expected a delay, got {other:?}"),
        };
        // 5 ms + 100 ms to carry it, then each waits 100 ms more than the last.
        let got: Vec<u128> = delays[..4].iter().map(ms).collect();
        assert!(got.windows(2).all(|w| w[1] >= w[0] + 70), "{got:?}");
        assert!((104..=106).contains(&got[0]), "{got:?}");
        // The fifth would wait about 400 ms, more than the queue holds.
        assert_eq!(delays[4], Verdict::Drop);
        // Another destination has its own queue.
        assert!(matches!(judge(Road::Tailnet, "127.0.0.1:6001".parse().unwrap(), 1250), Verdict::Delay(_)));
        set(Vec::new());
    }

    #[test]
    fn random_loss_comes_in_runs_at_the_configured_rate() {
        let _turn = turn();
        let dst: SocketAddr = "127.0.0.1:6100".parse().unwrap();
        set(vec![Rule { road: Road::Tailnet, loss_permille: 50, loss_burst: 4, ..Rule::default() }]);
        let lost: Vec<bool> = (0..40_000).map(|_| judge(Road::Tailnet, dst, 100) == Verdict::Drop).collect();
        let total = lost.iter().filter(|l| **l).count();
        let runs = lost.windows(2).filter(|w| !w[0] && w[1]).count();
        assert!((1600..2400).contains(&total), "{total} of 40000 lost");
        assert!((3.0..5.0).contains(&(total as f64 / runs as f64)), "{total} lost in {runs} runs");
        set(Vec::new());
    }

    #[test]
    fn jitter_varies_the_delay_and_keeps_the_order() {
        let _turn = turn();
        let dst: SocketAddr = "127.0.0.1:6200".parse().unwrap();
        let (delay, jitter) = (Duration::from_millis(5), Duration::from_millis(20));
        set(vec![Rule { road: Road::Tailnet, delay, jitter, ..Rule::default() }]);
        let delay_to = |dst| {
            let Verdict::Delay(d) = judge(Road::Tailnet, dst, 100) else { panic!("not delayed") };
            assert!(d >= delay && d <= delay + jitter + Duration::from_millis(1), "{d:?}");
            d
        };
        let arrivals: Vec<Instant> = (0..200).map(|_| Instant::now() + delay_to(dst)).collect();
        assert!(arrivals.windows(2).all(|w| w[1] + Duration::from_millis(1) >= w[0]));
        // Each destination keeps its own order, so the first packets to many
        // of them show how much the delay varies.
        let firsts: Vec<Duration> = (0..200u16).map(|i| delay_to(SocketAddr::new(dst.ip(), 6300 + i))).collect();
        assert!(firsts.iter().any(|d| *d < delay + jitter / 4), "{firsts:?}");
        assert!(firsts.iter().any(|d| *d > delay + jitter * 3 / 4), "{firsts:?}");
        set(Vec::new());
    }

    #[test]
    fn replies_only_admits_flows_the_destination_opened() {
        let _turn = turn();
        let a: SocketAddr = "127.0.0.1:7001".parse().unwrap();
        let b: SocketAddr = "127.0.0.1:7002".parse().unwrap();
        // b refuses a, as a Tailscale ACL that lets b reach a but not back.
        set(vec![Rule { road: Road::Tailnet, port: b.port(), replies_only: true, ..Rule::default() }]);
        assert_eq!(judge_from(Road::Tailnet, Some(a), b, 100), Verdict::Drop);
        assert_eq!(judge(Road::Tailnet, b, 100), Verdict::Drop);
        // b opens the flow; a's packets come in as replies.
        assert_eq!(judge_from(Road::Tailnet, Some(b), a, 11), Verdict::Pass);
        assert_eq!(judge_from(Road::Tailnet, Some(a), b, 100), Verdict::Pass);
        // New rules forget the flows.
        set(vec![Rule { road: Road::Tailnet, port: b.port(), replies_only: true, ..Rule::default() }]);
        assert_eq!(judge_from(Road::Tailnet, Some(a), b, 100), Verdict::Drop);
        set(Vec::new());
    }
}
