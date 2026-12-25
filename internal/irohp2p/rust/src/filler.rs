//! Shows what the link's path carries.
//!
//! A screen is sent at a rate of its own, so the congestion controller never sees more of the path
//! than that rate, and the pictures would stay as coarse as they began. Kept busy for a few round
//! trips, the path shows what it carries. So for as long as the link is asked to, datagrams of
//! nothing make up what is missing to the rate asked for. How high that may be is up to the caller,
//! who sees the round trips grow when it was too much.
//!
//! Only a few milliseconds' worth of them wait here at a time, so a picture waits no longer than
//! that behind them, and none are added while other data is enough.

use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

use bytes::Bytes;
use iroh::endpoint::{Connection, PathId};

use crate::large_data::LargeStreams;

/// The first byte of a datagram of nothing. It ends where it is read.
const NOTHING: u8 = 0;
/// How often what has left is compared with what should have.
const EVERY: Duration = Duration::from_millis(2);
/// How much waits here at most, and how much is made up at most of what could not leave.
const AHEAD: Duration = Duration::from_millis(4);
/// The same when the timer is late, as it is on Windows.
const LATE: Duration = Duration::from_millis(20);
/// For how long it counts that others sent more than the rate. Each picture leaves at once, and
/// nothing has to go out behind a large one until it has passed.
const APART: Duration = Duration::from_millis(200);

pub(crate) struct Filler {
    conn: Connection,
    large: Arc<LargeStreams>,
    /// The bytes of datagrams the link holds at most.
    buffer: usize,
    asked: Mutex<Asked>,
    /// How many of the bytes that wait here are of nothing, at most.
    nothing: AtomicUsize,
}

#[derive(Default)]
struct Asked {
    until: Option<Instant>,
    bytes_per_second: f64,
    runs: bool,
}

impl Filler {
    pub(crate) fn new(conn: Connection, large: Arc<LargeStreams>, buffer: usize) -> Arc<Self> {
        Arc::new(Filler { conn, large, buffer, asked: Mutex::default(), nothing: AtomicUsize::new(0) })
    }

    /// Has `bytes_per_second` leave in all for `length`. Zero ends it.
    pub(crate) fn fill(self: &Arc<Self>, length: Duration, bytes_per_second: f64) {
        let mut asked = self.asked.lock().unwrap();
        asked.until = (bytes_per_second > 0.0).then(|| Instant::now() + length);
        asked.bytes_per_second = bytes_per_second;
        if asked.until.is_none() || asked.runs {
            return;
        }
        if let Ok(rt) = crate::tokio_rt() {
            asked.runs = true;
            rt.spawn(self.clone().run());
        }
    }

    async fn run(self: Arc<Self>) {
        let mut every = tokio::time::interval(EVERY);
        every.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Skip);
        let mut due = Due::default();
        loop {
            every.tick().await;
            let now = Instant::now();
            let Some(rate) = self.asked(now) else {
                // The few that still wait are gone in a moment. Everything after them is of others.
                self.nothing.store(0, Ordering::Relaxed);
                return;
            };
            let path = self.conn.paths().iter().find(|p| p.is_selected()).map(|p| (p.id(), p.stats().sent_bytes));
            let (Some((path, sent)), Some(size)) = (path, self.conn.max_datagram_size()) else { continue };
            let waits = self.waits();
            let packets = due.look(now, path, sent, waits as u64, rate, size as u64) as usize;
            let nothing = self.nothing.load(Ordering::Relaxed).min(waits);
            self.nothing.store(nothing + packets * size, Ordering::Relaxed);
            self.large.others((packets * size) as i64);
            let packet = Bytes::from(vec![NOTHING; size]);
            for _ in 0..packets {
                let _ = self.conn.send_datagram(packet.clone());
            }
        }
    }

    /// The rate asked for, None once it is over.
    fn asked(&self, now: Instant) -> Option<f64> {
        let mut asked = self.asked.lock().unwrap();
        asked.runs = asked.until.is_some_and(|until| now < until);
        asked.runs.then_some(asked.bytes_per_second)
    }

    /// The bytes of datagrams that wait here.
    fn waits(&self) -> usize {
        let empty = self.buffer - std::mem::size_of::<Bytes>();
        empty.saturating_sub(self.conn.datagram_send_buffer_space())
    }

    /// The bytes of datagrams that wait here, without those of nothing.
    pub(crate) fn others_wait(&self) -> usize {
        self.waits().saturating_sub(self.nothing.load(Ordering::Relaxed))
    }
}

/// Whether the other device sent a datagram only to fill the path.
pub(crate) fn is_nothing(datagram: &[u8]) -> bool {
    datagram.first() == Some(&NOTHING)
}

/// What is missing to the rate asked for.
#[derive(Default)]
struct Due {
    path: Option<PathId>,
    at: Option<Instant>,
    /// How many bytes should have been sent on the path by now.
    aim: f64,
}

impl Due {
    /// How many packets of `size` bytes are missing on the path the link is on. `sent` is what was
    /// sent on it and `waits` what is about to be.
    fn look(&mut self, now: Instant, path: PathId, sent: u64, waits: u64, rate: f64, size: u64) -> u64 {
        let there = (sent + waits) as f64;
        let before = self.at.replace(now).filter(|_| self.path == Some(path));
        self.path = Some(path);
        let Some(before) = before else {
            self.aim = there;
            return 0;
        };
        let passed = now.duration_since(before).min(LATE);
        let ahead = rate * passed.max(AHEAD).as_secs_f64() + size as f64;
        // Beyond that, what others sent too much is no reason to send less later on.
        let beyond = rate * APART.as_secs_f64();
        self.aim = (self.aim + rate * passed.as_secs_f64()).clamp(there - beyond, there + ahead);
        let missing = (self.aim - there).min(ahead - waits as f64);
        (missing.max(0.0) / size as f64) as u64
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    const SIZE: u64 = 1_200;
    const RATE: f64 = 1_200_000.0;

    fn ms(ms: u64) -> Duration {
        Duration::from_millis(ms)
    }

    /// Looks every 2 ms for a second at a path on which others send `others` bytes each time, and
    /// from which `leaves` bytes leave each time. Returns the packets of nothing.
    fn second(others: u64, leaves: u64) -> u64 {
        let (mut due, start) = (Due::default(), Instant::now());
        let (mut sent, mut waits, mut nothing) = (0, 0, 0);
        for i in 0..=500 {
            waits += others;
            let left = waits.min(leaves);
            (sent, waits) = (sent + left, waits - left);
            let packets = due.look(start + ms(2 * i), PathId::ZERO, sent, waits, RATE, SIZE);
            assert!(packets == 0 || waits + packets * SIZE <= 5 * SIZE, "{packets} more behind {waits} bytes");
            (waits, nothing) = (waits + packets * SIZE, nothing + packets);
        }
        nothing
    }

    #[test]
    fn makes_up_what_is_missing() {
        assert!((990..=1_000).contains(&second(0, 1 << 20)), "{}", second(0, 1 << 20));
        assert!((490..=500).contains(&second(1_200, 1 << 20)), "{}", second(1_200, 1 << 20));
        assert_eq!(second(2_400, 1 << 20), 0);
        assert_eq!(second(4_800, 1 << 20), 0);
    }

    #[test]
    fn counts_the_pictures_between_which_it_sends() {
        // A picture every 16, 48 or 150 ms leaves at once, half or all of what was asked for. The
        // first one had left before.
        for apart in [8, 24, 75] {
            for (picture, least, most) in [(1_200 * apart, 490, 500 + apart), (2_400 * apart, 0, 2 * apart)] {
                let (mut due, start) = (Due::default(), Instant::now());
                let (mut sent, mut nothing) = (0, 0);
                for i in 0..=500 {
                    sent += if i % apart == 0 { picture } else { 0 };
                    let packets = due.look(start + ms(2 * i), PathId::ZERO, sent, 0, RATE, SIZE);
                    (sent, nothing) = (sent + packets * SIZE, nothing + packets);
                }
                assert!((least..=most).contains(&nothing), "{nothing} packets beside {picture} bytes every {apart} looks");
            }
        }
        // A file that was much faster does not count for longer than that.
        let (mut due, start) = (Due::default(), Instant::now());
        due.look(start, PathId::ZERO, 0, 0, RATE, SIZE);
        let packets = |at: u64, due: &mut Due| due.look(start + ms(at), PathId::ZERO, 9_000_000, 0, RATE, SIZE);
        assert_eq!((2..=200).step_by(2).map(|at| packets(at, &mut due)).sum::<u64>(), 0);
        assert!((202..=210).step_by(2).map(|at| packets(at, &mut due)).sum::<u64>() > 0);
    }

    #[test]
    fn does_not_pile_up() {
        // Half of what was asked for leaves.
        assert!((495..=505).contains(&second(0, 1_200)), "{}", second(0, 1_200));
        // Others hand over twice what leaves, so soon enough waits.
        assert!(second(1_200, 600) <= 4, "{}", second(1_200, 600));
    }

    #[test]
    fn begins_anew_on_another_path_and_after_a_pause() {
        let (mut due, start) = (Due::default(), Instant::now());
        assert_eq!(due.look(start, PathId::ZERO, 5_000_000, 0, RATE, SIZE), 0);
        assert_eq!(due.look(start + ms(10), PathId::ZERO, 5_000_000, 0, RATE, SIZE), 10);
        assert_eq!(due.look(start + ms(20), PathId::from(1u8), 700, 0, RATE, SIZE), 0);
        // A computer that slept for a minute owes no minute of packets.
        assert_eq!(due.look(start + ms(60_020), PathId::from(1u8), 700, 0, RATE, SIZE), 20);
    }
}
