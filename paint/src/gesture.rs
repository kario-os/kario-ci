//! What a finger drags when the renderer follows it itself (feature
//! "drag", 23-renderer-protocol.md §3 and §4, 37-motion.md §5 item 12): how fast
//! the finger went, whether letting go goes through or back, the page
//! settling from the finger's speed, a list flung on, and the rows a step
//! of a dragged page is made of. Distances are logical pixels, speeds
//! logical pixels a second, unless a share of the width is said.

use std::collections::VecDeque;
use std::time::{Duration, Instant};

use crate::motion;

/// The Shell's gesture distances (shell/touch.go's touchSlop, touchEdge,
/// touchSwipe): a finger that moves no further is still a tap; a swipe
/// inwards from this close to the left or the right edge is Back; a Back
/// dragged this far goes through however slowly.
pub const SLOP: f32 = 8.0;
pub const EDGE: f32 = 20.0;
pub const SWIPE: f32 = 24.0;

/// Let go at least this fast, a page goes the way the finger went however
/// short the drag (past SLOP), or back where it was if the finger went
/// back; slower, the distance decides. The Shell's flick home from the
/// bottom edge is as fast (shell/touch.go's touchFling).
pub const FLING: f32 = 250.0;

/// A list let go faster than FLING_MIN scrolls on, slowing down by a
/// factor e every FRICTION_MS, until slower than FLING_STOP; never faster
/// than FLING_MAX (a finger's report off by a lot).
pub const FLING_MIN: f32 = 50.0;
pub const FLING_STOP: f32 = 20.0;
pub const FLING_MAX: f32 = 6000.0;
pub const FRICTION_MS: f32 = 325.0;

/// A page let go goes the rest of the way in that share of SETTLE_MS (a
/// whole width at rest), sooner when the finger was faster, never in less
/// than SETTLE_MIN_MS.
pub const SETTLE_MS: f32 = 300.0;
pub const SETTLE_MIN_MS: f32 = 80.0;

/// The finger's speed is taken over its reports of the last HORIZON; held
/// still longer than STILL before it lifts, it let go at rest.
const HORIZON: Duration = Duration::from_millis(80);
const STILL: Duration = Duration::from_millis(50);

/// While the renderer scrolls a list, the Shell hears where at most this
/// often (its focus follows what shows).
pub const REPORT: Duration = Duration::from_millis(50);

/// A page gone through shows until the Shell's frame of it comes, at most
/// this long; then the frame the Shell last sent.
pub const HOLD: Duration = Duration::from_millis(1000);

/// A finger's last reports: when (a monotonic clock) and where.
#[derive(Default)]
pub struct Tracker {
    pts: VecDeque<(Duration, f32, f32)>,
}

impl Tracker {
    pub fn add(&mut self, at: Duration, x: f32, y: f32) {
        // Two clocks (a kernel's stamp, then the time read): never back.
        let at = self.pts.back().map_or(at, |&(t, _, _)| at.max(t));
        self.pts.push_back((at, x, y));
        while self.pts.len() > 2 && self.pts.front().is_some_and(|&(t, _, _)| at - t > HORIZON) {
            self.pts.pop_front();
        }
    }

    /// Where the finger lifted: a report of its own only if it moved, as
    /// a touchscreen's lifting names no new place (the same place later
    /// would slow it down).
    pub fn lift(&mut self, at: Duration, x: f32, y: f32) {
        if self.pts.back().is_none_or(|&(_, px, py)| px != x || py != y) {
            self.add(at, x, y);
        }
    }

    /// How fast the finger went when it lifted at `up`: the slope of its
    /// reports over the last HORIZON (least squares), at rest if it was
    /// held still before.
    pub fn velocity(&self, up: Duration) -> (f32, f32) {
        let Some(&(last, _, _)) = self.pts.back() else { return (0.0, 0.0) };
        if up.saturating_sub(last) > STILL {
            return (0.0, 0.0);
        }
        let pts: Vec<(f32, f32, f32)> = self.pts.iter().filter(|p| last - p.0 <= HORIZON).map(|p| ((p.0.as_secs_f64() - last.as_secs_f64()) as f32, p.1, p.2)).collect();
        if pts.len() < 2 {
            return (0.0, 0.0);
        }
        let n = pts.len() as f32;
        let tm = pts.iter().map(|p| p.0).sum::<f32>() / n;
        let den: f32 = pts.iter().map(|p| (p.0 - tm).powi(2)).sum();
        if den <= 1e-9 {
            return (0.0, 0.0);
        }
        let slope = |v: fn(&(f32, f32, f32)) -> f32| {
            let vm = pts.iter().map(v).sum::<f32>() / n;
            (pts.iter().map(|p| (p.0 - tm) * (v(p) - vm)).sum::<f32>() / den).clamp(-FLING_MAX, FLING_MAX)
        };
        (slope(|p| p.1), slope(|p| p.2))
    }
}

/// Whether a page let go `d` the way it goes through, the finger going
/// `v` that way, goes through: flung that way, yes (past SLOP); flung
/// back, no; else once past `far` (SWIPE for Back, half the width for
/// the image beside).
pub fn commits(d: f32, v: f32, far: f32) -> bool {
    if v <= -FLING {
        false
    } else if v >= FLING {
        d >= SLOP
    } else {
        d >= far
    }
}

/// A page let go at `from` (a share of the width) going to `to` (0: back
/// where it was; 1 or -1: through), starting at the finger's speed `v`
/// (shares a second) and coming to rest there: a cubic from that speed to
/// none, never past `lo` and `hi`. The finger's speed carries on, nothing
/// starts again from rest.
#[derive(Clone, Copy, Debug)]
pub struct Settle {
    from: f32,
    to: f32,
    v: f32,
    start: Instant,
    dur: f32,
    lo: f32,
    hi: f32,
}

impl Settle {
    pub fn new(from: f32, to: f32, v: f32, (lo, hi): (f32, f32), start: Instant) -> Settle {
        let way = (to - from).abs();
        let mut dur = (SETTLE_MS * way).max(SETTLE_MIN_MS) / 1000.0;
        // Faster than from rest: the cubic starting at v reaches the end
        // at rest in 3 × way / v, overshooting it if given longer.
        let toward = v * (to - from).signum();
        if toward > 0.0 {
            dur = dur.min(3.0 * way / toward).max(SETTLE_MIN_MS / 1000.0);
        }
        Settle { from, to, v, start, dur, lo, hi }
    }

    fn t(&self, now: Instant) -> f32 {
        (now.saturating_duration_since(self.start).as_secs_f32() / self.dur).clamp(0.0, 1.0)
    }

    pub fn at(&self, now: Instant) -> f32 {
        let t = self.t(now);
        let h = t * t * (3.0 - 2.0 * t);
        let m = t * (1.0 - t) * (1.0 - t);
        (self.from + (self.to - self.from) * h + self.v * self.dur * m).clamp(self.lo, self.hi)
    }

    pub fn to(&self) -> f32 {
        self.to
    }

    pub fn done(&self, now: Instant) -> bool {
        self.t(now) >= 1.0
    }
}

/// A list let go at `v` (its offset growing a second; the content going up
/// grows it), scrolling on from `from` and slowing down, stopping at 0
/// and `max`: offset from + v·τ·(1 − e^(−t/τ)), τ FRICTION_MS.
#[derive(Clone, Copy, Debug)]
pub struct Fling {
    from: f32,
    v: f32,
    max: f32,
    start: Instant,
}

impl Fling {
    /// None when the finger let go slower than FLING_MIN.
    pub fn new(from: f32, v: f32, max: f32, start: Instant) -> Option<Fling> {
        (v.abs() >= FLING_MIN).then(|| Fling { from, v: v.clamp(-FLING_MAX, FLING_MAX), max: max.max(0.0), start })
    }

    fn decay(&self, now: Instant) -> (f32, f32) {
        let tau = FRICTION_MS / 1000.0;
        let k = (-now.saturating_duration_since(self.start).as_secs_f32() / tau).exp();
        ((self.from + self.v * tau * (1.0 - k)).clamp(0.0, self.max), self.v * k)
    }

    pub fn at(&self, now: Instant) -> f32 {
        self.decay(now).0
    }

    #[cfg(test)]
    pub fn speed(&self, now: Instant) -> f32 {
        self.decay(now).1
    }

    /// Slower than FLING_STOP, or against the end it went to.
    pub fn done(&self, now: Instant) -> bool {
        let (o, v) = self.decay(now);
        v.abs() < FLING_STOP || (v > 0.0 && o >= self.max) || (v < 0.0 && o <= 0.0)
    }

    /// Where it stops (the headless renderer's fling, at once).
    pub fn end(&self) -> f32 {
        (self.from + self.v * FRICTION_MS / 1000.0).clamp(0.0, self.max)
    }

    /// The same over a list moved by `by` (rows put above it), stopping
    /// at `max`.
    pub fn shifted(self, by: f32, max: f32) -> Fling {
        Fling { from: self.from + by, max: max.max(0.0), ..self }
    }
}

/// A step of Back dragged `x` of the way (0 to 1 from the left edge, 0 to
/// -1 from the right): in rows top..bottom the page dragged slides by x of
/// the width (to the right positive) over the page Back shows (`under`;
/// `dim` the same darker, as under a pop), which comes in from a third of
/// the way out on the side the finger came from, as a pop at that
/// progress (motion::slide), mirrored from the right; the rest (the status
/// bar, the soft keys) is the dragged page's until the Shell's frame of
/// Back comes.
#[allow(clippy::too_many_arguments)]
pub fn back_step(out: &mut [u8], page: &[u8], under: &[u8], dim: &[u8], width: usize, top: usize, bottom: usize, x: f32) {
    let stride = width * 4;
    let (ux, ox) = motion::offsets(motion::Kind::Pop, x.abs(), width);
    let (ux, ox) = if x < 0.0 { (-ux, -ox) } else { (ux, ox) };
    for y in 0..out.len() / stride {
        let r = y * stride..(y + 1) * stride;
        if y < top || y >= bottom {
            out[r.clone()].copy_from_slice(&page[r]);
            continue;
        }
        let shade = if x.abs() < 1.0 { &dim[r.clone()] } else { &under[r.clone()] };
        motion::row(&mut out[r.clone()], shade, ux, &page[r.clone()], ox, &under[r]);
    }
}

/// A step of an image dragged sideways `x` of the width (to the right
/// positive, -1 to 1): in rows top..bottom (the body) the page moves by x
/// with the page of the image beside it next to it (`prev` coming in from
/// the left, `next` from the right); the rest stays, and so does all of
/// it towards a side with none.
#[allow(clippy::too_many_arguments)]
pub fn side_step(out: &mut [u8], page: &[u8], prev: Option<&[u8]>, next: Option<&[u8]>, width: usize, top: usize, bottom: usize, x: f32) {
    let stride = width * 4;
    let ox = (x * width as f32).round() as i32;
    let beside = match ox {
        0 => None,
        o if o > 0 => prev.map(|p| (p, o - width as i32)),
        o => next.map(|n| (n, o + width as i32)),
    };
    for y in 0..out.len() / stride {
        let r = y * stride..(y + 1) * stride;
        match beside {
            Some((b, bx)) if y >= top && y < bottom => motion::row(&mut out[r.clone()], &b[r.clone()], bx, &page[r.clone()], ox, &page[r]),
            _ => out[r.clone()].copy_from_slice(&page[r]),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn ms(n: u64) -> Duration {
        Duration::from_millis(n)
    }

    // The finger's speed is how fast it went at the end, over its last
    // reports: a steady swipe its speed (lifting where it last was no
    // slower), one that stopped before lifting none, a single report none.
    #[test]
    fn the_finger_speed_is_its_last_reports() {
        let mut t = Tracker::default();
        for i in 0..10u64 {
            t.add(ms(1000 + i * 10), 100.0 - i as f32 * 3.0, 50.0 + i as f32);
        }
        t.lift(ms(1095), 73.0, 59.0);
        let (vx, vy) = t.velocity(ms(1095));
        assert!((vx + 300.0).abs() < 1.0 && (vy - 100.0).abs() < 1.0, "lifted where it last was: {vx} {vy}");
        assert_eq!(t.velocity(ms(1200)), (0.0, 0.0), "held still, then lifted");
        let mut one = Tracker::default();
        one.add(ms(5), 1.0, 1.0);
        assert_eq!(one.velocity(ms(5)), (0.0, 0.0));
        // Slow at first, fast at the end: the end counts.
        let mut t = Tracker::default();
        for i in 0..10u64 {
            t.add(ms(i * 30), i as f32, 0.0);
        }
        for i in 1..5u64 {
            t.add(ms(270 + i * 10), 9.0 + i as f32 * 20.0, 0.0);
        }
        assert!(t.velocity(ms(310)).0 > 600.0, "{:?}", t.velocity(ms(310)));
    }

    // Back goes through dragged SWIPE or more however slowly, or flung that
    // way past the slop; flung back towards the edge it does not. The image
    // beside comes in dragged half the width, or flung.
    #[test]
    fn letting_go_goes_through_by_distance_or_speed() {
        // The selftest's edge swipe: 27 px over 300 ms.
        assert!(commits(27.0, 90.0, SWIPE));
        assert!(!commits(15.0, 50.0, SWIPE), "short and slow");
        assert!(commits(12.0, 900.0, SWIPE), "a flick");
        assert!(!commits(60.0, -400.0, SWIPE), "flung back towards the edge");
        assert!(!commits(4.0, 900.0, SWIPE), "flung within the slop");
        let half = 120.0;
        assert!(!commits(100.0, 100.0, half), "a third of the way, slowly");
        assert!(commits(130.0, 0.0, half), "past half, at rest");
        assert!(commits(40.0, 400.0, half), "flung");
        assert!(!commits(200.0, -300.0, half), "flung back");
    }

    // Let go, the page goes on at the finger's speed, slows and comes to
    // rest where it goes; a faster finger makes it sooner; back where it
    // was, from a finger going the other way, it first goes on a little
    // and turns; it never passes the ends.
    #[test]
    fn a_page_let_go_carries_the_finger_speed_to_rest() {
        let t0 = Instant::now();
        let s = Settle::new(0.4, 1.0, 2.0, (0.0, 1.0), t0);
        let at = |m: f32| s.at(t0 + Duration::from_secs_f32(m / 1000.0));
        let v0 = (at(1.0) - at(0.0)) * 1000.0;
        assert!((v0 - 2.0).abs() < 0.1, "it starts at the finger's speed: {v0}");
        let mut last = 0.4;
        let mut m = 0.0;
        while !s.done(t0 + Duration::from_secs_f32(m / 1000.0)) {
            let p = at(m);
            assert!(p + 1e-6 >= last && p <= 1.0, "{m} ms: {p} after {last}");
            last = p;
            m += 4.0;
        }
        assert_eq!(at(m), 1.0);
        let end = at(m) - at(m - 1.0);
        assert!(end < 0.002, "at rest at the end: {end}");
        assert!(m <= SETTLE_MS * 0.6 + 8.0, "{m} ms for 0.6 of the way");
        let slow = Settle::new(0.4, 1.0, 0.0, (0.0, 1.0), t0);
        let fast = Settle::new(0.4, 1.0, 12.0, (0.0, 1.0), t0);
        assert!(fast.dur < slow.dur && fast.dur >= SETTLE_MIN_MS / 1000.0, "{} {}", fast.dur, slow.dur);
        let back = Settle::new(0.2, 0.0, 1.0, (0.0, 1.0), t0);
        let early = back.at(t0 + ms(5));
        assert!(early > 0.2, "it goes on the finger's way first: {early}");
        assert_eq!(back.at(t0 + ms(400)), 0.0);
        let wild = Settle::new(0.9, 1.0, 40.0, (0.0, 1.0), t0);
        assert!((0..100).all(|i| wild.at(t0 + ms(i)) <= 1.0));
    }

    // A flung list slows down by e every FRICTION_MS and stops below
    // FLING_STOP, having gone v·τ; against an end it stops there; a slow
    // release does not fling.
    #[test]
    fn a_fling_decays_and_stops() {
        let t0 = Instant::now();
        assert!(Fling::new(100.0, 30.0, 1000.0, t0).is_none());
        let f = Fling::new(100.0, 1200.0, 10_000.0, t0).unwrap();
        let tau = Duration::from_secs_f32(FRICTION_MS / 1000.0);
        assert!((f.speed(t0 + tau) - 1200.0 / std::f32::consts::E).abs() < 1.0);
        assert!(f.at(t0 + ms(50)) > 100.0 && f.at(t0 + ms(50)) < f.at(t0 + ms(100)));
        let mut m = 0;
        while !f.done(t0 + ms(m)) {
            m += 16;
        }
        let stop = f.at(t0 + ms(m));
        assert!((stop - (100.0 + 1200.0 * FRICTION_MS / 1000.0)).abs() < 10.0, "{stop}");
        assert!((f.end() - stop).abs() < 10.0);
        let up = Fling::new(100.0, -2000.0, 10_000.0, t0).unwrap();
        assert_eq!(up.at(t0 + ms(2000)), 0.0);
        assert!(up.done(t0 + ms(300)), "against the top it stops");
        let short = Fling::new(900.0, 3000.0, 950.0, t0).unwrap();
        assert!(short.done(t0 + ms(100)) && short.end() == 950.0);
    }

    fn solid(w: usize, h: usize, c: u8) -> Vec<u8> {
        (0..w * h).flat_map(|_| [c, c, c, 255]).collect()
    }

    // Back dragged part of the way: the page's left edge where the finger
    // took it, the page under it a third of the way in from the left and
    // dimmed, the bars the dragged page's; all the way, the page under it
    // undimmed.
    #[test]
    fn a_back_step_is_a_pop_at_the_finger() {
        let (w, h) = (90, 10);
        let (page, under) = (solid(w, h, 200), solid(w, h, 100));
        let mut dim = Vec::new();
        motion::dimmed(&mut dim, &under);
        let mut out = vec![0; w * h * 4];
        back_step(&mut out, &page, &under, &dim, w, 2, 8, 0.5);
        let px = |y: usize, x: usize| out[(y * w + x) * 4];
        assert_eq!((px(0, 10), px(9, 10)), (200, 200), "the bars are the dragged page's");
        assert_eq!(px(5, 44), ((100u32 * 184) >> 8) as u8);
        assert_eq!(px(5, 45), 200, "the page's edge half-way");
        back_step(&mut out, &page, &under, &dim, w, 2, 8, 1.0);
        let px = |y: usize, x: usize| out[(y * w + x) * 4];
        assert_eq!((px(5, 0), px(5, 89), px(0, 0)), (100, 100, 200));
    }

    // Back dragged from the right edge is the same mirrored: the page's
    // right edge where the finger took it, the page under it (each column
    // its number here) a third of the way in from the right, where from
    // the left it is a third of the way in from the left; all the way, the
    // page under it in place, undimmed.
    #[test]
    fn a_back_step_from_the_right_is_a_pop_mirrored() {
        let (w, h) = (90, 10);
        let page = solid(w, h, 200);
        let under: Vec<u8> = (0..w * h).flat_map(|i| [(i % w) as u8, 0, 0, 255]).collect();
        let mut dim = Vec::new();
        motion::dimmed(&mut dim, &under);
        let d = |c: u32| ((c * 184) >> 8) as u8;
        let mut out = vec![0; w * h * 4];
        let px = |o: &[u8], y: usize, x: usize| o[(y * w + x) * 4];
        back_step(&mut out, &page, &under, &dim, w, 2, 8, 0.5);
        assert_eq!((px(&out, 5, 30), px(&out, 5, 44), px(&out, 5, 45)), (d(45), d(59), 200), "from the left");
        back_step(&mut out, &page, &under, &dim, w, 2, 8, -0.5);
        assert_eq!((px(&out, 5, 44), px(&out, 5, 45), px(&out, 5, 60)), (200, d(30), d(45)), "from the right");
        assert_eq!((px(&out, 0, 80), px(&out, 9, 80)), (200, 200), "the bars are the dragged page's");
        back_step(&mut out, &page, &under, &dim, w, 2, 8, -1.0);
        assert!((0..w).all(|x| px(&out, 5, x) == x as u8), "all the way: the page under it");
    }

    // An image dragged sideways: the page moves with the finger and the one
    // beside comes in next to it from that side; outside the body, and
    // towards a side with none, nothing moves.
    #[test]
    fn a_side_step_puts_the_image_beside_next_to_it() {
        let (w, h) = (100, 6);
        let (page, prev, next) = (solid(w, h, 50), solid(w, h, 120), solid(w, h, 220));
        let mut out = vec![0; w * h * 4];
        side_step(&mut out, &page, Some(&prev), Some(&next), w, 1, 5, -0.3);
        let px = |o: &[u8], y: usize, x: usize| o[(y * w + x) * 4];
        assert_eq!((px(&out, 3, 69), px(&out, 3, 70), px(&out, 0, 80)), (50, 220, 50));
        side_step(&mut out, &page, Some(&prev), Some(&next), w, 1, 5, 0.25);
        assert_eq!((px(&out, 3, 24), px(&out, 3, 25), px(&out, 5, 0)), (120, 50, 50));
        side_step(&mut out, &page, None, None, w, 1, 5, 0.25);
        assert_eq!(px(&out, 3, 10), 50);
    }
}
