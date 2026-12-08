//! Kong's path selector: the link's paths are measured, not ranked.
//!
//! A path's cost is `RTT x (1 + 16 x loss)`, both measured over the last 10 s.
//! At 13% loss a path costs about three times its delay: a line that drops
//! one packet in eight loses most of its throughput and stalls on every
//! retransmission, so a clean relay with up to about twice the delay is the
//! better road.
//! The RTT is the lowest smoothed RTT seen in that window: a path that only
//! carries a probe a second takes about 12 s to shed one stalled sample from
//! its smoothed RTT, and a brief stall must not count against it. The link
//! moves to another path only when that path has been
//! at least 20% cheaper for 10 s, and at once when the current path dies (no
//! packet received for 3 s). Direct, tailnet and relay paths compete on the
//! same terms, so a relay carries the traffic whenever it is the better road,
//! for example beside a direct line that loses packets.
//!
//! Each side chooses the path it sends on. Acknowledgements travel on the
//! other side's chosen path, so a candidate's measured RTT includes the
//! current path's return leg; the selector compares round-trip estimates
//! instead (see `round_trip_estimate`).
//!
//! iroh asks the selector on every path event and, with Kong's patch, once a
//! second; see `third_party/iroh/KONG-PATCHES.md`.

use std::collections::{HashMap, VecDeque};
use std::sync::Mutex;
use std::time::{Duration, Instant};

use iroh::endpoint::transports::{
    FourTuple, PathSelection, PathSelectionContext, PathSelectionData, PathSelector,
};

use crate::tailnet::TAILNET_TRANSPORT_ID;

/// Loss and RTT are measured over this window.
pub(crate) const WINDOW: Duration = Duration::from_secs(10);
/// A cheaper path must stay cheaper this long before the link moves to it.
pub(crate) const SWITCH_HOLD: Duration = Duration::from_secs(10);
/// A path must be at least this much cheaper (fraction of the current cost).
pub(crate) const SWITCH_MARGIN: f64 = 0.8;
/// A path that received nothing for this long is dead. Every path is probed
/// each second and each probe is acknowledged, so 3 s of silence is about six
/// lost packets in a row; iroh abandons the path itself after 6 s.
pub(crate) const DEAD_AFTER: Duration = Duration::from_secs(3);
/// The loss rate is computed over at least this many packets, so a path that
/// carries only a probe a second reads one lost probe as 5%, not 10%, and
/// does not swing on it.
const MIN_LOSS_SAMPLE: u64 = 20;
/// How much a lost packet weighs against delay in a path's cost.
const LOSS_WEIGHT: f64 = 16.0;
/// History of a path not seen for this long is dropped.
const FORGET_AFTER: Duration = Duration::from_secs(60);

#[derive(Debug, Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Hash)]
pub(crate) enum PathKind {
    Direct,
    Tailnet,
    Relay,
}

impl PathKind {
    pub(crate) fn as_str(self) -> &'static str {
        match self {
            PathKind::Direct => "direct",
            PathKind::Tailnet => "tailnet",
            PathKind::Relay => "relay",
        }
    }
}

/// Classifies a path, or None when it may never carry the link.
pub(crate) fn classify(path: &FourTuple) -> Option<PathKind> {
    match path {
        FourTuple::Ip { remote, .. } => {
            if iroh::endpoint::is_excluded_direct_ip(remote.ip()) {
                None
            } else {
                Some(PathKind::Direct)
            }
        }
        FourTuple::Relay { .. } => Some(PathKind::Relay),
        FourTuple::Custom { remote, .. } if remote.id() == TAILNET_TRANSPORT_ID => {
            Some(PathKind::Tailnet)
        }
        _ => None,
    }
}

/// Counters of one path at one moment.
#[derive(Debug, Clone, Copy, Default, PartialEq)]
pub(crate) struct Sample {
    pub rtt: Duration,
    pub sent: u64,
    pub lost: u64,
    pub received: u64,
}

impl Sample {
    fn from_stats(s: &iroh::endpoint::PathStats) -> Self {
        Sample {
            rtt: s.rtt,
            sent: s.sent_packets.saturating_sub(s.sent_plpmtud_probes),
            lost: s.lost_packets.saturating_sub(s.lost_plpmtud_probes),
            received: s.udp_rx.datagrams,
        }
    }
}

#[derive(Debug)]
struct History {
    first_seen: Instant,
    last_seen: Instant,
    last_received_change: Instant,
    last: Sample,
    samples: VecDeque<(Instant, Sample)>,
}

impl History {
    fn new(now: Instant, s: Sample) -> Self {
        let mut samples = VecDeque::new();
        samples.push_back((now, s));
        History {
            first_seen: now,
            last_seen: now,
            last_received_change: now,
            last: s,
            samples,
        }
    }

    fn record(&mut self, now: Instant, s: Sample) {
        if s.received != self.last.received {
            self.last_received_change = now;
        }
        self.last = s;
        self.last_seen = now;
        let push = self
            .samples
            .back()
            .is_none_or(|(t, _)| now.duration_since(*t) >= Duration::from_millis(500));
        if push {
            self.samples.push_back((now, s));
        }
        while let Some((t, _)) = self.samples.front() {
            if now.duration_since(*t) > WINDOW && self.samples.len() > 1 {
                self.samples.pop_front();
            } else {
                break;
            }
        }
    }

    fn loss(&self) -> f64 {
        let Some((_, oldest)) = self.samples.front() else {
            return 0.0;
        };
        let sent = self.last.sent.saturating_sub(oldest.sent);
        let lost = self.last.lost.saturating_sub(oldest.lost);
        (lost as f64 / sent.max(MIN_LOSS_SAMPLE) as f64).min(1.0)
    }

    /// The lowest smoothed RTT in the window.
    fn rtt(&self) -> Duration {
        self.samples
            .iter()
            .map(|(_, s)| s.rtt)
            .chain([self.last.rtt])
            .filter(|rtt| !rtt.is_zero())
            .min()
            .unwrap_or_default()
    }

    fn alive(&self, now: Instant) -> bool {
        now.duration_since(self.last_received_change) < DEAD_AFTER
            || now.duration_since(self.first_seen) < DEAD_AFTER
    }
}

/// What the selector knows about one candidate when it decides.
#[derive(Debug, Clone, PartialEq)]
pub(crate) struct Measured {
    pub kind: PathKind,
    pub rtt: Duration,
    pub loss: f64,
    pub alive: bool,
}

impl Measured {
    /// `RTT x (1 + 16 x loss)`, in seconds.
    pub(crate) fn cost(&self) -> f64 {
        self.rtt.as_secs_f64().max(0.000_1) * (1.0 + LOSS_WEIGHT * self.loss)
    }
}

/// The round trip a candidate path would have if both directions used it,
/// from its measured RTT (its outbound leg plus the current path's return
/// leg) and the current path's RTT.
fn round_trip_estimate(measured: Duration, current: Duration) -> Duration {
    (measured * 2)
        .saturating_sub(current)
        .max(Duration::from_millis(1))
}

#[derive(Debug)]
struct Pending {
    candidate: FourTuple,
    since: Instant,
}

#[derive(Debug, Default)]
struct State {
    history: HashMap<FourTuple, History>,
    /// Keyed by the currently selected path.
    pending: HashMap<FourTuple, Pending>,
}

/// The selector installed on every Kong endpoint.
#[derive(Debug, Default)]
pub(crate) struct KongPathSelector {
    state: Mutex<State>,
}

impl KongPathSelector {
    /// Returns the measurements of the path to `remote`, if it has been seen,
    /// with its current smoothed RTT: the delay the link has now.
    pub(crate) fn measured_remote(&self, remote: &iroh::TransportAddr) -> Option<Measured> {
        let st = self.state.lock().unwrap();
        let now = Instant::now();
        st.history.iter().find_map(|(path, h)| {
            if path.remote() != *remote {
                return None;
            }
            Some(Measured {
                kind: classify(path)?,
                rtt: h.last.rtt,
                loss: h.loss(),
                alive: h.alive(now),
            })
        })
    }

    /// Records samples and decides. Returns the path to select, or None to
    /// keep the current one.
    pub(crate) fn decide(
        &self,
        now: Instant,
        current: Option<&FourTuple>,
        observed: Vec<(FourTuple, Sample)>,
    ) -> Option<FourTuple> {
        let mut st = self.state.lock().unwrap();
        let mut candidates: Vec<(FourTuple, Measured)> = Vec::with_capacity(observed.len());
        for (path, sample) in observed {
            let Some(kind) = classify(&path) else { continue };
            let h = st
                .history
                .entry(path.clone())
                .and_modify(|h| h.record(now, sample))
                .or_insert_with(|| History::new(now, sample));
            let m = Measured {
                kind,
                rtt: h.rtt(),
                loss: h.loss(),
                alive: h.alive(now),
            };
            candidates.push((path, m));
        }
        st.history
            .retain(|_, h| now.duration_since(h.last_seen) < FORGET_AFTER);

        // Each side sends its acknowledgements on its own selected path, so
        // every path measured here returns over the same leg: a candidate's
        // RTT is its own outbound leg plus the leg the current path's
        // acknowledgements come back on. With symmetric legs the true gap to
        // the current path is twice the measured gap.
        if let Some(cur_rtt) = current.and_then(|cur| {
            candidates
                .iter()
                .find(|(p, m)| p == cur && m.alive)
                .map(|(_, m)| m.rtt)
        }) {
            for (p, m) in candidates.iter_mut() {
                if Some(&*p) != current {
                    m.rtt = round_trip_estimate(m.rtt, cur_rtt);
                }
            }
        }

        let best = candidates
            .iter()
            .filter(|(_, m)| m.alive)
            .min_by(|(_, a), (_, b)| {
                a.cost()
                    .partial_cmp(&b.cost())
                    .unwrap_or(std::cmp::Ordering::Equal)
                    .then(a.kind.cmp(&b.kind))
            })
            .cloned();
        let Some((best_path, best_m)) = best else {
            return None;
        };

        let Some(cur) = current else {
            return Some(best_path);
        };
        let cur_m = candidates.iter().find(|(p, _)| p == cur).map(|(_, m)| m);
        let cur_m = match cur_m {
            Some(m) if m.alive => m.clone(),
            // The current path died or is gone: move at once.
            _ => {
                st.pending.remove(cur);
                return (best_path != *cur).then_some(best_path);
            }
        };
        if best_path == *cur || best_m.cost() > cur_m.cost() * SWITCH_MARGIN {
            st.pending.remove(cur);
            return None;
        }
        let pending = st.pending.entry(cur.clone()).or_insert_with(|| Pending {
            candidate: best_path.clone(),
            since: now,
        });
        if pending.candidate != best_path {
            pending.candidate = best_path.clone();
            pending.since = now;
        }
        if now.duration_since(pending.since) >= SWITCH_HOLD {
            st.pending.remove(cur);
            return Some(best_path);
        }
        None
    }
}

impl PathSelector for KongPathSelector {
    fn select(&self, ctx: &PathSelectionContext<'_>) -> PathSelection {
        let mut observed: HashMap<FourTuple, Sample> = HashMap::new();
        let mut data: HashMap<FourTuple, PathSelectionData<'_>> = HashMap::new();
        for p in ctx.paths() {
            let Some(stats) = p.stats() else { continue };
            let s = Sample::from_stats(&stats);
            let key = p.network_path().clone();
            // One path per connection: the busiest connection speaks for it.
            if observed.get(&key).is_none_or(|prev| s.sent > prev.sent) {
                observed.insert(key.clone(), s);
                data.insert(key, p);
            }
        }
        let mut selection = PathSelection::none();
        if let Some(choice) = self.decide(Instant::now(), ctx.current(), observed.into_iter().collect()) {
            if let Some(p) = data.get(&choice) {
                selection.set(p);
            }
        }
        selection
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use iroh::endpoint::transports::FourTuple;
    use iroh::{RelayUrl, SecretKey};

    fn direct() -> FourTuple {
        FourTuple::Ip {
            remote: "192.168.1.20:4433".parse().unwrap(),
            local: None,
        }
    }

    fn relay() -> FourTuple {
        FourTuple::Relay {
            url: "https://relay.example.com".parse::<RelayUrl>().unwrap(),
            endpoint_id: SecretKey::from_bytes(&[7; 32]).public(),
        }
    }

    fn tailnet_road() -> FourTuple {
        FourTuple::Custom {
            remote: crate::tailnet::encode_addr("100.101.102.103:7843".parse().unwrap()),
            local: None,
        }
    }

    fn tailnet_proxy() -> FourTuple {
        FourTuple::Ip {
            remote: "100.101.102.103:4433".parse().unwrap(),
            local: None,
        }
    }

    /// Simulates one path: one-way delay `leg_ms` each way; each second `pps`
    /// packets sent, `loss` of them lost.
    #[derive(Clone, Copy)]
    struct Sim {
        leg_ms: u64,
        pps: u64,
        loss: f64,
        alive: bool,
        acc: Sample,
    }

    impl Sim {
        /// A path whose full round trip is `rtt_ms`.
        fn new(rtt_ms: u64, pps: u64, loss: f64) -> Self {
            Sim { leg_ms: rtt_ms / 2, pps, loss, alive: true, acc: Sample::default() }
        }
        /// The RTT the stack measures: this path's outbound leg plus the
        /// return leg of the path the other side acknowledges on, which is
        /// the current path once both sides settled on it.
        fn tick(&mut self, return_leg_ms: Option<u64>) -> Sample {
            self.acc.rtt = Duration::from_millis(self.leg_ms + return_leg_ms.unwrap_or(self.leg_ms));
            self.acc.sent += self.pps;
            self.acc.lost += (self.pps as f64 * self.loss).round() as u64;
            if self.alive {
                self.acc.received += self.pps;
            }
            self.acc
        }
    }

    fn run(
        sel: &KongPathSelector,
        start: Instant,
        secs: u64,
        current: &mut Option<FourTuple>,
        paths: &mut [(FourTuple, Sim)],
        switches: &mut Vec<(u64, FourTuple)>,
        offset: u64,
    ) {
        for i in 0..secs {
            let now = start + Duration::from_secs(offset + i);
            let back = current
                .as_ref()
                .and_then(|c| paths.iter().find(|(p, s)| p == c && s.alive))
                .map(|(_, s)| s.leg_ms);
            let observed = paths.iter_mut().map(|(p, s)| (p.clone(), s.tick(back))).collect();
            if let Some(next) = sel.decide(now, current.as_ref(), observed) {
                switches.push((offset + i, next.clone()));
                *current = Some(next);
            }
        }
    }

    #[test]
    fn round_trip_estimate_undoes_the_shared_return_leg() {
        // On a 26 ms path, a 20 ms path measures 10 + 13 = 23 ms.
        let est = round_trip_estimate(Duration::from_millis(23), Duration::from_millis(26));
        assert_eq!(est, Duration::from_millis(20));
        // Noise never makes a path free.
        let est = round_trip_estimate(Duration::from_millis(5), Duration::from_millis(30));
        assert_eq!(est, Duration::from_millis(1));
    }

    #[test]
    fn close_roads_return_after_recovery() {
        // Direct 20 ms and tailnet 26 ms round trips; the link sits on the
        // tailnet after an outage and must return to the faster direct road.
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let mut cur = Some(tailnet_road());
        let mut sw = Vec::new();
        let mut paths = vec![(tailnet_road(), Sim::new(26, 100, 0.0)), (direct(), Sim::new(20, 1, 0.0))];
        run(&sel, start, 12, &mut cur, &mut paths, &mut sw, 0);
        assert_eq!(cur, Some(direct()), "stayed on the slower road: {sw:?}");
    }

    #[test]
    fn lossy_direct_moves_to_clean_relay_and_back() {
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let mut cur = None;
        let mut sw = Vec::new();
        // Direct 40 ms busy at 13% loss; relay 60 ms clean, keepalives only.
        let mut paths = vec![(direct(), Sim::new(40, 500, 0.13)), (relay(), Sim::new(60, 1, 0.0))];
        run(&sel, start, 30, &mut cur, &mut paths, &mut sw, 0);
        assert_eq!(sw.first().map(|(_, p)| p.clone()), Some(direct()), "first choice");
        let moved = sw.iter().find(|(_, p)| *p == relay()).expect("moved to relay");
        assert!(moved.0 <= 20, "moved after {}s, want within 20s", moved.0);
        // Direct recovers.
        paths[0].1.loss = 0.0;
        let before = sw.len();
        run(&sel, start, 40, &mut cur, &mut paths, &mut sw, 30);
        assert_eq!(cur, Some(direct()), "returned to direct: {sw:?}");
        assert_eq!(sw.len(), before + 1, "one switch back: {sw:?}");
    }

    #[test]
    fn a_stall_does_not_hold_the_link_on_a_lossy_path() {
        // Direct 40 ms busy at 13% loss; relay 60 ms clean, probed once a
        // second. A 250 ms stall at 3 s lands in both smoothed RTTs: the busy
        // direct path sheds it at once, the quiet relay only after about a
        // dozen probes. The link must still leave the lossy path in time.
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let mut cur: Option<FourTuple> = None;
        let mut moved = None;
        let (mut d, mut r) = (Sim::new(40, 500, 0.13), Sim::new(60, 1, 0.0));
        let mut relay_srtt_ms = 50.0_f64;
        for i in 0..20u64 {
            let back = if cur == Some(relay()) { r.leg_ms } else { d.leg_ms };
            let mut ds = d.tick(Some(back));
            let mut rs = r.tick(Some(back));
            let stall = i == 3;
            if stall {
                ds.rtt = Duration::from_millis(250);
            }
            let sample_ms = if stall { 250.0 } else { rs.rtt.as_secs_f64() * 1000.0 };
            relay_srtt_ms = (7.0 * relay_srtt_ms + sample_ms) / 8.0;
            rs.rtt = Duration::from_secs_f64(relay_srtt_ms / 1000.0);
            let observed = vec![(direct(), ds), (relay(), rs)];
            if let Some(next) = sel.decide(start + Duration::from_secs(i), cur.as_ref(), observed) {
                if next == relay() {
                    moved.get_or_insert(i);
                }
                cur = Some(next);
            }
        }
        assert!(moved.is_some_and(|s| s <= 12), "left the lossy path at {moved:?}, want by 12 s");
    }

    #[test]
    fn one_lost_probe_on_a_quiet_link_does_not_move_it() {
        // An idle link: direct 40 ms and relay 60 ms, a probe a second each.
        // One direct probe is lost; the link stays where it is.
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let mut cur = None;
        let mut sw = Vec::new();
        let mut paths = vec![(direct(), Sim::new(40, 1, 0.0)), (relay(), Sim::new(60, 1, 0.0))];
        run(&sel, start, 5, &mut cur, &mut paths, &mut sw, 0);
        assert_eq!(cur, Some(direct()));
        paths[0].1.acc.lost += 1;
        run(&sel, start, 20, &mut cur, &mut paths, &mut sw, 5);
        assert_eq!(sw.len(), 1, "moved on one lost probe: {sw:?}");
    }

    #[test]
    fn steady_network_does_not_flap() {
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let mut cur = None;
        let mut sw = Vec::new();
        // Two similar paths whose RTTs jitter around each other.
        let mut paths = vec![(direct(), Sim::new(50, 100, 0.0)), (relay(), Sim::new(48, 1, 0.0))];
        for i in 0..200u64 {
            paths[0].1.leg_ms = if i % 3 == 0 { 22 } else { 28 };
            paths[1].1.leg_ms = if i % 4 == 0 { 26 } else { 23 };
            run(&sel, start, 1, &mut cur, &mut paths, &mut sw, i);
        }
        assert!(sw.len() <= 1 + 200 / 60, "switches on a steady network: {sw:?}");
    }

    #[test]
    fn dead_path_moves_at_once() {
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let mut cur = None;
        let mut sw = Vec::new();
        let mut paths = vec![(direct(), Sim::new(20, 100, 0.0)), (relay(), Sim::new(80, 1, 0.0))];
        run(&sel, start, 10, &mut cur, &mut paths, &mut sw, 0);
        assert_eq!(cur, Some(direct()));
        paths[0].1.alive = false;
        run(&sel, start, 7, &mut cur, &mut paths, &mut sw, 10);
        let moved = sw.iter().find(|(_, p)| *p == relay()).expect("moved to relay");
        assert!(moved.0 - 10 <= 6, "dead path noticed after {}s", moved.0 - 10);
    }

    #[test]
    fn current_path_gone_moves_at_once() {
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let r = relay();
        let observed = vec![(r.clone(), Sim::new(80, 1, 0.0).tick(None))];
        assert_eq!(sel.decide(start, Some(&direct()), observed), Some(r));
    }

    #[test]
    fn tailnet_and_proxy_addresses_are_never_direct() {
        assert_eq!(classify(&tailnet_proxy()), None);
        let sel = KongPathSelector::default();
        let observed = vec![(tailnet_proxy(), Sim::new(1, 100, 0.0).tick(None)), (relay(), Sim::new(90, 1, 0.0).tick(None))];
        assert_eq!(sel.decide(Instant::now(), None, observed), Some(relay()));
    }

    #[test]
    fn much_better_path_waits_for_hold() {
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let mut cur = Some(relay());
        let mut sw = Vec::new();
        let mut paths = vec![(relay(), Sim::new(120, 50, 0.0)), (direct(), Sim::new(10, 1, 0.0))];
        run(&sel, start, 9, &mut cur, &mut paths, &mut sw, 0);
        assert!(sw.is_empty(), "switched before the hold: {sw:?}");
        run(&sel, start, 3, &mut cur, &mut paths, &mut sw, 9);
        assert_eq!(cur, Some(direct()));
    }
}
