//! Glyphs made ahead, in idle time (37-motion.md §2.14). A character
//! drawn for the first time costs its outline (Noto CJK's are CFF
//! charstrings, interpreted) and its coverage (rasterized at the pen's
//! and the baseline's fractions); canvas.rs keeps both once drawn, so the
//! same page again costs neither. After boot a thread of the lowest
//! priority (SCHED_IDLE, uclamp_max UTIL_MAX) outlines the UI's own
//! characters, rasterizes the most used of them at the spots the UI
//! newly draws Han characters at most (counted as it draws: drawn()),
//! and outlines the rest of GB2312's level 1 (warm.txt), into a store of
//! its own within budget(); the drawing thread takes a glyph's outline and
//! coverage from there when it has none of its own. It works only while
//! the panel is lit, nothing moves on it, memory is not tight (the
//! Shell's "memory") and nothing came for QUIET_MS: a key, a touch or a
//! line from the Shell stops it before its next glyph. Memory tight, the
//! store goes.

use std::collections::HashMap;
use std::sync::atomic::{AtomicBool, AtomicU32, AtomicU64, AtomicU8, AtomicUsize, Ordering};
use std::sync::{Arc, LazyLock, Mutex, MutexGuard, OnceLock, PoisonError, RwLock, RwLockReadGuard, RwLockWriteGuard, TryLockError};
use std::time::{Duration, Instant};

use ab_glyph::{Font, FontRef, Outline, OutlineCurve, Point, PxScale};

use crate::canvas::{self, Face, Fonts, GlyphKey, Han, Shown};

/// The characters, a part after each line starting with '#': the UI's own
/// (its catalogs'), the most used first; the rest of GB2312's level 1
/// (scripts/warm-chars.py).
const CHARS: &str = include_str!("warm.txt");

/// Bytes the store keeps at most (outlines, coverage and entries): a
/// 128th of the memory, within these (the whole list's outlines take
/// about 10.3 MB: 7.6 MB, most of it, on a phone of 1 GB).
const WARM_MIN: usize = 2 << 20;
const WARM_MAX: usize = 12 << 20;

fn budget() -> usize {
    // SAFETY: sysinfo only fills in the struct it is given.
    let mut si: libc::sysinfo = unsafe { std::mem::zeroed() };
    let total = if unsafe { libc::sysinfo(&mut si) } == 0 { si.totalram as usize * si.mem_unit.max(1) as usize } else { 0 };
    (total / 128).clamp(WARM_MIN, WARM_MAX)
}

/// How long nothing must have come before the next glyph is outlined.
const QUIET_MS: u64 = 1000;

/// What an entry of the store takes besides its curves or coverage: the
/// key, the outline's bounds and vector (the coverage's count), the
/// map's slot.
const ENTRY: usize = 64;

/// The spots counted at most: another takes the place of the least seen,
/// with its count plus one (the "space-saving" count of the most
/// frequent).
const SPOTS: usize = 64;

/// The counts halve after so many glyphs, so what the UI draws now
/// outweighs what it drew long ago.
const HALVE: u32 = 4096;

/// The spots the UI's characters are rasterized at: at most PICKS, each
/// with PICK_MIN glyphs newly drawn there at least and an eighth of the
/// most used spot's. Text is laid at fractions of a pixel (on the 6T a
/// line of Han characters takes four pen fractions, and a baseline's
/// fraction differs from one power of two of rows to the next), so the
/// glyphs spread over many spots: the COVER most used of the UI's
/// characters (in the catalogs, 78% of their Han characters) are
/// rasterized at all of them, ROUND characters at a time.
const PICKS: usize = 16;
const PICK_MIN: u32 = 32;
const COVER: usize = 256;
const ROUND: usize = 64;

/// A glyph in the outline caches: its font (where the FontRef is) and id.
pub type Key = (usize, u16);

/// Where Han characters are drawn: a font, a scale and the fractions of
/// the pen and the baseline (a canvas::GlyphKey without its glyph).
type Spot = (usize, u32, u32, u32, u32);

fn spot_of(k: &GlyphKey) -> Spot {
    (k.0, k.2, k.3, k.4, k.5)
}

/// The Han characters warm.txt lists and spots count.
pub fn han(c: char) -> bool {
    matches!(c as u32, 0x3400..=0x9fff | 0xf900..=0xfaff)
}

#[derive(Default)]
struct Store {
    /// Outlines, each with whether it is of the rest (the last job's: a
    /// coverage that does not fit pushes them out).
    at: HashMap<Key, (Option<Outline>, bool)>,
    /// Coverage at the spots picked, by glyph.
    cov: HashMap<GlyphKey, Arc<[u8]>>,
    bytes: usize,
    /// Of bytes, the rest's outlines'.
    rest: usize,
}

/// A spot: how many glyphs were newly drawn there (halved now and then),
/// and where one was (its font, scale and place), to rasterize others as
/// they would be drawn there.
#[derive(Clone, Copy)]
struct Seen {
    n: u32,
    font: &'static FontRef<'static>,
    px: PxScale,
    at: Point,
}

#[derive(Default)]
struct Spots {
    at: HashMap<Spot, Seen>,
    counted: u32,
    /// What the warm-up last picked; stale once another would be.
    picked: Vec<Spot>,
    stale: bool,
    /// The last picks in each of the Han forms (forms_of), with their
    /// counts then: the table starts from them in those forms, and the
    /// spots file keeps them (open_spots).
    kept: [Vec<(Spot, Seen)>; 3],
}

/// The order spots are picked in: the most used first.
fn before(a: (&Spot, u32), b: (&Spot, u32)) -> bool {
    a.1 > b.1 || (a.1 == b.1 && a.0 < b.0)
}

impl Spots {
    /// One more glyph newly drawn at spot (seen like there): true when
    /// it is not picked and would be now.
    fn count(&mut self, spot: Spot, like: Seen) -> bool {
        if !self.at.contains_key(&spot) && self.at.len() >= SPOTS {
            if let Some((&least, &Seen { n, .. })) = self.at.iter().min_by_key(|(_, s)| s.n) {
                self.at.remove(&least);
                self.at.insert(spot, Seen { n, ..like });
            }
        }
        self.at.entry(spot).or_insert(Seen { n: 0, ..like }).n += 1;
        self.counted += 1;
        if self.counted >= HALVE {
            self.counted = 0;
            self.at.retain(|_, s| {
                s.n /= 2;
                s.n > 0
            });
        }
        let Some(n) = self.at.get(&spot).map(|s| s.n) else { return false };
        if self.stale || n < PICK_MIN || self.picked.contains(&spot) {
            return false;
        }
        let top = self.at.values().map(|s| s.n).max().unwrap_or(0);
        let ahead = self.at.iter().filter(|(k, s)| before((k, s.n), (&spot, n))).count();
        self.stale = n * 8 >= top && ahead < PICKS;
        self.stale
    }

    /// Counted anew in the Han forms numbered forms: from the picks last
    /// kept in them.
    fn reset(&mut self, forms: u8) {
        let kept = std::mem::take(&mut self.kept);
        *self = Spots { at: kept[usize::from(forms.min(2))].iter().copied().collect(), kept, ..Spots::default() };
    }

    /// The spots to rasterize the UI's characters at, the most used first.
    fn pick(&mut self) -> Vec<(Spot, Seen)> {
        let mut v: Vec<(Spot, Seen)> = self.at.iter().map(|(k, s)| (*k, *s)).collect();
        v.sort_by(|a, b| b.1.n.cmp(&a.1.n).then(a.0.cmp(&b.0)));
        let top = v.first().map_or(0, |p| p.1.n);
        v.retain(|p| p.1.n >= PICK_MIN && p.1.n * 8 >= top);
        v.truncate(PICKS);
        self.picked = v.iter().map(|p| p.0).collect();
        self.stale = false;
        v
    }
}

/// A word the warm-up sleeps on (futex(2)) and other threads ring without
/// a lock, so the drawing thread never waits for the warm-up's thread; a
/// ring between the warm-up's last look and its sleep is not lost, the
/// kernel sleeping only while the word is still what it heard.
struct Bell(AtomicU32);

impl Bell {
    fn ring(&self) {
        self.0.fetch_add(1, Ordering::Release);
        // SAFETY: wakes the threads asleep on the word, which is static.
        unsafe { libc::syscall(libc::SYS_futex, self.0.as_ptr(), libc::FUTEX_WAKE | libc::FUTEX_PRIVATE_FLAG, i32::MAX) };
    }

    /// The rings so far, for sleep.
    fn heard(&self) -> u32 {
        self.0.load(Ordering::Acquire)
    }

    /// Until a ring after heard (none if one came already), at most for
    /// d; it may come back sooner.
    fn sleep(&self, heard: u32, d: Option<Duration>) {
        let ts = d.map(|d| libc::timespec { tv_sec: d.as_secs() as _, tv_nsec: d.subsec_nanos() as _ });
        let at_most = ts.as_ref().map_or(std::ptr::null(), |t| t as *const libc::timespec);
        // SAFETY: the kernel reads the word and the timeout (or none),
        // both alive through the call.
        unsafe { libc::syscall(libc::SYS_futex, self.0.as_ptr(), libc::FUTEX_WAIT | libc::FUTEX_PRIVATE_FLAG, heard, at_most) };
    }
}

/// The locks of the warm-up's that its thread stops in (tests).
#[cfg(test)]
const STORE: u8 = 1;
#[cfg(test)]
const READ: u8 = 2;
#[cfg(test)]
const SPOTS_LOCK: u8 = 3;

/// The warm-up's store and what it waits for. The drawing thread takes
/// none of its locks but with try_lock: a thread at SCHED_IDLE holding
/// one may be preempted by any other a long while.
pub struct Gate {
    store: RwLock<Store>,
    /// Outlines and coverages in the store, and its bytes, read without
    /// its lock.
    kept: AtomicUsize,
    covers: AtomicUsize,
    held: AtomicUsize,
    /// The store is to go: whoever holds its lock next lets it go, and
    /// nothing is taken from it meanwhile.
    gone: AtomicBool,
    /// Moved at every drop of the store: a glyph made across one is not
    /// kept.
    drops: AtomicU64,
    spots: Mutex<Spots>,
    /// The spots are to be counted anew (in the forms han says), by
    /// whoever holds them next.
    respot: AtomicBool,
    /// Where the picks are kept across starts (the warm-up's thread
    /// writes it).
    file: Mutex<Option<SpotFile>>,
    /// Moved when a spot not picked would be: the warm-up picks again.
    learned: AtomicU64,
    /// Milliseconds (ms()) when input or a line from the Shell last came.
    poked: AtomicU64,
    lit: AtomicBool,
    moving: AtomicBool,
    tight: AtomicBool,
    han: AtomicU8,
    /// Moved when the store is dropped or the forms change: the warm-up
    /// starts over.
    generation: AtomicU64,
    stop: AtomicBool,
    quiet_ms: AtomicU64,
    budget: AtomicUsize,
    /// Glyphs the warm-up outlined, and rasterized, all along.
    outlined: AtomicU64,
    covered: AtomicU64,
    /// This generation's warm-up is done: all of it, or the store full.
    complete: AtomicBool,
    /// Makes no glyph once outlined has reached it, until it changes
    /// (tests: a poke lands half-way however late the test's thread runs).
    #[cfg(test)]
    hold: AtomicU64,
    /// The lock (STORE, READ, SPOTS_LOCK) the warm-up's thread stops in
    /// once it holds it, until this changes; and where it stopped (tests).
    #[cfg(test)]
    stall: AtomicU8,
    #[cfg(test)]
    stalled: AtomicU8,
    bell: Bell,
}

pub static GATE: LazyLock<Gate> = LazyLock::new(|| Gate {
    store: RwLock::new(Store::default()),
    kept: AtomicUsize::new(0),
    covers: AtomicUsize::new(0),
    held: AtomicUsize::new(0),
    gone: AtomicBool::new(false),
    drops: AtomicU64::new(0),
    spots: Mutex::new(Spots::default()),
    respot: AtomicBool::new(false),
    file: Mutex::new(None),
    learned: AtomicU64::new(0),
    poked: AtomicU64::new(0),
    lit: AtomicBool::new(true),
    moving: AtomicBool::new(false),
    tight: AtomicBool::new(false),
    han: AtomicU8::new(0),
    generation: AtomicU64::new(0),
    stop: AtomicBool::new(false),
    quiet_ms: AtomicU64::new(QUIET_MS),
    budget: AtomicUsize::new(budget()),
    outlined: AtomicU64::new(0),
    covered: AtomicU64::new(0),
    complete: AtomicBool::new(false),
    #[cfg(test)]
    hold: AtomicU64::new(u64::MAX),
    #[cfg(test)]
    stall: AtomicU8::new(0),
    #[cfg(test)]
    stalled: AtomicU8::new(0),
    bell: Bell(AtomicU32::new(0)),
});

/// Milliseconds on a clock of this process's.
fn ms() -> u64 {
    static BASE: OnceLock<Instant> = OnceLock::new();
    BASE.get_or_init(Instant::now).elapsed().as_millis() as u64
}

/// Input or a line from the Shell came: the warm-up outlines nothing more
/// until QUIET_MS after.
pub fn poke() {
    GATE.poked.store(ms(), Ordering::Relaxed);
}

thread_local! {
    /// This thread started the warm-up: it draws the panel's pictures.
    static TEACHES: std::cell::Cell<bool> = const { std::cell::Cell::new(false) };
}

/// m locked, unless another thread holds it: the drawing thread does not
/// wait for the warm-up's, which any other thread may preempt a long
/// while (SCHED_IDLE).
fn now<T>(m: &Mutex<T>) -> Option<MutexGuard<'_, T>> {
    match m.try_lock() {
        Ok(g) => Some(g),
        Err(TryLockError::Poisoned(p)) => Some(p.into_inner()),
        Err(TryLockError::WouldBlock) => None,
    }
}

/// The drawing thread newly drew Han glyph g (key) of font f: one more
/// at its spot (none while the warm-up holds the spots). A spot the
/// warm-up would now pick wakes it.
pub fn drawn(f: &'static FontRef<'static>, key: GlyphKey, g: &ab_glyph::Glyph) {
    if !TEACHES.with(|t| t.get()) {
        return;
    }
    let Some(mut spots) = GATE.spots_now() else { return };
    if spots.count(spot_of(&key), Seen { n: 0, font: f, px: g.scale, at: g.position }) {
        drop(spots);
        GATE.tell(|| {
            GATE.learned.fetch_add(1, Ordering::Relaxed);
        });
    }
}

fn forms_of(h: Han) -> u8 {
    match h {
        Han::Sc => 0,
        Han::Tc => 1,
        Han::Hk => 2,
    }
}

fn forms(n: u8) -> Han {
    [Han::Sc, Han::Tc, Han::Hk][usize::from(n.min(2))]
}

/// The characters' parts: the UI's, the rest.
fn parts() -> Vec<Vec<char>> {
    let mut out: Vec<Vec<char>> = Vec::new();
    for line in CHARS.lines() {
        if line.starts_with('#') {
            out.push(Vec::new());
        } else if let Some(p) = out.last_mut() {
            p.extend(line.chars());
        }
    }
    out
}

/// What the warm-up does to a character: outline it in a face (of the
/// rest's or not), or rasterize it at a spot.
#[derive(Clone, Copy)]
enum Job<'a> {
    Outline(Face, bool),
    Cover(&'a Seen),
}

/// What the warm-up outlines, in order: the UI's characters in the regular
/// face and in bold (titles), then the rest in the regular.
fn jobs() -> Vec<(Face, Vec<char>)> {
    let mut p = parts().into_iter();
    let (ui, rest) = (p.next().unwrap_or_default(), p.next().unwrap_or_default());
    vec![(Face::Sans, ui.clone()), (Face::Bold, ui), (Face::Sans, rest)]
}

impl Gate {
    /// Stops the warm-up's thread here, holding lock, while a test asks.
    #[cfg(test)]
    fn stall(&self, lock: u8) {
        if std::thread::current().name() != Some("paint-warm") || self.stall.load(Ordering::Relaxed) != lock {
            return;
        }
        self.stalled.store(lock, Ordering::Relaxed);
        while self.stall.load(Ordering::Relaxed) == lock {
            std::thread::sleep(Duration::from_millis(1));
        }
        self.stalled.store(0, Ordering::Relaxed);
    }

    /// The store to write, let go of first if it is to go (the warm-up's
    /// thread; the drawing thread takes it only with writing).
    fn kept(&self) -> RwLockWriteGuard<'_, Store> {
        let mut s = self.store.write().unwrap_or_else(PoisonError::into_inner);
        #[cfg(test)]
        self.stall(STORE);
        self.let_go(&mut s);
        s
    }

    /// The store to write, unless another thread holds it.
    fn writing(&self) -> Option<RwLockWriteGuard<'_, Store>> {
        match self.store.try_write() {
            Ok(s) => Some(s),
            Err(TryLockError::Poisoned(p)) => Some(p.into_inner()),
            Err(TryLockError::WouldBlock) => None,
        }
    }

    /// The store to look in (the warm-up's thread).
    fn read(&self) -> RwLockReadGuard<'_, Store> {
        let s = self.store.read().unwrap_or_else(PoisonError::into_inner);
        #[cfg(test)]
        self.stall(READ);
        s
    }

    /// The store to read, unless the warm-up is writing it: the drawing
    /// thread does not wait for a thread at SCHED_IDLE, which any other
    /// thread may preempt a long while.
    fn reading(&self) -> Option<RwLockReadGuard<'_, Store>> {
        let s = match self.store.try_read() {
            Ok(s) => s,
            Err(TryLockError::Poisoned(p)) => p.into_inner(),
            Err(TryLockError::WouldBlock) => return None,
        };
        #[cfg(test)]
        self.stall(READ);
        Some(s)
    }

    /// The store, written, emptied if it is to go.
    fn let_go(&self, s: &mut Store) {
        if self.gone.swap(false, Ordering::AcqRel) {
            *s = Store::default();
            self.kept.store(0, Ordering::Relaxed);
            self.covers.store(0, Ordering::Relaxed);
            self.held.store(0, Ordering::Relaxed);
        }
    }

    /// The spots (the warm-up's thread), counted anew first if they are to
    /// be.
    fn spots(&self) -> MutexGuard<'_, Spots> {
        let mut s = self.spots.lock().unwrap_or_else(PoisonError::into_inner);
        #[cfg(test)]
        self.stall(SPOTS_LOCK);
        if self.respot.swap(false, Ordering::AcqRel) {
            s.reset(self.han.load(Ordering::Relaxed));
        }
        s
    }

    /// The spots, unless another thread holds them (the drawing thread).
    fn spots_now(&self) -> Option<MutexGuard<'_, Spots>> {
        let mut s = now(&self.spots)?;
        if self.respot.swap(false, Ordering::AcqRel) {
            s.reset(self.han.load(Ordering::Relaxed));
        }
        Some(s)
    }

    /// A change the warm-up waits on.
    fn tell(&self, change: impl FnOnce()) {
        change();
        self.bell.ring();
    }

    /// The panel lit or off: off, nothing is made.
    pub fn lit(&self, on: bool) {
        self.tell(|| self.lit.store(on, Ordering::Relaxed));
    }

    /// Something moves on the panel (the renderer said "motion"): nothing
    /// is made until it settles. The Shell raises the floor of the CPU
    /// the renderer's group runs at meanwhile (cpu.uclamp.min), which a
    /// thread's uclamp_max does not go below.
    pub fn moving(&self, on: bool) {
        self.tell(|| self.moving.store(on, Ordering::Relaxed));
    }

    /// Memory tight (the Shell's "memory"): the store goes, and nothing is
    /// made until it is fine again, when the warm-up starts over.
    pub fn memory(&self, tight: bool) {
        if tight {
            self.drop_all();
        }
        self.tell(|| {
            if self.tight.swap(tight, Ordering::Relaxed) != tight {
                self.generation.fetch_add(1, Ordering::Relaxed);
            }
        });
    }

    /// The frames' Han forms: another, the store of the old ones goes, the
    /// spots (of the old ones' faces) are counted anew from those last
    /// picked in the new, and the warm-up starts over in them.
    pub fn forms(&self, h: Han) {
        if self.han.load(Ordering::Relaxed) == forms_of(h) {
            return;
        }
        self.drop_all();
        self.han.store(forms_of(h), Ordering::Relaxed);
        self.respot.store(true, Ordering::Release);
        drop(self.spots_now());
        self.tell(|| {
            self.generation.fetch_add(1, Ordering::Relaxed);
        });
    }

    /// The store goes: at once if its lock is free, else as soon as the
    /// warm-up's thread holds it; nothing is taken from it meanwhile.
    fn drop_all(&self) {
        self.drops.fetch_add(1, Ordering::Release);
        self.gone.store(true, Ordering::Release);
        if let Some(mut s) = self.writing() {
            self.let_go(&mut s);
        }
    }

    /// The store, emptied now if it is to go (the warm-up's thread, which
    /// may wait for its lock).
    fn let_go_now(&self) {
        if self.gone.load(Ordering::Acquire) {
            drop(self.kept());
        }
    }

    /// Bytes the store holds.
    pub fn bytes(&self) -> usize {
        self.held.load(Ordering::Relaxed)
    }

    /// The outline kept for key, if any (None inside: a glyph with none);
    /// none while the warm-up holds the store or it is to go.
    pub fn outline(&self, key: Key) -> Option<Option<Outline>> {
        if self.kept.load(Ordering::Relaxed) == 0 || self.gone.load(Ordering::Acquire) {
            return None;
        }
        self.reading()?.at.get(&key).map(|e| e.0.clone())
    }

    /// The coverage kept for glyph key, if any; none while the warm-up
    /// holds the store or it is to go.
    pub fn coverage(&self, key: &GlyphKey) -> Option<Arc<[u8]>> {
        if self.covers.load(Ordering::Relaxed) == 0 || self.gone.load(Ordering::Acquire) {
            return None;
        }
        self.reading()?.cov.get(key).cloned()
    }

    /// Until the next glyph may be made: false when the warm-up is to
    /// start over (another generation) or stop.
    fn wait(&self, generation: u64) -> bool {
        loop {
            let heard = self.bell.heard();
            self.let_go_now();
            if self.stop.load(Ordering::Relaxed) || self.generation.load(Ordering::Relaxed) != generation {
                return false;
            }
            #[cfg(test)]
            if self.outlined.load(Ordering::Relaxed) >= self.hold.load(Ordering::Relaxed) {
                self.bell.sleep(heard, None);
                continue;
            }
            if !self.lit.load(Ordering::Relaxed) || self.moving.load(Ordering::Relaxed) || self.tight.load(Ordering::Relaxed) {
                self.bell.sleep(heard, None);
                continue;
            }
            let (quiet, since) = (self.quiet_ms.load(Ordering::Relaxed), ms().saturating_sub(self.poked.load(Ordering::Relaxed)));
            if since >= quiet {
                return true;
            }
            self.bell.sleep(heard, Some(Duration::from_millis(quiet - since)));
        }
    }

    /// Outlines ch in face f into the store (of the rest's or not); false
    /// once the store is full.
    fn outline_one(&self, f: &'static FontRef<'static>, ch: char, rest: bool) -> bool {
        let id = f.glyph_id(ch);
        let key = (f as *const FontRef as usize, id.0);
        let drops = self.drops.load(Ordering::Acquire);
        if id.0 == 0 || self.read().at.contains_key(&key) {
            return true;
        }
        let out = f.outline(id).map(|mut o| {
            o.curves.shrink_to_fit();
            o
        });
        self.outlined.fetch_add(1, Ordering::Relaxed);
        let size = ENTRY + out.as_ref().map_or(0, |o| o.curves.capacity() * std::mem::size_of::<OutlineCurve>());
        let mut s = self.kept();
        if self.drops.load(Ordering::Acquire) != drops {
            return true;
        }
        if s.bytes + size > self.budget.load(Ordering::Relaxed) {
            return false;
        }
        s.bytes += size;
        if rest {
            s.rest += size;
        }
        s.at.insert(key, (out, rest));
        self.kept.store(s.at.len(), Ordering::Relaxed);
        self.held.store(s.bytes, Ordering::Relaxed);
        true
    }

    /// Rasterizes ch where seen into the store as the drawing thread
    /// would there (from the outline kept, or one parsed and let go);
    /// false once the store is full, the rest's outlines pushed out.
    fn cover_one(&self, seen: &Seen, ch: char) -> bool {
        let f = seen.font;
        let id = f.glyph_id(ch);
        let key: GlyphKey = (f as *const FontRef as usize, id.0, seen.px.x.to_bits(), seen.px.y.to_bits(), seen.at.x.fract().to_bits(), seen.at.y.fract().to_bits());
        let drops = self.drops.load(Ordering::Acquire);
        if id.0 == 0 || self.read().cov.contains_key(&key) {
            return true;
        }
        let Some(outline) = self.outline((key.0, id.0)).unwrap_or_else(|| f.outline(id)) else { return true };
        let v: Arc<[u8]> = canvas::coverage(&canvas::outlined(f, id.with_scale_and_position(seen.px, seen.at), outline)).into();
        self.covered.fetch_add(1, Ordering::Relaxed);
        let size = ENTRY + v.len();
        let budget = self.budget.load(Ordering::Relaxed);
        let mut s = self.kept();
        if self.drops.load(Ordering::Acquire) != drops {
            return true;
        }
        if s.bytes + size > budget && s.rest > 0 {
            let Store { at, bytes, rest, .. } = &mut *s;
            at.retain(|_, e| !e.1);
            (*bytes, *rest) = (*bytes - *rest, 0);
            self.kept.store(at.len(), Ordering::Relaxed);
        }
        self.held.store(s.bytes, Ordering::Relaxed);
        if s.bytes + size > budget {
            return false;
        }
        s.bytes += size;
        s.cov.insert(key, v);
        self.covers.store(s.cov.len(), Ordering::Relaxed);
        self.held.store(s.bytes, Ordering::Relaxed);
        true
    }

    /// The spots to rasterize the UI's characters at; the coverage kept
    /// at others goes.
    fn pick(&self) -> Vec<Seen> {
        let picks = {
            let mut spots = self.spots();
            let picks = spots.pick();
            spots.kept[usize::from(self.han.load(Ordering::Relaxed).min(2))] = picks.clone();
            picks
        };
        let mut s = self.kept();
        let Store { cov, bytes, .. } = &mut *s;
        cov.retain(|k, v| {
            let keep = picks.iter().any(|p| p.0 == spot_of(k));
            if !keep {
                *bytes -= ENTRY + v.len();
            }
            keep
        });
        self.covers.store(cov.len(), Ordering::Relaxed);
        self.held.store(*bytes, Ordering::Relaxed);
        picks.into_iter().map(|p| p.1).collect()
    }

    /// The warm-up: the UI's characters outlined, the COVER most used of
    /// them rasterized at the spots picked (ROUND characters at all of
    /// them at a time), then the rest outlined, one glyph at a time, each
    /// when wait lets it; done (or full), until the next generation or
    /// another spot would be picked.
    fn run(&self, fonts: &'static Fonts) {
        let mut jobs = jobs();
        let rest = jobs.pop().map(|j| j.1).unwrap_or_default();
        let ui = parts().into_iter().next().unwrap_or_default();
        loop {
            let (generation, learned) = (self.generation.load(Ordering::Relaxed), self.learned.load(Ordering::Relaxed));
            self.complete.store(false, Ordering::Relaxed);
            let picks = self.pick();
            self.keep_spots(fonts);
            let mut work: Vec<(Job, &[char])> = jobs.iter().map(|(face, chars)| (Job::Outline(*face, false), &chars[..])).collect();
            for round in ui[..COVER.min(ui.len())].chunks(ROUND) {
                work.extend(picks.iter().map(|seen| (Job::Cover(seen), round)));
            }
            work.push((Job::Outline(Face::Sans, true), &rest));
            let mut complete = true;
            'jobs: for (job, chars) in &work {
                for &ch in *chars {
                    if !self.wait(generation) {
                        complete = false;
                        break 'jobs;
                    }
                    let room = match *job {
                        Job::Outline(face, rest) => self.outline_one(fonts.face(Shown { face, han: forms(self.han.load(Ordering::Relaxed)) }), ch, rest),
                        Job::Cover(seen) => self.cover_one(seen, ch),
                    };
                    if !room {
                        break 'jobs;
                    }
                }
            }
            self.complete.store(complete, Ordering::Relaxed);
            loop {
                let heard = self.bell.heard();
                self.let_go_now();
                if self.stop.load(Ordering::Relaxed) || self.generation.load(Ordering::Relaxed) != generation || self.learned.load(Ordering::Relaxed) != learned {
                    break;
                }
                self.bell.sleep(heard, None);
            }
            if self.stop.load(Ordering::Relaxed) {
                return;
            }
        }
    }
}

/// A pick as the spots file keeps it: the Han forms it was picked in, its
/// face by number (Fonts::number), its count then, and where a glyph was
/// (the scale and the position, as f32 bits).
#[derive(Clone, Copy, PartialEq, Debug)]
struct Kept {
    forms: u8,
    face: u8,
    n: u32,
    px: (u32, u32),
    at: (u32, u32),
}

impl Kept {
    /// The same spot (the count aside).
    fn place(&self) -> (u8, u8, (u32, u32), (u32, u32)) {
        (self.forms, self.face, self.px, self.at)
    }
}

/// The spots file: two slots of SLOT bytes, written in turn, each whole
/// with its number and checksum, so a write cut short leaves the other;
/// the newest whole one of the same fonts, panel and scale is read. The
/// renderer cannot rename a file in its sandbox, so this is its way of
/// writing whole (it is a cache: missing or unreadable, the spots are
/// learned again).
const SLOT: usize = 4096;
const MAGIC: &[u8; 4] = b"KSP1";
const KEPT: usize = 24;

fn fnv(bytes: &[u8]) -> u64 {
    bytes.iter().fold(0xcbf2_9ce4_8422_2325, |h, b| (h ^ u64::from(*b)).wrapping_mul(0x0100_0000_01b3))
}

/// What a slot's picks hold for: these fonts on this panel at this scale.
fn spots_key(fonts: &Fonts, w: u32, h: u32, scale: f32) -> u64 {
    let mut b = fonts.build().to_le_bytes().to_vec();
    for v in [w, h, scale.to_bits()] {
        b.extend(v.to_le_bytes());
    }
    fnv(&b)
}

fn encode(key: u64, seq: u64, kept: &[Kept]) -> Vec<u8> {
    let mut b = Vec::with_capacity(SLOT);
    b.extend(MAGIC);
    b.extend(key.to_le_bytes());
    b.extend(seq.to_le_bytes());
    b.extend((kept.len() as u32).to_le_bytes());
    for k in kept {
        b.extend([k.forms, k.face, 0, 0]);
        for v in [k.n, k.px.0, k.px.1, k.at.0, k.at.1] {
            b.extend(v.to_le_bytes());
        }
    }
    let sum = fnv(&b);
    b.extend(sum.to_le_bytes());
    b
}

/// A slot's number and picks, if it is whole and of key.
fn decode(b: &[u8], key: u64) -> Option<(u64, Vec<Kept>)> {
    let u32_at = |i: usize| b.get(i..i + 4).map(|s| u32::from_le_bytes(s.try_into().unwrap()));
    let u64_at = |i: usize| b.get(i..i + 8).map(|s| u64::from_le_bytes(s.try_into().unwrap()));
    let n = u32_at(20)? as usize;
    let end = 24 + n.checked_mul(KEPT)?;
    if b.get(..4)? != MAGIC || end + 8 > SLOT || u64_at(end)? != fnv(b.get(..end)?) || u64_at(4)? != key {
        return None;
    }
    let kept = (0..n)
        .map(|i| {
            let o = 24 + i * KEPT;
            let v = |j: usize| u32_at(o + 4 + j * 4).unwrap_or(0);
            Kept { forms: b[o], face: b[o + 1], n: v(0), px: (v(1), v(2)), at: (v(3), v(4)) }
        })
        .filter(|k| k.forms < 3)
        .collect();
    Some((u64_at(12)?, kept))
}

/// The newest whole slot of key in a file's bytes: which, its number and
/// picks.
fn newest(b: &[u8], key: u64) -> Option<(usize, u64, Vec<Kept>)> {
    (0..2).filter_map(|i| b.get(i * SLOT..).and_then(|s| decode(&s[..s.len().min(SLOT)], key)).map(|(seq, k)| (i, seq, k))).max_by_key(|s| s.1)
}

struct SpotFile {
    file: std::fs::File,
    key: u64,
    /// The newest slot and its number, and the picks it holds.
    slot: usize,
    seq: u64,
    held: Vec<Kept>,
}

/// The spots file at path, made where there is none. Once it is open, the
/// one kept before at was is removed: a cache, learned again rather than
/// copied. Where path cannot be opened (its directory missing, or locked:
/// its key not in the kernel, so no file can be made in it) was is left
/// as it is.
fn spots_file(path: &std::path::Path, was: Option<&std::path::Path>) -> std::io::Result<std::fs::File> {
    use std::os::unix::fs::OpenOptionsExt;
    let file = std::fs::OpenOptions::new().read(true).write(true).create(true).truncate(false).mode(0o600).open(path)?;
    if let Some(was) = was {
        match std::fs::remove_file(was) {
            Ok(()) => eprintln!("phone-paint: glyph spots: {} removed, kept in {} now", was.display(), path.display()),
            Err(e) if e.kind() == std::io::ErrorKind::NotFound => {}
            Err(e) => eprintln!("phone-paint: glyph spots: {}: {e}", was.display()),
        }
    }
    Ok(file)
}

/// The picks the warm-up's spots were learned to, kept in path across
/// renderer starts: read now, so the warm-up's first round rasterizes at
/// them, and written by the warm-up's thread whenever its picks change
/// (keep_spots). Opened before the sandbox, which leaves the renderer no
/// file to open for writing or remove (spots_file's was).
pub fn open_spots(path: &std::path::Path, was: Option<&std::path::Path>, fonts: &'static Fonts, w: u32, h: u32, scale: f32) {
    use std::os::unix::fs::FileExt;
    let file = match spots_file(path, was) {
        Ok(f) => f,
        Err(e) => {
            eprintln!("phone-paint: glyph spots: {}: {e}", path.display());
            return;
        }
    };
    let key = spots_key(fonts, w, h, scale);
    let mut b = vec![0u8; 2 * SLOT];
    let got = file.read_at(&mut b, 0).unwrap_or(0);
    b.truncate(got);
    let (slot, seq, held) = newest(&b, key).unwrap_or((1, 0, Vec::new()));
    {
        let mut s = GATE.spots();
        for forms in 0..3u8 {
            s.kept[usize::from(forms)] = held
                .iter()
                .filter(|k| k.forms == forms)
                .filter_map(|k| {
                    let font: &'static FontRef<'static> = fonts.numbered(k.face)?;
                    let (px, at) = (PxScale { x: f32::from_bits(k.px.0), y: f32::from_bits(k.px.1) }, Point { x: f32::from_bits(k.at.0), y: f32::from_bits(k.at.1) });
                    let spot = (font as *const FontRef as usize, k.px.0, k.px.1, at.x.fract().to_bits(), at.y.fract().to_bits());
                    Some((spot, Seen { n: k.n, font, px, at }))
                })
                .collect();
        }
        s.reset(GATE.han.load(Ordering::Relaxed));
    }
    *GATE.file.lock().unwrap_or_else(PoisonError::into_inner) = Some(SpotFile { file, key, slot, seq, held });
}

impl Gate {
    /// The picks into the spots file, if they changed (their counts aside)
    /// since it was last written: the other slot, then synced.
    fn keep_spots(&self, fonts: &'static Fonts) {
        use std::os::unix::fs::FileExt;
        let mut f = self.file.lock().unwrap_or_else(PoisonError::into_inner);
        let Some(f) = f.as_mut() else { return };
        let kept: Vec<Kept> = {
            let s = self.spots();
            (0..3u8)
                .flat_map(|forms| {
                    s.kept[usize::from(forms)].iter().filter_map(move |(_, seen)| {
                        Some(Kept { forms, face: fonts.number(seen.font)?, n: seen.n, px: (seen.px.x.to_bits(), seen.px.y.to_bits()), at: (seen.at.x.to_bits(), seen.at.y.to_bits()) })
                    })
                })
                .collect()
        };
        let places = |v: &[Kept]| {
            let mut p: Vec<_> = v.iter().map(Kept::place).collect();
            p.sort_unstable();
            p
        };
        if places(&kept) == places(&f.held) {
            return;
        }
        let (slot, seq) = (1 - f.slot, f.seq + 1);
        let res = f.file.write_all_at(&encode(f.key, seq, &kept), (slot * SLOT) as u64).and_then(|_| f.file.sync_data());
        match res {
            Ok(()) => (f.slot, f.seq, f.held) = (slot, seq, kept),
            Err(e) => eprintln!("phone-paint: glyph spots: {e}"),
        }
    }
}

/// The utilization schedutil may ask a core's clock for on the warm-up's
/// behalf, of 1024 (its thread's uclamp_max): none, so it never raises
/// one. The kernel needs CONFIG_UCLAMP_TASK.
const UTIL_MAX: u32 = 0;

/// struct sched_attr of sched_setattr(2), as Linux 5.3 has it (with the
/// utilization clamps).
#[repr(C)]
#[derive(Default)]
struct SchedAttr {
    size: u32,
    policy: u32,
    flags: u64,
    nice: i32,
    priority: u32,
    runtime: u64,
    deadline: u64,
    period: u64,
    util_min: u32,
    util_max: u32,
}

const SCHED_FLAG_KEEP_POLICY: u64 = 0x08;
const SCHED_FLAG_KEEP_PARAMS: u64 = 0x10;
const SCHED_FLAG_UTIL_CLAMP_MAX: u64 = 0x40;

/// This thread at the lowest priority: SCHED_IDLE runs it only on a CPU
/// with nothing else to run; and its uclamp_max UTIL_MAX, where the
/// kernel has utilization clamps (else why not).
fn lowest() -> std::io::Result<()> {
    let p = libc::sched_param { sched_priority: 0 };
    // SAFETY: sets the calling thread's own policy from a valid param.
    unsafe { libc::sched_setscheduler(0, libc::SCHED_IDLE, &p) };
    let attr = SchedAttr {
        size: std::mem::size_of::<SchedAttr>() as u32,
        flags: SCHED_FLAG_KEEP_POLICY | SCHED_FLAG_KEEP_PARAMS | SCHED_FLAG_UTIL_CLAMP_MAX,
        util_max: UTIL_MAX,
        ..SchedAttr::default()
    };
    // SAFETY: the kernel reads attr.size bytes from attr, which outlives
    // the call, and changes only the calling thread.
    if unsafe { libc::syscall(libc::SYS_sched_setattr, 0, &attr as *const SchedAttr, 0) } == 0 {
        Ok(())
    } else {
        Err(std::io::Error::last_os_error())
    }
}

/// The warm-up for fonts' faces, on a thread of its own (the panel's
/// renderer only: the Shell's snapshot renderers draw a page or two),
/// taught where text is drawn by the calling thread.
pub fn start(fonts: &'static Fonts) -> Option<std::thread::JoinHandle<()>> {
    TEACHES.with(|t| t.set(true));
    std::thread::Builder::new()
        .name("paint-warm".into())
        .spawn(move || {
            if let Err(e) = lowest() {
                eprintln!("phone-paint: glyph warm-up without uclamp_max ({e}): schedutil may raise a clock for it (CONFIG_UCLAMP_TASK)");
            }
            GATE.run(fonts);
        })
        .ok()
}

#[cfg(test)]
pub mod tests {
    use super::*;
    use crate::canvas::{self, Canvas};
    use crate::frame::Frame;
    use crate::layers::Layers;
    use crate::paint::{self, State};

    /// The tests that use GATE, one at a time.
    pub static ONE: Mutex<()> = Mutex::new(());

    pub fn one() -> MutexGuard<'static, ()> {
        ONE.lock().unwrap_or_else(PoisonError::into_inner)
    }

    /// GATE as at the start.
    pub fn reset(quiet_ms: u64, budget: usize) {
        GATE.drop_all();
        *GATE.spots() = Spots::default();
        *GATE.file.lock().unwrap_or_else(PoisonError::into_inner) = None;
        GATE.tell(|| {
            GATE.stop.store(false, Ordering::Relaxed);
            GATE.lit.store(true, Ordering::Relaxed);
            GATE.moving.store(false, Ordering::Relaxed);
            GATE.tight.store(false, Ordering::Relaxed);
            GATE.han.store(0, Ordering::Relaxed);
            GATE.quiet_ms.store(quiet_ms, Ordering::Relaxed);
            GATE.budget.store(budget, Ordering::Relaxed);
            GATE.complete.store(false, Ordering::Relaxed);
            GATE.hold.store(u64::MAX, Ordering::Relaxed);
            GATE.stall.store(0, Ordering::Relaxed);
            GATE.generation.fetch_add(1, Ordering::Relaxed);
        });
    }

    fn complete() -> bool {
        GATE.complete.load(Ordering::Relaxed)
    }

    pub fn tight() -> bool {
        GATE.tight.load(Ordering::Relaxed)
    }

    pub fn moving() -> bool {
        GATE.moving.load(Ordering::Relaxed)
    }

    /// The Han forms the warm-up makes.
    pub fn han_forms() -> Han {
        forms(GATE.han.load(Ordering::Relaxed))
    }

    pub fn defaults() {
        reset(QUIET_MS, super::budget());
    }

    /// Glyphs of the whole list in the regular and bold faces' SC forms.
    fn glyphs_in_list(fonts: &'static Fonts) -> usize {
        let mut keys = std::collections::HashSet::new();
        for (face, chars) in jobs() {
            let f = fonts.face(Shown { face, han: Han::Sc });
            keys.extend(chars.iter().map(|&ch| (f as *const FontRef as usize, f.glyph_id(ch).0)).filter(|k| k.1 != 0));
        }
        keys.len()
    }

    // The warm-up yields to input. Poked (a key, a touch, a line from the
    // Shell) before it starts, it outlines nothing while input keeps
    // coming; QUIET after the last it starts; poked half-way, between two
    // glyphs (held there until the poke: a test thread the scheduler keeps
    // waiting would otherwise find the whole list done), it outlines not
    // one more until QUIET after the last input; then it goes on to the
    // end, the whole list kept.
    #[test]
    fn the_warm_up_yields_to_input() {
        let _one = one();
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        reset(150, usize::MAX);
        let base = outlined();
        let total = glyphs_in_list(fonts) as u64;
        let half = total / 2;
        GATE.tell(|| GATE.hold.store(base + half, Ordering::Relaxed));
        poke();
        let t = start(fonts);
        let keep_poking = |ms: u64| {
            let end = Instant::now() + Duration::from_millis(ms);
            while Instant::now() < end {
                poke();
                std::thread::sleep(Duration::from_millis(10));
            }
        };
        keep_poking(400);
        assert_eq!(outlined(), base, "it outlined glyphs while input kept coming");
        assert!(until(Duration::from_secs(10), || outlined() - base >= half), "it did not start after the input stopped: {} of {total}", outlined() - base);
        let at_poke = outlined() - base;
        assert_eq!(at_poke, half, "not held half-way of {total}");
        GATE.tell(|| {
            poke();
            GATE.hold.store(u64::MAX, Ordering::Relaxed);
        });
        keep_poking(300);
        let after = outlined() - base;
        assert!(after == at_poke, "{} glyphs outlined after the input ({at_poke} before it)", after - at_poke);
        assert!(until(Duration::from_secs(20), complete), "it did not go on after the input stopped: {} of {total}", outlined() - base);
        assert_eq!(GATE.kept.load(Ordering::Relaxed) as u64, total, "the whole list kept");
        stop(t);
    }

    // With the panel off it makes nothing, lit it goes on, but not while
    // something moves on it (the Shell boosts the CPU then); memory tight
    // (the Shell's "memory"), the store goes at once, the coverage made
    // ahead with the outlines, and nothing is made; fine again, it starts
    // over and keeps the same again (the spots it learned kept).
    #[test]
    fn the_warm_up_waits_for_the_panel_motion_and_memory() {
        let _one = one();
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        reset(0, usize::MAX);
        GATE.lit(false);
        let base = (outlined(), covered());
        let t = start(fonts);
        learn(fonts);
        std::thread::sleep(Duration::from_millis(200));
        assert_eq!((outlined(), covered()), base, "made glyphs with the panel off");
        GATE.moving(true);
        GATE.lit(true);
        std::thread::sleep(Duration::from_millis(200));
        assert_eq!((outlined(), covered()), base, "made glyphs while something moved");
        GATE.moving(false);
        assert!(until(Duration::from_secs(20), done_covering), "lit and still, it did not finish");
        let full = GATE.bytes();
        let covers = GATE.covers.load(Ordering::Relaxed);
        assert!(full > 0 && covers > 0);
        GATE.memory(true);
        assert_eq!((GATE.bytes(), GATE.kept.load(Ordering::Relaxed), GATE.covers.load(Ordering::Relaxed)), (0, 0, 0), "memory tight, the store stays");
        let at = (outlined(), covered());
        std::thread::sleep(Duration::from_millis(200));
        assert_eq!((outlined(), covered()), at, "made glyphs with memory tight");
        assert!(GATE.outline((0, 1)).is_none());
        GATE.memory(false);
        assert!(until(Duration::from_secs(20), || done_covering() && GATE.bytes() == full), "fine again, it did not keep the same again ({} of {full} bytes)", GATE.bytes());
        assert_eq!(GATE.covers.load(Ordering::Relaxed), covers);
        stop(t);
    }

    // A page of the UI's most used characters, never drawn before, drawn
    // once the warm-up has learned where pages like it draw (480x640@2)
    // and rasterized them there: every one of its Han glyphs comes from
    // the store, none is rasterized, and the picture is byte for byte the
    // one rasterizing drew.
    #[test]
    fn a_page_drawn_from_warmed_coverage_rasterizes_none() {
        let _one = one();
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        reset(0, usize::MAX);
        GATE.lit(false);
        let t = start(fonts);
        let (page, _) = ui_page(0, 8);
        let draw = |f: &Frame| {
            let mut cv = Canvas::new(480, 640, 2.0, fonts);
            let before = canvas::coverage_counts();
            paint::draw(&mut cv, f, &mut State::default());
            let after = canvas::coverage_counts();
            (cv.pm.data().to_vec(), after.1 - before.1, after.2 - before.2)
        };
        canvas::release();
        let (rasterized_pic, _, rasterized_first) = draw(&page);
        canvas::release();
        learn(fonts);
        GATE.lit(true);
        assert!(until(Duration::from_secs(20), done_covering), "the warm-up did not rasterize the UI's characters");
        let (ahead_pic, taken, rasterized) = draw(&page);
        stop(t);
        assert!(rasterized_pic == ahead_pic, "the coverage made ahead draws another picture");
        assert!(rasterized_first >= 150 && taken >= 150 && rasterized == 0, "{rasterized_first} rasterized the first time; with the coverage made ahead {taken} taken from the store, {rasterized} rasterized");
    }

    // The drawing thread teaches the warm-up where it newly draws Han
    // characters: a glyph rasterized counts once at its spot (its key but
    // the glyph); Latin, a glyph drawn again from the kept coverage and a
    // thread that did not start the warm-up count nothing. The table keeps
    // SPOTS (another takes the least seen's place, from its count), the
    // counts halve every HALVE glyphs, the picks are the most used (at
    // least PICK_MIN and an eighth of the first), and a spot that would
    // now be picked says so once, until the warm-up picks again.
    #[test]
    fn the_warm_up_learns_where_han_text_is_drawn() {
        let _one = one();
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        reset(QUIET_MS, usize::MAX);
        canvas::release();
        TEACHES.with(|t| t.set(true));
        let counted = || GATE.spots().at.values().map(|s| s.n).sum::<u32>();
        let mut cv = Canvas::new(200, 60, 2.0, fonts);
        cv.text(Face::Sans, 14.0, 3.0, 2.0, "Kario 12:45", canvas::Rgb(0, 0, 0));
        assert_eq!(counted(), 0, "Latin counted");
        let han_text = "\u{4f60}\u{597d}\u{4e16}\u{754c}";
        cv.text(Face::Sans, 14.0, 3.0, 2.0, han_text, canvas::Rgb(0, 0, 0));
        assert_eq!(counted(), 4);
        for g in canvas::glyphs(fonts, 2.0, Shown { face: Face::Sans, han: Han::Sc }, 14.0, 3.0, 2.0, han_text, 0) {
            assert!(GATE.spots().at.contains_key(&spot_of(&g.key)), "{:?} not counted at its spot", g.key);
        }
        cv.text(Face::Sans, 14.0, 3.0, 2.0, han_text, canvas::Rgb(0, 0, 0));
        std::thread::spawn(move || Canvas::new(200, 60, 2.0, fonts).text(Face::Bold, 14.0, 3.0, 2.0, han_text, canvas::Rgb(0, 0, 0))).join().unwrap();
        assert_eq!(counted(), 4, "drawn again, or on another thread");
        TEACHES.with(|t| t.set(false));

        let like = Seen { n: 0, font: &fonts.sans, px: PxScale::from(20.0), at: ab_glyph::point(0.0, 0.0) };
        let spot = |i: u32| (0usize, i, 0, 0, 0);
        let mut s = Spots::default();
        for i in 0..SPOTS as u32 {
            for _ in 0..=i {
                s.count(spot(i), like);
            }
        }
        s.count(spot(1000), like);
        assert!(!s.at.contains_key(&spot(0)) && s.at[&spot(1000)].n == 2 && s.at.len() == SPOTS, "the least seen made way, its count taken on");
        let mut s = Spots::default();
        for _ in 0..HALVE - 1 {
            s.count(spot(1), like);
        }
        s.count(spot(2), like);
        assert_eq!((s.at[&spot(1)].n, s.at.get(&spot(2)).map(|e| e.n)), ((HALVE - 1) / 2, None), "halved");

        let add = |s: &mut Spots, i: u32, n: u32| (0..n).map(|_| s.count(spot(i), like)).filter(|&w| w).count();
        let mut s = Spots::default();
        assert_eq!(add(&mut s, 4, PICK_MIN - 1), 0, "under PICK_MIN");
        assert_eq!(add(&mut s, 4, 1), 1);
        let mut s = Spots::default();
        assert_eq!(add(&mut s, 1, 400), 1, "a spot to pick says so once");
        assert_eq!(add(&mut s, 2, 60), 0, "and not again until the warm-up picks");
        let picks: Vec<Spot> = s.pick().into_iter().map(|p| p.0).collect();
        assert_eq!(picks, [spot(1), spot(2)]);
        assert_eq!(add(&mut s, 3, 49), 0, "under an eighth of the first");
        assert_eq!(add(&mut s, 2, 100), 0, "picked already");
        assert_eq!(add(&mut s, 3, 1), 1, "an eighth of the first now");
        assert_eq!(s.pick().len(), 3);
        for i in 10..10 + PICKS as u32 {
            add(&mut s, i, 200);
        }
        assert_eq!(s.pick().len(), PICKS);
        assert_eq!(add(&mut s, 3, 1000), 1, "past the least picked");
    }

    // Coverage shares the store's budget with the outlines: the warm-up,
    // done with the whole list's outlines, learns of spots (the drawing
    // thread draws pages), wakes and rasterizes the UI's most used
    // characters there, the rest's outlines pushed out where they do not
    // fit, the UI's kept; the store keeps within its budget.
    #[test]
    fn coverage_made_ahead_shares_the_budget() {
        let _one = one();
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        reset(0, usize::MAX);
        let t = start(fonts);
        assert!(until(Duration::from_secs(20), complete), "it did not finish");
        let (outlines, rest) = (GATE.bytes(), GATE.kept().rest);
        stop(t);
        let budget = outlines + (128 << 10);
        reset(0, budget);
        let t = start(fonts);
        assert!(until(Duration::from_secs(20), complete), "it did not finish");
        assert_eq!(GATE.bytes(), outlines, "the whole list's outlines first, no spot learned yet");
        learn(fonts);
        assert!(until(Duration::from_secs(20), done_covering), "it did not rasterize the UI's characters");
        let (bytes, ui_kept, covers, rest_left) = {
            let s = GATE.kept();
            (s.bytes, s.at.values().filter(|e| !e.1).count(), s.cov.len(), s.rest)
        };
        let picked = GATE.spots().picked.len();
        stop(t);
        assert!(bytes <= budget, "{bytes} bytes kept of {budget}");
        let ids = |face: Face| {
            let f = fonts.face(Shown { face, han: Han::Sc });
            parts()[0].iter().map(|&c| f.glyph_id(c).0).filter(|&id| id != 0).collect::<std::collections::HashSet<u16>>().len()
        };
        assert_eq!(ui_kept, ids(Face::Sans) + ids(Face::Bold), "the UI's outlines pushed out");
        assert!(picked > 0 && covers == picked * COVER, "{covers} coverages kept at {picked} spots");
        assert!(rest_left < rest, "the rest's outlines not pushed out ({rest_left} of {rest} bytes)");
    }

    // The warm-up's thread runs at SCHED_IDLE, and its uclamp_max is
    // UTIL_MAX where the kernel has utilization clamps; where it has none
    // (before Linux 5.3, or no CONFIG_UCLAMP_TASK) it says why and still
    // runs at SCHED_IDLE.
    #[test]
    fn the_warm_thread_runs_idle_and_clamped() {
        assert_eq!(std::mem::size_of::<SchedAttr>(), 56, "SCHED_ATTR_SIZE_VER1");
        let (res, policy, got) = std::thread::spawn(|| {
            let res = lowest();
            // SAFETY: reads the calling thread's own policy and attributes
            // into got, which outlives the call.
            let policy = unsafe { libc::sched_getscheduler(0) };
            let mut got = SchedAttr::default();
            let ok = unsafe { libc::syscall(libc::SYS_sched_getattr, 0, &mut got as *mut SchedAttr, std::mem::size_of::<SchedAttr>() as u32, 0) } == 0;
            (res.map_err(|e| e.raw_os_error()), policy, ok.then_some(got))
        })
        .join()
        .unwrap();
        assert_eq!(policy, libc::SCHED_IDLE);
        match res {
            Ok(()) => {
                let got = got.expect("sched_getattr");
                assert!(got.size >= 56 && got.util_max == UTIL_MAX, "uclamp_max {} (size {})", got.util_max, got.size);
            }
            Err(e) => assert!(matches!(e, Some(libc::EINVAL | libc::EOPNOTSUPP)), "sched_setattr: {e:?}"),
        }
    }

    // The drawing thread does not wait for the warm-up's store or spots:
    // held (by the warm-up, at SCHED_IDLE, which any other thread may
    // preempt), a glyph is not taken from the store, so it is parsed and
    // rasterized as without the warm-up, nor counted at its spot.
    #[test]
    fn the_drawing_thread_does_not_wait_for_the_warm_up() {
        let _one = one();
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        reset(QUIET_MS, usize::MAX);
        let f = fonts.face(Shown { face: Face::Sans, han: Han::Sc });
        let (ch, px, at) = ('\u{4f60}', PxScale::from(28.0), ab_glyph::point(0.0, 0.0));
        warm_now(fonts, [ch]);
        assert!(GATE.cover_one(&Seen { n: 0, font: f, px, at }, ch));
        let id = f.glyph_id(ch);
        let key: GlyphKey = (f as *const FontRef as usize, id.0, px.x.to_bits(), px.y.to_bits(), 0f32.to_bits(), 0f32.to_bits());
        assert!(GATE.outline((key.0, id.0)).is_some() && GATE.coverage(&key).is_some());
        let ((held, holds), (release, released)) = (std::sync::mpsc::channel(), std::sync::mpsc::channel::<()>());
        let holder = std::thread::spawn(move || {
            let (_s, _p) = (GATE.kept(), GATE.spots());
            held.send(()).unwrap();
            let _ = released.recv();
        });
        holds.recv().unwrap();
        let (tx, rx) = std::sync::mpsc::channel();
        std::thread::spawn(move || {
            TEACHES.with(|t| t.set(true));
            let got = (GATE.outline((key.0, id.0)).is_none(), GATE.coverage(&key).is_none());
            drawn(f, key, &id.with_scale_and_position(px, at));
            let _ = tx.send(got);
        });
        let got = rx.recv_timeout(Duration::from_secs(5));
        release.send(()).unwrap();
        holder.join().unwrap();
        assert_eq!(got, Ok((true, true)), "the drawing thread waited for the warm-up");
        assert!(GATE.spots().at.is_empty(), "counted while the warm-up held the spots");
        reset(QUIET_MS, budget());
    }

    // Nor does it wait for any lock the warm-up's thread holds when it
    // tells it of the panel, motion, memory and forms, or reads its
    // bytes: with that thread stopped inside each (the store's write
    // lock, a read lock, the spots), every such call comes back at once.
    // The store dropped meanwhile (memory tight) is not read, and goes as
    // soon as the warm-up's thread goes on; the spots of the old forms go
    // too (back in the first forms, only those last picked in them come
    // back).
    #[test]
    fn the_drawing_thread_waits_for_no_lock_of_the_warm_ups() {
        let _one = one();
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let f = fonts.face(Shown { face: Face::Sans, han: Han::Sc });
        let key = (f as *const FontRef as usize, f.glyph_id('\u{4f60}').0);
        let calls: [(&str, fn()); 8] = [
            ("moving", || GATE.moving(true)),
            ("moving", || GATE.moving(false)),
            ("lit", || GATE.lit(false)),
            ("lit", || GATE.lit(true)),
            ("bytes", || {
                GATE.bytes();
            }),
            ("memory", || GATE.memory(true)),
            ("forms", || GATE.forms(Han::Tc)),
            ("forms", || GATE.forms(Han::Sc)),
        ];
        let mut problems = Vec::new();
        for (lock, name) in [(SPOTS_LOCK, "the spots"), (STORE, "the store, written"), (READ, "the store, read")] {
            reset(0, usize::MAX);
            warm_now(fonts, ['\u{4f60}']);
            TEACHES.with(|t| t.set(true));
            canvas::release();
            learn(fonts);
            assert!(!GATE.spots().at.is_empty(), "no spot learned");
            GATE.stall.store(lock, Ordering::Relaxed);
            let t = start(fonts);
            assert!(until(Duration::from_secs(10), || GATE.stalled.load(Ordering::Relaxed) == lock), "the warm-up never held {name}");
            let mut waited = Vec::new();
            let mut late = Vec::new();
            for (call, f) in calls {
                let (tx, rx) = std::sync::mpsc::channel();
                late.push(std::thread::spawn(move || {
                    f();
                    let _ = tx.send(());
                }));
                if rx.recv_timeout(Duration::from_secs(2)).is_err() {
                    waited.push(call);
                }
            }
            let read = GATE.outline(key).is_some();
            let still = GATE.stalled.load(Ordering::Relaxed) == lock;
            GATE.stall.store(0, Ordering::Relaxed);
            late.into_iter().for_each(|h| h.join().unwrap());
            let gone = until(Duration::from_secs(10), || GATE.bytes() == 0 && GATE.kept.load(Ordering::Relaxed) == 0);
            let left = GATE.bytes();
            let respotted = {
                let s = GATE.spots();
                s.at.keys().all(|k| s.kept[0].iter().any(|p| p.0 == *k))
            };
            stop(t);
            TEACHES.with(|t| t.set(false));
            if !waited.is_empty() {
                problems.push(format!("with the warm-up inside {name}, the drawing thread waited in {waited:?}"));
            }
            if !still {
                problems.push(format!("the warm-up went on inside {name}"));
            }
            if read {
                problems.push(format!("with the warm-up inside {name}, the store dropped was read"));
            }
            if !gone {
                problems.push(format!("with the warm-up inside {name}, the store dropped did not go ({left} bytes)"));
            }
            if !respotted {
                problems.push(format!("with the warm-up inside {name}, the old forms' spots stayed"));
            }
        }
        assert!(problems.is_empty(), "{}", problems.join("; "));
    }

    /// A spots file of this test's own, none there yet.
    fn spots_path(name: &str) -> std::path::PathBuf {
        let p = std::env::temp_dir().join(format!("paint-spots-{}-{name}", std::process::id()));
        let _ = std::fs::remove_file(&p);
        p
    }

    fn slots(p: &std::path::Path, key: u64) -> Option<(usize, u64, Vec<Kept>)> {
        newest(&std::fs::read(p).unwrap_or_default(), key)
    }

    // The spots the warm-up picked survive a restart: written once it
    // picked them, read by a renderer started anew (another load of the
    // same fonts), whose warm-up rasterizes the UI's characters there
    // before anything is drawn: a page of them then rasterizes none, and
    // is byte for byte the page rasterizing drew. Nothing is written while
    // the picks stay (the first round after the start, memory tight and
    // fine again); each new pick writes the other slot, and learning may
    // write more than once (once a generation whose picks changed).
    #[test]
    fn learned_spots_survive_a_restart() {
        let _one = one();
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let path = spots_path("restart");
        let key = spots_key(fonts, 480, 640, 2.0);
        reset(0, usize::MAX);
        open_spots(&path, None, fonts, 480, 640, 2.0);
        assert!(GATE.spots().at.is_empty() && slots(&path, key).is_none(), "spots from no file");
        let t = start(fonts);
        canvas::release();
        learn(fonts);
        assert!(until(Duration::from_secs(20), || done_covering() && slots(&path, key).is_some()), "the picks were not written");
        let picked = GATE.spots().picked.len();
        let (first_slot, first_seq, written) = slots(&path, key).unwrap();
        stop(t);
        TEACHES.with(|t| t.set(false));
        assert!(picked > 0 && written.len() == picked, "{} kept of {picked} picked", written.len());

        let fonts = self::fonts().unwrap();
        let (page, _) = ui_page(0, 8);
        let draw = |fonts: &'static Fonts| {
            let mut cv = Canvas::new(480, 640, 2.0, fonts);
            let before = canvas::coverage_counts();
            paint::draw(&mut cv, &page, &mut State::default());
            let after = canvas::coverage_counts();
            (cv.pm.data().to_vec(), after.1 - before.1, after.2 - before.2)
        };
        canvas::release();
        let (rasterized_pic, _, _) = draw(fonts);
        canvas::release();
        reset(0, usize::MAX);
        let bytes = std::fs::read(&path).unwrap();
        open_spots(&path, None, fonts, 480, 640, 2.0);
        assert_eq!(GATE.spots().at.len(), picked, "the picks not read back");
        let t = start(fonts);
        TEACHES.with(|t| t.set(false));
        assert!(until(Duration::from_secs(20), done_covering), "started anew, the warm-up did not rasterize at the spots kept");
        paint::draw(&mut Canvas::new(480, 640, 2.0, fonts), &self::page("t/latin", &[]), &mut State::default());
        let (ahead_pic, taken, rasterized) = draw(fonts);
        assert!(rasterized_pic == ahead_pic, "the coverage made at the spots kept draws another picture");
        assert!(taken >= 150 && rasterized == 0, "started anew: {taken} taken from the store, {rasterized} rasterized");
        assert!(std::fs::read(&path).unwrap() == bytes, "written while the picks stayed");
        GATE.memory(true);
        GATE.memory(false);
        assert!(until(Duration::from_secs(20), done_covering));
        assert!(std::fs::read(&path).unwrap() == bytes, "written after memory was tight, the picks the same");
        TEACHES.with(|t| t.set(true));
        let mut cv = Canvas::new(1080, 2340, 4.5, fonts);
        for n in [0, 224, 448] {
            paint::draw(&mut cv, &new_page(n, 8).0, &mut State::default());
        }
        TEACHES.with(|t| t.set(false));
        let newer = std::cell::RefCell::new(None);
        let written_anew = || {
            *newer.borrow_mut() = slots(&path, key).filter(|s| s.1 > first_seq);
            newer.borrow().is_some()
        };
        assert!(until(Duration::from_secs(20), written_anew), "a new pick not written");
        let (slot, seq, again) = newer.into_inner().unwrap();
        stop(t);
        let want = (first_slot + (seq - first_seq) as usize) % 2;
        assert!(slot == want && again.len() > written.len(), "seq {seq} in slot {slot} after seq {first_seq} in slot {first_slot}, {} kept after {}", again.len(), written.len());
        let _ = std::fs::remove_file(&path);
    }

    // A file of other fonts, another panel or scale, or one cut short or
    // damaged is not taken: the newest whole slot of the same is (the
    // other, when a write was cut short), else none and the spots are
    // learned again.
    #[test]
    fn a_foreign_or_damaged_spots_file_is_ignored() {
        let _one = one();
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let key = spots_key(fonts, 480, 640, 2.0);
        for other in [spots_key(fonts, 1080, 2340, 4.5), spots_key(fonts, 480, 640, 2.5), spots_key(fonts, 640, 480, 2.0)] {
            assert_ne!(key, other);
        }
        let k = |i: u32| Kept { forms: 0, face: 0, n: 40 + i, px: (28f32.to_bits(), 28f32.to_bits()), at: ((0.25f32 + 0.125 * i as f32).to_bits(), 0.5f32.to_bits()) };
        let (old, new) = (vec![k(0)], vec![k(0), k(1)]);
        let mut file = encode(key, 1, &old);
        file.resize(SLOT, 0);
        file.extend(encode(key, 2, &new));
        assert_eq!(newest(&file, key), Some((1, 2, new.clone())), "the newest");
        assert_eq!(newest(&file, spots_key(fonts, 1080, 2340, 4.5)), None, "another panel's");
        let cut = &file[..SLOT + 30];
        assert_eq!(newest(cut, key), Some((0, 1, old.clone())), "a write cut short: the other slot");
        let mut damaged = file.clone();
        damaged[SLOT + 40] ^= 1;
        assert_eq!(newest(&damaged, key), Some((0, 1, old.clone())), "a damaged slot: the other");
        damaged[40] ^= 1;
        assert_eq!(newest(&damaged, key), None, "both damaged");
        assert_eq!(newest(&[], key), None);
        let mut long = encode(key, 3, &vec![k(0); SLOT / KEPT]);
        long.truncate(SLOT);
        assert_eq!(newest(&long, key), None, "more than a slot holds");

        let path = spots_path("foreign");
        std::fs::write(&path, &file).unwrap();
        reset(QUIET_MS, usize::MAX);
        open_spots(&path, None, fonts, 1080, 2340, 4.5);
        assert!(GATE.spots().at.is_empty(), "spots of another panel taken");
        reset(QUIET_MS, usize::MAX);
        open_spots(&path, None, fonts, 480, 640, 2.0);
        assert_eq!(GATE.spots().at.len(), 2, "the newest slot's spots");
        std::fs::write(&path, &damaged).unwrap();
        reset(QUIET_MS, usize::MAX);
        open_spots(&path, None, fonts, 480, 640, 2.0);
        assert!(GATE.spots().at.is_empty(), "spots of a damaged file taken");
        reset(QUIET_MS, budget());
        let _ = std::fs::remove_file(&path);
    }

    // The spots file in the Shell's directory of the state directory
    // (shell/, the device class; 43-phone-partitions.md §11.3): made there,
    // and the one the state directory's top kept removed once it is open,
    // not copied (a cache, learned again). Where it cannot be opened (no
    // shell/, or one that is not a directory: as a locked one, where no
    // file can be made) the old one stays, and nothing is made.
    #[test]
    fn spots_move_into_the_shells_directory() {
        use std::os::unix::fs::PermissionsExt;
        let top = std::env::temp_dir().join(format!("paint-spots-move-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&top);
        std::fs::create_dir_all(&top).unwrap();
        let (shell, was) = (top.join("shell"), top.join("paint-spots"));
        let path = shell.join("paint-spots");
        std::fs::write(&was, b"KSP1 learned before").unwrap();
        assert!(spots_file(&path, Some(&was)).is_err() && was.exists() && !shell.exists(), "no shell/: the old one removed or a directory made");
        std::fs::write(&shell, b"").unwrap();
        assert!(spots_file(&path, Some(&was)).is_err() && was.exists(), "shell/ not a directory: the old one removed");
        std::fs::remove_file(&shell).unwrap();
        std::fs::create_dir(&shell).unwrap();
        let file = spots_file(&path, Some(&was)).expect("opened in shell/");
        assert!(!was.exists(), "the old one left at the top");
        assert_eq!(file.metadata().unwrap().len(), 0, "the old one copied");
        assert_eq!(std::fs::metadata(&path).unwrap().permissions().mode() & 0o777, 0o600);
        drop(file);
        assert!(spots_file(&path, Some(&was)).is_ok(), "opened again, the old one gone");
        let _ = std::fs::remove_dir_all(&top);
    }

    // The picks are kept in each Han forms: the table starts from those
    // last picked in the forms it changes to, and only from them.
    #[test]
    fn picks_are_kept_in_each_han_forms() {
        let _one = one();
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        reset(QUIET_MS, usize::MAX);
        let like = |n| Seen { n, font: &fonts.sans, px: PxScale::from(28.0), at: ab_glyph::point(0.0, 0.0) };
        let spot = |i: u32| (0usize, i, 0, 0, 0);
        {
            let mut s = GATE.spots();
            s.kept[0] = vec![(spot(1), like(40))];
            s.kept[1] = vec![(spot(2), like(50)), (spot(3), like(60))];
            s.at.insert(spot(9), like(1));
        }
        GATE.forms(Han::Tc);
        assert_eq!(GATE.spots().at.keys().copied().collect::<std::collections::BTreeSet<_>>(), [spot(2), spot(3)].into(), "Taiwan's forms");
        GATE.forms(Han::Hk);
        assert!(GATE.spots().at.is_empty(), "Hong Kong's forms: none kept");
        GATE.forms(Han::Sc);
        assert_eq!(GATE.spots().at.keys().copied().collect::<Vec<_>>(), [spot(1)], "back in the Simplified forms, the spot counted since gone");
        assert_eq!(GATE.spots().at[&spot(1)].n, 40, "with its count");
        reset(QUIET_MS, budget());
    }

    // The store keeps within its budget: full, the warm-up stops, the
    // UI's most used characters kept.
    #[test]
    fn the_warm_up_stays_within_its_budget() {
        let _one = one();
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let budget = 256 << 10;
        reset(0, budget);
        let t = start(fonts);
        assert!(until(Duration::from_secs(20), complete), "it did not finish");
        let bytes = GATE.bytes();
        assert!(bytes <= budget && bytes > budget / 2, "{bytes} bytes kept of {budget}");
        let f = fonts.face(Shown { face: Face::Sans, han: Han::Sc });
        let first = parts()[0][0];
        assert!(GATE.outline((f as *const FontRef as usize, f.glyph_id(first).0)).is_some(), "the most used character is not kept");
        stop(t);
        assert!((WARM_MIN..=WARM_MAX).contains(&super::budget()));
    }

    // A page of characters never drawn, drawn with the outlines made
    // ahead: the drawing thread takes them from the store and parses none
    // of them, and the picture is byte for byte the one parsing drew.
    #[test]
    fn a_page_drawn_from_the_warm_up_is_the_same_and_parses_none() {
        let _one = one();
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        reset(QUIET_MS, usize::MAX);
        let (f, chars) = new_page(400, 8);
        let draw = || {
            canvas::release();
            let mut cv = Canvas::new(480, 640, 2.0, fonts);
            let before = canvas::outline_counts();
            paint::draw(&mut cv, &f, &mut State::default());
            let after = canvas::outline_counts();
            (cv.pm.data().to_vec(), after.0 - before.0, after.1 - before.1)
        };
        let (parsed_pic, _, parsed) = draw();
        warm_now(fonts, chars);
        let (ahead_pic, taken, parsed_ahead) = draw();
        assert!(parsed_pic == ahead_pic, "the outlines made ahead draw another picture");
        assert!(taken >= 150 && parsed - parsed_ahead == taken, "{taken} taken from the store; parsed {parsed} before, {parsed_ahead} with it");
        reset(QUIET_MS, super::budget());
    }

    // The list has the UI's characters: those of every zh-Hans and
    // zh-Hant catalog but a few added since scripts/warm-chars.py last
    // ran, and all of GB2312's level 1, none twice.
    #[test]
    fn the_warm_list_has_the_uis_characters() {
        fn catalogs(d: &std::path::Path, out: &mut Vec<std::path::PathBuf>) {
            let Ok(rd) = std::fs::read_dir(d) else { return };
            for e in rd.flatten() {
                let p = e.path();
                let name = e.file_name().to_string_lossy().to_string();
                if p.is_dir() && !matches!(name.as_str(), "vendor" | "target" | "node_modules" | "examples" | "build") && !name.starts_with('.') {
                    catalogs(&p, out);
                } else if d.ends_with("locale") && (name == "zh-Hans.json" || name == "zh-Hant.json") {
                    out.push(p);
                }
            }
        }
        let mut files = Vec::new();
        catalogs(std::path::Path::new(concat!(env!("CARGO_MANIFEST_DIR"), "/..")), &mut files);
        if files.is_empty() {
            eprintln!("no catalogs: skipped");
            return;
        }
        let list: Vec<char> = parts().concat();
        let set: std::collections::HashSet<char> = list.iter().copied().collect();
        assert_eq!(set.len(), list.len(), "a character twice");
        assert!(list.len() >= 3755 && parts()[0].len() > 1000, "{} characters, {} the UI's", list.len(), parts()[0].len());
        let han = |c: char| matches!(c as u32, 0x3400..=0x9fff | 0xf900..=0xfaff);
        let mut ui = std::collections::HashSet::new();
        for f in &files {
            let v: serde_json::Value = serde_json::from_str(&std::fs::read_to_string(f).unwrap()).unwrap();
            for s in v.as_object().into_iter().flatten().filter_map(|(_, s)| s.as_str()) {
                ui.extend(s.chars().filter(|&c| han(c)));
            }
        }
        let missing = ui.iter().filter(|c| !set.contains(c)).count();
        assert!(missing * 50 <= ui.len(), "{missing} of the catalogs' {} characters not in warm.txt: run scripts/warm-chars.py", ui.len());
    }

    fn stop(t: Option<std::thread::JoinHandle<()>>) {
        GATE.tell(|| GATE.stop.store(true, Ordering::Relaxed));
        if let Some(t) = t {
            t.join().unwrap();
        }
        reset(QUIET_MS, budget());
    }

    fn fonts() -> Option<&'static Fonts> {
        Fonts::load().ok().map(|f| &*Box::leak(Box::new(f)))
    }

    fn outlined() -> u64 {
        GATE.outlined.load(Ordering::Relaxed)
    }

    fn covered() -> u64 {
        GATE.covered.load(Ordering::Relaxed)
    }

    /// The warm-up is done, and has rasterized at spots it learned.
    fn done_covering() -> bool {
        complete() && GATE.covers.load(Ordering::Relaxed) > 0
    }

    /// Pages laid as ui_page lays the UI's characters, of the rest's,
    /// drawn on this thread (480x640@2), as the panel's drawing thread
    /// would: where they draw Han characters is counted if it started the
    /// warm-up.
    fn learn(fonts: &'static Fonts) {
        for n in [0, 224, 448] {
            paint::draw(&mut Canvas::new(480, 640, 2.0, fonts), &new_page(n, 8).0, &mut State::default());
        }
    }

    /// Polls until f holds, at most for d.
    fn until(d: Duration, f: impl Fn() -> bool) -> bool {
        let end = Instant::now() + d;
        while Instant::now() < end {
            if f() {
                return true;
            }
            std::thread::sleep(Duration::from_millis(2));
        }
        f()
    }

    fn page(screen: &str, rows: &[String]) -> Frame {
        let body: Vec<_> = rows.iter().map(|t| serde_json::json!({"kind": "item", "title": t})).collect();
        serde_json::from_value(serde_json::json!({"t": "frame", "screen": screen, "theme": "light", "title": "Kario", "body": body})).unwrap()
    }

    /// A list page of the characters past the UI's, from the n-th: rows of
    /// a title of 12 and a subtitle of 16 (7 rows show at 480x640@2, 8 at
    /// 1080x2340@4.5); and the characters.
    fn new_page(n: usize, rows: usize) -> (Frame, Vec<char>) {
        list_of(parts()[1][n..n + rows * 28].to_vec())
    }

    /// The same of the UI's characters, the most used first.
    fn ui_page(n: usize, rows: usize) -> (Frame, Vec<char>) {
        list_of(parts()[0][n..n + rows * 28].to_vec())
    }

    fn list_of(chars: Vec<char>) -> (Frame, Vec<char>) {
        let body: Vec<_> = chars.chunks(28).map(|c| serde_json::json!({"kind": "item", "title": c[..12].iter().collect::<String>(), "subtitle": c[12..].iter().collect::<String>()})).collect();
        (serde_json::from_value(serde_json::json!({"t": "frame", "screen": "t/new", "theme": "light", "title": "Kario", "body": body})).unwrap(), chars)
    }

    /// Typing in a message: the pinyin "n" and its candidates (U+4F60 ...).
    fn candidates(with: bool) -> Frame {
        let mut v = serde_json::json!({"t": "frame", "screen": "t/msg", "theme": "light", "title": "Messages", "body": [{"kind": "item", "title": "Ada"}, {"kind": "item", "title": "Hello"}]});
        if with {
            let c = ["\u{4f60}", "\u{5e74}", "\u{80fd}", "\u{5973}", "\u{90a3}", "\u{5462}", "\u{5185}", "\u{96be}", "\u{62ff}", "\u{54ea}"];
            v["ime"] = serde_json::json!([{"items": ["n"]}, {"items": c, "sel": 0, "active": true, "numbered": true, "more": true}]);
        }
        serde_json::from_value(v).unwrap()
    }

    /// One frame on the live display's way (recorded, the damage painted),
    /// in ms; and the screen.
    fn shown(layers: &mut Layers, st: &mut State, f: &Frame, s: f32, fonts: &'static Fonts) -> (f64, Vec<u8>) {
        let (w, h) = (layers.screen().width(), layers.screen().height());
        let t0 = Instant::now();
        let mut cv = Canvas::recording(w, h, s, fonts);
        cv.refill(layers.reuse());
        paint::draw(&mut cv, f, st);
        layers.update(cv.take(), s);
        (t0.elapsed().as_secs_f64() * 1000.0, layers.screen().data().to_vec())
    }

    /// Outlines chars in the forms' regular face now, on this thread.
    pub fn warm_now(fonts: &'static Fonts, chars: impl IntoIterator<Item = char>) {
        let f = fonts.face(Shown { face: Face::Sans, han: Han::Sc });
        for ch in chars {
            assert!(GATE.outline_one(f, ch, false), "the store full");
        }
    }

    /// Rasterizes chars now, on this thread, at the spots the warm-up
    /// would pick; how many spots.
    pub fn cover_now(chars: &[char]) -> usize {
        let picks = GATE.pick();
        for round in chars.chunks(ROUND) {
            for seen in &picks {
                for &ch in round {
                    assert!(GATE.cover_one(seen, ch), "the store full");
                }
            }
        }
        picks.len()
    }

    /// List rows of Han characters that fill the 6T's screen.
    const SCREEN_ROWS: usize = 12;

    /// A screen of Han characters shown on the live display's way, another
    /// one, then the first again, with the coverage kept as for a w x h
    /// panel: the bytes the first screen kept, and the glyphs it
    /// rasterized again.
    fn screen_again(w: u32, h: u32, s: f32, fonts: &'static Fonts) -> (usize, u64) {
        canvas::size_coverage(w, h);
        canvas::release();
        GATE.drop_all();
        let mut st = State::default();
        let mut layers = Layers::new(w, h, fonts);
        let (a, _) = new_page(0, SCREEN_ROWS);
        let (b, _) = new_page(SCREEN_ROWS * 28, SCREEN_ROWS);
        shown(&mut layers, &mut st, &a, s, fonts);
        let kept = canvas::coverage_bytes();
        shown(&mut layers, &mut st, &b, s, fonts);
        let before = canvas::coverage_counts().2;
        shown(&mut layers, &mut st, &a, s, fonts);
        (kept, canvas::coverage_counts().2 - before)
    }

    // The drawing thread keeps two screens of Han characters at the bar
    // phone's size and at the 6T's: the first shown again after the second
    // rasterizes nothing (37-motion.md §2.14).
    #[test]
    fn a_screen_shown_again_rasterizes_nothing() {
        let _one = one();
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        for (w, h, s) in [(480, 640, 2.0), (1080, 2340, 4.5)] {
            let (kept, again) = screen_again(w, h, s, fonts);
            assert!(kept > 0, "{w}x{h}@{s}: nothing kept");
            assert_eq!(again, 0, "{w}x{h}@{s}: the first screen again rasterized {again} glyphs (a screen keeps {kept} bytes, {} kept at most)", canvas::coverage_cap(w, h));
        }
        canvas::release();
    }

    // `cargo test --release spots_bench -- --ignored --nocapture`: 20
    // list pages of the Shell's zh-Hans strings drawn on the live
    // display's way at 480x640@2 and 1080x2340@4.5: how many spots their
    // Han characters spread over and what share the most used 4, 8 and 16
    // take; and what share of the catalog's Han characters the most used
    // of the UI's take (37-motion.md §2.14).
    #[test]
    #[ignore]
    fn spots_bench() {
        let _one = one();
        let fonts = fonts().expect("fonts");
        let src = std::fs::read_to_string(concat!(env!("CARGO_MANIFEST_DIR"), "/../shell/locale/zh-Hans.json")).expect("catalog");
        let catalog: HashMap<String, String> = serde_json::from_str(&src).unwrap();
        let mut lines: Vec<&String> = catalog.values().filter(|s| s.chars().any(han) && s.chars().count() < 14).collect();
        lines.sort();
        TEACHES.with(|t| t.set(true));
        for (w, h, s) in [(480, 640, 2.0), (1080, 2340, 4.5)] {
            reset(QUIET_MS, usize::MAX);
            canvas::release();
            let mut st = State::default();
            let mut layers = Layers::new(w, h, fonts);
            for (i, rows) in lines.chunks(16).take(20).enumerate() {
                let body: Vec<_> = rows.chunks(2).map(|r| serde_json::json!({"kind": "item", "title": r[0], "subtitle": r.get(1).map_or("", |s| s.as_str())})).collect();
                let f: Frame = serde_json::from_value(serde_json::json!({"t": "frame", "screen": format!("t/{i}"), "theme": "light", "title": rows[0], "body": body})).unwrap();
                shown(&mut layers, &mut st, &f, s, fonts);
            }
            let mut n: Vec<u32> = GATE.spots().at.values().map(|s| s.n).collect();
            n.sort_by(|a, b| b.cmp(a));
            let total: u32 = n.iter().sum();
            let share = |k: usize| 100.0 * n.iter().take(k).sum::<u32>() as f64 / total as f64;
            println!("spots_bench {w}x{h}@{s}: {total} glyphs newly drawn over {} spots (of {SPOTS} kept); the most used 4 take {:.0}%, 8 {:.0}%, 16 {:.0}%", n.len(), share(4), share(8), share(16));
        }
        TEACHES.with(|t| t.set(false));
        let mut by = HashMap::new();
        for c in catalog.values().flat_map(|s| s.chars()).filter(|&c| han(c)) {
            *by.entry(c).or_insert(0usize) += 1;
        }
        let all: usize = by.values().sum();
        let ui = &parts()[0];
        let shares: Vec<String> = [64, 128, 256, 512, 1024].iter().map(|&k| format!("{k} {:.0}%", 100.0 * ui[..k].iter().map(|c| by.get(c).copied().unwrap_or(0)).sum::<usize>() as f64 / all as f64)).collect();
        println!("spots_bench: the most used of the UI's characters, of the Shell catalog's Han characters: {}", shares.join(", "));
        reset(QUIET_MS, budget());
    }

    fn median(mut v: Vec<f64>) -> f64 {
        v.sort_by(f64::total_cmp);
        v[v.len() / 2]
    }

    // `cargo test --release first_use_bench -- --ignored --nocapture`: a
    // page of about 200 characters not drawn before, and the candidates of the
    // first key typed, on the live display's way at the bar phone's
    // 480x640@2 and the 6T's 1080x2340@4.5: the first time, the same again,
    // the first time with the outlines made ahead, and with their coverage
    // too, made where four pages like it and the candidates drew before;
    // then what the whole warm-up takes, in time and bytes (37-motion.md
    // §2.14).
    #[test]
    #[ignore]
    fn first_use_bench() {
        let _one = one();
        let fonts = fonts().expect("fonts");
        reset(QUIET_MS, usize::MAX);
        TEACHES.with(|t| t.set(true));
        let (a, new) = new_page(0, 8);
        let b = page("t/latin", &(0..20).map(|i| format!("Row {i} of the list")).collect::<Vec<_>>());
        let cands: Vec<char> = candidates(true).ime[1].items.concat().chars().collect();
        let mut costs = Vec::new();
        for (w, h, s) in [(480, 640, 2.0), (1080, 2340, 4.5)] {
            canvas::size_coverage(w, h);
            let mut st = State::default();
            let mut layers = Layers::new(w, h, fonts);
            *GATE.spots() = Spots::default();
            for n in [400, 624, 848, 1072] {
                canvas::release();
                shown(&mut layers, &mut st, &new_page(n, 8).0, s, fonts);
                shown(&mut layers, &mut st, &candidates(false), s, fonts);
                shown(&mut layers, &mut st, &candidates(true), s, fonts);
            }
            let (mut cold, mut again, mut warm, mut c_cold, mut c_again, mut c_warm) = (vec![], vec![], vec![], vec![], vec![], vec![]);
            let (mut covered, mut c_covered, mut rasterized, mut c_rasterized, mut spots) = (vec![], vec![], 0, 0, 0);
            let (mut fresh, mut c_fresh) = (0, 0);
            for _ in 0..9 {
                canvas::release();
                GATE.drop_all();
                shown(&mut layers, &mut st, &b, s, fonts);
                let parsed = canvas::outline_counts().1;
                let (t, first) = shown(&mut layers, &mut st, &a, s, fonts);
                fresh = canvas::outline_counts().1 - parsed;
                cold.push(t);
                shown(&mut layers, &mut st, &b, s, fonts);
                let (t, second) = shown(&mut layers, &mut st, &a, s, fonts);
                again.push(t);
                assert!(first == second);
                canvas::release();
                warm_now(fonts, new.iter().copied());
                shown(&mut layers, &mut st, &b, s, fonts);
                let (t, ahead) = shown(&mut layers, &mut st, &a, s, fonts);
                warm.push(t);
                assert!(first == ahead, "the outlines made ahead draw what parsing did");
                canvas::release();
                GATE.drop_all();
                warm_now(fonts, new.iter().copied());
                spots = cover_now(&new);
                shown(&mut layers, &mut st, &b, s, fonts);
                let before = canvas::coverage_counts().2;
                let (t, ahead) = shown(&mut layers, &mut st, &a, s, fonts);
                rasterized = canvas::coverage_counts().2 - before;
                covered.push(t);
                assert!(first == ahead, "the coverage made ahead draws what rasterizing did");

                canvas::release();
                GATE.drop_all();
                shown(&mut layers, &mut st, &candidates(false), s, fonts);
                let before = canvas::coverage_counts().2;
                c_cold.push(shown(&mut layers, &mut st, &candidates(true), s, fonts).0);
                c_fresh = canvas::coverage_counts().2 - before;
                shown(&mut layers, &mut st, &candidates(false), s, fonts);
                c_again.push(shown(&mut layers, &mut st, &candidates(true), s, fonts).0);
                canvas::release();
                shown(&mut layers, &mut st, &candidates(false), s, fonts);
                warm_now(fonts, cands.iter().copied());
                c_warm.push(shown(&mut layers, &mut st, &candidates(true), s, fonts).0);
                canvas::release();
                GATE.drop_all();
                warm_now(fonts, cands.iter().copied());
                cover_now(&cands);
                shown(&mut layers, &mut st, &candidates(false), s, fonts);
                let before = canvas::coverage_counts().2;
                c_covered.push(shown(&mut layers, &mut st, &candidates(true), s, fonts).0);
                c_rasterized = canvas::coverage_counts().2 - before;
            }
            println!(
                "first_use_bench {w}x{h}@{s}: a page of {fresh} glyphs not drawn before: first {:.2} ms, again {:.2} ms, first with outlines ahead {:.2} ms, with coverage too {:.2} ms ({rasterized} glyphs rasterized, at {spots} spots); the first candidates: first {:.2} ms, again {:.2} ms, ahead {:.2} ms, with coverage too {:.2} ms ({c_rasterized} of {c_fresh} glyphs rasterized) (medians of 9)",
                median(cold),
                median(again),
                median(warm),
                median(covered),
                median(c_cold),
                median(c_again),
                median(c_warm),
                median(c_covered)
            );
            GATE.drop_all();
            for (face, chars) in jobs().into_iter().take(2) {
                let f = fonts.face(Shown { face, han: Han::Sc });
                chars.into_iter().for_each(|ch| assert!(GATE.outline_one(f, ch, false)));
            }
            let (t0, outlines) = (Instant::now(), GATE.bytes());
            let n = cover_now(&parts()[0][..COVER]);
            costs.push(format!("{w}x{h}@{s}: the {COVER} most used UI characters at {n} spots: {:.1} ms, {} KB (beside the UI's outlines, {} KB)", t0.elapsed().as_secs_f64() * 1000.0, (GATE.bytes() - outlines) / 1024, outlines / 1024));
            let (kept, again) = screen_again(w, h, s, fonts);
            println!("first_use_bench {w}x{h}@{s}: a screen of Han characters keeps {} KB of coverage ({:.2} bytes a panel pixel; {} KB kept at most); shown again after another screen, {again} glyphs rasterized", kept / 1024, kept as f64 / f64::from(w * h), canvas::coverage_cap(w, h) / 1024);
        }
        GATE.drop_all();
        let t0 = Instant::now();
        let mut n = 0;
        for (i, (face, chars)) in jobs().into_iter().enumerate() {
            let f = fonts.face(Shown { face, han: Han::Sc });
            for ch in chars {
                assert!(GATE.outline_one(f, ch, i == 2));
                n += 1;
            }
        }
        let took = t0.elapsed().as_secs_f64() * 1000.0;
        println!("first_use_bench: the whole warm-up's outlines, {n} glyphs: {took:.1} ms on one thread, {} KB kept ({} entries)", GATE.bytes() / 1024, GATE.kept.load(Ordering::Relaxed));
        println!("first_use_bench: coverage made ahead, {}", costs.join("; "));
        TEACHES.with(|t| t.set(false));
        reset(QUIET_MS, budget());
    }
}
