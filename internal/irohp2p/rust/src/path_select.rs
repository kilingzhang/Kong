//! Kong's path selector: the link's paths are measured, not ranked.
//!
//! Each side chooses the path it sends on, its acknowledgements included, so
//! what it judges is its own way out: whether what it sent on a path is
//! answered, and when. How the other side does on that path is for the other
//! side to judge: on 2026-12-24 two relays carried a device in China well to
//! one in Japan and choked the other way.
//!
//! The link takes the path that is answered soonest. How much a path carries does
//! not count here: large data has a path of its own (see `large_data`), and only
//! a device that shows its screen has the link take a path for what it carries
//! (see `KongPathSelector::carry_screen`).
//!
//! A path's cost is `RTT x (1 + 16 x loss)`, and that of a relay `1.5 x RTT`
//! (see `RELAY_WEIGHT`). At 13% loss a path costs about three times its delay: a
//! line that drops one packet in eight loses most of its throughput and stalls on
//! every retransmission, so a relay with up to about 1.6 times the delay is the
//! better road. A relay itself runs over TCP and loses nothing on its way. The packets
//! missing there are those of a burst larger than its queue, and large data
//! leaves in bursts: on 2026-12-25 files lost 40% of theirs on a relay that
//! answered every small request in 180 ms.
//!
//! The RTT of a direct or tailnet path is the lowest sample of the last 10 s.
//! Samples only ever run late: a stall, an acknowledgement that waited behind
//! the congestion window of a lossy path, or one lost on its way back all add
//! delay, and a path that carries only a probe a second would take about 12 s
//! to shed one late sample from a smoothed RTT. The lowest sample is the path's
//! own delay; what the losses cost is counted by the loss term. A relay runs
//! over TCP, where a loss shows as delay, so it is judged by how late most of
//! its answers come (see `RELAY_WINDOW`). A silent path is at least as slow as
//! its silence is long (see `DEAD_AFTER`).
//!
//! Every sample includes the way back over the path the other side selected,
//! the same for all paths, and what holds that up makes all of them late at the
//! same moment. So a relay is compared with the quickest path of the same
//! moment (see `History::compare`), and with the round trips the paths would
//! have on their own (see `round_trip_estimate`).
//!
//! The current path's loss is read over at least 20 packets, so a quiet link
//! does not leave on one lost probe. A candidate's loss is read over the last
//! minute and counts in full, so a path that carries only probes does not look
//! cleaner than it is, and what a path lost while it carried the link counts for
//! a minute after the link left it.
//!
//! The link moves to another path only when that path has been at least 20%
//! cheaper for 10 s, or much cheaper for less (see `SOONER`), and at once when
//! the current path dies. A path that turns cheaper while another is already
//! waiting does not restart the wait, nor does a lapse of up to 5 s in the
//! waiting path's lead (see `SWITCH_GRACE`). A path at least 20% cheaper than
//! the waiting one, and seen for 5 s (see `SETTLED_AFTER`), takes its place in
//! the same wait. A move does not restart the wait for a better road either:
//! when the path just moved to turns out worse than a third one within 5 s, the
//! link moves on without another hold, but never straight back. Each move
//! doubles the hold before the next, up to `MAX_HOLD`, and the hold returns to
//! `SWITCH_HOLD` after `HOLD_RESET_AFTER` without a move: each move restarts the
//! congestion controller on the new road, so two roads that keep trading places
//! cost more in moves than the better of them gains. Direct, tailnet and relay
//! paths compete on cost, so a relay carries the traffic whenever it is clearly
//! the better road, for example beside a direct line that loses packets.
//!
//! A path that carries nothing looks fast, so a path is also judged by how it
//! did under the link's traffic: what it measured when the link left it counts
//! for a while after (see `LEFT_COUNTS_FOR` and `DRAINS_WITHIN`), and a path
//! taken because it looked cheaper is on trial for its first seconds (see
//! `TRIAL`). What it did while large data was on it is the doing of that, and
//! counts for as long as it is (see `KongPathSelector::carries_large`).
//!
//! While a device shows its screen, the link stays on the path chosen for that
//! as long as it answers, and moves to it at once.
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
//! iroh asks the selector on every path event and, with Kong's patch, once a
//! second; see `KONG-PATCHES.md` in Kong's iroh fork. The raw RTT sample comes
//! from Kong's patch to noq; see `KONG-PATCHES.md` in Kong's noq fork.

use std::collections::{HashMap, VecDeque};
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

use iroh::endpoint::transports::{
    FourTuple, PathSelection, PathSelectionContext, PathSelectionData, PathSelector,
};
use iroh::endpoint::PathId;
use iroh::{EndpointId, TransportAddr};

use crate::large_data::LargeRoad;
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
/// A relay is judged by what nine of ten of its answers over this window stay
/// under, not by its quickest. A relay carries the link over TCP, so what it
/// loses shows as delay and never as loss: on 2026-12-24 one with samples between
/// 120 ms and 4 s looked like a 129 ms road, and links kept moving to it from a
/// steady 230 ms one. By the middle of its answers it looked as good most of the
/// time, for every third or fourth of them came 400 ms late.
pub(crate) const RELAY_WINDOW: Duration = Duration::from_secs(90);
/// How often every path is probed. A path without an answer for longer than
/// `SILENCE_IS_DELAY` is at least that late, whatever its last sample said.
const PROBE_EVERY: Duration = Duration::from_secs(1);
const SILENCE_IS_DELAY: Duration = Duration::from_millis(1500);
/// A path whose quickest answer of the last seconds took longer than usual has
/// become slower: its usual delay would show that only after a tenth of
/// `RELAY_WINDOW`.
const SLOWED_WITHIN: Duration = Duration::from_secs(5);
/// A road that costs at most this fraction of the current one, and saves at
/// least this many seconds of cost, waits only this long, however often the link
/// moved lately. The longer holds are for roads that are about as good; they
/// kept links on a road with seconds of delay for up to 160 s.
const SOONER: [(f64, f64, Duration); 2] = [(0.5, 0.1, SWITCH_HOLD), (0.25, 0.5, Duration::from_secs(3))];
/// What a path's delay was while it carried the link counts for this long
/// after the link left it for another, doubled each time that happens again, up
/// to `LEFT_COUNTS_AT_MOST`, until it carries the link for `HOLD_RESET_AFTER`. A
/// path that carries nothing looks fast: on 2026-12-24 a relay measured 80 ms
/// idle and 3.8 s twenty seconds after the link had moved to it, and took the
/// link back whenever it had drained. Links moved up to 64 times an hour. A path
/// that died under the link counts as `DEAD_AFTER` late, from its second death
/// on: a relay that worked well for a minute and then went silent took the link
/// back every time.
const LEFT_COUNTS_FOR: Duration = Duration::from_secs(120);
const LEFT_COUNTS_AT_MOST: Duration = Duration::from_secs(1800);
/// A path slow from the link's own traffic is fast again this soon after the
/// link left it, or within three times as long as it was late: what was under
/// way there has to arrive first. One that stays slow for longer had a trouble of
/// its own, and is believed once it is over.
const DRAINS_WITHIN: Duration = Duration::from_secs(15);
/// A path the link moved to because it looked cheaper is on trial for this
/// long. Once it costs `WORSE` times what the link had before, the link goes
/// back to that path.
const TRIAL: Duration = Duration::from_secs(30);
/// A trial is judged from this long after the move, by the samples since.
const TRIAL_FROM: Duration = Duration::from_secs(3);
const TRIAL_SAMPLES: usize = 3;
const WORSE: f64 = 1.25;
/// A path is dead once this much time went by without an answer on it while
/// other paths were answered: about six lost packets in a row; iroh abandons a
/// path that hears nothing after 6 s. Every path is probed each second and each
/// probe is acknowledged, over the path the other side selected, so an answer
/// says that this side's way out works, which is all it selects a path for. What
/// comes in over a path says how the other side's way does: on 2026-12-24 two
/// relays carried a device in China well to one in Japan and choked the other
/// way, and the one in China called them dead 20 times in two hours. What comes
/// in counts only while nothing is answered on any path: then the path the
/// answers take has failed. When every path is silent at once, this device's own
/// network stalled, no time counts, and a move would gain nothing.
///
/// Silence is delay: a dead path is left at once, but not for one known to be
/// slower than the silence is long. A relay that chokes stops for seconds at a
/// time, and each such stop moved the link to one that choked more.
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
/// The selector is asked once a second and on every path event; what it counts
/// per second it takes this far apart.
const LOOK_EVERY: Duration = Duration::from_millis(500);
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
    matches!(path, FourTuple::Ip { remote, .. } if is_lan(&TransportAddr::Ip(*remote)))
}

pub(crate) fn is_lan(remote: &TransportAddr) -> bool {
    let TransportAddr::Ip(remote) = remote else {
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
    /// Rises when a packet sent on this path turns out to have arrived.
    pub answers: u64,
    /// Acknowledgements that came in over this path. The other side sends them
    /// all over the path it selected.
    pub acks: u64,
}

impl Sample {
    fn from_stats(s: &iroh::endpoint::PathStats) -> Self {
        Sample {
            rtt: s.rtt,
            rtt_sample: s.rtt_sample,
            sent: s.sent_packets.saturating_sub(s.sent_plpmtud_probes),
            lost: s.lost_packets.saturating_sub(s.lost_plpmtud_probes),
            received: s.udp_rx.datagrams,
            answers: 0,
            acks: s.frame_rx.acks + s.frame_rx.path_acks,
        }
    }
}

#[derive(Debug)]
struct History {
    first_seen: Instant,
    last_seen: Instant,
    /// When something last came in over the path.
    heard: Instant,
    /// How long nothing sent on it was answered while something was on other
    /// paths, and how long nothing came in over it while something did there
    /// (see `DEAD_AFTER`).
    unanswered: Duration,
    unheard: Duration,
    last: Sample,
    samples: VecDeque<(Instant, Sample)>,
    /// RTT samples of the window, rising from the front: the front is the
    /// lowest, and a sample is dropped once a lower one comes after it.
    rtt_floor: VecDeque<(Instant, Duration)>,
    /// How much later than the quickest path of the link it was answered, over
    /// `RELAY_WINDOW`, whether large data was on it then, and how soon the quickest
    /// path was at its best.
    behind: VecDeque<(Instant, Duration, bool)>,
    quickest: Duration,
    /// Whether large data is on it.
    large: bool,
}

impl History {
    fn new(now: Instant, s: Sample) -> Self {
        let mut h = History {
            first_seen: now,
            last_seen: now,
            heard: now,
            unanswered: Duration::ZERO,
            unheard: Duration::ZERO,
            last: s,
            samples: VecDeque::from([(now, s)]),
            rtt_floor: VecDeque::new(),
            behind: VecDeque::new(),
            quickest: Duration::ZERO,
            large: false,
        };
        h.record_rtt(now, s.rtt_sample);
        h
    }

    fn record(&mut self, now: Instant, s: Sample, look: &Look) {
        let silent = |news: bool, elsewhere: bool, before: Duration| match (news, elsewhere) {
            (true, _) => Duration::ZERO,
            (false, true) => before + look.since,
            (false, false) => before,
        };
        self.unanswered = silent(s.answers != self.last.answers, look.answers, self.unanswered);
        self.unheard = silent(s.received != self.last.received, look.sounds, self.unheard);
        if s.received != self.last.received {
            self.heard = now;
        }
        self.last = s;
        self.last_seen = now;
        self.record_rtt(now, s.rtt_sample);
        if self.samples.back().is_none_or(|(t, _)| now.duration_since(*t) >= LOOK_EVERY) {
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
    /// full, and at least `when_left`, the loss it had when the link left it
    /// within that window. Read over twenty packets, the ten probes of a path that
    /// carries nothing else looked half as lossy, so a second path sharing a
    /// lossy line (the LAN address beside the public one) looked clean until
    /// the link moved to it, and the move to a clean road waited another
    /// hold. Read over the window alone, a path that turned lossy after a
    /// clean minute looked clean enough to return to at once.
    fn candidate_loss(&self, when_left: f64) -> f64 {
        self.loss_over(CANDIDATE_WINDOW, 1).max(when_left)
    }

    /// The path's counters at the start of the window.
    fn since(&self, window: Duration) -> (Instant, Sample) {
        let oldest = self.samples.iter().find(|(t, _)| self.last_seen.duration_since(*t) <= window);
        *oldest.or(self.samples.back()).unwrap_or(&(self.last_seen, self.last))
    }

    fn loss_over(&self, window: Duration, min_sample: u64) -> f64 {
        let (_, oldest) = self.since(window);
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

    /// How long its last answer took, or how long it has been waited for.
    fn answered_in(&self) -> Duration {
        if self.unanswered > SILENCE_IS_DELAY { self.last.rtt_sample.max(self.unanswered) } else { self.last.rtt_sample }
    }

    /// Notes how much later than the quickest path of the link it was answered.
    fn compare(&mut self, now: Instant, quickest: Duration, at_best: Duration) {
        self.quickest = at_best;
        self.behind.push_back((now, self.answered_in().saturating_sub(quickest), self.large));
        while self.behind.front().is_some_and(|(t, ..)| now.duration_since(*t) > RELAY_WINDOW) {
            self.behind.pop_front();
        }
    }

    /// The delay a path is judged by: a relay's usual one (see `RELAY_WINDOW`),
    /// any other path's lowest sample in the window. Before the first sample,
    /// and on a path that has had none for a whole window, the smoothed RTT.
    fn rtt(&self, kind: PathKind) -> Duration {
        if kind == PathKind::Relay { self.usual_rtt() } else { self.lowest_rtt() }
    }

    fn lowest_rtt(&self) -> Duration {
        self.rtt_floor.front().map_or(self.last.rtt, |(_, r)| *r)
    }

    /// How much later than the quickest path it was answered since then, as long as
    /// large data was on it if it is now, and was not if it is not.
    fn behind_since(&self, since: Instant) -> Vec<Duration> {
        let alike = self.behind.iter().filter(|(t, _, large)| *t > since && *large == self.large);
        alike.map(|(_, late, _)| *late).collect()
    }

    /// What nine of ten answers of `RELAY_WINDOW` stayed under, or every one of
    /// `SLOWED_WITHIN` when that is more, without what held up the answers of
    /// every path.
    fn usual_rtt(&self) -> Duration {
        let since = |window| self.last_seen.checked_sub(window).unwrap_or(self.first_seen);
        let slowed = self.behind_since(since(SLOWED_WITHIN)).into_iter().min();
        let usual = usual(self.behind_since(since(RELAY_WINDOW)));
        usual.max(slowed).map_or(self.lowest_rtt(), |late| self.quickest + late)
    }

    /// The same since then, once there are `TRIAL_SAMPLES`.
    fn usual_rtt_since(&self, since: Instant) -> Option<Duration> {
        let samples = self.behind_since(since);
        let enough = samples.len() >= TRIAL_SAMPLES;
        usual(samples).filter(|_| enough).map(|late| self.quickest + late)
    }

    /// How far the usual RTT is above the lowest.
    fn runs_late(&self) -> Duration {
        self.usual_rtt().saturating_sub(self.lowest_rtt())
    }

    /// How long the path has given no sign of life (see `DEAD_AFTER`);
    /// `answers_come` says whether anything is answered on any path.
    fn silent(&self, answers_come: bool) -> Duration {
        if answers_come { self.unanswered } else { self.unheard }
    }
}

/// What nine of ten samples stay under.
fn usual(mut samples: Vec<Duration>) -> Option<Duration> {
    let nine_of_ten = samples.len() * 9 / 10;
    (!samples.is_empty()).then(|| *samples.select_nth_unstable(nine_of_ten).1)
}

/// What came in on a link's paths since the selector last looked, on any of
/// them, and how long ago that was: at most the time between two probes, so that
/// a pause of the whole device is no silence of a path.
struct Look {
    since: Duration,
    answers: bool,
    sounds: bool,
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
    /// `RTT x (1 + 16 x loss)` in seconds, and for a relay `RTT x RELAY_WEIGHT`.
    pub(crate) fn cost(&self) -> f64 {
        self.cost_at(self.rtt)
    }

    /// What the path would cost with this RTT.
    fn cost_at(&self, rtt: Duration) -> f64 {
        let weight = if self.kind == PathKind::Relay { RELAY_WEIGHT } else { 1.0 + LOSS_WEIGHT * self.loss };
        weight * rtt.as_secs_f64().max(0.000_1)
    }
}

/// The round trip a path would have if both directions used it, twice its way
/// out: `measured` is its way out plus the way back of the path the answers
/// take, whose own lowest round trip is `answers_path`. Never less than half of
/// what was measured: beside a very slow path the difference is noise, and with
/// a fixed floor every path read 1 ms, so any of them was taken for the best.
fn round_trip_estimate(measured: Duration, answers_path: Duration) -> Duration {
    (measured * 2).saturating_sub(answers_path).max(measured / 2)
}

#[derive(Debug)]
struct LastMove {
    at: Instant,
    left: FourTuple,
    to: FourTuple,
    /// While the path taken is on trial, the path to go back to and what it cost
    /// by its RTT as measured; the way back is the same for both. It is the path
    /// left, unless that one was on trial itself.
    trial: Option<(FourTuple, f64)>,
    /// When the wait that ended in this move began, and the hold it had.
    waited_since: Instant,
    held: Duration,
}

/// Why the link moved to another path.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum MoveReason {
    /// The link had no path yet.
    First,
    /// The current path was silent for `DEAD_AFTER`, or went away.
    Dead,
    /// A LAN path answered, and every other road counts as gone.
    Lan,
    /// This device shows its screen, and the path was chosen for that (see
    /// `KongPathSelector::carry_screen`).
    Screen,
    /// Another path cost at least 20% less for the whole hold.
    Cheaper,
    /// The path just taken did worse than the one before (see `TRIAL`).
    Worse,
}

impl MoveReason {
    pub(crate) fn as_str(self) -> &'static str {
        match self {
            MoveReason::First => "first",
            MoveReason::Dead => "dead",
            MoveReason::Lan => "lan",
            MoveReason::Screen => "screen",
            MoveReason::Cheaper => "cheaper",
            MoveReason::Worse => "worse",
        }
    }
}

/// The last move of one link, for its journal: why, and what the path left
/// and the path taken measured when the selector decided. The RTTs are the
/// round trips they would have, as compared (see `round_trip_estimate`).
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

/// What a path measured when the link left it for another.
#[derive(Debug)]
struct Left {
    at: Instant,
    /// The round trip it had then (see `round_trip_estimate`).
    rtt: Duration,
    loss: f64,
    /// How often in a row it was left, and whether it was dead.
    times: u32,
    died: bool,
    /// Whether the link's own traffic made it slow: it was twice as fast within `drains`,
    /// or did not stand its trial.
    drained: bool,
}

impl Left {
    /// How soon the path is fast again when the link's own traffic made it slow.
    fn drains(&self) -> Duration {
        DRAINS_WITHIN.max(self.rtt * 3)
    }

    /// Whether this still counts (see `LEFT_COUNTS_FOR`).
    fn counts(&self, now: Instant) -> bool {
        let doubled = |n: u32| (LEFT_COUNTS_FOR * 2u32.pow(n.min(8))).min(LEFT_COUNTS_AT_MOST);
        let long = match self.times {
            1 if self.died => Duration::ZERO,
            n if self.died => doubled(n - 2),
            n if self.drained => doubled(n - 1),
            _ => self.drains(),
        };
        now.duration_since(self.at) < long
    }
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
    /// What the paths measured that the link left for another.
    left: HashMap<FourTuple, Left>,
    /// The paths the link may take to carry the screen, and until when.
    screen: Option<(Vec<TransportAddr>, Instant)>,
    /// The paths large data is on, and until when they are slow from it.
    large: HashMap<TransportAddr, Instant>,
    /// When the selector last looked, and when it last found an answer.
    looked_at: Option<Instant>,
    answered_at: Option<Instant>,
    /// The path the other side selected: its acknowledgements come over it.
    answers_over: Option<FourTuple>,
    /// A path the link left while nothing was answered on any path, and its
    /// count of answers then: it died, or only the way the answers took did. The
    /// answers over the other side's next path tell.
    doubted: Option<(FourTuple, u64)>,
}

impl LinkState {
    /// The paths the link may take to carry the screen; none when it may take any.
    fn screen_paths(&self, now: Instant) -> &[TransportAddr] {
        self.screen.as_ref().filter(|(_, until)| now < *until).map_or(&[], |(paths, _)| paths)
    }

    /// The hold a wait that starts now has.
    fn hold(&self, now: Instant) -> Duration {
        match self.moved_at {
            Some(at) if now.duration_since(at) < HOLD_RESET_AFTER => self.next_hold.max(SWITCH_HOLD),
            _ => SWITCH_HOLD,
        }
    }

    /// Settles whether a doubted path died, once answers come again; `h` is what
    /// it did since, None when it is gone.
    fn settle_doubt(&mut self, now: Instant, h: impl Fn(&FourTuple) -> Option<(u64, Duration)>) {
        let Some((path, answers)) = self.doubted.take() else { return };
        match h(&path) {
            Some((since, _)) if since > answers => {}
            Some((_, unanswered)) if unanswered < DEAD_AFTER => self.doubted = Some((path, answers)),
            _ => self.died(now, &path),
        }
    }

    /// Notes that a path died while it carried the link. The next move waits
    /// longer.
    fn died(&mut self, now: Instant, path: &FourTuple) {
        self.leaves(now, path, DEAD_AFTER, 0.0).died = true;
        self.moved(now);
    }

    /// Notes what a path measured when the link leaves it for another. One
    /// that carried the link for `HOLD_RESET_AFTER` starts over.
    fn leaves(&mut self, now: Instant, path: &FourTuple, rtt: Duration, loss: f64) -> &mut Left {
        self.left.retain(|_, l| now.duration_since(l.at) < 2 * LEFT_COUNTS_AT_MOST);
        let served = self.record.as_ref().is_some_and(|r| now.duration_since(r.at) >= HOLD_RESET_AFTER);
        let times = 1 + if served { 0 } else { self.left.get(path).map_or(0, |l| l.times) };
        let left = Left { at: now, rtt, loss, times, died: false, drained: false };
        self.left.entry(path.clone()).insert_entry(left).into_mut()
    }

    /// The link goes back to a path it left for one that did worse: it had not
    /// done badly.
    fn returns(&mut self, path: &FourTuple) {
        if let Some(l) = self.left.get_mut(path) {
            l.times = l.times.saturating_sub(1);
        }
        self.left.retain(|_, l| l.times > 0);
    }

    /// Takes the round trip that a path the link may have left has now.
    fn sampled(&mut self, now: Instant, path: &FourTuple, rtt: Duration) {
        if let Some(l) = self.left.get_mut(path) {
            l.drained |= !rtt.is_zero() && rtt * 2 <= l.rtt && now.duration_since(l.at) < l.drains();
        }
    }

    /// What a path did under the link's traffic when the link left it, while
    /// that counts: its round trip and loss.
    fn when_left(&self, now: Instant, path: &FourTuple) -> Option<(Duration, f64)> {
        self.left.get(path).filter(|l| l.counts(now)).map(|l| (l.rtt, l.loss))
    }

    /// The loss a path had when the link left it within `CANDIDATE_WINDOW`.
    fn loss_when_left(&self, now: Instant, path: &FourTuple) -> f64 {
        self.left.get(path).filter(|l| now.duration_since(l.at) <= CANDIDATE_WINDOW).map_or(0.0, |l| l.loss)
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
    /// Since when it has been cheap enough to wait less (see `SOONER`).
    sooner: [Option<Instant>; SOONER.len()],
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
    /// The path large data takes to each device.
    large: Mutex<HashMap<EndpointId, Arc<Mutex<LargeRoad<TransportAddr>>>>>,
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
                alive: now.duration_since(h.heard) < DEAD_AFTER,
                settled: now.duration_since(h.first_seen) >= SETTLED_AFTER,
            })
        })
    }

    /// What is known of the path large data takes to a device.
    pub(crate) fn large_road(&self, link: EndpointId) -> Arc<Mutex<LargeRoad<TransportAddr>>> {
        self.large.lock().unwrap().entry(link).or_default().clone()
    }

    /// Has the link to a device take none but these paths until then, as long as one of
    /// them answers. Without any the selector chooses among all.
    pub(crate) fn carry_screen(&self, link: EndpointId, paths: Vec<TransportAddr>, until: Instant) {
        self.state.lock().unwrap().links.entry(Some(link)).or_default().screen = Some((paths, until));
    }

    /// Notes that large data is on a path of the link to a device, and until when
    /// the path is slow from it.
    pub(crate) fn carries_large(&self, link: Option<EndpointId>, path: &TransportAddr, until: Instant) {
        self.state.lock().unwrap().links.entry(link).or_default().large.insert(path.clone(), until);
    }

    /// The first of the paths the link to a device may take to carry the screen, if any.
    pub(crate) fn carries_screen(&self, link: &EndpointId, now: Instant) -> Option<TransportAddr> {
        self.state.lock().unwrap().links.get(&Some(*link)).and_then(|l| l.screen_paths(now).first().cloned())
    }

    /// How soon the quickest answer of the last seconds came over the path to
    /// `remote` of the link to `link`, how much later than that of the link's
    /// quickest path at best, and how long it has been silent while others were
    /// not; None when it counts as dead. A path not seen yet has the RTT `new`.
    pub(crate) fn answers(
        &self,
        link: &EndpointId,
        remote: &TransportAddr,
        new: Duration,
    ) -> Option<(Duration, Duration, Duration)> {
        let st = self.state.lock().unwrap();
        let of_link = |path: &FourTuple| !matches!(path, FourTuple::Relay { endpoint_id, .. } if endpoint_id != link);
        let is_it = |path: &FourTuple| path.remote() == *remote && of_link(path);
        let mut seen = st.history.iter().filter(|(path, _)| is_it(path)).map(|(_, h)| h).peekable();
        if seen.peek().is_none() {
            return Some((new, Duration::ZERO, Duration::ZERO));
        }
        let least_behind = |h: &History| h.behind.iter().map(|(_, by, _)| *by).min().unwrap_or_default();
        let alive = seen.filter(|h| h.unanswered < DEAD_AFTER);
        alive.map(|h| (h.lowest_rtt(), least_behind(h), h.unanswered)).min()
    }

    /// Adds up each network path's samples over the connections it is on:
    /// the counters gain what each connection's moved since it was last
    /// seen, and one answer for each new RTT sample; the smoothed RTT is the
    /// busiest connection's, the raw RTT sample the lowest.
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
                total.acks += s.acks.saturating_sub(before.acks);
                total.answers += u64::from(s.rtt_sample != before.rtt_sample);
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
        let State { history, pending, links, seen, totals } = &mut *guard;
        let link_state = links.entry(link).or_default();
        let observed: Vec<(FourTuple, PathKind, Sample)> =
            observed.into_iter().filter_map(|(path, s)| classify(&path).map(|kind| (path, kind, s))).collect();
        let last = |path: &FourTuple| history.get(path).map(|h| h.last).unwrap_or_default();
        let look = Look {
            since: link_state.looked_at.map_or(Duration::ZERO, |t| now.duration_since(t).min(PROBE_EVERY)),
            answers: observed.iter().any(|(p, _, s)| s.answers != last(p).answers),
            sounds: observed.iter().any(|(p, _, s)| s.received != last(p).received),
        };
        let new_acks = observed.iter().map(|(p, _, s)| (s.acks.saturating_sub(last(p).acks), p));
        if let Some((1.., path)) = new_acks.max_by_key(|(n, _)| *n) {
            link_state.answers_over = Some(path.clone());
        }
        link_state.looked_at = Some(now);
        if look.answers {
            link_state.answered_at = Some(now);
        }
        let mut paths: Vec<(FourTuple, PathKind)> = Vec::with_capacity(observed.len());
        link_state.large.retain(|_, until| now < *until);
        for (path, kind, sample) in observed {
            history
                .entry(path.clone())
                .and_modify(|h| h.record(now, sample, &look))
                .or_insert_with(|| History::new(now, sample));
            paths.push((path, kind));
        }
        history.retain(|_, h| now.duration_since(h.last_seen) < FORGET_AFTER);
        // A path is judged against the others at the same moment: what holds up
        // the way back, which they share, makes all of them late.
        let answered = |h: &&History| !h.last.rtt_sample.is_zero();
        let of_link = || paths.iter().filter_map(|(p, _)| history.get(p)).filter(answered);
        let quickest = of_link().map(History::answered_in).min();
        let at_best = of_link().map(History::lowest_rtt).min();
        if let (Some(quickest), Some(at_best)) = (quickest, at_best) {
            for (path, _) in &paths {
                if let Some(h) = history.get_mut(path).filter(|h| !h.last.rtt_sample.is_zero()) {
                    h.large = link_state.large.keys().any(|large| path.remote() == *large);
                    h.compare(now, quickest, at_best);
                }
            }
        }
        seen.retain(|path, _| history.contains_key(path));
        totals.retain(|path, _| history.contains_key(path));

        let answers_come = link_state.answered_at.is_some_and(|t| now.duration_since(t) < DEAD_AFTER);
        let is_there = |path: &FourTuple| paths.iter().any(|(p, _)| p == path);
        link_state.settle_doubt(now, |path| {
            let h = history.get(path).filter(|_| is_there(path))?;
            Some((h.last.answers, h.unanswered))
        });

        // Each side sends its acknowledgements on its own selected path, so
        // every RTT measured here is a path's own way out plus the same way back:
        // that of the path the answers take. What every path runs late by is
        // late on that way back.
        let answers_path = link_state.answers_over.as_ref().filter(|p| is_there(p)).or(current);
        let answers_rtt = answers_path.and_then(|p| history.get(p)).map(History::lowest_rtt);
        let alive = |h: &&History| h.silent(answers_come) < DEAD_AFTER;
        let shared = paths.iter().filter_map(|(p, _)| history.get(p)).filter(alive).map(History::runs_late).min();
        let own = |measured: Duration, late: Duration| match answers_rtt {
            Some(rtt) => round_trip_estimate(measured.saturating_sub(late), rtt),
            None => measured,
        };
        let round_trip = |measured: Duration| own(measured, shared.unwrap_or_default());
        let mut candidates: Vec<(FourTuple, Measured)> = Vec::with_capacity(paths.len());
        for (path, kind) in &paths {
            let Some(h) = history.get(path) else { continue };
            link_state.sampled(now, path, own(h.last.rtt_sample, Duration::ZERO));
            let mut m = Measured {
                kind: *kind,
                rtt: round_trip(h.rtt(*kind)),
                loss: h.loss(),
                alive: alive(&h),
                settled: now.duration_since(h.first_seen) >= SETTLED_AFTER,
            };
            if current == Some(path) {
                if h.silent(answers_come) > SILENCE_IS_DELAY {
                    m.rtt = m.rtt.max(h.silent(answers_come));
                }
            } else {
                m.loss = h.candidate_loss(link_state.loss_when_left(now, path));
                // A path the link left counts as it was under the traffic, not
                // as it looks without it (see `LEFT_COUNTS_FOR`).
                if let Some((rtt, loss)) = link_state.when_left(now, path) {
                    let under_traffic = Measured { rtt, loss, ..m.clone() };
                    if under_traffic.cost() > m.cost() {
                        m = under_traffic;
                    }
                }
            }
            candidates.push((path.clone(), m));
        }

        // What the current path measured, before the rules below hide it.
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
        // The paths that may carry the screen count alone in the same way.
        // One that may have died does so again once it is answered.
        let taken = link_state.screen_paths(now);
        let doubted = |p: &FourTuple| link_state.doubted.as_ref().is_some_and(|(path, _)| path == p);
        let carries = |p: &FourTuple, m: &Measured| m.alive && taken.iter().any(|path| p.remote() == *path) && !doubted(p);
        let screen = candidates.iter().any(|(p, m)| carries(p, m));
        if screen {
            candidates.retain(|(p, m)| carries(p, m));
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
            link_state.record = Some(MoveRecord {
                at: now,
                reason: MoveReason::First,
                left: None,
                taken: (best_path.clone(), best_m),
                hold: Duration::ZERO,
            });
            return Some(best_path);
        };
        // The path taken last is on trial (see `TRIAL`). Going back is none.
        let trial = link_state
            .last_move
            .as_ref()
            .filter(|m| m.to == *cur && now.duration_since(m.at) <= TRIAL)
            .and_then(|m| Some((m.trial.clone()?, m.at)));
        let cur_m = candidates.iter().find(|(p, _)| p == cur).map(|(_, m)| m);
        let cur_m = match cur_m {
            Some(m) if m.alive => m.clone(),
            // The current path died or is gone: move at once, but not to one
            // slower than the silence is long.
            silent => {
                if best_path == *cur || silent.is_some_and(|m| best_m.cost() >= m.cost()) {
                    return None;
                }
                let reason = match &cur_before {
                    Some((_, m)) if lan && m.alive => MoveReason::Lan,
                    Some((_, m)) if screen && m.alive => MoveReason::Screen,
                    _ => MoveReason::Dead,
                };
                // A path that is gone keeps its name in the journal.
                let gone = || {
                    let kind = classify(cur)?;
                    let (rtt, loss) = history.get(cur).map_or((Duration::ZERO, 0.0), |h| (h.rtt(kind), h.loss()));
                    Some((cur.clone(), Measured { kind, rtt, loss, alive: false, settled: true }))
                };
                link_state.record = Some(MoveRecord {
                    at: now,
                    reason,
                    left: cur_before.or_else(gone),
                    taken: (best_path.clone(), best_m),
                    hold: Duration::ZERO,
                });
                // The LAN rule is not a flip-flop between roads of similar
                // cost: it moves the link onto the LAN once and keeps it
                // there. It does not make the next move, off a LAN that
                // starts losing, wait longer.
                if let Some(h) = history.get(cur).filter(|_| reason != MoveReason::Lan) {
                    if h.unanswered >= DEAD_AFTER {
                        link_state.died(now, cur);
                        if trial.is_some_and(|((proven, _), _)| proven == best_path) {
                            link_state.returns(&best_path);
                        }
                    } else if is_there(cur) {
                        link_state.doubted = Some((cur.clone(), h.last.answers));
                    }
                }
                pending.remove(cur);
                return Some(best_path);
            }
        };
        let carries_large = |path: &FourTuple| history.get(path).is_some_and(|h| h.large);
        let judged = trial.clone().filter(|(_, at)| now.duration_since(*at) >= TRIAL_FROM);
        if let Some(((proven, proven_cost), since)) = judged {
            let since_then = |path: &FourTuple| history.get(path).and_then(|h| h.usual_rtt_since(since));
            let before = candidates.iter().find(|(p, m)| *p == proven && m.alive).cloned();
            if let (Some(rtt), Some(before)) = (since_then(cur), before) {
                // Both cost more when the way back became slower since.
                let proven_cost = since_then(&proven).map_or(0.0, |rtt| before.1.cost_at(rtt)).max(proven_cost);
                if cur_m.cost_at(rtt) > proven_cost * WORSE {
                    let under_way = Measured { rtt: round_trip(rtt), ..cur_m.clone() };
                    if !carries_large(cur) {
                        link_state.leaves(now, cur, under_way.rtt, under_way.loss).drained = true;
                    }
                    link_state.returns(&proven);
                    link_state.last_move = Some(LastMove {
                        at: now,
                        left: cur.clone(),
                        to: proven.clone(),
                        trial: None,
                        waited_since: now,
                        held: SWITCH_HOLD,
                    });
                    link_state.record = Some(MoveRecord {
                        at: now,
                        reason: MoveReason::Worse,
                        left: Some((cur.clone(), under_way)),
                        taken: before,
                        hold: Duration::ZERO,
                    });
                    link_state.moved(now);
                    pending.remove(cur);
                    return Some(proven);
                }
            }
        }
        let threshold = cur_m.cost() * SWITCH_MARGIN;
        // The path already waiting keeps its place while it stays cheap
        // enough, even when another turns cheaper for a moment (a path that
        // just opened has no losses counted yet), and through a lapse of up
        // to SWITCH_GRACE. The move happens only while it is cheap enough.
        if let Some(p) = pending.get_mut(cur) {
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
                    let (cost, cur_cost) = (waiting.as_ref().map_or(f64::MAX, Measured::cost), cur_m.cost());
                    let mut held = (now.duration_since(p.since) >= p.hold).then_some(p.hold);
                    for ((most, saves, hold), since) in SOONER.iter().zip(&mut p.sooner) {
                        let cheap = cost <= cur_cost * most && cur_cost - cost >= *saves;
                        *since = cheap.then(|| since.unwrap_or(now));
                        if since.is_some_and(|t| now.duration_since(t) >= *hold) {
                            held = Some(held.unwrap_or(*hold).min(*hold));
                        }
                    }
                    if let Some(held) = held {
                        let (next, waited_since) = (p.candidate.clone(), p.since);
                        pending.remove(cur);
                        let measured = history.get(cur).map_or(cur_m.rtt, |h| h.rtt(cur_m.kind));
                        if !carries_large(cur) {
                            link_state.leaves(now, cur, cur_m.rtt, cur_m.loss);
                        }
                        link_state.last_move = Some(LastMove {
                            at: now,
                            left: cur.clone(),
                            to: next.clone(),
                            trial: trial.map(|(proven, _)| proven).or(Some((cur.clone(), cur_m.cost_at(measured)))),
                            waited_since,
                            held,
                        });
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
                    pending.remove(cur);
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
        let (since, hold) = match link_state.last_move.as_ref() {
            Some(m) if m.to == *cur && m.left != best_path && now.duration_since(m.at) <= SWITCH_GRACE => {
                (m.waited_since, m.held)
            }
            _ => (now, link_state.hold(now)),
        };
        pending.insert(
            cur.clone(),
            Pending {
                candidate: best_path,
                since,
                hold,
                last_ok: now,
                sooner: [None; SOONER.len()],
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
                // Without a way back nothing is answered.
                self.acc.answers += u64::from(return_leg_ms.is_some());
            }
            self.acc
        }

        /// The other side's acknowledgements come over this path, if `yes`.
        fn answers_here(&mut self, yes: bool) -> &mut Self {
            self.acc.acks += u64::from(yes);
            self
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
            let observed = paths
                .iter_mut()
                .map(|(p, s)| (p.clone(), s.answers_here(back.is_some() && current.as_ref() == Some(&*p)).tick(back)))
                .collect();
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
        assert_eq!(est, Duration::from_micros(2500));
        // Beside a very slow road the better of two others stays the better.
        let slow = Duration::from_millis(1935);
        let est = |ms| round_trip_estimate(Duration::from_millis(ms), slow);
        assert!(est(230) < est(600), "{:?} {:?}", est(230), est(600));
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
            let on_relay = cur == Some(relay());
            let back = if on_relay { r.leg_ms } else { d.leg_ms };
            let mut ds = d.answers_here(!on_relay).tick(Some(back));
            let mut rs = r.answers_here(on_relay).tick(Some(back));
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
            let on_tailnet = *cur == Some(tailnet_road());
            let back = if on_tailnet { t.leg_ms } else { d.leg_ms };
            let mut observed = vec![
                (direct(), d.answers_here(!on_tailnet).tick(Some(back))),
                (tailnet_road(), t.answers_here(on_tailnet).tick(Some(back))),
            ];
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
            let mut ds = d.answers_here(i >= 4).tick(Some(back));
            let ts = t.answers_here(i < 4).tick(Some(back));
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
        let (r, mut lost, mut stays) = (relay(), Sim::new(20, 1, 0.0), Sim::new(80, 1, 0.0));
        let both = vec![(direct(), lost.tick(None)), (r.clone(), stays.tick(None))];
        assert_eq!(sel.decide(start, None, both), Some(direct()));
        let observed = vec![(r.clone(), stays.tick(None))];
        assert_eq!(sel.decide(start + Duration::from_secs(1), Some(&direct()), observed), Some(r));
        // The journal names the path that is gone.
        let moved = record(&sel);
        let (left, measured) = moved.left.expect("the path left");
        assert_eq!((moved.reason, left, measured.alive), (MoveReason::Dead, direct(), false));
        assert_eq!(measured.rtt, Duration::from_millis(20));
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
        // faster to take the link back: at 45 ms it is not, at 30 ms it is,
        // once that has been its usual delay (see `RELAY_WINDOW`).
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
        run(&sel, start, 100, &mut cur, &mut paths, &mut sw, 70);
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
            let busy_s = Sample { rtt: ms(20), rtt_sample: ms(20), sent: 1000 + sec, lost: 0, received: 1000 + rx, ..Sample::default() };
            let idle_s = Sample { rtt: ms(20), rtt_sample: ms(20), sent: 900 + 40 * sec, lost: 0, received: 900 + rx, ..Sample::default() };
            let relay_s = Sample { rtt: ms(60), rtt_sample: ms(60), sent: 10 + sec, lost: 0, received: 10 + sec, ..Sample::default() };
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

    /// Has the link carry a screen over these paths only, until then.
    fn shows(sel: &KongPathSelector, paths: &[&FourTuple], until: Instant) {
        let remote = |path: &&FourTuple| match path {
            FourTuple::Ip { remote, .. } => TransportAddr::Ip(*remote),
            FourTuple::Relay { url, .. } => TransportAddr::Relay(url.clone()),
            other => unreachable!("{other:?}"),
        };
        let paths = paths.iter().map(remote).collect();
        sel.state.lock().unwrap().links.entry(None).or_default().screen = Some((paths, until));
    }

    /// The first path was too thin for the screen, so the link took a relay. A direct one opens
    /// later. It is taken like any path that is nearer, and left at once if it is thin as well.
    #[test]
    fn a_direct_path_that_opens_while_a_screen_is_shown_takes_the_link() {
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let (near, far) = (relay_named("near"), relay_named("far"));
        let mut paths = vec![(near, Sim::new(110, 50, 0.0)), (far.clone(), Sim::new(230, 1, 0.0))];
        let (mut cur, mut sw) = (None, Vec::new());
        shows(&sel, &[&far, &direct()], start + Duration::from_secs(300));
        run(&sel, start, 60, &mut cur, &mut paths, &mut sw, 0);
        paths.push((direct(), Sim::new(70, 1, 0.0)));
        run(&sel, start, 60, &mut cur, &mut paths, &mut sw, 60);
        assert_eq!(sw.iter().map(|(_, path)| path).collect::<Vec<_>>(), [&far, &direct()], "{sw:?}");
        assert!(sw[1].0 <= 60 + 12, "{sw:?}");

        shows(&sel, &[&far], start + Duration::from_secs(300));
        run(&sel, start, 60, &mut cur, &mut paths, &mut sw, 120);
        assert_eq!(sw[2..], [(120, far)]);
        assert_eq!(record(&sel).reason, MoveReason::Screen);
    }

    #[test]
    fn a_link_that_carries_a_screen_stays_on_the_path_chosen_for_it() {
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let (near, far) = (relay_named("near"), relay_named("far"));
        let shows_until = |secs: u64| shows(&sel, &[&far], start + Duration::from_secs(secs));
        let mut paths = vec![(near.clone(), Sim::new(110, 50, 0.0)), (far.clone(), Sim::new(230, 1, 0.0))];
        let (mut cur, mut sw) = (None, Vec::new());
        run(&sel, start, 60, &mut cur, &mut paths, &mut sw, 0);
        assert_eq!(cur, Some(near.clone()));

        // At once, and for as long as the screen is shown.
        shows_until(660);
        run(&sel, start, 600, &mut cur, &mut paths, &mut sw, 60);
        assert_eq!(sw[1..], [(60, far.clone())]);
        assert_eq!(record(&sel).reason, MoveReason::Screen);

        // Then the quicker path takes the link back after the usual wait.
        run(&sel, start, 60, &mut cur, &mut paths, &mut sw, 660);
        assert_eq!((sw.len(), &sw[2].1), (3, &near), "{sw:?}");
        assert!(sw[2].0 <= 660 + 12, "{sw:?}");

        // A path that is not answered carries no screen.
        shows_until(2000);
        run(&sel, start, 10, &mut cur, &mut paths, &mut sw, 720);
        assert_eq!(cur, Some(far.clone()));
        paths[1].1.alive = false;
        run(&sel, start, 10, &mut cur, &mut paths, &mut sw, 730);
        assert_eq!(cur, Some(near), "{sw:?}");
        assert!(sw.last().unwrap().0 <= 730 + 4, "{sw:?}");
        assert_eq!(record(&sel).reason, MoveReason::Dead);
    }

    #[test]
    fn a_screen_stays_on_the_lan() {
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let (mut cur, mut sw) = (Some(lan()), Vec::new());
        let mut paths = vec![(lan(), Sim::new(2, 50, 0.0)), (relay(), Sim::new(60, 1, 0.0))];
        run(&sel, start, 10, &mut cur, &mut paths, &mut sw, 0);
        shows(&sel, &[&relay()], start + Duration::from_secs(600));
        run(&sel, start, 60, &mut cur, &mut paths, &mut sw, 10);
        assert!(sw.is_empty(), "{sw:?}");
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

    fn relay_named(name: &str) -> FourTuple {
        FourTuple::Relay {
            url: format!("https://{name}.example.com").parse::<RelayUrl>().unwrap(),
            endpoint_id: SecretKey::from_bytes(&[7; 32]).public(),
        }
    }

    /// Two relays: `uneven`, whose outbound delay each second is `legs[i]`,
    /// and one whose round trip is a steady 230 ms. Returns the moves, and how
    /// many seconds each road carried the link.
    fn run_relays(sel: &KongPathSelector, start: Instant, from: u64, legs: &[u64], cur: &mut Option<FourTuple>, sims: &mut [Sim; 2]) -> (Vec<(u64, FourTuple)>, [u64; 2]) {
        let (uneven, steady) = (relay_named("uneven"), relay_named("steady"));
        let (mut sw, mut on) = (Vec::new(), [0, 0]);
        for (i, leg) in legs.iter().enumerate() {
            sims[0].leg_ms = *leg;
            let on_steady = *cur == Some(steady.clone());
            let back = if on_steady { sims[1].leg_ms } else { sims[0].leg_ms };
            let observed = vec![
                (uneven.clone(), sims[0].answers_here(!on_steady).tick(Some(back))),
                (steady.clone(), sims[1].answers_here(on_steady).tick(Some(back))),
            ];
            let at = from + i as u64;
            if let Some(next) = sel.decide(start + Duration::from_secs(at), cur.as_ref(), observed) {
                sw.push((at, next.clone()));
                *cur = Some(next);
            }
            on[usize::from(*cur == Some(steady.clone()))] += 1;
        }
        (sw, on)
    }

    /// One-way delays of a relay whose best is 60 ms and whose usual is 350.
    fn uneven(secs: usize) -> Vec<u64> {
        [60, 350, 620, 280, 1400, 70, 410, 500, 330, 2100, 390, 65].iter().copied().cycle().take(secs).collect()
    }

    #[test]
    fn a_relay_is_judged_by_its_usual_delay() {
        // Seen on 2026-12-24: the link left a steady 230 ms
        // relay for one whose lowest sample was 129 ms, and stayed there with
        // 350 ms to 4 s.
        let sel = KongPathSelector::default();
        let mut cur = Some(relay_named("steady"));
        let mut sims = [Sim::new(120, 1, 0.0), Sim::new(230, 100, 0.0)];
        let (sw, on) = run_relays(&sel, Instant::now(), 0, &uneven(900), &mut cur, &mut sims);
        assert!(sw.is_empty(), "left the steady relay: {sw:?}, {on:?}");
    }

    #[test]
    fn a_relay_loses_nothing_but_what_was_too_much_at_once() {
        // Files leave on the far relay in bursts, and two of five packets are lost there. The
        // link is on a near one that carries little: it chokes and is left.
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let mut cur = Some(relay_named("uneven"));
        let mut sims = [Sim::new(100, 10, 0.0), Sim::new(230, 300, 0.4)];
        let (sw, _) = run_relays(&sel, start, 0, &[50; 60], &mut cur, &mut sims);
        assert!(sw.is_empty(), "left the faster relay: {sw:?}");
        let (sw, _) = run_relays(&sel, start, 60, &uneven(120), &mut cur, &mut sims);
        assert_eq!(sw.len(), 1, "one move: {sw:?}");
        assert!(sw[0].0 <= 60 + 30, "left after {}s, want within 30s", sw[0].0 - 60);
    }

    #[test]
    fn a_relay_that_turned_slow_is_left_within_half_a_minute() {
        // However often the link moved before.
        let sel = KongPathSelector::default();
        let start = Instant::now();
        sel.state.lock().unwrap().links.entry(None).or_default().next_hold = MAX_HOLD;
        sel.state.lock().unwrap().links.entry(None).or_default().moved_at = Some(start);
        let mut cur = Some(relay_named("uneven"));
        let mut sims = [Sim::new(100, 100, 0.0), Sim::new(230, 1, 0.0)];
        let (sw, _) = run_relays(&sel, start, 0, &[50; 60], &mut cur, &mut sims);
        assert!(sw.is_empty(), "left the faster relay: {sw:?}");
        let (sw, _) = run_relays(&sel, start, 60, &uneven(120), &mut cur, &mut sims);
        assert_eq!(sw.len(), 1, "one move: {sw:?}");
        assert!(sw[0].0 <= 60 + 30, "left after {}s, want within 30s", sw[0].0 - 60);
    }

    /// A road with a queue of its own: while it carries the link its outbound
    /// delay grows by `grows_ms` a second up to `most_ms`, and it drains by
    /// half a second a second once the link is off it.
    struct Queued {
        path: FourTuple,
        sim: Sim,
        idle_ms: u64,
        grows_ms: u64,
        most_ms: u64,
    }

    impl Queued {
        fn new(name: &str, rtt_ms: u64, grows_ms: u64, most_ms: u64) -> Self {
            Queued { path: relay_named(name), sim: Sim::new(rtt_ms, 1, 0.0), idle_ms: rtt_ms / 2, grows_ms, most_ms }
        }
    }

    /// Runs the link over such roads. Returns its moves and how many seconds
    /// each road carried it.
    fn run_queued(sel: &KongPathSelector, start: Instant, from: u64, secs: u64, cur: &mut Option<FourTuple>, roads: &mut [Queued]) -> (Vec<(u64, FourTuple)>, Vec<u64>) {
        let (mut sw, mut on) = (Vec::new(), vec![0; roads.len()]);
        for at in from..from + secs {
            for r in roads.iter_mut() {
                r.sim.pps = if *cur == Some(r.path.clone()) { 100 } else { 1 };
                r.sim.leg_ms = if *cur == Some(r.path.clone()) {
                    (r.sim.leg_ms + r.grows_ms).min(r.most_ms.max(r.idle_ms))
                } else {
                    r.sim.leg_ms.saturating_sub(500).max(r.idle_ms)
                };
            }
            // The other side answers over a road of its own, 60 ms one way.
            let observed = roads.iter_mut().map(|r| (r.path.clone(), r.sim.tick(Some(60)))).collect();
            if let Some(next) = sel.decide(start + Duration::from_secs(at), cur.as_ref(), observed) {
                sw.push((at, next.clone()));
                *cur = Some(next);
            }
            if let Some(i) = roads.iter().position(|r| *cur == Some(r.path.clone())) {
                on[i] += 1;
            }
        }
        (sw, on)
    }

    #[test]
    fn a_road_that_chokes_under_the_link_is_remembered() {
        // Seen on 2026-12-24: one relay measured 80 ms
        // while it carried nothing and 3.8 s twenty seconds after the link
        // moved to it, again and again; another carried the same traffic at a
        // steady 200 ms.
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let mut cur = Some(relay_named("steady"));
        let mut roads = [Queued::new("steady", 220, 0, 0), Queued::new("chokes", 80, 150, 3000)];
        let (sw, on) = run_queued(&sel, start, 0, 1800, &mut cur, &mut roads);
        assert!(sw.len() <= 12, "{} moves in half an hour: {sw:?}", sw.len());
        assert!(on[1] <= 45, "{} s of half an hour on the road that chokes: {sw:?}", on[1]);
        let stays: Vec<u64> = sw.chunks(2).filter(|c| c.len() == 2).map(|c| c[1].0 - c[0].0).collect();
        assert!(stays.iter().all(|s| *s <= 6), "stayed {stays:?} s each time");
    }

    #[test]
    fn a_road_that_does_better_under_the_link_keeps_it() {
        // Its delay grows a little with the traffic, and stays below that of
        // the road the link left.
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let mut cur = Some(relay_named("steady"));
        let mut roads = [Queued::new("steady", 300, 0, 0), Queued::new("better", 80, 20, 110)];
        let (sw, on) = run_queued(&sel, start, 0, 900, &mut cur, &mut roads);
        assert_eq!(sw.len(), 1, "{sw:?}");
        assert!(on[1] >= 880, "{on:?}");
    }

    #[test]
    fn when_every_road_chokes_the_link_settles() {
        // Seen on 2026-12-24: 64 moves in an hour between
        // three roads that all slow down under the traffic.
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let mut cur = None;
        let mut roads = [Queued::new("a", 80, 60, 700), Queued::new("b", 90, 90, 1400), Queued::new("c", 70, 200, 3400)];
        let (sw, on) = run_queued(&sel, start, 0, 3600, &mut cur, &mut roads);
        assert!(sw.len() <= 40, "{} moves in an hour: {sw:?}", sw.len());
        assert!(on[0] >= 3000, "the best of them carried the link for {on:?} s");
    }

    #[test]
    fn a_road_that_recovered_gets_the_link_back() {
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let mut cur = Some(relay_named("steady"));
        let mut roads = [Queued::new("steady", 220, 0, 0), Queued::new("chokes", 80, 150, 3000)];
        run_queued(&sel, start, 0, 900, &mut cur, &mut roads);
        assert_eq!(cur, Some(relay_named("steady")));
        roads[1].grows_ms = 0;
        let (sw, _) = run_queued(&sel, start, 900, 1860, &mut cur, &mut roads);
        assert_eq!(cur, Some(relay_named("chokes")), "{sw:?}");
        assert_eq!(sw.len(), 1, "{sw:?}");
    }

    #[test]
    fn a_road_with_a_trouble_of_its_own_is_believed_once_it_is_over() {
        // Direct is slow for 40 s however little it carries; the link goes to
        // the relay and is back soon after.
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let mut cur = None;
        let mut sw = Vec::new();
        let mut paths = vec![(direct(), Sim::new(30, 100, 0.0)), (relay(), Sim::new(60, 1, 0.0))];
        run(&sel, start, 30, &mut cur, &mut paths, &mut sw, 0);
        assert_eq!(cur, Some(direct()));
        paths[0].1.leg_ms = 400;
        run(&sel, start, 50, &mut cur, &mut paths, &mut sw, 30);
        assert_eq!(cur, Some(relay()), "{sw:?}");
        paths[0].1.leg_ms = 15;
        run(&sel, start, 32, &mut cur, &mut paths, &mut sw, 80);
        assert_eq!(cur, Some(direct()), "{sw:?}");
    }

    /// Runs the link over a near relay and a far one. While `file` says so, a file is on the near
    /// one, and what goes there arrives 3 s late. `told` says whether the selector knows of it.
    fn run_files(sel: &KongPathSelector, start: Instant, from: u64, secs: u64, cur: &mut Option<FourTuple>, told: bool, file: impl Fn(u64) -> bool) -> Vec<(u64, FourTuple)> {
        let (near, far) = (relay_named("near"), relay_named("far"));
        let mut paths = vec![(near.clone(), Sim::new(120, 10, 0.0)), (far, Sim::new(230, 10, 0.0))];
        let mut sw = Vec::new();
        for at in from..from + secs {
            paths[0].1.leg_ms = if file(at) { 3000 } else { 60 };
            if told && file(at) {
                sel.carries_large(None, &TransportAddr::from(near.remote()), start + Duration::from_millis(at * 1000 + 1500));
            }
            run(sel, start, 1, cur, &mut paths, &mut sw, at);
        }
        sw
    }

    #[test]
    fn what_a_file_did_to_a_path_is_over_with_it() {
        let (near, far) = (relay_named("near"), relay_named("far"));
        let file = |at: u64| (30..150).contains(&at);
        for told in [true, false] {
            let sel = KongPathSelector::default();
            let start = Instant::now();
            let mut cur = Some(near.clone());
            let sw = run_files(&sel, start, 0, 330, &mut cur, told, file);
            assert_eq!(sw.first().map(|(_, p)| p), Some(&far), "{sw:?}");
            assert!(sw[0].0 <= 30 + 12, "left after {} s", sw[0].0 - 30);
            assert_eq!(sw.get(1).map(|(_, p)| p), Some(&near), "{sw:?}");
            let back = sw[1].0.saturating_sub(150);
            assert!(sw[1].0 >= 150, "back while the file is there: {sw:?}");
            // A path that was slow by itself has to do better for a while.
            assert_eq!(told, back <= 25, "back after {back} s, told of the file: {told}");
        }
    }

    #[test]
    fn a_path_is_not_remembered_for_what_a_file_did() {
        // A file of a few seconds, again and again. The link gives way each time it takes longer,
        // and each time comes back as soon as the first.
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let mut cur = Some(relay_named("near"));
        let sw = run_files(&sel, start, 0, 1800, &mut cur, true, |at| at % 900 >= 880);
        assert_eq!(cur, Some(relay_named("far")), "{sw:?}");
        assert_eq!(sw.len(), 3, "{sw:?}");
        let back = sw[1].0 - 900;
        assert!(back <= 25, "back after {back} s: {sw:?}");
        assert!(!sel.state.lock().unwrap().links[&None].left.contains_key(&relay_named("near")));
    }

    #[test]
    fn a_path_on_trial_is_not_remembered_for_what_a_file_did() {
        let (near, far) = (relay_named("near"), relay_named("far"));
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let mut cur = Some(far.clone());
        let file = |at: u64| (15..30).contains(&at);
        let sw = run_files(&sel, start, 0, 30, &mut cur, true, file);
        assert_eq!(sw.iter().map(|(_, p)| p).collect::<Vec<_>>(), [&near, &far], "{sw:?}");
        assert_eq!(record(&sel).reason, MoveReason::Worse);
        assert!(!sel.state.lock().unwrap().links[&None].left.contains_key(&near));
        let sw = run_files(&sel, start, 30, 60, &mut cur, true, file);
        assert_eq!(cur, Some(near), "{sw:?}");
    }

    #[test]
    fn a_road_that_keeps_dying_is_remembered() {
        // Seen on 2026-12-24: the faster relay worked for a
        // minute, went silent, and took the link back, again and again.
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let mut cur = None;
        let mut sw = Vec::new();
        let (good, bad) = (relay_named("steady"), relay_named("uneven"));
        let mut paths = vec![(bad.clone(), Sim::new(110, 1, 0.0)), (good.clone(), Sim::new(290, 1, 0.0))];
        let mut deaths = 0;
        let mut on_bad = 0;
        for i in 0..1800u64 {
            on_bad = if cur == Some(bad.clone()) { on_bad + 1 } else { 0 };
            // Silent for 5 s after each minute it carried the link.
            if on_bad == 60 {
                deaths += 1;
                paths[0].1.alive = false;
            } else if on_bad == 0 && sw.last().is_some_and(|(t, _)| i >= t + 5) {
                paths[0].1.alive = true;
            }
            run(&sel, start, 1, &mut cur, &mut paths, &mut sw, i);
        }
        assert!((2..=5).contains(&deaths), "died under the link {deaths} times in 30 min: {sw:?}");
        // With no other road it is used all the same.
        paths[0].1.alive = true;
        paths[1].1.alive = false;
        run(&sel, start, 15, &mut cur, &mut paths, &mut sw, 1800);
        assert_eq!(cur, Some(bad), "{sw:?}");
    }

    #[test]
    fn a_stall_of_every_road_moves_nothing() {
        let sel = KongPathSelector::default();
        let start = Instant::now();
        let mut cur = None;
        let mut sw = Vec::new();
        let mut paths = vec![(relay_named("steady"), Sim::new(100, 100, 0.0)), (relay_named("uneven"), Sim::new(200, 1, 0.0))];
        run(&sel, start, 30, &mut cur, &mut paths, &mut sw, 0);
        assert_eq!(sw.len(), 1, "{sw:?}");
        for (_, s) in paths.iter_mut() {
            s.alive = false;
        }
        run(&sel, start, 5, &mut cur, &mut paths, &mut sw, 30);
        for (_, s) in paths.iter_mut() {
            s.alive = true;
        }
        run(&sel, start, 30, &mut cur, &mut paths, &mut sw, 35);
        assert_eq!(sw.len(), 1, "moved in a stall that hit every road: {sw:?}");
        // One road falling silent alone is still left at once.
        paths[0].1.alive = false;
        run(&sel, start, 5, &mut cur, &mut paths, &mut sw, 65);
        assert_eq!(cur, Some(relay_named("uneven")), "{sw:?}");
    }

    /// One direction of a road that runs over TCP: a packet lost there arrives
    /// late, and everything sent after it waits behind it.
    #[derive(Clone, Copy)]
    struct Line {
        delay_ms: u64,
        /// The share of packets lost, and how many fit through in a second.
        loses: f64,
        per_second: u64,
        last_arrival: u64,
    }

    impl Line {
        fn clean(delay_ms: u64) -> Self {
            Line { delay_ms, loses: 0.0, per_second: 5000, last_arrival: 0 }
        }

        /// A line that loses packets and carries little, as the relays in China
        /// did from Japan on the evening of 2026-12-24.
        fn chokes(delay_ms: u64, loses: f64, per_second: u64) -> Self {
            Line { delay_ms, loses, per_second, last_arrival: 0 }
        }

        /// A line on which nothing arrives any more.
        fn dead() -> Self {
            Line::clean(1_000_000_000)
        }

        /// When a packet sent at `at` arrives, in milliseconds.
        fn carry(&mut self, at: u64, random: &mut u64) -> u64 {
            let mut arrival = at + self.delay_ms;
            let mut again = 400;
            while chance(random) < self.loses {
                arrival += again;
                again = (again * 2).min(3200);
            }
            self.last_arrival = arrival.max(self.last_arrival + 1000 / self.per_second);
            self.last_arrival
        }
    }

    /// The next number of a fixed random sequence, 0 to 1.
    fn chance(state: &mut u64) -> f64 {
        *state ^= *state << 13;
        *state ^= *state >> 7;
        *state ^= *state << 17;
        (*state >> 11) as f64 / (1u64 << 53) as f64
    }

    /// What travels: a packet that wants an answer, or answers to packets that
    /// were sent on a road at a time. A road keeps its order, so an answer goes for
    /// everything sent on that road before.
    enum Packet {
        Asks { sent: u64, data: bool },
        Answers(Vec<(usize, u64)>),
    }

    /// One of two devices. Its lines are the directions away from it.
    struct End {
        sel: KongPathSelector,
        cur: Option<FourTuple>,
        lines: Vec<Line>,
        under_way: Vec<VecDeque<(u64, Packet)>>,
        samples: Vec<Sample>,
        /// When the newest answered packet of each road was sent.
        answered: Vec<u64>,
        /// When the data without an answer yet was sent, by road.
        in_flight: Vec<VecDeque<u64>>,
        answers: Vec<(usize, u64)>,
        moves: Vec<(u64, usize, MoveReason)>,
        /// How long each packet of data took, by when it was sent.
        took: Vec<(u64, u64)>,
        on: Vec<u64>,
    }

    impl End {
        fn new(lines: &[Line]) -> Self {
            let n = lines.len();
            End {
                sel: KongPathSelector::default(),
                cur: None,
                lines: lines.to_vec(),
                under_way: (0..n).map(|_| VecDeque::new()).collect(),
                samples: vec![Sample::default(); n],
                answered: vec![0; n],
                in_flight: vec![VecDeque::new(); n],
                answers: Vec::new(),
                moves: Vec::new(),
                took: Vec::new(),
                on: vec![0; n],
            }
        }

        fn road(&self, roads: &[FourTuple]) -> usize {
            self.cur.as_ref().and_then(|c| roads.iter().position(|r| r == c)).unwrap_or(0)
        }

        fn send(&mut self, at: u64, road: usize, what: Packet, random: &mut u64) {
            let arrives = self.lines[road].carry(at, random);
            self.under_way[road].push_back((arrives, what));
        }
    }

    /// Two devices with the same roads between them, each choosing its own way
    /// out. Each probes every road once a second, and answers over the road it
    /// chose.
    struct Pair {
        roads: Vec<FourTuple>,
        ends: [End; 2],
        start: Instant,
        now: u64,
        random: u64,
    }

    impl Pair {
        fn new(roads: Vec<FourTuple>, there: &[Line], back: &[Line]) -> Self {
            let ends = [End::new(there), End::new(back)];
            Pair { roads, ends, start: Instant::now(), now: 0, random: 0x9e37_79b9_7f4a_7c15 }
        }

        /// Runs for `secs` seconds; `busy` devices send 50 packets a second, up
        /// to 30 of them on a road without an answer.
        fn run(&mut self, secs: u64, busy: [bool; 2]) {
            const STEP: u64 = 10;
            for _ in 0..secs * 1000 / STEP {
                self.now += STEP;
                let now = self.now;
                for me in 0..2 {
                    let (a, b) = self.ends.split_at_mut(1);
                    let (this, other) = if me == 0 { (&mut a[0], &mut b[0]) } else { (&mut b[0], &mut a[0]) };
                    for road in 0..self.roads.len() {
                        while other.under_way[road].front().is_some_and(|(at, _)| *at <= now) {
                            let (at, what) = other.under_way[road].pop_front().unwrap();
                            this.samples[road].received += 1;
                            match what {
                                Packet::Asks { sent, data } => {
                                    this.answers.push((road, sent));
                                    if data {
                                        other.took.push((sent, at - sent));
                                    }
                                }
                                Packet::Answers(list) => {
                                    this.samples[road].acks += 1;
                                    for (road, sent) in list {
                                        if sent > this.answered[road] {
                                            this.answered[road] = sent;
                                            this.samples[road].rtt_sample = Duration::from_millis(now - sent);
                                            this.samples[road].rtt = this.samples[road].rtt_sample;
                                            this.samples[road].answers += 1;
                                        }
                                        this.in_flight[road].retain(|t| *t > sent);
                                    }
                                }
                            }
                        }
                    }
                    let cur = this.road(&self.roads);
                    let phase = 370 * me as u64;
                    if now % 1000 == phase {
                        for road in 0..self.roads.len() {
                            this.send(now, road, Packet::Asks { sent: now, data: false }, &mut self.random);
                            this.samples[road].sent += 1;
                        }
                    }
                    if busy[me] && now % 20 == 0 && this.in_flight[cur].len() < 30 {
                        this.in_flight[cur].push_back(now);
                        this.samples[cur].sent += 1;
                        this.send(now, cur, Packet::Asks { sent: now, data: true }, &mut self.random);
                    }
                    if !this.answers.is_empty() {
                        let list = std::mem::take(&mut this.answers);
                        this.send(now, cur, Packet::Answers(list), &mut self.random);
                    }
                    if now % 1000 == phase {
                        let observed = self.roads.iter().cloned().zip(this.samples.iter().copied()).collect();
                        let at = self.start + Duration::from_millis(now);
                        if let Some(next) = this.sel.decide(at, this.cur.as_ref(), observed) {
                            this.cur = Some(next);
                            this.moves.push((now / 1000, this.road(&self.roads), record(&this.sel).reason));
                        }
                        let cur = this.road(&self.roads);
                        this.on[cur] += 1;
                    }
                }
            }
        }

        /// The share of the packets an end had to send since `from` seconds that
        /// arrived within half a second.
        fn in_time(&self, end: usize, from: u64) -> f64 {
            let arrived = self.ends[end].took.iter().filter(|(at, took)| *at >= from * 1000 && *took <= 500);
            arrived.count() as f64 * 20.0 / (self.now - from * 1000) as f64
        }

        /// The share of the time an end sent on a road.
        fn on(&self, end: usize, road: usize) -> f64 {
            let on = &self.ends[end].on;
            on[road] as f64 / on.iter().sum::<u64>() as f64
        }
    }

    const JAPAN: usize = 0;
    const CHINA: usize = 1;
    const US: usize = 0;
    const GUANGZHOU: usize = 1;
    const SHENZHEN: usize = 2;

    /// A device in Japan and one in China with three relays: a far one and two
    /// near ones.
    fn day() -> Pair {
        Pair::new(
            vec![relay_named("us"), relay_named("guangzhou"), relay_named("shenzhen")],
            &[Line::clean(110), Line::clean(54), Line::clean(67)],
            &[Line::clean(170), Line::clean(54), Line::clean(67)],
        )
    }

    /// The near ones choke from Japan to China and work the other way, as
    /// measured on the evening of 2026-12-24.
    fn evening(p: &mut Pair) {
        p.ends[JAPAN].lines[GUANGZHOU] = Line::chokes(54, 0.3, 12);
        p.ends[JAPAN].lines[SHENZHEN] = Line::chokes(67, 0.2, 12);
    }

    #[test]
    fn a_relay_that_chokes_one_way_serves_the_other_way() {
        let mut p = day();
        evening(&mut p);
        p.run(1800, [true, true]);
        let moves = [&p.ends[JAPAN].moves, &p.ends[CHINA].moves];
        // One answer in five comes late there, and in some minutes hardly any does.
        assert!(p.on(JAPAN, US) > 0.98 && p.on(CHINA, US) < 0.02, "{moves:?}");
        assert!(moves.iter().all(|m| m.len() <= 6), "{moves:?}");
        let in_time = [p.in_time(JAPAN, 60), p.in_time(CHINA, 60)];
        assert!(in_time[0] > 0.998 && in_time[1] > 0.999, "{in_time:?} {moves:?}");
    }

    #[test]
    fn an_idle_link_sees_which_relay_chokes() {
        let mut p = day();
        evening(&mut p);
        p.run(120, [false, false]);
        assert!(p.ends[JAPAN].road(&p.roads) == US && p.ends[CHINA].road(&p.roads) != US);
        // The traffic finds the right road from its first packet on.
        p.run(600, [true, true]);
        assert!(p.in_time(JAPAN, 120) > 0.999 && p.in_time(CHINA, 120) > 0.999, "{:?}", p.ends[JAPAN].moves);
    }

    #[test]
    fn relays_that_start_to_choke_are_left_for_good() {
        let mut p = day();
        p.run(300, [true, true]);
        assert!(p.ends[JAPAN].road(&p.roads) != US);
        evening(&mut p);
        p.run(900, [true, true]);
        let moves = [&p.ends[JAPAN].moves, &p.ends[CHINA].moves];
        assert!(p.in_time(JAPAN, 330) > 0.999, "{moves:?}");
        assert!(moves.iter().all(|m| m.len() <= 4), "{moves:?}");
    }

    #[test]
    fn a_road_that_dies_one_way_is_left_by_the_side_that_sends_on_it() {
        for end in [JAPAN, CHINA] {
            let mut p = day();
            p.run(300, [true, true]);
            assert_eq!(p.ends[end].road(&p.roads), GUANGZHOU);
            p.ends[end].lines[GUANGZHOU] = Line::dead();
            p.run(300, [true, true]);
            assert!(p.in_time(JAPAN, 306) > 0.999 && p.in_time(CHINA, 306) > 0.999, "{:?}", p.ends[end].moves);
        }
    }

    #[test]
    fn a_way_back_that_turned_slow_speaks_against_no_road() {
        // The near relays carry less than there is to send. While one side is
        // on such a relay, everything the other side measures is late, its far
        // and steady road included, and it must not leave that one for it.
        let mut p = day();
        for end in &mut p.ends {
            end.lines[GUANGZHOU].per_second = 40;
            end.lines[SHENZHEN].per_second = 40;
        }
        p.run(1800, [true, true]);
        for end in [JAPAN, CHINA] {
            assert!(p.on(end, US) > 0.95 && p.in_time(end, 60) > 0.98, "{end}: {:?}", p.ends[end].moves);
        }
    }

    #[test]
    fn when_every_way_out_chokes_the_best_of_them_carries_the_link() {
        // The far relay chokes as well, but carries three times as much.
        let mut p = day();
        evening(&mut p);
        p.ends[JAPAN].lines[US] = Line::chokes(110, 0.1, 30);
        p.run(1800, [true, true]);
        let moves = [&p.ends[JAPAN].moves, &p.ends[CHINA].moves];
        assert!(p.on(JAPAN, US) > 0.9, "{moves:?}");
        assert!(moves[JAPAN].len() <= 24 && moves[CHINA].len() <= 6, "{moves:?}");
    }
}
