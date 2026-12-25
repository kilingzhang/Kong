//! Large data takes the path that carries most.
//!
//! The link is on the path that is answered soonest (see `path_select`), and that is often a
//! thin one: in the night to 2026-12-25 two relays in China answered a device in Japan in 110 to
//! 140 ms and carried 25 to 60 KB a second, one in America in 190 to 280 ms and 1 to 4 MB. A file
//! on the link's path holds up every small request behind it, and the acknowledgements for the
//! other device as well, which then sees all its paths run late. So a stream that sends more than
//! `LARGE` at once is bound to a path of its own choice, and everything else stays on the
//! quickest: small requests, their answers and all acknowledgements.
//!
//! How much a path carries shows only once more waits for it than it takes. So large data tries
//! the paths one after another until one is roomy (see `ROOMY`), and stays on the one that
//! carried most. What each carried is remembered (see `COUNTS_FOR`).
//!
//! What a stream sent on a path arrives there or is sent again; only what still waits here
//! follows the stream to another one.
//!
//! The pictures of a screen go as datagrams, and those always take the link's path. So a device
//! that shows its screen has the whole link take a path that carries them (see
//! `LargeStreams::carry_screen`).

use std::collections::HashMap;
use std::sync::atomic::{AtomicI64, Ordering};
use std::sync::{Arc, Mutex, Weak};
use std::time::{Duration, Instant};

use iroh::endpoint::{Connection, PathId, PathList, PathStats, SendStream};
use iroh::TransportAddr;
use noq_proto::StreamAffinity;

use crate::path_select::KongPathSelector;

/// A stream sends large data once it took more bytes than this at once, or in each second for
/// long. That much leaves in the first round trip on any path (see `FIRST_WINDOW`).
const LARGE: f64 = 32.0 * 1024.0;
/// A stream that stays open sends no large data any more once it took nothing for this long and
/// nothing of it waits here. What was lost on the way has then been sent again.
const RESTS_AFTER: Duration = Duration::from_secs(10);
/// How often the paths are looked at while large data is under way.
pub(crate) const LOOK_EVERY: Duration = Duration::from_millis(100);
/// The congestion controller finds out how much a path carries, but a transfer starts small on every
/// path, and the window opens with each round trip until the path takes no more. That is so once a
/// full window has arrived and it has not opened by a quarter, or once data queues on the way for
/// this long: the path is answered later by more than its shortest round trip and `QUEUES`, while
/// the others are not. A way back that is held up delays the answers of all of them.
const SETTLES: Duration = Duration::from_millis(600);
const QUEUES: Duration = Duration::from_millis(200);
/// It counts as known in any case once data has waited for the path for this long.
const OPENS_FOR: Duration = Duration::from_secs(4);
/// No other path is tried while one carries this many bytes a second.
const ROOMY: f64 = 1_000_000.0;
/// Large data moves to a path that carries more than this many times as much.
const MORE: f64 = 1.25;
/// A path of the link's own, direct or over the tailnet, counts as if it carried this many times
/// what it does: a relay is a shared server, and somebody pays for what goes through it.
const OWN_COUNTS: f64 = 2.0;
/// What a path carried counts for this long, twice as long each time it was tried in vain.
const COUNTS_FOR: Duration = Duration::from_secs(20);
const COUNTS_AT_MOST: Duration = Duration::from_secs(1800);
/// While a path has room to spare, one that is answered in two thirds of the time is tried only
/// when nothing was seen of it for this long: a relay that is crowded in the evening may be the
/// better one in the morning.
const TRIED_AGAIN_AFTER: Duration = Duration::from_secs(6 * 3600);
/// A path carries far too little for a screen when it carries less than this part of what one needs.
const FAR_TOO_THIN: f64 = 0.5;
/// What a path carried counts for a screen as if it had been tried in vain so many times more.
const TRIED_FOR_A_SCREEN: u32 = 2;
/// A path is slow from large data for this long, and twice its last round trip, after a look.
const DRAINS_AFTER: Duration = Duration::from_secs(1);
/// The link stays on the path taken for the screen for this long after it was asked to last.
const CARRIES_SCREEN_FOR: Duration = Duration::from_secs(10);

/// What goes out on one stream.
pub(crate) struct Outgoing {
    link: Arc<LargeStreams>,
    /// The stream once more, to bind it to a path. Dropping a handle ends its stream, so this one
    /// is kept as long as the stream's own.
    stream: SendStream,
    flow: Mutex<Flow>,
}

struct Flow {
    /// The bytes it took lately, less `LARGE` for each second since.
    lately: f64,
    at: Instant,
    /// The bytes it took since it sends large data; None while it does not.
    large: Option<i64>,
    ended: bool,
}

impl Outgoing {
    pub(crate) fn new(link: Arc<LargeStreams>, stream: SendStream) -> Arc<Self> {
        let flow = Mutex::new(Flow { lately: 0.0, at: Instant::now(), large: None, ended: false });
        Arc::new(Outgoing { link, stream, flow })
    }

    /// Counts bytes before the stream is given them, and binds it before the first of them can be
    /// sent. What it did not take is counted off again.
    pub(crate) fn count(self: &Arc<Self>, bytes: i64) {
        let now = Instant::now();
        let mut flow = self.flow.lock().unwrap();
        let gone = LARGE * now.duration_since(flow.at).as_secs_f64();
        (flow.lately, flow.at) = (((flow.lately - gone).max(0.0) + bytes as f64).max(0.0), now);
        let starts = flow.large.is_none() && flow.lately > LARGE;
        if starts {
            flow.large = Some(0);
        }
        let Some(large) = &mut flow.large else { return self.link.others(bytes) };
        *large += bytes;
        drop(flow);
        self.link.adds(now, bytes, starts.then_some(self));
    }

    /// The stream takes no more bytes. It stays on its path until all of it has arrived: what is
    /// lost on the way takes the path the stream is bound to by then.
    pub(crate) fn ends(self: &Arc<Self>) {
        let mut flow = self.flow.lock().unwrap();
        if flow.large.is_none() || std::mem::replace(&mut flow.ended, true) {
            return;
        }
        drop(flow);
        let Ok(rt) = crate::tokio_rt() else { return };
        let (out, delivered) = (self.clone(), self.stream.stopped());
        rt.spawn(async move { out.over(matches!(delivered.await, Ok(None))) });
    }

    /// Nothing more of the stream will be sent, because all of it `arrived` or it was given up.
    pub(crate) fn over(self: &Arc<Self>, arrived: bool) {
        let large = self.flow.lock().unwrap().large.take();
        if let Some(large) = large.filter(|_| !arrived) {
            self.link.adds(Instant::now(), -large, None);
        }
    }

    /// Whether the stream is still one with large data. One that is not goes the link's way.
    fn is_large(&self, now: Instant, waits: bool) -> bool {
        let mut flow = self.flow.lock().unwrap();
        if !waits && !flow.ended && now.duration_since(flow.at) > RESTS_AFTER {
            flow.large = None;
            let _ = self.stream.set_affinity(StreamAffinity::Any);
        }
        flow.large.is_some()
    }
}

/// The streams of one connection that send large data.
pub(crate) struct LargeStreams {
    conn: Connection,
    selector: Arc<KongPathSelector>,
    /// Shared by all connections to the device.
    road: Arc<Mutex<LargeRoad<TransportAddr>>>,
    /// The bytes the link was given to send besides large data, since the last look.
    others: AtomicI64,
    bound: Mutex<Bound>,
}

#[derive(Default)]
struct Bound {
    streams: Vec<Weak<Outgoing>>,
    /// The path they are bound to, and the bytes that had been sent on it without those lost.
    path: Option<(PathId, u64)>,
    /// How many bytes wait to be sent on that path. What was sent includes headers, so this may
    /// fall a little short.
    waits: i64,
    watch: Watch<TransportAddr>,
    watched: bool,
}

impl LargeStreams {
    pub(crate) fn new(conn: Connection, selector: Arc<KongPathSelector>) -> Arc<Self> {
        let road = selector.large_road(conn.remote_id());
        Arc::new(LargeStreams { conn, selector, road, others: AtomicI64::new(0), bound: Mutex::default() })
    }

    /// Counts bytes that go the link's way.
    pub(crate) fn others(&self, bytes: i64) {
        self.others.fetch_add(bytes, Ordering::Relaxed);
    }

    fn adds(self: &Arc<Self>, now: Instant, bytes: i64, starts: Option<&Arc<Outgoing>>) {
        let mut bound = self.bound.lock().unwrap();
        bound.waits += bytes;
        let Some(stream) = starts else { return };
        bound.streams.push(Arc::downgrade(stream));
        self.look(now, &mut bound);
        if !bound.watched {
            if let Ok(rt) = crate::tokio_rt() {
                bound.watched = true;
                rt.spawn(self.clone().watch());
            }
        }
    }

    /// Looks at the paths as long as there is large data.
    async fn watch(self: Arc<Self>) {
        let mut looks = tokio::time::interval(LOOK_EVERY);
        looks.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Skip);
        loop {
            looks.tick().await;
            let now = Instant::now();
            let mut bound = self.bound.lock().unwrap();
            let waits = bound.waits > 0;
            bound.streams.retain(|s| s.upgrade().is_some_and(|s| s.is_large(now, waits)));
            if bound.streams.is_empty() {
                *bound = Bound::default();
                return;
            }
            self.look(now, &mut bound);
        }
    }

    /// Chooses the path for large data and binds the streams to it.
    fn look(&self, now: Instant, bound: &mut Bound) {
        let paths = self.conn.paths();
        let others = self.others.swap(0, Ordering::Relaxed);
        if let Some((id, before)) = bound.path {
            if let Some(p) = paths.iter().find(|p| p.id() == id) {
                let given = if p.is_selected() { others } else { 0 };
                bound.waits = (bound.waits + given - (sent(&p.stats()) as i64 - before as i64)).max(0);
            }
        }
        let (roads, ids, quickest) = self.roads(&paths);
        // Between two devices on one LAN every other road crosses it as well.
        let takes = match &quickest {
            Some(path) if crate::path_select::is_lan(path) => None,
            _ => {
                let waits = bound.waits > 0;
                self.road.lock().unwrap().look(now, &mut bound.watch, quickest.as_ref(), waits, &roads)
            }
        };
        let taken = takes.and_then(|path| roads.iter().position(|r| r.path == path));
        bound.path = taken.map(|i| (ids[i], roads[i].sent));
        if bound.path.is_none() {
            bound.waits = 0;
        }
        if let Some(road) = taken.map(|i| &roads[i]) {
            let link = self.conn.remote_id();
            self.selector.carries_large(Some(link), &road.path, now + road.last * 2 + DRAINS_AFTER);
        }
        let affinity = bound.path.map_or(StreamAffinity::Any, |(id, _)| StreamAffinity::Sticky(id));
        for stream in bound.streams.iter().filter_map(Weak::upgrade) {
            let _ = stream.stream.set_affinity(affinity);
        }
    }

    /// The paths that are answered, their ids, and the one the link is on.
    fn roads(&self, paths: &PathList) -> (Vec<Road<TransportAddr>>, Vec<PathId>, Option<TransportAddr>) {
        let link = self.conn.remote_id();
        let (mut roads, mut ids) = (Vec::new(), Vec::new());
        for p in paths.iter() {
            let stats = p.stats();
            let Some((rtt, behind, unanswered)) = self.selector.answers(&link, p.remote_addr(), stats.rtt) else {
                continue;
            };
            roads.push(Road {
                path: p.remote_addr().clone(),
                relay: p.is_relay(),
                rtt,
                last: stats.rtt_sample,
                unanswered,
                behind,
                sent: sent(&stats),
                window: stats.cwnd,
                carries: stats.bandwidth_estimate.unwrap_or(0) as f64 / 8.0,
            });
            ids.push(p.id());
        }
        let quickest = paths.iter().find(|p| p.is_selected()).map(|p| p.remote_addr().clone());
        (roads, ids, quickest)
    }

    /// Has the link take a path that carries `needs` bytes a second for a while, if there is one:
    /// this device shows its screen. `carries` is what the path it is on turned out to carry when
    /// that is less.
    pub(crate) fn carry_screen(&self, needs: f64, carries: Option<f64>) {
        let (now, link) = (Instant::now(), self.conn.remote_id());
        let (roads, _, Some(on)) = self.roads(&self.conn.paths()) else { return };
        let taken = self.selector.carries_screen(&link, now);
        let paths = self.road.lock().unwrap().enough(now, &on, taken.as_ref(), needs, carries, &roads);
        self.selector.carry_screen(link, paths, now + CARRIES_SCREEN_FOR);
    }
}

/// The bytes sent on a path without those lost.
fn sent(stats: &PathStats) -> u64 {
    stats.sent_bytes.saturating_sub(stats.lost_bytes)
}

/// What large data sees of one path when it looks.
#[derive(Debug, Clone)]
pub(crate) struct Road<K> {
    pub path: K,
    /// Whether it goes through a relay.
    pub relay: bool,
    /// How soon its quickest answer of the last seconds came, and how soon the last one.
    pub rtt: Duration,
    pub last: Duration,
    /// How long nothing sent on it was answered while something was on others.
    pub unanswered: Duration,
    /// How much later than the quickest path it is answered at best.
    pub behind: Duration,
    /// The bytes sent on it without those lost.
    pub sent: u64,
    /// How many bytes the congestion controller lets be under way, and how many a second it has
    /// found the path to carry.
    pub window: u64,
    pub carries: f64,
}

impl<K> Road<K> {
    fn weight(&self) -> f64 {
        if self.relay { 1.0 } else { OWN_COUNTS }
    }

    /// How long its answers take now.
    fn answers_in(&self) -> Duration {
        self.last.max(self.unanswered)
    }

    /// Whether data queues on the way when it is answered this late. What holds up the answers of
    /// the quickest path as well is on their way back.
    fn queues(&self, answers_in: Duration, quickest: Duration) -> bool {
        answers_in.saturating_sub(quickest + self.behind) > QUEUES.max(self.rtt)
    }
}

/// What a path carried when large data last waited for it.
#[derive(Debug, Clone, Copy)]
struct Known {
    /// In bytes a second.
    carries: f64,
    at: Instant,
    /// How often in a row it was tried in vain.
    in_vain: u32,
}

/// What one connection sees of the path its large data takes, while data waits for it.
#[derive(Debug)]
pub(crate) struct Watch<K> {
    path: Option<K>,
    since: Option<Instant>,
    /// Since when data queues on the way.
    queues: Option<Instant>,
    /// The window when it last had opened by a quarter, and how many bytes had arrived by then:
    /// those sent, less a full window.
    opened: (u64, u64),
}

impl<K> Default for Watch<K> {
    fn default() -> Self {
        Watch { path: None, since: None, queues: None, opened: (0, 0) }
    }
}

impl<K> Watch<K> {
    /// Whether the path takes no more than it does now.
    fn is_full(&mut self, now: Instant, road: &Road<K>, quickest: Duration) -> bool {
        let since = *self.since.get_or_insert(now);
        self.queues = road.queues(road.last, quickest).then(|| self.queues.unwrap_or(now));
        let arrived = road.sent.saturating_sub(road.window);
        if self.opened.0 == 0 || road.window * 4 >= self.opened.0 * 5 {
            self.opened = (road.window, arrived);
        }
        arrived.saturating_sub(self.opened.1) >= road.window
            || self.queues.is_some_and(|since| now.duration_since(since) >= SETTLES)
            || now.duration_since(since) >= OPENS_FOR
    }
}

/// Which path large data takes to one device.
#[derive(Debug)]
pub(crate) struct LargeRoad<K> {
    takes: Option<K>,
    known: HashMap<K, Known>,
    /// The path a screen is on if data queues there, and since when.
    chokes: Option<(K, Instant)>,
}

impl<K> Default for LargeRoad<K> {
    fn default() -> Self {
        LargeRoad { takes: None, known: HashMap::new(), chokes: None }
    }
}

impl<K: Clone + Eq + std::hash::Hash> LargeRoad<K> {
    /// Chooses the path for large data, None when there is none. `waits` says whether more of it
    /// is here than its path takes, `quickest` is the path the link is on.
    pub(crate) fn look(
        &mut self,
        now: Instant,
        watch: &mut Watch<K>,
        quickest: Option<&K>,
        waits: bool,
        roads: &[Road<K>],
    ) -> Option<K> {
        self.choose(now, watch, quickest, waits, roads);
        self.takes.clone()
    }

    fn choose(&mut self, now: Instant, watch: &mut Watch<K>, quickest: Option<&K>, waits: bool, roads: &[Road<K>]) {
        let there = self.takes.as_ref().and_then(|path| roads.iter().find(|r| r.path == *path));
        let Some(road) = there else {
            self.takes = self.best(now, quickest, roads.iter()).map(|r| r.path.clone());
            return;
        };
        // A path of the link's own goes first, unless it is known to be thin.
        if road.relay && roads.iter().any(|r| !r.relay && self.worth(now, r) == f64::INFINITY) {
            let own = self.best(now, quickest, roads.iter().filter(|r| !r.relay));
            self.takes = own.map(|r| r.path.clone());
            return;
        }
        if !waits || watch.path.as_ref() != Some(&road.path) {
            *watch = Watch { path: Some(road.path.clone()), ..Watch::default() };
        }
        if !waits {
            return;
        }
        if watch.since.is_none() && road.carries >= ROOMY {
            let nearer = roads.iter().filter(|r| r.rtt * 3 <= road.rtt * 2);
            let seen = |r: &Road<K>| self.known.get(&r.path).map(|k| now.duration_since(k.at));
            let forgotten = nearer.filter(|r| seen(r).is_none_or(|ago| ago >= TRIED_AGAIN_AFTER));
            if let Some(other) = forgotten.min_by_key(|r| r.rtt) {
                self.takes = Some(other.path.clone());
                return;
            }
        }
        let quickest_now = roads.iter().map(|r| r.last).min().unwrap_or_default();
        if !watch.is_full(now, road, quickest_now) {
            return;
        }
        if let Some(other) = self.instead(now, road, road.carries, quickest, roads) {
            self.takes = Some(other);
        }
    }

    /// The paths for a screen, which needs `needs` bytes a second and takes the link's path, the one
    /// it is `on`; none when the link may choose among all. `taken` is the path the link takes for
    /// it already, and `carries` what the one it is on turned out to carry when that is less.
    ///
    /// The one that carries the screen comes first, and is the only relay. The link's own paths stay
    /// open to it, unless one is known to be thin: they often open seconds after the relays, and are
    /// nearer.
    ///
    /// Where next to nothing gets through nobody finds out what that is, but data queues there, and
    /// the congestion controller has never seen it carry enough. One that has was silent for a
    /// moment.
    ///
    /// To find out what another path carries the whole link moves there, and if that is next to
    /// nothing the pictures stand still until it has shown. So a path nobody knows is tried only
    /// when this one is `FAR_TOO_THIN`, and is remembered for longer than files do.
    fn enough(
        &mut self,
        now: Instant,
        on: &K,
        taken: Option<&K>,
        needs: f64,
        carries: Option<f64>,
        roads: &[Road<K>],
    ) -> Vec<K> {
        let taken = taken.filter(|path| roads.iter().any(|r| r.path == **path)).cloned();
        let Some(road) = roads.iter().find(|r| r.path == *on) else { return Vec::new() };
        let quickest = roads.iter().map(Road::answers_in).min().unwrap_or_default();
        let queues = |r: &Road<K>| r.queues(r.answers_in(), quickest);
        let since = self.chokes.take().filter(|(path, _)| path == on).map_or(now, |(_, since)| since);
        self.chokes = queues(road).then(|| (on.clone(), since));
        let chokes = self.chokes.is_some() && now.duration_since(since) >= SETTLES && road.carries < needs;
        let thin_before = |k: &Known| k.carries < needs && now.duration_since(k.at) >= COUNTS_FOR;
        if let Some(carries) = carries.or(chokes.then_some(road.carries)) {
            self.note(now, road, carries);
        } else if road.carries >= needs && self.known.get(on).is_some_and(thin_before) {
            self.known.remove(on); // it carries more now
        }
        let lately = |r: &Road<K>| {
            let known = self.known.get(&r.path).filter(|k| now.duration_since(k.at) < COUNTS_AT_MOST);
            known.map(|k| k.carries)
        };
        let stays = |taken: Option<K>| {
            let own = roads.iter().filter(|r| !r.relay && lately(r).is_none_or(|carries| carries >= needs));
            let own = own.map(|r| r.path.clone()).filter(|path| taken.as_ref() != Some(path));
            taken.iter().cloned().chain(own.filter(|_| taken.is_some())).collect()
        };
        let Some(carries) = lately(road).filter(|carries| *carries < needs) else { return stays(taken) };
        let others = || roads.iter().filter(|r| r.path != road.path && !queues(r));
        let tried = |k: &Known| now.duration_since(k.at) < counts(k.in_vain + TRIED_FOR_A_SCREEN);
        let known = |r: &Road<K>| self.known.get(&r.path).is_some_and(tried);
        let enough = others().filter(|r| lately(r).is_some_and(|carries| carries >= needs));
        let unknown = others().filter(|r| carries < FAR_TOO_THIN * needs && !known(r));
        let more = others().filter(|r| lately(r).is_some_and(|c| c * r.weight() > MORE * carries * road.weight()));
        let most = more.max_by(|a, b| self.last_time(a).total_cmp(&self.last_time(b)));
        if let Some(other) = enough.min_by_key(|r| r.rtt).or(self.best(now, None, unknown)) {
            return vec![other.path.clone()];
        }
        match most.map(|r| r.path.clone()) {
            Some(path) => {
                if taken.as_ref() != Some(&path) {
                    self.known.entry(road.path.clone()).and_modify(|k| k.in_vain += 1);
                }
                vec![path]
            }
            // Where the pictures stand still, and no better path is known, the link copes better by
            // itself.
            None if chokes => Vec::new(),
            None => stays(taken),
        }
    }

    /// Notes what a path carries.
    fn note(&mut self, now: Instant, road: &Road<K>, carries: f64) -> &mut Known {
        let known = self.known.entry(road.path.clone()).or_insert(Known { carries, at: now, in_vain: 0 });
        (known.carries, known.at) = (carries, now);
        known
    }

    /// Notes what a path carries. Returns the one to take instead: one that carries clearly more, or
    /// one nobody knows, None when this one is roomy or the best there is.
    fn instead(&mut self, now: Instant, road: &Road<K>, carries: f64, quickest: Option<&K>, roads: &[Road<K>]) -> Option<K> {
        let known = self.note(now, road, carries);
        if carries >= ROOMY / road.weight() {
            known.in_vain = 0;
            return None;
        }
        let other = self.best(now, quickest, roads.iter().filter(|r| r.path != road.path));
        let other = other.filter(|r| self.worth(now, r) > MORE * carries * road.weight())?;
        if self.worth(now, other) < f64::INFINITY {
            self.known.entry(road.path.clone()).and_modify(|k| k.in_vain += 1);
        }
        Some(other.path.clone())
    }

    /// What is expected of a path, in bytes a second: without limit while nobody knows.
    fn worth(&self, now: Instant, road: &Road<K>) -> f64 {
        match self.known.get(&road.path) {
            Some(known) if now.duration_since(known.at) < counts(known.in_vain) => known.carries * road.weight(),
            _ => f64::INFINITY,
        }
    }

    /// What a path carried when it was tried last, however long ago; 0 when it never was.
    fn last_time(&self, road: &Road<K>) -> f64 {
        self.known.get(&road.path).map_or(0.0, |known| known.carries * road.weight())
    }

    /// The path to take next: the one expected to carry most, then the one that did last time.
    /// Among relays nothing is known of, the one the link is on comes last, since the
    /// acknowledgements take it, and the others in the order they are answered.
    fn best<'a>(
        &self,
        now: Instant,
        quickest: Option<&K>,
        roads: impl Iterator<Item = &'a Road<K>>,
    ) -> Option<&'a Road<K>>
    where
        K: 'a,
    {
        let rank = |r: &Road<K>| (!r.relay, (quickest == Some(&r.path)) != r.relay);
        roads.max_by(|a, b| {
            let worth = self.worth(now, a).total_cmp(&self.worth(now, b));
            let before = self.last_time(a).total_cmp(&self.last_time(b));
            worth.then(before).then(rank(a).cmp(&rank(b))).then(b.rtt.cmp(&a.rtt))
        })
    }
}

/// How long it counts what a path carried, after so many tries in vain.
fn counts(in_vain: u32) -> Duration {
    (COUNTS_FOR * 2u32.pow(in_vain.min(8))).min(COUNTS_AT_MOST)
}

#[cfg(test)]
mod tests {
    use super::*;

    const MS: Duration = Duration::from_millis(1);
    const KB: f64 = 1000.0;
    /// The path the link is on, and two others that are answered later.
    const QUICK: usize = 0;
    const SECOND: usize = 1;
    const FAR: usize = 2;

    /// Files that go to a device over a few paths, looked at as the link does.
    struct Files {
        now: Instant,
        start: Instant,
        large: LargeRoad<usize>,
        watch: Watch<usize>,
        roads: Vec<Road<usize>>,
        /// What each path carries, in bytes a second.
        lines: Vec<f64>,
        /// How much later all answers come, for what holds up their way back.
        late: Duration,
        moves: Vec<(Duration, usize)>,
    }

    impl Files {
        /// Relays that are answered after `rtt_ms` and carry `line` bytes a second.
        fn new(relays: &[(u32, f64)]) -> Self {
            let quickest = relays.iter().map(|(rtt_ms, _)| *rtt_ms).min().unwrap();
            let road = |(path, (rtt_ms, _)): (usize, &(u32, f64))| Road {
                path,
                relay: true,
                rtt: MS * *rtt_ms,
                last: MS * *rtt_ms,
                unanswered: Duration::ZERO,
                behind: MS * (rtt_ms - quickest),
                sent: 0,
                window: 38_400,
                carries: 0.0,
            };
            let now = Instant::now();
            Files {
                now,
                start: now,
                large: LargeRoad::default(),
                watch: Watch::default(),
                roads: relays.iter().enumerate().map(road).collect(),
                lines: relays.iter().map(|(_, line)| *line).collect(),
                late: Duration::ZERO,
                moves: Vec::new(),
            }
        }

        /// Looks at the paths for so long, while more data waits than they take or while none does.
        fn run(&mut self, lasts: Duration, waits: bool) {
            let until = self.now + lasts;
            let every = LOOK_EVERY.as_secs_f64();
            while self.now < until {
                self.now += LOOK_EVERY;
                let takes = self.large.look(self.now, &mut self.watch, Some(&QUICK), waits, &self.roads).unwrap();
                if self.moves.last().is_none_or(|(_, path)| *path != takes) {
                    self.moves.push((self.now - self.start, takes));
                }
                for (road, line) in self.roads.iter_mut().zip(&self.lines) {
                    let rtt = road.rtt.as_secs_f64();
                    let mut queue = 0.0;
                    if waits && road.path == takes {
                        let sends = line.min(road.window as f64 / rtt);
                        // The window opens with what arrives, up to twice what is under way.
                        road.window = (road.window as f64 + sends * every).min((2.8 * line * rtt).max(38_400.0)) as u64;
                        road.sent += (sends * every) as u64;
                        road.carries = road.carries.max(sends).min(*line);
                        queue = (road.window as f64 / line - rtt).max(0.0);
                    }
                    road.last = road.rtt + self.late + Duration::from_secs_f64(queue);
                }
            }
        }

        fn takes(&self) -> usize {
            self.moves.last().unwrap().1
        }
    }

    #[test]
    fn large_data_tries_the_paths_and_stays_on_a_roomy_one() {
        let mut files = Files::new(&[(110, 50.0 * KB), (140, 30.0 * KB), (240, 3000.0 * KB)]);
        files.run(Duration::from_secs(600), true);
        // The link's own path comes last, and is not needed.
        let order: Vec<usize> = files.moves.iter().map(|(_, path)| *path).collect();
        assert_eq!(order, [SECOND, FAR]);
        assert!(files.moves[1].0 <= Duration::from_secs(3), "{:?}", files.moves);
    }

    #[test]
    fn large_data_settles_where_most_gets_through() {
        let mut files = Files::new(&[(110, 60.0 * KB), (140, 90.0 * KB), (240, 40.0 * KB)]);
        files.run(Duration::from_secs(3600), true);
        assert_eq!(files.takes(), SECOND);
        // Each try in vain doubles the time to the next.
        assert!(files.moves.len() <= 40, "{} moves", files.moves.len());
        let late = files.moves.iter().filter(|(at, _)| *at > Duration::from_secs(1800)).count();
        assert!(late <= 8, "{late} moves in the second half hour");
    }

    #[test]
    fn what_holds_up_all_answers_says_nothing_about_a_path() {
        let mut files = Files::new(&[(110, 400.0 * KB), (140, 200.0 * KB), (240, 3000.0 * KB)]);
        files.run(Duration::from_secs(5), true);
        assert_eq!(files.takes(), FAR);
        files.run(Duration::from_secs(30), false);
        let moves = files.moves.len();
        // The path starts over, and the answers of all paths wait for two seconds.
        (files.roads[FAR].window, files.roads[FAR].carries) = (38_400, 0.0);
        files.late = Duration::from_secs(2);
        files.run(Duration::from_secs(1), true);
        files.late = Duration::ZERO;
        files.run(Duration::from_secs(60), true);
        assert_eq!(files.moves.len(), moves, "{:?}", files.moves);
    }

    /// After how many looks a path counts as full. `reads` gives its window, the bytes sent on it, and how
    /// late its last answer and that of the quickest path came, in milliseconds.
    fn full_after(reads: impl Fn(u32) -> (u64, u64, u32, u32)) -> u32 {
        let (start, mut watch) = (Instant::now(), Watch::default());
        let mut road = Files::new(&[(110, 0.0), (150, 0.0)]).roads.remove(1);
        for look in 0..100 {
            let (window, sent, last, quickest) = reads(look);
            (road.window, road.sent, road.last) = (window, sent, MS * last);
            if watch.is_full(start + LOOK_EVERY * look, &road, MS * quickest) {
                return look;
            }
        }
        100
    }

    #[test]
    fn a_path_is_full_once_data_queues_on_it() {
        // Its own answers come 300 ms later than they do at best, for more than half a second.
        assert_eq!(full_after(|look| (40_000, 0, if look < 5 { 150 } else { 460 }, 110)), 5 + 6);
        // A moment does not count, nor what holds up the answers of every path.
        let patience = (OPENS_FOR.as_millis() / LOOK_EVERY.as_millis()) as u32;
        assert_eq!(full_after(|look| (40_000, 0, if look % 6 < 5 { 460 } else { 150 }, 110)), patience);
        assert_eq!(full_after(|_| (40_000, 0, 1150, 1110)), patience);
        // On a long path half a round trip is no queue.
        assert_eq!(full_after(|_| (40_000, 0, 150 + 149, 110)), patience);
    }

    #[test]
    fn a_path_is_full_once_a_window_arrived_and_opened_no_more() {
        // 40 KB arrive between two looks. The window doubles with the first four and then stays.
        let window = |look: u32| 40_000 << look.min(4);
        let sent = |look: u32| window(look) + 40_000 * u64::from(look);
        assert_eq!(full_after(|look| (window(look), sent(look), 150, 110)), 4 + 16);
        // It still opens, by less than a quarter with each look.
        let opens = |look: u32| (40_000.0 * 1.1f64.powi(look as i32)) as u64;
        assert_eq!(full_after(|look| (opens(look), opens(look) + 20_000 * u64::from(look), 150, 110)), 40);
    }

    #[test]
    fn a_path_of_the_links_own_that_opens_later_is_tried() {
        let mut files = Files::new(&[(110, 50.0 * KB), (140, 3000.0 * KB), (160, 5000.0 * KB)]);
        let own = files.roads.pop().unwrap();
        files.run(Duration::from_secs(60), true);
        assert_eq!(files.takes(), SECOND);
        files.roads.push(Road { relay: false, ..own });
        files.run(LOOK_EVERY, true);
        assert_eq!(files.takes(), FAR);
    }

    #[test]
    fn a_path_of_the_links_own_goes_first_unless_it_is_thin() {
        let mut files = Files::new(&[(110, 900.0 * KB), (140, 900.0 * KB), (160, 600.0 * KB)]);
        files.roads[FAR].relay = false;
        files.run(Duration::from_secs(600), true);
        assert_eq!(files.moves, [(LOOK_EVERY, FAR)]);

        let mut files = Files::new(&[(110, 900.0 * KB), (140, 900.0 * KB), (160, 60.0 * KB)]);
        files.roads[FAR].relay = false;
        files.run(Duration::from_secs(60), true);
        assert_eq!(files.moves[0].1, FAR);
        assert_eq!(files.takes(), QUICK, "the one of two equal relays that is answered first");
    }

    #[test]
    fn a_nearer_path_is_tried_again_after_hours() {
        let mut files = Files::new(&[(110, 50.0 * KB), (140, 30.0 * KB), (240, 3000.0 * KB)]);
        files.run(Duration::from_secs(60), true);
        files.lines[SECOND] = 2000.0 * KB;
        files.run(TRIED_AGAIN_AFTER / 2, false);
        files.run(Duration::from_secs(60), true);
        assert_eq!(files.takes(), FAR);
        files.run(TRIED_AGAIN_AFTER, false);
        files.run(Duration::from_secs(60), true);
        assert_eq!(files.takes(), SECOND);
    }

    #[test]
    fn a_path_that_is_gone_is_left_at_once() {
        let mut files = Files::new(&[(110, 50.0 * KB), (140, 30.0 * KB), (240, 3000.0 * KB)]);
        files.run(Duration::from_secs(60), true);
        files.roads.truncate(2);
        files.run(LOOK_EVERY, true);
        assert_ne!(files.takes(), FAR);
    }

    /// What the link does for a screen that needs `NEEDS`, from the path it is `on`.
    fn screen(large: &mut LargeRoad<usize>, on: usize, taken: Option<usize>, carries: Option<f64>, roads: &[Road<usize>]) -> Option<usize> {
        large.enough(Instant::now(), &on, taken.as_ref(), 200.0 * KB, carries, roads).first().copied()
    }

    #[test]
    fn a_screen_takes_the_quickest_path_that_carries_it() {
        let roads = Files::new(&[(110, 0.0), (140, 0.0), (160, 0.0), (240, 0.0)]).roads;
        let mut large = LargeRoad::default();
        assert_eq!(screen(&mut large, QUICK, None, None, &roads), None, "the link chooses while nothing is known");
        // Too thin, one after the other, until one carries it.
        assert_eq!(screen(&mut large, QUICK, None, Some(40.0 * KB), &roads), Some(SECOND));
        assert_eq!(screen(&mut large, SECOND, Some(SECOND), Some(60.0 * KB), &roads), Some(2));
        assert_eq!(screen(&mut large, 2, Some(2), None, &roads), Some(2));
        // The next screen goes there at once. A file has found a roomier path, and it stays.
        large.instead(Instant::now(), &roads[2], 300.0 * KB, None, &roads);
        large.instead(Instant::now(), &roads[3], 3000.0 * KB, None, &roads);
        assert_eq!(screen(&mut large, QUICK, None, None, &roads), Some(2));
        // Once that is too thin as well, the roomier one carries the screen.
        assert_eq!(screen(&mut large, 2, Some(2), Some(100.0 * KB), &roads), Some(3));
        // The path it took is gone. Of the others the one that carried most is the best there is.
        assert_eq!(screen(&mut large, QUICK, Some(3), None, &roads[..3]), Some(2));
        assert_eq!(screen(&mut large, 2, Some(3), None, &roads[..3]), None);
    }

    /// To find out what a path carries costs the pictures more than they gain where they nearly fit.
    #[test]
    fn a_screen_tries_a_path_nobody_knows_only_when_its_own_is_far_too_thin() {
        let roads = Files::new(&[(110, 0.0), (140, 0.0), (240, 0.0)]).roads;
        let mut large = LargeRoad::default();
        assert_eq!(screen(&mut large, QUICK, None, Some(120.0 * KB), &roads), None);
        assert_eq!(screen(&mut large, QUICK, None, Some(90.0 * KB), &roads), Some(SECOND));
        // One that is known to carry the screen goes before one nobody knows.
        let mut large = LargeRoad::default();
        large.note(Instant::now(), &roads[FAR], 250.0 * KB);
        assert_eq!(screen(&mut large, QUICK, None, Some(40.0 * KB), &roads), Some(FAR));
        // One that is known to carry more needs no trying, unless it is hardly more.
        let mut large = LargeRoad::default();
        large.note(Instant::now(), &roads[FAR], 140.0 * KB);
        assert_eq!(screen(&mut large, QUICK, None, Some(120.0 * KB), &roads), None);
        large.note(Instant::now(), &roads[FAR], 170.0 * KB);
        assert_eq!(screen(&mut large, QUICK, None, Some(120.0 * KB), &roads), Some(FAR));
        large.note(Instant::now(), &roads[SECOND], 250.0 * KB);
        assert_eq!(screen(&mut large, QUICK, None, Some(90.0 * KB), &roads), Some(SECOND));
        // A relay is a shared server, so it has to carry clearly more than a path of the link's own.
        let (mut large, mut roads) = (LargeRoad::default(), roads);
        roads[QUICK].relay = false;
        large.note(Instant::now(), &roads[SECOND], 170.0 * KB);
        assert_eq!(screen(&mut large, QUICK, None, Some(120.0 * KB), &roads), None);
    }

    #[test]
    fn a_screen_takes_no_path_on_which_data_queues() {
        let mut roads = Files::new(&[(110, 0.0), (140, 0.0), (240, 0.0)]).roads;
        let mut large = LargeRoad::default();
        roads[SECOND].last = MS * 900;
        assert_eq!(screen(&mut large, QUICK, Some(QUICK), Some(40.0 * KB), &roads), Some(FAR));
        roads[FAR].unanswered = MS * 1500;
        assert_eq!(screen(&mut large, QUICK, Some(QUICK), Some(40.0 * KB), &roads), Some(QUICK));
    }

    /// The path the link takes for a screen on QUICK after looks 250 ms apart, and what each path
    /// was answered in when it looked.
    fn chokes(large: &mut LargeRoad<usize>, looks: u32, roads: &[Road<usize>]) -> Option<usize> {
        let start = Instant::now();
        let looks = (0..looks).map(|n| large.enough(start + MS * 250 * n, &QUICK, Some(&QUICK), 200.0 * KB, None, roads));
        looks.last().unwrap().first().copied()
    }

    /// Next to nothing gets through, so nobody can find out how much that is.
    #[test]
    fn a_screen_leaves_a_path_that_chokes_at_once() {
        let mut roads = Files::new(&[(110, 0.0), (140, 0.0), (240, 0.0)]).roads;
        roads[QUICK].carries = 8.0 * KB;
        assert_eq!(chokes(&mut LargeRoad::default(), 10, &roads), Some(QUICK), "it is answered in time");
        for (last, unanswered) in [(1400, 0), (110, 1400)] {
            (roads[QUICK].last, roads[QUICK].unanswered) = (MS * last, MS * unanswered);
            assert_eq!(chokes(&mut LargeRoad::default(), 3, &roads), Some(QUICK), "that may be a large picture");
            assert_eq!(chokes(&mut LargeRoad::default(), 4, &roads), Some(SECOND));
        }
        // It carried more than enough a moment ago, so it is only silent. That it still does nobody knows.
        roads[QUICK].carries = 800.0 * KB;
        let mut large = LargeRoad::default();
        assert_eq!(chokes(&mut large, 10, &roads), Some(QUICK));
        assert!(large.known.is_empty());
        // The way out of the other device is choked, which holds up the answers of all paths.
        roads[QUICK].carries = 8.0 * KB;
        (roads[SECOND].last, roads[FAR].last) = (MS * 1500, MS * 1450);
        assert_eq!(chokes(&mut LargeRoad::default(), 10, &roads), Some(QUICK));
        // The others carry even less, so the link looks for a way out by itself.
        (roads[SECOND].last, roads[FAR].last) = (MS * 140, MS * 240);
        let mut large = LargeRoad::default();
        for path in [SECOND, FAR] {
            large.note(Instant::now(), &roads[path], KB);
        }
        assert_eq!(chokes(&mut large, 10, &roads), None);
    }

    /// A relay stands still for half a second now and then, and a link that has just moved has not
    /// waited on its new path yet.
    #[test]
    fn a_path_chokes_only_after_it_did_for_a_while() {
        let calm = Files::new(&[(110, 0.0), (140, 0.0), (240, 0.0)]).roads;
        let choked = |path: usize| {
            let mut roads = calm.clone();
            (roads[path].last, roads[path].carries) = (MS * 1400, 8.0 * KB);
            roads
        };
        // Which path the link is on at each look, 250 ms apart, and which of them chokes.
        let leaves = |looks: &[(usize, Option<usize>)]| {
            let (mut large, start) = (LargeRoad::default(), Instant::now());
            let looks = looks.iter().zip(0..).map(|((on, chokes), n)| {
                let roads = chokes.map_or(calm.clone(), choked);
                large.enough(start + MS * 250 * n, on, Some(on), 200.0 * KB, None, &roads).first() != Some(on)
            });
            looks.collect::<Vec<_>>()
        };
        assert_eq!(leaves(&[(QUICK, Some(QUICK)); 4]), [false, false, false, true]);
        let (still, answers) = ((QUICK, Some(QUICK)), (QUICK, None));
        assert_eq!(leaves(&[still, still, answers, still, still, still]), [false; 6]);
        assert_eq!(leaves(&[still, still, still, (SECOND, Some(SECOND)), (SECOND, Some(SECOND))]), [false; 5]);
    }

    /// A direct path opens when the devices have found each other, often seconds after a relay had
    /// to be left for another.
    #[test]
    fn a_screen_on_a_relay_leaves_the_links_own_paths_open() {
        let mut roads = Files::new(&[(110, 0.0), (240, 0.0), (70, 0.0)]).roads;
        let (relay, own) = (1, 2);
        roads[own].relay = false;
        let (mut large, start) = (LargeRoad::default(), Instant::now());
        let mut paths = |after: Duration, on: usize, carries: Option<f64>, roads: &[Road<usize>]| {
            large.enough(start + after, &on, Some(&relay), 200.0 * KB, carries, roads)
        };
        assert_eq!(paths(MS, relay, None, &roads[..2]), [relay], "no other relay");
        assert_eq!(paths(MS, relay, None, &roads), [relay, own]);
        assert_eq!(paths(MS, own, None, &roads), [relay, own], "the relay stays the one to go back to");
        // It nearly fits, and still the link goes back, since the relay does carry the screen.
        assert_eq!(paths(MS, own, Some(150.0 * KB), &roads), [relay]);
        assert_eq!(paths(COUNTS_AT_MOST - MS, relay, None, &roads), [relay]);
        assert_eq!(paths(COUNTS_AT_MOST + MS * 2, relay, None, &roads), [relay, own], "it may carry more by now");
        // Nothing is taken for the screen, so the link chooses among all.
        let mut large = LargeRoad::default();
        assert!(large.enough(start, &relay, None, 200.0 * KB, None, &roads).is_empty());
    }

    /// A relay that stood still for a moment carries as much as before afterwards.
    #[test]
    fn a_path_that_carries_more_again_is_no_longer_thin() {
        let mut roads = Files::new(&[(110, 0.0), (140, 0.0)]).roads;
        let (mut large, start) = (LargeRoad::default(), Instant::now());
        let enough = |large: &mut LargeRoad<usize>, secs, carries, roads: &[Road<usize>]| {
            large.enough(start + Duration::from_secs(secs), &QUICK, None, 200.0 * KB, carries, roads).first().copied()
        };
        enough(&mut large, 0, Some(150.0 * KB), &roads);
        large.note(start, &roads[SECOND], 250.0 * KB);
        assert_eq!(enough(&mut large, 25, None, &roads), Some(SECOND));
        // The congestion controller believes in what a path carried for a few seconds.
        roads[QUICK].carries = 900.0 * KB;
        assert_eq!(enough(&mut large, 10, None, &roads), Some(SECOND));
        assert_eq!(enough(&mut large, 25, None, &roads), None);
        roads[QUICK].carries = 100.0 * KB;
        assert_eq!(enough(&mut large, 30, None, &roads), None, "nobody has said so since");
    }

    #[test]
    fn a_screen_that_no_path_carries_does_not_wander() {
        let roads = Files::new(&[(110, 0.0), (140, 0.0), (240, 0.0)]).roads;
        let lines = [90.0 * KB, 60.0 * KB, 50.0 * KB];
        let (mut large, start) = (LargeRoad::default(), Instant::now());
        let (mut on, mut taken, mut moves) = (QUICK, None, Vec::new());
        for second in 0..1800 {
            let now = start + Duration::from_secs(second);
            taken = large.enough(now, &on, taken.as_ref(), 200.0 * KB, Some(lines[on]), &roads).first().copied();
            if let Some(path) = taken.filter(|path| *path != on) {
                on = path;
                moves.push(second);
            }
        }
        assert_eq!(on, QUICK);
        // Three moves to try them all. Then one is tried now and then, there and back.
        assert!(moves[..3] == [0, 1, 2] && moves[3] >= 80 && moves.len() <= 18, "{moves:?}");
    }
}
