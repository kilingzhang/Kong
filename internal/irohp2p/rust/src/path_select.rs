//! Kong's path selector: the link's paths are measured, not ranked.
//!
//! A path's cost is `RTT x (1 + 16 x loss)`, both measured over the last 10 s,
//! and a relay's cost counts 1.5 times (see `RELAY_WEIGHT`).
//! At 13% loss a path costs about three times its delay: a line that drops
//! one packet in eight loses most of its throughput and stalls on every
//! retransmission, so a clean relay with up to about 1.6 times the delay is
//! the better road.
//! The RTT is the lowest RTT sample seen in that window. Samples only ever
//! run late: a stall, an acknowledgement that waited behind the congestion
//! window of a lossy path, or one lost on its way back all add delay, and a
//! path that carries only a probe a second would take about 12 s to shed
//! one late sample from a smoothed RTT. The lowest sample is the path's own
//! delay; what the losses cost is counted by the loss term. The current
//! path's loss is read over at least 20 packets, so a quiet link does not
//! leave on one lost probe. A candidate's loss is read over the last minute
//! and counts in full, so a path that carries only probes does not look
//! cleaner than it is, and what a path lost while it carried the link
//! counts for a minute after the link left it. The link moves
//! to another path only when that path has been at least 20% cheaper for
//! 10 s, and at once when the current path dies (no packet received for
//! 3 s). A path that turns cheaper while another is already waiting does
//! not restart the wait, nor does a lapse of up to 5 s in the waiting path's
//! lead (see `SWITCH_GRACE`). A path at least 20% cheaper than the waiting
//! one, and seen for 5 s (see `SETTLED_AFTER`), takes its place in the same
//! wait. A move does not restart the wait for a better road either: when the
//! path just moved to turns out worse than a third one within 5 s, the link
//! moves on without another hold, but never straight back. Each move doubles
//! the hold before the next, up to `MAX_HOLD`, and the hold returns to
//! `SWITCH_HOLD` after `HOLD_RESET_AFTER` without a move: each move restarts
//! the congestion controller on the new road, so two roads that keep trading
//! places cost more in moves than the better of them gains. Direct, tailnet
//! and relay paths compete on cost, so a relay carries the traffic whenever
//! it is clearly the better road, for example beside a direct line that loses
//! packets.
//!
//! Two devices on one LAN keep their traffic on it: while a LAN path answers
//! and loses less than 6%, no other path is considered, and the link moves
//! to it once it has answered for 5 s. Every other road between them crosses
//! the same LAN and then more.
//!
//! A network path appears once per connection to the device, and two
//! connections overlap while both sides dialed at once and the losing one
//! finishes its requests. Each connection's counters run on their own, so a
//! path's sample is the sum of what each one moved since it was last seen.
//!
//! Each side chooses the path it sends on. Acknowledgements travel on the
//! other side's chosen path, so a candidate's measured RTT includes the
//! current path's return leg; the selector compares round-trip estimates
//! instead (see `round_trip_estimate`).
//!
//! iroh asks the selector on every path event and, with Kong's patch, once a
//! second; see `third_party/iroh/KONG-PATCHES.md`. The raw RTT sample comes
//! from Kong's patch to noq; see `third_party/noq-proto/KONG-PATCHES.md`.

use std::collections::{HashMap, VecDeque};
use std::sync::Mutex;
use std::time::{Duration, Instant};

use iroh::endpoint::transports::{
    FourTuple, PathSelection, PathSelectionContext, PathSelectionData, PathSelector,
};
use iroh::endpoint::PathId;
use iroh::EndpointId;

use crate::tailnet::TAILNET_TRANSPORT_ID;

/// Loss and RTT are measured over this window.
pub(crate) const WINDOW: Duration = Duration::from_secs(10);
/// A cheaper path must stay cheaper this long before the link moves to it,
/// on a link that has not moved for `HOLD_RESET_AFTER`.
pub(crate) const SWITCH_HOLD: Duration = Duration::from_secs(10);
/// Each move doubles the hold before the next, up to this: 10 s, then 20,
/// 40, 80 and 160 while moves keep coming. On 2026-12-09 one pair moved 75
/// times in 6 hours between roads within a third of each other's cost.
pub(crate) const MAX_HOLD: Duration = Duration::from_secs(160);
/// The hold returns to `SWITCH_HOLD` after this long without a move.
pub(crate) const HOLD_RESET_AFTER: Duration = Duration::from_secs(600);
/// A path must be at least this much cheaper (fraction of the current cost).
pub(crate) const SWITCH_MARGIN: f64 = 0.8;
/// A waiting path that stops being cheap enough for up to this long keeps
/// its place. When the other side moves first, the return leg every
/// measurement shares changes, and the paths' windows take a few seconds to
/// agree again.
pub(crate) const SWITCH_GRACE: Duration = Duration::from_secs(5);
/// A path seen for this long has enough samples to take the place of the
/// path already waiting. One that just opened has no losses counted yet and
/// looks cleaner than it is for its first seconds.
pub(crate) const SETTLED_AFTER: Duration = Duration::from_secs(5);
/// A path that received nothing for this long is dead. Every path is probed
/// each second and each probe is acknowledged, so 3 s of silence is about six
/// lost packets in a row; iroh abandons the path itself after 6 s.
pub(crate) const DEAD_AFTER: Duration = Duration::from_secs(3);
/// A candidate's loss is measured over this window, the current path's over
/// `WINDOW`. A path that carries only a probe a second has ten in `WINDOW`,
/// so a line losing 4% showed no loss there most of the time: the link moved
/// to the idle road, found it losing as much, and moved back, every 15 s to
/// 2 min (dev-remote and game, 2026-12). Sixty probes show such a line's
/// losses, and what a path lost while it carried the link counts for a
/// minute after the link left it.
pub(crate) const CANDIDATE_WINDOW: Duration = Duration::from_secs(60);
/// A LAN path losing less than this carries the link whenever it answers;
/// see `on_lan`. One lost probe on a quiet link reads 5% and keeps it there;
/// a path losing 13% of its packets reads 9 to 11% while it carries the link,
/// since a packet counts as lost only once later ones are acknowledged.
const LAN_LOSS_LIMIT: f64 = 0.06;
/// The current path's loss rate is computed over at least this many packets,
/// so a quiet link that carries only a probe a second reads one lost probe as
/// 5%, not 10%, and does not leave on it. A candidate's losses count in full
/// (see `History::candidate_loss`).
const MIN_LOSS_SAMPLE: u64 = 20;
/// How much a lost packet weighs against delay in a path's cost.
const LOSS_WEIGHT: f64 = 16.0;
/// How much more a relay's cost counts. A relay is a shared server with
/// little bandwidth (Kong's carried 2 to 4 Mbit/s per link in 2026-12, a
/// screen needs more), and it carries the link over TCP, where one lost
/// packet holds up everything behind it while QUIC sees no loss at all. A
/// direct or tailnet path takes over from a relay while it costs at most
/// 1.2 times as much (this weight times `SWITCH_MARGIN`).
const RELAY_WEIGHT: f64 = 1.5;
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

/// Reports whether a path goes to a private address: the other device is on
/// this device's LAN. Every other road between two devices on one LAN, the
/// router's public address, the tailnet or a relay, crosses that LAN and
/// then more, and they differ by a few milliseconds, less than the noise of
/// their samples: chosen by cost, dev and build-pc's link moved between its
/// LAN address, the router and the tailnet 82 times an hour (2026-12).
fn on_lan(path: &FourTuple) -> bool {
    let FourTuple::Ip { remote, .. } = path else {
        return false;
    };
    match remote.ip().to_canonical() {
        std::net::IpAddr::V4(ip) => ip.is_private() || ip.is_link_local(),
        std::net::IpAddr::V6(ip) => {
            let s = ip.segments()[0];
            (s & 0xfe00) == 0xfc00 || (s & 0xffc0) == 0xfe80
        }
    }
}

/// Counters of one path at one moment.
#[derive(Debug, Clone, Copy, Default, PartialEq)]
pub(crate) struct Sample {
    /// The smoothed RTT: the delay the link has now, as shown to people.
    pub rtt: Duration,
    /// The most recent raw RTT sample; zero before the first.
    pub rtt_sample: Duration,
    pub sent: u64,
    pub lost: u64,
    pub received: u64,
}

impl Sample {
    fn from_stats(s: &iroh::endpoint::PathStats) -> Self {
        Sample {
            rtt: s.rtt,
            rtt_sample: s.rtt_sample,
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
    /// RTT samples of the window, rising from the front: the front is the
    /// lowest, and a sample is dropped once a lower one comes after it.
    rtt_floor: VecDeque<(Instant, Duration)>,
    /// When the link last moved off this path after a wait, and the loss
    /// the path had then.
    left: Option<(Instant, f64)>,
}

impl History {
    fn new(now: Instant, s: Sample) -> Self {
        let mut h = History {
            first_seen: now,
            last_seen: now,
            last_received_change: now,
            last: s,
            samples: VecDeque::from([(now, s)]),
            rtt_floor: VecDeque::new(),
            left: None,
        };
        h.record_rtt(now, s.rtt_sample);
        h
    }

    fn record(&mut self, now: Instant, s: Sample) {
        if s.received != self.last.received {
            self.last_received_change = now;
        }
        self.last = s;
        self.last_seen = now;
        self.record_rtt(now, s.rtt_sample);
        let push = self
            .samples
            .back()
            .is_none_or(|(t, _)| now.duration_since(*t) >= Duration::from_millis(500));
        if push {
            self.samples.push_back((now, s));
        }
        while let Some((t, _)) = self.samples.front() {
            if now.duration_since(*t) > CANDIDATE_WINDOW && self.samples.len() > 1 {
                self.samples.pop_front();
            } else {
                break;
            }
        }
    }

    /// The loss rate over the window, computed over at least
    /// `MIN_LOSS_SAMPLE` packets: the current path's, and the one shown.
    fn loss(&self) -> f64 {
        self.loss_over(WINDOW, MIN_LOSS_SAMPLE)
    }

    /// A candidate's loss rate over `CANDIDATE_WINDOW`, its losses counted in
    /// full, and for that long after the link left it at least the loss it
    /// had then. Read over twenty packets, the ten probes of a path that
    /// carries nothing else looked half as lossy, so a second path sharing a
    /// lossy line (the LAN address beside the public one) looked clean until
    /// the link moved to it, and the move to a clean road waited another
    /// hold. Read over the window alone, a path that turned lossy after a
    /// clean minute looked clean enough to return to at once.
    fn candidate_loss(&self) -> f64 {
        let left = self
            .left
            .filter(|(at, _)| self.last_seen.duration_since(*at) <= CANDIDATE_WINDOW)
            .map_or(0.0, |(_, loss)| loss);
        self.loss_over(CANDIDATE_WINDOW, 1).max(left)
    }

    fn loss_over(&self, window: Duration, min_sample: u64) -> f64 {
        let oldest = self
            .samples
            .iter()
            .find(|(t, _)| self.last_seen.duration_since(*t) <= window)
            .or(self.samples.back());
        let Some((_, oldest)) = oldest else {
            return 0.0;
        };
        let sent = self.last.sent.saturating_sub(oldest.sent);
        let lost = self.last.lost.saturating_sub(oldest.lost);
        (lost as f64 / sent.max(min_sample) as f64).min(1.0)
    }

    fn record_rtt(&mut self, now: Instant, sample: Duration) {
        if !sample.is_zero() {
            while self.rtt_floor.back().is_some_and(|(_, r)| *r >= sample) {
                self.rtt_floor.pop_back();
            }
            self.rtt_floor.push_back((now, sample));
        }
        while self
            .rtt_floor
            .front()
            .is_some_and(|(t, _)| now.duration_since(*t) > WINDOW)
        {
            self.rtt_floor.pop_front();
        }
    }

    /// The lowest RTT sample in the window. Before the first sample, and on a
    /// path that has had none for a whole window, the smoothed RTT.
    fn rtt(&self) -> Duration {
        self.rtt_floor
            .front()
            .map(|(_, r)| *r)
            .unwrap_or(self.last.rtt)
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
    /// Seen for at least `SETTLED_AFTER`.
    pub settled: bool,
}

impl Measured {
    /// `RTT x (1 + 16 x loss)`, in seconds, times `RELAY_WEIGHT` for a relay.
    pub(crate) fn cost(&self) -> f64 {
        let weight = if self.kind == PathKind::Relay { RELAY_WEIGHT } else { 1.0 };
        weight * self.rtt.as_secs_f64().max(0.000_1) * (1.0 + LOSS_WEIGHT * self.loss)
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
struct LastMove {
    at: Instant,
    left: FourTuple,
    to: FourTuple,
    /// When the wait that ended in this move began, and the hold it had.
    waited_since: Instant,
    held: Duration,
}

/// Why the link moved to another path.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum MoveReason {
    /// The link had no path yet.
    First,
    /// The current path heard nothing for `DEAD_AFTER`, or went away.
    Dead,
    /// A LAN path answered, and every other road counts as gone.
    Lan,
    /// Another path cost at least 20% less for the whole hold.
    Cheaper,
}

impl MoveReason {
    pub(crate) fn as_str(self) -> &'static str {
        match self {
            MoveReason::First => "first",
            MoveReason::Dead => "dead",
            MoveReason::Lan => "lan",
            MoveReason::Cheaper => "cheaper",
        }
    }
}

/// The last move of one link, for its journal: why, and what the path left
/// and the path taken measured when the selector decided. A candidate's RTT
/// is the round trip it would have, as compared (see `round_trip_estimate`).
#[derive(Debug, Clone)]
pub(crate) struct MoveRecord {
    pub at: Instant,
    pub reason: MoveReason,
    pub left: Option<(FourTuple, Measured)>,
    pub taken: (FourTuple, Measured),
    /// How long the taken path had to stay cheaper; zero for a move that is
    /// not held.
    pub hold: Duration,
}

/// What the selector keeps per device.
#[derive(Debug, Default)]
struct LinkState {
    /// The last move made after a wait.
    last_move: Option<LastMove>,
    /// The last move of any kind.
    record: Option<MoveRecord>,
    /// The hold the last move left for the next one, and when it was made.
    /// The first path of a link is no move.
    next_hold: Duration,
    moved_at: Option<Instant>,
}

impl LinkState {
    /// The hold a wait that starts now has.
    fn hold(&self, now: Instant) -> Duration {
        match self.moved_at {
            Some(at) if now.duration_since(at) < HOLD_RESET_AFTER => self.next_hold.max(SWITCH_HOLD),
            _ => SWITCH_HOLD,
        }
    }

    /// Notes a move: the next one waits twice as long, up to `MAX_HOLD`. A
    /// move that was not held, off a dead path, counts as well; a move onto
    /// the LAN does not.
    fn moved(&mut self, now: Instant) {
        self.next_hold = (self.hold(now) * 2).min(MAX_HOLD);
        self.moved_at = Some(now);
    }
}

#[derive(Debug)]
struct Pending {
    candidate: FourTuple,
    since: Instant,
    /// How long the candidate must stay cheaper (see `LinkState::hold`).
    hold: Duration,
    /// The last time the candidate was cheap enough.
    last_ok: Instant,
}

/// Which connection, and which path on it, a candidate is.
type PathKey = (usize, PathId);

#[derive(Debug, Default)]
struct State {
    history: HashMap<FourTuple, History>,
    /// Keyed by the currently selected path.
    pending: HashMap<FourTuple, Pending>,
    /// Keyed by the device the paths lead to; None in tests.
    links: HashMap<Option<EndpointId>, LinkState>,
    /// Each network path's counters on each connection as last seen, and
    /// when.
    seen: HashMap<FourTuple, HashMap<PathKey, (Sample, Instant)>>,
    /// Each network path's counters summed over its connections.
    totals: HashMap<FourTuple, Sample>,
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
                settled: now.duration_since(h.first_seen) >= SETTLED_AFTER,
            })
        })
    }

    /// Adds up each network path's samples over the connections it is on:
    /// the counters gain what each connection's moved since it was last
    /// seen; the smoothed RTT is the busiest connection's, the raw RTT
    /// sample the lowest.
    pub(crate) fn combine(
        &self,
        now: Instant,
        candidates: HashMap<FourTuple, Vec<(PathKey, Sample)>>,
    ) -> Vec<(FourTuple, Sample)> {
        let mut st = self.state.lock().unwrap();
        let State { seen, totals, .. } = &mut *st;
        let mut out = Vec::with_capacity(candidates.len());
        for (path, list) in candidates {
            let conns = seen.entry(path.clone()).or_default();
            let total = totals.entry(path.clone()).or_default();
            let mut busiest: Option<Sample> = None;
            let mut rtt_sample = Duration::ZERO;
            for (key, s) in list {
                let before = conns.get(&key).map(|(b, _)| *b).unwrap_or_default();
                total.sent += s.sent.saturating_sub(before.sent);
                total.lost += s.lost.saturating_sub(before.lost);
                total.received += s.received.saturating_sub(before.received);
                conns.insert(key, (s, now));
                if busiest.is_none_or(|b| s.sent > b.sent) {
                    busiest = Some(s);
                }
                if !s.rtt_sample.is_zero() && (rtt_sample.is_zero() || s.rtt_sample < rtt_sample) {
                    rtt_sample = s.rtt_sample;
                }
            }
            conns.retain(|_, (_, at)| now.duration_since(*at) < FORGET_AFTER);
            total.rtt = busiest.map(|b| b.rtt).unwrap_or(total.rtt);
            total.rtt_sample = rtt_sample;
            out.push((path, *total));
        }
        out
    }

    /// Returns the last move of the link to `link`, if it moved yet.
    pub(crate) fn last_move(&self, link: &EndpointId) -> Option<MoveRecord> {
        let st = self.state.lock().unwrap();
        st.links.get(&Some(*link)).and_then(|l| l.record.clone())
    }

    /// `decide_link` for a link whose device does not matter.
    #[cfg(test)]
    pub(crate) fn decide(
        &self,
        now: Instant,
        current: Option<&FourTuple>,
        observed: Vec<(FourTuple, Sample)>,
    ) -> Option<FourTuple> {
        self.decide_link(now, None, current, observed)
    }

    /// Records samples and decides for the link to `link`. Returns the path
    /// to select, or None to keep the current one.
    pub(crate) fn decide_link(
        &self,
        now: Instant,
        link: Option<EndpointId>,
        current: Option<&FourTuple>,
        observed: Vec<(FourTuple, Sample)>,
    ) -> Option<FourTuple> {
        let mut guard = self.state.lock().unwrap();
        let st = &mut *guard;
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
                loss: if current == Some(&path) { h.loss() } else { h.candidate_loss() },
                alive: h.alive(now),
                settled: now.duration_since(h.first_seen) >= SETTLED_AFTER,
            };
            candidates.push((path, m));
        }
        st.history
            .retain(|_, h| now.duration_since(h.last_seen) < FORGET_AFTER);
        let State { history, seen, totals, .. } = st;
        seen.retain(|path, _| history.contains_key(path));
        totals.retain(|path, _| history.contains_key(path));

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

        // What the current path measured, before the LAN rule hides it.
        let cur_before = current.and_then(|cur| candidates.iter().find(|(p, _)| p == cur).cloned());

        // Two devices on one LAN keep their traffic on it (see `on_lan`). A
        // LAN path counts once it has answered for `SETTLED_AFTER`, so an
        // address on another subnet that never answers does not take the
        // link for its first seconds; one losing `LAN_LOSS_LIMIT` or more
        // competes on cost like any other path. The current path, when not
        // on the LAN, then counts as gone and the link moves at once.
        let lan_ok = |p: &FourTuple, m: &Measured| on_lan(p) && m.alive && m.settled && m.loss < LAN_LOSS_LIMIT;
        let lan = candidates.iter().any(|(p, m)| lan_ok(p, m));
        if lan {
            candidates.retain(|(p, m)| lan_ok(p, m));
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

        let link_state = st.links.entry(link).or_default();
        let Some(cur) = current else {
            link_state.record = Some(MoveRecord {
                at: now,
                reason: MoveReason::First,
                left: None,
                taken: (best_path.clone(), best_m),
                hold: Duration::ZERO,
            });
            return Some(best_path);
        };
        let cur_m = candidates.iter().find(|(p, _)| p == cur).map(|(_, m)| m);
        let cur_m = match cur_m {
            Some(m) if m.alive => m.clone(),
            // The current path died or is gone: move at once.
            _ => {
                if best_path == *cur {
                    return None;
                }
                let reason = match &cur_before {
                    Some((_, m)) if lan && m.alive => MoveReason::Lan,
                    _ => MoveReason::Dead,
                };
                link_state.record = Some(MoveRecord {
                    at: now,
                    reason,
                    left: cur_before,
                    taken: (best_path.clone(), best_m),
                    hold: Duration::ZERO,
                });
                // The LAN rule is not a flip-flop between roads of similar
                // cost: it moves the link onto the LAN once and keeps it
                // there. It does not make the next move, off a LAN that
                // starts losing, wait longer.
                if reason != MoveReason::Lan {
                    link_state.moved(now);
                }
                st.pending.remove(cur);
                return Some(best_path);
            }
        };
        let threshold = cur_m.cost() * SWITCH_MARGIN;
        // The path already waiting keeps its place while it stays cheap
        // enough, even when another turns cheaper for a moment (a path that
        // just opened has no losses counted yet), and through a lapse of up
        // to SWITCH_GRACE. The move happens only while it is cheap enough.
        if let Some(p) = st.pending.get_mut(cur) {
            // A settled path clearly cheaper than the waiting one takes its
            // place in the same wait. Otherwise a path that was cheap enough
            // first, such as a second address on the same lossy line whose
            // losses had not shown yet, would carry the link before the
            // better road and make it wait again.
            if best_path != p.candidate && best_m.settled && best_m.cost() <= threshold {
                let waiting = candidates
                    .iter()
                    .find(|(path, m)| *path == p.candidate && m.alive)
                    .map(|(_, m)| m.cost());
                if waiting.is_none_or(|c| best_m.cost() <= c * SWITCH_MARGIN) {
                    p.candidate = best_path.clone();
                }
            }
            let waiting = candidates
                .iter()
                .find(|(path, m)| *path == p.candidate && m.alive)
                .map(|(_, m)| m.clone());
            match waiting.as_ref().map(|m| m.cost() <= threshold) {
                Some(true) => {
                    p.last_ok = now;
                    if now.duration_since(p.since) >= p.hold {
                        let (next, waited_since, held) = (p.candidate.clone(), p.since, p.hold);
                        st.pending.remove(cur);
                        if let Some(h) = st.history.get_mut(cur) {
                            h.left = Some((now, cur_m.loss));
                        }
                        let link_state = st.links.entry(link).or_default();
                        link_state.last_move = Some(LastMove { at: now, left: cur.clone(), to: next.clone(), waited_since, held });
                        link_state.record = Some(MoveRecord {
                            at: now,
                            reason: MoveReason::Cheaper,
                            left: Some((cur.clone(), cur_m)),
                            taken: (next.clone(), waiting.unwrap_or(best_m)),
                            hold: held,
                        });
                        link_state.moved(now);
                        return Some(next);
                    }
                    return None;
                }
                Some(false) if now.duration_since(p.last_ok) <= SWITCH_GRACE => return None,
                _ => {
                    st.pending.remove(cur);
                }
            }
        }
        if best_path == *cur || best_m.cost() > threshold {
            return None;
        }
        // A move does not restart the wait for a better road. A path with no
        // losses while it carried only probes can lose as much as the one it
        // replaced once it carries the traffic (a second address on the same
        // lossy line); when it turns out worse than a third path within
        // SWITCH_GRACE of the move, the wait that led to it counts, and the
        // link moves on at the next decision, on the hold that wait had. A
        // move straight back waits, on the doubled hold.
        let link_state = st.links.entry(link).or_default();
        let (since, hold) = match link_state.last_move.as_ref() {
            Some(m) if m.to == *cur && m.left != best_path && now.duration_since(m.at) <= SWITCH_GRACE => {
                (m.waited_since, m.held)
            }
            _ => (now, link_state.hold(now)),
        };
        st.pending.insert(
            cur.clone(),
            Pending {
                candidate: best_path,
                since,
                hold,
                last_ok: now,
            },
        );
        None
    }
}

impl PathSelector for KongPathSelector {
    fn select(&self, ctx: &PathSelectionContext<'_>) -> PathSelection {
        let mut candidates: HashMap<FourTuple, Vec<(PathKey, Sample)>> = HashMap::new();
        let mut data: HashMap<FourTuple, PathSelectionData<'_>> = HashMap::new();
        for p in ctx.paths() {
            let Some(stats) = p.stats() else { continue };
            let s = Sample::from_stats(&stats);
            let path = p.network_path().clone();
            candidates
                .entry(path.clone())
                .or_default()
                .push((p.path_key().unwrap_or_default(), s));
            data.entry(path).or_insert(p);
        }
        let now = Instant::now();
        let observed = self.combine(now, candidates);
        let mut selection = PathSelection::none();
        if let Some(choice) = self.decide_link(now, ctx.remote_id(), ctx.current(), observed) {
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
            remote: "203.0.113.20:4433".parse().unwrap(),
            local: None,
        }
    }

    fn lan() -> FourTuple {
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
            self.acc.rtt_sample = self.acc.rtt;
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
        // Direct recovers. The link returns once the minute that shows its
        // losses has passed.
        paths[0].1.loss = 0.0;
        let before = sw.len();
        run(&sel, start, 90, &mut cur, &mut paths, &mut sw, 30);
        assert_eq!(cur, Some(direct()), "returned to direct: {sw:?}");
        assert_eq!(sw.len(), before + 1, "one switch back: {sw:?}");
    }

    #[test]
    fn a_stall_does_not_hold_the_link_on_a_lossy_path() {
        // Direct 40 ms busy at 13% loss; relay 60 ms clean, probed once a
        // second. A 250 ms stall at 3 s lands in both paths' samples. The
        // link must still leave the lossy path in time.
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let mut cur: Option<FourTuple> = None;
        let mut moved = None;
        let (mut d, mut r) = (Sim::new(40, 500, 0.13), Sim::new(60, 1, 0.0));
        for i in 0..20u64 {
            let back = if cur == Some(relay()) { r.leg_ms } else { d.leg_ms };
            let mut ds = d.tick(Some(back));
            let mut rs = r.tick(Some(back));
            if i == 3 {
                ds.rtt_sample = Duration::from_millis(250);
                rs.rtt_sample = Duration::from_millis(250);
            }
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

    /// Runs direct and tailnet for `secs` seconds. `late(path, second)` is how
    /// late that second's RTT sample runs; the smoothed RTT is kept from the
    /// samples as the stack keeps it, starting at `srtt`.
    fn run_late(
        sel: &KongPathSelector,
        secs: u64,
        cur: &mut Option<FourTuple>,
        d: &mut Sim,
        t: &mut Sim,
        srtt: &mut [Duration; 2],
        late: impl Fn(&FourTuple, u64) -> u64,
    ) -> Vec<(u64, FourTuple)> {
        let start = Instant::now();
        let mut sw = Vec::new();
        for i in 0..secs {
            let back = if *cur == Some(tailnet_road()) { t.leg_ms } else { d.leg_ms };
            let mut observed = vec![(direct(), d.tick(Some(back))), (tailnet_road(), t.tick(Some(back)))];
            for (k, (p, s)) in observed.iter_mut().enumerate() {
                s.rtt_sample += Duration::from_millis(late(p, i));
                srtt[k] = (srtt[k] * 7 + s.rtt_sample) / 8;
                s.rtt = srtt[k];
            }
            if let Some(next) = sel.decide(start + Duration::from_secs(i), cur.as_ref(), observed) {
                sw.push((i, next.clone()));
                *cur = Some(next);
            }
        }
        sw
    }

    #[test]
    fn late_samples_do_not_hold_the_link_on_a_lossy_road() {
        // Direct 50 ms losing 13%, tailnet 80 ms clean. Acknowledgements of
        // tailnet probes come back over the lossy direct road, and two in
        // three run 45 ms late, from the first second of the loss on.
        let sel = KongPathSelector::default();
        let mut cur = Some(direct());
        let (mut d, mut t) = (Sim::new(50, 100, 0.13), Sim::new(80, 1, 0.0));
        let mut srtt = [Duration::from_millis(50), Duration::from_millis(95)];
        let late = |p: &FourTuple, i: u64| if *p == tailnet_road() && i % 3 != 0 { 45 } else { 0 };
        let sw = run_late(&sel, 30, &mut cur, &mut d, &mut t, &mut srtt, late);
        let moved = sw
            .iter()
            .find(|(_, p)| *p == tailnet_road())
            .unwrap_or_else(|| panic!("never left the lossy road: {sw:?}"));
        assert!(moved.0 <= 20, "moved after {}s, want within 20s: {sw:?}", moved.0);
    }

    #[test]
    fn late_samples_do_not_hide_a_recovered_road() {
        // On the tailnet (80 ms) beside a clean direct road (50 ms). Three in
        // four of direct's samples run 20 ms late, one in five of the
        // tailnet's 15 ms late. The link must still return to direct.
        let sel = KongPathSelector::default();
        let mut cur = Some(tailnet_road());
        let (mut d, mut t) = (Sim::new(50, 1, 0.0), Sim::new(80, 100, 0.0));
        let mut srtt = [Duration::from_millis(80), Duration::from_millis(83)];
        let late = |p: &FourTuple, i: u64| match p {
            p if *p == direct() && i % 4 != 0 => 20,
            p if *p == tailnet_road() && i % 5 == 0 => 15,
            _ => 0,
        };
        let sw = run_late(&sel, 30, &mut cur, &mut d, &mut t, &mut srtt, late);
        assert_eq!(cur, Some(direct()), "stayed on the slower road: {sw:?}");
        assert_eq!(sw.len(), 1, "one switch: {sw:?}");
        assert!(sw[0].0 <= 20, "returned after {}s, want within 20s", sw[0].0);
    }

    #[test]
    fn a_path_that_just_opened_does_not_restart_the_wait() {
        // Direct 50 ms at 13% loss; the tailnet 80 ms clean is waiting to
        // take over. At 6 s a second direct path opens: no losses counted
        // yet, it looks cheapest for its first second. The link still moves
        // to the tailnet when its wait is over.
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let mut cur = Some(direct());
        let mut sw = Vec::new();
        let second = FourTuple::Ip { remote: "203.0.113.20:4433".parse().unwrap(), local: Some("192.168.1.5".parse().unwrap()) };
        let mut paths = vec![(direct(), Sim::new(50, 100, 0.13)), (tailnet_road(), Sim::new(80, 1, 0.0))];
        run(&sel, start, 6, &mut cur, &mut paths, &mut sw, 0);
        let mut fresh = Sim::new(50, 100, 0.0);
        paths.push((second.clone(), fresh));
        run(&sel, start, 1, &mut cur, &mut paths, &mut sw, 6);
        fresh = paths.pop().unwrap().1;
        fresh.loss = 0.13;
        paths.push((second, fresh));
        run(&sel, start, 8, &mut cur, &mut paths, &mut sw, 7);
        let moved = sw.iter().find(|(_, p)| *p == tailnet_road()).unwrap_or_else(|| panic!("never moved: {sw:?}"));
        assert!(moved.0 <= 11, "moved at {}s, want by 11s: {sw:?}", moved.0);
    }

    #[test]
    fn the_other_side_moving_first_does_not_restart_the_wait() {
        // On the tailnet (80 ms) beside a clean direct road (50 ms). At 4 s
        // the other device moves back to direct, so acknowledgements return
        // over direct from then on: the tailnet's samples drop at once, but
        // direct's next three run late, so for a few seconds the windows
        // disagree. The link must still return by the end of its first wait.
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let mut cur = Some(tailnet_road());
        let mut sw = Vec::new();
        let (mut d, mut t) = (Sim::new(50, 1, 0.0), Sim::new(80, 100, 0.0));
        for i in 0..20u64 {
            // The other side's path, which acknowledgements come back on.
            let back = if i < 4 { t.leg_ms } else { d.leg_ms };
            let mut ds = d.tick(Some(back));
            let ts = t.tick(Some(back));
            if (4..7).contains(&i) {
                ds.rtt_sample += Duration::from_millis(40);
            }
            let observed = vec![(direct(), ds), (tailnet_road(), ts)];
            if let Some(next) = sel.decide(start + Duration::from_secs(i), cur.as_ref(), observed) {
                sw.push((i, next.clone()));
                cur = Some(next);
            }
        }
        assert_eq!(cur, Some(direct()), "stayed on the tailnet: {sw:?}");
        assert!(sw[0].0 <= 11, "returned at {}s, want by 11s: {sw:?}", sw[0].0);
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

    /// Two roads whose delays trade places every `period` seconds for
    /// `secs`; returns the moves after the first path.
    fn trade_places(sel: &KongPathSelector, start: Instant, period: u64, secs: u64, cur: &mut Option<FourTuple>) -> Vec<u64> {
        let mut sw = Vec::new();
        let mut paths = vec![(direct(), Sim::new(40, 100, 0.0)), (tailnet_road(), Sim::new(40, 100, 0.0))];
        for i in 0..secs {
            let a = (i / period) % 2 == 0;
            paths[0].1.leg_ms = if a { 15 } else { 30 };
            paths[1].1.leg_ms = if a { 30 } else { 15 };
            run(sel, start, 1, cur, &mut paths, &mut sw, i);
        }
        sw.iter().map(|(t, _)| *t).filter(|t| *t > 0).collect()
    }

    #[test]
    fn roads_trading_places_settle() {
        for period in [6u64, 12, 30, 60, 90] {
            let sel = KongPathSelector::default();
            let mut cur = None;
            let moves = trade_places(&sel, Instant::now(), period, 1800, &mut cur);
            for (i, t) in moves.iter().enumerate() {
                let in_window = moves[i..].iter().take_while(|u| **u < t + 300).count();
                assert!(in_window <= 3, "period {period}s: {in_window} moves in 5 min from {t}s: {moves:?}");
            }
        }
    }

    #[test]
    fn each_move_doubles_the_hold_until_ten_quiet_minutes() {
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let mut cur = None;
        // Roads that trade places every minute: the link follows with holds
        // of 10, 20 and 40 s; an 80 s hold outlasts each road's lead.
        let moves = trade_places(&sel, start, 60, 600, &mut cur);
        assert_eq!(moves.len(), 3, "{moves:?}");
        assert_eq!(record(&sel).hold, Duration::from_secs(40));
        let last = *moves.last().unwrap();

        // A steady network for ten minutes after the last move: then a
        // clearly better road takes over within 12 s, on the first hold.
        let mut sw = Vec::new();
        let on = cur.clone().unwrap();
        let other = if on == direct() { tailnet_road() } else { direct() };
        let mut paths = vec![(on.clone(), Sim::new(40, 100, 0.0)), (other.clone(), Sim::new(44, 100, 0.0))];
        // From 600 s, where trade_places stopped, to 600 s after the last move.
        run(&sel, start, last, &mut cur, &mut paths, &mut sw, 600);
        assert!(sw.is_empty(), "moved on a steady network: {sw:?}");
        paths[1].1.leg_ms = 10;
        run(&sel, start, 12, &mut cur, &mut paths, &mut sw, last + 600);
        assert_eq!(cur, Some(other), "{sw:?}");
        assert_eq!(record(&sel).hold, SWITCH_HOLD);
    }

    #[test]
    fn a_move_off_a_dead_path_counts_toward_the_hold() {
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let mut cur = None;
        let mut sw = Vec::new();
        let mut paths = vec![(direct(), Sim::new(20, 100, 0.0)), (relay(), Sim::new(60, 1, 0.0))];
        run(&sel, start, 5, &mut cur, &mut paths, &mut sw, 0);
        paths[0].1.alive = false;
        run(&sel, start, 10, &mut cur, &mut paths, &mut sw, 5);
        assert_eq!(cur, Some(relay()), "{sw:?}");
        assert_eq!(record(&sel).reason, MoveReason::Dead);
        // Direct answers again and is clearly cheaper: it waits 20 s, not 10.
        paths[0].1.alive = true;
        run(&sel, start, 30, &mut cur, &mut paths, &mut sw, 15);
        let back = sw.iter().find(|(t, p)| *t >= 15 && *p == direct()).expect("moved back").0;
        let r = record(&sel);
        assert_eq!((r.reason, r.hold), (MoveReason::Cheaper, Duration::from_secs(20)));
        assert!(back >= 15 + 20, "moved back after {}s, want a 20 s hold: {sw:?}", back - 15);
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
    fn a_second_lossy_direct_path_does_not_delay_the_move() {
        // On direct 55 ms, busy, losing 22%. Beside it a second direct
        // address 57 ms on the same line, carrying only probes, and a clean
        // tailnet road 75 ms. The second address is cheapest until its first
        // lost probe shows at 7 s, and then still cheap enough to move to.
        // The link moves to the tailnet within 20 s and never to the second
        // address.
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let second = FourTuple::Ip { remote: "203.0.113.30:4433".parse().unwrap(), local: None };
        let mut cur = Some(direct());
        let mut sw = Vec::new();
        let mut paths = vec![
            (direct(), Sim::new(55, 300, 0.22)),
            (second.clone(), Sim::new(57, 1, 0.0)),
            (tailnet_road(), Sim::new(75, 1, 0.0)),
        ];
        for i in 0..30u64 {
            if i % 8 == 7 {
                paths[1].1.acc.lost += 1;
            }
            run(&sel, start, 1, &mut cur, &mut paths, &mut sw, i);
        }
        assert!(sw.iter().all(|(_, p)| *p != second), "stopped on the second lossy path: {sw:?}");
        let moved = sw.iter().find(|(_, p)| *p == tailnet_road()).unwrap_or_else(|| panic!("never moved: {sw:?}"));
        assert!(moved.0 <= 20, "moved after {}s, want within 20s: {sw:?}", moved.0);
    }

    #[test]
    fn a_move_that_turns_out_worse_does_not_restart_the_wait() {
        // On direct 55 ms losing 22% of what it carries. A second direct
        // address 57 ms on the same line shows no loss while it carries only
        // probes; a clean tailnet road 75 ms. The link moves to the second
        // address first, which loses 22% once it carries the traffic, and
        // moves on to the tailnet within 20 s, not after another hold.
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let second = FourTuple::Ip { remote: "203.0.113.30:4433".parse().unwrap(), local: None };
        let mut cur = Some(direct());
        let mut sw = Vec::new();
        let mut paths = vec![
            (direct(), Sim::new(55, 300, 0.22)),
            (second.clone(), Sim::new(57, 1, 0.0)),
            (tailnet_road(), Sim::new(75, 1, 0.0)),
        ];
        for i in 0..40u64 {
            for (p, s) in paths.iter_mut() {
                let busy = cur.as_ref() == Some(&*p);
                s.pps = if busy { 300 } else { 1 };
                if *p != tailnet_road() {
                    s.loss = if busy { 0.22 } else { 0.0 };
                }
            }
            run(&sel, start, 1, &mut cur, &mut paths, &mut sw, i);
        }
        assert_eq!(sw.first().map(|(_, p)| p.clone()), Some(second), "{sw:?}");
        let moved = sw.iter().find(|(_, p)| *p == tailnet_road()).unwrap_or_else(|| panic!("never moved: {sw:?}"));
        assert!(moved.0 <= 20, "on the tailnet after {}s, want within 20s: {sw:?}", moved.0);
        assert_eq!(cur, Some(tailnet_road()), "{sw:?}");
    }

    #[test]
    fn two_devices_on_one_lan_stay_on_it() {
        // On the LAN, 6 ms. The router's public address and the tailnet
        // cross the same LAN, and their samples come in at 3 and 4 ms now and
        // then, which by cost alone moved the link. It stays on the LAN.
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let mut cur = Some(lan());
        let mut sw = Vec::new();
        let mut paths = vec![
            (lan(), Sim::new(6, 50, 0.0)),
            (direct(), Sim::new(3, 1, 0.0)),
            (tailnet_road(), Sim::new(4, 1, 0.0)),
        ];
        run(&sel, start, 120, &mut cur, &mut paths, &mut sw, 0);
        assert!(sw.is_empty(), "left the LAN: {sw:?}");
    }

    #[test]
    fn a_lan_path_takes_the_link_once_it_answers() {
        // On the tailnet, 4 ms, when the LAN path opens at 8 ms. The link
        // moves to the LAN once it has answered for 5 s, and stays.
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let mut cur = Some(tailnet_road());
        let mut sw = Vec::new();
        let mut paths = vec![(tailnet_road(), Sim::new(4, 50, 0.0))];
        run(&sel, start, 5, &mut cur, &mut paths, &mut sw, 0);
        paths.push((lan(), Sim::new(8, 1, 0.0)));
        run(&sel, start, 40, &mut cur, &mut paths, &mut sw, 5);
        assert_eq!(sw, vec![(10, lan())], "{sw:?}");
    }

    #[test]
    fn a_move_onto_the_lan_does_not_lengthen_the_next_hold() {
        // The link moves from the tailnet onto the LAN, which then loses 30%
        // beside the clean tailnet: it leaves the LAN within 20 s, on the
        // first hold. The move onto the LAN is a rule, not a flip-flop
        // between roads of similar cost, so it does not double the hold.
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let mut cur = Some(tailnet_road());
        let mut sw = Vec::new();
        let mut paths = vec![(tailnet_road(), Sim::new(6, 100, 0.0))];
        run(&sel, start, 5, &mut cur, &mut paths, &mut sw, 0);
        paths.push((lan(), Sim::new(4, 1, 0.0)));
        run(&sel, start, 10, &mut cur, &mut paths, &mut sw, 5);
        assert_eq!(cur, Some(lan()), "did not move onto the LAN: {sw:?}");
        paths[0].1.pps = 1;
        paths[1].1.pps = 100;
        run(&sel, start, 5, &mut cur, &mut paths, &mut sw, 15);
        paths[1].1.loss = 0.3;
        run(&sel, start, 20, &mut cur, &mut paths, &mut sw, 20);
        assert_eq!(cur, Some(tailnet_road()), "stayed on the lossy LAN: {sw:?}");
        assert!(sw.last().is_some_and(|(t, _)| *t <= 40), "left the LAN at {sw:?}, want within 20 s of the loss");
    }

    #[test]
    fn a_lossy_lan_competes_on_cost_and_takes_the_link_back() {
        // On the LAN, 4 ms, busy, when it starts losing 30%: the link moves
        // to the clean tailnet (6 ms) after the hold. The LAN recovers, and
        // once its last minute's losses are under 6% the link returns.
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let mut cur = Some(lan());
        let mut sw = Vec::new();
        let mut paths = vec![(lan(), Sim::new(4, 100, 0.0)), (tailnet_road(), Sim::new(6, 1, 0.0))];
        run(&sel, start, 10, &mut cur, &mut paths, &mut sw, 0);
        paths[0].1.loss = 0.3;
        run(&sel, start, 20, &mut cur, &mut paths, &mut sw, 10);
        assert_eq!(cur, Some(tailnet_road()), "stayed on the lossy LAN: {sw:?}");
        paths[0].1.loss = 0.0;
        run(&sel, start, 90, &mut cur, &mut paths, &mut sw, 30);
        assert_eq!(cur, Some(lan()), "did not return to the LAN: {sw:?}");
        assert_eq!(sw.len(), 2, "{sw:?}");
    }

    #[test]
    fn a_lan_that_keeps_losing_does_not_take_the_link_back() {
        // On the LAN, 4 ms, busy and clean for a minute; then it loses 30%,
        // and while it carries only probes it loses one in three. The link
        // moves to the tailnet (6 ms) and stays there: the clean minute
        // before must not make the lossy LAN look good enough to return to.
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let mut cur = Some(lan());
        let mut sw = Vec::new();
        let mut paths = vec![(lan(), Sim::new(4, 100, 0.0)), (tailnet_road(), Sim::new(6, 1, 0.0))];
        run(&sel, start, 60, &mut cur, &mut paths, &mut sw, 0);
        for i in 60..180u64 {
            let busy = cur == Some(lan());
            let s = &mut paths[0].1;
            s.pps = if busy { 100 } else { 1 };
            s.loss = if busy { 0.3 } else if i % 3 == 0 { 1.0 } else { 0.0 };
            run(&sel, start, 1, &mut cur, &mut paths, &mut sw, i);
        }
        assert_eq!(sw.len(), 1, "{sw:?}");
        assert_eq!(cur, Some(tailnet_road()), "{sw:?}");
    }

    #[test]
    fn a_shared_lossy_line_does_not_bounce_between_its_roads() {
        // Direct 118 ms and tailnet 125 ms cross the same line, and each
        // loses 4% of what it carries; the road that carries only probes
        // loses one in 25. In ten minutes the link changes road at most once
        // after its first choice.
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let mut cur = None;
        let mut sw = Vec::new();
        let mut paths = vec![(direct(), Sim::new(118, 1, 0.0)), (tailnet_road(), Sim::new(125, 1, 0.0))];
        for i in 0..600u64 {
            for (k, (p, s)) in paths.iter_mut().enumerate() {
                let busy = cur.as_ref() == Some(&*p);
                s.pps = if busy { 200 } else { 1 };
                s.loss = if busy {
                    0.04
                } else if (i + 12 * k as u64) % 25 == 0 {
                    1.0
                } else {
                    0.0
                };
            }
            run(&sel, start, 1, &mut cur, &mut paths, &mut sw, i);
        }
        assert!(sw.len() <= 2, "{} moves in ten minutes: {sw:?}", sw.len());
    }

    #[test]
    fn a_direct_path_about_as_fast_takes_over_from_a_relay() {
        // On a relay 66 ms with direct 62 ms beside it, both clean: the link
        // moves to direct after the hold and stays. A relay must be clearly
        // faster to take the link back: at 45 ms it is not, at 30 ms it is.
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let mut cur = Some(relay());
        let mut sw = Vec::new();
        let mut paths = vec![(relay(), Sim::new(66, 50, 0.0)), (direct(), Sim::new(62, 1, 0.0))];
        run(&sel, start, 40, &mut cur, &mut paths, &mut sw, 0);
        assert_eq!(sw.len(), 1, "{sw:?}");
        assert_eq!(cur, Some(direct()));
        assert!(sw[0].0 <= 12, "moved after {}s, want within 12s", sw[0].0);
        paths[0].1 = Sim::new(45, 1, 0.0);
        run(&sel, start, 30, &mut cur, &mut paths, &mut sw, 40);
        assert_eq!(cur, Some(direct()), "{sw:?}");
        paths[0].1 = Sim::new(30, 1, 0.0);
        run(&sel, start, 30, &mut cur, &mut paths, &mut sw, 70);
        assert_eq!(cur, Some(relay()), "{sw:?}");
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

    /// Two connections share the direct path; it dies. Their counters run on
    /// their own, and the idle one's sent count passes the busy one's, which
    /// once made the path look alive until iroh abandoned it.
    #[test]
    fn overlapping_connections_add_up() {
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let ms = Duration::from_millis;
        let (busy, idle, other) = ((1, PathId::ZERO), (2, PathId::ZERO), (1, PathId::ZERO));
        let mut moved = None;
        for sec in 0u64..12 {
            let now = start + Duration::from_secs(sec);
            // Direct works for 4 s, then hears nothing.
            let rx = sec.min(4);
            let busy_s = Sample { rtt: ms(20), rtt_sample: ms(20), sent: 1000 + sec, lost: 0, received: 1000 + rx };
            let idle_s = Sample { rtt: ms(20), rtt_sample: ms(20), sent: 900 + 40 * sec, lost: 0, received: 900 + rx };
            let relay_s = Sample { rtt: ms(60), rtt_sample: ms(60), sent: 10 + sec, lost: 0, received: 10 + sec };
            let observed = sel.combine(
                now,
                HashMap::from([
                    (direct(), vec![(busy, busy_s), (idle, idle_s)]),
                    (relay(), vec![(other, relay_s)]),
                ]),
            );
            let total = observed.iter().find(|(p, _)| *p == direct()).unwrap().1;
            assert_eq!(total.received, 1900 + 2 * rx, "direct received at {sec} s");
            if let Some(next) = sel.decide(now, Some(&direct()), observed) {
                moved = Some((sec, next));
                break;
            }
        }
        let (sec, next) = moved.expect("never left the dead direct path");
        assert_eq!(next, relay());
        assert!(sec <= 4 + 3, "left the dead direct path after {sec} s");
    }

    fn record(sel: &KongPathSelector) -> MoveRecord {
        let st = sel.state.lock().unwrap();
        st.links.get(&None).and_then(|l| l.record.clone()).expect("no move recorded")
    }

    #[test]
    fn each_move_records_why_and_what_both_paths_measured() {
        // First: the link had no path.
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let mut cur = None;
        let mut sw = Vec::new();
        let mut paths = vec![(direct(), Sim::new(40, 500, 0.13)), (relay(), Sim::new(60, 1, 0.0))];
        run(&sel, start, 1, &mut cur, &mut paths, &mut sw, 0);
        let r = record(&sel);
        assert_eq!((r.reason, r.left.is_none(), r.taken.0.clone()), (MoveReason::First, true, direct()));

        // Cheaper: the lossy direct path gives way to the clean relay after
        // the hold, and the record names both.
        run(&sel, start, 29, &mut cur, &mut paths, &mut sw, 1);
        assert_eq!(cur, Some(relay()), "{sw:?}");
        let r = record(&sel);
        assert_eq!(r.reason, MoveReason::Cheaper);
        assert_eq!(r.hold, SWITCH_HOLD);
        let (left, lm) = r.left.clone().expect("left path");
        assert_eq!((left, lm.kind), (direct(), PathKind::Direct));
        assert!(lm.loss > 0.1, "left path loss {}", lm.loss);
        assert_eq!((r.taken.0.clone(), r.taken.1.kind), (relay(), PathKind::Relay));
        assert!(r.taken.1.cost() <= lm.cost() * SWITCH_MARGIN);

        // Dead: the relay stops answering and the link moves at once.
        paths[0].1.loss = 0.0;
        paths[1].1.alive = false;
        run(&sel, start, 8, &mut cur, &mut paths, &mut sw, 30);
        assert_eq!(cur, Some(direct()), "{sw:?}");
        let r = record(&sel);
        assert_eq!((r.reason, r.hold), (MoveReason::Dead, Duration::ZERO));
        let (left, lm) = r.left.expect("left path");
        assert_eq!((left, lm.alive), (relay(), false));
    }

    #[test]
    fn a_move_to_the_lan_records_lan() {
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let mut cur = Some(tailnet_road());
        let mut sw = Vec::new();
        let mut paths = vec![(tailnet_road(), Sim::new(4, 50, 0.0))];
        run(&sel, start, 5, &mut cur, &mut paths, &mut sw, 0);
        paths.push((lan(), Sim::new(8, 1, 0.0)));
        run(&sel, start, 10, &mut cur, &mut paths, &mut sw, 5);
        assert_eq!(cur, Some(lan()), "{sw:?}");
        let r = record(&sel);
        assert_eq!(r.reason, MoveReason::Lan);
        let (left, lm) = r.left.expect("left path");
        assert_eq!((left, lm.alive), (tailnet_road(), true));
    }

    #[test]
    fn moves_are_kept_per_device() {
        let sel = KongPathSelector::default();
        let (a, b) = (SecretKey::from_bytes(&[1; 32]).public(), SecretKey::from_bytes(&[2; 32]).public());
        let start = Instant::now();
        let observed = vec![(direct(), Sim::new(20, 1, 0.0).tick(None))];
        assert_eq!(sel.decide_link(start, Some(a), None, observed), Some(direct()));
        assert_eq!(sel.last_move(&a).map(|r| r.reason), Some(MoveReason::First));
        assert!(sel.last_move(&b).is_none());
    }
}
