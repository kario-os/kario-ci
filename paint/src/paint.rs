//! Lays out and draws one frame: our own design (flat, high contrast, text
//! on a grid), independent of phone-gui. The shell owns all semantics; this
//! only decides how things look.

use std::hash::{Hash, Hasher};
use std::rc::Rc;
use std::time::{Duration, Instant};

use tiny_skia::Pixmap;

use crate::canvas::{Canvas, Face, Han, IRect, Rgb};
use crate::design::*;
use crate::frame::{Boot, Frame, Idle, Image, ImeRow, Keypad, Node, Overlay, Status, Tile};
use crate::i18n::t;
use crate::morph::{How, Morphs};
use crate::motion::Slide;
use crate::reflow::{Reflow, Row, Way};

/// A value easing from what is on screen to its target in `ms`: from rest
/// eased out (cubic); a new target while it moves goes on from where it is
/// at the speed it has, on a cubic Hermite curve that comes to rest on the
/// target in the same time, so neither the place nor the speed jumps
/// (37-motion.md §3). The speed it goes on with is cut to what never takes
/// it past the target, and is 0 when the target is behind it.
#[derive(Default, Clone, Copy)]
pub struct Ease {
    from: f32,
    to: f32,
    start: Option<Instant>,
    ms: f32,
    /// The speed at the start, in averages ((to - from) / ms): 3 is the
    /// ease-out cubic's; from 0 to 3 the curve never passes the target.
    a: f32,
}

impl Ease {
    fn progress(&self, now: Option<Instant>) -> f32 {
        match (self.start, now) {
            (Some(s), Some(n)) if self.ms > 0.0 => (n.saturating_duration_since(s).as_secs_f32() * 1000.0 / self.ms).clamp(0.0, 1.0),
            _ => 1.0,
        }
    }

    /// The share of the way gone at progress t: the ease-out cubic, less
    /// what a slower start keeps back (nothing at 3, so a move from rest
    /// is the ease-out to the bit).
    fn eased(&self, t: f32) -> f32 {
        1.0 - (1.0 - t).powi(3) - (3.0 - self.a) * t * (1.0 - t).powi(2)
    }

    pub fn value(&self, now: Option<Instant>) -> f32 {
        self.from + (self.to - self.from) * self.eased(self.progress(now))
    }

    /// How fast it moves at now, in units a millisecond.
    pub fn speed(&self, now: Option<Instant>) -> f32 {
        if !self.running(now) {
            return 0.0;
        }
        let t = self.progress(now);
        (self.to - self.from) / self.ms * (1.0 - t) * (self.a + t * (6.0 - 3.0 * self.a))
    }

    /// Without now (no live display) the value is the target at once.
    pub fn retarget(&mut self, to: f32, now: Option<Instant>, ms: f32) {
        if (to - self.to).abs() < 0.01 {
            return;
        }
        if now.is_none() {
            *self = Ease { from: to, to, start: None, ms, a: 3.0 };
            return;
        }
        let from = self.value(now);
        let d = to - from;
        let a = if !self.running(now) {
            3.0
        } else if d.abs() > f32::EPSILON {
            (self.speed(now) * ms / d).clamp(0.0, 3.0)
        } else {
            0.0
        };
        *self = Ease { from, to, start: now, ms, a };
    }

    pub fn jump(&mut self, to: f32) {
        *self = Ease { from: to, to, start: None, ms: 0.0, a: 3.0 };
    }

    /// Both ends moved by `by`, a move under way going on.
    pub fn shift(&mut self, by: f32) {
        (self.from, self.to) = (self.from + by, self.to + by);
    }

    pub fn running(&self, now: Option<Instant>) -> bool {
        now.is_some() && self.progress(now) < 1.0
    }

    /// Where the last move started and where it goes.
    fn ends(&self) -> (f32, f32) {
        (self.from, self.to)
    }
}

/// A highlight gliding from one place to another in FOCUS_MS, each of its
/// two numbers eased as the list's scroll (a list row: its top and
/// height; a grid's tile: its column and row; a candidate: its x and
/// width); a new place mid-way goes on from where it is, as fast.
#[derive(Default, Clone, Copy)]
struct Glide {
    a: Ease,
    b: Ease,
}

impl Glide {
    fn at(&self, now: Option<Instant>) -> (f32, f32) {
        (self.a.value(now), self.b.value(now))
    }

    /// Without now (no live display, motion reduced or off) it is there at once.
    fn retarget(&mut self, to: (f32, f32), now: Option<Instant>) {
        self.a.retarget(to.0, now, FOCUS_MS);
        self.b.retarget(to.1, now, FOCUS_MS);
    }

    fn jump(to: (f32, f32)) -> Glide {
        let mut g = Glide::default();
        g.a.jump(to.0);
        g.b.jump(to.1);
        g
    }

    fn running(&self, now: Option<Instant>) -> bool {
        self.a.running(now) || self.b.running(now)
    }

    /// Where it is while it moves; None once it is there.
    fn moving(&self, now: Option<Instant>) -> Option<(f32, f32)> {
        self.running(now).then(|| self.at(now))
    }
}

/// A key for what a highlight glides over: a new one starts it in place.
fn key_of(what: &impl Hash) -> u64 {
    let mut h = std::collections::hash_map::DefaultHasher::new();
    what.hash(&mut h);
    h.finish()
}

/// What survives between frames: the scroll offset of the current screen
/// (where it should be and where it is shown), and the focus moving.
#[derive(Default)]
pub struct State {
    screen: String,
    offset: f32,
    shown: Ease,
    focus: i32,
    old_focus: i32,
    fade: Ease,
    /// The list's highlight sliding from row to row (its top and height),
    /// and whether the focus moved in the frame being laid out.
    bar: Glide,
    moved: bool,
    /// The end of the list (the frame's `bump`): the last one taken, and
    /// since when the highlight is nudged which way.
    bumped: u64,
    bump: Option<(Instant, (i32, i32))>,
    /// The focused row's (or menu entry's) text cut with an ellipsis,
    /// scrolling into view; whether the frame being drawn has one.
    marquee: Option<Marquee>,
    marqueed: bool,
    /// The time on a live display, where scrolling eases (140 ms) and the
    /// focus highlight slides over (100 ms); None (snapshots) draws the end.
    pub now: Option<Instant>,
    /// A frame of the panel at the rate it runs at (zero: 60 Hz's).
    pub period: Duration,
    /// The body as a finger drags or flings it, the renderer following it
    /// itself (feature "drag", drag.rs): shown scrolled this far, whatever
    /// the frame says, until the Shell's frames catch up.
    pub held: Option<f32>,
    /// The body's nodes with an id as last laid out (a key of the id, its
    /// y); anchored: how far frames that kept one of them in place under
    /// the finger (`scroll.anchor`) moved the body since drag.rs heard.
    rows: Vec<(u64, f32)>,
    pub anchored: f32,
    /// The body's geometry as last laid out, whether the shell has it, and
    /// the number of the frame it is of (laid); frame: the number of the
    /// frame being laid out (the frames and patches received, as "drawn"
    /// counts them); every_frame: each frame's layout is sent, though only
    /// its number changed (feature "touch": the selftest's touch steps aim
    /// with the layout of the frame on screen).
    layout: Option<serde_json::Value>,
    layout_sent: bool,
    laid: u64,
    pub frame: u64,
    pub every_frame: bool,
    /// Where the last frame drew its body, for the pointer.
    drawn: Drawn,
    /// The notification banner and the toast sliding in and out, what
    /// they show while they leave, and each drawn once to slide (a
    /// screen's size each, kept until both are out of sight).
    banner: Slide,
    banner_lines: Vec<String>,
    toast: Slide,
    toast_text: String,
    sliding: Vec<(u64, Rc<Pixmap>)>,
    /// The focused field (what is typed in it, and where) and since when
    /// its cursor blinks; since when a spinner turns; whether the frame
    /// being drawn has either.
    caret: Option<(u64, Instant)>,
    spin: Option<Instant>,
    typed: bool,
    spun: bool,
    /// The highlight gliding over the focused grid's tiles and over each
    /// candidate row, with what it glides over.
    grid: Option<(u64, Glide)>,
    ime: Vec<Option<(u64, Glide)>>,
    /// Since when the battery charges and since when the overlay's phase
    /// runs (which overlay); whether the frame being drawn has either.
    charge: Option<Instant>,
    phase: Option<(u64, Instant)>,
    charged: bool,
    phased: bool,
    /// What the phase moves, where the overlay's drawing said.
    phase_run: Option<PhaseRun>,
    /// Text changing in place (morph.rs), and the number of the last
    /// transition drawn: the frame a transition starts with shows its
    /// end, as the transition moves the picture of it.
    morphs: Morphs,
    tn: u64,
    /// A transition runs (main.rs): it moves the picture drawn now without
    /// drawing it again, so text changes in it at once.
    pub moving: bool,
    /// The frame being drawn shows its end (a transition starts with it or
    /// runs, motion is off): nothing in it changing in place moves.
    settled: bool,
    /// The body's rows as last laid out, moving to new places (reflow.rs),
    /// and those that move drawn once, kept while they move.
    reflow: Reflow,
    moved_rows: Option<MovedRows>,
}

/// Moving rows drawn once on a picture the screen's size: its key, and
/// for each row the rows of the picture it covers and its top there (None
/// for one that did not fit).
struct MovedRows {
    key: u64,
    pic: Rc<Pixmap>,
    at: Vec<Option<(IRect, f32)>>,
}

/// A marquee's clock (37-motion.md §3): what has the focus (a key of the
/// row and its text) and since when, how many panel pixels its text
/// scrolls and how long one takes.
#[derive(Clone, Copy)]
struct Marquee {
    key: u64,
    since: Instant,
    run: u32,
    step: Duration,
}

impl State {
    /// Nothing drawn yet, on a panel whose frame lasts `period`.
    pub fn paced(period: Duration) -> State {
        State { period, ..State::default() }
    }

    /// How long what key names (the focused row and its text) has had the
    /// focus, on a live display with motion on (now), and how long its
    /// text takes a panel pixel at scale s; a new key starts the clock
    /// again. In snapshots None: the text shows cut.
    fn marquee_clock(&mut self, key: u64, now: Option<Instant>, s: f32) -> Option<(Duration, Duration)> {
        self.marqueed = true;
        let now = now?;
        let step = marquee_step(s, self.period);
        // Started half a step or frame early, whichever is shorter: the text
        // moves between frames, not at them, so a frame drawn a little late
        // still shows the right pixel.
        let since = match self.marquee {
            Some(m) if m.key == key => m.since,
            _ => now.checked_sub(step.min(panel_frame(self.period)) / 2).unwrap_or(now),
        };
        self.marquee = Some(Marquee { key, since, run: 0, step });
        Some((now.saturating_duration_since(since), step))
    }

    /// After drawing with the clock of key: how far that text scrolls
    /// (cv.marquee_run), for next_tick.
    fn marquee_drawn(&mut self, key: u64, cv: &mut Canvas) {
        if cv.marquee.take().is_none() {
            return;
        }
        if let Some(m) = self.marquee.as_mut().filter(|m| m.key == key) {
            m.run = cv.marquee_run;
        }
        cv.marquee_run = 0;
    }

    /// Where the bump nudges the highlight now (logical pixels, whole
    /// panel pixels at scale s); None once it is back.
    fn nudge(&self, s: f32) -> Option<(f32, f32)> {
        let (t0, (dx, dy)) = self.bump?;
        let ms = self.now?.saturating_duration_since(t0).as_secs_f32() * 1000.0;
        (ms < crate::motion::BUMP_MS).then(|| {
            let d = (crate::motion::nudge(ms) * s).round() / s;
            (dx as f32 * d, dy as f32 * d)
        })
    }
}

/// How long a marquee takes to scroll a panel pixel at scale s on a panel
/// whose frame lasts `period` (zero: 60 Hz's): MARQUEE_SPEED, made a whole
/// number of pixels a frame or a pixel every whole number of frames, so
/// that each frame moves the text as far as the one before.
pub(crate) fn marquee_step(s: f32, period: Duration) -> Duration {
    let (px, frame) = (1e9 / (crate::motion::MARQUEE_SPEED * s.max(0.1)) as f64, panel_frame(period).as_nanos() as f64);
    let ns = if px >= frame { frame * (px / frame).round() } else { frame / (frame / px).round() };
    Duration::from_nanos(ns.round() as u64)
}

/// A frame of a panel whose frame lasts `period`; zero, 60 Hz's.
fn panel_frame(period: Duration) -> Duration {
    if period.is_zero() {
        crate::pace::period(crate::pace::DEFAULT_HZ)
    } else {
        period
    }
}

/// Where the body's nodes were last drawn, in logical pixels.
#[derive(Default)]
struct Drawn {
    screen: String,
    width: f32,
    /// The body's top and bottom, and the soft keys' top.
    top: f32,
    bottom: f32,
    soft: f32,
    x: f32,
    w: f32,
    /// Each node's top and height.
    nodes: Vec<(f32, f32)>,
    /// A grid's columns, tile height and tile count.
    grids: Vec<Option<(usize, f32, usize)>>,
    /// Something over the body (a dialog, the idle or boot screen).
    covered: bool,
    /// A menu's or dialog's panel (x, y, w, h), its scrim's alpha, and
    /// whether it is a menu (rising from behind the soft keys).
    overlay: Option<((f32, f32, f32, f32), f32, bool)>,
    /// What is drawn besides the body, for a touch: the frame's title bar,
    /// the standby or boot screen, the overlay's kind and what in it a
    /// touch picks (an entry, a choice, a tile: where it is drawn).
    title: bool,
    idle: bool,
    boot: bool,
    overlay_kind: String,
    picks: Vec<Spot>,
    /// The on-screen keypad's keys: each one's cell (x, y, w, h, the gaps
    /// around the key in) and id.
    keys: Vec<((f32, f32, f32, f32), String)>,
}

/// Where an overlay's entry, choice or tile is drawn (x, y, w, h), and which.
type Spot = ((f32, f32, f32, f32), Pick);

/// What a touch picks in an overlay, by its index in the frame's overlay:
/// an entry of `items` (a menu's, the symbols), a button of `choices`, a
/// tile of `tiles` (a picker's).
#[derive(Debug, PartialEq, Clone, Copy)]
pub enum Pick {
    Item(usize),
    Choice(usize),
    Tile(usize),
}

/// What a touch is on (the renderer protocol's `hit`, 23-renderer-protocol.md §3).
#[derive(Debug, PartialEq)]
pub enum Hit {
    /// A soft key: 0, 1, 2 from left to right.
    Soft(usize),
    Status,
    Title,
    /// A candidate row of the input method, from the top.
    Ime(usize),
    /// A key of the on-screen keypad, by its id.
    Key(String),
    /// The body of the frame for this screen, on a node (and in a grid, its
    /// tile) or between them.
    Body(String, Option<(usize, usize)>),
    /// An overlay of this kind, on what it picks or elsewhere on it.
    Overlay(String, Option<Pick>),
    /// The dimmed screen around a menu or dialog of this kind.
    Outside(String),
    Idle,
    Boot,
}

impl Hit {
    pub fn json(&self) -> serde_json::Value {
        use serde_json::json;
        match self {
            Hit::Soft(i) => json!({"area": "soft", "soft": i}),
            Hit::Status => json!({"area": "status"}),
            Hit::Title => json!({"area": "title"}),
            Hit::Ime(r) => json!({"area": "ime", "row": r}),
            Hit::Key(id) => json!({"area": "keypad", "key": id}),
            Hit::Body(screen, None) => json!({"area": "body", "screen": screen}),
            Hit::Body(screen, Some((node, tile))) => json!({"area": "body", "screen": screen, "node": node, "tile": tile}),
            Hit::Overlay(kind, pick) => {
                let mut v = json!({"area": "overlay", "kind": kind});
                match pick {
                    Some(Pick::Item(i)) => v["item"] = json!(i),
                    Some(Pick::Choice(i)) => v["choice"] = json!(i),
                    Some(Pick::Tile(i)) => v["tile"] = json!(i),
                    None => {}
                }
                v
            }
            Hit::Outside(kind) => json!({"area": "outside", "kind": kind}),
            Hit::Idle => json!({"area": "idle"}),
            Hit::Boot => json!({"area": "boot"}),
        }
    }
}

/// What a click of the pointer means.
#[derive(Debug, PartialEq)]
pub enum Click {
    /// A body node (and in a grid, its tile): sent as "tap".
    Node(String, usize, usize),
    /// A key: a soft key, or OK where no node can be pointed at.
    Key(&'static str),
    Nothing,
}

/// What a click at (x, y) (logical pixels) does on the frame last drawn:
/// the soft keys are Options, OK and the page's own key, left to right; a
/// body node is tapped; over a dialog it is OK, as the left button was
/// before there was a pointer.
pub fn click(st: &State, x: f32, y: f32) -> Click {
    let d = &st.drawn;
    if y >= d.soft {
        return Click::Key(match x {
            x if x < d.width / 3.0 => "tab",
            x if x < d.width * 2.0 / 3.0 => "enter",
            _ => "f2",
        });
    }
    if d.covered {
        return Click::Key("enter");
    }
    match node_at(d, x, y) {
        Some((i, k)) => Click::Node(d.screen.clone(), i, k),
        None => Click::Nothing,
    }
}

/// The body node (and in a grid, its tile) drawn at (x, y), if any.
fn node_at(d: &Drawn, x: f32, y: f32) -> Option<(usize, usize)> {
    if y < d.top || y >= d.bottom {
        return None;
    }
    for (i, &(ny, nh)) in d.nodes.iter().enumerate() {
        if y < ny || y >= ny + nh {
            continue;
        }
        let Some(Some((cols, th, count))) = d.grids.get(i).copied() else {
            return Some((i, 0));
        };
        let col = (((x - d.x) / (d.w / cols as f32)).max(0.0) as usize).min(cols - 1);
        let k = ((y - ny) / th) as usize * cols + col;
        return (k < count).then_some((i, k));
    }
    None
}

/// What a touch at (x, y) (logical pixels) is on, in the frame last drawn.
/// Over a menu or dialog: what it picks there, its panel, the soft keys
/// under its scrim, or the screen around it; a full-screen overlay (the
/// viewfinder, a picker, an incoming call) covers the soft keys too.
pub fn hit(st: &State, x: f32, y: f32) -> Hit {
    let d = &st.drawn;
    let inside = |&(px, py, pw, ph): &(f32, f32, f32, f32)| x >= px && x < px + pw && y >= py && y < py + ph;
    let soft = || {
        Hit::Soft(match x {
            x if x < d.width / 3.0 => 0,
            x if x < d.width * 2.0 / 3.0 => 1,
            _ => 2,
        })
    };
    if d.boot {
        return Hit::Boot;
    }
    if !d.overlay_kind.is_empty() {
        let kind = d.overlay_kind.clone();
        if let Some((_, p)) = d.picks.iter().find(|(r, _)| inside(r)) {
            return Hit::Overlay(kind, Some(*p));
        }
        return match d.overlay {
            Some((panel, _, _)) if inside(&panel) => Hit::Overlay(kind, None),
            _ if y < STATUS_H => Hit::Status,
            Some(_) if y >= d.soft => soft(),
            Some(_) => Hit::Outside(kind),
            None => Hit::Overlay(kind, None),
        };
    }
    if y >= d.soft {
        return soft();
    }
    if y < STATUS_H {
        return Hit::Status;
    }
    if d.idle {
        return Hit::Idle;
    }
    if d.title && y < STATUS_H + TITLE_H {
        return Hit::Title;
    }
    if let Some((_, id)) = d.keys.iter().find(|(r, _)| inside(r)) {
        return Hit::Key(id.clone());
    }
    if d.bottom > d.top && y >= d.bottom {
        return Hit::Ime(((y - d.bottom) / IME_H) as usize);
    }
    Hit::Body(d.screen.clone(), node_at(d, x, y))
}

/// The pointer: an arrow with its tip at (x, y).
pub fn pointer(cv: &mut Canvas, x: f32, y: f32) {
    const ARROW: [(f32, f32); 7] = [(0.0, 0.0), (0.0, 16.0), (4.0, 12.4), (6.8, 18.6), (9.2, 17.6), (6.5, 11.6), (11.5, 11.6)];
    let pts: Vec<(f32, f32)> = ARROW.iter().map(|(dx, dy)| (x + dx, y + dy)).collect();
    cv.polygon(&pts, Rgb(0xff, 0xff, 0xff), Rgb(0x12, 0x12, 0x12), 1.1);
}

/// The geometry of the frame just laid out ("layout" message, R21), once
/// per change (with every_frame, once per frame): the body area's height,
/// each node's top and height, and the scroll offset (logical pixels).
pub fn take_layout(st: &mut State) -> Option<serde_json::Value> {
    if st.layout_sent {
        return None;
    }
    st.layout_sent = true;
    st.layout.clone()
}

/// The "layout" message of the frame just laid out, when there is one to
/// send: take_layout's geometry with the number of the frame it is of.
pub fn layout_msg(st: &mut State) -> Option<serde_json::Value> {
    let n = st.laid;
    take_layout(st).map(|l| serde_json::json!({"t": "layout", "n": n, "layout": l}))
}

/// Lays the frame out without painting (headless: the shell still learns
/// the geometry of every frame).
pub fn layout(cv: &mut Canvas, f: &Frame, st: &mut State) {
    set_theme(&f.theme, f.contrast);
    set_text(f);
    if f.boot.is_some() || f.idle.is_some() {
        return;
    }
    let bottom = body_bottom(cv, f);
    let top = if f.title.is_empty() { STATUS_H } else { STATUS_H + TITLE_H };
    arrange(cv, f, st, top, bottom);
}

/// More frames are due before the motion settles.
pub fn animating(st: &State) -> bool {
    let glides = st.grid.iter().chain(st.ime.iter().flatten()).any(|(_, g)| g.running(st.now));
    let bump = st.nudge(1.0).is_some();
    st.shown.running(st.now) || st.fade.running(st.now) || st.banner.running(st.now) || st.toast.running(st.now) || glides || bump || st.morphs.running(st.now) || st.reflow.running(st.now)
}

/// The panel off: rows moving are at their places, their picture let go.
pub fn release(st: &mut State) {
    st.reflow.since = None;
    st.moved_rows = None;
}

/// How many of `every` have passed from since to now.
fn ticks(since: Instant, now: Instant, every: Duration) -> u32 {
    (now.saturating_duration_since(since).as_nanos() / every.as_nanos()).min(u32::MAX as u128 - 1) as u32
}

/// When the next frame is due after now though nothing moves: the text
/// cursor shows or hides, a spinner's dot steps on, the charging battery
/// fills a step, the overlay's phase steps on, a marquee's text moves a
/// panel pixel or starts or ends its pause (only that little is painted
/// again).
pub fn next_tick(st: &State, now: Instant) -> Option<Instant> {
    let next = |since: Instant, every: Duration| since + every * (ticks(since, now, every) + 1);
    let marquee = |m: Marquee| now + crate::motion::marquee_at(now.saturating_duration_since(m.since), m.run, m.step).1;
    [
        st.caret.map(|(_, t)| next(t, CARET)),
        st.spin.map(|t| next(t, SPIN_STEP)),
        st.charge.map(|t| next(t, CHARGE_STEP)),
        st.phase.and_then(|(_, t)| match st.phase_run {
            Some(r) => r.next_move(t, now),
            None => Some(next(t, PHASE_STEP)),
        }),
        st.marquee.filter(|m| m.run > 0).map(marquee),
    ]
    .into_iter()
    .flatten()
    .min()
}

const CARET: Duration = Duration::from_millis(crate::motion::CARET_MS);
const SPIN_STEP: Duration = Duration::from_millis(crate::motion::SPIN_MS / crate::motion::SPIN_DOTS as u64);
const CHARGE_STEP: Duration = Duration::from_millis(crate::motion::CHARGE_MS);
const PHASE_STEP: Duration = Duration::from_millis(crate::motion::PHASE_MS);

/// Text as the frame has it: bold or not, the Han forms of its language
/// (the renderer's own when it names none).
fn set_text(f: &Frame) {
    crate::canvas::set_bold(f.bold);
    crate::canvas::set_han(Han::of(if f.lang.is_empty() { crate::i18n::lang() } else { &f.lang }));
}

pub fn draw(cv: &mut Canvas, f: &Frame, st: &mut State) {
    crate::canvas::next_frame();
    set_theme(&f.theme, f.contrast);
    set_text(f);
    (st.typed, st.spun, st.charged, st.phased, st.marqueed) = (false, false, false, false, false);
    let fresh = f.transition.as_ref().is_some_and(|t| t.n != st.tn);
    if let Some(t) = &f.transition {
        st.tn = t.n;
    }
    st.settled = f.motion == "off" || fresh || st.moving;
    st.morphs.begin(if st.settled { None } else { st.now }, f.motion == "reduced");
    cv.morphs = Some(std::mem::take(&mut st.morphs));
    draw_frame(cv, f, st);
    if let Some(mut m) = cv.morphs.take() {
        m.end();
        st.morphs = m;
    }
    if !st.typed {
        st.caret = None;
    }
    if !st.marqueed {
        st.marquee = None;
    }
    if !st.spun {
        st.spin = None;
    }
    if !st.charged {
        st.charge = None;
    }
    if !st.phased {
        (st.phase, st.phase_run) = (None, None);
    }
}

/// A test pattern: its colour on the whole panel, the grid's lines one
/// panel pixel wide on whole pixels (a dead pixel shows against them).
fn pattern(cv: &mut Canvas, p: &crate::frame::Pattern) {
    cv.rect(0.0, 0.0, cv.w, cv.h, Rgb::hex(&p.color).unwrap_or(Rgb(0, 0, 0)));
    let [cols, rows] = p.grid;
    if cols == 0 || rows == 0 {
        return;
    }
    let (scale, w, h) = (cv.s, cv.w, cv.h);
    let px = 1.0 / scale;
    let snap = |v: f32| (v * scale).floor() / scale;
    let (cw, ch) = (w / cols as f32, h / rows as f32);
    if let Some(mark) = Rgb::hex(&p.mark) {
        for &i in p.done.iter().filter(|&&i| i < cols * rows) {
            let (x0, y0) = (snap((i % cols) as f32 * cw), snap((i / cols) as f32 * ch));
            let (x1, y1) = (snap((i % cols + 1) as f32 * cw), snap((i / cols + 1) as f32 * ch));
            cv.rect(x0, y0, x1 - x0, y1 - y0, mark);
        }
    }
    let line = Rgb::hex(&p.line).unwrap_or(Rgb(255, 255, 255));
    for c in 0..=cols {
        cv.rect(snap(c as f32 * cw).min(w - px), 0.0, px, h, line);
    }
    for r in 0..=rows {
        cv.rect(0.0, snap(r as f32 * ch).min(h - px), w, px, line);
    }
}

fn draw_frame(cv: &mut Canvas, f: &Frame, st: &mut State) {
    cv.focus_box = None;
    st.drawn = Drawn {
        width: cv.w,
        soft: cv.h - SOFT_H,
        covered: f.overlay.is_some() || f.boot.is_some() || f.idle.is_some() || f.pattern.is_some(),
        title: !f.title.is_empty(),
        idle: f.idle.is_some(),
        boot: f.boot.is_some(),
        overlay_kind: f.overlay.as_ref().map(|o| o.kind.clone()).unwrap_or_default(),
        ..Drawn::default()
    };
    cv.clear(pal().bg);
    if let Some(b) = &f.boot {
        boot(cv, b);
        return;
    }
    if let Some(p) = &f.pattern {
        pattern(cv, p);
        return;
    }
    let mut bottom = body_bottom(cv, f);
    let fill = charge_fill(st, &f.status);
    if let Some(idle) = &f.idle {
        let charging = f.status.charging.then_some((fill, f.status.battery));
        idle_screen(cv, idle, STATUS_H, bottom, charging);
    } else {
        let top = if f.title.is_empty() { STATUS_H } else { STATUS_H + TITLE_H };
        body(cv, f, st, top, bottom);
        if !f.title.is_empty() {
            cv.rect(0.0, STATUS_H, cv.w, TITLE_H, pal().title);
            // A page still to come, or one waiting for a service, turns its
            // spinner where the title ends.
            let spinning = f.skeleton || f.busy;
            let spin = if spinning { 2.0 * SPIN_R + PAD } else { 0.0 };
            let t = cv.fit(Face::Bold, TITLE, &f.title, cv.w - 2.0 * PAD - spin);
            crate::morph::text(cv, crate::morph::key(&("title", &f.screen)), How::Digits, Face::Bold, TITLE, PAD, 0.0, STATUS_H + 3.5, &t, pal().fg);
            if spinning {
                spinner(cv, st, cv.w - PAD - SPIN_R, STATUS_H + TITLE_H / 2.0, pal().title);
            }
        }
    }
    // Highlights glide unless motion is off, as a list's focus does; banners
    // and the toast slide only with standard motion.
    let glide = if f.motion != "off" { st.now } else { None };
    let now = if f.motion.is_empty() { st.now } else { None };
    st.ime.resize(f.ime.len(), None);
    for (i, row) in f.ime.iter().enumerate() {
        ime_row(cv, row, bottom, &mut st.ime[i], i, glide);
        bottom += IME_H;
    }
    if let Some(k) = &f.keypad {
        st.drawn.keys = keypad(cv, k);
    }
    soft(cv, &f.soft);
    cv.top = true;
    status(cv, &f.status, fill);
    if !f.banner.is_empty() {
        st.banner_lines.clone_from(&f.banner);
    }
    st.banner.show(!f.banner.is_empty(), now);
    let p = st.banner.value(now);
    if p >= 1.0 {
        banner(cv, &st.banner_lines);
    } else if p > 0.0 {
        // Down from behind the status bar.
        let lines = st.banner_lines.clone();
        let from = banner_rect(cv, lines.len());
        let top = (STATUS_H * cv.s).ceil() as i32;
        let dy = -((from.y1 - top) as f32 * (1.0 - p)).round() as i32;
        let (pm, key) = sliding(cv, st, &("banner", &lines), |cv| banner(cv, &lines));
        cv.layer(pm, key, from, dy, (top, cv.size().1 as i32));
    }
    if let Some(o) = &f.overlay {
        let p = phase(st, o);
        // The menu's entry chosen scrolls its cut text as a focused row.
        let entry = o.items.iter().position(|it| it.sel && !it.header).filter(|_| o.kind == "menu");
        let key = entry.map(|i| key_of(&("menu", &o.title, i, &o.items[i].text, &o.items[i].key, cv.w.to_bits(), crate::canvas::bold_text())));
        if let Some(k) = key {
            cv.marquee = st.marquee_clock(k, glide, cv.s);
        }
        cv.phase_run = None;
        st.drawn.overlay = overlay(cv, o, p, &mut st.drawn.picks);
        st.phase_run = cv.phase_run.take().filter(|_| st.phased).map(|run| PhaseRun { start: o.phase, period: o.period, run, s: cv.s });
        if let Some(k) = key {
            st.marquee_drawn(k, cv);
        }
    }
    let bottom = body_bottom(cv, f);
    if !f.toast.is_empty() {
        st.toast_text.clone_from(&f.toast);
    }
    st.toast.show(!f.toast.is_empty(), now);
    let p = st.toast.value(now);
    if p >= 1.0 {
        toast(cv, &st.toast_text, bottom - 6.0);
    } else if p > 0.0 {
        // Up from behind the soft keys (or the candidate rows).
        let text = st.toast_text.clone();
        let from = toast_rect(cv, &text, bottom - 6.0);
        let end = (bottom * cv.s).floor() as i32;
        let dy = ((end - from.y0) as f32 * (1.0 - p)).round() as i32;
        let (pm, key) = sliding(cv, st, &("toast", &text, bottom.to_bits()), |cv| toast(cv, &text, bottom - 6.0));
        cv.layer(pm, key, from, dy, (0, end));
    }
    if p <= 0.0 && st.banner.value(now) <= 0.0 {
        st.sliding = Vec::new();
    }
    if f.secure && cv.mask_secure && f.idle.is_none() {
        cv.secure_mask(0.0, STATUS_H, cv.w, cv.h - STATUS_H);
    }
}

/// A banner or the toast drawn on its own (transparent) picture, to slide
/// it without drawing it again each step; kept while it shows.
fn sliding(cv: &Canvas, st: &mut State, what: &impl Hash, draw: impl FnOnce(&mut Canvas)) -> (Rc<Pixmap>, u64) {
    let mut h = std::collections::hash_map::DefaultHasher::new();
    what.hash(&mut h);
    (cv.size(), cv.s.to_bits(), format!("{:?}", pal().sheet), format!("{:?}", pal().fg), crate::canvas::bold_text(), crate::canvas::han()).hash(&mut h);
    let key = h.finish();
    if let Some((_, pm)) = st.sliding.iter().find(|(k, _)| *k == key) {
        return (pm.clone(), key);
    }
    let (w, ht) = cv.size();
    let mut lc = Canvas::new(w, ht, cv.s, cv.fonts);
    draw(&mut lc);
    let pm = Rc::new(lc.pm);
    st.sliding.truncate(1);
    st.sliding.insert(0, (key, pm.clone()));
    (pm, key)
}

/// The bytes of the banner's and the toast's pictures kept to slide, and
/// of the rows of a list moving.
pub fn sliding_bytes(st: &State) -> usize {
    st.sliding.iter().map(|(_, p)| p.data().len()).sum::<usize>() + st.moved_rows.as_ref().map_or(0, |m| m.pic.data().len())
}

fn banner_rect(cv: &Canvas, lines: usize) -> IRect {
    let (s, h) = (cv.s, 8.0 + 14.0 * lines as f32);
    IRect::around(PAD * s, (STATUS_H + 4.0) * s, (cv.w - PAD) * s, (STATUS_H + 4.0 + h) * s)
}

fn toast_rect(cv: &Canvas, text: &str, bottom: f32) -> IRect {
    let t = cv.fit(Face::Sans, SMALL, text, cv.w - 6.0 * PAD);
    let w = cv.measure(Face::Sans, SMALL, &t) + 20.0;
    let s = cv.s;
    IRect::around((cv.w - w) / 2.0 * s, (bottom - 22.0) * s, (cv.w + w) / 2.0 * s, (bottom - 2.0) * s)
}

/// Draws text centred across the screen, cut to fit; its width.
fn centered(cv: &mut Canvas, face: Face, size: f32, y: f32, text: &str, c: Rgb) -> f32 {
    let t = cv.fit(face, size, text, cv.w - 2.0 * PAD);
    let w = cv.measure(face, size, &t);
    cv.text(face, size, (cv.w - w) / 2.0, y, &t, c);
    w
}

/// The battery's fill: its level, and while charging (below full) filling
/// on from there to full in CHARGE_STEPS steps, CHARGE_MS each, and again;
/// at its level in snapshots.
fn charge_fill(st: &mut State, s: &Status) -> f32 {
    let level = s.battery.clamp(0, 100) as f32 / 100.0;
    if !s.charging || s.battery >= 100 {
        return level;
    }
    st.charged = true;
    let steps = crate::motion::CHARGE_STEPS;
    let k = match st.now {
        Some(now) => ticks(*st.charge.get_or_insert(now), now, CHARGE_STEP) % steps,
        None => 0,
    };
    level + (1.0 - level) * k as f32 / (steps - 1) as f32
}

/// A battery k times the status bar's (14 × 8) at (x, y), filled to fill.
#[allow(clippy::too_many_arguments)]
fn battery(cv: &mut Canvas, x: f32, y: f32, k: f32, fill: f32, c: Rgb, low: Rgb, bg: Rgb, level: i32) {
    cv.frame(x, y, 14.0 * k, 8.0 * k, 1.5 * k, 1.0 * k, c, bg);
    cv.rect(x + 14.0 * k, y + 2.5 * k, 1.5 * k, 3.0 * k, c);
    cv.rect(x + 2.0 * k, y + 2.0 * k, 10.0 * k * fill, 4.0 * k, if level <= 15 { low } else { c });
}

/// The charging sign: a lightning bolt h high, its box's top left at (x, y).
fn bolt(cv: &mut Canvas, x: f32, y: f32, h: f32, c: Rgb) {
    const BOLT: [(f32, f32); 6] = [(0.62, 0.0), (0.0, 0.58), (0.42, 0.58), (0.3, 1.0), (1.0, 0.38), (0.55, 0.38)];
    let w = h * 0.55;
    let pts: Vec<(f32, f32)> = BOLT.iter().map(|(px, py)| (x + px * w, y + py * h)).collect();
    cv.polygon(&pts, c, c, 0.2);
}

/// The status bar's mark of calls going over VoLTE.
const VOLTE: &str = "VoLTE";

/// The widest network speed the Shell writes: the bar keeps its room, so
/// the marks do not come and go as the speed changes.
const WIDEST_SPEED: &str = "999K/s";

/// The room left between the clock, the middle's text and the marks.
const STATUS_GAP: f32 = 4.0;

/// The Wi-Fi mark's width on the bar, with the gap to the mark right of it.
const WIFI_W: f32 = 20.0;

/// The status bar's marks that give way on a full bar, first to go first
/// (23-renderer-protocol.md §4). The battery, the signal and network,
/// Wi-Fi, the input method and the location in use always stay.
#[derive(Clone, Copy, PartialEq, Debug)]
enum Mark {
    Speed,
    Volte,
    Locked,
    Percent,
    Hotspot,
    Vpn,
    Sound,
}

const GIVE_WAY: [Mark; 7] = [Mark::Speed, Mark::Volte, Mark::Locked, Mark::Percent, Mark::Hotspot, Mark::Vpn, Mark::Sound];

/// What the status bar shows: the marks that fit, and the middle's text
/// (cut to its room, if it had to be) with its left edge.
#[derive(Debug)]
struct StatusLayout {
    shown: Vec<Mark>,
    mid: String,
    mid_x: f32,
}

/// A mark's width on the bar, 0 when it is off.
fn mark_w(cv: &Canvas, s: &Status, m: Mark) -> f32 {
    match m {
        Mark::Speed if !s.speed.is_empty() => cv.measure(Face::Sans, MICRO, &s.speed).max(cv.measure(Face::Sans, MICRO, WIDEST_SPEED)) + 4.0,
        Mark::Volte if s.volte => cv.measure(Face::Sans, MICRO, VOLTE) + 4.0,
        Mark::Locked if s.locked => 11.0,
        Mark::Percent if s.percent => cv.measure(Face::Bold, MICRO, &percent(s)) + 2.0,
        Mark::Hotspot if s.hotspot => 15.0,
        Mark::Vpn if s.vpn => 16.0,
        Mark::Sound => match s.sound.as_str() {
            "vibrate" => 16.0,
            "silent" => 13.0,
            _ => 0.0,
        },
        _ => 0.0,
    }
}

fn percent(s: &Status) -> String {
    format!("{}%", s.battery.clamp(0, 100))
}

/// The bar draws the Wi-Fi mark: the station is in a state it knows.
fn wifi_shown(s: &Status) -> bool {
    matches!(s.wifi.as_str(), "connected" | "connecting" | "no_internet")
}

/// Lays the bar out: the middle's text centred on the bar where the marks
/// leave it room, else between the clock and the marks; the marks giving
/// way in GIVE_WAY's order until it fits; a text too long even then cut.
fn status_layout(cv: &Canvas, s: &Status) -> StatusLayout {
    let clock = PAD + cv.measure(Face::Sans, CAPTION, &s.time);
    let mut stay = 16.0 + 16.0;
    if s.charging {
        stay += 6.0;
    }
    if !s.net.is_empty() {
        stay += cv.measure(Face::Bold, MICRO, &s.net) + 4.0;
    }
    if !s.ime.is_empty() {
        stay += cv.measure(Face::Bold, MICRO, &s.ime) + 4.0;
    }
    if s.location || s.location_bg {
        stay += 10.0;
    }
    if wifi_shown(s) {
        stay += WIFI_W;
    }
    let on: Vec<Mark> = GIVE_WAY.into_iter().filter(|m| mark_w(cv, s, *m) > 0.0).collect();
    // Where the marks shown start, from the right.
    let left = |shown: &[Mark]| cv.w - PAD - stay - shown.iter().map(|m| mark_w(cv, s, *m)).sum::<f32>();
    let give_way = |fits: &dyn Fn(f32) -> bool| (0..=on.len()).map(|k| &on[k..]).find(|shown| fits(left(shown))).map(<[Mark]>::to_vec);
    if s.mid.is_empty() {
        let shown = give_way(&|l| l - STATUS_GAP >= clock).unwrap_or_default();
        return StatusLayout { shown, mid: String::new(), mid_x: 0.0 };
    }
    let mw = cv.measure(Face::Bold, CAPTION, &s.mid);
    let centred = (cv.w - mw) / 2.0;
    let from = clock + STATUS_GAP;
    if let Some(shown) = give_way(&|l| centred >= from && centred + mw <= l - STATUS_GAP) {
        return StatusLayout { shown, mid: s.mid.clone(), mid_x: centred };
    }
    if let Some(shown) = give_way(&|l| from + mw <= l - STATUS_GAP) {
        let room = left(&shown) - STATUS_GAP - from;
        return StatusLayout { shown, mid: s.mid.clone(), mid_x: from + (room - mw) / 2.0 };
    }
    let room = (left(&[]) - STATUS_GAP - from).max(0.0);
    StatusLayout { shown: Vec::new(), mid: cv.fit(Face::Bold, CAPTION, &s.mid, room).into_owned(), mid_x: from }
}

fn status(cv: &mut Canvas, s: &Status, fill: f32) {
    let lay = status_layout(cv, s);
    let on = |m: Mark| lay.shown.contains(&m);
    cv.rect(0.0, 0.0, cv.w, STATUS_H, pal().bar);
    crate::morph::text(cv, crate::morph::key(&"status.time"), How::Digits, Face::Sans, CAPTION, PAD, 0.0, 2.0, &s.time, pal().fg);
    if !lay.mid.is_empty() {
        let c = match s.mid_kind.as_str() {
            "call" => pal().ok,
            "secure" => pal().trust,
            "mic" | "factory" | "location" => pal().warn,
            _ => pal().fg,
        };
        crate::morph::text(cv, crate::morph::key(&("status.mid", &s.mid_kind)), How::Digits, Face::Bold, CAPTION, lay.mid_x, 0.5, 2.0, &lay.mid, c);
    }
    // Right to left: battery and its percentage, signal bars, network,
    // VoLTE, Wi-Fi, VPN, input method, personal hotspot, sound mode,
    // location in use, padlock, network speed.
    let mut x = cv.w - PAD - 16.0;
    // The battery saver's colour stays on a low battery too, as iOS's.
    let (c, low) = if s.saver { (pal().warn, pal().warn) } else { (pal().fg, pal().danger) };
    battery(cv, x, 4.0, 1.0, fill, c, low, pal().bar, s.battery);
    if s.charging {
        x -= 6.0;
        bolt(cv, x, 3.0, 9.0, pal().fg);
    }
    if on(Mark::Percent) {
        let t = percent(s);
        let w = cv.measure(Face::Bold, MICRO, &t);
        x -= w + 2.0;
        crate::morph::text(cv, crate::morph::key(&"status.percent"), How::Digits, Face::Bold, MICRO, x, 1.0, 3.0, &t, pal().fg);
    }
    x -= 16.0;
    for i in 0..4 {
        let h = 3.0 + i as f32 * 2.2;
        let c = if i < s.signal { pal().fg } else { pal().line };
        cv.rect(x + i as f32 * 3.2, 12.0 - h, 2.2, h, c);
    }
    if !s.net.is_empty() {
        x -= cv.measure(Face::Bold, MICRO, &s.net) + 4.0;
        cv.text(Face::Bold, MICRO, x, 3.0, &s.net, pal().fg);
    }
    if on(Mark::Volte) {
        x -= cv.measure(Face::Sans, MICRO, VOLTE) + 4.0;
        cv.text(Face::Sans, MICRO, x, 3.0, VOLTE, pal().fg);
    }
    if wifi_shown(s) {
        x -= WIFI_W;
        wifi(cv, x + (WIFI_W - 4.0) / 2.0, s);
    }
    if on(Mark::Vpn) {
        x -= 16.0;
        key(cv, x + 2.0, pal().fg);
    }
    if !s.ime.is_empty() {
        x -= cv.measure(Face::Bold, MICRO, &s.ime) + 4.0;
        cv.text(Face::Bold, MICRO, x, 3.0, &s.ime, pal().fg);
    }
    if on(Mark::Hotspot) {
        x -= 15.0;
        hotspot(cv, x + 6.5, pal().accent);
    }
    if on(Mark::Sound) {
        x -= mark_w(cv, s, Mark::Sound);
        match s.sound.as_str() {
            "vibrate" => vibrate(cv, x + 7.0, pal().fg),
            _ => silent(cv, x + 5.5, pal().fg),
        }
    }
    if s.location || s.location_bg {
        x -= 10.0;
        // An app out of sight uses it: the colour of the other privacy
        // marks (the microphone's).
        pin(cv, x + 4.0, if s.location_bg { pal().warn } else { pal().accent });
    }
    if on(Mark::Locked) {
        x -= 11.0;
        cv.frame(x + 1.5, 2.5, 6.0, 7.0, 3.0, 1.2, pal().fg, pal().bar);
        cv.rect(x, 6.0, 9.0, 7.0, pal().fg);
    }
    if on(Mark::Speed) {
        x -= cv.measure(Face::Sans, MICRO, &s.speed) + 4.0;
        crate::morph::text(cv, crate::morph::key(&"status.speed"), How::Digits, Face::Sans, MICRO, x, 1.0, 3.0, &s.speed, pal().fg);
    }
}

/// Where the Wi-Fi fan's point is, from the bar's top.
const WIFI_Y: f32 = 12.5;

// wifi is the Wi-Fi mark centred on cx: a fan of a sector and three bands
// opening up from its point at WIFI_Y, 90 degrees wide, lit from the
// point as far as the bars (one at least on a network), the rest in the
// line colour; all dim while it connects; with an exclamation mark in the
// warning colour at its lower right where there is no way to the
// internet (Android's).
fn wifi(cv: &mut Canvas, cx: f32, s: &Status) {
    let (lit, unlit) = match s.wifi.as_str() {
        "connecting" => (0, pal().dim),
        _ => (s.wifi_signal.clamp(1, 4), pal().line),
    };
    fan(cv, cx, WIFI_Y, 1.0, lit, unlit);
    if s.wifi == "no_internet" {
        cv.rect(cx + 3.8, 5.2, 3.2, 7.8, pal().bar);
        cv.rect(cx + 4.6, 6.0, 1.6, 4.4, pal().warn);
        cv.rect(cx + 4.6, 11.2, 1.6, 1.5, pal().warn);
    }
}

/// The Wi-Fi fan's outer radius at the status bar's size.
const FAN_R: f32 = 2.5 + 2.6 * 3.0;

// fan is the status bar's Wi-Fi fan, `k` times its size, its point at
// (cx, py): the first `lit` of its sector and three bands in the text
// colour, the rest in `unlit`.
fn fan(cv: &mut Canvas, cx: f32, py: f32, k: f32, lit: i32, unlit: Rgb) {
    let half = std::f32::consts::FRAC_PI_4;
    let arc = |r: f32, j: i32| {
        let a = -half + half * j as f32 / 4.0;
        (cx + k * r * a.sin(), py - k * r * a.cos())
    };
    for i in 0..4 {
        let (r0, r1) = if i == 0 { (0.0, 2.6) } else { (1.0 + 2.6 * i as f32, 2.5 + 2.6 * i as f32) };
        let mut pts: Vec<(f32, f32)> = (0..=8).map(|j| arc(r1, j)).collect();
        if r0 > 0.0 {
            pts.extend((0..=8).rev().map(|j| arc(r0, j)));
        } else {
            pts.push((cx, py));
        }
        let c = if i < lit { pal().fg } else { unlit };
        cv.polygon(&pts, c, c, 0.2);
    }
}

// wifi_icon is a network row's icon in the size x size square at (x, y):
// the fan with the network's bars lit (none lit for none), and for a
// secured network a padlock at its lower right, cut out of the row's
// background `bg` (Android's list).
fn wifi_icon(cv: &mut Canvas, w: &crate::frame::WifiIcon, x: f32, y: f32, size: f32, bg: Rgb) {
    let k = size / 15.0;
    fan(cv, x + size / 2.0, y + (size + FAN_R * k) / 2.0, k, w.bars.clamp(0, 4), pal().line);
    if w.secured {
        let u = size / 20.0;
        cv.round(x + 12.0 * u, y + 9.0 * u, 8.0 * u, 11.0 * u, 2.0 * u, bg);
        cv.frame(x + 14.0 * u, y + 10.5 * u, 4.0 * u, 5.0 * u, 2.0 * u, 1.1 * u, pal().fg, bg);
        cv.round(x + 13.0 * u, y + 13.5 * u, 6.0 * u, 5.0 * u, 1.0 * u, pal().fg);
    }
}

// key is the VPN-up icon: a key lying flat, its bow at x.
fn key(cv: &mut Canvas, x: f32, c: Rgb) {
    cv.circle(x + 3.0, 8.0, 3.0, c);
    cv.circle(x + 3.0, 8.0, 1.2, pal().bar);
    cv.rect(x + 5.5, 7.3, 6.0, 1.5, c);
    cv.rect(x + 9.0, 8.8, 1.3, 2.0, c);
    cv.rect(x + 10.8, 8.8, 1.2, 1.5, c);
}

// pin is the location-in-use icon: a map pin centred on cx.
fn pin(cv: &mut Canvas, cx: f32, c: Rgb) {
    cv.circle(cx, 6.0, 3.4, c);
    cv.circle(cx, 6.0, 1.3, pal().bar);
    cv.rect(cx - 2.0, 8.6, 4.0, 1.2, c);
    cv.rect(cx - 1.2, 9.8, 2.4, 1.2, c);
    cv.rect(cx - 0.5, 11.0, 1.0, 1.4, c);
}

// hotspot is the personal hotspot's icon: a mast sending two waves,
// centred on cx.
fn hotspot(cv: &mut Canvas, cx: f32, c: Rgb) {
    for r in [6.0, 3.6] {
        cv.circle(cx, 7.5, r, c);
        cv.circle(cx, 7.5, r - 1.3, pal().bar);
    }
    cv.rect(cx - 6.5, 8.6, 13.0, 5.0, pal().bar);
    cv.circle(cx, 7.5, 1.5, c);
    cv.rect(cx - 0.6, 7.5, 1.2, 5.0, c);
}

// vibrate is the vibrate mode's icon: a phone between two shakes, centred
// on cx.
fn vibrate(cv: &mut Canvas, cx: f32, c: Rgb) {
    cv.frame(cx - 2.5, 2.5, 5.0, 9.5, 1.2, 1.1, c, pal().bar);
    for (dx, h) in [(4.0, 5.0), (6.0, 3.0)] {
        cv.rect(cx - dx - 1.0, 7.25 - h / 2.0, 1.0, h, c);
        cv.rect(cx + dx, 7.25 - h / 2.0, 1.0, h, c);
    }
}

// silent is the silent mode's icon: a bell struck through, centred on cx.
fn silent(cv: &mut Canvas, cx: f32, c: Rgb) {
    cv.circle(cx, 6.5, 3.5, c);
    cv.rect(cx - 3.5, 6.5, 7.0, 3.5, c);
    cv.rect(cx - 4.8, 10.0, 9.6, 1.2, c);
    cv.circle(cx, 12.0, 1.0, c);
    let slash = |w: f32| [(cx - 5.5, 2.0 - w), (cx - 5.5 + w, 2.0 - w), (cx + 5.5, 13.0 + w), (cx + 5.5 - w, 13.0 + w)];
    cv.polygon(&slash(1.6), pal().bar, pal().bar, 0.2);
    cv.polygon(&slash(0.8), c, c, 0.2);
}

fn soft(cv: &mut Canvas, labels: &[String; 3]) {
    let y = cv.h - SOFT_H;
    cv.rect(0.0, y, cv.w, SOFT_H, pal().bar);
    cv.rect(0.0, y, cv.w, 0.5, pal().line);
    let third = cv.w / 3.0;
    let label = |cv: &mut Canvas, i: usize, face: Face, x: f32, k: f32, t: &str| {
        crate::morph::text(cv, crate::morph::key(&("soft", i)), How::Fade, face, BODY, x, k, y + 3.5, t, pal().fg);
    };
    if !labels[0].is_empty() {
        let t = cv.fit(Face::Sans, BODY, &labels[0], third);
        label(cv, 0, Face::Sans, PAD, 0.0, &t);
    }
    if !labels[1].is_empty() {
        let t = cv.fit(Face::Bold, BODY, &labels[1], third);
        let w = cv.measure(Face::Bold, BODY, &t);
        label(cv, 1, Face::Bold, (cv.w - w) / 2.0, 0.5, &t);
    }
    if !labels[2].is_empty() {
        let t = cv.fit(Face::Sans, BODY, &labels[2], third);
        let w = cv.measure(Face::Sans, BODY, &t);
        label(cv, 2, Face::Sans, cv.w - PAD - w, 1.0, &t);
    }
}

/// A row of the on-screen keypad: a fingertip's height on the phone that
/// has one (9.5 mm on the OnePlus 6T's panel).
const KEY_H: f32 = 34.0;

/// Where the body ends: above the soft keys, the on-screen keypad and the
/// candidate rows.
fn body_bottom(cv: &Canvas, f: &Frame) -> f32 {
    cv.h - SOFT_H - f.keypad.as_ref().map_or(0.0, |k| KEY_H * k.rows.len() as f32) - IME_H * f.ime.len() as f32
}

/// Each key of keypad k on a screen w × h, with its cell (x, y, w, h): the
/// rows right above the soft keys, each row's keys sharing its width by
/// their shares (w, one key when 0). A key without an id is a gap: nothing
/// is drawn there, and a touch on it is on the keypad but no key.
type KeyCell<'a> = ((f32, f32, f32, f32), &'a crate::frame::KeypadKey);

fn key_cells(w: f32, h: f32, k: &Keypad) -> Vec<KeyCell<'_>> {
    let top = h - SOFT_H - KEY_H * k.rows.len() as f32;
    let share = |key: &crate::frame::KeypadKey| if key.w > 0.0 { key.w } else { 1.0 };
    let mut cells = Vec::new();
    for (r, row) in k.rows.iter().enumerate() {
        let unit = w / row.iter().map(share).sum::<f32>().max(1.0);
        let mut x = 0.0;
        for key in row {
            let kw = share(key) * unit;
            cells.push(((x, top + r as f32 * KEY_H, kw, KEY_H), key));
            x += kw;
        }
    }
    cells
}

/// The on-screen keypad: each key a rounded key cap in its cell, its label
/// and under it the smaller line (a digit's letters). Where the cells are,
/// for a touch.
fn keypad(cv: &mut Canvas, k: &Keypad) -> Vec<((f32, f32, f32, f32), String)> {
    let h = KEY_H * k.rows.len() as f32;
    let top = cv.h - SOFT_H - h;
    cv.rect(0.0, top, cv.w, h, pal().bar);
    cv.rect(0.0, top, cv.w, 0.5, pal().line);
    let mut cells = Vec::new();
    for ((x, y, w, kh), key) in key_cells(cv.w, cv.h, k) {
        cells.push(((x, y, w, kh), key.id.clone()));
        if key.id.is_empty() {
            continue;
        }
        let (cap, fg) = match key.style.as_str() {
            "ok" => (pal().accent, pal().bg),
            "fn" => (pal().title, pal().fg),
            "on" => (pal().title, pal().accent),
            _ => (pal().card, pal().fg),
        };
        cv.round(x + 2.0, y + 2.0, w - 4.0, kh - 4.0, R_S, cap);
        let (size, label) = key_label(cv, &key.label, if key.sub.is_empty() { TITLE } else { HEADLINE }, w - 6.0);
        let lw = cv.measure(Face::Bold, size, &label);
        let ly = if key.sub.is_empty() { y + (kh - size) / 2.0 - 1.5 } else { y + 2.0 };
        cv.text(Face::Bold, size, x + (w - lw) / 2.0, ly, &label, fg);
        if !key.sub.is_empty() {
            let sub = cv.fit(Face::Sans, MICRO, &key.sub, w - 6.0);
            let sw = cv.measure(Face::Sans, MICRO, &sub);
            cv.text(Face::Sans, MICRO, x + (w - sw) / 2.0, y + kh - MICRO - 6.5, &sub, pal().dim);
        }
    }
    cells
}

/// A key's label at size, or smaller down to CAPTION when it is wider than
/// max_w (a full keyboard's narrow keys), cut only past that.
fn key_label(cv: &Canvas, label: &str, size: f32, max_w: f32) -> (f32, String) {
    let mut size = size;
    for smaller in [SMALL, CAPTION] {
        if cv.measure(Face::Bold, size, label) <= max_w {
            break;
        }
        size = smaller.min(size);
    }
    (size, cv.fit(Face::Bold, size, label, max_w).into_owned())
}

/// Candidate row i at y. On the active row the highlight glides from
/// candidate to candidate (glide: what it glides over, and how), each
/// candidate's text as light as the highlight covers it meanwhile.
fn ime_row(cv: &mut Canvas, row: &ImeRow, y: f32, glide: &mut Option<(u64, Glide)>, i: usize, now: Option<Instant>) {
    cv.rect(0.0, y, cv.w, IME_H, pal().card);
    let mut cells = Vec::new();
    let mut x = PAD;
    for (i, item) in row.items.iter().enumerate() {
        let label = if row.numbered { format!("{} {}", i + 1, item) } else { item.clone() };
        let w = cv.measure(Face::Sans, BODY, &label) + 8.0;
        if x + w > cv.w - 12.0 {
            break;
        }
        cells.push((x, w, label));
        x += w + 2.0;
    }
    let sel = usize::try_from(row.sel).ok().filter(|_| row.active).and_then(|s| cells.get(s)).map(|&(x, w, _)| (x, w));
    let moving = match sel {
        Some(to) => {
            let key = key_of(&(i, &row.items, row.numbered));
            match glide {
                Some((k, g)) if *k == key => g.retarget(to, now),
                _ => *glide = Some((key, Glide::jump(to))),
            }
            glide.as_ref().and_then(|(_, g)| g.moving(now))
        }
        None => {
            *glide = None;
            None
        }
    };
    if let Some((hx, hw)) = moving.or(sel) {
        cv.round(hx, y + 2.0, hw, IME_H - 4.0, R_S, pal().accent);
    }
    // New candidates cross-fade over the ones they replace, each where it is.
    let shown = cells.iter().map(|c| c.2.as_str()).collect::<Vec<_>>().join("\u{1f}");
    let change = cv.morphs.as_mut().and_then(|m| m.at(crate::morph::key(&("ime", i)), &shown));
    let rows = (0.0, y, cv.w - 12.0, y + IME_H);
    for (k, (x, w, label)) in cells.iter().enumerate() {
        let c = match moving {
            Some((hx, hw)) => pal().fg.mix(pal().bg, ((hx + hw).min(x + w) - hx.max(*x)).max(0.0) / w),
            None if sel.is_some() && k as i32 == row.sel => pal().bg,
            None if row.active => pal().fg,
            None => pal().dim,
        };
        match &change {
            Some((_, e)) => cv.clipped_text(Face::Sans, BODY, x + 4.0, y + 2.5, label, c, rows, *e),
            None => _ = cv.text(Face::Sans, BODY, x + 4.0, y + 2.5, label, c),
        }
    }
    if let Some((old, e)) = &change {
        let mut x = PAD;
        for label in old.split('\u{1f}').filter(|l| !l.is_empty()) {
            cv.clipped_text(Face::Sans, BODY, x + 4.0, y + 2.5, label, if row.active { pal().fg } else { pal().dim }, rows, 1.0 - e);
            x += cv.measure(Face::Sans, BODY, label) + 10.0;
        }
    }
    if row.more {
        cv.text(Face::Bold, BODY, cv.w - 10.0, y + 2.5, "›", pal().dim);
    }
}

fn banner(cv: &mut Canvas, lines: &[String]) {
    let h = 8.0 + 14.0 * lines.len() as f32;
    cv.frame(PAD, STATUS_H + 4.0, cv.w - 2.0 * PAD, h, R_M, 1.0, pal().line, pal().sheet);
    cv.rect(PAD, STATUS_H + 7.0, 2.5, h - 6.0, pal().accent);
    for (i, l) in lines.iter().enumerate() {
        let face = if i == 0 { Face::Bold } else { Face::Sans };
        let t = cv.fit(face, SMALL, l, cv.w - 4.0 * PAD);
        cv.text(face, SMALL, PAD * 2.0, STATUS_H + 7.0 + 14.0 * i as f32, &t, if i == 0 { pal().fg } else { pal().dim });
    }
}

fn toast(cv: &mut Canvas, text: &str, bottom: f32) {
    let t = cv.fit(Face::Sans, SMALL, text, cv.w - 6.0 * PAD);
    let w = cv.measure(Face::Sans, SMALL, &t) + 20.0;
    // Inverted, so it stands out on any page.
    cv.round((cv.w - w) / 2.0, bottom - 22.0, w, 20.0, 10.0, pal().fg);
    cv.text(Face::Sans, SMALL, (cv.w - w) / 2.0 + 10.0, bottom - 19.0, &t, pal().bg);
}

fn boot(cv: &mut Canvas, b: &Boot) {
    let y = cv.h * 0.38;
    centered(cv, Face::Bold, BRAND, y, &b.brand, pal().fg);
    let w = cv.w * 0.5;
    let x = (cv.w - w) / 2.0;
    cv.round(x, y + 46.0, w, 4.0, 2.0, pal().line);
    cv.round(x, y + 46.0, w * b.progress.clamp(0.0, 1.0), 4.0, 2.0, pal().accent);
}

/// The standby screen; charging (the battery's fill and level), a big
/// battery under the date fills up as the status bar's does (the screen a
/// charger lights, 28-battery.md §1).
fn idle_screen(cv: &mut Canvas, idle: &Idle, top: f32, bottom: f32, charging: Option<(f32, i32)>) {
    let steps = 24;
    let band = (bottom - top) / steps as f32;
    let wallpaper = idle.wallpaper.as_ref().filter(|w| w.w > 0);
    if let Some(w) = wallpaper {
        // The picture covers the screen; a scrim from the top keeps the
        // clock and the lines readable on any photo.
        cv.image(w, 0.0, 0.0, cv.w, cv.h);
        cv.fade(0.0, top, cv.w, bottom - top, Rgb(0, 0, 0), 0.57, 0.12);
    } else {
        let (a, b) = pal().idle;
        for i in 0..steps {
            cv.rect(0.0, top + band * i as f32, cv.w, band + 0.5, a.mix(b, i as f32 / steps as f32));
        }
    }
    // Light text on a photo whatever the theme.
    let fg = if wallpaper.is_some() { Rgb(0xff, 0xff, 0xff) } else { pal().fg };
    let wide = cv.w > cv.h * 1.6;
    let col_w = if wide { cv.w / 2.0 } else { cv.w };
    let mut y = top + 10.0;
    let mid = |cv: &mut Canvas, what: &str, face: Face, size: f32, y: f32, t: &str, c: Rgb| {
        let t = cv.fit(face, size, t, col_w - 2.0 * PAD);
        let w = cv.measure(face, size, &t);
        crate::morph::text(cv, crate::morph::key(&("idle", what)), How::Digits, face, size, (col_w - w) / 2.0, 0.5, y, &t, c);
    };
    mid(cv, "operator", Face::Bold, TITLE, y, &idle.operator, fg);
    y += 22.0;
    mid(cv, "time", Face::Sans, DISPLAY, y, &idle.time, fg);
    y += 54.0;
    mid(cv, "date", Face::Sans, TITLE, y, &idle.date, fg);
    y += 26.0;
    if let Some((fill, level)) = charging {
        // Bolt, battery (twice the status bar's) and its percentage, centred.
        let t = format!("{}%", level.clamp(0, 100));
        let tw = cv.measure(Face::Bold, SMALL, &t);
        // Inside it, the gradient's band at its middle.
        let bg = if wallpaper.is_some() { Rgb(0, 0, 0) } else { pal().idle.0.mix(pal().idle.1, ((y + 8.0 - top) / band).floor() / steps as f32) };
        let x = (col_w - (9.0 + 31.0 + 6.0 + tw)) / 2.0;
        bolt(cv, x, y + 1.0, 14.0, fg);
        battery(cv, x + 9.0, y, 2.0, fill, fg, pal().danger, bg, level);
        crate::morph::text(cv, crate::morph::key(&("idle", "percent")), How::Digits, Face::Bold, SMALL, x + 46.0, 0.0, y + 0.5, &t, fg);
        y += 26.0;
    }
    let (lx, mut ly, lw) = if wide { (cv.w / 2.0 + PAD, top + 14.0, cv.w / 2.0 - 2.0 * PAD) } else { (PAD * 2.0, y, cv.w - 4.0 * PAD) };
    let foot = if idle.progress.is_some() { 26.0 } else { 16.0 };
    for l in &idle.lines {
        if ly + 22.0 > bottom - foot {
            break;
        }
        cv.round_a(lx, ly, lw, 20.0, R_M, if wallpaper.is_some() { Rgb(0, 0, 0) } else { fg }, if wallpaper.is_some() { 0.35 } else { 0.08 });
        let t = cv.fit(Face::Sans, SMALL, l, lw - 12.0);
        cv.text(Face::Sans, SMALL, lx + 6.0, ly + 3.5, &t, fg);
        ly += 24.0;
    }
    if let Some(p) = idle.progress {
        let (w, p) = (cv.w * 0.5, p.clamp(0.0, 1.0));
        let x = (cv.w - w) / 2.0;
        cv.round(x, bottom - 22.0, w, 4.0, 2.0, pal().line);
        if p > 0.0 {
            cv.round(x, bottom - 22.0, w * p, 4.0, 2.0, pal().accent);
        }
    }
    if !idle.hint.is_empty() {
        centered(cv, Face::Sans, CAPTION, bottom - 14.0, &idle.hint, if wallpaper.is_some() { fg } else { pal().dim });
    }
}

struct Arranged {
    heights: Vec<f32>,
    pos: Vec<f32>,
    total: f32,
    max_off: f32,
    /// How far a key frame's anchor moved the offset, with the rows above
    /// it: what shows does not move.
    shifted: f32,
}

/// Measures the body, moves the scroll target to keep the focus in view and
/// records the geometry for the shell.
fn arrange(cv: &mut Canvas, f: &Frame, st: &mut State, top: f32, bottom: f32) -> Arranged {
    let (x, w) = (PAD, cv.w - 2.0 * PAD);
    let area = bottom - top - 2.0 * GAP;
    let heights: Vec<f32> = f.body.iter().map(|n| node(cv, n, x, 0.0, w, area, false)).collect();
    let mut pos = Vec::with_capacity(heights.len());
    let mut total = 0.0;
    for h in &heights {
        pos.push(total);
        total += h + GAP;
    }
    st.moved = false;
    if st.screen != f.screen {
        st.screen = f.screen.clone();
        st.reflow.clear();
        st.moved_rows = None;
        st.rows.clear();
        st.offset = 0.0;
        st.held = None;
        st.shown.jump(0.0);
        (st.focus, st.old_focus) = (f.focus, -1);
        st.fade.jump(1.0);
        st.bump = None;
    }
    if f.focus != st.focus {
        (st.old_focus, st.focus) = (st.focus, f.focus);
        st.fade.jump(0.0);
        st.fade.retarget(1.0, st.now, FOCUS_MS);
        st.moved = true;
        st.bump = None;
    }
    let max_off = (total - area).max(0.0);
    let focus = f.focus;
    // A frame of an updated page keeps a node in place: under the finger
    // (held) and by keys (no offset) where it was last laid out, else
    // where the Shell says it showed. By keys the focus is kept in view
    // after, as ever.
    let anchor = f.scroll.anchor.filter(|a| a.node >= 0 && (a.node as usize) < pos.len() && a.y.is_finite()).map(|a| (a.node as usize, a.y));
    let row_key = |id: &str| (!id.is_empty()).then(|| key_of(&id));
    let dragged = f.scroll.offset.filter(|o| o.is_finite());
    let kept = anchor.filter(|_| st.held.is_some() || dragged.is_none()).and_then(|(k, _)| {
        let id = row_key(&f.body[k].id)?;
        st.rows.iter().find(|r| r.0 == id).map(|r| pos[k] - r.1)
    });
    let mut shifted = 0.0;
    if let Some(h) = st.held {
        let by = kept.unwrap_or(0.0);
        (st.held, st.anchored, st.offset) = (Some(h + by), st.anchored + by, h + by);
    } else if let Some(o) = dragged {
        st.offset = anchor.map_or(o, |(k, y)| pos[k] - y);
    } else if focus >= 0 && (focus as usize) < heights.len() {
        if let Some((k, y)) = anchor {
            let at = kept.map_or(pos[k] - y, |by| st.offset + by);
            (shifted, st.offset) = (at - st.offset, at);
        }
        let (mut fy, mut fh) = (pos[focus as usize], heights[focus as usize]);
        // In a grid only the selected row has to be in view.
        let n = &f.body[focus as usize];
        if n.kind == "grid" && n.sel >= 0 {
            let (row_y, row_h) = grid_row(n, w);
            fy += row_y;
            fh = row_h;
        }
        if fh > area {
            st.offset = fy + (fh - area) * f.scroll.frac.max(0.0);
        } else {
            st.offset = st.offset.min(fy).max(fy + fh - area);
        }
    } else if max_off > 0.0 {
        st.offset = f.scroll.pos.clamp(0.0, 1.0) * max_off;
    }
    st.offset = st.offset.clamp(0.0, max_off);
    // Only those about what shows: a frame's anchor is one that showed.
    let (lo, hi) = (st.offset - 2.0 * area, st.offset + 3.0 * area);
    st.rows.clear();
    st.rows.extend((0..pos.len()).filter(|&i| pos[i] + heights[i] >= lo && pos[i] <= hi).filter_map(|i| row_key(&f.body[i].id).map(|id| (id, pos[i]))));
    let at = [("area", area), ("offset", st.offset), ("top", top + GAP + lead(f, area, total)), ("left", x), ("width", w), ("content", total)];
    if f.keypad.is_none() && st.layout.as_ref().is_some_and(|l| laid_as(l, &f.screen, &at, &pos, &heights)) {
        if st.every_frame && st.laid != st.frame {
            (st.layout_sent, st.laid) = (false, st.frame);
        }
        return Arranged { heights, pos, total, max_off, shifted };
    }
    let nodes: Vec<serde_json::Value> = pos.iter().zip(&heights).map(|(y, h)| serde_json::json!({"y": y, "h": h})).collect();
    let mut geometry = serde_json::json!({"screen": f.screen, "area": area, "offset": st.offset, "top": top + GAP + lead(f, area, total),
        "left": x, "width": w, "content": total, "nodes": nodes});
    if let Some(k) = &f.keypad {
        let keys: Vec<serde_json::Value> = key_cells(cv.w, cv.h, k)
            .into_iter()
            .filter(|(_, key)| !key.id.is_empty())
            .map(|((kx, ky, kw, kh), key)| serde_json::json!({"id": key.id, "x": kx, "y": ky, "w": kw, "h": kh}))
            .collect();
        geometry["keys"] = serde_json::json!(keys);
    }
    if st.layout.as_ref() != Some(&geometry) || st.every_frame && st.laid != st.frame {
        (st.layout, st.layout_sent, st.laid) = (Some(geometry), false, st.frame);
    }
    Arranged { heights, pos, total, max_off, shifted }
}

/// Whether the geometry arrange records (no keypad's) would be layout,
/// told without making it: an idle step lays the body out as the last.
fn laid_as(layout: &serde_json::Value, screen: &str, at: &[(&str, f32)], pos: &[f32], heights: &[f32]) -> bool {
    let num = |v: Option<&serde_json::Value>, x: f32| x.is_finite() && v.and_then(serde_json::Value::as_f64) == Some(x as f64);
    let Some(m) = layout.as_object().filter(|m| m.len() == at.len() + 2) else { return false };
    let Some(nodes) = m.get("nodes").and_then(serde_json::Value::as_array).filter(|n| n.len() == pos.len()) else { return false };
    m.get("screen").and_then(serde_json::Value::as_str) == Some(screen)
        && at.iter().all(|(k, x)| num(m.get(*k), *x))
        && nodes.iter().zip(pos.iter().zip(heights)).all(|(n, (y, h))| n.as_object().is_some_and(|n| n.len() == 2 && num(n.get("y"), *y) && num(n.get("h"), *h)))
}

/// Where content that fits the body area starts in it: around the optical
/// centre (a little below the middle) or against the soft keys, as the
/// screen asks.
fn lead(f: &Frame, area: f32, total: f32) -> f32 {
    let spare = (area - total).max(0.0);
    match f.layout.as_str() {
        "center" => spare * 0.55,
        "bottom" => spare,
        _ => 0.0,
    }
}

fn body(cv: &mut Canvas, f: &Frame, st: &mut State, top: f32, bottom: f32) {
    let (x, w) = (PAD, cv.w - 2.0 * PAD);
    let area = bottom - top - 2.0 * GAP;
    let Arranged { heights, pos, total, max_off, shifted } = arrange(cv, f, st, top, bottom);
    // Under a finger the body follows it, with no glide behind. Where a
    // key frame's anchor moved the offset with the rows above it, what
    // shows does not move: a glide under way goes on as far moved, the
    // rows are at their places at once, and the focus, whose index moved
    // with them, neither fades nor slides.
    let anchored = shifted.abs() > 0.01;
    if st.held.is_some() || f.scroll.offset.is_some() {
        st.shown.jump(st.offset);
    } else {
        st.shown.shift(shifted);
        st.shown.retarget(st.offset, st.now, SCROLL_MS);
    }
    if anchored {
        st.fade.jump(1.0);
        st.moved = false;
    }
    // The body scrolls by whole panel rows: drawn once, it is copied up
    // or down (layers.rs).
    let s = cv.s;
    let rows_of = |off: f32| (off.clamp(0.0, max_off) * s).round() as i32;
    let dy = rows_of(st.shown.value(st.now));
    let offset = dy as f32 / s;
    let lead = lead(f, area, total);
    st.drawn.screen = f.screen.clone();
    (st.drawn.top, st.drawn.bottom, st.drawn.x, st.drawn.w) = (top, bottom, x, w);
    // What the last scroll goes over is drawn (and kept) from its start:
    // its steps paint nothing of the body. A long jump keeps only what
    // shows.
    let rows = ((top * s).floor() as i32, (bottom * s).ceil() as i32);
    let (a, b) = st.shown.ends();
    let (lo, hi) = (rows_of(a.min(b)).min(dy), rows_of(a.max(b)).max(dy));
    let (lo, hi) = if hi - lo > 2 * (rows.1 - rows.0) { (dy, dy) } else { (lo, hi) };
    let keep = (rows.0 + lo, rows.1 + hi);
    let (k0, k1) = (keep.0 as f32 / s, keep.1 as f32 / s);
    // Rows inserted, removed or moved go to their new places (reflow.rs),
    // meanwhile the focus neither fades nor slides.
    let live_rows = st.now.is_some() && f.motion.is_empty() && !st.settled && st.held.is_none() && f.scroll.offset.is_none() && !anchored;
    let base = top + GAP + lead;
    let laid: Vec<Row> = f
        .body
        .iter()
        .enumerate()
        .map(|(i, n)| {
            let (y, h, clips) = (base + pos[i], heights[i], cuts(n));
            let near = y + h >= k0 - area && y <= k1 + area;
            Row { id: &n.id, y, h, node: (live_rows && clips && near && !n.id.is_empty()).then(|| Rc::new(n.clone())), clips }
        })
        .collect();
    st.reflow.lay(laid, st.now, live_rows, GAP);
    let e = st.reflow.progress(st.now);
    let mut shown = vec![None; f.body.len()];
    let mut gone = Vec::new();
    if e < 1.0 {
        st.fade.jump(1.0);
        for sl in st.reflow.slots.iter().filter(|sl| sl.moves()) {
            let (lo, hi) = (sl.from.0.min(sl.to.0), (sl.from.0 + sl.from.1).max(sl.to.0 + sl.to.1));
            if hi < k0 || lo > k1 {
                continue;
            }
            match (sl.at, &sl.node) {
                (Some(i), _) => shown[i] = Some((sl.at_e(e), sl.way, (sl.from.0 - sl.to.0).abs())),
                (None, Some(n)) => gone.push((n.clone(), sl.at_e(e), sl.from.0, (sl.from.0 - sl.to.0).abs())),
                _ => {}
            }
        }
    } else {
        st.moved_rows = None;
    }
    let fade = st.fade.value(st.now);
    cv.caret = caret(st, f);
    let live = if f.motion != "off" { st.now } else { None };
    if let Some(b) = f.bump.as_ref().filter(|b| b.n != st.bumped) {
        st.bumped = b.n;
        // One knock at a time: a held key knocks again once it is back.
        if st.nudge(s).is_none() {
            st.bump = live.map(|t| (t, (b.dx.signum(), b.dy.signum())));
        }
    }
    let nudge = st.nudge(s);
    let glide = nudged(f, w, grid_glide(st, f, live), nudge);
    cv.begin_body();
    // Between two rows the highlight slides from one to the other; rows
    // draw no highlight of their own meanwhile (focus_mix < 0).
    let row = |i: i32| (i >= 0 && (i as usize) < f.body.len() && f.body[i as usize].kind == "item").then(|| (top + GAP + lead + pos[i as usize], heights[i as usize]));
    if st.moved {
        if let (Some(from), Some(to)) = (row(st.old_focus), row(st.focus)) {
            if !st.bar.running(st.now) {
                st.bar = Glide::jump(from);
            }
            st.bar.retarget(to, st.now);
        }
    }
    let slide = (fade < 1.0).then(|| row(st.old_focus).zip(row(st.focus))).flatten().map(|_| st.bar.at(st.now));
    // A bump nudges the sliding highlight, or the row's own (cv.nudge): one
    // drawn before the rows for it would put the list in another order,
    // and every row after it would be painted again (layers.rs).
    let (nx, ny) = nudge.filter(|_| fade >= 1.0 || slide.is_some()).unwrap_or_default();
    if let Some((y, h)) = slide {
        cv.round(x - 2.0 + nx, y + ny, w + 4.0, h, R_M, pal().focus);
        cv.round(x - 2.0 + nx, y + ny + 4.0, 2.5, h - 8.0, 1.25, pal().accent);
    }
    let mut movers = Vec::new();
    for (i, n) in f.body.iter().enumerate() {
        let y = top + GAP + lead + pos[i];
        st.drawn.nodes.push((y - offset, heights[i]));
        st.drawn.grids.push((n.kind == "grid").then(|| {
            let cols = n.columns.max(1) as usize;
            (cols, tile_height(&n.tiles, w / cols as f32), n.tiles.len())
        }));
        if i as i32 == f.focus {
            cv.focus_box = Some(match st.drawn.grids[i] {
                Some((cols, th, _)) if n.sel >= 0 => {
                    let (col, row) = (n.sel as usize % cols, n.sel as usize / cols);
                    let tw = w / cols as f32;
                    (x + col as f32 * tw, y - offset + row as f32 * th, tw, th)
                }
                _ => (x, y - offset, w, heights[i]),
            });
        }
        if let Some((at, way, far)) = shown[i] {
            if cuts(n) {
                movers.push(Mover { node: n, at, h: heights[i], phase: y, way, far });
            } else {
                (cv.focus_mix, cv.nudge) = (1.0, (0.0, 0.0));
                node(cv, n, x, at.0, w, area, true);
            }
            continue;
        }
        if y + heights[i] < k0 || y > k1 {
            continue;
        }
        if slide.is_none() && i as i32 == st.old_focus && fade < 1.0 && n.kind == "item" {
            cv.round(x - 2.0, y, w + 4.0, heights[i], R_M, pal().bg.mix(pal().focus, 1.0 - fade));
        }
        cv.focus_mix = match (i as i32 == st.focus, slide.is_some()) {
            (true, true) => -1.0,
            (true, false) => fade,
            _ => 1.0,
        };
        cv.nudge = if i as i32 == st.focus && slide.is_none() { (nx, ny) } else { (0.0, 0.0) };
        match glide {
            Some((g, at)) if g == i => {
                grid(cv, &n.tiles, n.columns, n.sel, x, y, w, true, Some(at));
            }
            _ => {
                // The focused row's text cut with an ellipsis scrolls into
                // view, unless a menu or dialog is over it.
                let marquee = (i as i32 == f.focus && n.kind == "item" && f.overlay.is_none()).then(|| {
                    let icon = !n.icon.is_empty() || !n.icon_image.is_empty() || n.image.is_some() || n.wifi.is_some();
                    key_of(&(&f.screen, i, &n.title, &n.text, &n.subtitle, &n.trailing, &n.badge, icon, cv.w.to_bits(), crate::canvas::bold_text()))
                });
                if let Some(k) = marquee {
                    cv.marquee = st.marquee_clock(k, live, cv.s);
                }
                node(cv, n, x, y, w, area, true);
                if let Some(k) = marquee {
                    st.marquee_drawn(k, cv);
                }
            }
        }
    }
    (cv.focus_mix, cv.nudge) = (1.0, (0.0, 0.0));
    for (n, at, phase, far) in &gone {
        movers.push(Mover { node: n, at: *at, h: node(cv, n, x, 0.0, w, area, false), phase: *phase, way: Way::Gone, far: *far });
    }
    if !movers.is_empty() {
        // Over the rows it passes, the one going farthest; the focus's on top.
        let order = |m: &Mover| (m.node.focused, m.far);
        movers.sort_by(|a, b| order(a).partial_cmp(&order(b)).unwrap_or(std::cmp::Ordering::Equal));
        lay_rows(cv, st, &movers, x, w, area);
    }
    cv.end_body(dy, rows, keep, pal().bg);
    // Content scrolled under the bars is covered by them; under the soft
    // keys and candidate rows too.
    cv.rect(0.0, bottom, cv.w, cv.h - bottom, pal().bar);
    if max_off > 0.0 {
        scroll_bar(cv, top, bottom, area / total, offset / max_off);
    }
    if f.skeleton {
        skeleton(cv, x, top + GAP, w, bottom);
    } else if !f.loading.is_empty() {
        let y = (top + bottom) / 2.0 - 8.0;
        spinner(cv, st, cv.w / 2.0, y - 2.0 * SPIN_R, pal().bg);
        centered(cv, Face::Sans, BODY, y, &f.loading, pal().dim);
    }
}

/// Whether a node's row is drawn once and cut to its slot as it moves
/// (reflow.rs); others (a field, a grid, a picture, a page) are drawn
/// again where they are each step, and only ever move.
fn cuts(n: &Node) -> bool {
    matches!(n.kind.as_str(), "item" | "bubble" | "text" | "section" | "button" | "progress") && n.image.is_none()
}

/// What a row draws, for telling apart the pictures of moving rows.
fn node_key(n: &Node) -> u64 {
    key_of(&((&n.id, &n.kind, &n.style, &n.text, &n.title, &n.subtitle), (&n.trailing, &n.badge, &n.icon, &n.icon_image, &n.label, &n.value, &n.wifi), (n.out, n.focused, n.fraction.to_bits())))
}

/// A row of the body moving (reflow.rs): what it shows, its slot now (top
/// and height), its height laid out, the top whose panel pixel phase it
/// is drawn with, how it moves and how far.
struct Mover<'a> {
    node: &'a Node,
    at: (f32, f32),
    h: f32,
    phase: f32,
    way: Way,
    far: f32,
}

/// Rows moving, drawn once onto a picture the screen's size (stacked,
/// each at the phase it has where it ends, on the page's colour, so one
/// passing over another hides it) and laid on where each shows,
/// by whole panel rows, cut to its slot as it opens or closes; a new
/// bubble rises into its slot from the slot's bottom as it opens. One
/// that does not fit on the picture is drawn where it shows.
fn lay_rows(cv: &mut Canvas, st: &mut State, rows: &[Mover], x: f32, w: f32, area: f32) {
    const MARGIN: i32 = 2;
    let s = cv.s;
    let (pw, ph) = cv.size();
    let mut h = std::collections::hash_map::DefaultHasher::new();
    ((pw, ph, s.to_bits(), x.to_bits(), w.to_bits(), area.to_bits()), format!("{:?}", pal().sheet), cv.mask_secure, crate::canvas::bold_text(), crate::canvas::han()).hash(&mut h);
    for r in rows {
        (node_key(r.node), r.phase.to_bits(), r.h.to_bits()).hash(&mut h);
    }
    let key = h.finish();
    if st.moved_rows.as_ref().is_none_or(|m| m.key != key) {
        st.moved_rows = None;
        let mut lc = Canvas::new(pw, ph, s, cv.fonts);
        lc.mask_secure = cv.mask_secure;
        let mut at = Vec::with_capacity(rows.len());
        let mut used = 0;
        for r in rows {
            let frac = r.phase * s - (r.phase * s).floor();
            let top = used + MARGIN;
            let end = top + (frac + r.h * s).ceil() as i32 + MARGIN;
            if end > ph as i32 {
                at.push(None);
                continue;
            }
            let y = (top as f32 + frac) / s;
            lc.rect(0.0, y, lc.w, r.h, pal().bg);
            node(&mut lc, r.node, x, y, w, area, true);
            at.push(Some((IRect::new(0, used, pw as i32, end), top as f32 + frac)));
            used = end;
        }
        st.moved_rows = Some(MovedRows { key, pic: Rc::new(lc.pm), at });
    }
    let Some(MovedRows { key, pic, at }) = st.moved_rows.as_ref() else { return };
    for (r, a) in rows.iter().zip(at) {
        let content = if r.way == Way::Came && r.node.kind == "bubble" { r.at.0 + r.h - r.at.1.max(0.0) } else { r.at.0 };
        let Some((from, top)) = a else {
            node(cv, r.node, x, content, w, area, true);
            continue;
        };
        let cut = r.way != Way::Stays || (r.at.1 - r.h).abs() > 0.01;
        let clip = if cut { ((r.at.0 * s).round() as i32, ((r.at.0 + r.at.1.max(0.0)) * s).round() as i32) } else { (i32::MIN / 2, i32::MAX / 2) };
        if clip.0 < clip.1 {
            cv.layer(pic.clone(), *key, *from, (content * s - top).round() as i32, clip);
        }
    }
}

/// Says there is more above or below: a bar at the right edge between top
/// and bottom, as long as the part shown is of the whole (at least 12),
/// as far down as at (0 at the top, 1 at the end).
fn scroll_bar(cv: &mut Canvas, top: f32, bottom: f32, part: f32, at: f32) {
    let track = bottom - top - 4.0;
    let len = (part * track).max(12.0);
    let y = top + 2.0 + (track - len) * at;
    cv.round(cv.w - 3.0, y, 2.0, len, 1.0, pal().line);
}

/// Whether the focused field shows its text cursor: on a live display it
/// blinks (CARET_MS on, CARET_MS off), shown again at once when what is
/// typed or where changes; under a menu or dialog, and in snapshots, it
/// is always shown.
fn caret(st: &mut State, f: &Frame) -> bool {
    let field = usize::try_from(f.focus).ok().and_then(|i| f.body.get(i)).filter(|n| n.kind == "input" && n.focused && f.overlay.is_none());
    let Some(n) = field else { return true };
    st.typed = true;
    let Some(now) = st.now else { return true };
    let mut h = std::collections::hash_map::DefaultHasher::new();
    (&f.screen, f.focus, &n.value, &n.preedit, n.caret_back, &n.selection).hash(&mut h);
    let key = h.finish();
    let since = match st.caret {
        Some((k, t)) if k == key => t,
        _ => {
            st.caret = Some((key, now));
            now
        }
    };
    ticks(since, now, CARET).is_multiple_of(2)
}

/// A spinner's radius (logical pixels).
const SPIN_R: f32 = 5.0;

/// A spinner centred on (cx, cy) over bg: SPIN_DOTS dots in a ring, the
/// brightest one stepping on round it, a turn in SPIN_MS (still in
/// snapshots).
fn spinner(cv: &mut Canvas, st: &mut State, cx: f32, cy: f32, bg: Rgb) {
    let dots = crate::motion::SPIN_DOTS;
    let head = match st.now {
        Some(now) => ticks(*st.spin.get_or_insert(now), now, SPIN_STEP) % dots,
        None => 0,
    };
    st.spun = true;
    for i in 0..dots {
        let a = std::f32::consts::TAU * i as f32 / dots as f32 - std::f32::consts::FRAC_PI_2;
        let behind = (head + dots - i) % dots;
        let c = bg.mix(pal().fg, 1.0 - 0.8 * behind as f32 / dots as f32);
        cv.circle(cx + (SPIN_R - 1.3) * a.cos(), cy + (SPIN_R - 1.3) * a.sin(), 1.3, c);
    }
}

/// An app's page before it has sent one (37-motion.md §3): under its
/// title, the shapes of list rows, so opening it shows at once where its
/// content will be.
fn skeleton(cv: &mut Canvas, x: f32, top: f32, w: f32, bottom: f32) {
    const SHARE: [f32; 6] = [0.62, 0.45, 0.7, 0.52, 0.38, 0.66];
    let mut y = top;
    for i in 0.. {
        if y + 36.0 > bottom {
            break;
        }
        cv.round(x + 5.0, y + 8.0, 20.0, 20.0, R_S, pal().line);
        cv.round(x + 31.0, y + 8.0, (w - 37.0) * SHARE[i % 6], 8.0, 4.0, pal().line);
        cv.round(x + 31.0, y + 21.0, (w - 37.0) * SHARE[(i + 3) % 6] * 0.6, 6.0, 3.0, pal().line);
        y += 36.0 + GAP;
    }
}

fn style_color(style: &str) -> Rgb {
    match style {
        "dim" => pal().dim,
        "accent" => pal().accent,
        "ok" => pal().ok,
        "warn" => pal().warn,
        "title" => pal().fg,
        _ => pal().fg,
    }
}

fn icon_color(icon: &str) -> Rgb {
    let palette = [pal().accent, pal().ok, pal().warn, Rgb(0xb0, 0x7c, 0xff), Rgb(0x3c, 0xc8, 0xc8), pal().danger];
    let h = icon.chars().fold(0u32, |a, c| a.wrapping_mul(31).wrapping_add(c as u32));
    palette[(h as usize) % palette.len()]
}

/// The app icon: its PNG when it has one, else its glyph on a colour tile.
fn glyph_icon(cv: &mut Canvas, image: &str, icon: &str, x: f32, y: f32, size: f32, draw: bool) {
    if !draw || (image.is_empty() && icon.is_empty()) {
        return;
    }
    if cv.icon(image, x, y, size) {
        return;
    }
    cv.round(x, y, size, size, size * 0.24, icon_color(icon));
    let g: String = icon.chars().take(1).collect();
    let fs = size * 0.55;
    let w = cv.measure(Face::Bold, fs, &g);
    cv.text(Face::Bold, fs, x + (size - w) / 2.0, y + (size - fs * 1.45) / 2.0, &g, Rgb(0xff, 0xff, 0xff));
}

/// Text of body node n (`what` of it), drawn as cv.text draws it at x;
/// changing in place, it morphs (`how`, the anchor k: morph::draw), told
/// apart from frame to frame by the node's id (a calculator's display by
/// its style). Returns its width.
#[allow(clippy::too_many_arguments)]
fn node_text(cv: &mut Canvas, n: &Node, what: &str, how: How, face: Face, size: f32, x: f32, k: f32, y: f32, t: &str, c: Rgb) -> f32 {
    if n.id.is_empty() && n.style != "display" {
        return cv.text(face, size, x, y, t, c);
    }
    crate::morph::text(cv, crate::morph::key(&(&n.id, &n.kind, &n.style, n.focused, what)), how, face, size, x, k, y, t, c)
}

/// Lays out (and with draw, paints) one node; returns its height.
fn node(cv: &mut Canvas, n: &Node, x: f32, y: f32, w: f32, area: f32, draw: bool) -> f32 {
    match n.kind.as_str() {
        // Without a title: the gap between groups of rows (a list's blocks).
        "section" if n.text.is_empty() => {
            if draw {
                cv.rect(x, y + 4.5, w, 0.5, pal().line);
            }
            SECTION_GAP
        }
        "section" => {
            if draw {
                let tw = node_text(cv, n, "text", How::Digits, Face::Bold, CAPTION, x, 0.0, y + 3.0, &n.text, pal().dim);
                cv.rect(x + tw + 6.0, y + 9.0, (w - tw - 6.0).max(0.0), 0.5, pal().line);
            }
            17.0
        }
        "item" => item(cv, n, x, y, w, draw),
        "input" => input(cv, n, x, y, w, draw),
        "button" => {
            if draw {
                let (bg, fg) = if n.focused { (pal().accent, pal().bg) } else { (pal().card, pal().fg) };
                cv.round(x, y, w, 26.0, R_M, bg);
                let label = [&n.title, &n.label, &n.text].into_iter().find(|s| !s.is_empty()).cloned().unwrap_or_default();
                let t = cv.fit(Face::Bold, BODY, &label, w - 12.0);
                let tw = cv.measure(Face::Bold, BODY, &t);
                node_text(cv, n, "label", How::Fade, Face::Bold, BODY, x + (w - tw) / 2.0, 0.5, y + 5.0, &t, fg);
            }
            26.0
        }
        "progress" => {
            let label = if n.label.is_empty() { &n.text } else { &n.label };
            let lh = if label.is_empty() && n.trailing.is_empty() { 0.0 } else { 15.0 };
            if draw {
                // The note at the right of the label's line, as an item's
                // trailing value; when the two do not fit, each keeps at
                // least half the line.
                let room = if label.is_empty() || n.trailing.is_empty() { w } else { w - 6.0 };
                let note = cv.fit(Face::Sans, CAPTION, &n.trailing, (room - cv.measure(Face::Sans, SMALL, label)).max(room / 2.0));
                let nw = cv.measure(Face::Sans, CAPTION, &note);
                if !label.is_empty() {
                    let t = cv.fit(Face::Sans, SMALL, label, room - nw);
                    node_text(cv, n, "label", How::Digits, Face::Sans, SMALL, x, 0.0, y, &t, pal().dim);
                }
                if !note.is_empty() {
                    node_text(cv, n, "note", How::Digits, Face::Sans, CAPTION, x + w - nw, 1.0, y + 1.0, &note, pal().dim);
                }
                cv.round(x, y + lh + 2.0, w, 5.0, 2.5, pal().line);
                cv.round(x, y + lh + 2.0, w * n.fraction.clamp(0.0, 1.0), 5.0, 2.5, pal().accent);
            }
            lh + 9.0
        }
        "image" | "media" => picture(cv, n, x, y, w, area, draw),
        "doc" => doc(cv, n, x, y, w, draw),
        "grid" => grid(cv, &n.tiles, n.columns, n.sel, x, y, w, draw, None),
        "bubble" => bubble(cv, n, x, y, w, area, draw),
        _ => {
            // text, and any kind a newer shell sends: its words, never nothing.
            let text = if n.text.is_empty() { &n.title } else { &n.text };
            if n.style == "display" {
                // One line, as large as the width allows (up to 40), right
                // aligned like a calculator's display.
                let size = (w / cv.measure(Face::Sans, 1.0, text).max(0.1) * 0.95).clamp(DISPLAY_MIN, DISPLAY);
                let t = cv.fit(Face::Sans, size, text, w);
                if draw {
                    let tw = cv.measure(Face::Sans, size, &t);
                    node_text(cv, n, &size.to_bits().to_string(), How::Digits, Face::Sans, size, x + w - tw, 1.0, y + 2.0, &t, pal().fg);
                }
                return size * 1.45 + 6.0;
            }
            let (face, size) = match n.style.as_str() {
                "big" => (Face::Sans, LARGE),
                "title" => (Face::Bold, TITLE),
                "dim" => (Face::Sans, SMALL),
                _ => (Face::Sans, BODY),
            };
            let lh = size * 1.5;
            let lines = cv.wrap(face, size, text, w);
            if draw {
                for (i, l) in lines.iter().enumerate() {
                    let ly = y + lh * i as f32 + (lh - size * 1.45) / 2.0;
                    let what = i.to_string();
                    if n.style == "big" {
                        let lw = cv.measure(face, size, l);
                        node_text(cv, n, &what, How::Digits, face, size, x + (w - lw) / 2.0, 0.5, ly, l, pal().fg);
                    } else {
                        node_text(cv, n, &what, How::Digits, face, size, x, 0.0, ly, l, style_color(&n.style));
                    }
                }
            }
            lh * lines.len() as f32
        }
    }
}

fn item(cv: &mut Canvas, n: &Node, x: f32, y: f32, w: f32, draw: bool) -> f32 {
    let title = if n.title.is_empty() { &n.text } else { &n.title };
    // A picture of the item's (a contact's photo) takes the icon's place.
    let photo = n.image.as_ref().filter(|i| i.w > 0 && i.h > 0);
    let has_icon = photo.is_some() || !n.icon.is_empty() || !n.icon_image.is_empty() || n.wifi.is_some();
    let h = if n.subtitle.is_empty() { 26.0 } else { 36.0 };
    if !draw {
        return h;
    }
    let mut bg = pal().bg;
    if n.focused && cv.focus_mix >= 0.0 {
        let (nx, ny) = cv.nudge;
        bg = pal().bg.mix(pal().focus, cv.focus_mix);
        cv.round(x - 2.0 + nx, y + ny, w + 4.0, h, R_M, bg);
        cv.round(x - 2.0 + nx, y + ny + 4.0, 2.5, h - 8.0, 1.25, pal().bg.mix(pal().accent, cv.focus_mix));
    }
    let mut tx = x + 6.0;
    if has_icon {
        match (photo, &n.wifi) {
            (Some(img), _) => {
                cv.image(img, x + 5.0, y + (h - 20.0) / 2.0, 20.0, 20.0);
            }
            (None, Some(wf)) => wifi_icon(cv, wf, x + 5.0, y + (h - 20.0) / 2.0, 20.0, bg),
            (None, None) => glyph_icon(cv, &n.icon_image, &n.icon, x + 5.0, y + (h - 20.0) / 2.0, 20.0, true),
        }
        tx = x + 31.0;
    }
    let mut right = x + w - 4.0;
    if !n.badge.is_empty() {
        let bw = cv.measure(Face::Bold, MICRO, &n.badge) + 8.0;
        right -= bw;
        cv.round(right, y + (h - 13.0) / 2.0, bw, 13.0, 6.5, pal().accent);
        node_text(cv, n, "badge", How::Digits, Face::Bold, MICRO, right + 4.0, 1.0, y + (h - 13.0) / 2.0 + 1.0, &n.badge, pal().bg);
        right -= 4.0;
    }
    if !n.trailing.is_empty() {
        let t = cv.fit(Face::Sans, CAPTION, &n.trailing, w * 0.4);
        let tw = cv.measure(Face::Sans, CAPTION, &t);
        right -= tw;
        node_text(cv, n, "trailing", How::Digits, Face::Sans, CAPTION, right, 1.0, y + if n.subtitle.is_empty() { 6.5 } else { 4.0 }, &t, pal().dim);
        right -= 6.0;
    }
    let face = if n.focused { Face::Bold } else { Face::Sans };
    let (ty, tw, sw) = (y + if n.subtitle.is_empty() { 5.0 } else { 3.0 }, right - tx, x + w - 4.0 - tx);
    let hid = [hidden(cv, face, TITLE, title, tw), hidden(cv, Face::Sans, CAPTION, &n.subtitle, sw)];
    let k = scrolled(cv, hid[0].max(hid[1]));
    if k.min(hid[0]) == 0 {
        let t = cv.fit(face, TITLE, title, tw);
        node_text(cv, n, "title", How::Digits, face, TITLE, tx, 0.0, ty, &t, pal().fg);
    } else {
        scroll_line(cv, face, TITLE, title, (tx, ty, tw), pal().fg, k, hid[0], (y, y + h));
    }
    if !n.subtitle.is_empty() {
        if k.min(hid[1]) == 0 {
            let s = cv.fit(Face::Sans, CAPTION, &n.subtitle, sw);
            node_text(cv, n, "subtitle", How::Digits, Face::Sans, CAPTION, tx, 0.0, y + 20.0, &s, pal().dim);
        } else {
            scroll_line(cv, Face::Sans, CAPTION, &n.subtitle, (tx, y + 20.0, sw), pal().dim, k, hid[1], (y, y + h));
        }
    }
    h
}

/// How many panel pixels text is wider than w where the marquee's clock
/// runs (cv.marquee): how far it scrolls to show its end.
fn hidden(cv: &Canvas, face: Face, size: f32, text: &str, w: f32) -> u32 {
    if cv.marquee.is_none() || text.is_empty() {
        return 0;
    }
    let over = cv.measure(face, size, text) - w;
    if over > 0.0 { (over * cv.s).ceil() as u32 } else { 0 }
}

/// How many panel pixels a marquee `run` pixels long has scrolled by the
/// canvas's clock (0: its text shows cut, as without one); the run is
/// kept for next_tick.
fn scrolled(cv: &mut Canvas, run: u32) -> u32 {
    let Some((e, step)) = cv.marquee else { return 0 };
    cv.marquee_run = cv.marquee_run.max(run);
    if run == 0 {
        return 0;
    }
    crate::motion::marquee_at(e, run, step).0
}

/// A line of text at (x, y) shown in w, k of its `hid` hidden panel pixels
/// scrolled into view: clipped to w and rows, its edges fading where text
/// is hidden beyond them (fully MARQUEE_FADE in).
#[allow(clippy::too_many_arguments)]
fn scroll_line(cv: &mut Canvas, face: Face, size: f32, text: &str, (x, y, w): (f32, f32, f32), c: Rgb, k: u32, hid: u32, rows: (f32, f32)) {
    let (s, k, fade) = (cv.s, k.min(hid), crate::motion::MARQUEE_FADE);
    let edges = ((k as f32 / s).min(fade), ((hid - k) as f32 / s).min(fade));
    cv.marquee_text(face, size, x - k as f32 / s, y, text, c, (x, rows.0, x + w, rows.1), edges);
}

fn input(cv: &mut Canvas, n: &Node, x: f32, y: f32, w: f32, draw: bool) -> f32 {
    let lh = if n.label.is_empty() { 0.0 } else { 14.0 };
    if !draw {
        return lh + 26.0;
    }
    if !n.label.is_empty() {
        cv.text(Face::Sans, CAPTION, x, y, &n.label, pal().dim);
    }
    let by = y + lh;
    cv.frame(x, by, w, 26.0, 5.0, if n.focused { 1.5 } else { 1.0 }, if n.focused { pal().accent } else { pal().line }, pal().card);
    let mut tx = x + 7.0;
    let value: Vec<char> = if n.secret { vec!['•'; n.value.chars().count()] } else { n.value.chars().collect() };
    if value.is_empty() && n.preedit.is_empty() {
        let p = cv.fit(Face::Sans, BODY, &n.placeholder, w - 14.0);
        cv.text(Face::Sans, BODY, tx, by + 5.5, &p, pal().dim);
    } else {
        // Keep the caret in view: it is where typing happens.
        let caret = value.len().saturating_sub(n.caret_back);
        let part = |a: usize, b: usize| value[a.min(b)..b].iter().collect::<String>();
        let mut start = 0;
        while start < caret && cv.measure(Face::Sans, BODY, &part(start, caret)) + cv.measure(Face::Sans, BODY, &n.preedit) > w - 18.0 {
            start += 1;
        }
        if let [from, to] = n.selection[..] {
            let (a, b) = (from.clamp(start, value.len()), to.clamp(start, value.len()));
            if a < b {
                let sx = tx + cv.measure(Face::Sans, BODY, &part(start, a));
                let sw = cv.measure(Face::Sans, BODY, &part(a, b)).min(x + w - 5.0 - sx);
                cv.round_a(sx, by + 4.0, sw, 18.0, 3.0, pal().accent, 0.4);
            }
        }
        tx += cv.text(Face::Sans, BODY, tx, by + 5.5, &part(start, caret), pal().fg);
        if !n.preedit.is_empty() {
            // The letter a 12-key pad's key cycles through rolls to the next.
            let pw = node_text(cv, n, &format!("preedit {caret}"), How::Letters, Face::Sans, BODY, tx, 0.0, by + 5.5, &n.preedit, pal().accent);
            cv.rect(tx, by + 21.0, pw, 1.0, pal().accent);
            tx += pw;
        }
        if caret < value.len() {
            let rest = cv.fit(Face::Sans, BODY, &part(caret, value.len()), x + w - 7.0 - tx).into_owned();
            cv.text(Face::Sans, BODY, tx, by + 5.5, &rest, pal().fg);
        }
    }
    if n.focused && cv.caret {
        cv.rect(tx + 1.0, by + 6.0, 1.2, 14.0, pal().accent);
    }
    lh + 26.0
}

fn picture(cv: &mut Canvas, n: &Node, x: f32, y: f32, w: f32, area: f32, draw: bool) -> f32 {
    let max_h = if n.fill { area } else { (area * 0.72).max(60.0) };
    let label_h = if n.label.is_empty() { 0.0 } else { 15.0 };
    if let Some(img) = n.image.as_ref().filter(|i| !i.code.is_empty()) {
        let h = code(cv, img, x, y, w, max_h, draw);
        if draw && !n.label.is_empty() {
            let t = cv.fit(Face::Sans, CAPTION, &n.label, w);
            cv.text(Face::Sans, CAPTION, x, y + h + 2.0, &t, pal().dim);
        }
        return h + label_h + 2.0;
    }
    let img_h = match &n.image {
        Some(img) if img.w > 0 => (w * img.h as f32 / img.w as f32).min(max_h),
        _ if n.fill => area,
        _ => 60.0f32.min(max_h),
    };
    if draw {
        match &n.image {
            Some(img) if img.w > 0 => {
                cv.rect(x, y, w, img_h, pal().bar);
                cv.video(img, x, y, w, img_h);
            }
            _ => {
                cv.round(x, y, w, img_h, R_M, pal().card);
                let t = if n.waiting.is_empty() { "…" } else { &n.waiting };
                let tw = cv.measure(Face::Sans, SMALL, t);
                cv.text(Face::Sans, SMALL, x + (w - tw) / 2.0, y + img_h / 2.0 - 8.0, t, pal().dim);
            }
        }
        if let Some(pip) = &n.pip {
            let pw = w * 0.3;
            cv.round(x + w - pw - 6.0, y + 6.0, pw + 2.0, pw * 0.75 + 2.0, R_S, pal().fg);
            cv.video(pip, x + w - pw - 5.0, y + 7.0, pw, pw * 0.75);
        }
        if n.focused {
            cv.rect(x, y + img_h - 2.0, w, 2.0, pal().accent);
        }
        if !n.label.is_empty() {
            let t = cv.fit(Face::Sans, CAPTION, &n.label, w);
            cv.text(Face::Sans, CAPTION, x, y + img_h + 2.0, &t, pal().dim);
        }
    }
    img_h + label_h + 2.0
}

/// A code the system draws (`picture`) at a whole number of panel pixels a
/// module (`Canvas::code_box`): a reader takes modules of uneven widths for
/// others. Where one pixel a module does not fit, the Shell's note says so,
/// with a barcode's number under it; returns the height used.
#[allow(clippy::too_many_arguments)]
fn code(cv: &mut Canvas, img: &Image, x: f32, y: f32, w: f32, max_h: f32, draw: bool) -> f32 {
    if let Some(b) = cv.code_box(img, x, y, w, max_h) {
        let h = b.1 + b.3 - y;
        if draw {
            cv.rect(x, y, w, h, pal().bar);
            cv.image_in(img, b);
        }
        return h;
    }
    let (lh, nh) = (SMALL * 1.5, BODY * 1.7);
    let note = cv.wrap(Face::Sans, SMALL, &img.code_note, w - 12.0);
    // Every character of the number, which a till takes typed in.
    let number = if img.code_text.is_empty() { Vec::new() } else { cv.wrap(Face::Bold, BODY, &img.code_text, w - 12.0) };
    let ny = y + 5.0 + lh * note.len() as f32;
    let h = ny - y + nh * number.len() as f32 + 5.0;
    if draw {
        cv.round(x, y, w, h, R_M, pal().card);
        for (i, l) in note.iter().enumerate() {
            let lw = cv.measure(Face::Sans, SMALL, l);
            cv.text(Face::Sans, SMALL, x + (w - lw) / 2.0, y + 5.0 + lh * i as f32 + (lh - SMALL * 1.45) / 2.0, l, pal().dim);
        }
        if img.secure && cv.mask_secure && !number.is_empty() {
            cv.secure_mask(x + 6.0, ny, w - 12.0, nh * number.len() as f32);
        } else {
            for (i, l) in number.iter().enumerate() {
                let lw = cv.measure(Face::Bold, BODY, l);
                cv.text(Face::Bold, BODY, x + (w - lw) / 2.0, ny + nh * i as f32 + (nh - BODY * 1.45) / 2.0, l, pal().fg);
            }
        }
    }
    h
}

fn doc(cv: &mut Canvas, n: &Node, x: f32, y: f32, w: f32, draw: bool) -> f32 {
    let cols = n.doc.iter().flat_map(|l| l.iter().map(|r| r.col + r.width)).max().unwrap_or(1).max(20) as f32;
    let cell = (w / cols).min(7.0);
    let size = cell * 1.85;
    let lh = size * 1.5;
    if draw {
        if n.focused {
            cv.rect(x - 3.0, y, 2.0, lh * n.doc.len() as f32, pal().accent);
        }
        for (i, line) in n.doc.iter().enumerate() {
            let ly = y + lh * i as f32;
            for r in line {
                let rx = x + r.col as f32 * cell;
                if let Some(bg) = Rgb::hex(&r.bg) {
                    cv.rect(rx, ly, r.width as f32 * cell, lh, bg);
                }
                let fg = Rgb::hex(&r.fg).unwrap_or(pal().fg);
                let face = if r.bold && !r.boxed { Face::Bold } else { Face::Mono };
                // Column positions come from the shell; draw each character in its cell.
                let mut cx = rx;
                for ch in r.text.chars() {
                    let wide = !ch.is_ascii() && !matches!(ch as u32, 0x2500..=0x257f | 0x2580..=0x259f);
                    cv.text(face, size, cx, ly + (lh - size * 1.45) / 2.0, &ch.to_string(), fg);
                    cx += cell * if wide { 2.0 } else { 1.0 };
                }
                if r.under {
                    cv.rect(rx, ly + lh - 1.5, r.width as f32 * cell, 0.8, fg);
                }
            }
        }
    }
    lh * n.doc.len() as f32 + 2.0
}

/// Keys (tiles without an icon, like the calculator's) are short, taller
/// with a second line (a calendar's days); app tiles square.
fn tile_height(tiles: &[Tile], tw: f32) -> f32 {
    if tiles.iter().all(|t| t.icon.is_empty() && t.image.is_empty() && t.pixels.is_none()) {
        if tiles.iter().any(|t| !t.subtitle.is_empty()) {
            (tw * 0.86).max(28.0)
        } else {
            tw * 0.62
        }
    } else {
        tw * 0.98
    }
}

/// Where the selected tile's row is inside a grid node.
fn grid_row(n: &Node, w: f32) -> (f32, f32) {
    let cols = n.columns.max(1) as usize;
    let th = tile_height(&n.tiles, w / cols as f32);
    ((n.sel.max(0) as usize / cols) as f32 * th, th)
}

/// The tile a grid's highlight is on.
fn selected_in(tiles: &[Tile], sel: i32) -> Option<usize> {
    usize::try_from(sel).ok().filter(|&s| s < tiles.len()).or_else(|| tiles.iter().position(|t| t.focused))
}

fn selected(n: &Node) -> Option<usize> {
    selected_in(&n.tiles, n.sel)
}

/// The highlight on the focused grid glides from tile to tile: the grid's
/// node and where the highlight is (column, row) while it moves.
fn grid_glide(st: &mut State, f: &Frame, now: Option<Instant>) -> Option<(usize, (f32, f32))> {
    let focused = usize::try_from(f.focus).ok().filter(|&i| f.body.get(i).is_some_and(|n| n.kind == "grid"));
    let Some((i, k)) = focused.and_then(|i| selected(&f.body[i]).map(|k| (i, k))) else {
        st.grid = None;
        return None;
    };
    let n = &f.body[i];
    let cols = n.columns.max(1) as usize;
    let to = ((k % cols) as f32, (k / cols) as f32);
    let key = key_of(&(&f.screen, i, cols, n.tiles.len()));
    match &mut st.grid {
        Some((k, g)) if *k == key => g.retarget(to, now),
        g => *g = Some((key, Glide::jump(to))),
    }
    st.grid.as_ref().and_then(|(_, g)| g.moving(now)).map(|at| (i, at))
}

/// The focused grid's highlight nudged by a bump (logical pixels): from
/// where it glides, or its tile, that much on (in columns and rows).
fn nudged(f: &Frame, w: f32, glide: Option<(usize, (f32, f32))>, by: Option<(f32, f32)>) -> Option<(usize, (f32, f32))> {
    let Some((dx, dy)) = by else { return glide };
    let focused = usize::try_from(f.focus).ok().filter(|&i| f.body.get(i).is_some_and(|n| n.kind == "grid"));
    let Some((i, k)) = focused.and_then(|i| selected(&f.body[i]).map(|k| (i, k))) else { return glide };
    let n = &f.body[i];
    let cols = n.columns.max(1) as usize;
    let tw = w / cols as f32;
    let th = tile_height(&n.tiles, tw);
    let (c, r) = glide.map_or(((k % cols) as f32, (k / cols) as f32), |(_, at)| at);
    Some((i, (c + dx / tw, r + dy / th)))
}

/// A grid: the tiles' backgrounds, the highlight, then what is on them
/// (tiles do not overlap, so the order draws what a tile at a time did).
/// Gliding (at: column and row), every tile is plain and the highlight
/// is there: over the backgrounds, or a ring over the photos.
#[allow(clippy::too_many_arguments)]
fn grid(cv: &mut Canvas, tiles: &[Tile], columns: i32, sel: i32, x: f32, y: f32, w: f32, draw: bool, at: Option<(f32, f32)>) -> f32 {
    let cols = columns.max(1) as usize;
    let tw = w / cols as f32;
    let th = tile_height(tiles, tw);
    let rows = tiles.len().div_ceil(cols);
    if draw {
        let (cw, ch) = (tw - 4.0, th - 4.0);
        let place = |i: usize| (x + (i % cols) as f32 * tw + 2.0, y + (i / cols) as f32 * th + 2.0);
        let lit = |i: usize, t: &Tile| at.is_none() && (i as i32 == sel || t.focused);
        let ring = at.is_some() && selected_in(tiles, sel).is_some_and(|s| tiles[s].photo);
        for (i, t) in tiles.iter().enumerate() {
            if !t.photo && !lit(i, t) {
                let (tx, ty) = place(i);
                cv.round(tx, ty, cw, ch, R_M, pal().card);
            }
        }
        match at {
            Some((c, r)) if !ring => highlight(cv, x + c * tw + 2.0, y + r * th + 2.0, cw, ch),
            Some(_) => {}
            None => {
                for (i, t) in tiles.iter().enumerate() {
                    if !t.photo && lit(i, t) {
                        let (tx, ty) = place(i);
                        highlight(cv, tx, ty, cw, ch);
                    }
                }
            }
        }
        for (i, t) in tiles.iter().enumerate() {
            let (tx, ty) = place(i);
            if t.photo {
                tile(cv, t, lit(i, t), tx, ty, cw, ch, None);
            } else {
                tile_face(cv, t, tx, ty, cw, ch, None);
            }
        }
        if let Some((c, r)) = at.filter(|_| ring) {
            photo_ring(cv, x + c * tw + 1.0, y + r * th + 1.0, cw + 2.0, ch + 2.0);
        }
    }
    rows as f32 * th
}

/// A key or app tile's highlight.
fn highlight(cv: &mut Canvas, x: f32, y: f32, w: f32, h: f32) {
    cv.frame(x, y, w, h, 7.0, 1.5, pal().accent, pal().focus);
}

/// A photo tile's highlight on its way: the ring around the picture, over
/// the pictures it passes.
fn photo_ring(cv: &mut Canvas, x: f32, y: f32, w: f32, h: f32) {
    const T: f32 = 2.5;
    let c = pal().accent;
    cv.rect(x, y, w, T, c);
    cv.rect(x, y + h - T, w, T, c);
    cv.rect(x, y + T, T, h - 2.0 * T, c);
    cv.rect(x + w - T, y + T, T, h - 2.0 * T, c);
}

#[allow(clippy::too_many_arguments)]
fn tile(cv: &mut Canvas, t: &Tile, focused: bool, x: f32, y: f32, w: f32, h: f32, number: Option<usize>) {
    if let Some(px) = t.pixels.as_ref().filter(|p| t.photo && p.w > 0) {
        // A photo grid: the picture is the tile, the focus a ring around it.
        cv.round(x, y, w, h, R_S, pal().card);
        cv.image(px, x, y, w, h);
        if focused {
            cv.frame(x - 1.0, y - 1.0, w + 2.0, h + 2.0, 4.0, 2.5, pal().accent, pal().accent);
            cv.image(px, x + 1.5, y + 1.5, w - 3.0, h - 3.0);
        }
        if !t.badge.is_empty() {
            // A video's length, on the picture.
            let bw = cv.measure(Face::Bold, MICRO, &t.badge) + 8.0;
            cv.round_a(x + w - bw - 4.0, y + h - 17.0, bw, 13.0, 6.5, Rgb(0, 0, 0), 0.55);
            cv.text(Face::Bold, MICRO, x + w - bw, y + h - 16.5, &t.badge, Rgb(0xff, 0xff, 0xff));
        }
        return;
    }
    if t.photo {
        // Far from the focus the shell sends no pixels: an empty cell.
        cv.round(x, y, w, h, R_S, pal().card);
        if focused {
            cv.frame(x - 1.0, y - 1.0, w + 2.0, h + 2.0, 4.0, 2.5, pal().accent, pal().card);
        }
        return;
    }
    if focused {
        highlight(cv, x, y, w, h);
    } else {
        cv.round(x, y, w, h, R_M, pal().card);
    }
    tile_face(cv, t, x, y, w, h, number);
}

/// What is on a key or app tile: its label, or its icon and name.
#[allow(clippy::too_many_arguments)]
fn tile_face(cv: &mut Canvas, t: &Tile, x: f32, y: f32, w: f32, h: f32, number: Option<usize>) {
    if t.image.is_empty() && t.icon.is_empty() && t.pixels.is_none() {
        // A key, not an app (the calculator): its label is the content.
        if !t.subtitle.is_empty() {
            // A day of a month: the number, its second line under it, a
            // mark (its events) in the corner.
            let fs = (h * 0.36).min(18.0);
            let l = cv.fit(Face::Bold, fs, &t.title, w - 4.0);
            let lw = cv.measure(Face::Bold, fs, &l);
            cv.text(Face::Bold, fs, x + (w - lw) / 2.0, y + h * 0.1, &l, pal().fg);
            let sz = MICRO.min(h * 0.28);
            let s = cv.fit(Face::Sans, sz, &t.subtitle, w - 2.0);
            let sw = cv.measure(Face::Sans, sz, &s);
            cv.text(Face::Sans, sz, x + (w - sw) / 2.0, y + h * 0.1 + fs * 1.3, &s, pal().dim);
        } else {
            let fs = (h * 0.32).min(22.0);
            let l = cv.fit(Face::Bold, fs, &t.title, w - 6.0);
            let lw = cv.measure(Face::Bold, fs, &l);
            cv.text(Face::Bold, fs, x + (w - lw) / 2.0, y + (h - fs * 1.45) / 2.0, &l, pal().fg);
        }
        if !t.badge.is_empty() {
            cv.circle(x + w - 4.5, y + 4.5, 2.5, pal().accent);
        }
        return;
    }
    let label_y = y + h - 15.0;
    if let Some(px) = t.pixels.as_ref().filter(|p| p.w > 0) {
        // A photo thumbnail, as large as the tile allows above the label.
        let size = (w - 8.0).min(label_y - y - 6.0);
        cv.image(px, x + (w - size) / 2.0, y + 4.0, size, size);
    } else {
        let size = (w.min(h) * 0.56).min(64.0);
        glyph_icon(cv, &t.image, &t.icon, x + (w - size) / 2.0, y + (label_y - y - size) / 2.0, size, true);
    }
    let label = match number {
        Some(n) => format!("{} {}", n, t.title),
        None => t.title.clone(),
    };
    let l = cv.fit(Face::Sans, CAPTION, &label, w - 6.0);
    let lw = cv.measure(Face::Sans, CAPTION, &l);
    cv.text(Face::Sans, CAPTION, x + (w - lw) / 2.0, label_y, &l, pal().fg);
    if !t.badge.is_empty() {
        let bw = cv.measure(Face::Bold, MICRO, &t.badge) + 7.0;
        cv.round(x + w - bw - 3.0, y + 3.0, bw, 12.0, 6.0, pal().danger);
        cv.text(Face::Bold, MICRO, x + w - bw + 0.5, y + 3.5, &t.badge, Rgb(0xff, 0xff, 0xff));
    }
}

fn bubble(cv: &mut Canvas, n: &Node, x: f32, y: f32, w: f32, area: f32, draw: bool) -> f32 {
    let max_w = w * 0.78;
    let inner = max_w - 14.0;
    // A bubble's message is its title (text when both are set, the title
    // then naming the sender); time and state go in subtitle / trailing.
    let (body, sender) = if n.text.is_empty() { (&n.title, "") } else { (&n.text, n.title.as_str()) };
    let lines = if body.is_empty() { Vec::new() } else { cv.wrap(Face::Sans, BODY, body, inner) };
    let text_w = lines.iter().map(|l| cv.measure(Face::Sans, BODY, l)).fold(0.0, f32::max);
    let img_h = match &n.image {
        Some(img) if img.w > 0 => (inner * img.h as f32 / img.w as f32).min(area * 0.45),
        _ => 0.0,
    };
    let head = if sender.is_empty() || n.out { 0.0 } else { 13.0 };
    let foot = if n.subtitle.is_empty() && n.trailing.is_empty() { 0.0 } else { 12.0 };
    let bw = if img_h > 0.0 { max_w } else { (text_w + 14.0).max(40.0).min(max_w) };
    let h = 8.0 + head + img_h + if img_h > 0.0 && !lines.is_empty() { 4.0 } else { 0.0 } + 15.0 * lines.len() as f32 + foot;
    if draw {
        let bx = if n.out { x + w - bw } else { x };
        let bg = if n.out { pal().bub_out } else { pal().bub_in };
        if n.focused {
            cv.frame(bx - 1.5, y - 1.5, bw + 3.0, h + 3.0, R_L + 1.5, 1.5, pal().accent, bg);
        } else {
            cv.round(bx, y, bw, h, R_L, bg);
        }
        let mut cy = y + 4.0;
        if head > 0.0 {
            cv.text(Face::Bold, CAPTION, bx + 7.0, cy, sender, pal().dim);
            cy += head;
        }
        if let Some(img) = &n.image {
            if img_h > 0.0 {
                cv.image(img, bx + 7.0, cy, inner, img_h);
                cy += img_h + 4.0;
            }
        }
        for l in &lines {
            cv.text(Face::Sans, BODY, bx + 7.0, cy, l, pal().fg);
            cy += 15.0;
        }
        if foot > 0.0 {
            let meta = [n.subtitle.as_str(), n.trailing.as_str()].iter().filter(|s| !s.is_empty()).cloned().collect::<Vec<_>>().join(" · ");
            let m = cv.fit(Face::Sans, MICRO, &meta, bw - 14.0);
            let mw = cv.measure(Face::Sans, MICRO, &m);
            cv.text(Face::Sans, MICRO, bx + bw - 7.0 - mw, cy, &m, pal().dim);
        }
    }
    h
}

/// Where an overlay's cycle is (the scan line, the ringing pulse). With a
/// period it runs by itself from the phase sent, a step every PHASE_MS,
/// from when the overlay came; in snapshots, and when nothing moves, it is
/// the phase sent.
fn phase(st: &mut State, o: &Overlay) -> f32 {
    let Some(now) = st.now.filter(|_| o.period > 0 && o.phase >= 0.0) else { return o.phase };
    st.phased = true;
    let key = key_of(&(&o.kind, o.period));
    let since = match st.phase {
        Some((k, t)) if k == key => t,
        _ => {
            st.phase = Some((key, now));
            now
        }
    };
    phase_at(o.phase, o.period, ticks(since, now, PHASE_STEP))
}

/// The phase k steps (PHASE_MS) into a cycle of period ms from start.
fn phase_at(start: f32, period: u32, k: u32) -> f32 {
    let ms = k as u64 * crate::motion::PHASE_MS;
    (start + (ms % period as u64) as f32 / period as f32).fract()
}

/// What the overlay's phase moves, as last drawn: from phase start, a
/// cycle every period ms, run logical pixels a cycle at scale s.
#[derive(Clone, Copy, Debug, PartialEq)]
struct PhaseRun {
    start: f32,
    period: u32,
    run: f32,
    s: f32,
}

impl PhaseRun {
    /// The first step after now that moves it a panel pixel, the phase
    /// running since then; None when no step of a cycle does.
    fn next_move(&self, since: Instant, now: Instant) -> Option<Instant> {
        let k = ticks(since, now, PHASE_STEP);
        let at = |k: u32| moved_pixels(self.run, phase_at(self.start, self.period, k), self.s);
        let here = at(k);
        let cycle = self.period.div_ceil(crate::motion::PHASE_MS as u32).max(1);
        let n = (1..=cycle).find(|&i| at(k.saturating_add(i)) != here)?;
        Some(since + PHASE_STEP * k.saturating_add(n))
    }
}

/// Draws an overlay at phase p; for a menu or dialog, its panel (see
/// Drawn::overlay). What a touch picks in it goes into picks.
fn overlay(cv: &mut Canvas, o: &Overlay, p: f32, picks: &mut Vec<Spot>) -> Option<((f32, f32, f32, f32), f32, bool)> {
    cv.focus_box = None;
    let panel = match o.kind.as_str() {
        "menu" => Some((menu(cv, o, picks), MENU_SCRIM, true)),
        "symbols" => Some((symbols(cv, o, picks), MENU_SCRIM, true)),
        "scan" | "capture" => {
            viewfinder(cv, o, p);
            None
        }
        "picker" => {
            picker(cv, o, picks);
            None
        }
        "incoming" | "alarm" => {
            fullscreen_alert(cv, o, p, picks);
            None
        }
        _ => Some((dialog(cv, o, picks), DIALOG_SCRIM, false)),
    };
    if cv.focus_box.is_none() {
        cv.focus_box = panel.map(|p| p.0);
    }
    panel
}

const MENU_SCRIM: f32 = 0.5;
const DIALOG_SCRIM: f32 = 0.55;

/// The panel of the menu or dialog last drawn, in panel pixels, with its
/// scrim and whether it is a menu; and where the soft keys start.
pub fn overlay_panel(st: &State, s: f32) -> Option<(crate::motion::Panel, f32, bool)> {
    let ((x, y, w, h), a, menu) = st.drawn.overlay?;
    let px = |v: f32| (v * s).round().max(0.0) as usize;
    Some((crate::motion::Panel { x0: px(x), y0: px(y), x1: px(x + w), y1: px(y + h) }, a, menu))
}

/// Rows of the frame last drawn that a page transition moves: below the
/// status bar, above the soft keys (panel pixels).
pub fn page_rows(st: &State, s: f32) -> (usize, usize) {
    ((STATUS_H * s).round() as usize, (st.drawn.soft * s).round() as usize)
}

/// Where the frame last drawn showed what a transition's origin names (a
/// body node, a tile of a grid), in panel pixels, cut to the body's rows;
/// None where it did not show it (out of sight, under something).
pub fn origin_rect(st: &State, s: f32, o: &crate::frame::Origin) -> Option<crate::motion::Panel> {
    let d = &st.drawn;
    let &(y, h) = d.nodes.get(o.node).filter(|_| !d.covered && d.overlay.is_none())?;
    let (x, y, w, h) = match (o.tile, d.grids.get(o.node).copied().flatten()) {
        (None, _) => (d.x, y, d.w, h),
        (Some(t), Some((cols, th, n))) if t < n => {
            let tw = d.w / cols as f32;
            (d.x + (t % cols) as f32 * tw, y + (t / cols) as f32 * th, tw, th)
        }
        _ => return None,
    };
    let (y0, y1) = (y.max(d.top), (y + h).min(d.bottom));
    let px = |v: f32| (v * s).round().max(0.0) as usize;
    (y1 - y0 >= h.min(8.0) && w > 0.0).then(|| crate::motion::Panel { x0: px(x), y0: px(y0), x1: px(x + w), y1: px(y1) })
}

/// The panel rows of the body last drawn (under the title, above the soft
/// keys or the input method's rows) at scale s.
pub fn body_rows(st: &State, s: f32) -> (usize, usize) {
    ((st.drawn.top * s).round() as usize, (st.drawn.bottom * s).round() as usize)
}

/// How far the body last laid out scrolls (logical pixels; 0: all of it
/// shows), and how far it shows scrolled on the panel now.
pub fn scroll_room(st: &State) -> (f32, f32) {
    let room = st.layout.as_ref().filter(|l| l["screen"].as_str() == Some(st.screen.as_str())).map_or(0.0, |l| {
        let (content, area) = (l["content"].as_f64().unwrap_or(0.0), l["area"].as_f64().unwrap_or(0.0));
        (content - area).max(0.0) as f32
    });
    (room, st.shown.value(st.now))
}

fn menu(cv: &mut Canvas, o: &Overlay, picks: &mut Vec<Spot>) -> (f32, f32, f32, f32) {
    cv.rect_a(0.0, STATUS_H, cv.w, cv.h - STATUS_H, Rgb(0, 0, 0), MENU_SCRIM);
    let row = 19.0;
    let head = if o.query.is_some() { 24.0 } else if o.title.is_empty() { 0.0 } else { 20.0 };
    let max_rows = (((cv.h - STATUS_H - SOFT_H - head - 16.0) / row).floor() as usize).max(1);
    let sel = o.items.iter().position(|i| i.sel).unwrap_or(0);
    let start = if sel >= max_rows { sel + 1 - max_rows } else { 0 };
    let shown = &o.items[start..o.items.len().min(start + max_rows)];
    let h = head + shown.len() as f32 * row + 8.0;
    let w = cv.w - 2.0 * PAD;
    let y0 = cv.h - SOFT_H - h - 4.0;
    cv.frame(PAD, y0, w, h, R_L, 1.0, pal().line, pal().sheet);
    let mut y = y0 + 4.0;
    if let Some(q) = &o.query {
        cv.frame(PAD + 5.0, y, w - 10.0, 18.0, R_S, 1.0, pal().accent, pal().card);
        let shown_q = if q.is_empty() { t("Type to search…").to_string() } else { q.clone() };
        cv.text(Face::Sans, SMALL, PAD + 10.0, y + 2.0, &shown_q, if q.is_empty() { pal().dim } else { pal().fg });
        y += head;
    } else if !o.title.is_empty() {
        cv.text(Face::Bold, SMALL, PAD + 8.0, y + 2.0, &o.title, pal().trust);
        y += head;
    }
    for (j, it) in shown.iter().enumerate() {
        if it.header {
            cv.text(Face::Bold, CAPTION, PAD + 8.0, y + 4.0, &it.text, pal().dim);
        } else {
            picks.push(((PAD + 3.0, y, w - 6.0, row), Pick::Item(start + j)));
            if it.sel {
                cv.round(PAD + 3.0, y, w - 6.0, row - 1.0, R_S, pal().focus);
                cv.focus_box = Some((PAD + 3.0, y, w - 6.0, row - 1.0));
            }
            let kw = if it.key.is_empty() { 0.0 } else { cv.measure(Face::Bold, CAPTION, &it.key) + 10.0 };
            let tw = w - 22.0 - kw;
            let t = cv.fit(Face::Sans, BODY, &it.text, tw);
            let face = if it.sel { Face::Bold } else { Face::Sans };
            let hid = if it.sel && t != it.text { hidden(cv, face, 11.0, &it.text, tw) } else { 0 };
            match scrolled(cv, hid) {
                0 => {
                    cv.text(face, 11.0, PAD + 10.0, y + 2.0, &t, pal().fg);
                }
                k => scroll_line(cv, face, 11.0, &it.text, (PAD + 10.0, y + 2.0, tw), pal().fg, k, hid, (y, y + row - 1.0)),
            }
            if kw > 0.0 {
                cv.text(Face::Bold, CAPTION, PAD + w - kw, y + 3.5, &it.key, pal().accent);
            }
        }
        y += row;
    }
    (PAD, y0, w, h)
}

/// The symbol table (Chr / Sym, * on the 9-key pad) and a key's variants:
/// `choice` columns of characters in a sheet over the soft keys, the one
/// OK picks highlighted.
fn symbols(cv: &mut Canvas, o: &Overlay, picks: &mut Vec<Spot>) -> (f32, f32, f32, f32) {
    cv.rect_a(0.0, STATUS_H, cv.w, cv.h - STATUS_H, Rgb(0, 0, 0), MENU_SCRIM);
    let cols = o.choice.max(1) as usize;
    let rows = o.items.len().div_ceil(cols).max(1);
    let (head, cell) = (20.0, 22.0);
    let w = cv.w - 2.0 * PAD;
    let h = head + rows as f32 * cell + 8.0;
    let y0 = (cv.h - SOFT_H - h - 4.0).max(STATUS_H + 4.0);
    cv.frame(PAD, y0, w, h, R_L, 1.0, pal().line, pal().sheet);
    let t = cv.fit(Face::Bold, SMALL, &o.title, w - 16.0);
    cv.text(Face::Bold, SMALL, PAD + 8.0, y0 + 5.0, &t, pal().fg);
    let cw = (w - 12.0) / cols as f32;
    for (i, it) in o.items.iter().enumerate() {
        let (cx, cy) = (PAD + 6.0 + (i % cols) as f32 * cw, y0 + head + (i / cols) as f32 * cell);
        picks.push(((cx, cy, cw, cell), Pick::Item(i)));
        cv.round(cx + 1.5, cy + 1.0, cw - 3.0, cell - 2.0, R_S, if it.sel { pal().accent } else { pal().card });
        let s = cv.fit(Face::Sans, BODY, &it.text, cw - 6.0);
        let sw = cv.measure(Face::Sans, BODY, &s);
        cv.text(Face::Sans, BODY, cx + (cw - sw) / 2.0, cy + 3.0, &s, if it.sel { pal().bg } else { pal().fg });
    }
    (PAD, y0, w, h)
}

fn dialog(cv: &mut Canvas, o: &Overlay, picks: &mut Vec<Spot>) -> (f32, f32, f32, f32) {
    cv.rect_a(0.0, STATUS_H, cv.w, cv.h - STATUS_H, Rgb(0, 0, 0), DIALOG_SCRIM);
    let w = (cv.w - 4.0 * PAD).min(300.0);
    let x = (cv.w - w) / 2.0;
    let inner = w - 20.0;
    let system = matches!(o.kind.as_str(), "perm" | "auth");
    let mut lines: Vec<(String, Rgb, Face)> = Vec::new();
    for l in &o.lines {
        for wl in cv.wrap(Face::Sans, BODY, l, inner) {
            lines.push((wl, pal().fg, Face::Sans));
        }
    }
    // Permission prompts list what is asked for as items.
    for it in &o.items {
        lines.push((format!("· {}", it.text), pal().fg, Face::Bold));
    }
    if !o.warn.is_empty() {
        for wl in cv.wrap(Face::Bold, SMALL, &o.warn, inner) {
            lines.push((wl, pal().warn, Face::Bold));
        }
    }
    let title_h = if o.title.is_empty() && !system { 0.0 } else { 20.0 };
    // A code to type elsewhere marks its own characters typed, no dots.
    let (cell, size) = digit_cells(o.digits.chars().count(), inner);
    let digits_h = if o.digits.is_empty() { 0.0 } else { size + 16.0 };
    let pin_h = if o.pin[1] > 0 && o.digits.is_empty() { 22.0 } else { 0.0 };
    let note_h = if o.note.is_empty() { 0.0 } else { 15.0 };
    let choice_h = if o.choices.is_empty() { 0.0 } else { 30.0 };
    let foot_h = 13.0 * o.footer.len() as f32;
    let h = 12.0 + title_h + 16.0 * lines.len() as f32 + digits_h + pin_h + note_h + choice_h + foot_h + 6.0;
    let y0 = ((cv.h - h) / 2.0).max(STATUS_H + 4.0);
    cv.frame(x, y0, w, h, R_L, 1.0, if system { pal().trust } else { pal().line }, pal().sheet);
    let mut y = y0 + 10.0;
    if title_h > 0.0 {
        let t = if o.title.is_empty() { t("System") } else { &o.title };
        cv.text(Face::Bold, BODY, x + 10.0, y, t, if system { pal().trust } else { pal().fg });
        y += title_h;
    }
    for (l, c, face) in &lines {
        cv.text(*face, BODY, x + 10.0, y, l, *c);
        y += 16.0;
    }
    if digits_h > 0.0 {
        digits(cv, &o.digits, o.pin[0], (x + (w - cell * o.digits.chars().count() as f32) / 2.0, y + 4.0), cell, size);
        y += digits_h;
    }
    if pin_h > 0.0 {
        let n = o.pin[1].min(12) as usize;
        let gap = 14.0;
        let sx = x + (w - gap * n as f32) / 2.0 + gap / 2.0;
        for i in 0..n {
            let c = if (i as i32) < o.pin[0] { pal().fg } else { pal().line };
            cv.circle(sx + gap * i as f32, y + 8.0, 4.0, c);
        }
        y += pin_h;
    }
    if note_h > 0.0 {
        let t = cv.fit(Face::Sans, SMALL, &o.note, inner);
        cv.text(Face::Sans, SMALL, x + 10.0, y, &t, if o.note_bad { pal().danger } else { pal().dim });
        y += note_h;
    }
    if choice_h > 0.0 {
        let n = o.choices.len() as f32;
        let bw = (inner - 6.0 * (n - 1.0)) / n;
        for (i, c) in o.choices.iter().enumerate() {
            let bx = x + 10.0 + i as f32 * (bw + 6.0);
            let sel = i as i32 == o.choice;
            picks.push(((bx, y, bw, choice_h), Pick::Choice(i)));
            cv.round(bx, y + 2.0, bw, 24.0, 12.0, if sel { pal().ok } else { pal().card });
            let t = cv.fit(Face::Bold, BODY, c, bw - 8.0);
            let tw = cv.measure(Face::Bold, BODY, &t);
            cv.text(Face::Bold, BODY, bx + (bw - tw) / 2.0, y + 6.0, &t, if sel { pal().bg } else { pal().fg });
        }
        y += choice_h;
    }
    for f in &o.footer {
        let t = cv.fit(Face::Sans, CAPTION, f, inner);
        cv.text(Face::Sans, CAPTION, x + 10.0, y, &t, pal().dim);
        y += 13.0;
    }
    (x, y0, w, h)
}

/// How wide each of n large characters is in width w, and their size.
fn digit_cells(n: usize, w: f32) -> (f32, f32) {
    let cell = (w / n.max(1) as f32).min(32.0);
    (cell, (cell * 0.9).min(HEADLINE * 1.5))
}

/// A code to type elsewhere from (x, y), a character a cell, each with a
/// bar under it: the first `typed` dim over the bar in `ok`.
fn digits(cv: &mut Canvas, code: &str, typed: i32, (x, y): (f32, f32), cell: f32, size: f32) {
    for (i, ch) in code.chars().enumerate() {
        let s = ch.to_string();
        let done = (i as i32) < typed;
        let cx = x + cell * i as f32;
        let cw = cv.measure(Face::Bold, size, &s);
        cv.text(Face::Bold, size, cx + (cell - cw) / 2.0, y, &s, if done { pal().dim } else { pal().fg });
        cv.rect(cx + 3.0, y + size + 6.0, cell - 6.0, 2.0, if done { pal().ok } else { pal().line });
    }
}

/// How far something that goes `run` logical pixels in a cycle has moved
/// at phase p, rounded to whole panel pixels: a phase step that moves it
/// less paints nothing, and where it starts stays put. The run is kept
/// for next_tick (the next step due is the next that moves it).
fn on_pixels(cv: &mut Canvas, run: f32, p: f32) -> f32 {
    cv.phase_run = Some(run);
    moved_pixels(run, p, cv.s) / cv.s
}

fn moved_pixels(run: f32, p: f32, s: f32) -> f32 {
    (run * p.clamp(0.0, 1.0) * s).round()
}

fn viewfinder(cv: &mut Canvas, o: &Overlay, p: f32) {
    cv.rect(0.0, STATUS_H, cv.w, cv.h - STATUS_H, Rgb(0, 0, 0));
    let top = STATUS_H + 20.0;
    let bottom = cv.h - 16.0 - 13.0 * (o.lines.len() + o.footer.len()) as f32;
    cv.text(Face::Bold, BODY, PAD, STATUS_H + 4.0, &o.title, pal().trust);
    let (w, h) = (cv.w - 2.0 * PAD, bottom - top - 4.0);
    let used = match &o.image {
        Some(img) if img.w > 0 => cv.image(img, PAD, top, w, h),
        _ => {
            cv.round(PAD, top, w, h, R_M, pal().card);
            h
        }
    };
    if p >= 0.0 {
        let y = top + on_pixels(cv, used, p);
        cv.rect(PAD + 8.0, y, w - 16.0, 1.5, pal().accent);
    }
    let mut y = top + used + 6.0;
    for l in o.lines.iter().chain(o.footer.iter()) {
        let t = cv.fit(Face::Sans, CAPTION, l, cv.w - 2.0 * PAD);
        cv.text(Face::Sans, CAPTION, PAD, y, &t, pal().dim);
        y += 13.0;
    }
}

fn picker(cv: &mut Canvas, o: &Overlay, picks: &mut Vec<Spot>) {
    cv.rect(0.0, STATUS_H, cv.w, cv.h - STATUS_H, pal().bg);
    cv.rect(0.0, STATUS_H, cv.w, TITLE_H, pal().title);
    cv.text(Face::Bold, TITLE, PAD, STATUS_H + 3.5, &o.title, pal().trust);
    let cols = o.columns.max(3) as usize;
    let tw = (cv.w - 2.0 * PAD) / cols as f32;
    let th = tw * 1.0;
    let top = STATUS_H + TITLE_H + 4.0;
    // Whole rows above the lines under them, from the first that keeps
    // the chosen tile's row on screen, as a menu keeps its entry.
    let notes = 13.0 * (o.lines.len() + o.footer.len()) as f32;
    let fit = (((cv.h - 7.0 - notes - top) / th).floor() as usize).max(1);
    let rows = o.tiles.len().div_ceil(cols);
    let sel = usize::try_from(o.choice).ok().filter(|&i| i < o.tiles.len()).or_else(|| o.tiles.iter().position(|t| t.focused)).unwrap_or(0);
    let first = (sel / cols + 1).saturating_sub(fit);
    let shown = rows.min(first + fit) - first;
    for (i, t) in o.tiles.iter().enumerate().skip(first * cols).take(shown * cols) {
        let (tx, ty) = (PAD + (i % cols) as f32 * tw, top + (i / cols - first) as f32 * th);
        picks.push(((tx, ty, tw, th), Pick::Tile(i)));
        tile(cv, t, i as i32 == o.choice || t.focused, tx + 2.0, ty + 2.0, tw - 4.0, th - 4.0, Some(i + 1));
    }
    if rows > shown {
        scroll_bar(cv, top, top + shown as f32 * th, shown as f32 / rows as f32, first as f32 / (rows - shown) as f32);
    }
    let mut y = top + shown as f32 * th + 6.0;
    for l in o.lines.iter().chain(o.footer.iter()) {
        let t = cv.fit(Face::Sans, CAPTION, l, cv.w - 2.0 * PAD);
        cv.text(Face::Sans, CAPTION, PAD, y.min(cv.h - 14.0), &t, pal().dim);
        y += 13.0;
    }
}

fn fullscreen_alert(cv: &mut Canvas, o: &Overlay, p: f32, picks: &mut Vec<Spot>) {
    let base = if o.kind == "alarm" { ALARM_BG } else { CALL_BG };
    cv.rect(0.0, STATUS_H, cv.w, cv.h - STATUS_H, base);
    let cy = STATUS_H + (cv.h - STATUS_H) * 0.3;
    if p >= 0.0 {
        let r = 24.0 + on_pixels(cv, 10.0, p);
        cv.circle(cv.w / 2.0, cy, r, base.mix(ON_DARK, 0.15));
        cv.circle(cv.w / 2.0, cy, 22.0, base.mix(ON_DARK, 0.3));
    }
    let mut y = cy + 36.0;
    centered(cv, Face::Bold, HEADLINE, y, &o.title, ON_DARK);
    y += 28.0;
    for l in &o.lines {
        centered(cv, Face::Sans, BODY, y, l, ON_DARK);
        y += 16.0;
    }
    if !o.choices.is_empty() {
        let n = o.choices.len() as f32;
        let bw = (cv.w - 2.0 * PAD - 8.0 * (n - 1.0)) / n;
        let by = cv.h - SOFT_H - 36.0;
        for (i, c) in o.choices.iter().enumerate() {
            let bx = PAD + i as f32 * (bw + 8.0);
            let sel = i as i32 == o.choice;
            picks.push(((bx, by, bw, 28.0), Pick::Choice(i)));
            cv.round(bx, by, bw, 28.0, 14.0, if sel { ON_DARK } else { base.mix(ON_DARK, 0.2) });
            let t = cv.fit(Face::Bold, BODY, c, bw - 8.0);
            let tw = cv.measure(Face::Bold, BODY, &t);
            cv.text(Face::Bold, BODY, bx + (bw - tw) / 2.0, by + 6.0, &t, if sel { base } else { ON_DARK });
        }
    }
    for (i, f) in o.footer.iter().enumerate() {
        centered(cv, Face::Sans, CAPTION, cv.h - SOFT_H + 2.0 + 10.0 * i as f32, f, ON_DARK_DIM);
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::time::Duration;

    // A marquee's text, drawn a frame at a time and each frame a little late
    // by a different amount, moves as far each frame as the one before
    // once it moves, at about MARQUEE_SPEED, on each form's scale and each
    // panel rate: at scale 2 and 60 Hz a panel pixel a frame, as before; on
    // the 6T's 4.5 two pixels a frame, not 2, 2, 2 and then 3.
    #[test]
    fn a_marquee_moves_as_far_each_frame() {
        use crate::motion::{marquee_at, MARQUEE_SPEED};
        let late = [1_000_000, 0, 1_900_000, 300_000, 2_000_000, 900_000, 100_000, 1_600_000];
        for hz in [60, 90, 120] {
            let frame = crate::pace::period(hz);
            for s in [1.0, 1.5, 1.6, 2.0, 2.4, 3.0, 4.5] {
                let mut st = State { period: frame, ..State::default() };
                let t0 = Instant::now();
                let shown: Vec<u32> = (0..2 * hz)
                    .map(|n| {
                        let at = t0 + frame * n + Duration::from_nanos(late[n as usize % late.len()]);
                        let (e, step) = st.marquee_clock(7, Some(at), s).unwrap();
                        marquee_at(e, 100_000, step).0
                    })
                    .collect();
                let step = marquee_step(s, frame);
                let speed = 1e9 / step.as_nanos() as f64 / s as f64;
                assert!((speed - MARQUEE_SPEED as f64).abs() <= MARQUEE_SPEED as f64 * 0.34, "{hz} Hz, scale {s}: {speed:.1} logical pixels a second");
                let moved: Vec<u32> = shown.windows(2).map(|w| w[1] - w[0]).skip_while(|&m| m == 0).skip(1).collect();
                let every = ((step.as_nanos() as f64 / frame.as_nanos() as f64).round() as usize).max(1);
                let per: u32 = moved.iter().take(every).sum();
                assert!(moved.len() > 30 && per > 0 && moved.windows(every).all(|w| w.iter().sum::<u32>() == per), "{hz} Hz, scale {s}: pixels a frame {moved:?}");
            }
        }
        assert_eq!(marquee_step(2.0, Duration::ZERO), crate::pace::period(60), "a pixel a frame at 60 Hz at scale 2");
        assert_eq!(marquee_step(4.5, crate::pace::period(60)), crate::pace::period(60) / 2);
    }

    #[test]
    fn ease_settles_and_retargets_without_jumps() {
        let t0 = Instant::now();
        let mut e = Ease::default();
        e.jump(0.0);
        e.retarget(100.0, Some(t0), SCROLL_MS);
        let mid = e.value(Some(t0 + Duration::from_millis(70)));
        assert!(mid > 50.0 && mid < 100.0, "ease-out is past half way at half time: {mid}");
        assert!(e.running(Some(t0 + Duration::from_millis(70))));
        // A new target mid-way starts from what is shown.
        e.retarget(0.0, Some(t0 + Duration::from_millis(70)), SCROLL_MS);
        assert!((e.value(Some(t0 + Duration::from_millis(70))) - mid).abs() < 0.01);
        let end = t0 + Duration::from_millis(70 + 141);
        assert_eq!(e.value(Some(end)), 0.0);
        assert!(!e.running(Some(end)));
        // No live display: the target at once.
        e.retarget(42.0, None, SCROLL_MS);
        assert_eq!(e.value(None), 42.0);
        assert!(!e.running(None));
    }

    /// The speed at t, from the values a quarter of a millisecond either
    /// side (before: up to t, after: from t), in units a millisecond.
    fn speeds(e: &Ease, t: Instant) -> (f32, f32) {
        let d = Duration::from_micros(250);
        let v = |t: Instant| e.value(Some(t));
        ((v(t) - v(t - d)) * 4.0, (v(t + d) - v(t)) * 4.0)
    }

    // A new target while it moves: the value and its speed go on without a
    // jump (the old ease restarted at three times the average speed), the
    // value never passes the target and comes to rest on it in the time
    // given; from rest the move is the ease-out cubic to the bit, and a
    // target behind it starts from standing.
    #[test]
    fn ease_keeps_its_speed_on_a_new_target() {
        let t0 = Instant::now();
        let ms = |n: f32| t0 + Duration::from_micros((n * 1000.0).round() as u64);
        let mut e = Ease::default();
        e.jump(0.0);
        e.retarget(100.0, Some(t0), FOCUS_MS);
        for n in [0.0, 13.0, 50.0, 99.0, 100.0] {
            let p = e.progress(Some(ms(n)));
            assert_eq!(e.value(Some(ms(n))), 100.0 * (1.0 - (1.0 - p).powi(3)), "from rest, the ease-out at {n} ms");
        }
        for (at, to) in [(40.0, 200.0), (70.0, 101.0), (20.0, 104.0)] {
            let mut e = Ease::default();
            e.jump(0.0);
            e.retarget(100.0, Some(t0), FOCUS_MS);
            let (before, _) = speeds(&e, ms(at));
            let x = e.value(Some(ms(at)));
            e.retarget(to, Some(ms(at)), FOCUS_MS);
            let (_, after) = speeds(&e, ms(at));
            assert!((e.value(Some(ms(at))) - x).abs() < 1e-3, "retargeted at {at} ms: the value jumped");
            // Cut only where going on as fast would pass the target.
            let fits = before * FOCUS_MS <= 3.0 * (to - x);
            assert!(!fits || (after - before).abs() <= 0.02 * before.abs().max(0.1), "at {at} ms to {to}: {before} then {after} a ms");
            assert!(fits || after < before, "at {at} ms to {to}: going on at {before} a ms would pass it");
            let mut last = x;
            for k in 1..=110 {
                let v = e.value(Some(ms(at + k as f32)));
                assert!(v >= last - 1e-4 && v <= to + 1e-4, "at {at} ms to {to}, {k} ms on: {v} after {last}");
                last = v;
            }
            assert!(e.running(Some(ms(at + FOCUS_MS - 1.0))));
            assert!(!e.running(Some(ms(at + FOCUS_MS))), "it takes FOCUS_MS");
            assert_eq!(e.value(Some(ms(at + FOCUS_MS))), to, "it rests on the target");
        }
        let mut e = Ease::default();
        e.jump(0.0);
        e.retarget(100.0, Some(t0), FOCUS_MS);
        let x = e.value(Some(ms(30.0)));
        e.retarget(0.0, Some(ms(30.0)), FOCUS_MS);
        assert!(speeds(&e, ms(30.0)).1.abs() < 0.05, "turned round: from standing");
        let mut last = x;
        for k in 1..=100 {
            let v = e.value(Some(ms(30.0 + k as f32)));
            assert!(v <= last + 1e-4 && v >= -1e-4, "on the way back, {k} ms on: {v} after {last}");
            last = v;
        }
        assert_eq!(last, 0.0);
    }

    // A held key moves the target a row on every 70 ms: the speed changes
    // by at most a twentieth of the average from a quarter millisecond to
    // the next, also at each new target (the old ease jumped from a fifth
    // to over twice the average there), and the value only goes forward.
    #[test]
    fn a_held_key_glides_without_jolts() {
        let t0 = Instant::now();
        let ms = |n: f32| t0 + Duration::from_micros((n * 1000.0).round() as u64);
        let row = 26.0;
        let mut e = Ease::default();
        e.jump(0.0);
        let mut target = 0.0;
        let mut worst: f32 = 0.0;
        let mut last = 0.0;
        for k in 0..12 {
            let at = 70.0 * k as f32;
            target += row;
            let (before, _) = speeds(&e, ms(at));
            e.retarget(target, Some(ms(at)), FOCUS_MS);
            if k > 0 {
                worst = worst.max((speeds(&e, ms(at)).1 - before).abs());
            }
            for n in 1..70 {
                let t = at + n as f32;
                let (a, b) = speeds(&e, ms(t));
                let v = e.value(Some(ms(t)));
                assert!(v >= last - 1e-3, "{t} ms: {v} after {last}");
                last = v;
                worst = worst.max((b - a).abs());
            }
        }
        let average = row / 70.0;
        assert!(worst <= average / 20.0, "the speed jumped by {worst} a ms (average {average})");
    }

    // A held key in a list: the highlight goes on from where it is at the
    // speed it has to each next row (it restarted from the row before).
    #[test]
    fn the_list_highlight_keeps_its_speed() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let frame = |focus: i32| -> Frame {
            let body: Vec<serde_json::Value> = (0..8).map(|i| serde_json::json!({"kind": "item", "title": format!("Row {i}"), "focused": i == focus})).collect();
            serde_json::from_value(serde_json::json!({"screen": "a/list", "title": "T", "focus": focus, "body": body})).unwrap()
        };
        let t0 = Instant::now();
        let ms = |n: f32| t0 + Duration::from_micros((n * 1000.0).round() as u64);
        let mut st = State::default();
        let draw_at = |st: &mut State, focus: i32, at: f32| {
            st.now = Some(ms(at));
            draw(&mut Canvas::new(240, 320, 1.0, fonts), &frame(focus), st);
        };
        draw_at(&mut st, 0, 0.0);
        let mut last = None;
        for k in 1..5 {
            let at = 1000.0 + 70.0 * (k - 1) as f32;
            let before = last.map(|(y0, y1): (f32, f32)| y1 - y0);
            draw_at(&mut st, k, at);
            let y = |t: f32| st.bar.at(Some(ms(t))).0;
            let after = y(at + 0.25) - y(at);
            if let Some(b) = before {
                assert!((after - b).abs() <= 0.05 * b.abs().max(0.1), "row {k}: {b} then {after} a quarter ms");
            }
            last = Some((y(at + 69.75), y(at + 70.0)));
        }
    }

    // A finger dragged the body: it shows at that offset wherever the
    // focus is, at once (no glide behind the finger), a touch at its top is
    // on the row there, and the layout says how wide the nodes are and how
    // tall all of them; after the drag a focus on what shows keeps it so.
    #[test]
    fn a_dragged_body_shows_where_the_finger_left_it() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let frame = |focus: i32, offset: Option<f32>| -> Frame {
            let body: Vec<serde_json::Value> = (0..30).map(|i| serde_json::json!({"kind": "item", "title": format!("Row {i}"), "focused": i == focus})).collect();
            let mut v = serde_json::json!({"screen": "a/list", "title": "T", "focus": focus, "body": body});
            if let Some(o) = offset {
                v["scroll"] = serde_json::json!({"pos": 0, "frac": -1, "offset": o});
            }
            serde_json::from_value(v).unwrap()
        };
        let mut st = State { now: Some(Instant::now()), ..State::default() };
        let mut cv = Canvas::new(240, 320, 1.0, fonts);
        draw(&mut cv, &frame(0, None), &mut st);
        let _ = take_layout(&mut st);
        draw(&mut cv, &frame(0, Some(120.0)), &mut st);
        assert_eq!((st.offset, st.shown.value(st.now)), (120.0, 120.0));
        let l = take_layout(&mut st).unwrap();
        assert_eq!((l["offset"].as_f64(), l["left"].as_f64(), l["width"].as_f64()), (Some(120.0), Some(PAD as f64), Some(240.0 - 2.0 * PAD as f64)));
        let (area, content) = (l["area"].as_f64().unwrap(), l["content"].as_f64().unwrap());
        let last = &l["nodes"][29];
        assert_eq!(content, last["y"].as_f64().unwrap() + last["h"].as_f64().unwrap() + GAP as f64);
        assert!(content > area);
        let pitch = l["nodes"][1]["y"].as_f64().unwrap() as f32;
        let top = l["top"].as_f64().unwrap() as f32;
        let first = (120.0 / pitch).ceil() as usize;
        assert_eq!(hit(&st, 120.0, top + (first as f32 * pitch - 120.0) + 2.0), Hit::Body("a/list".into(), Some((first, 0))));
        draw(&mut cv, &frame(first as i32, None), &mut st);
        assert_eq!(st.offset, 120.0, "the focus on a row that shows moved it");
    }

    // A page updated under the body a finger dragged, 50 rows put above
    // those that showed: the frame's anchor keeps the first that showed
    // where it was, in place of the offset; under the finger (held) it
    // stays where it was last laid out, whatever the Shell thought. With
    // no anchor (a Shell that sends none) the offset is the offset.
    #[test]
    fn a_page_updated_under_a_finger_keeps_its_anchor_in_place() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let frame = |above: usize, scroll: serde_json::Value| -> Frame {
            let body: Vec<serde_json::Value> = (0..above)
                .map(|i| format!("e{i}"))
                .chain((0..60).map(|i| format!("m{i}")))
                .map(|id| serde_json::json!({"kind": "item", "id": id, "title": id}))
                .collect();
            serde_json::from_value(serde_json::json!({"screen": "a/chat", "title": "T", "focus": -1, "body": body, "scroll": scroll})).unwrap()
        };
        let mut cv = Canvas::new(240, 320, 1.0, fonts);
        let ys = |st: &mut State| -> Vec<f64> { take_layout(st).unwrap()["nodes"].as_array().unwrap().iter().map(|n| n["y"].as_f64().unwrap()).collect() };
        let mut st = State::default();
        draw(&mut cv, &frame(0, serde_json::json!({"pos": 0, "frac": -1, "offset": 300})), &mut st);
        let before = ys(&mut st);
        let k = before.iter().position(|y| *y > 300.0).unwrap();
        let y = before[k] as f32 - 300.0;
        let anchored = serde_json::json!({"pos": 0, "frac": -1, "offset": 300, "anchor": {"node": 50 + k, "y": y}});
        draw(&mut cv, &frame(50, anchored.clone()), &mut st);
        let after = ys(&mut st);
        assert!((after[50 + k] as f32 - st.offset - y).abs() < 0.01, "m{k} at {} below the top, not {y} (offset {})", after[50 + k] as f32 - st.offset, st.offset);
        assert!((st.offset - (300.0 + after[50] as f32)).abs() < 0.01, "moved by the 50 rows above: {}", st.offset);
        draw(&mut cv, &frame(50, anchored), &mut st);
        assert!((st.offset - (300.0 + after[50] as f32)).abs() < 0.01, "the same frame again moved it to {}", st.offset);

        let mut st = State::default();
        draw(&mut cv, &frame(0, serde_json::json!({"pos": 0, "frac": -1, "offset": 300})), &mut st);
        draw(&mut cv, &frame(50, serde_json::json!({"pos": 0, "frac": -1, "offset": 300})), &mut st);
        assert_eq!(st.offset, 300.0, "with no anchor");

        let mut st = State::default();
        draw(&mut cv, &frame(0, serde_json::json!({"pos": 0, "frac": -1, "offset": 250})), &mut st);
        st.held = Some(300.0);
        draw(&mut cv, &frame(0, serde_json::json!({"pos": 0, "frac": -1, "offset": 250})), &mut st);
        draw(&mut cv, &frame(50, serde_json::json!({"pos": 0, "frac": -1, "offset": 250, "anchor": {"node": 50 + k, "y": 0}})), &mut st);
        let moved = 300.0 + after[50] as f32;
        assert!(st.held.is_some_and(|h| (h - moved).abs() < 0.01) && (st.offset - moved).abs() < 0.01, "under the finger: held {:?}, offset {}, not {moved}", st.held, st.offset);
    }

    // By keys (no offset) an updated page's anchor moves the renderer's
    // own offset as far as the rows above the node moved: the node stays
    // where it was last laid out, whatever y the Shell heard (the anchor
    // sent again moves nothing), and on the panel it shows so at once, the
    // focus not fading. The focus is kept in view after, as ever, and wins
    // where the anchor would put it out of sight. With no layout of the
    // node (another screen before) the Shell's y; with no anchor (an old
    // Shell) only the focus is kept in view.
    #[test]
    fn a_page_updated_by_keys_keeps_its_anchor_then_the_focus_in_view() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let frame = |above: usize, focus: usize, anchor: Option<(usize, f32)>| -> Frame {
            let body: Vec<serde_json::Value> = (0..above)
                .map(|i| format!("e{i}"))
                .chain((0..60).map(|i| format!("m{i}")))
                .map(|id| serde_json::json!({"kind": "item", "id": id, "title": id}))
                .collect();
            let mut scroll = serde_json::json!({"pos": 0, "frac": -1});
            if let Some((node, y)) = anchor {
                scroll["anchor"] = serde_json::json!({"node": node, "y": y});
            }
            serde_json::from_value(serde_json::json!({"screen": "a/chat", "title": "T", "focus": above + focus, "body": body, "scroll": scroll})).unwrap()
        };
        let mut cv = Canvas::new(240, 320, 1.0, fonts);
        let laid = |st: &mut State| -> (Vec<f32>, Vec<f32>, f32) {
            let l = take_layout(st).unwrap();
            let num = |v: &serde_json::Value, k: &str| v[k].as_f64().unwrap() as f32;
            let nodes = l["nodes"].as_array().unwrap();
            (nodes.iter().map(|n| num(n, "y")).collect(), nodes.iter().map(|n| num(n, "h")).collect(), num(&l, "area"))
        };
        // 30 down, then 5 up: the focus on m25, inside what shows.
        let keyed = |cv: &mut Canvas, now: Option<Instant>| -> State {
            let mut st = State { now, ..State::default() };
            draw(cv, &frame(0, 30, None), &mut st);
            draw(cv, &frame(0, 25, None), &mut st);
            st
        };
        let mut st = keyed(&mut cv, None);
        let (ys, hs, area) = laid(&mut st);
        let off = st.offset;
        let shows = |ys: &[f32], hs: &[f32], i: usize, off: f32| ys[i] >= off - 0.01 && ys[i] + hs[i] <= off + area + 0.01;
        assert!(off > 0.0 && shows(&ys, &hs, 25, off), "m25 at {} not in view at {off}", ys[25]);
        let k = (0..60).find(|&i| ys[i] + hs[i] > off).unwrap();
        let y = ys[k] - off;

        draw(&mut cv, &frame(50, 25, Some((50 + k, y))), &mut st);
        let (ys, hs, _) = laid(&mut st);
        let at = st.offset;
        assert!((ys[50 + k] - at - y).abs() < 0.01, "m{k} at {} below the top, not {y} (offset {at})", ys[50 + k] - at);
        assert!(shows(&ys, &hs, 75, at), "m25 at {} out of view at {at}", ys[75]);
        draw(&mut cv, &frame(50, 24, Some((50 + k, y + 40.0))), &mut st);
        assert_eq!(st.offset, at, "the anchor sent again with a y heard late, and up, moved the body");

        let t = Instant::now();
        let mut st = keyed(&mut cv, Some(t));
        st.now = Some(t + Duration::from_secs(1));
        draw(&mut cv, &frame(50, 25, Some((50 + k, y))), &mut st);
        let (shown, fade) = (st.shown.value(st.now), st.fade.value(st.now));
        assert!((shown - at).abs() < 0.01 && fade == 1.0, "on the panel: shown at {shown}, not {at}; the focus faded to {fade}");

        let mut st = keyed(&mut cv, None);
        draw(&mut cv, &frame(50, 45, Some((50 + k, y))), &mut st);
        assert!((ys[95] + hs[95] - area - st.offset).abs() < 0.01, "m45 at {} below the top, not at the bottom of {area}", ys[95] - st.offset);

        let mut st = State::default();
        draw(&mut cv, &frame(50, 25, Some((50 + k, y))), &mut st);
        assert!((st.offset - at).abs() < 0.01, "with no layout of m{k}: offset {}, not {at}", st.offset);

        let mut st = keyed(&mut cv, None);
        draw(&mut cv, &frame(50, 25, None), &mut st);
        assert!((st.offset - at).abs() > 1.0 && shows(&ys, &hs, 75, st.offset), "with no anchor: offset {} (anchored {at})", st.offset);
    }

    // Each layout says which frame it is of, as "drawn" counts them. With
    // every_frame (feature "touch") each frame laid out sends one, though
    // only the number changed: the selftest's touch steps wait for the
    // frame on screen's. Without it only a new geometry does, with the
    // number of the frame that brought it.
    #[test]
    fn the_layout_names_the_frame_it_is_of() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let call = |lines: &[&str]| -> Frame {
            let body: Vec<serde_json::Value> = lines.iter().map(|l| serde_json::json!({"kind": "text", "text": l})).collect();
            serde_json::from_value(serde_json::json!({"screen": "a/call", "title": "Call", "body": body})).unwrap()
        };
        let mut cv = Canvas::new(240, 320, 1.0, fonts);
        let mut laid = |st: &mut State, n: u64, f: &Frame| {
            st.frame = n;
            layout(&mut cv, f, st);
            layout_msg(st)
        };
        let mut st = State { every_frame: true, ..State::default() };
        let first = laid(&mut st, 1, &call(&["Ringing", "Mute"])).expect("frame 1's layout");
        assert_eq!((first["t"].as_str(), first["n"].as_u64()), (Some("layout"), Some(1)));
        let same = laid(&mut st, 2, &call(&["Speaker", "Mute"])).expect("frame 2's layout, of the same geometry");
        assert_eq!((same["n"].as_u64(), &same["layout"]), (Some(2), &first["layout"]));
        assert_eq!(laid(&mut st, 2, &call(&["Speaker", "Mute"])), None, "frame 2 laid out again");

        let mut st = State::default();
        assert_eq!(laid(&mut st, 1, &call(&["Ringing", "Mute"])).and_then(|m| m["n"].as_u64()), Some(1));
        assert_eq!(laid(&mut st, 2, &call(&["Speaker", "Mute"])), None, "without every_frame the same geometry sends nothing");
        let grown = laid(&mut st, 3, &call(&["Speaker", "Mute", "Hold"])).expect("a new geometry");
        assert_eq!((grown["n"].as_u64(), grown["layout"]["nodes"].as_array().map(Vec::len)), (Some(3), Some(3)));
    }

    fn focus_at(cv: &Canvas, x: f32, y: f32) -> bool {
        let (px, py) = ((x * cv.s) as u32, (y * cv.s) as u32);
        let c = cv.pm.pixel(px, py).unwrap();
        let f = pal().focus;
        (c.red(), c.green(), c.blue()) == (f.0, f.1, f.2)
    }

    // Moving the focus two rows down: half way the highlight covers the row
    // between them, at the end only the row it went to.
    #[test]
    fn the_focus_highlight_slides_between_rows() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let frame = |focus: i32| -> Frame {
            let item = |t: &str, on: bool| serde_json::json!({"kind": "item", "title": t, "focused": on});
            serde_json::from_value(serde_json::json!({"screen": "a/list", "title": "T", "focus": focus,
                "body": [item("A", focus == 0), item("B", focus == 1), item("C", focus == 2)]})).unwrap()
        };
        let mut st = State::default();
        let t0 = Instant::now();
        let draw = |st: &mut State, f: &Frame, now: Instant| {
            st.now = Some(now);
            let mut cv = Canvas::new(240, 320, 1.0, fonts);
            draw(&mut cv, f, st);
            cv
        };
        draw(&mut st, &frame(0), t0);
        draw(&mut st, &frame(2), t0);
        let rows: Vec<(f32, f32)> = st.drawn.nodes.clone();
        let x = PAD + 100.0;
        let mid = draw(&mut st, &frame(2), t0 + std::time::Duration::from_millis(30));
        assert!(st.fade.running(st.now), "still moving");
        assert!(focus_at(&mid, x, rows[1].0 + rows[1].1 - 3.0), "half way: over the middle row");
        assert!(!focus_at(&mid, x, rows[0].0 + 3.0), "half way: past the first row's top");
        let end = draw(&mut st, &frame(2), t0 + std::time::Duration::from_millis(400));
        assert!(focus_at(&end, x, rows[2].0 + 3.0), "at the end: the row it went to");
        assert!(!focus_at(&end, x, rows[1].0 + rows[1].1 / 2.0), "at the end: not the middle row");
    }

    fn menu_frame(sel: i32, motion: &str) -> Frame {
        let tiles: Vec<serde_json::Value> = (0..6).map(|i| serde_json::json!({"title": format!("App {i}"), "icon": "A", "focused": i == sel})).collect();
        serde_json::from_value(serde_json::json!({"screen": "system/sys.menu", "title": "Menu", "focus": 0, "motion": motion,
            "body": [{"kind": "grid", "columns": 3, "sel": sel, "focused": true, "tiles": tiles}]}))
        .unwrap()
    }

    // The focus moving right in a grid: the highlight glides over the gap
    // between the two tiles (it is in neither at the start or the end), in
    // FOCUS_MS, with motion reduced too, as a list's focus; with motion off
    // it is there at once.
    #[test]
    fn the_grid_highlight_glides_between_tiles() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let draw = |st: &mut State, f: &Frame, now: Option<Instant>| {
            st.now = now;
            let mut cv = Canvas::new(240, 320, 1.0, fonts);
            draw(&mut cv, f, st);
            cv
        };
        let t0 = Instant::now();
        let ms = |n: u64| Some(t0 + Duration::from_millis(n));
        let mut st = State::default();
        let start = draw(&mut st, &menu_frame(0, ""), ms(0));
        let (top, _) = st.drawn.nodes[0];
        let tw = (240.0 - 2.0 * PAD) / 3.0;
        let gap = (PAD + tw, top + tw * 0.98 / 2.0);
        assert!(!focus_at(&start, gap.0, gap.1), "settled on the first tile");
        draw(&mut st, &menu_frame(1, ""), ms(1000));
        let mid = draw(&mut st, &menu_frame(1, ""), ms(1040));
        assert!(animating(&st), "still gliding");
        assert!(focus_at(&mid, gap.0, gap.1), "on its way over the gap");
        let end = draw(&mut st, &menu_frame(1, ""), ms(1000 + FOCUS_MS as u64 + 1));
        assert!(!animating(&st) && !focus_at(&end, gap.0, gap.1), "settled on the second tile");
        assert!(end.pm == draw(&mut State::default(), &menu_frame(1, ""), None).pm, "settled as a snapshot draws it");
        let mut st = State::default();
        draw(&mut st, &menu_frame(0, "reduced"), ms(0));
        draw(&mut st, &menu_frame(1, "reduced"), ms(1000));
        assert!(animating(&st), "reduced motion: it glides as a list's focus does");
        let mut st = State::default();
        draw(&mut st, &menu_frame(0, "off"), ms(0));
        let now = draw(&mut st, &menu_frame(1, "off"), ms(1000));
        assert!(!animating(&st) && !focus_at(&now, gap.0, gap.1), "motion off: no glide");
    }

    // The grid's passes (backgrounds, highlight, faces) draw what a tile at
    // a time did, on every kind of tile: snapshots stay the same.
    #[test]
    fn grid_passes_draw_what_a_tile_at_a_time_did() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        use base64::Engine as _;
        let px = base64::engine::general_purpose::STANDARD.encode((0..64u32).flat_map(|i| [(i * 4) as u8, 90, 200]).collect::<Vec<u8>>());
        let path = std::env::temp_dir().join(format!("phone-paint-grid-icon-{}.png", std::process::id()));
        let mut ic = Pixmap::new(24, 24).unwrap();
        ic.fill(tiny_skia::Color::from_rgba8(0x30, 0xa0, 0x60, 255));
        ic.save_png(&path).unwrap();
        let tile_of = |v: serde_json::Value| serde_json::from_value::<Tile>(v).unwrap();
        let apps: Vec<Tile> = (0..7)
            .map(|i| tile_of(serde_json::json!({"title": format!("App {i} with a long name"), "icon": "\u{4fe1}", "image": if i == 2 { path.to_str().unwrap() } else { "" }, "badge": if i == 4 { "12" } else { "" }})))
            .collect();
        let keys: Vec<Tile> = ["7", "8", "9", "\u{00f7}", "C"].iter().map(|k| tile_of(serde_json::json!({"title": k}))).collect();
        let days: Vec<Tile> = (1..=14).map(|d| tile_of(serde_json::json!({"title": format!("{d}"), "subtitle": "\u{521d}\u{4e00}", "badge": if d % 5 == 0 { "1" } else { "" }, "focused": d == 9}))).collect();
        let photos: Vec<Tile> = (0..6).map(|i| tile_of(serde_json::json!({"photo": true, "pixels": if i < 4 { serde_json::json!({"w": 8, "h": 8, "rgb": px}) } else { serde_json::Value::Null }, "badge": if i == 1 { "0:12" } else { "" }}))).collect();
        for (name, tiles, cols, sel) in [("apps", &apps, 3, 4), ("keys", &keys, 4, 1), ("days", &days, 7, -1), ("photos", &photos, 3, 2), ("photos, an empty cell", &photos, 3, 5)] {
            let mut a = Canvas::new(480, 640, 2.0, fonts);
            grid(&mut a, tiles, cols, sel, PAD, 40.0, 228.0, true, None);
            let mut b = Canvas::new(480, 640, 2.0, fonts);
            let tw = 228.0 / cols as f32;
            let th = tile_height(tiles, tw);
            for (i, t) in tiles.iter().enumerate() {
                let (tx, ty) = (PAD + (i % cols as usize) as f32 * tw, 40.0 + (i / cols as usize) as f32 * th);
                super::tile(&mut b, t, i as i32 == sel || t.focused, tx + 2.0, ty + 2.0, tw - 4.0, th - 4.0, None);
            }
            assert!(a.pm == b.pm, "{name}: the passes draw another picture");
        }
        let _ = std::fs::remove_file(&path);
    }

    // The candidate row: the highlight drawn before the words draws what
    // drawing it with its own word did.
    #[test]
    fn the_candidate_row_draws_as_it_did() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let old = |cv: &mut Canvas, row: &ImeRow, y: f32| {
            cv.rect(0.0, y, cv.w, IME_H, pal().card);
            let mut x = PAD;
            for (i, item) in row.items.iter().enumerate() {
                let label = if row.numbered { format!("{} {}", i + 1, item) } else { item.clone() };
                let w = cv.measure(Face::Sans, BODY, &label) + 8.0;
                if x + w > cv.w - 12.0 {
                    break;
                }
                let sel = row.active && i as i32 == row.sel;
                if sel {
                    cv.round(x, y + 2.0, w, IME_H - 4.0, R_S, pal().accent);
                }
                cv.text(Face::Sans, BODY, x + 4.0, y + 2.5, &label, if sel { pal().bg } else if row.active { pal().fg } else { pal().dim });
                x += w + 2.0;
            }
        };
        let items: Vec<String> = ["\u{4e2d}", "\u{79cd}", "\u{91cd}", "\u{4f17}", "zhongguo", "\u{949f}", "\u{7ec8}", "\u{80bf}", "\u{4ef2}", "\u{5fe0}", "\u{8877}", "\u{51a2}"].iter().map(|s| s.to_string()).collect();
        for (sel, active, numbered) in [(0, true, true), (3, true, true), (4, true, false), (11, true, true), (1, false, true)] {
            let row = ImeRow { items: items.clone(), sel, active, numbered, more: false };
            let mut a = Canvas::new(480, 640, 2.0, fonts);
            ime_row(&mut a, &row, 280.0, &mut None, 0, None);
            let mut b = Canvas::new(480, 640, 2.0, fonts);
            old(&mut b, &row, 280.0);
            assert!(a.pm == b.pm, "sel {sel}, active {active}: another picture");
        }
    }

    // The status bar shows the sound mode but ring, each with its own icon.
    #[test]
    fn the_status_bar_shows_the_sound_mode() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let bar = |sound: &str| {
            let mut cv = Canvas::new(480, 640, 2.0, fonts);
            status(&mut cv, &Status { sound: sound.to_string(), signal: 3, battery: 80, ..Default::default() }, 1.0);
            cv.pm
        };
        let (ring, vibrating, silent, unknown) = (bar(""), bar("vibrate"), bar("silent"), bar("loud"));
        assert!(ring != vibrating && ring != silent && vibrating != silent, "the modes look alike");
        assert!(ring == unknown, "a mode it does not know drew something");
    }

    // The VoLTE mark is drawn left of the network type on every form
    // factor, but not where it would push the icons into the middle's text
    // (a call on the 12-key phone's narrow bar).
    #[test]
    fn the_status_bar_shows_volte_where_it_has_room() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let bar = |(w, h, k): (u32, u32, f32), volte: bool, mid: &str| {
            let mut cv = Canvas::new(w, h, k, fonts);
            let s = Status { time: "12:34".into(), net: "4G".into(), signal: 3, battery: 80, percent: true, volte, mid: mid.into(), mid_kind: "call".into(), ..Default::default() };
            status(&mut cv, &s, 1.0);
            cv.pm
        };
        let (t9, qwerty, wide) = ((480, 640, 2.0), (640, 480, 2.0), (800, 352, 1.6));
        let call = "● Call 01:23";
        for form in [t9, qwerty, wide] {
            assert!(bar(form, true, "") != bar(form, false, ""), "{form:?}: no mark");
        }
        for form in [qwerty, wide] {
            assert!(bar(form, true, call) != bar(form, false, call), "{form:?}: no mark beside a call");
        }
        assert!(bar(t9, true, call) == bar(t9, false, call), "the mark crowded the call");
    }

    /// The forms' panels, the 6T's as its SKU draws it (as narrow as the
    /// 12-key phone's).
    const FORMS: [(u32, u32, f32); 4] = [(480, 640, 2.0), (640, 480, 2.0), (800, 352, 1.6), (1080, 2180, 4.5)];

    /// Every mark the bar has on, with mid in the middle.
    fn crowded(mid: &str, kind: &str) -> Status {
        Status {
            time: "12:34".into(),
            mid: mid.into(),
            mid_kind: kind.into(),
            ime: "\u{62fc}".into(),
            net: "4G".into(),
            signal: 3,
            volte: true,
            battery: 100,
            charging: true,
            locked: true,
            percent: true,
            location: true,
            vpn: true,
            hotspot: true,
            speed: "999K/s".into(),
            sound: "vibrate".into(),
            wifi: "connected".into(),
            wifi_signal: 3,
            ..Default::default()
        }
    }

    // The Wi-Fi mark on every form factor: none off a network (or in a
    // state it does not know); on one, as many of its bands lit as the
    // bars (the first even with none); dim while it connects; an
    // exclamation mark in the warning colour where there is no way to the
    // internet. It is drawn within its own room, left of the network type.
    #[test]
    fn the_status_bar_shows_wifi() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        for (w, h, k) in FORMS {
            let draw = |wifi: &str, bars: i32| {
                let mut cv = Canvas::new(w, h, k, fonts);
                status(&mut cv, &Status { time: "12:34".into(), net: "4G".into(), signal: 3, battery: 80, percent: true, wifi: wifi.into(), wifi_signal: bars, ..Default::default() }, 1.0);
                cv
            };
            let none = draw("", 0);
            assert!(draw("roaming", 3).pm == none.pm, "{w}x{h}: a state it does not know drew something");
            let lit: Vec<Canvas> = (1..=4).map(|b| draw("connected", b)).collect();
            for (i, a) in lit.iter().enumerate() {
                assert!(a.pm != none.pm, "{w}x{h}: {} bars drew nothing", i + 1);
                for b in &lit[i + 1..] {
                    assert!(a.pm != b.pm, "{w}x{h}: the bars look alike");
                }
            }
            assert!(draw("connected", 0).pm == lit[0].pm, "{w}x{h}: no bars on a network is not the first lit");
            let (joining, limited) = (draw("connecting", 0), draw("no_internet", 3));
            assert!(joining.pm != none.pm && lit.iter().all(|c| c.pm != joining.pm), "{w}x{h}: connecting looks like another state");
            assert!(limited.pm != lit[2].pm, "{w}x{h}: no internet looks connected");
            // Where it drew: right of the clock, left of the network type.
            let net_x = none.w - PAD - 16.0 - none.measure(Face::Bold, MICRO, "80%") - 2.0 - 16.0 - none.measure(Face::Bold, MICRO, "4G") - 4.0;
            let (x0, x1) = (net_x - WIFI_W, net_x);
            let warn = (pal().warn.0, pal().warn.1, pal().warn.2);
            let fg = (pal().fg.0, pal().fg.1, pal().fg.2);
            let colours = |cv: &Canvas| {
                bar_cols(cv, x0, x1).into_iter().map(|p| ((p >> 24) as u8, (p >> 16) as u8, (p >> 8) as u8)).collect::<std::collections::HashSet<_>>()
            };
            assert!(bar_cols(&lit[3], net_x, none.w) == bar_cols(&none, net_x, none.w), "{w}x{h}: drawn over the network type or the battery");
            assert!(bar_cols(&lit[3], 0.0, x0) == bar_cols(&none, 0.0, x0), "{w}x{h}: drawn left of its room");
            assert!(colours(&limited).contains(&warn) && !colours(&lit[2]).contains(&warn), "{w}x{h}: the exclamation mark");
            assert!(colours(&lit[0]).contains(&fg) && !colours(&joining).contains(&fg), "{w}x{h}: lit while it connects");
        }
    }

    /// The bar's pixels in the columns from x0 to x1 (logical).
    fn bar_cols(cv: &Canvas, x0: f32, x1: f32) -> Vec<u32> {
        let (w, h) = ((cv.w * cv.s) as u32, (STATUS_H * cv.s) as u32);
        let (c0, c1) = (((x0 * cv.s).floor().max(0.0)) as u32, ((x1 * cv.s).ceil() as u32).min(w));
        (0..h).flat_map(|y| (c0..c1).map(move |x| (x, y))).map(|(x, y)| cv.pm.pixel(x, y).map_or(0, |p| u32::from_be_bytes([p.red(), p.green(), p.blue(), p.alpha()]))).collect()
    }

    // With every mark on, the middle's text (a call, the microphone) and
    // the clock are drawn as on an empty bar: the marks make room for
    // them, on the narrow bars too.
    #[test]
    fn the_status_bar_never_draws_over_its_middle() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        for (w, h, k) in FORMS {
            for (mid, kind) in [("\u{25cf} Call 01:23", "call"), ("\u{25cf} Microphone", "mic")] {
                let draw = |s: &Status| {
                    let mut cv = Canvas::new(w, h, k, fonts);
                    status(&mut cv, s, 1.0);
                    cv
                };
                let bare = Status { time: "12:34".into(), mid: mid.into(), mid_kind: kind.into(), ..Default::default() };
                let (full, alone) = (draw(&crowded(mid, kind)), draw(&bare));
                let mw = alone.measure(Face::Bold, CAPTION, mid);
                // Centred, or where the marks that stay leave no room for
                // that, between the clock and the marks: drawn there alone.
                let at = status_layout(&full, &crowded(mid, kind)).mid_x;
                let mut reference = Canvas::new(w, h, k, fonts);
                reference.rect(0.0, 0.0, reference.w, STATUS_H, pal().bar);
                let c = if kind == "call" { pal().ok } else { pal().warn };
                crate::morph::text(&mut reference, crate::morph::key(&("status.mid", kind)), How::Digits, Face::Bold, CAPTION, at, 0.5, 2.0, mid, c);
                let (x0, x1) = (at, at + mw);
                assert!(bar_cols(&full, x0, x1) == bar_cols(&reference, x0, x1), "{w}x{h}: the marks are drawn over {mid:?}");
                if at == (alone.w - mw) / 2.0 {
                    assert!(bar_cols(&full, x0, x1) == bar_cols(&alone, x0, x1), "{w}x{h}: {mid:?} centred is not drawn as on a bar alone");
                }
                let clock = PAD + alone.measure(Face::Sans, CAPTION, "12:34");
                assert!(bar_cols(&full, 0.0, clock) == bar_cols(&alone, 0.0, clock), "{w}x{h}: the clock is drawn over");
            }
        }
    }

    // A middle too wide to be centred beside the marks that stay (the
    // secure mode on the narrow bars) moves toward the clock; one too long
    // for the bar (an app's location in the background, in English) is
    // cut between the clock and the marks. The clock is drawn as on a bar
    // without it.
    #[test]
    fn a_long_middle_moves_or_is_cut_between_the_clock_and_the_marks() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let long = "\u{25cf} Weather \u{b7} location in the background";
        for (w, h, k) in FORMS {
            for (mid, kind) in [(long, "location"), ("\u{25a0} Secure mode", "secure")] {
                let s = |mid: &str| Status { mid: mid.into(), mid_kind: kind.into(), location_bg: kind == "location", ..crowded("", "") };
                let draw = |s: &Status| {
                    let mut cv = Canvas::new(w, h, k, fonts);
                    status(&mut cv, s, 1.0);
                    cv
                };
                let (with, without) = (draw(&s(mid)), draw(&s("")));
                let clock = PAD + with.measure(Face::Sans, CAPTION, "12:34");
                assert!(bar_cols(&with, 0.0, clock + 1.0) == bar_cols(&without, 0.0, clock + 1.0), "{w}x{h}: {mid:?} is drawn over the clock");
                let lay = status_layout(&with, &s(mid));
                let end = lay.mid_x + with.measure(Face::Bold, CAPTION, &lay.mid);
                let stay = 16.0 + 6.0 + 16.0 + with.measure(Face::Bold, MICRO, "4G") + 4.0 + with.measure(Face::Bold, MICRO, "\u{62fc}") + 4.0 + 10.0 + WIFI_W;
                let marks = with.w - PAD - stay - lay.shown.iter().map(|m| mark_w(&with, &s(mid), *m)).sum::<f32>();
                assert!(lay.mid_x >= clock + STATUS_GAP && end <= marks - STATUS_GAP + 0.01, "{w}x{h}: {lay:?} ends at {end}, the marks start at {marks}");
                assert!(lay.mid == mid || lay.mid.ends_with('\u{2026}'), "{w}x{h}: {lay:?}");
            }
        }
        let narrow = Canvas::new(480, 640, 2.0, fonts);
        let lay = status_layout(&narrow, &Status { mid: long.into(), ..crowded("", "") });
        assert!(lay.mid.ends_with('\u{2026}') && lay.shown.is_empty(), "the 12-key bar: {lay:?}");
    }

    // The marks give way in GIVE_WAY's order (those that go are always
    // the first of those on), never the battery, signal, network, Wi-Fi,
    // input method or location. Without Wi-Fi a call on the 12-key bar
    // keeps only those, the QWERTY bar keeps the sound mode and VPN beside
    // it; with Wi-Fi the 12-key bar keeps VPN and the sound mode (the call
    // moves toward the clock), the QWERTY bar the sound mode; the wide bar
    // all but the speed. With nothing in the middle the speed goes on the
    // narrow bars, and VoLTE too with Wi-Fi.
    #[test]
    fn the_marks_give_way_in_order() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let call = "\u{25cf} Call 01:23";
        let shown = |(w, h, k): (u32, u32, f32), s: &Status| status_layout(&Canvas::new(w, h, k, fonts), s).shown;
        for form in FORMS {
            for mid in ["", call, "\u{25cf} Weather \u{b7} location in the background"] {
                let got = shown(form, &crowded(mid, "call"));
                assert!(GIVE_WAY.ends_with(&got), "{form:?} {mid:?}: {got:?} is not what is left after the first to go");
            }
        }
        let (t9, qwerty, wide, six_t) = (FORMS[0], FORMS[1], FORMS[2], FORMS[3]);
        let no_wifi = |mid: &str| Status { wifi: String::new(), ..crowded(mid, "call") };
        for form in [t9, six_t] {
            assert_eq!(shown(form, &no_wifi(call)), vec![], "{form:?}");
            assert_eq!(shown(form, &crowded(call, "call")), vec![Mark::Vpn, Mark::Sound], "{form:?}");
            assert_eq!(shown(form, &no_wifi("")), GIVE_WAY[1..].to_vec(), "{form:?}");
            assert_eq!(shown(form, &crowded("", "")), GIVE_WAY[2..].to_vec(), "{form:?}");
        }
        assert_eq!(shown(qwerty, &no_wifi(call)), vec![Mark::Vpn, Mark::Sound]);
        assert_eq!(shown(qwerty, &crowded(call, "call")), vec![Mark::Sound]);
        assert_eq!(shown(wide, &crowded(call, "call")), GIVE_WAY[1..].to_vec());
        for form in [qwerty, wide] {
            assert_eq!(shown(form, &crowded("", "")), GIVE_WAY.to_vec(), "{form:?}");
        }
        // On the narrow bars Wi-Fi leaves no room to centre the call: it
        // goes between the clock and the marks, which then have room for
        // VPN and the sound mode.
        for form in [t9, six_t] {
            let cv = Canvas::new(form.0, form.1, form.2, fonts);
            let clock = PAD + cv.measure(Face::Sans, CAPTION, "12:34");
            let at = status_layout(&cv, &crowded(call, "call")).mid_x;
            assert!(at >= clock + STATUS_GAP && at < (cv.w - cv.measure(Face::Bold, CAPTION, call)) / 2.0, "{form:?}: the call at {at}");
        }
        // What stays is drawn: the location's pin with a call on the narrow bar.
        let mut cv = Canvas::new(480, 640, 2.0, fonts);
        status(&mut cv, &crowded(call, "call"), 1.0);
        let mut no_pin = Canvas::new(480, 640, 2.0, fonts);
        status(&mut no_pin, &Status { location: false, ..crowded(call, "call") }, 1.0);
        assert!(cv.pm != no_pin.pm, "the pin gave way");
    }

    // The speed keeps the room of the widest one, so what else shows does
    // not change as it does.
    #[test]
    fn the_speed_keeps_its_room() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        for (w, h, k) in FORMS {
            let cv = Canvas::new(w, h, k, fonts);
            for mid in ["", "\u{25cf} Call 01:23"] {
                let at = |speed: &str| status_layout(&cv, &Status { speed: speed.into(), ..crowded(mid, "call") }).shown;
                assert_eq!(at("0.0K/s"), at("999K/s"), "{w}x{h} {mid:?}");
                assert_eq!(at("1.2M/s"), at("999K/s"), "{w}x{h} {mid:?}");
            }
        }
    }

    // The pin of the location in use takes another colour when an app out
    // of sight uses it.
    #[test]
    fn the_pin_shows_background_use() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let bar = |location: bool, location_bg: bool| {
            let mut cv = Canvas::new(480, 640, 2.0, fonts);
            status(&mut cv, &Status { time: "12:34".into(), net: "4G".into(), signal: 3, battery: 80, location, location_bg, ..Default::default() }, 1.0);
            cv.pm
        };
        let (none, front, back) = (bar(false, false), bar(true, false), bar(true, true));
        assert!(none != front && front != back && none != back, "the states look alike");
    }

    // The battery saver in force: the battery is drawn in the warning
    // colour, on a low battery too, and nowhere else changes.
    #[test]
    fn the_battery_saver_colours_the_battery() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let bar = |battery: i32, saver: bool| {
            let mut cv = Canvas::new(480, 640, 2.0, fonts);
            status(&mut cv, &Status { time: "12:34".into(), net: "4G".into(), signal: 3, battery, saver, ..Default::default() }, 1.0);
            cv
        };
        for level in [80, 10] {
            let (plain, saver) = (bar(level, false), bar(level, true));
            let w = plain.pm.width();
            let battery_x = (plain.w - PAD - 16.0) * 2.0;
            let mut warn = 0;
            for (i, (a, b)) in plain.pm.pixels().iter().zip(saver.pm.pixels()).enumerate() {
                if a == b {
                    continue;
                }
                let (x, y) = (i as u32 % w, i as u32 / w);
                assert!(x as f32 >= battery_x - 1.0 && (y as f32) < STATUS_H * 2.0, "{level}%: ({x}, {y}) changed, outside the battery");
                let p = pal().warn;
                warn += usize::from((b.red(), b.green(), b.blue()) == (p.0, p.1, p.2));
            }
            assert!(warn > 20, "{level}%: {warn} pixels of the warning colour");
        }
    }

    // A section without a title is a short gap with a hairline, the
    // separator of a list's groups of rows.
    #[test]
    fn a_section_without_a_title_is_a_short_gap() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let section = |text: &str| Node { kind: "section".into(), text: text.into(), ..Default::default() };
        let mut cv = Canvas::new(480, 640, 2.0, fonts);
        let blank = cv.pm.clone();
        let (untitled, titled) = (node(&mut cv, &section(""), PAD, 40.0, 200.0, 300.0, false), node(&mut cv, &section("Connections"), PAD, 40.0, 200.0, 300.0, false));
        assert!(untitled == SECTION_GAP && untitled < titled, "{untitled} high, a titled one {titled}");
        node(&mut cv, &section(""), PAD, 40.0, 200.0, 300.0, true);
        assert!(cv.pm != blank, "no line");
    }

    /// A code as the Shell sends one, w modules by h rows (a barcode's rows
    /// all alike), one pixel a module; dark says which modules are.
    fn code_frame(kind: &str, w: u32, h: u32, secure: bool, dark: impl Fn(u32, u32) -> bool) -> Frame {
        use base64::Engine as _;
        let px: Vec<u8> = (0..h).flat_map(|j| (0..w).map(move |i| (i, j))).flat_map(|(i, j)| [if dark(i, j) { 0u8 } else { 255 }; 3]).collect();
        let rgb = base64::engine::general_purpose::STANDARD.encode(px);
        serde_json::from_value(serde_json::json!({"screen": "a/code", "title": "T", "focus": -1, "body": [
            {"kind": "image", "image": {"w": w, "h": h, "rgb": rgb, "pixelated": true, "secure": secure,
                "code": kind, "code_note": "The barcode does not fit:", "code_text": "2812 3456 7890 1234 56"}},
            {"kind": "text", "text": "Refreshes every 30 seconds"}]})).unwrap()
    }

    // A pattern covers the whole panel, status bar included; the grid's
    // lines are one panel pixel, the cells done filled.
    #[test]
    fn pattern_fills_the_panel() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        for (pw, ph, s) in [(240, 320, 1.0), (480, 960, 2.0), (800, 352, 1.6)] {
            let px = |cv: &Canvas, x: u32, y: u32| cv.pm.pixel(x, y).map(|c| (c.red(), c.green(), c.blue())).unwrap();
            let frame = |p: serde_json::Value| -> Frame {
                serde_json::from_value(serde_json::json!({"status": {"time": "10:00", "mid": "Factory", "mid_kind": "factory"}, "title": "T", "pattern": p})).unwrap()
            };
            let mut cv = Canvas::new(pw, ph, s, fonts);
            draw(&mut cv, &frame(serde_json::json!({"color": "#ff0000"})), &mut State::default());
            for (x, y) in [(0, 0), (pw / 2, 4), (pw - 1, ph - 1), (pw / 2, ph / 2)] {
                assert_eq!(px(&cv, x, y), (255, 0, 0), "{pw}x{ph}: red at {x},{y}");
            }
            let mut cv = Canvas::new(pw, ph, s, fonts);
            let grid = serde_json::json!({"color": "#000000", "grid": [4, 6], "line": "#ffffff", "done": [0, 23], "mark": "#00ff00"});
            draw(&mut cv, &frame(grid), &mut State::default());
            let (cw, ch) = (pw / 4, ph / 6);
            assert_eq!(px(&cv, cw / 2, ch / 2), (0, 255, 0), "{pw}x{ph}: the first cell done");
            assert_eq!(px(&cv, pw - cw / 2, ph - ch / 2), (0, 255, 0), "{pw}x{ph}: the last cell done");
            assert_eq!(px(&cv, cw + cw / 2, ch / 2), (0, 0, 0), "{pw}x{ph}: a cell not done");
            assert_eq!(px(&cv, 0, ch / 2), (255, 255, 255), "{pw}x{ph}: the left edge");
            assert_eq!(px(&cv, pw - 1, ch / 2), (255, 255, 255), "{pw}x{ph}: the right edge");
            let lines = (0..pw).filter(|&x| px(&cv, x, ch + ch / 2) == (255, 255, 255)).count();
            assert_eq!(lines, 5, "{pw}x{ph}: 5 lines across, each a panel pixel");
        }
    }

    // On every form factor's panel, and a 240x320 one at one pixel a unit,
    // a code is drawn at a whole number of panel pixels a module (a reader
    // takes modules of uneven widths for others), as many as fit, centred.
    #[test]
    fn codes_are_drawn_at_whole_pixels_a_module() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let bar = |i: u32, _: u32| i.is_multiple_of(3) || i % 7 == 1;
        let qr = |i: u32, j: u32| (i * 7 + j * 3) % 5 < 2;
        for (pw, ph, s) in [(480, 640, 2.0), (640, 480, 2.0), (800, 352, 1.6), (240, 320, 1.0)] {
            for (kind, w, h, dark) in [("bar", 154, 38, &bar as &dyn Fn(u32, u32) -> bool), ("qr", 41, 41, &qr)] {
                let mut st = State::default();
                let mut cv = Canvas::new(pw, ph, s, fonts);
                draw(&mut cv, &code_frame(kind, w, h, false, dark), &mut st);
                let px = |x: u32, y: u32| cv.pm.pixel(x, y).map(|c| (c.red(), c.green(), c.blue()));
                let code = |x: u32, y: u32| matches!(px(x, y), Some((0, 0, 0)) | Some((255, 255, 255)));
                let (top, _) = st.drawn.nodes[0];
                let y0 = (top * s).ceil() as u32 + 1;
                let x0 = (0..pw).find(|&x| code(x, y0)).unwrap_or_else(|| panic!("{kind} at {pw}x{ph}: not drawn"));
                let x1 = (x0..pw).take_while(|&x| code(x, y0)).last().unwrap() + 1;
                let k = (x1 - x0) / w;
                assert!(k >= 1 && x1 - x0 == k * w, "{kind} at {pw}x{ph}@{s}: {} pixels for {w} modules", x1 - x0);
                let (y0, y1) = ((0..y0).rev().take_while(|&y| code(x0, y)).last().unwrap(), (y0..ph).take_while(|&y| code(x0, y)).last().unwrap() + 1);
                if kind == "qr" {
                    assert_eq!(y1 - y0, k * h, "{kind} at {pw}x{ph}@{s}: square");
                } else {
                    assert!(y1 - y0 >= h && y1 - y0 <= k * h, "{kind} at {pw}x{ph}@{s}: {} rows", y1 - y0);
                }
                for y in y0..y1 {
                    for x in x0..x1 {
                        let v = if dark((x - x0) / k, (y - y0) / k) { 0 } else { 255 };
                        assert_eq!(px(x, y), Some((v, v, v)), "{kind} at {pw}x{ph}@{s}, {k} pixels a module: pixel {x},{y}");
                    }
                }
                let (left, right) = (x0 as f32 - PAD * s, (pw as f32 - PAD * s) - x1 as f32);
                assert!((left - right).abs() <= 1.0, "{kind} at {pw}x{ph}@{s}: margins {left} and {right}");
                if kind == "bar" {
                    assert!(((k + 1) * w) as f32 > (pw as f32 - 2.0 * PAD * s), "{kind} at {pw}x{ph}@{s}: {k} pixels a module, more fit");
                }
            }
        }
    }

    // A code that does not fit at one pixel a module is not drawn: the
    // Shell's note and the number show, the number masked in snapshots
    // when the code is secure.
    #[test]
    fn a_code_too_wide_says_so() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let shown = |secure: bool, mask: bool| {
            let mut st = State::default();
            let mut cv = Canvas::new(240, 320, 1.0, fonts);
            cv.mask_secure = mask;
            draw(&mut cv, &code_frame("bar", 300, 75, secure, |i, _| i % 2 == 0), &mut st);
            let (top, h) = st.drawn.nodes[0];
            let colours: std::collections::HashSet<_> = (top as u32..(top + h) as u32)
                .flat_map(|y| (0..240).map(move |x| (x, y)))
                .filter_map(|(x, y)| cv.pm.pixel(x, y).map(|c| (c.red(), c.green(), c.blue())))
                .collect();
            (h, colours)
        };
        let (h, plain) = shown(false, true);
        assert!(h > 20.0 && h < 75.0, "the note is {h} high");
        assert!(!plain.contains(&(0, 0, 0)), "bars drawn");
        // The mask's label is drawn in its own yellow.
        let masked = |c: &std::collections::HashSet<(u8, u8, u8)>| c.contains(&(0xf2, 0xc9, 0x4c));
        assert!(masked(&shown(true, true).1) && !masked(&plain), "the number not masked in a snapshot");
        assert!(!masked(&shown(true, false).1), "the number masked on the panel");
    }

    // A secure page: a snapshot keeps its status bar and has one secure
    // mask under it, whatever the page, its menu or its toast hold; the
    // panel shows the page; a frame without the member or with it false
    // is drawn as before.
    #[test]
    fn a_secure_page_shows_only_its_status_bar_in_snapshots() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let page = |title: &str, line: &str, secure: Option<bool>, menu: bool| -> Frame {
            let mut f = serde_json::json!({"screen": "a/bills", "status": {"time": "10:00", "net": "4G", "signal": 3, "battery": 80},
                "title": title, "focus": 1, "soft": ["Options", "Open", "Back"], "toast": "Copied",
                "body": [{"kind": "text", "text": line}, {"kind": "item", "title": "Morning Coffee", "trailing": "-30.00", "focused": true}]});
            if let Some(s) = secure {
                f["secure"] = s.into();
            }
            if menu {
                f["overlay"] = serde_json::json!({"kind": "menu", "title": "Options", "items": [{"text": "Show the card number", "sel": true}]});
            }
            serde_json::from_value(f).unwrap()
        };
        let shot = |f: &Frame, mask: bool| {
            let mut cv = Canvas::new(480, 640, 2.0, fonts);
            cv.mask_secure = mask;
            draw(&mut cv, f, &mut State::default());
            cv.pm
        };
        let bar = (STATUS_H * 2.0) as usize * 480 * 4;
        let plain = shot(&page("Bills", "December", None, false), true);
        assert!(plain == shot(&page("Bills", "December", Some(false), false), true), "secure: false changed the snapshot");
        let a = shot(&page("Bills", "December", Some(true), false), true);
        let b = shot(&page("Card 6222 0000 1234", "Balance 9,999.00", Some(true), true), true);
        assert!(a.data()[..bar] == plain.data()[..bar], "the status bar changed");
        assert!(a.data()[bar..] != plain.data()[bar..], "the page shows in the snapshot");
        assert!(a.data()[bar..] == b.data()[bar..], "what the page holds shows under the mask");
        let label = a.pixels()[bar / 4..].iter().any(|c| (c.red(), c.green(), c.blue()) == (0xf2, 0xc9, 0x4c));
        assert!(label, "no secure mask's label");
        assert!(shot(&page("Bills", "December", Some(true), false), false) == shot(&page("Bills", "December", None, false), false), "the panel masks the page");
    }

    // An item's picture (a contact's photo) is drawn where its icon goes.
    #[test]
    fn an_items_picture_is_its_icon() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        use base64::Engine as _;
        let red = base64::engine::general_purpose::STANDARD.encode([200u8, 20, 20].repeat(16));
        let f: Frame = serde_json::from_value(serde_json::json!({"screen": "a/list", "title": "T", "focus": -1, "body": [
            {"kind": "item", "title": "Ann", "subtitle": "1001", "icon": "A", "image": {"w": 4, "h": 4, "rgb": red}}]})).unwrap();
        let mut st = State::default();
        let mut cv = Canvas::new(240, 320, 1.0, fonts);
        draw(&mut cv, &f, &mut st);
        let (top, h) = st.drawn.nodes[0];
        let c = cv.pm.pixel((PAD + 15.0) as u32, (top + h / 2.0) as u32).unwrap();
        assert_eq!((c.red(), c.green(), c.blue()), (200, 20, 20), "the picture in the icon's place");
        assert_eq!(h, 36.0, "the row is as high as any with a subtitle");
    }

    // A network row's Wi-Fi signal (report 017 §9.5) is the status bar's fan
    // in the icon's place, on every form: more of it lit for more bars
    // (none for none, 4 at most), and a padlock for a secured network.
    #[test]
    fn a_network_row_shows_its_signal() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let fg = (pal().fg.0, pal().fg.1, pal().fg.2);
        for (w, h, k) in FORMS {
            let icon = |wifi: serde_json::Value| {
                let f: Frame = serde_json::from_value(serde_json::json!({"screen": "a/wifi", "title": "Wi-Fi", "focus": -1, "body": [
                    {"kind": "item", "title": "Home", "subtitle": "Saved", "wifi": wifi}]})).unwrap();
                let mut st = State::default();
                let mut cv = Canvas::new(w, h, k, fonts);
                draw(&mut cv, &f, &mut st);
                let (top, rh) = st.drawn.nodes[0];
                let (x0, y0, n) = ((PAD + 5.0) * cv.s, (top + (rh - 20.0) / 2.0) * cv.s, (20.0 * cv.s) as u32);
                (0..n)
                    .flat_map(|dy| (0..n).map(move |dx| (x0 as u32 + dx, y0 as u32 + dy)))
                    .map(|(x, y)| cv.pm.pixel(x, y).map_or((0, 0, 0), |p| (p.red(), p.green(), p.blue())))
                    .collect::<Vec<_>>()
            };
            let none = icon(serde_json::Value::Null);
            let bars: Vec<_> = (0..=4).map(|b| icon(serde_json::json!({"bars": b}))).collect();
            let lit = |px: &Vec<(u8, u8, u8)>| px.iter().filter(|&&p| p == fg).count();
            assert!(bars[0] != none && lit(&bars[0]) == 0, "{w}x{h}: no bars is not an unlit fan");
            for b in 1..=4 {
                assert!(lit(&bars[b]) > lit(&bars[b - 1]), "{w}x{h}: {b} bars light no more than {}", b - 1);
            }
            assert!(icon(serde_json::json!({"bars": 9})) == bars[4] && icon(serde_json::json!({"bars": -2})) == bars[0], "{w}x{h}: bars outside 0-4");
            let locked = icon(serde_json::json!({"bars": 0, "secured": true}));
            let n = (20.0 * k) as usize;
            let lower_right = |px: &Vec<(u8, u8, u8)>| (n * 3 / 4..n).flat_map(|y| (n * 3 / 4..n).map(move |x| y * n + x)).filter(|&i| px[i] == fg).count();
            assert!(lower_right(&locked) > lower_right(&bars[0]), "{w}x{h}: no padlock at the lower right for a secured network");
        }
    }

    // A progress bar's note (a song's time, the share of a plan used) is
    // drawn at the right of its label's line, as the text renderer writes
    // it after the bar; the bar stays as wide as the row (a tap on it
    // seeks by its tenths of the row's width).
    #[test]
    fn a_progress_bar_shows_its_note() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let long = "x".repeat(80);
        let f: Frame = serde_json::from_value(serde_json::json!({"screen": "a/now", "title": "T", "focus": -1, "body": [
            {"kind": "progress", "trailing": "0:03 / 0:15", "fraction": 0.2},
            {"kind": "progress", "text": "0:03 / 0:15", "trailing": "Playing", "fraction": 0.2},
            {"kind": "progress", "text": long, "trailing": long, "fraction": 0.5},
            {"kind": "progress", "fraction": 0.9}]})).unwrap();
        let mut st = State::default();
        let mut cv = Canvas::new(240, 320, 1.0, fonts);
        draw(&mut cv, &f, &mut st);
        let (x0, x1) = (PAD, cv.w - PAD);
        let px = |x: f32, y: f32| {
            let c = cv.pm.pixel(x as u32, y as u32).unwrap();
            Rgb(c.red(), c.green(), c.blue())
        };
        let inked = |top: f32| -> Vec<f32> {
            (x0 as u32..x1 as u32).map(|x| x as f32).filter(|&x| (0..15).any(|dy| px(x, top + dy as f32) != pal().bg)).collect()
        };
        let rows = st.drawn.nodes.clone();
        for (i, &(top, h)) in rows[..3].iter().enumerate() {
            assert_eq!(h, 24.0, "row {i}: a line of text over the bar");
            let bar = top + 15.0 + 4.0;
            assert_eq!((px(x0 + 3.0, bar), px(x1 - 3.0, bar)), (pal().accent, pal().line), "row {i}: the bar from edge to edge");
        }
        let note = inked(rows[0].0);
        assert!(!note.is_empty(), "no note");
        assert!(note[0] > (x0 + x1) / 2.0 && note[note.len() - 1] >= x1 - 3.0, "the note not at the right: {}..{}", note[0], note[note.len() - 1]);
        let both = inked(rows[1].0);
        assert!(both[0] < x0 + 3.0 && both[both.len() - 1] >= x1 - 3.0, "the label not at the left or the note not at the right");
        assert!(both.windows(2).any(|p| p[1] - p[0] > 6.0), "no space between the label and the note");
        let cut = inked(rows[2].0);
        let gap = cut.windows(2).find(|p| p[1] - p[0] > 4.0).map(|p| p[0]).unwrap_or(x1);
        assert!((gap - (x0 + x1) / 2.0).abs() < 15.0, "a long label and note do not halve the line: the label ends at {gap}");
        assert_eq!(rows[3].1, 9.0, "a bar alone is as high as it was");
    }

    // A thumbnail (an image's blur: its picture not there yet) takes the
    // place the picture will, in an image node and a bubble, drawn smooth
    // from its few pixels in the same frame as the text around it.
    #[test]
    fn a_thumbnail_takes_its_pictures_place() {
        use base64::Engine;
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let b64 = |v: &[u8]| base64::engine::general_purpose::STANDARD.encode(v);
        // 8 × 6 pixels: red over blue.
        let thumb: Vec<u8> = (0..48).flat_map(|i| if i < 24 { [220, 40, 40] } else { [40, 40, 220] }).collect();
        let frame = |image: serde_json::Value| -> Frame {
            serde_json::from_value(serde_json::json!({"screen": "a/chat", "title": "T", "focus": -1, "body": [
                {"kind": "text", "text": "Above"},
                {"kind": "image", "image": image},
                {"kind": "bubble", "title": "A photo", "image": image}]}))
            .unwrap()
        };
        let paint = |f: &Frame| {
            let mut st = State::default();
            let mut cv = Canvas::new(240, 480, 1.0, fonts);
            draw(&mut cv, f, &mut st);
            (cv, st)
        };
        let (cv, st) = paint(&frame(serde_json::json!({"w": 160, "h": 120, "blur": {"w": 8, "h": 6, "rgb": b64(&thumb)}})));
        let (_, pic) = paint(&frame(serde_json::json!({"w": 160, "h": 120, "rgb": b64(&[128; 160 * 120 * 3])})));
        assert_eq!(st.drawn.nodes, pic.drawn.nodes, "the thumbnail's place is not the picture's");
        let px = |x: f32, y: f32| {
            let c = cv.pm.pixel(x as u32, y as u32).unwrap();
            (c.red() as i32, c.green() as i32, c.blue() as i32)
        };
        let (top, h) = st.drawn.nodes[1];
        let cx = cv.w / 2.0;
        let (upper, lower) = (px(cx, top + h * 0.1), px(cx, top + h * 0.85));
        assert!(upper.0 > 180 && upper.2 < 80 && lower.2 > 180 && lower.0 < 80, "not the thumbnail: {upper:?} over {lower:?}");
        let mid = px(cx, top + h * 0.47);
        assert!(mid.0 > 60 && mid.2 > 60, "red and blue meet sharply, not blurred: {mid:?}");
        let (top, h) = st.drawn.nodes[2];
        assert!((0..h as u32).any(|dy| px(cx, top + dy as f32).0 > 180), "the bubble has no thumbnail");
        let (top, h) = st.drawn.nodes[0];
        let bg = (pal().bg.0 as i32, pal().bg.1 as i32, pal().bg.2 as i32);
        assert!((0..cv.w as u32).any(|x| (0..h as u32).any(|dy| px(x as f32, top + dy as f32) != bg)), "no text in the frame");
    }

    // A list row, then a 3-column grid of 5 tiles 40 high, under a 24-high
    // header on a 240x320 screen.
    #[test]
    fn a_click_finds_the_node_and_tile_under_the_pointer() {
        let mut st = State::default();
        st.drawn = Drawn {
            screen: "app/home".into(),
            width: 240.0,
            top: 24.0,
            bottom: 300.0,
            soft: 300.0,
            x: 6.0,
            w: 228.0,
            nodes: vec![(27.0, 30.0), (60.0, 80.0)],
            grids: vec![None, Some((3, 40.0, 5))],
            ..Drawn::default()
        };
        let node = |i, k| Click::Node("app/home".into(), i, k);
        assert_eq!(click(&st, 120.0, 40.0), node(0, 0));
        assert_eq!(click(&st, 10.0, 70.0), node(1, 0));
        assert_eq!(click(&st, 200.0, 70.0), node(1, 2));
        assert_eq!(click(&st, 120.0, 110.0), node(1, 4));
        assert_eq!(click(&st, 200.0, 110.0), Click::Nothing, "past the last tile");
        assert_eq!(click(&st, 120.0, 10.0), Click::Nothing, "the header");
        assert_eq!(click(&st, 120.0, 200.0), Click::Nothing, "below the last node");
        assert_eq!(click(&st, 20.0, 310.0), Click::Key("tab"));
        assert_eq!(click(&st, 120.0, 310.0), Click::Key("enter"));
        assert_eq!(click(&st, 230.0, 310.0), Click::Key("f2"));
        st.drawn.covered = true;
        assert_eq!(click(&st, 120.0, 40.0), Click::Key("enter"), "a dialog is over the body");
    }

    // Settings › Accessibility: bold text draws (and measures) every text in
    // the bold face, high contrast puts it in black or white; the focus is
    // known for the magnifier: the focused row, a tile, a menu's entry.
    #[test]
    fn bold_high_contrast_and_the_focus_box() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let frame = |extra: serde_json::Value| -> Frame {
            let mut v = serde_json::json!({"screen": "a/list", "title": "T", "focus": 1, "theme": "light", "body": [
                {"kind": "item", "title": "Bluetooth", "subtitle": "On"}, {"kind": "item", "title": "Wi-Fi", "subtitle": "Home", "focused": true},
                {"kind": "grid", "columns": 3, "sel": 4, "tiles": [{"title": "1"}, {"title": "2"}, {"title": "3"}, {"title": "4"}, {"title": "5"}]}]});
            crate::frame::merge(&mut v, &extra);
            serde_json::from_value(v).unwrap()
        };
        let mut st = State::default();
        let mut plain = Canvas::new(240, 320, 1.0, fonts);
        draw(&mut plain, &frame(serde_json::json!({})), &mut st);
        let narrow = plain.measure(Face::Sans, BODY, "Bluetooth");
        let rows = st.drawn.nodes.clone();
        assert_eq!(plain.focus_box, Some((PAD, rows[1].0, plain.w - 2.0 * PAD, rows[1].1)));
        let mut bold = Canvas::new(240, 320, 1.0, fonts);
        draw(&mut bold, &frame(serde_json::json!({"bold": true})), &mut st);
        assert!(bold.measure(Face::Sans, BODY, "Bluetooth") > narrow, "the regular face measured bold");
        assert_ne!(bold.pm.data(), plain.pm.data());
        crate::canvas::set_bold(false);
        let mut hc = Canvas::new(240, 320, 1.0, fonts);
        draw(&mut hc, &frame(serde_json::json!({"contrast": true})), &mut st);
        assert_eq!(pal().dim, Rgb(0, 0, 0), "light theme, high contrast: black text");
        assert_ne!(hc.pm.data(), plain.pm.data(), "the subtitles turned black");
        // The grid's fifth tile: second row, second column.
        let mut cv = Canvas::new(240, 320, 1.0, fonts);
        draw(&mut cv, &frame(serde_json::json!({"focus": 2})), &mut st);
        let (cols, th, _) = st.drawn.grids[2].unwrap();
        let tw = (cv.w - 2.0 * PAD) / cols as f32;
        assert_eq!(cv.focus_box, Some((PAD + tw, st.drawn.nodes[2].0 + th, tw, th)));
        let menu = serde_json::json!({"overlay": {"kind": "menu", "title": "Options", "items": [{"text": "Copy"}, {"text": "Forward", "sel": true}]}});
        draw(&mut cv, &frame(menu), &mut st);
        let ((px, py, pw, ph), _, _) = st.drawn.overlay.unwrap();
        let (x, y, w, h) = cv.focus_box.unwrap();
        assert!(x >= px && y > py + 20.0 && x + w <= px + pw && y + h <= py + ph && h < 20.0, "the entry chosen: {:?} in {:?}", cv.focus_box, (px, py, pw, ph));
        set_theme("", false);
    }

    // The frame's language picks the forms of its Han characters: in
    // Traditional Chinese U+9AA8 is Taiwan's, not the Simplified form
    // every language was drawn in before, and Hong Kong's locale has its
    // own U+76F4; English and a frame naming no language (the renderer's
    // own, zh-Hans when PHONE_LANG is unset) are drawn as before.
    #[test]
    fn the_frames_language_picks_the_han_forms() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let shot = |lang: &str| {
            let f: Frame = serde_json::from_value(serde_json::json!({"screen": "a/t", "title": "\u{9aa8}\u{76f4}", "lang": lang,
                "body": [{"kind": "item", "title": "\u{9aa8}\u{9abc} \u{76f4}", "focused": true}, {"kind": "text", "text": "Kario \u{8aaa}"}], "focus": 0}))
            .unwrap();
            let mut cv = Canvas::new(240, 320, 1.0, fonts);
            draw(&mut cv, &f, &mut State::default());
            cv.pm
        };
        let (hans, hant, hk) = (shot("zh-Hans"), shot("zh-Hant"), shot("zh-Hant-HK"));
        assert!(hans != hant, "zh-Hant drawn in the Simplified forms");
        assert!(hant != hk, "zh-Hant-HK drawn in Taiwan's forms");
        assert!(shot("en") == hans, "English: the Simplified forms, as before");
        if crate::i18n::lang() == "zh-Hans" {
            assert!(shot("") == hans, "no language: the renderer's own");
        }
    }

    // The symbol table is a grid above the soft keys on every form factor
    // (it was drawn as a dialog, a line per symbol, taller than any screen).
    #[test]
    fn the_symbol_table_fits_the_screen() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let items = (0..24).map(|i| crate::frame::MenuItem { text: format!("{i}"), sel: i == 7, ..Default::default() }).collect();
        let o = Overlay { kind: "symbols".into(), title: "Symbols 1/3".into(), items, choice: 6, ..Default::default() };
        for (w, h, s) in [(480, 640, 2.0), (640, 480, 2.0), (800, 352, 1.6)] {
            let mut cv = Canvas::new(w, h, s, fonts);
            let ((_, y, _, ph), _, _) = overlay(&mut cv, &o, 0.0, &mut Vec::new()).expect("a panel");
            assert!(y >= STATUS_H && y + ph <= cv.h - SOFT_H, "{w}x{h}: the panel is {y}..{} of {}", y + ph, cv.h);
        }
    }

    // The on-screen keypad sits right above the soft keys, the candidate
    // rows and the body above it; a touch on a key, or the gap around its
    // cap, says the key's id, a gap without one nothing of the keypad;
    // the layout gives the keys' cells for the selftest to aim at.
    #[test]
    fn the_keypad_is_drawn_above_the_soft_keys() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let key = |id: &str, label: &str| serde_json::json!({"id": id, "label": label});
        let f: Frame = serde_json::from_value(serde_json::json!({
            "screen": "app/form", "title": "Form", "soft": ["Options", "", ""],
            "body": [{"kind": "input", "placeholder": "Time", "focused": true}],
            "ime": [{"items": ["a", "b"], "sel": 0, "active": true}],
            "keypad": {"rows": [
                [key("1", "1"), key("2", "2"), key("3", "3"), key("backspace", "\u{232b}")],
                [key("", ""), key("0", "0"), key("", ""), key("enter", "OK")],
            ]},
        }))
        .unwrap();
        let mut cv = Canvas::new(480, 640, 2.0, fonts);
        let mut st = State::default();
        draw(&mut cv, &f, &mut st);
        let top = 320.0 - SOFT_H - 2.0 * KEY_H;
        assert_eq!(st.drawn.bottom, top - IME_H, "the body ends above the candidate row");
        assert_eq!(hit(&st, 90.0, top + 10.0), Hit::Key("2".into()));
        assert_eq!(hit(&st, 61.0, top + 1.0), Hit::Key("2".into()), "the gap around the cap");
        assert_eq!(hit(&st, 230.0, top + KEY_H + 20.0), Hit::Key("enter".into()));
        assert_eq!(hit(&st, 10.0, top + KEY_H + 20.0), Hit::Key(String::new()), "a gap: no key");
        assert_eq!(hit(&st, 120.0, top - 5.0), Hit::Ime(0));
        assert_eq!(hit(&st, 120.0, 315.0), Hit::Soft(1));
        let l = take_layout(&mut st).unwrap();
        let keys = l["keys"].as_array().unwrap();
        assert_eq!(keys.len(), 6);
        assert_eq!(keys[5], serde_json::json!({"id": "enter", "x": 180.0, "y": top + KEY_H, "w": 60.0, "h": KEY_H}));
        let plain: Frame = serde_json::from_value(serde_json::json!({"screen": "app/form", "body": []})).unwrap();
        draw(&mut cv, &plain, &mut st);
        assert!(st.drawn.keys.is_empty(), "no keypad, no keys");
        assert_eq!(hit(&st, 90.0, top + 10.0), Hit::Body("app/form".into(), None));
    }

    // A full keyboard's keys take their shares of the row (w, one key
    // when absent): ten letters on the 6T's 240 pixels are 24 each, and
    // Shift, Backspace and the space bar the rest; a key that is on looks
    // apart from one that is off; a label too wide for its key shrinks
    // before it is cut.
    #[test]
    fn a_full_keyboard_shares_the_row_by_its_keys_widths() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let key = |id: &str, w: f32, style: &str| serde_json::json!({"id": id, "label": id, "w": w, "style": style});
        let letters: Vec<_> = "qwertyuiop".chars().map(|c| key(&c.to_string(), 0.0, "")).collect();
        let keyboard = |shift: &str| -> Frame {
            serde_json::from_value(serde_json::json!({
                "screen": "app/form", "body": [{"kind": "input", "focused": true}],
                "keypad": {"rows": [
                    letters,
                    [key("shift", 1.5, shift), key("z", 0.0, ""), key("x", 0.0, ""), key("c", 0.0, ""), key("v", 0.0, ""),
                     key("b", 0.0, ""), key("n", 0.0, ""), key("m", 0.0, ""), key("backspace", 1.5, "fn")],
                    [key("marks", 1.25, "fn"), key(".com", 1.5, ""), key("space", 4.0, ""), key("enter", 1.25, "ok")],
                ]},
            }))
            .unwrap()
        };
        let mut cv = Canvas::new(240, 400, 1.0, fonts);
        let mut st = State::default();
        draw(&mut cv, &keyboard(""), &mut st);
        let l = take_layout(&mut st).unwrap();
        let keys = l["keys"].as_array().unwrap();
        let cell = |id: &str| keys.iter().find(|k| k["id"] == id).unwrap_or_else(|| panic!("no key {id}")).clone();
        let top = 400.0 - SOFT_H - 3.0 * KEY_H;
        assert_eq!(cell("q"), serde_json::json!({"id": "q", "x": 0.0, "y": top, "w": 24.0, "h": KEY_H}));
        assert_eq!(cell("p")["x"], 216.0);
        assert_eq!(cell("shift")["w"], 36.0);
        assert_eq!(cell("z")["x"], 36.0);
        assert_eq!(cell("backspace")["x"], 204.0);
        assert_eq!(cell("space")["w"], 120.0);
        assert_eq!(cell("enter")["x"], 202.5);
        assert_eq!(hit(&st, 2.0, top + KEY_H + 10.0), Hit::Key("shift".into()));
        assert_eq!(hit(&st, 238.0, top + 2.0 * KEY_H + 10.0), Hit::Key("enter".into()));
        let off = cv.pm.data().to_vec();
        draw(&mut cv, &keyboard("on"), &mut st);
        assert_ne!(cv.pm.data(), &off[..], "Shift on looks as Shift off");
        assert_eq!(key_label(&cv, "q", TITLE, 18.0), (TITLE, "q".to_string()));
        let narrow = cv.measure(Face::Bold, TITLE, ".com") - 2.0;
        let (size, label) = key_label(&cv, ".com", TITLE, narrow);
        assert!(size < TITLE && label == ".com", "{label:?} at {size}");
        let (size, label) = key_label(&cv, "a label far too long", TITLE, 30.0);
        assert!(size == CAPTION && label.ends_with('\u{2026}'), "{label:?} at {size}");
    }

    // A touch on the screen last drawn: the bars, a candidate row, a body
    // node and a grid's tile; over a menu what it picks, its panel, the
    // soft keys under its scrim and the screen around it; a full-screen
    // overlay covers the soft keys too.
    #[test]
    fn a_touch_hits_what_is_drawn_there() {
        let mut st = State {
            drawn: Drawn {
                screen: "app/home".into(),
                width: 240.0,
                top: 38.0,
                bottom: 282.0,
                soft: 300.0,
                x: 6.0,
                w: 228.0,
                nodes: vec![(41.0, 30.0), (74.0, 80.0)],
                grids: vec![None, Some((3, 40.0, 5))],
                title: true,
                ..Drawn::default()
            },
            ..State::default()
        };
        let body = |n| Hit::Body("app/home".into(), n);
        assert_eq!(hit(&st, 120.0, 8.0), Hit::Status);
        assert_eq!(hit(&st, 120.0, 30.0), Hit::Title);
        assert_eq!(hit(&st, 120.0, 50.0), body(Some((0, 0))));
        assert_eq!(hit(&st, 120.0, 120.0), body(Some((1, 4))), "the second row's middle tile");
        assert_eq!(hit(&st, 200.0, 120.0), body(None), "past the last tile");
        assert_eq!(hit(&st, 120.0, 200.0), body(None), "below the last node");
        assert_eq!(hit(&st, 120.0, 290.0), Hit::Ime(0));
        assert_eq!(hit(&st, 10.0, 310.0), Hit::Soft(0));
        assert_eq!(hit(&st, 120.0, 310.0), Hit::Soft(1));
        assert_eq!(hit(&st, 239.0, 310.0), Hit::Soft(2));
        st.drawn.overlay_kind = "menu".into();
        st.drawn.overlay = Some(((6.0, 200.0, 228.0, 96.0), MENU_SCRIM, true));
        st.drawn.picks = vec![((9.0, 224.0, 222.0, 19.0), Pick::Item(1)), ((9.0, 243.0, 222.0, 19.0), Pick::Item(2))];
        assert_eq!(hit(&st, 120.0, 250.0), Hit::Overlay("menu".into(), Some(Pick::Item(2))));
        assert_eq!(hit(&st, 120.0, 210.0), Hit::Overlay("menu".into(), None), "the menu's title");
        assert_eq!(hit(&st, 120.0, 100.0), Hit::Outside("menu".into()));
        assert_eq!(hit(&st, 230.0, 310.0), Hit::Soft(2), "the soft keys show under the scrim");
        assert_eq!(hit(&st, 120.0, 8.0), Hit::Status);
        st.drawn.overlay_kind = "incoming".into();
        st.drawn.overlay = None;
        st.drawn.picks = vec![((6.0, 244.0, 110.0, 28.0), Pick::Choice(0)), ((124.0, 244.0, 110.0, 28.0), Pick::Choice(1))];
        assert_eq!(hit(&st, 200.0, 250.0), Hit::Overlay("incoming".into(), Some(Pick::Choice(1))));
        assert_eq!(hit(&st, 120.0, 310.0), Hit::Overlay("incoming".into(), None), "full screen: no soft keys");
        st.drawn = Drawn { width: 240.0, soft: 300.0, idle: true, ..Drawn::default() };
        assert_eq!(hit(&st, 120.0, 150.0), Hit::Idle);
        assert_eq!(hit(&st, 120.0, 310.0), Hit::Soft(1));
        st.drawn.boot = true;
        assert_eq!(hit(&st, 120.0, 310.0), Hit::Boot);
        assert_eq!(Hit::Soft(1).json(), serde_json::json!({"area": "soft", "soft": 1}));
        assert_eq!(body(Some((1, 2))).json(), serde_json::json!({"area": "body", "screen": "app/home", "node": 1, "tile": 2}));
        assert_eq!(body(None).json(), serde_json::json!({"area": "body", "screen": "app/home"}));
        assert_eq!(Hit::Overlay("perm".into(), Some(Pick::Choice(0))).json(), serde_json::json!({"area": "overlay", "kind": "perm", "choice": 0}));
        assert_eq!(Hit::Overlay("picker".into(), Some(Pick::Tile(4))).json()["tile"], 4);
        assert_eq!(Hit::Outside("menu".into()).json(), serde_json::json!({"area": "outside", "kind": "menu"}));
    }

    // What a touch picks is where it is drawn: a menu's entries by their
    // index in the frame's items (headers counted, the entries above the
    // shown ones too), a dialog's buttons, a picker's tiles.
    #[test]
    fn an_overlay_says_where_its_entries_are() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let frame = |overlay: serde_json::Value| -> Frame {
            serde_json::from_value(serde_json::json!({"screen": "a/list", "title": "T", "soft": ["Options", "Select", "Back"], "body": [{"kind": "item", "title": "Row"}], "overlay": overlay})).unwrap()
        };
        let centre = |st: &State, p: Pick| {
            let ((x, y, w, h), _) = *st.drawn.picks.iter().find(|(_, q)| *q == p).unwrap_or_else(|| panic!("{p:?} not drawn"));
            (x + w / 2.0, y + h / 2.0)
        };
        let mut st = State::default();
        let mut cv = Canvas::new(240, 320, 1.0, fonts);
        let mut items: Vec<serde_json::Value> = vec![serde_json::json!({"header": true, "text": "Row"})];
        items.extend((0..30).map(|i| serde_json::json!({"text": format!("Entry {i}"), "sel": i == 25})));
        draw(&mut cv, &frame(serde_json::json!({"kind": "menu", "title": "Options", "items": items})), &mut st);
        assert!(!st.drawn.picks.iter().any(|(_, p)| *p == Pick::Item(0)), "the header is no entry, and scrolled off");
        let (x, y) = centre(&st, Pick::Item(26));
        assert_eq!(hit(&st, x, y), Hit::Overlay("menu".into(), Some(Pick::Item(26))), "the entry chosen, item 26 of the frame");
        let below = centre(&st, Pick::Item(25));
        assert_eq!(hit(&st, below.0, below.1 + 19.0), hit(&st, x, y), "the rows meet");
        draw(&mut cv, &frame(serde_json::json!({"kind": "confirm", "lines": ["Delete it?"], "choices": ["Delete", "Cancel"]})), &mut st);
        for i in 0..2 {
            let (x, y) = centre(&st, Pick::Choice(i));
            assert_eq!(hit(&st, x, y), Hit::Overlay("confirm".into(), Some(Pick::Choice(i))));
        }
        assert_eq!(hit(&st, 120.0, 30.0), Hit::Outside("confirm".into()));
        let tiles: Vec<serde_json::Value> = (0..6).map(|i| serde_json::json!({"title": format!("{i}")})).collect();
        draw(&mut cv, &frame(serde_json::json!({"kind": "picker", "title": "Photos", "columns": 3, "tiles": tiles})), &mut st);
        let (x, y) = centre(&st, Pick::Tile(4));
        assert_eq!(hit(&st, x, y), Hit::Overlay("picker".into(), Some(Pick::Tile(4))));
        assert_eq!(hit(&st, 120.0, 310.0), Hit::Overlay("picker".into(), None), "the picker covers the soft keys");
    }

    // A code to type on another device (a Bluetooth keyboard's passkey) is
    // drawn large in the dialog, in place of the PIN's dots: the bars under
    // the characters typed in `ok`, the others in `line`.
    #[test]
    fn a_code_to_type_is_drawn_large_and_marked() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let frame = |overlay: serde_json::Value| -> Frame {
            serde_json::from_value(serde_json::json!({"screen": "settings/bt_pair", "title": "T", "soft": ["Options", "Select", "Back"], "body": [], "overlay": overlay})).unwrap()
        };
        let pair = |digits: &str| serde_json::json!({"kind": "auth", "title": "Bluetooth pairing", "lines": ["Type it"], "pin": [2, 6], "digits": digits});
        let mut st = State::default();
        let mut cv = Canvas::new(240, 320, 1.0, fonts);
        draw(&mut cv, &frame(pair("")), &mut st);
        let dots = st.drawn.overlay.unwrap().0 .3;
        draw(&mut cv, &frame(pair("004829")), &mut st);
        let ((x, y0, w, h), _, _) = st.drawn.overlay.unwrap();
        let (cell, size) = digit_cells(6, w - 20.0);
        assert!(size >= HEADLINE && h > dots, "size {size}, the dialog {h} high, {dots} with dots");
        let bar = (y0 + 10.0 + 20.0 + 16.0 + 4.0 + size + 6.0).floor() as u32 + 1;
        let x0 = x + (w - cell * 6.0) / 2.0;
        for (i, want) in [(0, pal().ok), (1, pal().ok), (2, pal().line), (5, pal().line)] {
            let c = cv.pm.pixel((x0 + cell * (i as f32 + 0.5)) as u32, bar).unwrap();
            assert_eq!((c.red(), c.green(), c.blue()), (want.0, want.1, want.2), "the bar under character {i}");
        }
    }

    // The photo picker and the share sheet keep the chosen tile on screen
    // on each form factor, whole rows above their lines, with the body's
    // scroll bar at the top, at the end or between; a grid that fits is
    // drawn from its top as before, with no bar.
    #[test]
    fn a_picker_keeps_its_choice_on_screen() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let photos = |n: usize, columns: i32, choice: i32| Overlay {
            kind: "picker".into(),
            title: "Choose a photo".into(),
            lines: vec!["Only the chosen one goes to Chat".into()],
            footer: vec!["OK choose · Back cancel".into()],
            tiles: (0..n).map(|i| Tile { icon: "P".into(), title: format!("Photo {i}"), focused: i as i32 == choice, ..Default::default() }).collect(),
            columns,
            choice,
            ..Default::default()
        };
        let line = |cv: &Canvas, y: f32| {
            let c = cv.pm.pixel(((cv.w - 2.0) * cv.s) as u32, (y * cv.s) as u32).unwrap();
            let l = pal().line;
            (c.red(), c.green(), c.blue()) == (l.0, l.1, l.2)
        };
        let top = STATUS_H + TITLE_H + 4.0;
        for (w, h, s, cols, fit) in [(480, 640, 2.0, 3, 3), (640, 480, 2.0, 4, 2), (800, 352, 1.6, 5, 1)] {
            let mut cv = Canvas::new(w, h, s, fonts);
            let th = (cv.w - 2.0 * PAD) / cols as f32;
            let end = top + fit as f32 * th;
            for choice in [0, 1, cols * fit, 17, 38, 39] {
                let mut picks = Vec::new();
                picker(&mut cv, &photos(40, cols, choice), &mut picks);
                let at = |i: usize| picks.iter().find(|(_, p)| *p == Pick::Tile(i)).map(|((_, y, _, _), _)| *y);
                let y = at(choice as usize).unwrap_or_else(|| panic!("{w}x{h}: tile {choice} chosen, not drawn"));
                let (row, cols, fit) = ((choice / cols) as usize, cols as usize, fit as usize);
                assert!(y >= top && y + th <= end + 0.01, "{w}x{h}: tile {choice} at {y}..{}, the grid {top}..{end}", y + th);
                assert!(picks.iter().all(|((_, y, _, h), _)| *y >= top && y + h <= end + 0.01), "{w}x{h}, tile {choice}: a tile below the grid");
                let first = row.saturating_sub(fit - 1);
                assert_eq!(at(first * cols), Some(top), "{w}x{h}, tile {choice}: row {first} first, as a menu scrolls");
                assert!(first == 0 || at(first * cols - 1).is_none(), "{w}x{h}, tile {choice}: the row above still drawn");
                let last = 40usize.div_ceil(cols) - fit;
                assert_eq!((line(&cv, top + 4.0), line(&cv, end - 4.0)), (first == 0, first == last), "{w}x{h}, tile {choice}: the bar for row {first} of {last}");
            }
            let all = cols * fit;
            let mut picks = Vec::new();
            picker(&mut cv, &photos(all as usize, cols, all - 1), &mut picks);
            assert_eq!(picks.len(), all as usize, "{w}x{h}: {all} tiles fit");
            for ((_, y, _, _), p) in &picks {
                let Pick::Tile(i) = *p else { panic!("{p:?}") };
                assert_eq!(*y, top + (i / cols as usize) as f32 * th, "{w}x{h}: tile {i} moved");
            }
            assert!(!line(&cv, top + 4.0) && !line(&cv, end - 4.0), "{w}x{h}: a bar on a grid that fits");
        }
    }
}
