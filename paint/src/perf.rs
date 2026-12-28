//! What the phone's speed is, as the gate of 39-oneplus-6t.md §8.1 asks
//! it: each frame's draw and hand-over, the panel's frames during motion
//! (late and dropped against its refresh), each input's time from the
//! kernel's event to the page flip that first shows what it did (key- and
//! touch-to-photon), and each app's start to its first page on the panel.
//! Besides, when a web page's frame a frame named is on the panel, for the
//! page's WebKit to draw the next (`presented`).
//! Always on and cheap: fixed rings of samples, no line a frame; the
//! quantiles are worked out only when asked (the Shell's "stats", the end,
//! PHONE_PAINT_PLAY's end) and written to the file hello's `stats` names.
//!
//! An input's id goes to the Shell in its message (`in`); the frame that
//! shows its effect names it back (the frame's `in`, 23-renderer-protocol.md
//! §3), and a key typed into a live field is named again by the frame of
//! the page its app answers with (`ans`): its answer. Times are
//! CLOCK_MONOTONIC: evdev's once the clock is set (EVIOCSCLOCKID), DRM's
//! page-flip events', the Shell's start marks'.

use std::collections::VecDeque;
use std::io::{Seek, Write};
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::Mutex;
use std::time::Duration;

/// CLOCK_MONOTONIC now.
pub fn mono() -> Duration {
    let mut ts = libc::timespec { tv_sec: 0, tv_nsec: 0 };
    // SAFETY: clock_gettime writes the timespec it is given.
    unsafe { libc::clock_gettime(libc::CLOCK_MONOTONIC, &mut ts) };
    Duration::new(ts.tv_sec.max(0) as u64, ts.tv_nsec.clamp(0, 999_999_999) as u32)
}

/// Sets an evdev device's event clock to CLOCK_MONOTONIC (the kernel's
/// default is CLOCK_REALTIME, which a clock change moves); whether it took.
pub fn monotonic_events(fd: std::os::fd::RawFd) -> bool {
    // EVIOCSCLOCKID: _IOW('E', 0xa0, int).
    const EVIOCSCLOCKID: libc::c_ulong = (1 << 30) | ((std::mem::size_of::<libc::c_int>() as libc::c_ulong) << 16) | ((b'E' as libc::c_ulong) << 8) | 0xa0;
    let clock: libc::c_int = libc::CLOCK_MONOTONIC;
    // SAFETY: the ioctl reads one int from the pointer it is given.
    unsafe { libc::ioctl(fd, EVIOCSCLOCKID as _, &clock) == 0 }
}

/// An event's time from the kernel (a monotonic evdev clock), unless it is
/// not plausibly one (the clock was not set, or a driver stamps its own):
/// then now.
pub fn event_time(t: std::time::SystemTime, monotonic: bool) -> Stamp {
    let now = mono();
    match t.duration_since(std::time::UNIX_EPOCH) {
        Ok(at) if monotonic && at <= now && now - at < Duration::from_secs(10) => Stamp { at, src: Source::Kernel },
        _ => Stamp { at: now, src: Source::Read },
    }
}

/// What an input is: a key pressed, one the keyboard's timer made (a
/// repeat, a long press), a touchscreen report.
#[derive(Clone, Copy, Debug, PartialEq)]
pub enum Kind {
    Key,
    Repeat,
    Touch,
}

/// Where an input's time comes from: the kernel's event (evdev), when it
/// was read (no monotonic event time), when PHONE_PAINT_PLAY made it.
#[derive(Clone, Copy, Debug, PartialEq)]
pub enum Source {
    Kernel,
    Read,
    Play,
}

#[derive(Clone, Copy, Debug, PartialEq)]
pub struct Stamp {
    pub at: Duration,
    pub src: Source,
}

impl Stamp {
    pub fn now(src: Source) -> Stamp {
        Stamp { at: mono(), src }
    }
}

#[derive(Clone, Copy, Debug)]
pub(crate) struct Pending {
    id: u64,
    kind: Kind,
    stamp: Stamp,
}

/// Inputs sent to the Shell that no frame has named yet; the keyboards'
/// threads add to it. Past PENDING_MAX, or older than PENDING_AGE (the
/// Shell found nothing to show for them), they count as unanswered.
pub struct Inputs {
    next: AtomicU64,
    pending: Mutex<VecDeque<Pending>>,
    unanswered: AtomicU64,
    sources: [AtomicU64; 3],
}

const PENDING_MAX: usize = 512;
const PENDING_AGE: Duration = Duration::from_secs(3);

pub static INPUTS: Inputs = Inputs::new();

impl Inputs {
    pub const fn new() -> Inputs {
        Inputs { next: AtomicU64::new(1), pending: Mutex::new(VecDeque::new()), unanswered: AtomicU64::new(0), sources: [AtomicU64::new(0), AtomicU64::new(0), AtomicU64::new(0)] }
    }

    /// A new input: its id for the Shell.
    pub fn add(&self, kind: Kind, stamp: Stamp) -> u64 {
        let id = self.next.fetch_add(1, Ordering::Relaxed);
        self.sources[stamp.src as usize].fetch_add(1, Ordering::Relaxed);
        let mut p = self.pending.lock().unwrap_or_else(|e| e.into_inner());
        if p.len() == PENDING_MAX {
            p.pop_front();
            self.unanswered.fetch_add(1, Ordering::Relaxed);
        }
        p.push_back(Pending { id, kind, stamp });
        id
    }

    /// A message for the Shell: a key gets an id (`in`); the power key's
    /// answer is the panel, not a frame.
    pub fn stamp(&self, m: &mut serde_json::Value, kind: Kind, stamp: Stamp) {
        if m["t"] == "key" && m["key"] != "power" || m["t"] == "touch" {
            m["in"] = self.add(kind, stamp).into();
        }
    }

    /// The pending inputs of ids, taken out; those older than PENDING_AGE
    /// at now go as unanswered.
    pub(crate) fn take(&self, ids: &[u64], now: Duration) -> Vec<Pending> {
        let mut p = self.pending.lock().unwrap_or_else(|e| e.into_inner());
        let mut out = Vec::new();
        p.retain(|e| {
            if ids.contains(&e.id) {
                out.push(*e);
                return false;
            }
            if now.saturating_sub(e.stamp.at) > PENDING_AGE {
                self.unanswered.fetch_add(1, Ordering::Relaxed);
                return false;
            }
            true
        });
        out
    }

    /// Whether input id is still waiting for a frame to name it.
    pub fn waiting(&self, id: u64) -> bool {
        self.pending.lock().unwrap_or_else(|e| e.into_inner()).iter().any(|e| e.id == id)
    }
}

/// The last RING samples of one measure (ms), and how many there were.
#[derive(Default)]
struct Ring {
    v: VecDeque<f32>,
    n: u64,
}

const RING: usize = 4096;

impl Ring {
    fn push(&mut self, ms: f32) {
        if self.v.len() == RING {
            self.v.pop_front();
        }
        self.v.push_back(ms);
        self.n += 1;
    }

    fn q(&self, p: f32) -> f32 {
        let mut s: Vec<f32> = self.v.iter().copied().collect();
        s.sort_by(|a, b| a.total_cmp(b));
        // Nearest rank: the p95 of 20 samples is the 19th.
        let i = ((s.len() as f32 * p).ceil() as usize).clamp(1, s.len().max(1)) - 1;
        s.get(i).copied().unwrap_or(0.0)
    }

    fn json(&self) -> serde_json::Value {
        let r = |v: f32| (f64::from(v) * 100.0).round() / 100.0;
        serde_json::json!({"n": self.n, "p50": r(self.q(0.5)), "p95": r(self.q(0.95)), "p99": r(self.q(0.99)), "max": r(self.q(1.0))})
    }

    /// The samples kept that are over limit.
    fn over(&self, limit: f32) -> usize {
        self.v.iter().filter(|&&v| v > limit).count()
    }
}

/// A gesture's stretch of the run (play.rs's `scene`; the same name again
/// adds to it): every frame handed over in it, and the intervals of its
/// motions' frames on the panel with those late and dropped, as `motion`.
struct Scene {
    name: String,
    frame: Ring,
    interval: Ring,
    late: u64,
    dropped: u64,
}

fn ms(d: Duration) -> f32 {
    d.as_secs_f32() * 1000.0
}

/// The parts of an input's time, in order: until the Shell read it from
/// the renderer, waiting for the Shell's loop to handle it, the foreground
/// app's answer, the Shell making and sending the frame, until the
/// renderer took the frame, drawing it onto the panel.
pub const STAGES: [&str; 6] = ["shell_read", "shell_loop", "app", "shell_frame", "renderer_read", "show"];

/// An input's time in its parts (STAGES), ms.
type Split = [f32; 6];

/// The Shell's stamps of an input, in the frame that names it (`in_t`,
/// CLOCK_MONOTONIC µs): read from the renderer, handled, the foreground
/// app's answer after that (0: none), the frame sent.
pub type ShellStamps = [u64; 4];

/// The parts of an input made at `at` up to the renderer taking its frame
/// at `took`; the drawing's is added when it is shown.
fn split(at: Duration, s: ShellStamps, took: Duration) -> Split {
    let us = Duration::from_micros;
    let (read, handled, answered, sent) = (us(s[0]), us(s[1]), us(s[2]), us(s[3]));
    let (app, made) = if s[2] > 0 { (ms(answered.saturating_sub(handled)), answered.max(handled)) } else { (0.0, handled) };
    [ms(read.saturating_sub(at)), ms(handled.saturating_sub(read)), app, ms(sent.saturating_sub(made)), ms(took.saturating_sub(sent)), 0.0]
}

/// The parts of `show`, in order: the frame read and drawn; what came
/// between that and its hand-over (the looks, a transition's set-up and
/// step, the GPU's composition and drawing of the screen picture); in the
/// hand-over, the wait for the page flip asked before (or, where flips do
/// not wait for a vertical blank, the rest of a period); the hand-over's
/// own work (the picture compared and copied into the scan-out buffer, or
/// the GPU's buffer swap); the page-flip ioctl; the flip asked for until
/// it completed (the vertical blank it was shown at, headless or drawn in
/// place nothing).
pub const SHOW_PARTS: [&str; 6] = ["draw", "compose", "wait", "copy", "submit", "flip"];

/// An input's `show` in its parts (SHOW_PARTS), ms.
type ShowSplit = [f32; 6];

/// The parts of every frame's hand-over to the panel (kms::HandOver), in
/// order: the wait for the page flip before or the timer; the GPU path's
/// wait for the GPU to finish the frame before (which its buffer swap
/// would wait for), its swap, taking the buffer swapped and making it a
/// framebuffer; the copy into the scan-out buffer (the CPU path's, the
/// GPU path's rest); the page-flip ioctl (a mode set where it sets).
pub const HAND_PARTS: [&str; 6] = ["wait", "gpu", "swap", "buffer", "copy", "submit"];

/// A hand-over is slow over this, its waits left out: the log says so.
pub const SLOW_HAND_MS: f32 = 50.0;
/// The slow hand-overs the log tells of one by one.
const SLOW_TOLD: u64 = 20;

/// A frame's way to the panel, CLOCK_MONOTONIC: drawn, handed over from,
/// the waits and the page-flip ioctl inside the hand-over, its end.
#[derive(Clone, Copy, Debug, Default, PartialEq)]
pub struct Hand {
    pub drawn: Duration,
    pub from: Duration,
    pub wait: Duration,
    pub submit: Duration,
    pub until: Duration,
}

/// A page flip besides its completion, CLOCK_MONOTONIC: when its ioctl
/// returned and what that took, when its event was read where the
/// renderer was waiting for it as it came (none where read at a poll or
/// found waiting by the next frame: it held nothing up); whether the
/// completion's time is the kernel's (else when read).
#[derive(Clone, Copy, Debug, Default, PartialEq)]
pub struct FlipTimes {
    pub asked: Duration,
    pub submit: Duration,
    pub read: Option<Duration>,
    pub kernel: bool,
}

/// An Instant as CLOCK_MONOTONIC (Rust's Instant is that clock on Linux,
/// but does not say its value).
pub fn mono_of(t: std::time::Instant) -> Duration {
    mono().saturating_sub(t.elapsed())
}

/// The show of a frame taken at `took` and on the panel at t, in its
/// parts; with no hand-over (headless) all of it drawing. The parts add
/// up to the whole.
fn show_split(took: Duration, h: Option<Hand>, t: Duration) -> ShowSplit {
    let t = t.max(took);
    let Some(h) = h else { return [ms(t - took), 0.0, 0.0, 0.0, 0.0, 0.0] };
    let drawn = h.drawn.clamp(took, t);
    let from = h.from.clamp(drawn, t);
    let until = h.until.clamp(from, t);
    let wait = h.wait.min(until - from);
    let submit = h.submit.min(until - from - wait);
    [ms(drawn - took), ms(from - drawn), ms(wait), ms(until - from - wait - submit), ms(submit), ms(t - until)]
}

/// What a frame named: an input (its kind, its time, and with the Shell's
/// stamps its parts so far and when its frame was taken) or its answer
/// (the same, up to the app's page), an app's start (its id, when its
/// process was spawned), or a surface's frame (its name, its number) whose
/// writer waits for it to be on the panel.
#[derive(Clone, Debug)]
enum What {
    Input(Kind, Duration, Option<(Split, Duration)>),
    Answer(Kind, Duration, Option<(Split, Duration)>),
    Start(String, Duration),
    Surface(String, u32),
}

/// Where the frame just presented is: the page flip asked for it (its
/// number, kms::Display::flips_asked), on the panel already (drawn in
/// place, or headless: drawn), nowhere new (the panel showed it already,
/// or is off).
#[derive(Clone, Copy, Debug, PartialEq)]
pub enum Photon {
    Flip(u64),
    At(Duration),
    Unchanged,
}

pub struct Perf {
    inputs: &'static Inputs,
    /// Named by the frame being drawn, until it is presented.
    named: Vec<What>,
    /// The way of the frame being drawn to the panel, once handed over.
    hand: Option<Hand>,
    /// Presented, until their flip completes.
    flipping: VecDeque<(u64, What, Option<Hand>)>,
    /// Inputs a frame named lately (PENDING_AGE, SHOWN at most), for a
    /// later frame to name as answered.
    shown_inputs: VecDeque<Pending>,
    key: Ring,
    repeat: Ring,
    touch: Ring,
    /// Keys typed into a live field to the app's page on the panel.
    answer: Ring,
    draw: Ring,
    present: Ring,
    frame: Ring,
    interval: Ring,
    late: u64,
    dropped: u64,
    /// Frames drawn that changed nothing on the panel.
    idle: u64,
    /// Inputs named by a frame that changed nothing on the panel.
    unchanged: u64,
    /// Inputs whose flip was given up (its completion never seen).
    lost: u64,
    starts: VecDeque<(String, f32)>,
    /// Starts shown since the Shell was last told (`take_shown`).
    shown: Vec<(String, f32)>,
    /// Surfaces' frames on the panel since the Shell was last told
    /// (`take_presented`).
    presented: Vec<(String, u32)>,
    drawn: Option<Duration>,
    /// The flips asked for by a frame of a motion that showed one before
    /// it, with the scene it was handed over in: the interval since that
    /// one's is a frame of the motion.
    cont: VecDeque<(u64, Option<usize>)>,
    /// Whether the frame handed over last asked for a flip.
    put_last: bool,
    scenes: Vec<Scene>,
    scene: Option<usize>,
    last_flip: Option<(u64, Duration)>,
    /// Keys' and touches' parts (STAGES), and their shows' (SHOW_PARTS).
    stages: [[Ring; 6]; 2],
    show_parts: [[Ring; 6]; 2],
    /// Of the inputs slower than the gate: how many had most of their
    /// time in each part, of those most in show how many had most of that
    /// in each of its parts, and the slowest SLOWEST of them.
    slow_by: [u64; 6],
    slow_show_by: [u64; 6],
    slowest: Vec<(f32, Kind, Split, ShowSplit)>,
    /// The panel's page flips: asked for to completed, their ioctls, their
    /// events read after their time; how many had the kernel's time;
    /// whether they count vertical blanks.
    flip_ms: Ring,
    ioctl_ms: Ring,
    read_ms: Ring,
    flips_kernel: u64,
    blanks: Option<bool>,
    /// PHONE_PAINT_INPUTS: each input shown, a JSON line.
    log: Option<std::fs::File>,
    /// The transitions shown lately (CLOCK_MONOTONIC: from, until; until
    /// None while one runs), and the keys made during one.
    moving: VecDeque<(Duration, Option<Duration>)>,
    key_moving: Ring,
    /// Every frame's hand-over: its time with the waits left out, its
    /// parts (HAND_PARTS), how many were slow and the slowest SLOWEST
    /// (when, CLOCK_MONOTONIC; the time; the parts).
    hand_ms: Ring,
    hand_parts: [Ring; 6],
    hand_slow: u64,
    hand_slowest: Vec<(Duration, f32, [f32; 6])>,
}

const STARTS: usize = 64;
const MOVING: usize = 64;
const SLOWEST: usize = 10;
const SHOWN: usize = 256;

impl Perf {
    pub fn new(inputs: &'static Inputs) -> Perf {
        Perf {
            inputs,
            named: Vec::new(),
            hand: None,
            flipping: VecDeque::new(),
            shown_inputs: VecDeque::new(),
            key: Ring::default(),
            repeat: Ring::default(),
            touch: Ring::default(),
            answer: Ring::default(),
            draw: Ring::default(),
            present: Ring::default(),
            frame: Ring::default(),
            interval: Ring::default(),
            late: 0,
            dropped: 0,
            idle: 0,
            unchanged: 0,
            lost: 0,
            starts: VecDeque::new(),
            shown: Vec::new(),
            presented: Vec::new(),
            drawn: None,
            cont: VecDeque::new(),
            put_last: false,
            scenes: Vec::new(),
            scene: None,
            last_flip: None,
            stages: Default::default(),
            show_parts: Default::default(),
            slow_by: [0; 6],
            slow_show_by: [0; 6],
            slowest: Vec::new(),
            flip_ms: Ring::default(),
            ioctl_ms: Ring::default(),
            read_ms: Ring::default(),
            flips_kernel: 0,
            blanks: None,
            log: None,
            moving: VecDeque::new(),
            key_moving: Ring::default(),
            hand_ms: Ring::default(),
            hand_parts: Default::default(),
            hand_slow: 0,
            hand_slowest: Vec::new(),
        }
    }

    /// A frame handed over at `at` (CLOCK_MONOTONIC), its hand-over in its
    /// parts (HAND_PARTS, ms). A slow one (SLOW_HAND_MS, the waits left
    /// out) is counted and kept with the slowest; returns the line the log
    /// tells it in, for the first SLOW_TOLD of them (and one saying the
    /// rest are counted only).
    pub fn hand_over(&mut self, at: Duration, parts: [f32; 6]) -> Option<String> {
        let ms: f32 = parts[1..].iter().sum();
        self.hand_ms.push(ms);
        for (r, v) in self.hand_parts.iter_mut().zip(parts) {
            r.push(v);
        }
        if ms <= SLOW_HAND_MS {
            return None;
        }
        self.hand_slow += 1;
        self.hand_slowest.push((at, ms, parts));
        self.hand_slowest.sort_by(|a, b| b.1.total_cmp(&a.1));
        self.hand_slowest.truncate(SLOWEST);
        let named = HAND_PARTS.iter().zip(parts).map(|(n, v)| format!("{n} {v:.1}")).collect::<Vec<_>>().join(", ");
        let line = format!("a hand-over took {ms:.1} ms, its waits left out ({named} ms), at {:.1} ms", at.as_secs_f64() * 1000.0);
        match self.hand_slow {
            n if n < SLOW_TOLD => Some(line),
            SLOW_TOLD => Some(format!("{line}; further slow hand-overs are only counted (paint-stats.json's hand_over)")),
            _ => None,
        }
    }

    /// Each input shown also goes to f: its kind, its time and its parts
    /// (STAGES, its show's SHOW_PARTS), ms, when it was made (`at`, ms of
    /// CLOCK_MONOTONIC) and for a key made during a transition `moving`, a
    /// JSON line each.
    pub fn log_to(&mut self, f: std::fs::File) {
        self.log = Some(f);
    }

    /// A transition started (on) or ended at now.
    pub fn moving(&mut self, on: bool, now: Duration) {
        let running = self.moving.back().is_some_and(|(_, until)| until.is_none());
        if on && !running {
            if self.moving.len() == MOVING {
                self.moving.pop_front();
            }
            self.moving.push_back((now, None));
        } else if !on && running {
            if let Some(last) = self.moving.back_mut() {
                last.1 = Some(now);
            }
        }
    }

    fn during_transition(&self, at: Duration) -> bool {
        self.moving.iter().any(|&(from, until)| at >= from && until.is_none_or(|u| at < u))
    }

    /// A frame (or a transition's step) drawn in d; one drawn before it
    /// and never handed over changed nothing.
    pub fn drew(&mut self, d: Duration) {
        if self.drawn.replace(d).is_some() {
            self.idle += 1;
        }
    }

    /// The frame drawn last handed over to the panel in d (the waits for
    /// the flip before, or a period, left out); cont: it follows one
    /// shown in the same motion; flip: the flip asked for it.
    pub fn handed(&mut self, d: Duration, cont: bool, flip: Option<u64>) {
        let draw = self.drawn.take().unwrap_or_default();
        self.draw.push(ms(draw));
        self.present.push(ms(d));
        self.frame.push(ms(draw + d));
        if let Some(s) = self.scene.and_then(|i| self.scenes.get_mut(i)) {
            s.frame.push(ms(draw + d));
        }
        // After one that put nothing on the panel the flip before is not
        // this motion's.
        let after_flip = std::mem::replace(&mut self.put_last, flip.is_some());
        if let (true, true, Some(f)) = (cont, after_flip, flip) {
            if self.cont.len() == 64 {
                self.cont.pop_front();
            }
            self.cont.push_back((f, self.scene));
        }
    }

    /// The frames handed over from now on are the scene name's (play.rs);
    /// "" ends the one running.
    pub fn scene(&mut self, name: &str) {
        self.scene = (!name.is_empty()).then(|| {
            self.scenes.iter().position(|s| s.name == name).unwrap_or_else(|| {
                self.scenes.push(Scene { name: name.to_string(), frame: Ring::default(), interval: Ring::default(), late: 0, dropped: 0 });
                self.scenes.len() - 1
            })
        });
    }

    /// A frame came naming inputs (ids, with the Shell's stamps of those
    /// it gave) and maybe an app's first page (its id, its start); now is
    /// when it arrived.
    pub fn named(&mut self, ids: &[u64], stamps: &[(u64, ShellStamps)], start: Option<(String, Duration)>, now: Duration) {
        self.hand = None;
        self.shown_inputs.retain(|p| now.saturating_sub(p.stamp.at) <= PENDING_AGE);
        for p in self.inputs.take(ids, now) {
            let parts = stamps.iter().find(|(id, _)| *id == p.id).map(|(_, s)| (split(p.stamp.at, *s, now), now));
            self.named.push(What::Input(p.kind, p.stamp.at, parts));
            if self.shown_inputs.len() == SHOWN {
                self.shown_inputs.pop_front();
            }
            self.shown_inputs.push_back(p);
        }
        if let Some((app, at)) = start {
            self.named.push(What::Start(app, at));
        }
    }

    /// The frame named inputs a frame named before as answered (`ans`, with
    /// the Shell's stamps up to the app's page): a key typed into a live
    /// field, the page its app answered with; called after `named`. Each
    /// is answered once.
    pub fn answered(&mut self, ids: &[u64], stamps: &[(u64, ShellStamps)], now: Duration) {
        for &id in ids {
            let Some(p) = self.shown_inputs.iter().position(|p| p.id == id).and_then(|i| self.shown_inputs.remove(i)) else { continue };
            let parts = stamps.iter().find(|(s, _)| *s == id).map(|(_, s)| (split(p.stamp.at, *s, now), now));
            self.named.push(What::Answer(p.kind, p.stamp.at, parts));
        }
    }

    /// The frame named surfaces' frames (`present`: a web page's, which
    /// WebKit draws the next of only once it is on the panel); called after
    /// `named`.
    pub fn present(&mut self, frames: Vec<(String, u32)>) {
        self.named.extend(frames.into_iter().map(|(s, seq)| What::Surface(s, seq)));
    }

    /// Whether a frame named inputs, a start or surfaces' frames not
    /// presented yet.
    pub fn naming(&self) -> bool {
        !self.named.is_empty()
    }

    /// Whether a flip is awaited to show a named input, start or surface's
    /// frame.
    pub fn awaiting(&self) -> bool {
        !self.flipping.is_empty()
    }

    /// The panel went off: the flips awaited are not waited for; the
    /// inputs they were to show are lost, the surfaces' frames shown as
    /// much as they will be.
    pub fn unseen(&mut self) {
        for (_, w, _) in self.flipping.drain(..) {
            match w {
                What::Input(..) => self.lost += 1,
                What::Surface(s, seq) => self.presented.push((s, seq)),
                What::Answer(..) | What::Start(..) => {}
            }
        }
    }

    /// The frame drawn last was handed over, its way to the panel h.
    pub fn hand(&mut self, h: Hand) {
        self.hand = Some(h);
    }

    /// The frame naming them was presented.
    pub fn photon(&mut self, p: Photon) {
        let hand = self.hand.take();
        for w in std::mem::take(&mut self.named) {
            match p {
                Photon::Flip(n) => self.flipping.push_back((n, w, hand)),
                Photon::At(t) => self.reached(w, t, hand),
                Photon::Unchanged => match w {
                    What::Input(..) => self.unchanged += 1,
                    What::Surface(s, seq) => self.presented.push((s, seq)),
                    What::Answer(..) | What::Start(..) => {}
                },
            }
        }
    }

    /// Page flip n completed at t, the panel at a period's rate. A
    /// surface's frame of a flip given up on is on the panel with n's.
    pub fn flipped(&mut self, n: u64, t: Duration, period: Duration) {
        while self.flipping.front().is_some_and(|(f, ..)| *f <= n) {
            let Some((f, w, hand)) = self.flipping.pop_front() else { break };
            match w {
                w if f == n => self.reached(w, t, hand),
                What::Input(..) => self.lost += 1,
                What::Surface(s, seq) => self.presented.push((s, seq)),
                What::Answer(..) | What::Start(..) => {}
            }
        }
        let cont = self.cont.iter().find(|(f, _)| *f == n).map(|&(_, s)| s);
        if let (Some((l, lt)), Some(scene)) = (self.last_flip, cont) {
            if l + 1 == n {
                let gap = t.saturating_sub(lt);
                let dropped = (gap > period * 3 / 2 && !period.is_zero()).then(|| (gap.as_secs_f64() / period.as_secs_f64()).round().max(1.0) as u64 - 1);
                let s = scene.and_then(|i| self.scenes.get_mut(i));
                for (interval, late, drops) in [Some((&mut self.interval, &mut self.late, &mut self.dropped)), s.map(|s| (&mut s.interval, &mut s.late, &mut s.dropped))].into_iter().flatten() {
                    interval.push(ms(gap));
                    if let Some(d) = dropped {
                        *late += 1;
                        *drops += d;
                    }
                }
            }
        }
        self.cont.retain(|&(f, _)| f > n);
        self.last_flip = Some((n, t));
    }

    /// A page flip that completed at t, besides: its ioctl, its event's
    /// reading; blanks: whether the panel's flips count vertical blanks.
    pub fn flip_times(&mut self, t: Duration, f: FlipTimes, blanks: bool) {
        self.flip_ms.push(ms(t.saturating_sub(f.asked)));
        self.ioctl_ms.push(ms(f.submit));
        if let Some(r) = f.read {
            self.read_ms.push(ms(r.saturating_sub(t)));
        }
        self.flips_kernel += u64::from(f.kernel);
        self.blanks = Some(blanks);
    }

    fn reached(&mut self, w: What, t: Duration, hand: Option<Hand>) {
        match w {
            What::Input(kind, at, parts) => {
                let d = ms(t.saturating_sub(at));
                let moving = kind == Kind::Key && self.during_transition(at);
                if moving {
                    self.key_moving.push(d);
                }
                match kind {
                    Kind::Key => self.key.push(d),
                    Kind::Repeat => self.repeat.push(d),
                    Kind::Touch => self.touch.push(d),
                }
                let sp = parts.map(|(mut sp, took)| {
                    sp[5] = ms(t.saturating_sub(took));
                    (sp, show_split(took, hand, t))
                });
                if let Some((sp, show)) = sp {
                    self.parts(kind, d, sp, show);
                }
                self.log_input(kind, d, sp, at, moving, false);
            }
            What::Answer(kind, at, parts) => {
                let d = ms(t.saturating_sub(at));
                self.answer.push(d);
                let sp = parts.map(|(mut sp, took)| {
                    sp[5] = ms(t.saturating_sub(took));
                    (sp, show_split(took, hand, t))
                });
                self.log_input(kind, d, sp, at, false, true);
            }
            What::Start(app, at) => {
                let d = ms(t.saturating_sub(at));
                if self.starts.len() == STARTS {
                    self.starts.pop_front();
                }
                self.starts.push_back((app.clone(), d));
                self.shown.push((app, d));
            }
            What::Surface(s, seq) => self.presented.push((s, seq)),
        }
    }

    /// An input of d ms in its parts sp, its show in its parts: into the
    /// parts' rings, and when slower than the gate, into the count of the
    /// part that took most (and when that is show, of its part that did).
    fn parts(&mut self, kind: Kind, d: f32, sp: Split, show: ShowSplit) {
        let k = match kind {
            Kind::Key => 0,
            Kind::Touch => 1,
            Kind::Repeat => return,
        };
        for (r, v) in self.stages[k].iter_mut().zip(sp) {
            r.push(v);
        }
        for (r, v) in self.show_parts[k].iter_mut().zip(show) {
            r.push(v);
        }
        if f64::from(d) <= GATE_INPUT_MS {
            return;
        }
        let most = |v: &[f32; 6]| (0..v.len()).max_by(|&a, &b| v[a].total_cmp(&v[b])).unwrap_or(0);
        let m = most(&sp);
        self.slow_by[m] += 1;
        if STAGES[m] == "show" {
            self.slow_show_by[most(&show)] += 1;
        }
        self.slowest.push((d, kind, sp, show));
        self.slowest.sort_by(|a, b| b.0.total_cmp(&a.0));
        self.slowest.truncate(SLOWEST);
    }

    /// The log's line of an input made at `at` (CLOCK_MONOTONIC), a key
    /// made during a transition if moving, with the scene it was shown in;
    /// of its answer, a line of its own with its time as `answer`, not as
    /// `ms` (key-to-photon is the first line's).
    fn log_input(&mut self, kind: Kind, d: f32, sp: Option<(Split, ShowSplit)>, at: Duration, moving: bool, answer: bool) {
        let Some(f) = self.log.as_mut() else { return };
        let mut v = input_json(kind, d, sp);
        if let (true, Some(o)) = (answer, v.as_object_mut()) {
            let ms = o.remove("ms").unwrap_or_default();
            o.insert("answer".into(), ms);
        }
        v["at"] = ((at.as_secs_f64() * 10_000.0).round() / 10.0).into();
        if moving {
            v["moving"] = true.into();
        }
        if let Some(s) = self.scene.and_then(|i| self.scenes.get(i)) {
            v["scene"] = s.name.clone().into();
        }
        let _ = writeln!(f, "{v}");
    }

    /// The starts shown since the last call: the Shell logs them.
    pub fn take_shown(&mut self) -> Vec<(String, f32)> {
        std::mem::take(&mut self.shown)
    }

    /// The surfaces' frames on the panel since the last call: the Shell
    /// tells their writers.
    pub fn take_presented(&mut self) -> Vec<(String, u32)> {
        std::mem::take(&mut self.presented)
    }

    /// Everything measured so far, with the gate's verdict; about is what
    /// the caller adds (the panel, the size, the GPU path).
    pub fn summary(&self, about: serde_json::Value) -> serde_json::Value {
        let n = |i: usize| self.inputs.sources[i].load(Ordering::Relaxed);
        let mut s = serde_json::json!({
            "frames": {"frame_ms": self.frame.json(), "draw_ms": self.draw.json(), "present_ms": self.present.json(), "idle": self.idle},
            "motion": {"interval_ms": self.interval.json(), "late": self.late, "dropped": self.dropped},
            "key": self.key.json(),
            "key_in_transition": self.key_moving.json(),
            "answer": self.answer.json(),
            "touch": self.touch.json(),
            "repeat": self.repeat.json(),
            "inputs": {"kernel": n(0), "read": n(1), "play": n(2), "unanswered": self.inputs.unanswered.load(Ordering::Relaxed), "unchanged": self.unchanged, "lost": self.lost},
            "start": self.starts.iter().map(|(a, d)| serde_json::json!({"app": a, "ms": (f64::from(*d) * 10.0).round() / 10.0})).collect::<Vec<_>>(),
        });
        let rings = |names: &[&str; 6], v: &[Ring; 6]| serde_json::Value::Object(names.iter().zip(v).map(|(n, ring)| (n.to_string(), ring.json())).collect());
        let counts = |names: &[&str; 6], v: [u64; 6]| serde_json::Value::Object(names.iter().zip(v).map(|(n, c)| (n.to_string(), c.into())).collect());
        s["stages"] = serde_json::json!({"key": rings(&STAGES, &self.stages[0]), "touch": rings(&STAGES, &self.stages[1])});
        s["show_parts"] = serde_json::json!({"key": rings(&SHOW_PARTS, &self.show_parts[0]), "touch": rings(&SHOW_PARTS, &self.show_parts[1])});
        s["slow"] = serde_json::json!({
            "by": counts(&STAGES, self.slow_by),
            "show_by": counts(&SHOW_PARTS, self.slow_show_by),
            "slowest": self.slowest.iter().map(|&(d, kind, sp, show)| input_json(kind, d, Some((sp, show)))).collect::<Vec<_>>(),
        });
        if self.flip_ms.n > 0 {
            s["flips"] = serde_json::json!({"flip_ms": self.flip_ms.json(), "ioctl_ms": self.ioctl_ms.json(), "read_ms": self.read_ms.json(), "kernel_time": self.flips_kernel, "vblank": self.blanks});
        }
        if self.hand_ms.n > 0 {
            s["hand_over"] = serde_json::json!({
                "ms": self.hand_ms.json(),
                "parts": rings(&HAND_PARTS, &self.hand_parts),
                "slow": self.hand_slow,
                "slowest": self.hand_slowest.iter().map(|(at, ms, parts)| {
                    let mut v = hand_json(*ms, parts);
                    v["at"] = ((at.as_secs_f64() * 10_000.0).round() / 10.0).into();
                    v
                }).collect::<Vec<_>>(),
            });
        }
        if !self.scenes.is_empty() {
            let budget = self.scene_budget();
            s["scenes"] = self
                .scenes
                .iter()
                .map(|sc| {
                    let mut v = serde_json::json!({"name": sc.name, "frame_ms": sc.frame.json(), "interval_ms": sc.interval.json(), "late": sc.late, "dropped": sc.dropped, "over": sc.frame.over(budget), "budget_ms": (f64::from(budget) * 100.0).round() / 100.0});
                    v["frames"] = sc.frame.v.len().into();
                    v
                })
                .collect();
        }
        if let (Some(o), serde_json::Value::Object(a)) = (s.as_object_mut(), about) {
            o.extend(a);
        }
        s["gate"] = gate(&s);
        s
    }

    /// A scene's frame is over budget past SCENE_OVER times the run's own
    /// median frame, and never under a period of 60 Hz.
    fn scene_budget(&self) -> f32 {
        (self.frame.q(0.5) * SCENE_OVER as f32).max(GATE_FRAME_MS as f32)
    }
}

/// The CPU the renderer used, all its threads (the GPU driver's too), as
/// the energy of a run against another (42-gpu-rendering.md §11): the
/// summary's cpu_time is what it used since this mark.
pub struct Cpu {
    at: std::time::Instant,
    user: Duration,
    sys: Duration,
}

impl Cpu {
    pub fn now() -> Cpu {
        // SAFETY: getrusage only fills in the struct it is given.
        let mut u: libc::rusage = unsafe { std::mem::zeroed() };
        unsafe { libc::getrusage(libc::RUSAGE_SELF, &mut u) };
        let d = |t: libc::timeval| Duration::from_secs(t.tv_sec as u64) + Duration::from_micros(t.tv_usec as u64);
        Cpu { at: std::time::Instant::now(), user: d(u.ru_utime), sys: d(u.ru_stime) }
    }

    /// Since this mark: seconds of CPU (user and system), of the clock,
    /// and the share of one core.
    pub fn since(&self) -> serde_json::Value {
        let now = Cpu::now();
        let r = |v: f64| (v * 1000.0).round() / 1000.0;
        let (user, sys) = (now.user.saturating_sub(self.user).as_secs_f64(), now.sys.saturating_sub(self.sys).as_secs_f64());
        let wall = now.at.duration_since(self.at).as_secs_f64();
        serde_json::json!({"s": r(user + sys), "user_s": r(user), "sys_s": r(sys), "wall_s": r(wall), "share": if wall > 0.0 { r((user + sys) / wall) } else { 0.0 }})
    }
}

/// The summary's gpu_time: what the kernel counts of the renderer's GPU
/// use (its DRM files' fdinfo: each engine's busy ns and cycles, summed
/// over its clients) as the Shell read it for this summary, its "stats"
/// (the renderer cannot read its own /proc in its sandbox), against the
/// summary's wall clock: the seconds busy, each engine's, and the share
/// of the time. The kernel counts from when the card was opened, before
/// cpu_time's mark: the GPU's start-up is in it.
pub fn gpu_time(kernel: &serde_json::Value, wall_s: f64) -> serde_json::Value {
    let r = |v: f64| (v * 1000.0).round() / 1000.0;
    let engines: serde_json::Map<String, serde_json::Value> = kernel["engines"].as_object().into_iter().flatten().map(|(n, ns)| (n.clone(), r(ns.as_f64().unwrap_or(0.0) / 1e9).into())).collect();
    let s: f64 = kernel["engines"].as_object().into_iter().flatten().filter_map(|(_, ns)| ns.as_f64()).sum::<f64>() / 1e9;
    let mut v = serde_json::json!({"s": r(s), "wall_s": r(wall_s), "share": if wall_s > 0.0 { r(s / wall_s) } else { 0.0 }, "engines": engines, "drivers": kernel["drivers"], "clients": kernel["clients"]});
    if kernel["cycles"].as_object().is_some_and(|c| !c.is_empty()) {
        v["cycles"] = kernel["cycles"].clone();
    }
    v
}

/// A hand-over of ms (waits left out) in its parts (HAND_PARTS), ms.
fn hand_json(ms: f32, parts: &[f32; 6]) -> serde_json::Value {
    let r = |v: f32| (f64::from(v) * 10.0).round() / 10.0;
    let mut v = serde_json::json!({"ms": r(ms)});
    for (n, x) in HAND_PARTS.iter().zip(parts) {
        v[*n] = r(*x).into();
    }
    v
}

/// An input of d ms as the log and the slowest list have it: its kind,
/// its time, its parts (STAGES) and its show's (`show_parts`).
fn input_json(kind: Kind, d: f32, sp: Option<(Split, ShowSplit)>) -> serde_json::Value {
    let r = |v: f32| (f64::from(v) * 10.0).round() / 10.0;
    let mut v = serde_json::json!({"kind": format!("{kind:?}").to_lowercase(), "ms": r(d)});
    if let Some((sp, show)) = sp {
        for (n, x) in STAGES.iter().zip(sp) {
            v[*n] = r(x).into();
        }
        v["show_parts"] = SHOW_PARTS.iter().zip(show).map(|(n, x)| (n.to_string(), r(x).into())).collect::<serde_json::Map<_, _>>().into();
    }
    v
}

/// The gate (39-oneplus-6t.md §8.1): p95 frame time, p95 key- and
/// touch-to-photon, each app's start to its first page shown.
pub const GATE_FRAME_MS: f64 = 16.7;
pub const GATE_INPUT_MS: f64 = 50.0;
pub const GATE_START_MS: f64 = 300.0;

/// A scene (play.rs) fails with more than SCENE_OVER_SHARE of its frames
/// over budget (Perf::scene_budget), and at least SCENE_OVER_MIN of them.
pub const SCENE_OVER: f64 = 3.0;
pub const SCENE_OVER_SHARE: f64 = 0.05;
pub const SCENE_OVER_MIN: u64 = 2;

/// The gate's checks on a summary and its verdict: "pass", "fail", or
/// "incomplete" when a check has no samples.
pub fn gate(s: &serde_json::Value) -> serde_json::Value {
    let starts: Vec<(f64, String)> = s["start"].as_array().into_iter().flatten().filter_map(|v| Some((v["ms"].as_f64()?, v["app"].as_str().unwrap_or_default().to_string()))).collect();
    let worst = starts.iter().max_by(|a, b| a.0.total_cmp(&b.0)).cloned();
    let checks = [
        ("frame p95", s["frames"]["frame_ms"]["n"].as_u64().unwrap_or(0), s["frames"]["frame_ms"]["p95"].as_f64(), GATE_FRAME_MS, String::new()),
        ("key p95", s["key"]["n"].as_u64().unwrap_or(0), s["key"]["p95"].as_f64(), GATE_INPUT_MS, String::new()),
        ("touch p95", s["touch"]["n"].as_u64().unwrap_or(0), s["touch"]["p95"].as_f64(), GATE_INPUT_MS, String::new()),
        ("start max", starts.len() as u64, worst.as_ref().map(|w| w.0), GATE_START_MS, worst.map(|w| w.1).unwrap_or_default()),
    ];
    let mut verdict = "pass";
    let mut list: Vec<serde_json::Value> = checks
        .into_iter()
        .map(|(what, n, v, limit, app)| {
            let state = match v {
                _ if n == 0 => "none",
                Some(v) if v <= limit => "pass",
                _ => "fail",
            };
            verdict = match (verdict, state) {
                ("fail", _) | (_, "fail") => "fail",
                (_, "none") => "incomplete",
                (v, _) => v,
            };
            let mut c = serde_json::json!({"what": what, "n": n, "ms": v.unwrap_or(0.0), "limit": limit, "state": state});
            if !app.is_empty() {
                c["app"] = app.into();
            }
            c
        })
        .collect();
    for sc in s["scenes"].as_array().into_iter().flatten() {
        let (n, over) = (sc["frames"].as_u64().unwrap_or(0), sc["over"].as_u64().unwrap_or(0));
        let allowed = ((n as f64 * SCENE_OVER_SHARE).floor() as u64).max(SCENE_OVER_MIN - 1);
        let state = match n {
            0 => "none",
            _ if over <= allowed => "pass",
            _ => "fail",
        };
        verdict = match (verdict, state) {
            ("fail", _) | (_, "fail") => "fail",
            (_, "none") => "incomplete",
            (v, _) => v,
        };
        list.push(serde_json::json!({"what": format!("scene {}", sc["name"].as_str().unwrap_or("?")), "n": n, "over": over, "allowed": allowed, "budget_ms": sc["budget_ms"], "state": state}));
    }
    serde_json::json!({"verdict": verdict, "checks": list})
}

/// The file the summaries go to (hello's `stats`), opened before the
/// sandbox; each summary replaces the one before.
pub struct Out(Option<std::fs::File>);

impl Out {
    pub fn open(path: Option<&str>) -> Out {
        Out(path.filter(|p| !p.is_empty()).and_then(|p| {
            if let Some(dir) = std::path::Path::new(p).parent() {
                let _ = std::fs::create_dir_all(dir);
            }
            std::fs::OpenOptions::new().create(true).write(true).truncate(true).open(p).map_err(|e| eprintln!("phone-paint: stats: {p}: {e}")).ok()
        }))
    }

    pub fn write(&mut self, s: &serde_json::Value) {
        let Some(f) = self.0.as_mut() else { return };
        let text = format!("{s:#}\n");
        let res = f.set_len(0).and_then(|_| f.rewind()).and_then(|_| f.write_all(text.as_bytes()));
        if let Err(e) = res {
            eprintln!("phone-paint: stats: {e}");
        }
    }
}

/// One line for the log at the end.
pub fn line(s: &serde_json::Value) -> String {
    let q = |v: &serde_json::Value| format!("n {} p50 {} p95 {} p99 {}", v["n"], v["p50"], v["p95"], v["p99"]);
    let answer = if s["answer"]["n"].as_u64().unwrap_or(0) > 0 { format!("; live fields' answers {} ms", q(&s["answer"])) } else { String::new() };
    format!(
        "frames {} ms; key-to-photon {} ms{answer}; touch-to-photon {} ms; {} late frames ({} dropped) in motion; gate: {}",
        q(&s["frames"]["frame_ms"]),
        q(&s["key"]),
        q(&s["touch"]),
        s["motion"]["late"],
        s["motion"]["dropped"],
        s["gate"]["verdict"].as_str().unwrap_or("?"),
    )
}

/// phone-paint --stats FILE...: the summaries as one table, a row each
/// (named after its file), with the gate's verdict; Err when one cannot
/// be read. Ok(true) when every run passed.
pub fn table(paths: &[String], out: &mut impl Write) -> Result<bool, String> {
    let mut rows = Vec::new();
    for p in paths {
        let text = std::fs::read_to_string(p).map_err(|e| format!("{p}: {e}"))?;
        let s: serde_json::Value = serde_json::from_str(&text).map_err(|e| format!("{p}: {e}"))?;
        let name = std::path::Path::new(p).file_stem().map_or(p.clone(), |n| n.to_string_lossy().into_owned());
        rows.push((name, s));
    }
    let w = rows.iter().map(|(n, _)| n.len()).max().unwrap_or(3).max(3);
    let drawn = |s: &serde_json::Value| format!("{} {}x{}", s["gpu"].as_str().unwrap_or("?"), s["size"][0], s["size"][1]);
    let dw = rows.iter().map(|(_, s)| drawn(s).len()).max().unwrap_or(5).max(5);
    let mut all = true;
    let _ = writeln!(out, "gate: frame p95 <= {GATE_FRAME_MS} ms, key and touch p95 <= {GATE_INPUT_MS} ms, app start <= {GATE_START_MS} ms (ms: p50/p95/p99)");
    let _ = writeln!(out, "{:<w$}  {:<dw$}  {:>6} {:>17} {:>9} {:>5} {:>17} {:>5} {:>17} {:>9}  gate", "run", "drawn", "frames", "frame ms", "late/drop", "keys", "key ms", "touch", "touch ms", "start ms");
    for (name, s) in &rows {
        let q = |v: &serde_json::Value| if v["n"].as_u64().unwrap_or(0) == 0 { "-".to_string() } else { format!("{:.1}/{:.1}/{:.1}", v["p50"].as_f64().unwrap_or(0.0), v["p95"].as_f64().unwrap_or(0.0), v["p99"].as_f64().unwrap_or(0.0)) };
        let start = s["start"].as_array().into_iter().flatten().filter_map(|v| v["ms"].as_f64()).fold(None, |m: Option<f64>, v| Some(m.map_or(v, |m| m.max(v))));
        // A run whose playback did not get to its end is not the sequence.
        let played = s["play"].is_null() || s["play"]["state"] == "done";
        let verdict = if played { s["gate"]["verdict"].as_str().unwrap_or("?") } else { "fail" };
        all &= verdict == "pass";
        let _ = writeln!(
            out,
            "{:<w$}  {:<dw$}  {:>6} {:>17} {:>9} {:>5} {:>17} {:>5} {:>17} {:>9}  {}",
            name,
            drawn(s),
            s["frames"]["frame_ms"]["n"],
            q(&s["frames"]["frame_ms"]),
            format!("{}/{}", s["motion"]["late"], s["motion"]["dropped"]),
            s["key"]["n"],
            q(&s["key"]),
            s["touch"]["n"],
            q(&s["touch"]),
            start.map_or("-".to_string(), |v| format!("{v:.0}")),
            verdict.to_uppercase(),
        );
    }
    for (name, s) in &rows {
        for c in s["gate"]["checks"].as_array().into_iter().flatten().filter(|c| c["state"] != "pass") {
            let app = c["app"].as_str().map_or(String::new(), |a| format!(" ({a})"));
            let what = c["what"].as_str().unwrap_or("?");
            match c["state"].as_str() {
                Some("fail") if c["over"].is_u64() => _ = writeln!(out, "{name}: {what}: {} of {} frames over {} ms > {}", c["over"], c["n"], c["budget_ms"], c["allowed"]),
                Some("fail") => _ = writeln!(out, "{name}: {what} {} ms{app} > {} ms", c["ms"], c["limit"]),
                _ => _ = writeln!(out, "{name}: {what}: not measured"),
            }
        }
        for sc in s["scenes"].as_array().into_iter().flatten() {
            let q = |v: &serde_json::Value| format!("{:.1}/{:.1}/{:.1}", v["p50"].as_f64().unwrap_or(0.0), v["p95"].as_f64().unwrap_or(0.0), v["p99"].as_f64().unwrap_or(0.0));
            let _ = writeln!(
                out,
                "{name}: scene {}: {} frames, ms p50/p95/p99 {}; on the panel {} intervals p50/p95/p99 {} ms, {} late, {} dropped; {} over {} ms",
                sc["name"].as_str().unwrap_or("?"),
                sc["frames"],
                q(&sc["frame_ms"]),
                sc["interval_ms"]["n"],
                q(&sc["interval_ms"]),
                sc["late"],
                sc["dropped"],
                sc["over"],
                sc["budget_ms"],
            );
        }
        if let Some(e) = s["play"]["error"].as_str().filter(|e| !e.is_empty()) {
            let _ = writeln!(out, "{name}: play: {e}");
        } else if !s["play"].is_null() && s["play"]["state"] != "done" {
            let _ = writeln!(out, "{name}: play: {} at line {}", s["play"]["state"].as_str().unwrap_or("?"), s["play"]["line"]);
        }
        if let Some(gl) = s["gl"].as_str() {
            let _ = writeln!(out, "{name}: gl: {gl}");
        }
        let c = &s["cpu_time"];
        if let Some(cs) = c["s"].as_f64() {
            let frames = s["frames"]["frame_ms"]["n"].as_u64().unwrap_or(0);
            let each = if frames > 0 { format!(", {:.1} ms a frame drawn", cs * 1000.0 / frames as f64) } else { String::new() };
            let _ = writeln!(
                out,
                "{name}: renderer CPU: {cs:.2} s in {:.1} s ({:.0}% of a core; user {:.2}, system {:.2}){each}",
                c["wall_s"].as_f64().unwrap_or(0.0),
                c["share"].as_f64().unwrap_or(0.0) * 100.0,
                c["user_s"].as_f64().unwrap_or(0.0),
                c["sys_s"].as_f64().unwrap_or(0.0),
            );
        }
        let g = &s["gpu_time"];
        if g.is_object() {
            let drivers = g["drivers"].as_array().into_iter().flatten().filter_map(|d| d.as_str()).collect::<Vec<_>>().join(", ");
            match g["engines"].as_object().filter(|e| !e.is_empty()) {
                Some(e) => {
                    let each = e
                        .iter()
                        .map(|(n, v)| {
                            let busy = v.as_f64().unwrap_or(0.0);
                            let mhz = g["cycles"][n].as_f64().filter(|_| busy > 0.0).map_or(String::new(), |c| format!(" at {:.0} MHz", c / busy / 1e6));
                            format!("{n} {busy:.2} s{mhz}")
                        })
                        .collect::<Vec<_>>()
                        .join(", ");
                    let _ = writeln!(out, "{name}: renderer GPU: {:.2} s busy in {:.1} s ({:.0}% of the time; {each}; {drivers})", g["s"].as_f64().unwrap_or(0.0), g["wall_s"].as_f64().unwrap_or(0.0), g["share"].as_f64().unwrap_or(0.0) * 100.0);
                }
                None => _ = writeln!(out, "{name}: renderer GPU: not counted by the kernel ({drivers})"),
            }
        }
        let m = &s["gpu_memory"];
        if m["peak"].as_u64().unwrap_or(0) > 0 {
            let mb = |v: &serde_json::Value| format!("{:.1}", v.as_f64().unwrap_or(0.0) / f64::from(1 << 20));
            let (t, g) = (&m["textures"], &m["gbm"]);
            let _ = writeln!(
                out,
                "{name}: gpu memory: {} MB held, peak {} MB; textures {} of {} MB (at most {}, {} MB), framebuffers {}, GBM buffers {} of {} MB; the panel off let go of {} MB in {}",
                mb(&m["bytes"]),
                mb(&m["peak"]),
                t["n"],
                mb(&t["bytes"]),
                t["most"],
                mb(&t["peak"]),
                m["framebuffers"]["n"],
                g["n"],
                mb(&g["bytes"]),
                mb(&m["released"]["bytes"]),
                m["released"]["n"],
            );
        }
        let k = &s["key_in_transition"];
        if k["n"].as_u64().unwrap_or(0) > 0 {
            let q = |p: &str| k[p].as_f64().unwrap_or(0.0);
            let _ = writeln!(out, "{name}: keys made during a transition: {}, ms p50/p95/p99 {:.1}/{:.1}/{:.1}", k["n"], q("p50"), q("p95"), q("p99"));
        }
        let a = &s["answer"];
        if a["n"].as_u64().unwrap_or(0) > 0 {
            let q = |p: &str| a[p].as_f64().unwrap_or(0.0);
            let _ = writeln!(out, "{name}: answers of live fields (a key typed to its app's page on the panel): {}, ms p50/p95/p99 {:.1}/{:.1}/{:.1}", a["n"], q("p50"), q("p95"), q("p99"));
        }
        let p95 = |v: &serde_json::Value, names: &[&str]| names.iter().map(|k| format!("{k} {:.1}", v[*k]["p95"].as_f64().unwrap_or(0.0))).collect::<Vec<_>>().join(", ");
        for kind in ["key", "touch"] {
            let st = &s["stages"][kind];
            if st["show"]["n"].as_u64().unwrap_or(0) > 0 {
                let _ = writeln!(out, "{name}: {kind} p95 by part (ms): {}", p95(st, &STAGES));
            }
            let sh = &s["show_parts"][kind];
            if sh["draw"]["n"].as_u64().unwrap_or(0) > 0 {
                let _ = writeln!(out, "{name}: {kind} show p95 by its part (ms): {}", p95(sh, &SHOW_PARTS));
            }
        }
        let counted = |by: &serde_json::Value, names: &[&str]| names.iter().filter_map(|k| by[*k].as_u64().filter(|&n| n > 0).map(|n| format!("{k} {n}"))).collect::<Vec<_>>();
        let slow = counted(&s["slow"]["by"], &STAGES);
        if !slow.is_empty() {
            let _ = writeln!(out, "{name}: inputs over {GATE_INPUT_MS} ms by the part that took most: {}", slow.join(", "));
        }
        let slow = counted(&s["slow"]["show_by"], &SHOW_PARTS);
        if !slow.is_empty() {
            let _ = writeln!(out, "{name}: of those most in show, by its part that took most: {}", slow.join(", "));
        }
        let f = &s["flips"];
        if f["flip_ms"]["n"].as_u64().unwrap_or(0) > 0 {
            let q = |v: &serde_json::Value| format!("{:.1}/{:.1}", v["p50"].as_f64().unwrap_or(0.0), v["p95"].as_f64().unwrap_or(0.0));
            let most = |v: &serde_json::Value| format!("{}/{:.1}", q(v), v["max"].as_f64().unwrap_or(0.0));
            let blanks = match f["vblank"].as_bool() {
                Some(true) => "they count vertical blanks",
                Some(false) => "they count no vertical blanks",
                None => "",
            };
            let _ = writeln!(
                out,
                "{name}: page flips: {}, asked to completed p50/p95/max {} ms, the ioctl {} ms, the event read p50/p95 {} ms after where waited for ({} of them); {} with the kernel's time; {blanks}",
                f["flip_ms"]["n"],
                most(&f["flip_ms"]),
                most(&f["ioctl_ms"]),
                q(&f["read_ms"]),
                f["read_ms"]["n"],
                f["kernel_time"],
            );
        }
        let h = &s["hand_over"];
        if h["ms"]["n"].as_u64().unwrap_or(0) > 0 {
            let most = |v: &serde_json::Value| format!("{:.1}/{:.1}", v["p95"].as_f64().unwrap_or(0.0), v["max"].as_f64().unwrap_or(0.0));
            let parts = HAND_PARTS.iter().map(|k| format!("{k} {}", most(&h["parts"][*k]))).collect::<Vec<_>>().join(", ");
            let _ = writeln!(out, "{name}: hand-overs: {}, p95/max {} ms with the waits left out; by part {parts}; over {SLOW_HAND_MS} ms: {}", h["ms"]["n"], most(&h["ms"]), h["slow"]);
            for v in h["slowest"].as_array().into_iter().flatten().take(3) {
                let parts = HAND_PARTS.iter().map(|k| format!("{k} {}", v[*k])).collect::<Vec<_>>().join(", ");
                let _ = writeln!(out, "{name}: slow hand-over at {} ms: {} ms ({parts})", v["at"], v["ms"]);
            }
        }
        let g = &s["gpu_drawn"];
        if g["presents"].as_u64().unwrap_or(0) > 0 {
            let straight = g["straight"].as_u64().unwrap_or(0);
            let _ = writeln!(out, "{name}: gpu drew, mean share of the whole: compose {}% of {} composes, present {}% of {} frames, {straight} of them transition steps straight onto the panel", g["compose_pct"], g["composes"], g["present_pct"], g["presents"]);
        }
    }
    let _ = writeln!(out, "{}", if all { "PASS" } else { "FAIL" });
    Ok(all)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn inputs() -> &'static Inputs {
        Box::leak(Box::new(Inputs::new()))
    }

    fn at(ms: u64) -> Duration {
        Duration::from_millis(ms)
    }

    const P60: Duration = Duration::from_nanos(16_666_667);

    #[test]
    fn a_key_is_timed_from_its_event_to_the_flip_that_shows_it() {
        let inp = inputs();
        let mut p = Perf::new(inp);
        let id = inp.add(Kind::Key, Stamp { at: at(1000), src: Source::Kernel });
        assert!(inp.waiting(id));
        p.named(&[id], &[], None, at(1010));
        assert!(!inp.waiting(id));
        p.drew(at(5));
        p.handed(at(2), false, Some(7));
        p.photon(Photon::Flip(7));
        assert!(p.awaiting());
        // An earlier flip completing does not answer it.
        p.flipped(6, at(1020), P60);
        assert_eq!(p.key.n, 0);
        p.flipped(7, at(1032), P60);
        assert!(!p.awaiting());
        assert_eq!(p.key.v, [32.0]);
        assert_eq!(p.frame.v, [7.0]);
    }

    #[test]
    fn each_input_shown_goes_to_the_log_with_its_parts() {
        let dir = std::env::temp_dir().join(format!("perf-log-{}", std::process::id()));
        let _ = std::fs::create_dir_all(&dir);
        let path = dir.join("inputs.jsonl");
        let inp = inputs();
        let mut p = Perf::new(inp);
        p.log_to(std::fs::File::create(&path).unwrap());
        let k = inp.add(Kind::Key, Stamp { at: at(1000), src: Source::Play });
        let us = |ms: u64| ms * 1000;
        p.named(&[k], &[(k, [us(1001), us(1003), us(1043), us(1045)])], None, at(1046));
        p.photon(Photon::At(at(1050)));
        let t = inp.add(Kind::Touch, Stamp { at: at(2000), src: Source::Play });
        p.named(&[t], &[], None, at(2005));
        p.photon(Photon::At(at(2010)));
        p.moving(true, at(2990));
        p.scene("contacts-scroll");
        let m = inp.add(Kind::Key, Stamp { at: at(3000), src: Source::Play });
        p.named(&[m], &[], None, at(3005));
        p.photon(Photon::At(at(3010)));
        let lines: Vec<serde_json::Value> = std::fs::read_to_string(&path).unwrap().lines().map(|l| serde_json::from_str(l).unwrap()).collect();
        let _ = std::fs::remove_dir_all(&dir);
        assert_eq!(lines.len(), 3);
        assert_eq!(lines[2]["moving"], true, "made during a transition");
        assert_eq!(lines[2]["scene"], "contacts-scroll", "shown in the play's scene");
        assert!(lines[0].get("scene").is_none(), "no scene ran");
        assert_eq!((lines[0]["kind"].as_str(), lines[0]["ms"].as_f64()), (Some("key"), Some(50.0)));
        assert_eq!(lines[0]["app"], 40.0);
        assert_eq!(lines[0]["show"], 4.0);
        assert_eq!(lines[0]["show_parts"]["draw"], 4.0);
        assert_eq!(lines[0]["at"].as_f64(), Some(at(1000).as_secs_f64() * 1000.0));
        assert!(lines[0].get("moving").is_none(), "no transition ran");
        assert_eq!((lines[1]["kind"].as_str(), lines[1]["ms"].as_f64()), (Some("touch"), Some(10.0)));
        assert!(lines[1].get("app").is_none());
    }

    // A key typed into a live field: its key-to-photon is the Shell's echo
    // of the character, the first frame naming it (`in`); the frame of the
    // app's page names it again (`ans`), timed from the key too, into
    // `answer` and a log line of its own (`answer`, not `ms`). A page that
    // came before the echo went answers in that frame; an input answered
    // twice, never named, or named longer ago than PENDING_AGE has no answer.
    #[test]
    fn a_live_fields_key_is_timed_again_to_its_answer() {
        let dir = std::env::temp_dir().join(format!("perf-answer-{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();
        let path = dir.join("inputs.jsonl");
        let inp = inputs();
        let mut p = Perf::new(inp);
        p.log_to(std::fs::File::create(&path).unwrap());
        p.scene("contacts-search");
        let us = |ms: u64| ms * 1000;
        let k = inp.add(Kind::Key, Stamp { at: at(1000), src: Source::Play });
        p.named(&[k], &[(k, [us(1001), us(1002), 0, us(1003)])], None, at(1004));
        p.photon(Photon::At(at(1020)));
        p.named(&[], &[], None, at(1040));
        p.answered(&[k], &[(k, [us(1001), us(1002), us(1030), us(1038)])], at(1040));
        assert!(p.naming());
        p.photon(Photon::Flip(4));
        p.flipped(4, at(1056), P60);
        assert_eq!(p.key.v, [20.0]);
        assert_eq!(p.answer.v, [56.0]);
        p.named(&[], &[], None, at(1100));
        p.answered(&[k, 999], &[], at(1100));
        assert!(!p.naming(), "answered twice, or never named");

        let both = inp.add(Kind::Key, Stamp { at: at(2000), src: Source::Play });
        p.named(&[both], &[], None, at(2010));
        p.answered(&[both], &[], at(2010));
        p.photon(Photon::At(at(2030)));
        assert_eq!(p.answer.v.back(), Some(&30.0));
        assert_eq!(p.key.v.back(), Some(&30.0));

        let old = inp.add(Kind::Key, Stamp { at: at(3000), src: Source::Play });
        p.named(&[old], &[], None, at(3005));
        p.photon(Photon::At(at(3010)));
        p.named(&[], &[], None, at(3000) + PENDING_AGE + at(1));
        p.answered(&[old], &[], at(3000) + PENDING_AGE + at(1));
        assert!(!p.naming(), "named longer ago than PENDING_AGE");

        let s = p.summary(serde_json::json!({}));
        assert_eq!((s["answer"]["n"].as_u64(), s["answer"]["p95"].as_f64()), (Some(2), Some(56.0)));
        assert_eq!(s["key"]["n"], 3, "answers are no key-to-photon");
        assert!(line(&s).contains("live fields' answers n 2 p50 30.0 p95 56.0"), "{}", line(&s));
        let lines: Vec<serde_json::Value> = std::fs::read_to_string(&path).unwrap().lines().map(|l| serde_json::from_str(l).unwrap()).collect();
        let ans = &lines[1];
        assert_eq!((lines[0]["ms"].as_f64(), lines[0].get("answer")), (Some(20.0), None));
        assert_eq!((ans["answer"].as_f64(), ans.get("ms")), (Some(56.0), None));
        assert_eq!((ans["app"].as_f64(), ans["shell_frame"].as_f64(), ans["renderer_read"].as_f64(), ans["show"].as_f64()), (Some(28.0), Some(8.0), Some(2.0), Some(16.0)));
        assert_eq!((ans["at"].as_f64(), ans["scene"].as_str()), (Some(1000.0), Some("contacts-search")));
        assert_eq!(lines.len(), 5);

        let file = dir.join("cpu-full.json");
        Out::open(file.to_str()).write(&s);
        let mut text = Vec::new();
        let _ = table(&[file.to_string_lossy().into()], &mut text).unwrap();
        let text = String::from_utf8(text).unwrap();
        std::fs::remove_dir_all(&dir).unwrap();
        assert!(text.contains("cpu-full: answers of live fields (a key typed to its app's page on the panel): 2, ms p50/p95/p99 30.0/56.0/56.0"), "{text}");
    }

    #[test]
    fn show_is_split_into_its_parts_which_add_up_to_it() {
        let inp = inputs();
        let mut p = Perf::new(inp);
        let us = |ms: u64| ms * 1000;
        let k = inp.add(Kind::Key, Stamp { at: at(990), src: Source::Kernel });
        p.named(&[k], &[(k, [us(991), us(992), 0, us(995)])], None, at(1000));
        p.hand(Hand { drawn: at(1010), from: at(1015), wait: at(8), submit: at(1), until: at(1030) });
        p.photon(Photon::Flip(3));
        p.flipped(3, at(1045), P60);
        let s = p.summary(serde_json::json!({}));
        assert_eq!(s["stages"]["key"]["show"]["p95"], 45.0);
        let sh = &s["show_parts"]["key"];
        let got: Vec<f64> = SHOW_PARTS.iter().map(|n| sh[*n]["p95"].as_f64().unwrap()).collect();
        assert_eq!(got, [10.0, 5.0, 8.0, 6.0, 1.0, 15.0]);
        // 55 ms, most of it show, most of that the flip.
        assert_eq!(s["slow"]["by"]["show"], 1);
        assert_eq!(s["slow"]["show_by"]["flip"], 1);
        assert_eq!(s["slow"]["slowest"][0]["show_parts"]["copy"], 6.0);
    }

    #[test]
    fn a_hand_over_before_the_frame_came_is_not_its_and_headless_show_is_drawing() {
        let inp = inputs();
        let mut p = Perf::new(inp);
        let us = |ms: u64| ms * 1000;
        p.hand(Hand { drawn: at(1), from: at(2), wait: at(3), submit: at(1), until: at(9) });
        let k = inp.add(Kind::Key, Stamp { at: at(10), src: Source::Play });
        p.named(&[k], &[(k, [us(11), us(12), 0, us(13)])], None, at(14));
        p.photon(Photon::At(at(20)));
        let s = p.summary(serde_json::json!({}));
        assert_eq!(s["show_parts"]["key"]["draw"]["p95"], 6.0);
        assert_eq!(s["show_parts"]["key"]["wait"]["p95"], 0.0);
        // A hand-over's stamps out of order (drawn before the frame came)
        // still add up to the show.
        assert_eq!(show_split(at(100), Some(Hand { drawn: at(90), from: at(95), wait: at(50), submit: at(0), until: at(120) }), at(130)), [0.0, 0.0, 20.0, 0.0, 0.0, 10.0]);
    }

    #[test]
    fn page_flips_say_what_they_took_and_go_into_the_table() {
        let dir = std::env::temp_dir().join(format!("perf-flips-{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();
        let inp = inputs();
        let mut p = Perf::new(inp);
        let us = |ms: u64| ms * 1000;
        for (i, (asked, done)) in [(1000, 1016), (1020, 1050)].into_iter().enumerate() {
            let k = inp.add(Kind::Key, Stamp { at: at(asked - 30), src: Source::Kernel });
            p.named(&[k], &[(k, [us(asked - 29), us(asked - 28), 0, us(asked - 27)])], None, at(asked - 20));
            p.hand(Hand { drawn: at(asked - 10), from: at(asked - 5), wait: at(2), submit: at(1), until: at(asked) });
            p.photon(Photon::Flip(i as u64 + 1));
            p.flipped(i as u64 + 1, at(done), P60);
            p.flip_times(at(done), FlipTimes { asked: at(asked), submit: at(1), read: (i == 0).then(|| at(done + 2)), kernel: i == 0 }, true);
        }
        let s = p.summary(serde_json::json!({"gpu": "cpu", "size": [1080, 2340]}));
        assert_eq!(s["flips"]["flip_ms"]["max"], 30.0);
        assert_eq!(s["flips"]["read_ms"]["p50"], 2.0);
        assert_eq!((s["flips"]["kernel_time"].as_u64(), s["flips"]["vblank"].as_bool()), (Some(1), Some(true)));
        let path = dir.join("cpu-full.json");
        Out::open(path.to_str()).write(&s);
        let mut text = Vec::new();
        let _ = table(&[path.to_string_lossy().into()], &mut text).unwrap();
        let text = String::from_utf8(text).unwrap();
        std::fs::remove_dir_all(&dir).unwrap();
        assert!(text.contains("cpu-full: key show p95 by its part (ms): draw 10.0, compose 5.0, wait 2.0, copy 2.0, submit 1.0, flip 30.0"), "{text}");
        assert!(text.contains("cpu-full: page flips: 2, asked to completed p50/p95/max 16.0/30.0/30.0 ms, the ioctl 1.0/1.0/1.0 ms, the event read p50/p95 2.0/2.0 ms after where waited for (1 of them); 1 with the kernel's time; they count vertical blanks"), "{text}");
        assert!(text.contains("cpu-full: of those most in show, by its part that took most: flip 1"), "{text}");
    }

    // Every frame's hand-over goes into its parts; one slower than
    // SLOW_HAND_MS with its waits left out is counted, kept among the
    // slowest with when it was, and told to the log (the first SLOW_TOLD,
    // then a line that the rest are counted only); the table says them,
    // and what the GPU drew.
    #[test]
    fn slow_hand_overs_are_told_with_their_parts() {
        let dir = std::env::temp_dir().join(format!("perf-hand-{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();
        let mut p = Perf::new(inputs());
        assert_eq!(p.hand_over(at(1000), [16.0, 0.5, 0.3, 0.1, 0.2, 0.4]), None, "a frame that waited a period is no slow one");
        let line = p.hand_over(at(2000), [0.0, 0.2, 0.3, 0.1, 0.1, 183.4]).expect("told");
        assert!(line.contains("took 184.1 ms") && line.contains("submit 183.4") && line.contains("at 2000.0 ms"), "{line}");
        let told: Vec<Option<String>> = (0..SLOW_TOLD).map(|i| p.hand_over(at(3000 + i), [0.0, 60.0, 1.0, 0.0, 0.0, 0.5])).collect();
        assert!(told[..SLOW_TOLD as usize - 2].iter().all(Option::is_some));
        assert!(told[SLOW_TOLD as usize - 2].as_ref().is_some_and(|l| l.contains("only counted")), "{told:?}");
        assert_eq!(told[SLOW_TOLD as usize - 1], None);
        let mut about = serde_json::json!({"gpu": "soft", "size": [480, 640]});
        about["gpu_drawn"] = crate::gpu::Drew { composes: 4, composed: 1.5, presents: 5, presented: 2.0, straight: 3 }.json();
        let s = p.summary(about);
        let h = &s["hand_over"];
        assert_eq!((h["ms"]["n"].as_u64(), h["slow"].as_u64()), (Some(SLOW_TOLD + 2), Some(SLOW_TOLD + 1)));
        assert_eq!(h["parts"]["submit"]["max"], 183.4);
        assert_eq!((h["slowest"][0]["at"].as_f64(), h["slowest"][0]["submit"].as_f64()), (Some(2000.0), Some(183.4)));
        assert_eq!(h["slowest"].as_array().map(Vec::len), Some(SLOWEST));
        let path = dir.join("soft-target.json");
        Out::open(path.to_str()).write(&s);
        let mut text = Vec::new();
        let _ = table(&[path.to_string_lossy().into()], &mut text).unwrap();
        let text = String::from_utf8(text).unwrap();
        std::fs::remove_dir_all(&dir).unwrap();
        assert!(text.contains(&format!("soft-target: hand-overs: {}, p95/max 61.5/184.1 ms with the waits left out; by part wait 0.0/16.0, gpu 60.0/60.0, swap 1.0/1.0", SLOW_TOLD + 2)), "{text}");
        assert!(text.contains("soft-target: slow hand-over at 2000.0 ms: 184.1 ms (wait 0.0, gpu 0.2, swap 0.3, buffer 0.1, copy 0.1, submit 183.4)"), "{text}");
        assert!(text.contains("soft-target: gpu drew, mean share of the whole: compose 37.5% of 4 composes, present 40.0% of 5 frames, 3 of them transition steps straight onto the panel"), "{text}");
    }

    #[test]
    fn inputs_are_told_apart_by_kind_and_the_ones_shown_in_place_at_once() {
        let inp = inputs();
        let mut p = Perf::new(inp);
        let t = inp.add(Kind::Touch, Stamp { at: at(100), src: Source::Kernel });
        let r = inp.add(Kind::Repeat, Stamp { at: at(110), src: Source::Read });
        p.named(&[t, r], &[], None, at(115));
        p.photon(Photon::At(at(130)));
        assert_eq!(p.touch.v, [30.0]);
        assert_eq!(p.repeat.v, [20.0]);
        assert_eq!(p.key.n, 0);
    }

    #[test]
    fn a_frame_that_changed_nothing_or_a_flip_never_seen_is_counted_not_timed() {
        let inp = inputs();
        let mut p = Perf::new(inp);
        let a = inp.add(Kind::Key, Stamp { at: at(0), src: Source::Kernel });
        p.named(&[a], &[], None, at(5));
        p.photon(Photon::Unchanged);
        let b = inp.add(Kind::Key, Stamp { at: at(10), src: Source::Kernel });
        p.named(&[b], &[], None, at(15));
        p.photon(Photon::Flip(3));
        // Flip 3 was given up on; 4 completes.
        p.flipped(4, at(50), P60);
        assert_eq!((p.unchanged, p.lost, p.key.n), (1, 1, 0));
        assert!(!p.awaiting());
    }

    #[test]
    fn inputs_no_frame_names_go_as_unanswered() {
        let inp = inputs();
        let mut p = Perf::new(inp);
        let old = inp.add(Kind::Touch, Stamp { at: at(0), src: Source::Kernel });
        let new = inp.add(Kind::Key, Stamp { at: at(4000), src: Source::Kernel });
        p.named(&[new], &[], None, at(4010));
        assert!(!inp.waiting(old));
        assert_eq!(inp.unanswered.load(Ordering::Relaxed), 1);
        for _ in 0..PENDING_MAX + 2 {
            inp.add(Kind::Key, Stamp { at: at(5000), src: Source::Play });
        }
        assert_eq!(inp.unanswered.load(Ordering::Relaxed), 3);
    }

    #[test]
    fn keys_made_while_a_transition_ran_are_timed_apart_too() {
        let inp = inputs();
        let mut p = Perf::new(inp);
        p.moving(true, at(100));
        p.moving(true, at(120));
        p.moving(false, at(250));
        p.moving(false, at(260));
        for (made, shown) in [(90, 110), (150, 190), (249, 260), (250, 270)] {
            let id = inp.add(Kind::Key, Stamp { at: at(made), src: Source::Play });
            p.named(&[id], &[], None, at(made + 1));
            p.photon(Photon::At(at(shown)));
        }
        let t = inp.add(Kind::Touch, Stamp { at: at(200), src: Source::Kernel });
        p.named(&[t], &[], None, at(201));
        p.photon(Photon::At(at(230)));
        assert_eq!(p.key.v, [20.0, 40.0, 11.0, 20.0]);
        assert_eq!(p.key_moving.v, [40.0, 11.0]);
        p.moving(true, at(300));
        let id = inp.add(Kind::Key, Stamp { at: at(310), src: Source::Play });
        p.named(&[id], &[], None, at(311));
        p.photon(Photon::At(at(330)));
        assert_eq!(p.summary(serde_json::json!({}))["key_in_transition"]["n"], 3);
    }

    #[test]
    fn a_start_is_timed_to_its_first_page_on_the_panel_and_told_once() {
        let inp = inputs();
        let mut p = Perf::new(inp);
        p.named(&[], &[], Some(("com.phone.contacts".into(), at(2000))), at(2200));
        assert!(p.naming());
        p.photon(Photon::Flip(1));
        p.flipped(1, at(2250), P60);
        assert_eq!(p.take_shown(), [("com.phone.contacts".to_string(), 250.0)]);
        assert!(p.take_shown().is_empty());
        let s = p.summary(serde_json::json!({}));
        assert_eq!(s["start"][0]["ms"], 250.0);
    }

    // A surface's frame a frame named (a web page's, `present`) is told
    // once it is on the panel: at its flip, waited for; at once drawn in
    // place, or when the frame changed nothing; with the later flip that
    // completed when its own was given up on; when the panel went off
    // before its flip. It is no input lost or unchanged.
    #[test]
    fn a_surfaces_frame_is_told_once_on_the_panel() {
        let mut p = Perf::new(inputs());
        let web = |seq: u32| ("web:a".to_string(), seq);
        p.named(&[], &[], None, at(0));
        p.present(vec![web(1)]);
        assert!(p.naming());
        p.photon(Photon::Flip(3));
        assert!(p.awaiting(), "its flip is waited for");
        assert!(p.take_presented().is_empty(), "told before its flip");
        p.flipped(2, at(10), P60);
        assert!(p.take_presented().is_empty(), "told at an earlier flip");
        p.flipped(3, at(17), P60);
        assert_eq!(p.take_presented(), [web(1)]);
        assert!(p.take_presented().is_empty(), "told twice");

        p.named(&[], &[], None, at(20));
        p.present(vec![web(2), ("web:b".to_string(), 7)]);
        p.photon(Photon::At(at(21)));
        assert_eq!(p.take_presented(), [web(2), ("web:b".to_string(), 7)]);

        p.named(&[], &[], None, at(30));
        p.present(vec![web(3)]);
        p.photon(Photon::Unchanged);
        assert_eq!(p.take_presented(), [web(3)], "the panel shows it already");

        p.named(&[], &[], None, at(40));
        p.present(vec![web(4)]);
        p.photon(Photon::Flip(5));
        p.flipped(6, at(50), P60);
        assert_eq!(p.take_presented(), [web(4)], "flip 5 given up on, 6 completed");

        p.named(&[], &[], None, at(60));
        p.present(vec![web(5)]);
        p.photon(Photon::Flip(7));
        p.unseen();
        assert_eq!(p.take_presented(), [web(5)], "the panel went off");
        assert!(!p.awaiting());
        assert_eq!((p.lost, p.unchanged), (0, 0));
    }

    #[test]
    fn frames_of_a_motion_late_against_the_panel_count_their_dropped_frames() {
        let mut p = Perf::new(inputs());
        // A motion: flips 1..4; 2 on time, 3 two periods late, 4 on time.
        for (n, cont) in [(1, false), (2, true), (3, true), (4, true)] {
            p.drew(at(3));
            p.handed(at(1), cont, Some(n));
        }
        let t = [0.0, 16.7, 66.7, 83.4];
        for (i, ms) in t.iter().enumerate() {
            p.flipped(i as u64 + 1, Duration::from_secs_f64(1.0 + ms / 1000.0), P60);
        }
        assert_eq!(p.interval.n, 3);
        assert_eq!((p.late, p.dropped), (1, 2));
        // A frame on its own after the motion is no interval.
        p.drew(at(3));
        p.handed(at(1), false, Some(9));
        p.flipped(9, at(5000), P60);
        assert_eq!(p.interval.n, 3);
    }

    // A motion whose first frame put nothing on the panel (the clock's
    // digits starting to roll on a page that had just settled) has no
    // interval to the last flip of the motion before it.
    #[test]
    fn a_motion_starting_with_a_frame_that_changed_nothing_has_no_interval_to_the_last() {
        let mut p = Perf::new(inputs());
        p.scene("shade");
        for (n, cont) in [(1, false), (2, true)] {
            p.drew(at(1));
            p.handed(at(1), cont, Some(n));
        }
        p.flipped(1, at(1000), P60);
        p.flipped(2, at(1017), P60);
        p.drew(at(1));
        p.handed(at(1), false, None);
        for n in [3, 4] {
            p.drew(at(1));
            p.handed(at(1), true, Some(n));
        }
        p.flipped(3, at(1417), P60);
        p.flipped(4, at(1434), P60);
        assert_eq!((p.interval.n, p.late, p.dropped), (2, 0, 0));
        assert_eq!((p.scenes[0].interval.n, p.scenes[0].late), (2, 0));
    }

    // A scene's frames are over budget past SCENE_OVER times the run's own
    // median frame, a period at least: a machine slower all over passes,
    // as does a spike or two; a gesture slower on its own fails.
    #[test]
    fn a_scene_fails_on_its_frames_over_the_runs_median() {
        let scene = |run_ms: f64, frames: &[(usize, f64)]| -> serde_json::Value {
            let mut p = Perf::new(inputs());
            let frame = |p: &mut Perf, ms: f64| {
                p.drew(Duration::from_secs_f64(ms / 1000.0));
                p.handed(Duration::ZERO, true, None);
            };
            for _ in 0..200 {
                frame(&mut p, run_ms);
            }
            p.scene("back");
            for &(n, ms) in frames {
                for _ in 0..n {
                    frame(&mut p, ms);
                }
            }
            p.scene("");
            let s = p.summary(serde_json::json!({}));
            s["gate"]["checks"].as_array().unwrap().iter().find(|c| c["what"] == "scene back").cloned().unwrap()
        };
        let state = |c: &serde_json::Value| -> (String, u64) { (c["state"].as_str().unwrap_or_default().to_string(), c["over"].as_u64().unwrap_or(0)) };
        let fine = scene(6.0, &[(58, 8.0), (2, 30.0)]);
        assert_eq!(state(&fine), ("pass".into(), 2), "{fine}");
        assert_eq!(fine["allowed"], 3);
        assert_eq!(state(&scene(18.0, &[(58, 24.0), (2, 90.0)])), ("pass".into(), 2), "three times slower all over");
        assert_eq!(state(&scene(6.0, &[(50, 8.0), (10, 25.0)])), ("fail".into(), 10), "the gesture's own frames slower");
        assert_eq!(state(&scene(1.0, &[(60, 10.0)])), ("pass".into(), 0), "under a period");
        assert_eq!(state(&scene(1.0, &[(16, 2.0), (2, 20.0)])), ("fail".into(), 2), "few frames: two over a period");
    }

    #[test]
    fn a_frame_drawn_and_not_shown_is_idle() {
        let mut p = Perf::new(inputs());
        p.drew(at(4));
        p.drew(at(6));
        p.handed(at(1), false, None);
        assert_eq!(p.idle, 1);
        assert_eq!(p.frame.v, [7.0]);
    }

    #[test]
    fn quantiles_are_nearest_rank_over_the_ring() {
        let mut r = Ring::default();
        for v in 1..=20 {
            r.push(v as f32);
        }
        assert_eq!((r.q(0.5), r.q(0.95), r.q(0.99), r.q(1.0)), (10.0, 19.0, 20.0, 20.0));
        for _ in 0..RING {
            r.push(1.0);
        }
        assert_eq!((r.n, r.q(1.0)), (20 + RING as u64, 1.0));
        assert_eq!(Ring::default().q(0.95), 0.0);
    }

    fn summary(frame_ms: f32, key_ms: f32, touches: usize, start: Option<f32>) -> serde_json::Value {
        let inp = inputs();
        let mut p = Perf::new(inp);
        for _ in 0..20 {
            p.drew(Duration::from_secs_f32(frame_ms / 1000.0));
            p.handed(Duration::ZERO, false, None);
            let id = inp.add(Kind::Key, Stamp { at: at(0), src: Source::Play });
            p.named(&[id], &[], None, at(0));
            p.photon(Photon::At(Duration::from_secs_f32(key_ms / 1000.0)));
        }
        for _ in 0..touches {
            let id = inp.add(Kind::Touch, Stamp { at: at(0), src: Source::Kernel });
            p.named(&[id], &[], None, at(0));
            p.photon(Photon::At(at(20)));
        }
        if let Some(s) = start {
            p.named(&[], &[], Some(("com.phone.gallery".into(), at(0))), at(0));
            p.photon(Photon::At(Duration::from_secs_f32(s / 1000.0)));
        }
        p.summary(serde_json::json!({"panel": "test"}))
    }

    #[test]
    fn the_gate_passes_fails_or_is_incomplete() {
        let s = summary(10.0, 30.0, 3, Some(200.0));
        assert_eq!(s["gate"]["verdict"], "pass", "{s:#}");
        assert_eq!(s["panel"], "test");
        assert_eq!(s["inputs"]["play"], 20);
        assert_eq!(s["inputs"]["kernel"], 3);
        let s = summary(20.0, 30.0, 3, Some(200.0));
        assert_eq!(s["gate"]["verdict"], "fail");
        assert_eq!(s["gate"]["checks"][0]["state"], "fail");
        let s = summary(10.0, 60.0, 3, Some(200.0));
        assert_eq!(s["gate"]["checks"][1]["state"], "fail");
        let s = summary(10.0, 30.0, 3, Some(400.0));
        assert_eq!(s["gate"]["checks"][3]["state"], "fail");
        assert_eq!(s["gate"]["checks"][3]["app"], "com.phone.gallery");
        let s = summary(10.0, 30.0, 0, None);
        assert_eq!(s["gate"]["verdict"], "incomplete");
        assert_eq!(s["gate"]["checks"][2]["state"], "none");
    }

    #[test]
    fn the_table_has_a_row_a_run_and_says_why_one_failed() {
        let dir = std::env::temp_dir().join(format!("perf-table-{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();
        let good = dir.join("cpu-full.json");
        let bad = dir.join("gpu-target.json");
        Out::open(good.to_str()).write(&summary(10.0, 30.0, 3, Some(200.0)));
        let mut out = Out::open(bad.to_str());
        out.write(&summary(30.0, 30.0, 3, Some(200.0)));
        // A later summary replaces the earlier one whole.
        out.write(&summary(20.0, 30.0, 3, Some(200.0)));
        let cut = dir.join("raster-full.json");
        let mut s = summary(10.0, 30.0, 3, Some(200.0));
        s["play"] = serde_json::json!({"state": "running", "line": 12, "error": ""});
        s["gpu"] = "raster".into();
        s["size"] = serde_json::json!([1080, 2180]);
        Out::open(cut.to_str()).write(&s);
        let mut text = Vec::new();
        let all = table(&[good.to_string_lossy().into(), bad.to_string_lossy().into()], &mut text).unwrap();
        let text = String::from_utf8(text).unwrap();
        assert!(!all);
        assert!(text.lines().any(|l| l.starts_with("cpu-full ") && l.ends_with("PASS")), "{text}");
        assert!(text.lines().any(|l| l.starts_with("gpu-target ") && l.ends_with("FAIL")), "{text}");
        assert!(text.contains("gpu-target: frame p95 20.0 ms > 16.7 ms"), "{text}");
        assert!(text.ends_with("FAIL\n"));
        // The gate's numbers pass, but the sequence stopped at line 12.
        let mut text = Vec::new();
        assert!(!table(&[good.to_string_lossy().into(), cut.to_string_lossy().into()], &mut text).unwrap());
        let text = String::from_utf8(text).unwrap();
        assert!(text.lines().any(|l| l.starts_with("raster-full  raster 1080x2180 ") && l.ends_with("FAIL")), "{text}");
        assert!(text.contains("raster-full: play: running at line 12"), "{text}");
        let mut text = Vec::new();
        assert!(table(&[good.to_string_lossy().into()], &mut text).unwrap());
        assert!(String::from_utf8(text).unwrap().ends_with("PASS\n"));
        assert!(table(&[dir.join("missing.json").to_string_lossy().into()], &mut Vec::new()).is_err());
        std::fs::remove_dir_all(&dir).unwrap();
    }

    #[test]
    fn kernel_times_are_taken_only_from_a_monotonic_clock() {
        let now = mono();
        let t = std::time::UNIX_EPOCH + now - at(5);
        assert_eq!(event_time(t, true), Stamp { at: now - at(5), src: Source::Kernel });
        assert_eq!(event_time(t, false).src, Source::Read);
        // The realtime clock's 2026, not a monotonic time.
        assert_eq!(event_time(std::time::SystemTime::now(), true).src, Source::Read);
    }

    #[test]
    fn keys_and_touches_get_ids_the_power_key_and_others_none() {
        let inp = inputs();
        let st = Stamp { at: at(0), src: Source::Play };
        let mut k = serde_json::json!({"t": "key", "key": "down", "text": ""});
        inp.stamp(&mut k, Kind::Key, st);
        let mut t = serde_json::json!({"t": "touch", "phase": "down"});
        inp.stamp(&mut t, Kind::Touch, st);
        assert!(t["in"].as_u64().unwrap() > k["in"].as_u64().unwrap());
        let mut p = serde_json::json!({"t": "key", "key": "power"});
        inp.stamp(&mut p, Kind::Key, st);
        let mut i = serde_json::json!({"t": "input"});
        inp.stamp(&mut i, Kind::Key, st);
        assert!(p.get("in").is_none() && i.get("in").is_none());
    }

    // The GPU path's memory (main.rs's gpu_memory, gpu::Gpu::memory) goes
    // into the table in MB; a run on the CPU says nothing of it.
    #[test]
    fn the_gpus_memory_goes_into_the_table() {
        let dir = std::env::temp_dir().join(format!("perf-gpumem-{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();
        let mb = 1 << 20;
        let mut s = Perf::new(inputs()).summary(serde_json::json!({"gpu": "compose", "size": [1080, 2340]}));
        s["gpu_memory"] = serde_json::json!({"bytes": 61 * mb, "peak": 82 * mb, "textures": {"n": 9, "bytes": 51 * mb, "most": 11, "peak": 72 * mb},
            "framebuffers": {"n": 10, "most": 12}, "gbm": {"n": 2, "bytes": 10 * mb, "most": 2, "peak": 10 * mb}, "released": {"n": 1, "bytes": 21 * mb}});
        let cpu = Perf::new(inputs()).summary(serde_json::json!({"gpu": "cpu", "size": [1080, 2340]}));
        for (name, s) in [("compose-full", &s), ("cpu-full", &cpu)] {
            Out::open(dir.join(format!("{name}.json")).to_str()).write(s);
        }
        let mut text = Vec::new();
        let _ = table(&["compose-full", "cpu-full"].map(|n| dir.join(format!("{n}.json")).to_string_lossy().into_owned()), &mut text).unwrap();
        let text = String::from_utf8(text).unwrap();
        std::fs::remove_dir_all(&dir).unwrap();
        assert!(
            text.contains("compose-full: gpu memory: 61.0 MB held, peak 82.0 MB; textures 9 of 51.0 MB (at most 11, 72.0 MB), framebuffers 10, GBM buffers 2 of 10.0 MB; the panel off let go of 21.0 MB in 1"),
            "{text}"
        );
        assert!(!text.contains("cpu-full: gpu memory"), "{text}");
    }

    // The renderer's CPU since its mark: what this thread spun is in it.
    #[test]
    fn cpu_time_counts_what_was_used_since_the_mark() {
        let mark = Cpu::now();
        let spun = std::time::Instant::now();
        let mut x = 0u64;
        while mark.since()["s"].as_f64().unwrap() < 0.03 && spun.elapsed() < Duration::from_secs(10) {
            for i in 0..10_000u64 {
                x = std::hint::black_box(x.wrapping_mul(31).wrapping_add(i));
            }
        }
        let c = mark.since();
        let (s, wall) = (c["s"].as_f64().unwrap(), c["wall_s"].as_f64().unwrap());
        assert!(s >= 0.03 && wall > 0.0 && c["share"].as_f64().unwrap() > 0.0, "{c}");
        assert!((c["user_s"].as_f64().unwrap() + c["sys_s"].as_f64().unwrap() - s).abs() < 0.002, "{c}");
    }

    // The renderer's CPU goes into perf.txt, a line a run that has it.
    #[test]
    fn the_cpu_time_goes_into_the_table() {
        let dir = std::env::temp_dir().join(format!("perf-cpu-{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();
        let mut s = summary(10.0, 20.0, 0, None);
        s["cpu_time"] = serde_json::json!({"s": 12.5, "user_s": 10.25, "sys_s": 2.25, "wall_s": 50.0, "share": 0.25});
        let old = summary(10.0, 20.0, 0, None);
        for (name, s) in [("compose-full", &s), ("old-full", &old)] {
            Out::open(dir.join(format!("{name}.json")).to_str()).write(s);
        }
        let mut text = Vec::new();
        let _ = table(&["compose-full", "old-full"].map(|n| dir.join(format!("{n}.json")).to_string_lossy().into_owned()), &mut text).unwrap();
        let text = String::from_utf8(text).unwrap();
        std::fs::remove_dir_all(&dir).unwrap();
        let frames = s["frames"]["frame_ms"]["n"].as_u64().unwrap();
        let line = format!("compose-full: renderer CPU: 12.50 s in 50.0 s (25% of a core; user 10.25, system 2.25), {:.1} ms a frame drawn", 12500.0 / frames as f64);
        assert!(text.contains(&line), "{line}\n{text}");
        assert!(!text.contains("old-full: renderer CPU"), "{text}");
    }

    // The GPU's time the Shell read of the kernel (gpu_time) goes into
    // perf.txt, a line a run that has it: its busy seconds against the
    // run's, each engine's with its mean clock from the cycles; the CPU
    // path's card counts no busy time; a kernel that counts none says so.
    #[test]
    fn the_gpu_time_goes_into_the_table() {
        let dir = std::env::temp_dir().join(format!("perf-gpu-{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();
        let kernel = |engines: serde_json::Value, cycles: serde_json::Value| serde_json::json!({"drivers": ["msm"], "clients": 1, "engines": engines, "cycles": cycles});
        let runs = [
            ("compose-full", Some(kernel(serde_json::json!({"gpu": 3_210_000_000u64}), serde_json::json!({"gpu": 1_322_520_000u64})))),
            ("cpu-full", Some(kernel(serde_json::json!({"gpu": 0}), serde_json::json!({"gpu": 0})))),
            ("old-full", Some(kernel(serde_json::json!({}), serde_json::json!({})))),
            ("host-full", None),
        ];
        for (name, k) in &runs {
            let mut s = summary(10.0, 20.0, 0, None);
            if let Some(k) = k {
                s["gpu_time"] = gpu_time(k, 50.0);
            }
            Out::open(dir.join(format!("{name}.json")).to_str()).write(&s);
        }
        let g = gpu_time(runs[0].1.as_ref().unwrap(), 50.0);
        assert_eq!((g["s"].as_f64(), g["share"].as_f64(), g["engines"]["gpu"].as_f64(), g["clients"].as_u64()), (Some(3.21), Some(0.064), Some(3.21), Some(1)), "{g}");
        let mut text = Vec::new();
        let _ = table(&runs.map(|(n, _)| dir.join(format!("{n}.json")).to_string_lossy().into_owned()), &mut text).unwrap();
        let text = String::from_utf8(text).unwrap();
        std::fs::remove_dir_all(&dir).unwrap();
        assert!(text.contains("compose-full: renderer GPU: 3.21 s busy in 50.0 s (6% of the time; gpu 3.21 s at 412 MHz; msm)"), "{text}");
        assert!(text.contains("cpu-full: renderer GPU: 0.00 s busy in 50.0 s (0% of the time; gpu 0.00 s; msm)"), "{text}");
        assert!(text.contains("old-full: renderer GPU: not counted by the kernel (msm)"), "{text}");
        assert!(!text.contains("host-full: renderer GPU"), "{text}");
    }
}
