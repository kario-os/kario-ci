//! Lays out and draws one frame: our own design (flat, high contrast, text
//! on a grid), independent of phone-gui. The shell owns all semantics; this
//! only decides how things look.

use std::hash::{Hash, Hasher};
use std::rc::Rc;
use std::time::{Duration, Instant};

use tiny_skia::Pixmap;

use crate::canvas::{Canvas, Face, Han, IRect, Rgb};
use crate::design::*;
use crate::frame::{Boot, Charger, Frame, Idle, Image, ImeRow, Keypad, Node, Overlay, Status, Tile};
use crate::i18n::t;
use crate::morph::{How, Morphs};
use crate::motion::Slide;
use crate::reflow::{Reflow, Row, Way};

/// A value easing from what is on screen to its target in `ms`: from rest
/// eased out (cubic); a new target while it moves goes on from where it is
/// at the speed it has, on a cubic Hermite curve that comes to rest on the
/// target in the same time, so neither the place nor the speed jumps
/// (37-motion.md §3). The speed it goes on with is cut to what never takes
/// it past the target, and is 0 when the target is behind it; on a spring
/// (`spring_to`) it goes past and back.
#[derive(Default, Clone, Copy)]
pub struct Ease {
    from: f32,
    to: f32,
    start: Option<Instant>,
    ms: f32,
    /// The speed at the start, in averages ((to - from) / ms): 3 is the
    /// ease-out cubic's; from 0 to 3 the curve never passes the target.
    a: f32,
    spring: bool,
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
        if self.spring {
            return crate::motion::spring(t, self.a);
        }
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
        let v = if self.spring { crate::motion::spring_speed(t, self.a) } else { (1.0 - t) * (self.a + t * (6.0 - 3.0 * self.a)) };
        (self.to - self.from) / self.ms * v
    }

    /// Without now (no live display) the value is the target at once.
    pub fn retarget(&mut self, to: f32, now: Option<Instant>, ms: f32) {
        self.go(to, now, ms, false);
    }

    /// As retarget, on a spring where Appearance › Motion is springy
    /// (motion::springy): past the target and back, in SPRING_STRETCH
    /// times as long, from rest or at the speed it has.
    pub fn spring_to(&mut self, to: f32, now: Option<Instant>, ms: f32) {
        let spring = crate::motion::springy();
        self.go(to, now, if spring { ms * crate::motion::SPRING_STRETCH } else { ms }, spring);
    }

    fn go(&mut self, to: f32, now: Option<Instant>, ms: f32, spring: bool) {
        if (to - self.to).abs() < 0.01 {
            return;
        }
        if now.is_none() {
            *self = Ease { from: to, to, start: None, ms, a: 3.0, spring: false };
            return;
        }
        let from = self.value(now);
        let d = to - from;
        let (rest, lo, hi) = if spring { (0.0, -crate::motion::SPRING_MAX_A, crate::motion::SPRING_MAX_A) } else { (3.0, 0.0, 3.0) };
        let a = if !self.running(now) {
            rest
        } else if d.abs() > f32::EPSILON {
            (self.speed(now) * ms / d).clamp(lo, hi)
        } else {
            0.0
        };
        *self = Ease { from, to, start: now, ms, a, spring };
    }

    pub fn jump(&mut self, to: f32) {
        *self = Ease { from: to, to, start: None, ms: 0.0, a: 3.0, spring: false };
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

    /// Without now (no live display, motion reduced or off) it is there at
    /// once; springy, past it and back.
    fn retarget(&mut self, to: (f32, f32), now: Option<Instant>) {
        self.a.spring_to(to.0, now, FOCUS_MS);
        self.b.spring_to(to.1, now, FOCUS_MS);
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
    /// The number of the frame drawn or laid out last and the body of the
    /// dialog it shows where the Shell scrolls it (dialog_rows), until
    /// layout_msg sends them.
    dialog: Option<(u64, [usize; 2])>,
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
    /// The focused field as last laid out: a value longer than its box
    /// stays scrolled where it was while the caret shows in it, so a
    /// finger dragging the caret finds the characters where it saw them.
    field: Option<Field>,
    spin: Option<Instant>,
    typed: bool,
    spun: bool,
    /// The highlight gliding over the focused grid's tiles and over each
    /// candidate row, with what it glides over.
    grid: Option<(u64, Glide)>,
    ime: Vec<Option<(u64, Glide)>>,
    /// Since when the battery charges, since when charger mode's band
    /// pulses and since when the overlay's phase runs (which overlay);
    /// whether the frame being drawn has each.
    charge: Option<Instant>,
    pulse: Option<Instant>,
    phase: Option<(u64, Instant)>,
    charged: bool,
    pulsed: bool,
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
    /// Appearance as the frame last drawn has it (transitions: motion.rs).
    look: crate::frame::Appearance,
    /// OK held (`press`): what it confirmed as it went down (press_key)
    /// and whether it is still down; whether a frame is to be drawn for
    /// it; how far that is pressed (0 to 1, past either on the spring),
    /// and in the frame being drawn.
    press: Option<(u64, bool)>,
    press_due: bool,
    squash: Ease,
    pressed: f32,
    /// Since when the animated wallpaper runs; whether the frame being
    /// drawn shows it.
    wall: Option<Instant>,
    walled: bool,
    /// What a menu or dialog is over, blurred (Appearance › Blur), with a
    /// key of what it was made of; whether the frame being drawn shows it.
    backdrop: Option<(u64, Rc<Pixmap>)>,
    blurred: bool,
    /// The standby screen's wallpaper as last drawn, for a page sliding
    /// over it with parallax (`idle_backdrop`).
    idle_back: Option<IdleBack>,
}

/// What the standby screen last drew under its text: its photo, or the
/// kind of wallpaper and how far an animated one had run, in its rows.
#[derive(Clone)]
struct IdleBack {
    photo: Option<Image>,
    kind: String,
    phase: f32,
    top: f32,
    bottom: f32,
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
    /// The body is a web page full screen on the whole panel (`full_page`).
    full: bool,
    /// A menu's or dialog's panel (x, y, w, h), its scrim's alpha, and
    /// whether it is a menu rising from behind the soft keys (not one by
    /// its row, which moves a short way, as a dialog).
    overlay: Option<OverlayPanel>,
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
    /// The candidate rows' cells, from the top: each one's x, width and
    /// item in the row's `items`.
    ime: Vec<Vec<(f32, f32, usize)>>,
}

/// Where an overlay's entry, choice or tile is drawn (x, y, w, h), and which.
type Spot = ((f32, f32, f32, f32), Pick);

/// A menu's or dialog's panel (x, y, w, h), its scrim's alpha, and whether
/// it is a menu (Drawn::overlay).
type OverlayPanel = ((f32, f32, f32, f32), f32, bool);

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
    /// A candidate row of the input method, from the top, and the item of
    /// its `items` drawn there (none between and beside them).
    Ime(usize, Option<usize>),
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
            Hit::Ime(r, None) => json!({"area": "ime", "row": r}),
            Hit::Ime(r, Some(i)) => json!({"area": "ime", "row": r, "item": i}),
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
    if d.full {
        return Hit::Body(d.screen.clone(), node_at(d, x, y));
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
        let r = ((y - d.bottom) / IME_H) as usize;
        // A cell takes the half of the gap on either side of it.
        let item = d.ime.get(r).and_then(|cells| cells.iter().find(|&&(cx, cw, _)| x >= cx - 1.0 && x < cx + cw + 1.0)).map(|c| c.2);
        return Hit::Ime(r, item);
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
/// send: take_layout's geometry with the number of the frame it is of,
/// and with each frame showing a dialog the Shell scrolls, its body
/// (`dialog`), alone where the frame's geometry is not new or not laid
/// out (the standby screen under the anti-theft lock).
pub fn layout_msg(st: &mut State) -> Option<serde_json::Value> {
    let laid = st.laid;
    let dialog = st.dialog.take();
    let (n, layout) = match (take_layout(st), dialog) {
        (Some(l), _) => (laid, Some(l)),
        (None, Some((n, _))) => (n, None),
        (None, None) => return None,
    };
    let mut m = serde_json::json!({"t": "layout", "n": n});
    if let Some(l) = layout {
        m["layout"] = l;
    }
    if let Some((_, [lines, shown])) = dialog.filter(|d| d.0 == n) {
        m["dialog"] = serde_json::json!({"lines": lines, "shown": shown});
    }
    Some(m)
}

/// Notes the body of the dialog frame f shows where the Shell scrolls it
/// (dialog_rows), for the next "layout" message.
fn note_dialog(cv: &Canvas, f: &Frame, st: &mut State) {
    st.dialog = dialog_rows(cv, f).map(|rows| (st.frame, rows));
}

/// Lays the frame out without painting (headless: the shell still learns
/// the geometry of every frame).
pub fn layout(cv: &mut Canvas, f: &Frame, st: &mut State) {
    set_look(f);
    set_text(f);
    note_dialog(cv, f, st);
    if f.boot.is_some() || f.idle.is_some() || f.charger.is_some() {
        return;
    }
    if full_page(f) {
        full_layout(cv, f, st);
        return;
    }
    let bottom = body_bottom(cv, f);
    let top = if f.title.is_empty() { STATUS_H } else { STATUS_H + TITLE_H };
    arrange(cv, f, st, top, bottom);
}

/// Whether frame f shows its one node, a web page full screen, alone on
/// the whole panel (`fullscreen`): nothing of the Shell's over it.
fn full_page(f: &Frame) -> bool {
    f.fullscreen && f.body.len() == 1 && f.overlay.is_none() && f.idle.is_none() && f.boot.is_none()
}

/// The geometry of a page full screen (`full_page`), for touches on it and
/// the shell: a body of the panel's size, the page at its top left.
fn full_layout(cv: &Canvas, f: &Frame, st: &mut State) {
    let (w, h) = (cv.w, cv.h);
    let geometry = serde_json::json!({"screen": f.screen, "area": h, "offset": 0.0, "top": 0.0, "left": 0.0, "width": w,
        "content": h, "nodes": [{"y": 0.0, "h": h}]});
    if st.layout.as_ref() != Some(&geometry) || st.every_frame && st.laid != st.frame {
        (st.layout, st.layout_sent, st.laid) = (Some(geometry), false, st.frame);
    }
}

/// A web page full screen (`full_page`) on the whole panel, on black: no
/// status bar, title, soft keys or candidate rows.
fn draw_full(cv: &mut Canvas, f: &Frame, st: &mut State) {
    full_layout(cv, f, st);
    let (w, h) = (cv.w, cv.h);
    (st.drawn.screen, st.drawn.top, st.drawn.bottom, st.drawn.soft, st.drawn.x, st.drawn.w) = (f.screen.clone(), 0.0, h, h, 0.0, w);
    st.drawn.nodes.push((0.0, h));
    st.drawn.grids.push(None);
    cv.rect(0.0, 0.0, w, h, Rgb(0, 0, 0));
    if let Some(img) = f.body[0].image.as_ref().filter(|i| i.w > 0) {
        cv.video(img, 0.0, 0.0, w, h);
    }
}

/// More frames are due before the motion settles.
pub fn animating(st: &State) -> bool {
    motions(st).next().is_some()
}

/// What of the motion still moves, by name (a frame whose motion never
/// settles says what: timing.rs).
pub fn moving(st: &State) -> Vec<&'static str> {
    motions(st).collect()
}

fn motions(st: &State) -> impl Iterator<Item = &'static str> {
    let glides = st.grid.iter().chain(st.ime.iter().flatten()).any(|(_, g)| g.running(st.now));
    [
        ("scroll", st.shown.running(st.now)),
        ("focus", st.fade.running(st.now)),
        ("banner", st.banner.running(st.now)),
        ("toast", st.toast.running(st.now)),
        ("highlight", glides),
        ("bump", st.nudge(1.0).is_some()),
        ("text", st.morphs.running(st.now)),
        ("switch", st.morphs.switching(st.now)),
        ("rows", st.reflow.running(st.now)),
        ("press", st.press_due || st.squash.running(st.now)),
    ]
    .into_iter()
    .filter_map(|(name, on)| on.then_some(name))
}

/// A knock at the end of the list that never ends: a motion that never
/// settles, for the tests of what stops one.
#[cfg(test)]
pub(crate) fn knock_forever(st: &mut State) {
    st.bump = st.now.map(|t| (t + Duration::from_secs(86_400), (0, 1)));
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
/// fills a step, charger mode's band shows or hides, the overlay's phase
/// steps on, a marquee's text moves a panel pixel or starts or ends its
/// pause (only that little is painted again), the animated wallpaper
/// steps on (all of the standby screen).
pub fn next_tick(st: &State, now: Instant) -> Option<Instant> {
    let next = |since: Instant, every: Duration| since + every * (ticks(since, now, every) + 1);
    let marquee = |m: Marquee| now + crate::motion::marquee_at(now.saturating_duration_since(m.since), m.run, m.step).1;
    [
        st.caret.map(|(_, t)| next(t, CARET)),
        st.spin.map(|t| next(t, SPIN_STEP)),
        st.charge.map(|t| next(t, CHARGE_STEP)),
        st.pulse.map(|t| next(t, CHARGER_STEP)),
        st.wall.map(|t| next(t, WALL_STEP)),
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
const CHARGER_STEP: Duration = Duration::from_millis(crate::motion::CHARGER_MS);
const PHASE_STEP: Duration = Duration::from_millis(crate::motion::PHASE_MS);

/// The Han forms of the frame's language (the renderer's own when it
/// names none).
pub fn han(f: &Frame) -> Han {
    Han::of(if f.lang.is_empty() { crate::i18n::lang() } else { &f.lang })
}

/// Text as the frame has it: bold or not, the Han forms of its language.
fn set_text(f: &Frame) {
    crate::canvas::set_bold(f.bold);
    crate::canvas::set_han(han(f));
}

/// Settings › Display › Appearance › Icons: how an app without a picture
/// of its own shows its glyph.
#[derive(Clone, Copy, PartialEq, Debug)]
enum Icons {
    Tile,
    Round,
    Tinted,
}

thread_local! {
    static ICONS: std::cell::Cell<Icons> = const { std::cell::Cell::new(Icons::Tile) };
}

/// The look the frame names: its theme in its accent, with high-contrast
/// text or not, the terminal theme's face and corners, the icons, and
/// springs for standard motion.
fn set_look(f: &Frame) {
    let look = &f.appearance;
    set_palette(&f.theme, &look.accent, f.contrast);
    crate::canvas::set_terminal(terminal(&f.theme));
    let icons = match look.icons.as_str() {
        "round" => Icons::Round,
        "tinted" => Icons::Tinted,
        _ => Icons::Tile,
    };
    ICONS.with(|i| i.set(icons));
    crate::motion::set_spring(look.spring && f.motion.is_empty());
}

pub fn draw(cv: &mut Canvas, f: &Frame, st: &mut State) {
    crate::canvas::next_frame();
    set_look(f);
    set_text(f);
    if st.look != f.appearance {
        st.look = f.appearance.clone();
    }
    (st.typed, st.spun, st.charged, st.pulsed, st.phased, st.marqueed, st.walled, st.blurred) = (false, false, false, false, false, false, false, false);
    let fresh = f.transition.as_ref().is_some_and(|t| t.n != st.tn);
    if let Some(t) = &f.transition {
        st.tn = t.n;
    }
    st.settled = f.motion == "off" || fresh || st.moving;
    st.morphs.begin(if st.settled { None } else { st.now }, f.motion == "reduced");
    cv.morphs = Some(std::mem::take(&mut st.morphs));
    st.pressed = pressing(st, f);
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
    if !st.pulsed {
        st.pulse = None;
    }
    if !st.phased {
        (st.phase, st.phase_run) = (None, None);
    }
    if !st.walled {
        st.wall = None;
    }
    if !st.blurred {
        st.backdrop = None;
    }
}

/// OK went down or up (main.rs, from the keyboards; 37-motion.md §4): on
/// Appearance's springs with standard motion, what it confirms in frame
/// f, the frame on the panel, is drawn shrunk while it is down and springs
/// back as it goes up. True: a frame is to be drawn for it now.
pub fn press(st: &mut State, f: &Frame, down: bool) -> bool {
    if down {
        st.press = press_key(f).map(|k| (k, true));
    } else if let Some(p) = st.press.as_mut() {
        p.1 = false;
    }
    st.press_due = f.appearance.spring && f.motion.is_empty() && st.press.is_some() && (down || st.squash.ends().1 != 0.0);
    st.press_due
}

/// A key of what OK confirms in frame f where it is drawn pressed: the
/// menu's entry chosen or a dialog's button chosen, else the focused row,
/// button or grid's tile; None for anything else (a field, a call).
fn press_key(f: &Frame) -> Option<u64> {
    match &f.overlay {
        Some(o) if o.kind == "menu" => o.items.iter().position(|it| it.sel && !it.header).map(|i| key_of(&(&f.screen, &o.kind, &o.title, i))),
        Some(o) if dialog_kind(&o.kind) && usize::try_from(o.choice).is_ok_and(|c| c < o.choices.len()) => Some(key_of(&(&f.screen, &o.kind, &o.title, o.choice))),
        Some(_) => None,
        None => {
            let n = usize::try_from(f.focus).ok().and_then(|i| f.body.get(i))?;
            matches!(n.kind.as_str(), "item" | "button" | "grid").then(|| key_of(&(&f.screen, f.focus, &n.id, &n.kind, n.sel)))
        }
    }
}

/// An overlay of this kind is drawn as a dialog (`overlay`).
fn dialog_kind(kind: &str) -> bool {
    !matches!(kind, "menu" | "symbols" | "scan" | "capture" | "picker" | "incoming" | "alarm")
}

/// How far what OK is held on is pressed in frame f (0: not), its spring
/// stepped on: only live (now) on Appearance's springs, in frames where
/// what it confirmed still shows; a frame where it does not (another page,
/// the focus moved) lets it go at once. Snapshots draw it at rest.
fn pressing(st: &mut State, f: &Frame) -> f32 {
    let Some(now) = st.now else { return 0.0 };
    st.press_due = false;
    match st.press.filter(|p| crate::motion::springy() && press_key(f) == Some(p.0)) {
        Some((_, down)) => st.squash.spring_to(if down { 1.0 } else { 0.0 }, Some(now), crate::motion::PRESS_MS),
        None => {
            st.press = None;
            st.squash.jump(0.0);
        }
    }
    st.squash.value(Some(now))
}

/// The scale what OK is held on is drawn at (1: as it is).
fn pressed_scale(st: &State) -> f32 {
    1.0 - crate::motion::PRESS_SQUASH * st.pressed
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
    note_dialog(cv, f, st);
    st.drawn = Drawn {
        width: cv.w,
        soft: cv.h - SOFT_H,
        covered: f.overlay.is_some() || f.boot.is_some() || f.idle.is_some() || f.pattern.is_some() || f.charger.is_some(),
        full: full_page(f) && f.pattern.is_none() && f.charger.is_none(),
        title: !f.title.is_empty(),
        idle: f.idle.is_some() || f.charger.is_some(),
        boot: f.boot.is_some(),
        overlay_kind: f.overlay.as_ref().map(|o| o.kind.clone()).unwrap_or_default(),
        ..Drawn::default()
    };
    if let Some(c) = &f.charger {
        charger_screen(cv, c, f.contrast, st);
        return;
    }
    cv.clear(pal().bg);
    if let Some(b) = &f.boot {
        boot(cv, b);
        return;
    }
    if let Some(p) = &f.pattern {
        pattern(cv, p);
        return;
    }
    let bare = st.drawn.full;
    let mut bottom = if bare { cv.h } else { body_bottom(cv, f) };
    let fill = charge_fill(st, &f.status);
    if bare {
        draw_full(cv, f, st);
    } else if let Some(idle) = &f.idle {
        let charging = f.status.charging.then_some((fill, f.status.battery));
        let phase = wall_phase(st, f);
        st.idle_back = Some(idle_screen(cv, idle, &f.appearance, phase, STATUS_H, bottom, charging));
    } else {
        let top = if f.title.is_empty() { STATUS_H } else { STATUS_H + TITLE_H };
        body(cv, f, st, top, bottom);
        if !f.title.is_empty() {
            cv.rect(0.0, STATUS_H, cv.w, TITLE_H, pal().title);
            // A page still to come, or one waiting for a service, turns its
            // spinner where the title ends.
            let spinning = f.skeleton || f.busy;
            let t = title_text(cv, &f.title, spinning);
            crate::morph::text(cv, crate::morph::key(&("title", &f.screen)), How::Digits, Face::Bold, TITLE, PAD, 0.0, STATUS_H + 3.5, &t, pal().fg);
            if spinning {
                spinner(cv, st, cv.w - PAD - SPIN_R, STATUS_H + TITLE_H / 2.0, pal().title);
            }
            if crate::canvas::terminal() {
                // A double rule under the title, as a text screen draws one.
                cv.rect(0.0, STATUS_H + TITLE_H - 3.0, cv.w, 1.0, pal().line);
                cv.rect(0.0, STATUS_H + TITLE_H - 1.0, cv.w, 1.0, pal().line);
            }
        }
    }
    // Highlights glide unless motion is off, as a list's focus does; banners
    // and the toast slide only with standard motion.
    let glide = if f.motion != "off" { st.now } else { None };
    let now = if f.motion.is_empty() { st.now } else { None };
    let rows = if bare { &[][..] } else { &f.ime[..] };
    st.ime.resize(rows.len(), None);
    for (i, row) in rows.iter().enumerate() {
        let cells = ime_row(cv, row, bottom, &mut st.ime[i], i, glide);
        st.drawn.ime.push(cells);
        bottom += IME_H;
    }
    if let Some(k) = f.keypad.as_ref().filter(|_| !bare) {
        st.drawn.keys = keypad(cv, k);
    }
    if !bare {
        soft(cv, &f.soft);
    }
    if crate::canvas::terminal() && f.idle.is_none() && !bare {
        cv.rect(0.0, cv.h - SOFT_H, cv.w, 1.0, pal().line);
    }
    // Appearance › Blur: what a menu or dialog is over, blurred once and
    // kept while it stays, in place of the scrim.
    cv.backdrop = None;
    if f.appearance.blur && f.overlay.as_ref().is_some_and(|o| blurs(o, &st.drawn)) {
        cv.backdrop = backdrop(cv, st);
        st.blurred = cv.backdrop.is_some();
    }
    cv.top = true;
    if !bare {
        status(cv, &f.status, fill);
    }
    if !f.banner.is_empty() {
        st.banner_lines.clone_from(&f.banner);
    }
    st.banner.show(!f.banner.is_empty(), now);
    let p = st.banner.value(now);
    // On a spring it slides past its place and back.
    if p >= 1.0 && !st.banner.springing(now) {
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
        let at = anchor_rect(&st.drawn, o);
        cv.pressed = pressed_scale(st);
        st.drawn.overlay = overlay(cv, o, p, at, &mut st.drawn.picks);
        cv.pressed = 1.0;
        st.phase_run = cv.phase_run.take().filter(|_| st.phased).map(|run| PhaseRun { start: o.phase, period: o.period, run, s: cv.s });
        if let Some(k) = key {
            st.marquee_drawn(k, cv);
        }
    }
    let bottom = if bare { cv.h } else { body_bottom(cv, f) };
    if !f.toast.is_empty() {
        st.toast_text.clone_from(&f.toast);
    }
    st.toast.show(!f.toast.is_empty(), now);
    let p = st.toast.value(now);
    if p >= 1.0 && !st.toast.springing(now) {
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
/// at its level in snapshots; none for a battery not known yet.
fn charge_fill(st: &mut State, s: &Status) -> f32 {
    if s.battery_unknown {
        return 0.0;
    }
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
        Mark::Percent if s.percent && !s.battery_unknown => cv.measure(Face::Bold, MICRO, &percent(s)) + 2.0,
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

/// The storage mark's width on the bar, with its gap.
const STORAGE_W: f32 = 12.0;

/// The torch mark's width on the bar, with its gap.
const TORCH_W: f32 = 11.0;

/// The colour of the storage mark, None when the bar draws none.
fn storage_colour(s: &Status) -> Option<Rgb> {
    match s.storage.as_str() {
        "low" => Some(pal().warn),
        "full" => Some(pal().danger),
        _ => None,
    }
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
    if storage_colour(s).is_some() {
        stay += STORAGE_W;
    }
    if s.torch {
        stay += TORCH_W;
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
            "mic" | "factory" | "location" | "clock" => pal().warn,
            _ => pal().fg,
        };
        crate::morph::text(cv, crate::morph::key(&("status.mid", &s.mid_kind)), How::Digits, Face::Bold, CAPTION, lay.mid_x, 0.5, 2.0, &lay.mid, c);
    }
    // Right to left: battery and its percentage, signal bars, network,
    // VoLTE, Wi-Fi, VPN, input method, personal hotspot, sound mode,
    // location in use, storage, torch, padlock, network speed.
    let mut x = cv.w - PAD - 16.0;
    // The battery saver's colour stays on a low battery too, as iOS's. A
    // battery not known yet is dim as Wi-Fi joining, so that it is not
    // taken for an empty one with the percentage off.
    let (c, low) = match (s.saver, s.battery_unknown) {
        (true, _) => (pal().warn, pal().warn),
        (false, true) => (pal().dim, pal().dim),
        (false, false) => (pal().fg, pal().danger),
    };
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
    if let Some(c) = storage_colour(s) {
        x -= STORAGE_W;
        card(cv, x + 2.0, c);
    }
    if s.torch {
        x -= TORCH_W;
        torch(cv, x + 1.5, pal().warn);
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

// card is the storage running out's icon: a memory card, its top right
// corner cut, with an exclamation mark cut out of it, its left edge at x.
fn card(cv: &mut Canvas, x: f32, c: Rgb) {
    cv.polygon(&[(x, 2.5), (x + 5.5, 2.5), (x + 8.0, 5.0), (x + 8.0, 13.0), (x, 13.0)], c, c, 0.2);
    cv.rect(x + 3.3, 4.8, 1.4, 4.8, pal().bar);
    cv.rect(x + 3.3, 10.6, 1.4, 1.4, pal().bar);
}

// torch is the torch-lit icon: a torch standing on its end, its lens at
// the top, its left edge at x.
fn torch(cv: &mut Canvas, x: f32, c: Rgb) {
    cv.polygon(&[(x, 2.5), (x + 8.0, 2.5), (x + 6.0, 6.5), (x + 2.0, 6.5)], c, c, 0.2);
    cv.rect(x + 2.0, 6.5, 4.0, 6.5, c);
    cv.rect(x + 3.4, 8.0, 1.2, 2.0, pal().bar);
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

/// The page's title as its bar shows it, cut to the room a spinner at its
/// end leaves.
fn title_text<'a>(cv: &Canvas, title: &'a str, spinning: bool) -> std::borrow::Cow<'a, str> {
    let spin = if spinning { 2.0 * SPIN_R + PAD } else { 0.0 };
    cv.fit(Face::Bold, TITLE, title, cv.w - 2.0 * PAD - spin)
}

/// Soft key i's face and label, cut to its third of the screen (0 the
/// left, 1 the centre, 2 the right).
fn soft_label<'a>(cv: &Canvas, i: usize, label: &'a str) -> (Face, std::borrow::Cow<'a, str>) {
    let face = if i == 1 { Face::Bold } else { Face::Sans };
    (face, cv.fit(face, BODY, label, cv.w / 3.0))
}

fn soft(cv: &mut Canvas, labels: &[String; 3]) {
    let y = cv.h - SOFT_H;
    cv.rect(0.0, y, cv.w, SOFT_H, pal().bar);
    cv.rect(0.0, y, cv.w, 0.5, pal().line);
    let label = |cv: &mut Canvas, i: usize, face: Face, x: f32, k: f32, t: &str| {
        crate::morph::text(cv, crate::morph::key(&("soft", i)), How::Fade, face, BODY, x, k, y + 3.5, t, pal().fg);
    };
    if !labels[0].is_empty() {
        let (face, t) = soft_label(cv, 0, &labels[0]);
        label(cv, 0, face, PAD, 0.0, &t);
    }
    if !labels[1].is_empty() {
        let (face, t) = soft_label(cv, 1, &labels[1]);
        let w = cv.measure(face, BODY, &t);
        label(cv, 1, face, (cv.w - w) / 2.0, 0.5, &t);
    }
    if !labels[2].is_empty() {
        let (face, t) = soft_label(cv, 2, &labels[2]);
        let w = cv.measure(face, BODY, &t);
        label(cv, 2, face, cv.w - PAD - w, 1.0, &t);
    }
}

/// A row of the on-screen keypad: a fingertip's height on the phone that
/// has one (9.5 mm on the OnePlus 6T's panel).
const KEY_H: f32 = 34.0;

/// The least key_h makes a row: a key's label still fits its cap at TITLE.
const KEY_H_LEAST: f32 = 18.0;

/// The most candidate rows the input method shows at once: the 9-key
/// pad's pinyin readings over the characters.
const IME_ROWS: f32 = 2.0;

/// The height of each row of keypad k on a frame h high: KEY_H, or where
/// that leaves no room (a short landscape frame) as short as keeps a
/// field's box in the body under a title bar and above the most candidate
/// rows, down to KEY_H_LEAST. Neither the candidate rows on screen nor the
/// page change it: no key moves between two taps.
fn key_h(h: f32, k: &Keypad) -> f32 {
    let room = h - STATUS_H - TITLE_H - SOFT_H - IME_ROWS * IME_H - FIELD_H - 2.0 * GAP;
    (room / k.rows.len().max(1) as f32).floor().clamp(KEY_H_LEAST, KEY_H)
}

/// Where the body ends: above the soft keys, the on-screen keypad and the
/// candidate rows.
fn body_bottom(cv: &Canvas, f: &Frame) -> f32 {
    cv.h - SOFT_H - f.keypad.as_ref().map_or(0.0, |k| key_h(cv.h, k) * k.rows.len() as f32) - IME_H * f.ime.len() as f32
}

/// Each key of keypad k on a screen w × h, with its cell (x, y, w, h): the
/// rows right above the soft keys, key_h high, each row's keys sharing its
/// width by their shares (w, one key when 0). A key without an id is a
/// gap: nothing is drawn there, and a touch on it is on the keypad but no
/// key.
type KeyCell<'a> = ((f32, f32, f32, f32), &'a crate::frame::KeypadKey);

fn key_cells(w: f32, h: f32, k: &Keypad) -> Vec<KeyCell<'_>> {
    let kh = key_h(h, k);
    let top = h - SOFT_H - kh * k.rows.len() as f32;
    let share = |key: &crate::frame::KeypadKey| if key.w > 0.0 { key.w } else { 1.0 };
    let mut cells = Vec::new();
    for (r, row) in k.rows.iter().enumerate() {
        let unit = w / row.iter().map(share).sum::<f32>().max(1.0);
        let mut x = 0.0;
        for key in row {
            let kw = share(key) * unit;
            cells.push(((x, top + r as f32 * kh, kw, kh), key));
            x += kw;
        }
    }
    cells
}

/// The on-screen keypad: each key a rounded key cap in its cell, its label
/// and under it the smaller line (a digit's letters); in a row shorter
/// than KEY_H that line goes beside the label. Where the cells are, for a
/// touch.
fn keypad(cv: &mut Canvas, k: &Keypad) -> Vec<((f32, f32, f32, f32), String)> {
    let h = key_h(cv.h, k) * k.rows.len() as f32;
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
        let beside = !key.sub.is_empty() && kh < KEY_H;
        let size = if key.sub.is_empty() || beside && kh < HEADLINE + 8.0 { TITLE } else { HEADLINE };
        let (size, label) = key_label(cv, &key.label, size, w - 6.0);
        let lw = cv.measure(Face::Bold, size, &label);
        if beside {
            let sub = cv.fit(Face::Sans, MICRO, &key.sub, (w - 9.0 - lw).max(0.0));
            let sw = cv.measure(Face::Sans, MICRO, &sub);
            let lx = x + (w - lw - 3.0 - sw) / 2.0;
            cv.text(Face::Bold, size, lx, y + (kh - size) / 2.0 - 1.5, &label, fg);
            cv.text(Face::Sans, MICRO, lx + lw + 3.0, y + (kh - MICRO) / 2.0 - 1.5, &sub, pal().dim);
            continue;
        }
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

/// How far in from the right edge a candidate row's cells end, its mark ›
/// (another page, or cells cut off there) after them; and from the left
/// edge where a row cut at its start begins, its mark ‹ before them.
const IME_CUT: f32 = 12.0;

/// Which of a candidate row's cells, ws wide and 2 apart, the bar shows
/// on a screen w wide, from start to end: from the first, those that fit
/// between PAD and IME_CUT. Where the one at sel is not among them, the
/// row is cut at its start (from IME_CUT) as little as shows it, so the
/// highlighted candidate is always on the bar, Nokia's way; one wider
/// than the bar shows alone.
fn ime_span(ws: &[f32], sel: Option<usize>, w: f32) -> (usize, usize) {
    let fit = |start: usize, mut x: f32| {
        let mut end = start;
        while end < ws.len() && x + ws[end] <= w - IME_CUT {
            x += ws[end] + 2.0;
            end += 1;
        }
        end
    };
    let end = fit(0, PAD);
    match sel {
        Some(s) if s >= end && s < ws.len() => {
            let start = (1..=s).find(|&k| fit(k, IME_CUT) > s).unwrap_or(s);
            (start, fit(start, if start > 0 { IME_CUT } else { PAD }).max(start + 1))
        }
        _ => (0, end),
    }
}

/// Candidate row i at y, and its cells as drawn (x, width, item). On the
/// active row the highlight glides from candidate to candidate (glide:
/// what it glides over, and how), each candidate's text as light as the
/// highlight covers it meanwhile.
fn ime_row(cv: &mut Canvas, row: &ImeRow, y: f32, glide: &mut Option<(u64, Glide)>, i: usize, now: Option<Instant>) -> Vec<(f32, f32, usize)> {
    cv.rect(0.0, y, cv.w, IME_H, pal().card);
    let labels: Vec<String> = row.items.iter().enumerate().map(|(k, item)| if row.numbered { format!("{} {}", k + 1, item) } else { item.clone() }).collect();
    let ws: Vec<f32> = labels.iter().map(|l| cv.measure(Face::Sans, BODY, l) + 8.0).collect();
    let (start, end) = ime_span(&ws, usize::try_from(row.sel).ok(), cv.w);
    let mut x = if start > 0 { IME_CUT } else { PAD };
    let cells: Vec<_> = (start..end)
        .map(|k| {
            let w = ws[k].min(cv.w - IME_CUT - x);
            let label = if w < ws[k] { cv.fit(Face::Sans, BODY, &labels[k], w - 8.0).into_owned() } else { labels[k].clone() };
            let cell = (x, w, label, k);
            x += w + 2.0;
            cell
        })
        .collect();
    let sel = usize::try_from(row.sel).ok().filter(|_| row.active).and_then(|s| cells.iter().find(|c| c.3 == s)).map(|&(x, w, ..)| (x, w));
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
    // New candidates cross-fade over the ones they replace, each where it
    // is: a row cut at its start begins with a separator.
    let cut = if start > 0 { "\u{1f}" } else { "" };
    let shown = cut.to_string() + &cells.iter().map(|c| c.2.as_str()).collect::<Vec<_>>().join("\u{1f}");
    let change = cv.morphs.as_mut().and_then(|m| m.at(crate::morph::key(&("ime", i)), &shown));
    let rows = (0.0, y, cv.w - IME_CUT, y + IME_H);
    for (x, w, label, k) in &cells {
        let c = match moving {
            Some((hx, hw)) => pal().fg.mix(pal().bg, ((hx + hw).min(x + w) - hx.max(*x)).max(0.0) / w),
            None if sel.is_some() && *k as i32 == row.sel => pal().bg,
            None if row.active => pal().fg,
            None => pal().dim,
        };
        match &change {
            Some((_, e)) => cv.clipped_text(Face::Sans, BODY, x + 4.0, y + 2.5, label, c, rows, *e),
            None => _ = cv.text(Face::Sans, BODY, x + 4.0, y + 2.5, label, c),
        }
    }
    if let Some((old, e)) = &change {
        let mut x = if old.starts_with('\u{1f}') { IME_CUT } else { PAD };
        for label in old.split('\u{1f}').filter(|l| !l.is_empty()) {
            cv.clipped_text(Face::Sans, BODY, x + 4.0, y + 2.5, label, if row.active { pal().fg } else { pal().dim }, rows, 1.0 - e);
            x += cv.measure(Face::Sans, BODY, label) + 10.0;
        }
    }
    if start > 0 {
        let mw = cv.measure(Face::Bold, BODY, "‹");
        cv.text(Face::Bold, BODY, IME_CUT - 2.0 - mw, y + 2.5, "‹", pal().dim);
    }
    if row.more || end < row.items.len() {
        cv.text(Face::Bold, BODY, cv.w - 10.0, y + 2.5, "›", pal().dim);
    }
    cells.into_iter().map(|(x, w, _, k)| (x, w, k)).collect()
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

/// The standby screen's wallpaper in IDLE_BANDS bands of its gradient.
const IDLE_BANDS: usize = 24;

/// The animated wallpaper (Appearance › Wallpaper › Animated, 37-motion.md
/// §4) steps on every WALL_MS, round in WALL_STEPS steps; the accent's
/// share of its colour where its wave passes, and of its glow's three
/// rings.
const WALL_MS: u64 = 100;
const WALL_STEP: Duration = Duration::from_millis(WALL_MS);
const WALL_STEPS: u32 = 240;
const WALL_TINT: f32 = 0.22;
const WALL_GLOW: f32 = 0.06;

/// How far the animated wallpaper has run (0 to 1), in whole WALL_STEPs
/// since it started: only on a live display with standard motion (the
/// screen off, nothing is drawn: it waits), else where it starts.
fn wall_phase(st: &mut State, f: &Frame) -> f32 {
    let photo = f.idle.as_ref().is_some_and(|i| i.wallpaper.as_ref().is_some_and(|w| w.w > 0));
    if f.appearance.wallpaper != "animated" || photo {
        return 0.0;
    }
    let Some(now) = st.now.filter(|_| f.motion.is_empty()) else { return 0.0 };
    st.walled = true;
    let since = *st.wall.get_or_insert(now);
    (ticks(since, now, WALL_STEP) % WALL_STEPS) as f32 / WALL_STEPS as f32
}

/// The standby screen's wallpaper (Appearance › Wallpaper): its photo under
/// a scrim from the top that keeps the clock and the lines readable on any
/// photo; else the theme's gradient, one colour of it, or the gradient with
/// a wave of the accent going down it and a glow going round (animated).
fn idle_wallpaper(cv: &mut Canvas, back: &IdleBack) {
    let (top, bottom) = (back.top, back.bottom);
    if let Some(w) = &back.photo {
        cv.image(w, 0.0, 0.0, cv.w, cv.h);
        cv.fade(0.0, top, cv.w, bottom - top, Rgb(0, 0, 0), 0.57, 0.12);
        return;
    }
    let band = (bottom - top) / IDLE_BANDS as f32;
    for i in 0..IDLE_BANDS {
        cv.rect(0.0, top + band * i as f32, cv.w, band + 0.5, idle_band(back, i));
    }
    if back.kind == "animated" {
        let turn = std::f32::consts::TAU * back.phase;
        let (cx, cy) = (cv.w * (0.5 + 0.3 * turn.cos()), top + (bottom - top) * (0.45 + 0.2 * (2.0 * turn).sin()));
        for k in 1..=3 {
            let r = cv.w * 0.14 * k as f32;
            cv.round_a(cx - r, cy - r, 2.0 * r, 2.0 * r, r, pal().accent, WALL_GLOW);
        }
    }
}

/// Band i of the standby screen's wallpaper without a photo.
fn idle_band(back: &IdleBack, i: usize) -> Rgb {
    let (a, b) = pal().idle;
    let t = i as f32 / IDLE_BANDS as f32;
    match back.kind.as_str() {
        "solid" => a,
        "animated" => {
            let wave = 0.5 + 0.5 * (std::f32::consts::TAU * (t - back.phase)).cos();
            a.mix(b, t).mix(pal().accent, WALL_TINT * wave)
        }
        _ => a.mix(b, t),
    }
}

/// The hours and minutes of a time as the Shell writes it ("9:41",
/// "21:05", "9:41 PM": the first h:mm in it).
fn clock_hands(time: &str) -> Option<(u32, u32)> {
    let (h, rest) = time.split_once(':')?;
    let digits = h.chars().rev().take_while(char::is_ascii_digit).count();
    let h: u32 = h[h.len() - digits..].parse().ok()?;
    let m: String = rest.chars().take_while(char::is_ascii_digit).collect();
    let m: u32 = m.parse().ok()?;
    (h < 24 && m < 60 && digits <= 2).then_some((h, m))
}

/// A bar from radius r0 to r1 out of (cx, cy) at angle a (clockwise from
/// twelve), w wide.
#[allow(clippy::too_many_arguments)]
fn hand(cv: &mut Canvas, cx: f32, cy: f32, a: f32, r0: f32, r1: f32, w: f32, c: Rgb) {
    let (dx, dy) = (a.sin(), -a.cos());
    let (nx, ny) = (-dy * w / 2.0, dx * w / 2.0);
    let (x0, y0, x1, y1) = (cx + dx * r0, cy + dy * r0, cx + dx * r1, cy + dy * r1);
    cv.polygon(&[(x0 + nx, y0 + ny), (x1 + nx, y1 + ny), (x1 - nx, y1 - ny), (x0 - nx, y0 - ny)], c, c, 0.0);
}

/// Appearance › Clock › Analog: a dial of radius r on (cx, cy), its hours
/// marked, the hands at the time; false where the time says no h:mm (the
/// digits show instead).
fn analog_clock(cv: &mut Canvas, time: &str, (cx, cy, r): (f32, f32, f32), fg: Rgb, photo: bool) -> bool {
    let Some((h, m)) = clock_hands(time) else { return false };
    let tau = std::f32::consts::TAU;
    let (face, a) = if photo { (Rgb(0, 0, 0), 0.35) } else { (fg, 0.08) };
    cv.round_a(cx - r, cy - r, 2.0 * r, 2.0 * r, r, face, a);
    for i in 0..12 {
        let (len, w) = if i % 3 == 0 { (5.0, 2.0) } else { (3.0, 1.0) };
        hand(cv, cx, cy, i as f32 * tau / 12.0, r - 2.0 - len, r - 2.0, w, fg);
    }
    hand(cv, cx, cy, ((h % 12) as f32 + m as f32 / 60.0) * tau / 12.0, -2.0, r * 0.5, 3.0, fg);
    hand(cv, cx, cy, m as f32 * tau / 60.0, -2.0, r * 0.78, 2.0, fg);
    cv.circle(cx, cy, 2.5, pal().accent);
    true
}

/// Appearance › Clock › Flip: each digit of the time on a card of its own
/// split across its middle, the digits rolling as they change (morph.rs),
/// centred in a column col_w wide.
fn flip_clock(cv: &mut Canvas, time: &str, col_w: f32, y: f32, fg: Rgb, photo: bool) {
    let (size, pad, gap) = (FLIP_DIGITS, 4.0, 3.0);
    let card_h = cv.line_height(Face::Bold, size) + 2.0 * pad;
    let digit = cv.measure(Face::Bold, size, "0") + 2.0 * pad;
    let cells: Vec<(char, f32)> = time.chars().map(|c| (c, if c.is_ascii_digit() { digit } else { cv.measure(Face::Bold, size, c.encode_utf8(&mut [0; 4])) })).collect();
    let total = cells.iter().map(|c| c.1).sum::<f32>() + gap * cells.len().saturating_sub(1) as f32;
    let mut x = ((col_w - total) / 2.0).max(PAD);
    for (i, &(c, w)) in cells.iter().enumerate() {
        let t = c.to_string();
        if c.is_ascii_digit() {
            if photo {
                cv.round_a(x, y, w, card_h, R_S, Rgb(0, 0, 0), 0.45);
            } else {
                cv.round(x, y, w, card_h, R_S, pal().card);
            }
            crate::morph::text(cv, crate::morph::key(&("idle", "flip", i)), How::Digits, Face::Bold, size, x + pad, 0.5, y + pad, &t, fg);
            cv.rect(x, y + card_h / 2.0 - 0.5, w, 1.0, if photo { Rgb(0, 0, 0) } else { pal().bg });
        } else {
            cv.text(Face::Bold, size, x, y + pad, &t, fg);
        }
        x += w + gap;
    }
}

/// The flip clock's digits.
const FLIP_DIGITS: f32 = 32.0;

/// The standby screen; charging (the battery's fill and level), a big
/// battery under the date fills up as the status bar's does (the screen a
/// charger lights, 28-battery.md §1). Its clock and wallpaper as look
/// says (an animated one at phase, wall_phase); returns what it drew
/// under its text.
#[allow(clippy::too_many_arguments)]
fn idle_screen(cv: &mut Canvas, idle: &Idle, look: &crate::frame::Appearance, phase: f32, top: f32, bottom: f32, charging: Option<(f32, i32)>) -> IdleBack {
    let band = (bottom - top) / IDLE_BANDS as f32;
    let wallpaper = idle.wallpaper.as_ref().filter(|w| w.w > 0);
    let back = IdleBack { photo: wallpaper.cloned(), kind: look.wallpaper.clone(), phase, top, bottom };
    idle_wallpaper(cv, &back);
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
    let minimal = look.clock == "minimal";
    if !minimal {
        mid(cv, "operator", Face::Bold, TITLE, y, &idle.operator, fg);
    }
    y += 22.0;
    match look.clock.as_str() {
        "flip" => flip_clock(cv, &idle.time, col_w, y, fg, wallpaper.is_some()),
        "analog" if analog_clock(cv, &idle.time, (col_w / 2.0, y + 26.0, 25.0), fg, wallpaper.is_some()) => {}
        "minimal" => mid(cv, "time", Face::Sans, LARGE, y + 18.0, &idle.time, fg),
        _ => mid(cv, "time", Face::Sans, DISPLAY, y, &idle.time, fg),
    }
    y += 54.0;
    let dim = if wallpaper.is_some() { fg } else { pal().dim };
    mid(cv, "date", Face::Sans, TITLE, y, &idle.date, if minimal { dim } else { fg });
    y += 26.0;
    if let Some((fill, level)) = charging {
        // Bolt, battery (twice the status bar's) and its percentage, centred.
        let t = format!("{}%", level.clamp(0, 100));
        let tw = cv.measure(Face::Bold, SMALL, &t);
        // Inside it, the wallpaper's band at its middle.
        let bg = if wallpaper.is_some() { Rgb(0, 0, 0) } else { idle_band(&back, ((y + 8.0 - top) / band).floor().clamp(0.0, (IDLE_BANDS - 1) as f32) as usize) };
        let x = (col_w - (9.0 + 31.0 + 6.0 + tw)) / 2.0;
        bolt(cv, x, y + 1.0, 14.0, fg);
        battery(cv, x + 9.0, y, 2.0, fill, fg, pal().danger, bg, level);
        crate::morph::text(cv, crate::morph::key(&("idle", "percent")), How::Digits, Face::Bold, SMALL, x + 46.0, 0.0, y + 0.5, &t, fg);
        y += 26.0;
    }
    let (lx, mut ly, lw) = if wide { (cv.w / 2.0 + PAD, top + 14.0, cv.w / 2.0 - 2.0 * PAD) } else { (PAD * 2.0, y, cv.w - 4.0 * PAD) };
    let hint = idle_hint(cv, &idle.hint);
    let over = NOTE_LINE * hint.len().saturating_sub(1) as f32;
    let foot = if idle.progress.is_some() { 26.0 } else { 16.0 } + over;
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
        cv.round(x, bottom - 22.0 - over, w, 4.0, 2.0, pal().line);
        if p > 0.0 {
            cv.round(x, bottom - 22.0 - over, w * p, 4.0, 2.0, pal().accent);
        }
    }
    for (i, l) in hint.iter().enumerate() {
        centered(cv, Face::Sans, CAPTION, bottom - 14.0 - over + NOTE_LINE * i as f32, l, if wallpaper.is_some() { fg } else { pal().dim });
    }
    back
}

/// The standby hint's lines, each cut to fit the screen: one, or where one
/// does not hold it (Large text on the narrowest screens) two, broken
/// between its " · " parts.
fn idle_hint(cv: &Canvas, hint: &str) -> Vec<String> {
    let fits = |s: &str| cv.measure(Face::Sans, CAPTION, s) <= cv.w - 2.0 * PAD;
    if hint.is_empty() {
        return Vec::new();
    }
    if fits(hint) {
        return vec![hint.to_string()];
    }
    let mut lines: Vec<String> = Vec::new();
    for part in hint.split(" · ") {
        match lines.last_mut() {
            Some(l) if fits(&format!("{l} · {part}")) => *l = format!("{l} · {part}"),
            _ => lines.push(part.to_string()),
        }
    }
    if lines.len() > 2 {
        let rest = lines.split_off(1).join(" · ");
        lines.push(rest);
    }
    lines
}

/// Charger mode's screen (28-battery.md §10), told from the boot and
/// standby screens at a glance: black whatever the theme, no status bar,
/// clock or soft keys; a big upright battery filled to the level, the bolt
/// while it charges and the percentage, the head saying the phone is off,
/// what is wrong, the charger; the hint at the bottom, the hold's bar over
/// it. While it charges below full, a band over the level shows and hides
/// every CHARGER_MS, painting only itself; a snapshot shows the band.
fn charger_screen(cv: &mut Canvas, c: &Charger, hc: bool, st: &mut State) {
    let white = Rgb(0xff, 0xff, 0xff);
    let (text, dim, line) = if hc { (white, white, ON_DARK_DIM) } else { (ON_DARK, ON_DARK_DIM, CHARGER_LINE) };
    let (shape, words) = if hc { (HC_TEXT, 7.0) } else { (3.0, HC_TEXT) };
    let fill = if c.low {
        on_black(pal().danger, shape)
    } else if c.charging {
        on_black(pal().ok, shape)
    } else {
        dim
    };
    cv.clear(CHARGER_BG);
    let (w, h) = (cv.w, cv.h);
    // The battery with its cap; the text under it, or right of it on a
    // screen wider than high; the hint's room at the bottom.
    let wide = w > h;
    let foot = 30.0;
    let bh = (if wide { (h * 0.55).min(w * 0.3) } else { (h * 0.3).min(w * 0.56) }).round();
    let bw = (bh * 0.56).round();
    let cap = (bh * 0.06).max(3.0).round();
    let (tx, tw) = if wide { ((w * 0.52).round(), w - (w * 0.52).round() - PAD) } else { (PAD, w - 2.0 * PAD) };
    let head = two_lines(cv, Face::Bold, TITLE, &c.head, tw);
    let warn = two_lines(cv, Face::Sans, SMALL, &c.warn, tw);
    let top_row = c.percent || c.charging;
    let text_h = (if top_row { 30.0 } else { 0.0 }) + 17.0 * head.len() as f32 + 3.0 + 15.0 * warn.len() as f32 + 16.0 * c.lines.len() as f32;
    let (bx, by, mut y) = if wide {
        let by = ((h - foot - bh + cap) / 2.0).round();
        ((w * 0.28 - bw / 2.0).round(), by, ((h - foot - text_h) / 2.0).max(PAD).round())
    } else {
        let by = (((h - foot - (cap + bh + 12.0 + text_h)) / 2.0).max(PAD) + cap).round();
        (((w - bw) / 2.0).round(), by, by + bh + 12.0)
    };
    let t = (bw * 0.05).max(2.0).round();
    let r = (bw * 0.16).round();
    let cap_w = (bw * 0.4).round();
    cv.round(bx + (bw - cap_w) / 2.0, by - cap, cap_w, cap + t, (cap / 2.0).min(2.0), line);
    cv.frame(bx, by, bw, bh, r, t, line, CHARGER_BG);
    let gap = t + (bw * 0.05).max(2.0).round();
    let (ix, iy, iw, ih) = (bx + gap, by + gap, bw - 2.0 * gap, bh - 2.0 * gap);
    let ir = (r - gap).max(1.0);
    let level = if c.percent { c.level.clamp(0, 100) as f32 / 100.0 } else { 0.0 };
    let fh = if c.full { ih } else { (ih * level).round() };
    if fh > 0.0 {
        cv.round(ix, iy + ih - fh, iw, fh, ir.min(fh / 2.0), fill);
    }
    let band = (ih * 0.12).round().min(ih - fh - 1.0);
    if c.charging && !c.full && band >= 2.0 {
        st.pulsed = true;
        let shown = match st.now {
            Some(now) => ticks(*st.pulse.get_or_insert(now), now, CHARGER_STEP).is_multiple_of(2),
            None => true,
        };
        if shown {
            cv.round(ix, iy + ih - fh - 1.0 - band, iw, band, ir.min(band / 2.0), fill.mix(CHARGER_BG, 0.5));
        }
    }
    let at = |cv: &Canvas, face: Face, size: f32, s: &str| if wide { tx } else { tx + (tw - cv.measure(face, size, s)) / 2.0 };
    if top_row {
        let pct = if c.percent { format!("{}%", c.level.clamp(0, 100)) } else { String::new() };
        let (bolt_h, bolt_w) = (20.0, if c.charging { 20.0 * 0.55 + 4.0 } else { 0.0 });
        let x = if wide { tx } else { tx + (tw - bolt_w - cv.measure(Face::Bold, LARGE, &pct)) / 2.0 };
        if c.charging {
            bolt(cv, x, y + 3.0, bolt_h, fill);
        }
        cv.text(Face::Bold, LARGE, x + bolt_w, y, &pct, text);
        y += 30.0;
    }
    for l in &head {
        let x = at(cv, Face::Bold, TITLE, l);
        cv.text(Face::Bold, TITLE, x, y, l, text);
        y += 17.0;
    }
    y += 3.0;
    let warn_c = on_black(if c.low { pal().danger } else { pal().warn }, words);
    for l in &warn {
        let x = at(cv, Face::Sans, SMALL, l);
        cv.text(Face::Sans, SMALL, x, y, l, warn_c);
        y += 15.0;
    }
    for l in &c.lines {
        if y + 14.0 > h - foot {
            break;
        }
        let l = cv.fit(Face::Sans, SMALL, l, tw);
        let x = at(cv, Face::Sans, SMALL, &l);
        cv.text(Face::Sans, SMALL, x, y, &l, dim);
        y += 16.0;
    }
    if let Some(p) = c.progress {
        let (pw, p) = (w * 0.5, p.clamp(0.0, 1.0));
        let x = (w - pw) / 2.0;
        cv.round(x, h - 22.0, pw, 4.0, 2.0, line);
        if p > 0.0 {
            cv.round(x, h - 22.0, pw * p, 4.0, 2.0, on_black(pal().accent, shape));
        }
    }
    if !c.hint.is_empty() {
        centered(cv, Face::Sans, CAPTION, h - 14.0, &c.hint, dim);
    }
}

/// Text broken to lines of max_w, two at most, the second cut to fit.
fn two_lines(cv: &Canvas, face: Face, size: f32, text: &str, max_w: f32) -> Vec<String> {
    if text.is_empty() {
        return Vec::new();
    }
    let mut lines = cv.wrap(face, size, text, max_w);
    if lines.len() > 2 {
        let rest = lines[1..].join(" ");
        lines.truncate(1);
        lines.push(cv.fit(face, size, &rest, max_w).into_owned());
    }
    lines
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
    cv.key_h = None;
    let mut heights: Vec<f32> = f.body.iter().map(|n| node(cv, n, x, 0.0, w, area, false)).collect();
    cv.key_h = fit_keys(f, &heights, area, w);
    if cv.key_h.is_some() {
        for (h, n) in heights.iter_mut().zip(&f.body).filter(|(_, n)| n.kind == "grid") {
            *h = node(cv, n, x, 0.0, w, area, false);
        }
    }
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
        // The sliding highlight shows while the fade runs: as long as its glide.
        let glide = if crate::motion::springy() { FOCUS_MS * crate::motion::SPRING_STRETCH } else { FOCUS_MS };
        st.fade.retarget(1.0, st.now, glide);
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
    // What the anchor keeps in place, by its id, and where it is now: its
    // node, or the row of the grid's tile it names (`tile`), whose id the
    // tile carries.
    let anchor_tile = f.scroll.anchor.and_then(|a| a.tile).and_then(|t| usize::try_from(t).ok());
    let anchored_at = anchor.and_then(|(k, _)| {
        let n = &f.body[k];
        match anchor_tile {
            Some(t) if n.kind == "grid" => Some((row_key(&n.tiles.get(t)?.id)?, pos[k] + tile_row(cv, n, t, w).0)),
            Some(_) => None,
            None => Some((row_key(&n.id)?, pos[k])),
        }
    });
    let kept = anchored_at.filter(|_| st.held.is_some() || dragged.is_none()).and_then(|(id, at)| st.rows.iter().find(|r| r.0 == id).map(|r| at - r.1));
    let mut shifted = 0.0;
    if let Some(h) = st.held {
        let by = kept.unwrap_or(0.0);
        (st.held, st.anchored, st.offset) = (Some(h + by), st.anchored + by, h + by);
    } else if let Some(o) = dragged {
        st.offset = anchor.map_or(o, |(k, y)| pos[k] - y);
    } else if focus >= 0 && (focus as usize) < heights.len() {
        // A node with no id is never laid out as kept: drawn again it
        // would move the offset again.
        if let Some((k, y)) = anchor.filter(|_| anchored_at.is_some()) {
            let at = kept.map_or(pos[k] - y, |by| st.offset + by);
            (shifted, st.offset) = (at - st.offset, at);
        }
        let (mut fy, mut fh) = (pos[focus as usize], heights[focus as usize]);
        // In a grid only the selected row has to be in view; of a field
        // taller than the body only its box, where the caret is.
        let n = &f.body[focus as usize];
        if n.kind == "grid" && n.sel >= 0 {
            let (row_y, row_h) = grid_row(cv, n, w);
            fy += row_y;
            fh = row_h;
        } else if n.kind == "input" && fh > area {
            (fy, fh) = (fy + fh - FIELD_H, FIELD_H);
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
    // The anchor's own too, wherever the focus put the offset: the frame
    // drawn again (each step of its motion) or sent again then moves
    // nothing.
    let (lo, hi) = (st.offset - 2.0 * area, st.offset + 3.0 * area);
    st.rows.clear();
    let keep = |i: usize| (pos[i] + heights[i] >= lo && pos[i] <= hi) || anchor.is_some_and(|(k, _)| k == i);
    st.rows.extend((0..pos.len()).filter(|&i| keep(i)).filter_map(|i| row_key(&f.body[i].id).map(|id| (id, pos[i]))));
    // A grid's tiles with ids, by their rows: a page that moves its grid by
    // whole rows (a long album's) names the tile whose row stays.
    for (i, n) in f.body.iter().enumerate().filter(|(_, n)| n.kind == "grid" && n.tiles.iter().any(|t| !t.id.is_empty())) {
        let th = tile_row(cv, n, 0, w).1;
        let cols = n.columns.max(1) as usize;
        for (j, t) in n.tiles.iter().enumerate() {
            let y = pos[i] + (j / cols) as f32 * th;
            let anchored = anchor.is_some_and(|(k, _)| k == i) && anchor_tile == Some(j);
            if let Some(id) = row_key(&t.id).filter(|_| (y + th >= lo && y <= hi) || anchored) {
                st.rows.push((id, y));
            }
        }
    }
    // The focused field: where its text is scrolled to, kept from frame to
    // frame, and its characters as drawn (none while a word is composed
    // at the caret), worked out again only when what they come of changed:
    // an idle step allocates next to nothing.
    let field = usize::try_from(f.focus).ok().filter(|&i| f.body.get(i).is_some_and(|n| n.kind == "input" && n.focused));
    let last = st.field.take();
    st.field = field.map(|i| {
        let n = &f.body[i];
        let key = key_of(&(&f.screen, i, &n.id));
        let of = key_of(&(&n.value, n.secret, n.caret_back, &n.preedit, (x.to_bits(), w.to_bits(), cv.s.to_bits()), crate::canvas::bold_text(), &f.lang));
        match last {
            Some(l) if l.key == key && l.of == of => Field { fresh: false, ..l },
            _ => {
                let (value, caret) = field_chars(n);
                let kept = last.filter(|l| l.key == key).map(|l| l.from);
                Field { key, of, from: field_from(cv, n, &value, caret, w, kept), fresh: true }
            }
        }
    });
    let shown = field.filter(|&i| f.body[i].preedit.is_empty()).zip(st.field);
    let fresh = shown.filter(|(_, l)| l.fresh).map(|(i, l)| field_laid(cv, &f.body[i], l.from, x, w));
    let at = [("area", area), ("offset", st.offset), ("top", top + GAP + lead(f, area, total)), ("left", x), ("width", w), ("content", total)];
    if f.keypad.is_none() && st.layout.as_ref().is_some_and(|l| laid_as(l, &f.screen, &at, &pos, &heights, shown.map(|(i, _)| (i, fresh.as_ref())))) {
        if st.every_frame && st.laid != st.frame {
            (st.layout_sent, st.laid) = (false, st.frame);
        }
        return Arranged { heights, pos, total, max_off, shifted };
    }
    let mut nodes: Vec<serde_json::Value> = pos.iter().zip(&heights).map(|(y, h)| serde_json::json!({"y": y, "h": h})).collect();
    if let Some((i, l)) = shown {
        nodes[i]["chars"] = fresh.unwrap_or_else(|| field_laid(cv, &f.body[i], l.from, x, w));
    }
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
/// chars: the node with the focused field's characters, and those when
/// laid out anew (None: as the last time).
fn laid_as(layout: &serde_json::Value, screen: &str, at: &[(&str, f32)], pos: &[f32], heights: &[f32], chars: Option<(usize, Option<&serde_json::Value>)>) -> bool {
    let num = |v: Option<&serde_json::Value>, x: f32| x.is_finite() && v.and_then(serde_json::Value::as_f64) == Some(x as f64);
    let Some(m) = layout.as_object().filter(|m| m.len() == at.len() + 2) else { return false };
    let Some(nodes) = m.get("nodes").and_then(serde_json::Value::as_array).filter(|n| n.len() == pos.len()) else { return false };
    m.get("screen").and_then(serde_json::Value::as_str) == Some(screen)
        && at.iter().all(|(k, x)| num(m.get(*k), *x))
        && nodes.iter().zip(pos.iter().zip(heights)).enumerate().all(|(i, (n, (y, h)))| {
            let field = chars.filter(|c| c.0 == i).map(|c| c.1);
            n.as_object().is_some_and(|n| {
                n.len() == 2 + usize::from(field.is_some()) && num(n.get("y"), *y) && num(n.get("h"), *h) && field.is_none_or(|c| c.is_none_or(|c| n.get("chars") == Some(c)))
            })
        })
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

/// The shortest fit_keys makes a key: its label is then still CAPTION.
const KEY_MIN: f32 = 16.0;

/// A page laid out at the bottom keeps what is above its keys on the
/// screen (the calculator's sum and result): where its body, ending at the
/// soft keys, would put more than an eighth of its first node under the
/// title bar (more than the blank top of a line of text), its keys with
/// only a label are made as short as lets the whole body fit, never
/// shorter than KEY_MIN. The most such a key is high then.
fn fit_keys(f: &Frame, heights: &[f32], area: f32, w: f32) -> Option<f32> {
    let first = *heights.first()?;
    let total: f32 = heights.iter().map(|h| h + GAP).sum();
    if f.layout != "bottom" || total - 2.0 * GAP - area <= first / 8.0 {
        return None;
    }
    let (mut rows, mut keys) = (0.0, 0.0);
    for n in f.body.iter().filter(|n| n.kind == "grid" && labels_only(&n.tiles)) {
        let cols = n.columns.max(1) as usize;
        let r = n.tiles.len().div_ceil(cols) as f32;
        (rows, keys) = (rows + r, keys + r * tile_height(&n.tiles, w / cols as f32));
    }
    if rows == 0.0 {
        return None;
    }
    // Rounded down: the body added up again must not come out a hair taller
    // than the area, which would scroll it.
    let most = ((area - (total - keys)) / rows * 100.0).floor() / 100.0;
    Some(most.max(KEY_MIN))
}

fn body(cv: &mut Canvas, f: &Frame, st: &mut State, top: f32, bottom: f32) {
    let (x, w) = (PAD, cv.w - 2.0 * PAD);
    let area = bottom - top - 2.0 * GAP;
    let Arranged { heights, pos, total, max_off, shifted } = arrange(cv, f, st, top, bottom);
    cv.field_from = st.field.map(|l| l.from);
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
        st.shown.spring_to(st.offset, st.now, SCROLL_MS);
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
    // On a spring it goes up to a tenth of the way past.
    let past = if st.shown.spring { (b - a).abs() / 10.0 } else { 0.0 };
    let (lo, hi) = (rows_of(a.min(b) - past).min(dy), rows_of(a.max(b) + past).max(dy));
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
    let glide = nudged(cv, f, w, grid_glide(st, f, live), nudge);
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
    // OK held on the focus (no menu or dialog over it): it is drawn pressed.
    let press = if f.overlay.is_none() { pressed_scale(st) } else { 1.0 };
    if let Some((y, h)) = slide {
        cv.squashed((x, y, w, h), press, |cv| {
            cv.round(x - 2.0 + nx, y + ny, w + 4.0, h, R_M, pal().focus);
            cv.round(x - 2.0 + nx, y + ny + 4.0, 2.5, h - 8.0, 1.25, pal().accent);
        });
    }
    let mut movers = Vec::new();
    for (i, n) in f.body.iter().enumerate() {
        cv.pressed = if i as i32 == f.focus { press } else { 1.0 };
        let y = top + GAP + lead + pos[i];
        st.drawn.nodes.push((y - offset, heights[i]));
        st.drawn.grids.push((n.kind == "grid").then(|| {
            let cols = n.columns.max(1) as usize;
            (cols, row_height(cv, &n.tiles, w / cols as f32), n.tiles.len())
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
                    key_of(&(&f.screen, i, &n.title, &n.text, &n.subtitle, &n.trailing, &n.badge, icon, cv.w.to_bits(), crate::canvas::bold_text(), n.switch.is_some()))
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
    (cv.focus_mix, cv.nudge, cv.pressed) = (1.0, (0.0, 0.0), 1.0);
    for (n, at, phase, far) in &gone {
        movers.push(Mover { node: n, at: *at, h: node(cv, n, x, 0.0, w, area, false), phase: *phase, way: Way::Gone, far: *far });
    }
    if !movers.is_empty() {
        // Over the rows it passes, the one going farthest; the focus's on top.
        let order = |m: &Mover| (m.node.focused, m.far);
        movers.sort_by(|a, b| order(a).partial_cmp(&order(b)).unwrap_or(std::cmp::Ordering::Equal));
        lay_rows(cv, st, &movers, x, w, area);
    }
    cv.field_from = None;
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
    key_of(&((&n.id, &n.kind, &n.style, &n.text, &n.title, &n.subtitle), (&n.trailing, &n.badge, &n.icon, &n.icon_image, &n.label, &n.value, &n.wifi), (n.out, n.focused, n.fraction.to_bits(), n.switch, n.wrap)))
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
    scroll_bar_at(cv, cv.w - 3.0, top, bottom, part, at);
}

/// scroll_bar from x; on a track shorter than 24 (a dialog's body of a
/// line) at least half of it, so it still moves.
fn scroll_bar_at(cv: &mut Canvas, x: f32, top: f32, bottom: f32, part: f32, at: f32) {
    let track = bottom - top - 4.0;
    let len = (part * track).max(12.0_f32.min(track / 2.0));
    let y = top + 2.0 + (track - len) * at;
    cv.round(x, y, 2.0, len, 1.0, pal().line);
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

/// Icons › Tinted: the tile's colour this much over what it is on.
const ICON_TINT: f32 = 0.2;

/// The app icon: its PNG when it has one, else its glyph on a colour tile
/// (Appearance › Icons: rounded, round, or the glyph in the colour on a
/// tint of it).
fn glyph_icon(cv: &mut Canvas, image: &str, icon: &str, x: f32, y: f32, size: f32, draw: bool) {
    if !draw || (image.is_empty() && icon.is_empty()) {
        return;
    }
    if cv.icon(image, x, y, size) {
        return;
    }
    let c = icon_color(icon);
    let ink = match ICONS.with(|i| i.get()) {
        Icons::Tile => {
            cv.round(x, y, size, size, size * 0.24, c);
            Rgb(0xff, 0xff, 0xff)
        }
        Icons::Round => {
            cv.round(x, y, size, size, size / 2.0, c);
            Rgb(0xff, 0xff, 0xff)
        }
        Icons::Tinted => {
            cv.round_a(x, y, size, size, size * 0.24, c, ICON_TINT);
            readable(c, pal().bg, 3.0)
        }
    };
    let g: String = icon.chars().take(1).collect();
    let fs = size * 0.55;
    let w = cv.measure(Face::Bold, fs, &g);
    cv.text(Face::Bold, fs, x + (size - w) / 2.0, y + (size - fs * 1.45) / 2.0, &g, ink);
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
        // Focused, drawn cv.pressed times its size.
        "item" if draw && n.focused && cv.pressed != 1.0 => {
            let (h, k) = (item(cv, n, x, y, w, false), cv.pressed);
            cv.squashed((x, y, w, h), k, |cv| item(cv, n, x, y, w, true))
        }
        "item" => item(cv, n, x, y, w, draw),
        "input" => input(cv, n, x, y, w, draw),
        "button" => {
            if draw {
                let k = if n.focused { cv.pressed } else { 1.0 };
                cv.squashed((x, y, w, 26.0), k, |cv| {
                    let (bg, fg) = if n.focused { (pal().accent, pal().bg) } else { (pal().card, pal().fg) };
                    cv.round(x, y, w, 26.0, R_M, bg);
                    let label = [&n.title, &n.label, &n.text].into_iter().find(|s| !s.is_empty()).cloned().unwrap_or_default();
                    let t = cv.fit(Face::Bold, BODY, &label, w - 12.0);
                    let tw = cv.measure(Face::Bold, BODY, &t);
                    node_text(cv, n, "label", How::Fade, Face::Bold, BODY, x + (w - tw) / 2.0, 0.5, y + 5.0, &t, fg);
                });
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

/// How far apart the lines of an item's title are, and of its subtitle,
/// where it wraps.
const ITEM_TITLE_LINE: f32 = 16.0;
const ITEM_SUB_LINE: f32 = 12.0;
/// The most lines a wrapping item's title takes, and its subtitle (a
/// notification's text can be 2000 characters long).
const ITEM_TITLE_LINES: usize = 3;
const ITEM_SUB_LINES: usize = 6;

/// At most n of lines in w, the last ending in "…" where more is left.
fn at_most(cv: &Canvas, face: Face, size: f32, mut lines: Vec<String>, n: usize, w: f32) -> Vec<String> {
    if lines.len() > n {
        lines.truncate(n);
        let last = format!("{}…", lines[n - 1]);
        lines[n - 1] = cv.fit(face, size, &last, w).into_owned();
    }
    lines
}

/// Where the title and subtitle of an item in a row at x, w wide start
/// (beside its icon or picture), where its title ends (beside what ends
/// the row: its switch, badge and trailing text) and its subtitle (beside
/// its switch), as item() draws them.
fn item_room(cv: &Canvas, n: &Node, x: f32, w: f32) -> (f32, f32, f32) {
    let photo = n.image.as_ref().filter(|i| i.w > 0 && i.h > 0);
    let has_icon = photo.is_some() || !n.icon.is_empty() || !n.icon_image.is_empty() || n.wifi.is_some();
    let mut right = x + w - 4.0;
    if n.switch.is_some() {
        right -= SWITCH_W;
        right -= 6.0;
    }
    let end = right;
    if !n.badge.is_empty() {
        right -= cv.measure(Face::Bold, MICRO, &n.badge) + 8.0;
        right -= 4.0;
    }
    if !n.trailing.is_empty() {
        right -= cv.measure(Face::Sans, CAPTION, &cv.fit(Face::Sans, CAPTION, &n.trailing, w * 0.4));
        right -= 6.0;
    }
    (if has_icon { x + 31.0 } else { x + 6.0 }, right, end)
}

/// An item's title and subtitle in lines, where it wraps (Node::wrap):
/// beside what ends its row (item_room), the title measured bold (as it
/// is drawn focused) so that its lines stay as the focus moves.
fn item_lines(cv: &Canvas, n: &Node, title: &str, x: f32, w: f32) -> (Vec<String>, Vec<String>) {
    let (tx, right, end) = item_room(cv, n, x, w);
    let sub = if n.subtitle.is_empty() { Vec::new() } else { cv.wrap(Face::Sans, CAPTION, &n.subtitle, end - tx) };
    let title = cv.wrap(Face::Bold, TITLE, title, right - tx);
    (at_most(cv, Face::Bold, TITLE, title, ITEM_TITLE_LINES, right - tx), at_most(cv, Face::Sans, CAPTION, sub, ITEM_SUB_LINES, end - tx))
}

fn item(cv: &mut Canvas, n: &Node, x: f32, y: f32, w: f32, draw: bool) -> f32 {
    let title = if n.title.is_empty() { &n.text } else { &n.title };
    // A picture of the item's (a contact's photo) takes the icon's place.
    let photo = n.image.as_ref().filter(|i| i.w > 0 && i.h > 0);
    let has_icon = photo.is_some() || !n.icon.is_empty() || !n.icon_image.is_empty() || n.wifi.is_some();
    let wrapped = n.wrap.then(|| item_lines(cv, n, title, x, w));
    let more = wrapped.as_ref().map_or(0.0, |(tl, sl)| ITEM_TITLE_LINE * tl.len().saturating_sub(1) as f32 + ITEM_SUB_LINE * sl.len().saturating_sub(1) as f32);
    let h = (if n.subtitle.is_empty() { 26.0 } else { 36.0 }) + more;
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
    if let Some(on) = n.switch {
        right -= SWITCH_W;
        toggle(cv, n, on, right, y + (h - SWITCH_H) / 2.0);
        right -= 6.0;
    }
    let end = right;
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
    debug_assert_eq!((tx, right, end), item_room(cv, n, x, w));
    let face = if n.focused { Face::Bold } else { Face::Sans };
    let (ty, tw, sw) = (y + if n.subtitle.is_empty() { 5.0 } else { 3.0 }, right - tx, end - tx);
    if let Some((tl, sl)) = &wrapped {
        for (i, l) in tl.iter().enumerate() {
            let what = if i == 0 { "title".to_string() } else { format!("title{i}") };
            node_text(cv, n, &what, How::Digits, face, TITLE, tx, 0.0, ty + ITEM_TITLE_LINE * i as f32, l, pal().fg);
        }
        let sy = y + 20.0 + ITEM_TITLE_LINE * tl.len().saturating_sub(1) as f32;
        for (i, l) in sl.iter().enumerate() {
            let what = if i == 0 { "subtitle".to_string() } else { format!("subtitle{i}") };
            node_text(cv, n, &what, How::Digits, Face::Sans, CAPTION, tx, 0.0, sy + ITEM_SUB_LINE * i as f32, l, pal().dim);
        }
        return h;
    }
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

/// Item n's switch, its track's left edge at x, top at y: as it is, or
/// sliding there while it flips (Canvas::morphs; an item without an ID
/// does not slide).
fn toggle(cv: &mut Canvas, n: &Node, on: bool, x: f32, y: f32) {
    let (p, fade) = match cv.morphs.as_mut() {
        Some(m) if !n.id.is_empty() => (m.switch(crate::morph::key(&(&n.id, "switch")), on), m.fade),
        _ => (if on { 1.0 } else { 0.0 }, false),
    };
    switch(cv, x, y, p, fade);
}

/// A switch (26-design-system.md §4) whose track's left edge is at x, top
/// at y, `p` of the way on (0 off, 1 on): between, its knob slides and its
/// colours blend, or with `fade` (reduced motion) the knob fades out at
/// one end and in at the other. Past an end (a spring) only the knob goes
/// on, less than SWITCH_INSET, inside the track.
fn switch(cv: &mut Canvas, x: f32, y: f32, p: f32, fade: bool) {
    let ((t0, e0, k0), (t1, e1, k1)) = (switch_colors(&pal(), false), switch_colors(&pal(), true));
    let (hue, r) = (p.clamp(0.0, 1.0), SWITCH_H / 2.0);
    let track = t0.mix(t1, hue);
    cv.frame(x, y, SWITCH_W, SWITCH_H, r, 1.0, e0.mix(e1, hue), track);
    let (kr, cy, left, right) = (r - SWITCH_INSET, y + r, x + r, x + SWITCH_W - r);
    if fade && p > 0.0 && p < 1.0 {
        cv.circle(left, cy, kr, track.mix(k0, 1.0 - p));
        cv.circle(right, cy, kr, track.mix(k1, p));
    } else {
        cv.circle(left + (right - left) * p, cy, kr, k0.mix(k1, hue));
    }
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

/// A field's box, its text and caret in it (its label above it).
const FIELD_H: f32 = 26.0;

fn input(cv: &mut Canvas, n: &Node, x: f32, y: f32, w: f32, draw: bool) -> f32 {
    let lh = if n.label.is_empty() { 0.0 } else { 14.0 };
    if !draw {
        return lh + FIELD_H;
    }
    if !n.label.is_empty() {
        cv.text(Face::Sans, CAPTION, x, y, &n.label, pal().dim);
    }
    let by = y + lh;
    cv.frame(x, by, w, FIELD_H, 5.0, if n.focused { 1.5 } else { 1.0 }, if n.focused { pal().accent } else { pal().line }, pal().card);
    let mut tx = x + 7.0;
    let (value, caret) = field_chars(n);
    if value.is_empty() && n.preedit.is_empty() {
        let p = cv.fit(Face::Sans, BODY, &n.placeholder, w - 14.0);
        cv.text(Face::Sans, BODY, tx, by + 5.5, &p, pal().dim);
    } else {
        let part = |a: usize, b: usize| value[a.min(b)..b].iter().collect::<String>();
        let start = field_from(cv, n, &value, caret, w, cv.field_from.filter(|_| n.focused));
        if let [from, to] = n.selection[..] {
            let (a, b) = (from.clamp(start, value.len()), to.clamp(start, value.len()));
            if a < b {
                let sx = tx + field_w(cv, &value, caret, start, a);
                let sw = field_w(cv, &value, caret, a, b).min(x + w - 5.0 - sx);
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
        caret_bar(cv, tx, by + 6.0, 14.0);
    }
    lh + FIELD_H
}

/// A text cursor's width (logical pixels, drawn as whole panel pixels, one
/// at least): it fits in the gap between two characters of the body's
/// text, covering neither.
const CARET_W: f32 = 0.6;

/// A text cursor at x, h high from y: centred on the boundary between the
/// characters either side of it.
fn caret_bar(cv: &mut Canvas, x: f32, y: f32, h: f32) {
    let px = (CARET_W * cv.s).round().max(1.0);
    let left = (x * cv.s - px / 2.0).round();
    cv.rect(left / cv.s, y, px / cv.s, h, pal().accent);
}

/// The focused field as arrange last laid it out.
#[derive(Clone, Copy)]
struct Field {
    /// Its page, place and id; what its characters were laid out from:
    /// its text, caret, word composed, box and face.
    key: u64,
    of: u64,
    /// The first of its characters shown.
    from: usize,
    /// Laid out anew this frame: its characters may be elsewhere.
    fresh: bool,
}

/// The layout's chars of field n, its characters from `from` on shown in
/// its box at x, w wide.
fn field_laid(cv: &Canvas, n: &Node, from: usize, x: f32, w: f32) -> serde_json::Value {
    let (value, caret) = field_chars(n);
    serde_json::json!({"from": from, "x": field_xs(cv, &value, caret, from, x, w)})
}

/// A field's characters as drawn (a password's as dots) and where its
/// caret is among them.
fn field_chars(n: &Node) -> (Vec<char>, usize) {
    let value: Vec<char> = if n.secret { vec!['•'; n.value.chars().count()] } else { n.value.chars().collect() };
    let caret = value.len().saturating_sub(n.caret_back);
    (value, caret)
}

/// The first of a field's characters shown in its box, w wide: the caret
/// always shows, as what is composed there does (typing happens there).
/// From the one kept (the last frame's) while the caret shows; before the
/// caret where it went out on the left; so that the caret ends the text
/// shown where it went out on the right; back from there while the text
/// up to its end would fit (what was deleted at the end). With none kept
/// the caret ends the text shown.
fn field_from(cv: &Canvas, n: &Node, value: &[char], caret: usize, w: f32, kept: Option<usize>) -> usize {
    let wide = |a: usize, b: usize| (a..b).map(|i| field_char_w(cv, value, caret, i)).sum::<f32>();
    let pre = cv.measure(Face::Sans, BODY, &n.preedit);
    let mut from = kept.unwrap_or(0).min(caret);
    while from > 0 && wide(from - 1, value.len()) + pre <= w - 18.0 {
        from -= 1;
    }
    while from < caret && wide(from, caret) + pre > w - 18.0 {
        from += 1;
    }
    from
}

/// Where a field's characters from `from` on are drawn, nothing composed
/// at its caret, in its box at x, w wide: the x of each boundary from the
/// first one shown to the end of the last one shown whole (those after
/// the caret that do not fit are cut with an ellipsis), to a hundredth.
fn field_xs(cv: &Canvas, value: &[char], caret: usize, from: usize, x: f32, w: f32) -> Vec<f64> {
    let tx = x + 7.0 + cv.measure(Face::Sans, BODY, &value[from..caret].iter().collect::<String>());
    let rest: String = value[caret..].iter().collect();
    let after = match cv.fit(Face::Sans, BODY, &rest, x + w - 7.0 - tx) {
        std::borrow::Cow::Borrowed(_) => value.len() - caret,
        std::borrow::Cow::Owned(cut) => cut.chars().count().saturating_sub(1),
    };
    let hundredth = |v: f32| (f64::from(v) * 100.0).round() / 100.0;
    let mut at = x + 7.0;
    let mut xs = vec![hundredth(at)];
    for i in from..caret + after {
        at += field_char_w(cv, value, caret, i);
        xs.push(hundredth(at));
    }
    xs
}

/// The width of a field's character i as drawn.
fn field_char_w(cv: &Canvas, value: &[char], caret: usize, i: usize) -> f32 {
    field_w(cv, value, caret, i, i + 1)
}

/// The width of a field's characters a..b as drawn, each as wide as
/// `field_char_w` has it, summed as `measure` sums a run: for a value
/// without U+FE0E or U+FE0F, `measure` of them to the bit.
fn field_w(cv: &Canvas, value: &[char], caret: usize, a: usize, b: usize) -> f32 {
    cv.measure_shown(Face::Sans, BODY, (a..b).map(|i| (value[i], field_emoji(value, caret, i))))
}

/// Whether a field's character i is drawn as an emoji: as the character
/// after it asks (`as_emoji`), but the one before the caret as if none
/// followed it, the text before the caret and that after it being drawn
/// apart.
fn field_emoji(value: &[char], caret: usize, i: usize) -> bool {
    crate::canvas::as_emoji(value[i], value.get(i + 1).copied().filter(|_| i + 1 != caret))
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
                // An image node's surface is a still (an app's picture a
                // page shows alone): never lifted as a video.
                if n.kind == "media" {
                    cv.video(img, x, y, w, img_h);
                } else {
                    cv.image(img, x, y, w, img_h);
                }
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
                    let wide = !ch.is_ascii() && !matches!(ch as u32, 0x2500..=0x259f);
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

/// Keys with only a label (no icon, picture or second line).
fn labels_only(tiles: &[Tile]) -> bool {
    tiles.iter().all(|t| t.icon.is_empty() && t.image.is_empty() && t.pixels.is_none() && t.subtitle.is_empty())
}

/// How high a grid's rows are drawn: its tiles' height, keys with only a
/// label at most cv.key_h.
fn row_height(cv: &Canvas, tiles: &[Tile], tw: f32) -> f32 {
    let th = tile_height(tiles, tw);
    match cv.key_h {
        Some(most) if labels_only(tiles) => th.min(most),
        _ => th,
    }
}

/// Where the selected tile's row is inside a grid node.
fn grid_row(cv: &Canvas, n: &Node, w: f32) -> (f32, f32) {
    tile_row(cv, n, n.sel.max(0) as usize, w)
}

/// Where tile t's row is inside a grid node, and its height.
fn tile_row(cv: &Canvas, n: &Node, t: usize, w: f32) -> (f32, f32) {
    let cols = n.columns.max(1) as usize;
    let th = row_height(cv, &n.tiles, w / cols as f32);
    ((t / cols) as f32 * th, th)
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
fn nudged(cv: &Canvas, f: &Frame, w: f32, glide: Option<(usize, (f32, f32))>, by: Option<(f32, f32)>) -> Option<(usize, (f32, f32))> {
    let Some((dx, dy)) = by else { return glide };
    let focused = usize::try_from(f.focus).ok().filter(|&i| f.body.get(i).is_some_and(|n| n.kind == "grid"));
    let Some((i, k)) = focused.and_then(|i| selected(&f.body[i]).map(|k| (i, k))) else { return glide };
    let n = &f.body[i];
    let cols = n.columns.max(1) as usize;
    let tw = w / cols as f32;
    let th = row_height(cv, &n.tiles, tw);
    let (c, r) = glide.map_or(((k % cols) as f32, (k / cols) as f32), |(_, at)| at);
    Some((i, (c + dx / tw, r + dy / th)))
}

/// A grid: the tiles' backgrounds, the highlight, then what is on them
/// (tiles do not overlap, so the order draws what a tile at a time did).
/// Gliding (at: column and row), every tile is plain and the highlight
/// is there: over the backgrounds, or a ring over the photos. The tile
/// chosen and its highlight are drawn cv.pressed times their size.
#[allow(clippy::too_many_arguments)]
fn grid(cv: &mut Canvas, tiles: &[Tile], columns: i32, sel: i32, x: f32, y: f32, w: f32, draw: bool, at: Option<(f32, f32)>) -> f32 {
    let cols = columns.max(1) as usize;
    let tw = w / cols as f32;
    let th = row_height(cv, tiles, tw);
    let rows = tiles.len().div_ceil(cols);
    // Keys made shorter (fit_keys) keep their labels as large as they were,
    // as far as the key allows.
    let tall = tile_height(tiles, tw);
    let label = (th < tall).then(|| ((tall - 4.0) * 0.32).min(22.0).min((th - 4.0) * 0.8));
    if draw {
        let (cw, ch) = (tw - 4.0, th - 4.0);
        let place = |i: usize| (x + (i % cols) as f32 * tw + 2.0, y + (i / cols) as f32 * th + 2.0);
        let lit = |i: usize, t: &Tile| at.is_none() && (i as i32 == sel || t.focused);
        let chosen = selected_in(tiles, sel);
        let ring = at.is_some() && chosen.is_some_and(|s| tiles[s].photo);
        let pressed = cv.pressed;
        let k = |i: usize| if chosen == Some(i) { pressed } else { 1.0 };
        for (i, t) in tiles.iter().enumerate() {
            if !t.photo && !lit(i, t) {
                let (tx, ty) = place(i);
                cv.round(tx, ty, cw, ch, R_M, pal().card);
            }
        }
        match at {
            Some((c, r)) if !ring => {
                let at = (x + c * tw + 2.0, y + r * th + 2.0, cw, ch);
                cv.squashed(at, pressed, |cv| highlight(cv, at.0, at.1, cw, ch));
            }
            Some(_) => {}
            None => {
                for (i, t) in tiles.iter().enumerate() {
                    if !t.photo && lit(i, t) {
                        let (tx, ty) = place(i);
                        cv.squashed((tx, ty, cw, ch), k(i), |cv| highlight(cv, tx, ty, cw, ch));
                    }
                }
            }
        }
        for (i, t) in tiles.iter().enumerate() {
            let (tx, ty) = place(i);
            cv.squashed((tx, ty, cw, ch), k(i), |cv| {
                if t.photo {
                    tile(cv, t, lit(i, t), tx, ty, cw, ch, None);
                } else if let Some(fs) = label {
                    key_face(cv, t, tx, ty, cw, ch, fs);
                } else {
                    tile_face(cv, t, tx, ty, cw, ch, None);
                }
            });
        }
        if let Some((c, r)) = at.filter(|_| ring) {
            let at = (x + c * tw + 1.0, y + r * th + 1.0, cw + 2.0, ch + 2.0);
            cv.squashed(at, pressed, |cv| photo_ring(cv, at.0, at.1, at.2, at.3));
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
        if t.subtitle.is_empty() {
            key_face(cv, t, x, y, w, h, (h * 0.32).min(22.0));
            return;
        }
        // A day of a month: the number, its second line under it, a mark
        // (its events) in the corner.
        let fs = (h * 0.36).min(18.0);
        let l = cv.fit(Face::Bold, fs, &t.title, w - 4.0);
        let lw = cv.measure(Face::Bold, fs, &l);
        cv.text(Face::Bold, fs, x + (w - lw) / 2.0, y + h * 0.1, &l, pal().fg);
        let sz = MICRO.min(h * 0.28);
        let s = cv.fit(Face::Sans, sz, &t.subtitle, w - 2.0);
        let sw = cv.measure(Face::Sans, sz, &s);
        cv.text(Face::Sans, sz, x + (w - sw) / 2.0, y + h * 0.1 + fs * 1.3, &s, pal().dim);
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

/// A key with only a label: the label fs high in its middle, a mark in the
/// corner for a badge.
fn key_face(cv: &mut Canvas, t: &Tile, x: f32, y: f32, w: f32, h: f32, fs: f32) {
    let l = cv.fit(Face::Bold, fs, &t.title, w - 6.0);
    let lw = cv.measure(Face::Bold, fs, &l);
    cv.text(Face::Bold, fs, x + (w - lw) / 2.0, y + (h - fs * 1.45) / 2.0, &l, pal().fg);
    if !t.badge.is_empty() {
        cv.circle(x + w - 4.5, y + 4.5, 2.5, pal().accent);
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
    let meta = [n.subtitle.as_str(), n.trailing.as_str()].iter().filter(|s| !s.is_empty()).cloned().collect::<Vec<_>>().join(" · ");
    let (foot, meta_w) = if meta.is_empty() { (0.0, 0.0) } else { (12.0, cv.measure(Face::Sans, MICRO, &meta).ceil()) };
    let bw = if img_h > 0.0 { max_w } else { (text_w.max(meta_w) + 14.0).max(40.0).min(max_w) };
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
/// Drawn::overlay); a menu whose anchor shows at `at` (anchor_rect), by
/// that row. What a touch picks in it goes into picks.
fn overlay(cv: &mut Canvas, o: &Overlay, p: f32, at: Option<Anchored>, picks: &mut Vec<Spot>) -> Option<OverlayPanel> {
    cv.focus_box = None;
    let panel = match o.kind.as_str() {
        "menu" => Some(match at {
            Some(at) => (popover(cv, o, at, picks), 0.0, false),
            None => (menu(cv, o, picks), MENU_SCRIM, true),
        }),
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

/// The overlay dims the screen under it (a menu not by its row, the
/// symbols, a dialog): with Appearance › Blur, blurs it.
fn blurs(o: &Overlay, drawn: &Drawn) -> bool {
    match o.kind.as_str() {
        "menu" => anchor_rect(drawn, o).is_none(),
        "scan" | "capture" | "picker" | "incoming" | "alarm" => false,
        _ => true,
    }
}

/// What the overlay about to be drawn is over (cv as drawn so far, under
/// the status bar), blurred (effects.rs): kept in st while what it is made
/// of stays the same, so a menu's focus moving blurs nothing again.
fn backdrop(cv: &Canvas, st: &mut State) -> Option<(Rc<Pixmap>, u64)> {
    let top = (STATUS_H * cv.s).round() as u32;
    let key = cv.drawn_key().map(|k| key_of(&(k, top)));
    if let (Some(k), Some((kept, pic))) = (key, &st.backdrop) {
        if k == *kept {
            return Some((pic.clone(), k));
        }
    }
    let pic = crate::effects::blurred(&cv.drawn()?, top)?;
    let key = key.unwrap_or_else(|| key_of(&pic.data()));
    let pic = Rc::new(pic);
    st.backdrop = Some((key, pic.clone()));
    Some((pic, key))
}

/// What dims the screen under a menu or dialog: a scrim of alpha a, or,
/// with a blurred backdrop (cv.backdrop), that under a lighter tint of the
/// theme's background.
fn scrim(cv: &mut Canvas, a: f32) {
    let (y, h) = (STATUS_H, cv.h - STATUS_H);
    match cv.backdrop.clone() {
        Some((pic, key)) => {
            cv.picture(pic, key, (0.0, y, cv.w, h));
            cv.rect_a(0.0, y, cv.w, h, pal().bg, crate::effects::BLUR_TINT);
        }
        None => cv.rect_a(0.0, y, cv.w, h, Rgb(0, 0, 0), a),
    }
}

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
    let top = if st.drawn.full { 0.0 } else { STATUS_H };
    ((top * s).round() as usize, (st.drawn.soft * s).round() as usize)
}

/// Appearance as the frame last drawn has it.
pub fn look(st: &State) -> &crate::frame::Appearance {
    &st.look
}

/// The frame last drawn is the standby screen.
pub fn idle_shown(st: &State) -> bool {
    st.drawn.idle
}

/// The standby screen's wallpaper alone, as it last drew it, on a picture
/// of w x h at scale s: what a page sliding over it moves less than its
/// text (Appearance › Parallax, motion::parallax).
pub fn idle_backdrop(st: &State, w: u32, h: u32, s: f32, fonts: &'static crate::canvas::Fonts) -> Option<Pixmap> {
    let back = st.idle_back.as_ref()?;
    let mut cv = Canvas::new(w, h, s, fonts);
    cv.clear(pal().bg);
    idle_wallpaper(&mut cv, back);
    Some(cv.pm)
}

/// What the frame last drawn put under its menu or dialog in place of a
/// scrim, alone on a clear picture of w x h at scale s: the page blurred
/// under its tint (Appearance › Blur); None where it put none. A rising
/// panel's steps go over it laid over the screen it rises over
/// (motion::Plan::made_over).
pub fn backdrop_layer(st: &State, w: u32, h: u32, s: f32, fonts: &'static crate::canvas::Fonts) -> Option<Pixmap> {
    let (key, pic) = st.backdrop.clone()?;
    let mut cv = Canvas::new(w, h, s, fonts);
    cv.backdrop = Some((pic, key));
    scrim(&mut cv, 0.0);
    Some(cv.pm)
}

/// The key of what `backdrop_layer` is made of: the same page blurred
/// the same way, the same key.
pub fn backdrop_key(st: &State) -> Option<u64> {
    st.backdrop.as_ref().map(|(k, _)| *k)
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
    scrim(cv, MENU_SCRIM);
    let row = 19.0;
    let head = if o.query.is_some() { 24.0 } else if o.title.is_empty() { 0.0 } else { 20.0 };
    let w = cv.w - 2.0 * PAD;
    let laid: Vec<Vec<String>> = o.items.iter().map(|it| entry_lines(cv, it, w)).collect();
    let hs: Vec<f32> = laid.iter().map(|l| entry_h(row, l.len())).collect();
    let sel = o.items.iter().position(|i| i.sel).unwrap_or(0);
    let (start, end) = entry_window(&hs, sel, cv.h - STATUS_H - SOFT_H - head - 16.0);
    let shown = &o.items[start..end];
    let h = head + hs[start..end].iter().sum::<f32>() + 8.0;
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
    entries(cv, shown, &laid[start..end], start, (PAD, y, w), row, picks);
    (PAD, y0, w, h)
}

/// How far apart the lines of a menu's entry are, how far in those after
/// the first start, and the most it has.
const ENTRY_LINE: f32 = 15.0;
const ENTRY_INDENT: f32 = 8.0;
const ENTRY_LINES: usize = 3;

/// A menu's entry's text in a panel w wide: on one line where it fits
/// beside its key; else wrapped, its lines after the first indented, where
/// that takes at most ENTRY_LINES; else on one line, cut (chosen, its end
/// scrolls into view as a focused row's does).
fn entry_lines(cv: &Canvas, it: &crate::frame::MenuItem, w: f32) -> Vec<String> {
    let tw = w - 22.0 - entry_key_width(cv, it);
    if it.header || cv.measure(Face::Sans, BODY, &it.text) <= tw {
        return vec![it.text.clone()];
    }
    let lines = cv.wrap(Face::Bold, BODY, &it.text, tw - ENTRY_INDENT);
    if lines.len() > ENTRY_LINES {
        return vec![it.text.clone()];
    }
    lines
}

/// The height of a menu's entry of n lines in rows of `row`.
fn entry_h(row: f32, n: usize) -> f32 {
    row + ENTRY_LINE * n.saturating_sub(1) as f32
}

/// The entries [start, end) of a menu, of heights hs, that show in room:
/// the most from the first that keeps `sel` in it, `sel` at least.
fn entry_window(hs: &[f32], sel: usize, room: f32) -> (usize, usize) {
    if hs.is_empty() {
        return (0, 0);
    }
    let sel = sel.min(hs.len() - 1);
    let mut start = 0;
    while start < sel && hs[start..=sel].iter().sum::<f32>() > room {
        start += 1;
    }
    let mut end = sel + 1;
    while end < hs.len() && hs[start..=end].iter().sum::<f32>() <= room {
        end += 1;
    }
    (start, end)
}

/// A menu's entries `shown`, the frame's items from `start`, laid out in
/// lines (`laid`), in a panel at x, w wide, from y: headers in the caption
/// face, the entry selected highlighted (drawn cv.pressed times its size),
/// an entry's key at the end of its first row.
#[allow(clippy::too_many_arguments)]
fn entries(cv: &mut Canvas, shown: &[crate::frame::MenuItem], laid: &[Vec<String>], start: usize, (x, mut y, w): (f32, f32, f32), row: f32, picks: &mut Vec<Spot>) {
    for (j, (it, lines)) in shown.iter().zip(laid).enumerate() {
        let h = entry_h(row, lines.len());
        if it.header {
            cv.text(Face::Bold, CAPTION, x + 8.0, y + 4.0, &it.text, pal().dim);
        } else {
            picks.push(((x + 3.0, y, w - 6.0, h), Pick::Item(start + j)));
            let k = if it.sel { cv.pressed } else { 1.0 };
            cv.squashed((x + 3.0, y, w - 6.0, h - 1.0), k, |cv| entry(cv, it, lines, (x, y, w), h));
        }
        y += h;
    }
}

/// A menu's entry it, in its lines, h high at x, y, w wide.
fn entry(cv: &mut Canvas, it: &crate::frame::MenuItem, lines: &[String], (x, y, w): (f32, f32, f32), h: f32) {
    if it.sel {
        cv.round(x + 3.0, y, w - 6.0, h - 1.0, R_S, pal().focus);
        cv.focus_box = Some((x + 3.0, y, w - 6.0, h - 1.0));
    }
    let kw = entry_key_width(cv, it);
    let tw = w - 22.0 - kw;
    let face = if it.sel { Face::Bold } else { Face::Sans };
    if lines.len() > 1 {
        for (i, l) in lines.iter().enumerate() {
            let indent = if i == 0 { 0.0 } else { ENTRY_INDENT };
            cv.text(face, 11.0, x + 10.0 + indent, y + 2.0 + ENTRY_LINE * i as f32, l, pal().fg);
        }
    } else {
        let t = cv.fit(Face::Sans, BODY, &it.text, tw);
        let hid = if it.sel && t != it.text { hidden(cv, face, 11.0, &it.text, tw) } else { 0 };
        match scrolled(cv, hid) {
            0 => {
                cv.text(face, 11.0, x + 10.0, y + 2.0, &t, pal().fg);
            }
            k => scroll_line(cv, face, 11.0, &it.text, (x + 10.0, y + 2.0, tw), pal().fg, k, hid, (y, y + h - 1.0)),
        }
    }
    if kw > 0.0 {
        cv.text(Face::Bold, CAPTION, x + w - kw, y + 3.5, &it.key, pal().accent);
    }
}

/// The room an entry's key takes at the end of its row.
fn entry_key_width(cv: &Canvas, it: &crate::frame::MenuItem) -> f32 {
    if it.key.is_empty() {
        0.0
    } else {
        cv.measure(Face::Bold, CAPTION, &it.key) + 10.0
    }
}

/// Where the body node a menu opens at (its anchor) was drawn, as much of
/// it as shows, and the body's top and bottom.
type Anchored = ((f32, f32, f32, f32), (f32, f32));

/// The row a menu's anchor names, where it shows in the body last drawn;
/// None where it does not (scrolled away, the standby screen): the menu
/// is drawn as any.
fn anchor_rect(d: &Drawn, o: &Overlay) -> Option<Anchored> {
    let &(y, h) = d.nodes.get(o.anchor?)?;
    let (y0, y1) = (y.max(d.top), (y + h).min(d.bottom));
    (o.kind == "menu" && y1 - y0 >= h.min(8.0)).then_some(((d.x, y0, d.w, y1 - y0), (d.top, d.bottom)))
}

/// A choice row's menu, by the row drawn at `row` (its anchor): a panel at
/// the row's right end, where its value is, as wide as its widest value,
/// below the row or, where its values do not all fit there and more do
/// above, above it, within the body. The row shows: no scrim, and no
/// title (the row says what is chosen).
fn popover(cv: &mut Canvas, o: &Overlay, (row, (top, bottom)): Anchored, picks: &mut Vec<Spot>) -> (f32, f32, f32, f32) {
    let line = 19.0;
    let (rx, ry, rw, rh) = row;
    let (below, above) = (bottom - (ry + rh) - 2.0, ry - top - 2.0);
    let up = o.items.len() as f32 * line + 8.0 > below && above > below;
    let fits = ((((if up { above } else { below }) - 8.0) / line).floor() as usize).max(1);
    let sel = o.items.iter().position(|i| i.sel).unwrap_or(0);
    let start = if sel >= fits { sel + 1 - fits } else { 0 };
    let shown = &o.items[start..o.items.len().min(start + fits)];
    let h = shown.len() as f32 * line + 8.0;
    let widest = shown.iter().map(|it| cv.measure(Face::Bold, BODY, &it.text) + entry_key_width(cv, it)).fold(0.0, f32::max);
    let w = (widest + 22.0).max(rw * 0.4).min(rw);
    let (x, y0) = (rx + rw - w, if up { ry - 2.0 - h } else { ry + rh + 2.0 });
    cv.frame(x, y0, w, h, R_L, 1.0, pal().line, pal().sheet);
    let laid: Vec<Vec<String>> = shown.iter().map(|it| vec![it.text.clone()]).collect();
    entries(cv, shown, &laid, start, (x, y0 + 4.0, w), line, picks);
    (x, y0, w, h)
}

/// The symbol table (Chr / Sym, * on the 9-key pad) and a key's variants:
/// `choice` columns of characters in a sheet over the soft keys, the one
/// OK picks highlighted.
fn symbols(cv: &mut Canvas, o: &Overlay, picks: &mut Vec<Spot>) -> (f32, f32, f32, f32) {
    scrim(cv, MENU_SCRIM);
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

/// A dialog laid out at a width (lay_dialog): its body's lines and what
/// goes round them, `rest` high.
struct LaidDialog {
    w: f32,
    lines: Vec<BodyLine>,
    pads: DialogPads,
    title: String,
    title_h: f32,
    cell: f32,
    size: f32,
    digits_h: f32,
    /// The PIN's dots: on a row of their own `pin_h` high, or at the end
    /// of the title's row (`dots_beside`).
    pin_h: f32,
    dots_beside: bool,
    note: Vec<String>,
    note_h: f32,
    side: f32,
    stacked: bool,
    choice_h: f32,
    footer: Vec<String>,
    rest: f32,
}

/// The space in a dialog: above its title, its title's and its PIN's
/// dots' rows, under it all and between it and the bars over and under
/// it, and how far apart its body's and its footer's lines are. ROOMY;
/// TIGHT where its body's lines do not all fit so, the dots then at the
/// end of the title's row where they fit there.
#[derive(Clone, Copy, PartialEq)]
struct DialogPads {
    top: f32,
    title: f32,
    pin: f32,
    bottom: f32,
    margin: f32,
    line: f32,
    foot: f32,
}
const ROOMY: DialogPads = DialogPads { top: 10.0, title: 20.0, pin: 22.0, bottom: 8.0, margin: 4.0, line: 16.0, foot: 13.0 };
const TIGHT: DialogPads = DialogPads { top: 6.0, title: 16.0, pin: 18.0, bottom: 3.0, margin: 2.0, line: 15.0, foot: 12.0 };
/// How far apart the PIN's dots are.
const DOT_GAP: f32 = 14.0;

fn lay_dialog(cv: &Canvas, o: &Overlay, w: f32, pads: DialogPads) -> LaidDialog {
    let inner = w - 20.0;
    let system = matches!(o.kind.as_str(), "perm" | "auth");
    let mut lines: Vec<BodyLine> = Vec::new();
    let mut push = |text: String, c: Rgb, face: Face, own: bool, para: usize| lines.push(BodyLine { text, c, face, own, para });
    for (i, l) in o.lines.iter().enumerate() {
        if let Some(q) = o.quotes.iter().find(|q| q.line == i) {
            for ql in quoted_lines(cv, Face::Sans, l, q.keep, &q.spans, inner) {
                push(ql, pal().fg, Face::Sans, false, i);
            }
            continue;
        }
        for wl in cv.wrap(Face::Sans, BODY, l, inner) {
            push(wl, pal().fg, Face::Sans, true, i);
        }
    }
    // Permission prompts list what is asked for as items.
    for (i, it) in o.items.iter().enumerate() {
        for wl in cv.wrap(Face::Bold, BODY, &format!("· {}", it.text), inner) {
            push(wl, pal().fg, Face::Bold, false, o.lines.len() + i);
        }
    }
    if !o.warn.is_empty() {
        let para = o.lines.len() + o.items.len();
        let warn = match o.warn_keep {
            Some(keep) => quoted_lines(cv, Face::Bold, &o.warn, keep, &o.warn_spans, inner),
            None => cv.wrap(Face::Bold, BODY, &o.warn, inner),
        };
        for wl in warn {
            push(wl, pal().warn, Face::Bold, false, para);
        }
    }
    let title = if o.title.is_empty() { t("System").to_string() } else { o.title.clone() };
    let title_h = if o.title.is_empty() && !system { 0.0 } else { pads.title };
    // A code to type elsewhere marks its own characters typed, no dots.
    let (cell, size) = digit_cells(o.digits.chars().count(), inner);
    let digits_h = if o.digits.is_empty() { 0.0 } else { size + 16.0 };
    let dots = o.pin[1] > 0 && o.digits.is_empty();
    let dots_beside = dots && pads == TIGHT && title_h > 0.0 && cv.measure(Face::Bold, BODY, &title) + 10.0 + DOT_GAP * o.pin[1].min(12) as f32 <= inner;
    let pin_h = if dots && !dots_beside { pads.pin } else { 0.0 };
    let note = if o.note.is_empty() { Vec::new() } else { cv.wrap(Face::Sans, SMALL, &o.note, inner) };
    let note_h = if note.is_empty() { 0.0 } else { 15.0 + NOTE_LINE * (note.len() - 1) as f32 };
    // Choices side by side, or one under another as wide as the dialog
    // where a label would not fit beside the others.
    let n = o.choices.len();
    let side = (inner - 6.0 * n.saturating_sub(1) as f32) / n.max(1) as f32;
    let stacked = n > 1 && o.choices.iter().any(|c| cv.measure(Face::Bold, BODY, c) > side - 8.0);
    let choice_h = 30.0 * if stacked { n } else { n.min(1) } as f32;
    let footer: Vec<String> = o.footer.iter().flat_map(|f| cv.wrap(Face::Sans, CAPTION, f, inner)).collect();
    let rest = pads.top + title_h + digits_h + pin_h + note_h + choice_h + pads.foot * footer.len() as f32 + pads.bottom;
    LaidDialog { w, lines, pads, title, title_h, cell, size, digits_h, pin_h, dots_beside, note, note_h, side, stacked, choice_h, footer, rest }
}

/// How many of a dialog's body lines fit between the status bar and the
/// soft keys, which it never covers.
fn dialog_room(cv: &Canvas, l: &LaidDialog) -> usize {
    ((cv.h - STATUS_H - SOFT_H - 2.0 * l.pads.margin - l.rest) / l.pads.line).floor().max(0.0) as usize
}

/// The PIN's dots, o.pin[0] of o.pin[1] of them filled, centred on cy
/// from sx.
fn pin_dots(cv: &mut Canvas, o: &Overlay, sx: f32, cy: f32) {
    for i in 0..o.pin[1].min(12) as usize {
        let c = if (i as i32) < o.pin[0] { pal().fg } else { pal().line };
        cv.circle(sx + DOT_GAP * i as f32, cy, 4.0, c);
    }
}

/// Dialog o laid out as it is drawn: where its body's lines do not all
/// fit (large text on a short screen), as wide as the screen, then with
/// less space round them, before they give way.
fn fit_dialog(cv: &Canvas, o: &Overlay) -> LaidDialog {
    let mut laid = lay_dialog(cv, o, (cv.w - 4.0 * PAD).min(300.0), ROOMY);
    for (w, pads) in [(cv.w - 2.0 * PAD, ROOMY), (cv.w - 2.0 * PAD, TIGHT)] {
        if laid.lines.len() <= dialog_room(cv, &laid) {
            break;
        }
        laid = lay_dialog(cv, o, w, pads);
    }
    laid
}

/// How many of a body's n lines show at once with room for room of them:
/// where they do not all fit, at least one.
fn body_shown(n: usize, room: usize) -> usize {
    if n <= room {
        n
    } else {
        room.max(1)
    }
}

/// The lines of the body of the dialog frame f shows, and how many of
/// them show at once (body_shown), where the Shell scrolls it
/// (Overlay::scrolled).
fn dialog_rows(cv: &Canvas, f: &Frame) -> Option<[usize; 2]> {
    let o = f.overlay.as_ref().filter(|o| o.scrolled.is_some() && dialog_kind(&o.kind))?;
    let laid = fit_dialog(cv, o);
    let n = laid.lines.len();
    Some([n, body_shown(n, dialog_room(cv, &laid))])
}

fn dialog(cv: &mut Canvas, o: &Overlay, picks: &mut Vec<Spot>) -> (f32, f32, f32, f32) {
    scrim(cv, DIALOG_SCRIM);
    let system = matches!(o.kind.as_str(), "perm" | "auth");
    let laid = fit_dialog(cv, o);
    let room = dialog_room(cv, &laid);
    let LaidDialog { w, mut lines, pads, title, title_h, cell, size, digits_h, pin_h, dots_beside, note, note_h, side, stacked, choice_h, footer, rest } = laid;
    let x = (cv.w - w) / 2.0;
    let inner = w - 20.0;
    // Where the Shell scrolls a body that does not show whole, the lines
    // from o.scrolled show, a bar beside them; else the body gives way.
    let mut more = None;
    let (n, shown) = (lines.len(), body_shown(lines.len(), room));
    match o.scrolled {
        Some(at) if shown < n => {
            let at = at.min(n - shown);
            lines.drain(..at);
            lines.truncate(shown);
            more = Some((shown as f32 / n as f32, at as f32 / (n - shown) as f32));
        }
        Some(_) => {}
        None => give_way(cv, &mut lines, room, inner),
    }
    let h = rest + pads.line * lines.len() as f32;
    let y0 = ((cv.h - h) / 2.0).min(cv.h - SOFT_H - pads.margin - h).max(STATUS_H + pads.margin);
    cv.frame(x, y0, w, h, R_L, 1.0, if system { pal().trust } else { pal().line }, pal().sheet);
    let mut y = y0 + pads.top;
    let dots = DOT_GAP * o.pin[1].min(12) as f32;
    if title_h > 0.0 {
        cv.text(Face::Bold, BODY, x + 10.0, y, &title, if system { pal().trust } else { pal().fg });
        if dots_beside {
            pin_dots(cv, o, x + w - 10.0 - dots + DOT_GAP / 2.0, y + 8.0);
        }
        y += title_h;
    }
    let body = y;
    for l in &lines {
        cv.text(l.face, BODY, x + 10.0, y, &l.text, l.c);
        y += pads.line;
    }
    if let Some((part, at)) = more {
        scroll_bar_at(cv, x + w - 6.0, body, y, part, at);
    }
    if digits_h > 0.0 {
        digits(cv, &o.digits, o.pin[0], (x + (w - cell * o.digits.chars().count() as f32) / 2.0, y + 4.0), cell, size);
        y += digits_h;
    }
    if pin_h > 0.0 {
        pin_dots(cv, o, x + (w - dots) / 2.0 + DOT_GAP / 2.0, y + 8.0);
        y += pin_h;
    }
    if note_h > 0.0 {
        for (i, l) in note.iter().enumerate() {
            cv.text(Face::Sans, SMALL, x + 10.0, y + NOTE_LINE * i as f32, l, if o.note_bad { pal().danger } else { pal().dim });
        }
        y += note_h;
    }
    if choice_h > 0.0 {
        for (i, c) in o.choices.iter().enumerate() {
            let (bx, by, bw) = if stacked { (x + 10.0, y + 30.0 * i as f32, inner) } else { (x + 10.0 + i as f32 * (side + 6.0), y, side) };
            let sel = i as i32 == o.choice;
            picks.push(((bx, by, bw, 30.0), Pick::Choice(i)));
            let k = if sel { cv.pressed } else { 1.0 };
            cv.squashed((bx, by + 2.0, bw, 24.0), k, |cv| {
                cv.round(bx, by + 2.0, bw, 24.0, 12.0, if sel { pal().ok } else { pal().card });
                let t = cv.fit(Face::Bold, BODY, c, bw - 8.0);
                let tw = cv.measure(Face::Bold, BODY, &t);
                cv.text(Face::Bold, BODY, bx + (bw - tw) / 2.0, by + 6.0, &t, if sel { pal().bg } else { pal().fg });
            });
        }
        y += choice_h;
    }
    for f in &footer {
        cv.text(Face::Sans, CAPTION, x + 10.0, y, f, pal().dim);
        y += pads.foot;
    }
    (x, y0, w, h)
}

/// How far apart a dialog's note's lines, and the standby hint's, are.
const NOTE_LINE: f32 = 13.0;

/// A dialog's body line: its text, colour and face, whether it is of the
/// body's own text (wrapped), not an app's name quoted, an item or the
/// warning, and which of those it is a line of.
struct BodyLine {
    text: String,
    c: Rgb,
    face: Face,
    own: bool,
    para: usize,
}

/// Keeps at most `room` of a dialog's body lines: those of its own text go
/// first, from the last up, then any from the last up. The last line kept
/// of a paragraph some of whose lines went ends in "…" within w; where
/// only whole paragraphs of its own text went, the last of it kept ends
/// in "…" where that fits, and is not cut for it.
fn give_way(cv: &Canvas, lines: &mut Vec<BodyLine>, room: usize, w: f32) {
    let n = lines.len();
    if n <= room {
        return;
    }
    let own: Vec<usize> = (0..n).filter(|&i| lines[i].own).collect();
    let other = (0..n).rev().filter(|&i| !lines[i].own);
    let mut gone = vec![false; n];
    for i in own.iter().rev().copied().chain(other).take(n - room) {
        gone[i] = true;
    }
    let cut = |i: usize| gone[i + 1..].iter().zip(&lines[i + 1..]).any(|(&g, l)| g && l.para == lines[i].para);
    let last = |i: usize| !(i + 1..n).any(|j| !gone[j] && lines[j].para == lines[i].para);
    let ends: Vec<(usize, bool)> = (0..n).filter(|&i| !gone[i] && last(i)).map(|i| (i, cut(i))).collect();
    let own_end = own.iter().rev().copied().find(|&i| !gone[i]).filter(|_| own.iter().any(|&i| gone[i]));
    for (i, cut) in ends {
        let l = format!("{}…", lines[i].text);
        if cut {
            lines[i].text = cv.fit(lines[i].face, BODY, &l, w).into_owned();
        } else if Some(i) == own_end && cv.measure(lines[i].face, BODY, &l) <= w {
            lines[i].text = l;
        }
    }
    let all = std::mem::take(lines);
    lines.extend(all.into_iter().zip(gone).filter(|(_, g)| !g).map(|(l, _)| l));
}

/// A dialog's line quoting an app's or the store's text: on one line of
/// max_w where it fits; else wrapped by its spans (Canvas::wrap_quote) or,
/// without them, on one line as fit_quote cuts it.
fn quoted_lines(cv: &Canvas, face: Face, line: &str, keep: usize, spans: &[[usize; 2]], max_w: f32) -> Vec<String> {
    if cv.measure(face, BODY, line) <= max_w {
        return vec![line.to_string()];
    }
    cv.wrap_quote(face, BODY, line, spans, max_w).unwrap_or_else(|| vec![fit_quote(cv, face, BODY, line, keep, max_w)])
}

/// A dialog's line quoting an app's or the store's text on one line of
/// max_w, measured in face at size: where it is longer, what comes before
/// its last keep characters ends in "…" and those stay; where they leave no
/// room, the line ends in "…".
fn fit_quote(cv: &Canvas, face: Face, size: f32, line: &str, keep: usize, max_w: f32) -> String {
    if cv.measure(face, size, line) <= max_w {
        return line.to_string();
    }
    let n = line.chars().count();
    let at = line.char_indices().nth(n.saturating_sub(keep)).map_or(line.len(), |(i, _)| i);
    let (head, tail) = line.split_at(at);
    let room = max_w - cv.measure(face, size, tail);
    if room > 2.0 * cv.measure(face, size, "…") {
        let mut cut = cv.fit(face, size, head, room).into_owned();
        cut.push_str(tail);
        return cut;
    }
    cv.fit(face, size, line, max_w).into_owned()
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

/// The lines under a viewfinder or a picker, each on one line of w (an
/// app's name may be in them) or, quoting with spans, wrapped by them;
/// then its footer's, wrapped.
fn notes(cv: &Canvas, o: &Overlay, w: f32) -> Vec<String> {
    let mut out = Vec::new();
    for (i, l) in o.lines.iter().enumerate() {
        let spans = o.quotes.iter().find(|q| q.line == i).map_or(&[][..], |q| &q.spans[..]);
        match cv.wrap_quote(Face::Sans, CAPTION, l, spans, w).filter(|_| cv.measure(Face::Sans, CAPTION, l) > w) {
            Some(lines) => out.extend(lines),
            None => out.push(cv.fit(Face::Sans, CAPTION, l, w).into_owned()),
        }
    }
    for f in &o.footer {
        out.extend(cv.wrap(Face::Sans, CAPTION, f, w));
    }
    out
}

fn viewfinder(cv: &mut Canvas, o: &Overlay, p: f32) {
    cv.rect(0.0, STATUS_H, cv.w, cv.h - STATUS_H, Rgb(0, 0, 0));
    let top = STATUS_H + 20.0;
    let notes = notes(cv, o, cv.w - 2.0 * PAD);
    let bottom = cv.h - 16.0 - 13.0 * notes.len() as f32;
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
    for t in &notes {
        cv.text(Face::Sans, CAPTION, PAD, y, t, pal().dim);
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
    let notes = notes(cv, o, cv.w - 2.0 * PAD);
    let fit = (((cv.h - 7.0 - 13.0 * notes.len() as f32 - top) / th).floor() as usize).max(1);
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
    for t in &notes {
        cv.text(Face::Sans, CAPTION, PAD, y.min(cv.h - 14.0), t, pal().dim);
        y += 13.0;
    }
}

fn fullscreen_alert(cv: &mut Canvas, o: &Overlay, p: f32, picks: &mut Vec<Spot>) {
    let base = if o.kind == "alarm" { ALARM_BG } else { CALL_BG };
    cv.rect(0.0, STATUS_H, cv.w, cv.h - STATUS_H, base);
    let by = cv.h - SOFT_H - 36.0;
    let room = if o.choices.is_empty() { cv.h - SOFT_H } else { by } - 4.0;
    // An alarm's lines (an alert's text, a clock alarm's label) wrap; an
    // incoming call's quote an app and stay on one line each.
    let lines: Vec<String> = if o.kind == "alarm" { o.lines.iter().flat_map(|l| cv.wrap(Face::Sans, BODY, l, cv.w - 2.0 * PAD)).collect() } else { o.lines.clone() };
    let mut cy = STATUS_H + (cv.h - STATUS_H) * 0.3;
    let (mut y, mut k, mut shown) = (cy + 36.0, 1.0, lines.len());
    let text_h = 28.0 + 16.0 * shown as f32;
    // Nothing is drawn under the buttons, which keep their place for a
    // touch: on a short screen (the communicator, bar-qwerty) the title and
    // the lines go up, the avatar's pulse staying under the status bar, the
    // avatar shrinks to half its size, then goes; a line that still finds
    // no room is left out.
    if y + text_h > room {
        y = room - text_h;
        if y < STATUS_H + 6.0 {
            y = STATUS_H + 6.0;
            shown = ((room - y - 28.0) / 16.0).floor().max(0.0) as usize;
        }
        k = ((y - STATUS_H - 14.0) / 58.0).min(1.0);
        if k < 0.5 {
            k = 0.0;
        }
        cy = y - 24.0 * k - 12.0;
    }
    if p >= 0.0 && k > 0.0 {
        let r = 24.0 * k + on_pixels(cv, 10.0 * k, p);
        cv.circle(cv.w / 2.0, cy, r, base.mix(ON_DARK, 0.15));
        cv.circle(cv.w / 2.0, cy, 22.0 * k, base.mix(ON_DARK, 0.3));
    }
    centered(cv, Face::Bold, HEADLINE, y, &o.title, ON_DARK);
    y += 28.0;
    for l in lines.iter().take(shown) {
        centered(cv, Face::Sans, BODY, y, l, ON_DARK);
        y += 16.0;
    }
    if !o.choices.is_empty() {
        let n = o.choices.len() as f32;
        let bw = (cv.w - 2.0 * PAD - 8.0 * (n - 1.0)) / n;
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

    // A frame by keys whose anchor is far from where the focus puts the
    // body (the chat sample's: rows came above, the focus went to the top,
    // the node anchored showed at the bottom), drawn again at each step of
    // its motion on a live display, as headless timing and the panel do:
    // the anchor moves the body once and the motion settles, the focus in
    // view. So too with no layout of the node before, and with the anchor
    // on a node with no id, which no layout keeps.
    #[test]
    fn a_keyed_anchor_far_from_the_focus_settles() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let frame = |above: usize, focus: usize, anchor: Option<(usize, f32)>, ids: bool| -> Frame {
            let body: Vec<serde_json::Value> = (0..above)
                .map(|i| format!("e{i}"))
                .chain((0..60).map(|i| format!("m{i}")))
                .map(|title| serde_json::json!({"kind": "item", "id": if ids { title.clone() } else { String::new() }, "title": title}))
                .collect();
            let mut scroll = serde_json::json!({"pos": 0, "frac": -1});
            if let Some((node, y)) = anchor {
                scroll["anchor"] = serde_json::json!({"node": node, "y": y});
            }
            serde_json::from_value(serde_json::json!({"screen": "a/chat", "title": "T", "focus": focus, "body": body, "scroll": scroll})).unwrap()
        };
        let mut cv = Canvas::new(240, 320, 1.0, fonts);
        // The frame drawn a 60 Hz period at a time for a second: what still
        // moves then, if anything.
        let settle = |cv: &mut Canvas, st: &mut State, f: &Frame, t: Instant| -> Option<Vec<&'static str>> {
            let period = Duration::from_nanos(16_666_667);
            for i in 0..=60 {
                st.now = Some(t + period * i);
                draw(cv, f, st);
                if !animating(st) {
                    return None;
                }
            }
            Some(moving(st))
        };
        let t = Instant::now();
        let mut st = State { now: Some(t), ..State::default() };
        assert_eq!(settle(&mut cv, &mut st, &frame(0, 59, None, true), t), None, "the focus at the bottom");
        let off = st.offset;
        let l = take_layout(&mut st).unwrap();
        let num = |v: &serde_json::Value, key: &str| v[key].as_f64().unwrap() as f32;
        let (nodes, area) = (l["nodes"].as_array().unwrap(), num(&l, "area"));
        let k = nodes.iter().position(|n| num(n, "y") + num(n, "h") > off).unwrap();
        let y = num(&nodes[k], "y") - off;
        assert!(num(&nodes[k], "y") > 3.0 * area, "m{k} at {} is about what shows at the top ({area} high)", num(&nodes[k], "y"));

        let t = t + Duration::from_secs(2);
        let mut stuck = Vec::new();
        for (name, mut st, ids) in [("the focus to the top", st, true), ("no layout of the node", State::default(), true), ("a node with no id", State::default(), false)] {
            let moving = settle(&mut cv, &mut st, &frame(3, 0, Some((3 + k, y)), ids), t);
            let shown = st.shown.value(st.now);
            if moving.is_some() || st.offset != 0.0 || shown.abs() > 0.01 {
                stuck.push(format!("{name}: still moving {moving:?}, the body at {} shown at {shown}", st.offset));
            }
        }
        assert!(stuck.is_empty(), "not settled a second on, e0 focused at the top: {stuck:#?}");
    }

    // A long album's grid moved by whole rows (its window: 30 rows put
    // above as the user goes up, taken away as they go on) keeps the row of
    // the tile the anchor names (`tile`, by the tile's id) where it was last
    // laid out: under the finger, and by keys with the focus in view. Tiles
    // with no id (an older Shell) are not kept: under the finger the body
    // stays where it was, by keys only the focus is kept in view.
    #[test]
    fn a_grid_moved_by_rows_keeps_the_anchored_tile_row() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        // Tiles from..from+300 with a line before them where some are; sel:
        // the focused tile (-1, none).
        let frame = |from: usize, sel: i32, ids: bool, scroll: serde_json::Value| -> Frame {
            let tiles: Vec<serde_json::Value> = (from..from + 300)
                .map(|i| serde_json::json!({"id": if ids { format!("t{i}") } else { String::new() }, "title": format!("t{i}"), "focused": (i - from) as i32 == sel}))
                .collect();
            let mut body = Vec::new();
            if from > 0 {
                body.push(serde_json::json!({"kind": "item", "id": format!("before:{from}"), "title": format!("{from} before")}));
            }
            let focus = if sel >= 0 { body.len() as i32 } else { -1 };
            body.push(serde_json::json!({"kind": "grid", "columns": 3, "sel": sel, "tiles": tiles}));
            serde_json::from_value(serde_json::json!({"screen": "a/album", "title": "T", "focus": focus, "body": body, "scroll": scroll})).unwrap()
        };
        let mut cv = Canvas::new(240, 320, 1.0, fonts);
        let fresh = || State { every_frame: true, ..State::default() };
        // The grid's top and row height, and the body's area, as laid out.
        let grid = |st: &mut State| -> (f32, f32, f32) {
            let l = take_layout(st).unwrap();
            let n = l["nodes"].as_array().unwrap().last().unwrap().clone();
            let num = |v: &serde_json::Value, k: &str| v[k].as_f64().unwrap() as f32;
            (num(&n, "y"), num(&n, "h") / 100.0, num(&l, "area"))
        };

        let held = |cv: &mut Canvas, ids: bool| -> State {
            let mut st = fresh();
            let dragged = serde_json::json!({"pos": 0, "frac": -1, "offset": 600});
            draw(cv, &frame(90, -1, ids, dragged.clone()), &mut st);
            st.held = Some(600.0);
            draw(cv, &frame(90, -1, ids, dragged), &mut st);
            st
        };
        let mut st = held(&mut cv, true);
        let (top, th, _) = grid(&mut st);
        let k = ((600.0 - top) / th).floor() as usize;
        let y0 = top + k as f32 * th - 600.0;
        let came = |ids: bool| frame(0, -1, ids, serde_json::json!({"pos": 0, "frac": -1, "offset": 600, "anchor": {"node": 0, "y": y0 - (k + 30) as f32 * th, "tile": 3 * k + 90}}));
        draw(&mut cv, &came(true), &mut st);
        let (top2, _, _) = grid(&mut st);
        let h = st.held.unwrap();
        let y = top2 + (k + 30) as f32 * th - h;
        assert!((y - y0).abs() < 0.01 && (st.offset - h).abs() < 0.01, "under the finger: row {k} at {y} below the top, not {y0} (held {h}, offset {})", st.offset);
        let mut st = held(&mut cv, false);
        draw(&mut cv, &came(false), &mut st);
        assert_eq!(st.held, Some(600.0), "under the finger, tiles with no id moved the body");

        // By keys: down to row 60 and back to row 59.
        let plain = serde_json::json!({"pos": 0, "frac": -1});
        let keyed = |cv: &mut Canvas, ids: bool| -> State {
            let mut st = fresh();
            draw(cv, &frame(90, 180, ids, plain.clone()), &mut st);
            draw(cv, &frame(90, 177, ids, plain.clone()), &mut st);
            st
        };
        let mut st = keyed(&mut cv, true);
        let (top, th, area) = grid(&mut st);
        let off = st.offset;
        let k = ((off - top) / th).floor() as usize;
        let y0 = top + k as f32 * th - off;
        assert!(k >= 30, "by keys: row {k} first at {off}");
        for (from, node, ids) in [(0, 0, true), (180, 1, true), (0, 0, false)] {
            let mut st = keyed(&mut cv, ids);
            let (tile, sel) = (3 * k + 90 - from, 177 + 90 - from);
            let anchor = serde_json::json!({"node": node, "y": y0 - (tile / 3) as f32 * th, "tile": tile});
            draw(&mut cv, &frame(from, sel as i32, ids, serde_json::json!({"pos": 0, "frac": -1, "anchor": anchor})), &mut st);
            let (top2, _, _) = grid(&mut st);
            let y = top2 + (tile / 3) as f32 * th - st.offset;
            let fy = top2 + (sel / 3) as f32 * th - st.offset;
            assert!(fy >= -0.01 && fy + th <= area + 0.01, "tiles from {from}: the focus at {fy} below the top, out of {area}");
            assert!(ids == ((y - y0).abs() < 0.01), "tiles from {from}, ids {ids}: row {k} at {y} below the top ({y0} before)");
        }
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

    // The calculator, laid out at the bottom: its sum, its result and five
    // rows of keys, "=" focused. On bar-qwerty's screen, 240 high, the sum
    // was scrolled off above the keys; now the keys are shorter and the
    // whole page fits. On the communicator's, 220 high, the keys stop at
    // KEY_MIN and the sum shows still, at most its blank top under the
    // title bar. A click finds the key where it is drawn, and the layout
    // gives the Shell the grid as high as drawn (it divides it by the rows).
    // On bar-t9's 320, where all but 4 pixels of the sum's blank top fit,
    // nothing changes.
    #[test]
    fn a_page_laid_out_at_the_bottom_keeps_what_is_above_its_keys() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let keys = ["7", "8", "9", "÷", "4", "5", "6", "×", "1", "2", "3", "−", "C", "0", ".", "+", "(", ")", "←", "="];
        let tiles: Vec<serde_json::Value> = keys.iter().map(|k| serde_json::json!({"title": k})).collect();
        let f: Frame = serde_json::from_value(serde_json::json!({"screen": "calc", "title": "Calculator", "layout": "bottom", "focus": 2, "body": [
            {"kind": "text", "text": "12+30", "style": "display"},
            {"kind": "text", "text": "= 42", "style": "accent"},
            {"kind": "grid", "columns": 4, "sel": 19, "focused": true, "tiles": tiles}]}))
        .unwrap();
        let top = STATUS_H + TITLE_H;
        for (name, (pw, ph, s)) in [("bar-qwerty", (640, 480, 2.0)), ("communicator", (800, 352, 1.6)), ("bar-t9", (480, 640, 2.0))] {
            let mut cv = Canvas::new(pw, ph, s, fonts);
            let mut st = State::default();
            draw(&mut cv, &f, &mut st);
            let (sum, grid, soft) = (st.drawn.nodes[0], st.drawn.nodes[2], cv.h - SOFT_H);
            let tall = tile_height(&f.body[2].tiles, (cv.w - 2.0 * PAD) / 4.0);
            let th = grid.1 / 5.0;
            assert!(grid.0 + grid.1 <= soft - GAP + 0.5, "{name}: the keys end at {}, the soft keys start at {soft}", grid.0 + grid.1);
            match name {
                "bar-t9" => {
                    assert!((th - tall).abs() < 1e-3, "{name}: keys {th} high, {tall} as wide as they are");
                    continue;
                }
                "bar-qwerty" => {
                    assert!(sum.0 >= top && sum.0 + sum.1 <= soft, "{name}: the sum at {} to {}, the body {top} to {soft}", sum.0, sum.0 + sum.1);
                    assert!(th > KEY_MIN && th < tall, "{name}: keys {th} high, {tall} as wide as they are");
                }
                _ => {
                    assert!(sum.0 >= top - sum.1 / 8.0, "{name}: the sum at {}, more than its blank top under the title bar ending at {top}", sum.0);
                    assert!((th - KEY_MIN).abs() < 1e-3, "{name}: keys {th} high, not as short as they get");
                }
            }
            let x = |col: f32| PAD + (cv.w - 2.0 * PAD) / 4.0 * (col + 0.5);
            assert_eq!(click(&st, x(3.0), grid.0 + 4.5 * th), Click::Node("calc".into(), 2, 19), "{name}: a click on =");
            assert_eq!(click(&st, x(0.0), grid.0 + 0.5 * th), Click::Node("calc".into(), 2, 0), "{name}: a click on 7");
            let l = take_layout(&mut st).unwrap();
            assert_eq!(l["nodes"][2]["h"].as_f64(), Some(grid.1 as f64), "{name}: the grid in the layout");
        }
    }

    /// A page with a line of text and a field (its id q), field's members
    /// over the field's, extra's over the page's; the field has the focus
    /// unless field says it has not.
    fn field_frame(field: serde_json::Value, extra: serde_json::Value) -> Frame {
        let mut input = serde_json::json!({"kind": "input", "id": "q", "focused": true});
        crate::frame::merge(&mut input, &field);
        let focus = if input["focused"] == true { 1 } else { 0 };
        let mut v = serde_json::json!({"screen": "a/form", "title": "Form", "focus": focus, "body": [{"kind": "text", "text": "To"}, input]});
        crate::frame::merge(&mut v, &extra);
        serde_json::from_value(v).unwrap()
    }

    // The focused field's characters in the layout (the Shell puts the
    // caret under a finger by them, report 018): from the first shown,
    // each boundary where the text is drawn, in Latin and in Chinese, in
    // the regular and the bold face, at scale 1 and at the 6T's 4.5. None
    // for a field without the focus, nor while a word is composed.
    #[test]
    fn a_focused_fields_characters_are_laid_out_where_drawn() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let chars = |cv: &mut Canvas, f: &Frame| {
            let mut st = State::default();
            layout(cv, f, &mut st);
            take_layout(&mut st).unwrap()["nodes"][1]["chars"].clone()
        };
        for (value, bold, s) in [("Kario keeps it", false, 1.0), ("Kario keeps it", true, 1.0), ("\u{4f60}\u{597d}\u{ff0c}\u{4e16}\u{754c}", false, 1.0), ("Kario \u{4f60}\u{597d}", false, 4.5)] {
            let mut cv = Canvas::new((240.0 * s) as u32, (320.0 * s) as u32, s, fonts);
            let c = chars(&mut cv, &field_frame(serde_json::json!({"value": value, "caret_back": 2}), serde_json::json!({"bold": bold})));
            let xs: Vec<f64> = c["x"].as_array().map(|a| a.iter().filter_map(serde_json::Value::as_f64).collect()).unwrap_or_default();
            let rs: Vec<char> = value.chars().collect();
            assert!(c["from"] == 0 && xs.len() == rs.len() + 1, "{value} (bold {bold}, scale {s}): {c}");
            for (k, x) in xs.iter().enumerate() {
                let want = PAD + 7.0 + cv.measure(Face::Sans, BODY, &rs[..k].iter().collect::<String>());
                assert!((x - f64::from(want)).abs() < 0.02, "{value} (bold {bold}, scale {s}): boundary {k} at {x}, drawn at {want}");
            }
        }
        crate::canvas::set_bold(false);
        let mut cv = Canvas::new(240, 320, 1.0, fonts);
        assert!(chars(&mut cv, &field_frame(serde_json::json!({"value": "abc", "focused": false}), serde_json::json!({}))).is_null(), "a field without the focus");
        assert!(chars(&mut cv, &field_frame(serde_json::json!({"value": "abc", "preedit": "ni"}), serde_json::json!({}))).is_null(), "a word composed");
        let empty = chars(&mut cv, &field_frame(serde_json::json!({"placeholder": "Search"}), serde_json::json!({})));
        assert_eq!(empty, serde_json::json!({"from": 0, "x": [f64::from(PAD + 7.0)]}), "an empty field");
    }

    // The text cursor sits in the gap between the characters either side
    // of it, centred on their boundary as drawn, and covers neither
    // (report 018: drawn a pixel into the next one and 1.2 wide, it hid
    // part of it on the 6T). At scale 2 and at the 6T's 4.5.
    #[test]
    fn the_caret_covers_neither_character_beside_it() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        for s in [2.0, 4.5] {
            let shot = |focused: bool| {
                let mut cv = Canvas::new((240.0 * s) as u32, (320.0 * s) as u32, s, fonts);
                let mut st = State::default();
                draw(&mut cv, &field_frame(serde_json::json!({"value": "nnnnnn", "caret_back": 3, "focused": focused}), serde_json::json!({})), &mut st);
                (cv, st)
            };
            let ((on, st), (off, _)) = (shot(true), shot(false));
            let at = PAD + 7.0 + on.measure(Face::Sans, BODY, "nnn");
            let (y, _) = st.drawn.nodes[1];
            let rows = ((y + 6.0) * s).ceil() as u32..((y + 20.0) * s).floor() as u32;
            let inside = ((PAD + 3.0) * s) as u32..((on.w - PAD - 3.0) * s) as u32;
            let cols: Vec<u32> = inside.filter(|&px| rows.clone().any(|py| on.pm.pixel(px, py) != off.pm.pixel(px, py))).collect();
            let wide = (CARET_W * s).round().max(1.0) as usize;
            assert!(!cols.is_empty() && cols.len() <= wide && cols[cols.len() - 1] - cols[0] < wide as u32, "scale {s}: the caret in panel columns {cols:?}");
            let mid = (cols[0] + cols[cols.len() - 1] + 1) as f32 / 2.0 / s;
            assert!((mid - at).abs() <= 0.5 / s + 0.01, "scale {s}: the caret centred at {mid}, the boundary at {at}");
            let card = pal().card;
            for &px in &cols {
                for py in rows.clone() {
                    let p = off.pm.pixel(px, py).unwrap();
                    let d = [(p.red(), card.0), (p.green(), card.1), (p.blue(), card.2)].iter().map(|&(a, b)| a.abs_diff(b)).max().unwrap();
                    assert!(d < 64, "scale {s}: under the caret at ({px}, {py}) a character's pixel {p:?}");
                }
            }
        }
    }

    // A field longer than its box stays scrolled where it was while the
    // caret shows in it, drawn and laid out alike: the caret moved within
    // it moves no text (the same layout); out on the left the text scrolls
    // to it; back at the end the end shows as before. Laid out afresh the
    // caret ends the text shown, as it always did.
    #[test]
    fn a_long_field_keeps_its_scroll_while_the_caret_shows() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let value = "abcdefghij".repeat(6);
        let shot = |st: &mut State, back: usize| {
            let mut cv = Canvas::new(240, 320, 1.0, fonts);
            draw(&mut cv, &field_frame(serde_json::json!({"value": value, "caret_back": back}), serde_json::json!({})), st);
            (cv.pm, take_layout(st).map(|l| l["nodes"][1]["chars"].clone()))
        };
        let from = |c: &serde_json::Value| c["from"].as_u64().unwrap_or(0) as usize;
        let mut st = State::default();
        let end = shot(&mut st, 0).1.expect("laid out");
        let shown = end["x"].as_array().map_or(0, Vec::len).saturating_sub(1);
        assert!(from(&end) > 0 && from(&end) + shown == 60, "the end shows: {end}");
        let (kept, same) = shot(&mut st, 10);
        assert_eq!(same, None, "the caret moved within the box: the same layout");
        let (fresh, afresh) = shot(&mut State::default(), 10);
        assert!(from(&afresh.unwrap()) < from(&end), "laid out afresh the caret ends the text shown");
        assert!(kept != fresh, "drawn where the text was kept");
        let left = shot(&mut st, 60 - (from(&end) - 1)).1.expect("scrolled: a new layout");
        assert_eq!(from(&left), from(&end) - 1, "the caret out on the left: {left}");
        assert_eq!(shot(&mut st, 0).1, Some(end), "back at the end");
    }

    /// Field value drawn focused on a w x h panel at s, its caret at its
    /// end, which shows: the field scrolled, the caret drawn in the box
    /// (all the focus changes there) where the layout given the Shell ends
    /// the text. The first character shown, each boundary from there in
    /// the layout, and the panel.
    fn caret_at_end(fonts: &'static crate::canvas::Fonts, (w, h, s): (u32, u32, f32), value: &str) -> (usize, Vec<f64>, Pixmap) {
        let shot = |focused: bool| {
            let mut cv = Canvas::new(w, h, s, fonts);
            let mut st = State::default();
            draw(&mut cv, &field_frame(serde_json::json!({"value": value, "focused": focused}), serde_json::json!({})), &mut st);
            (cv, st)
        };
        let ((on, mut st), (off, _)) = (shot(true), shot(false));
        let chars = take_layout(&mut st).expect("laid out")["nodes"][1]["chars"].clone();
        let from = chars["from"].as_u64().unwrap_or(0) as usize;
        let xs: Vec<f64> = chars["x"].as_array().map(|a| a.iter().filter_map(serde_json::Value::as_f64).collect()).unwrap_or_default();
        let at = format!("{value:?} on {w}x{h} at {s}");
        assert!(from > 0 && from + xs.len().saturating_sub(1) == value.chars().count(), "{at}: not scrolled to its end: {chars}");
        let (y, _) = st.drawn.nodes[1];
        let rows = ((y + 6.0) * s).ceil() as u32..((y + 20.0) * s).floor() as u32;
        let inside = ((PAD + 3.0) * s) as u32..((on.w - PAD - 3.0) * s) as u32;
        let cols: Vec<u32> = inside.filter(|&px| rows.clone().any(|py| on.pm.pixel(px, py) != off.pm.pixel(px, py))).collect();
        let wide = (CARET_W * s).round().max(1.0) as u32;
        assert!(!cols.is_empty() && cols[cols.len() - 1] - cols[0] < wide, "{at}: the caret in the box's panel columns {cols:?}");
        let (mid, end) = ((cols[0] + cols[cols.len() - 1] + 1) as f32 / 2.0 / s, xs[xs.len() - 1] as f32);
        assert!((mid - end).abs() <= 0.5 / s + 0.01, "{at}: the caret drawn at {mid}, the text's end laid out at {end}");
        (from, xs, on.pm)
    }

    // A text with tabs and line breaks pasted into a field narrower than
    // it, the caret at its end (the text renderer's
    // TestFieldCaretStaysInViewPastLineBreaks): the field scrolls by what
    // it draws, each tab and line break a space and CR nothing, so the
    // caret shows, where the layout ends the text, and the field is drawn
    // as the same text on one line is. On every product's panel.
    #[test]
    fn a_pasted_fields_tabs_and_line_breaks_scroll_it_as_drawn() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let value = "Lunch\tat noon\nthen\ta walk by the lake\u{2028}with Ann and Bo\r\ncoffee after\u{2029}at four\u{b}or five,\u{c}bring\u{85}a cake\tand tea\nfor\teveryone at the table";
        let line = "Lunch at noon then a walk by the lake with Ann and Bo coffee after at four or five, bring a cake and tea for everyone at the table";
        for form in FORMS {
            let (_, _, pasted) = caret_at_end(fonts, form, value);
            assert!(pasted == caret_at_end(fonts, form, line).2, "{form:?}: drawn otherwise than on one line");
        }
    }

    // A field's emoji asked for with U+FE0F, which the text fonts draw
    // narrower, scroll it and are laid out as wide as drawn: as the emoji
    // font has them. Before, each character was measured alone, as text:
    // the field scrolled too little, its caret drawn past where its layout
    // ended the text, out of the box. On every product's panel.
    #[test]
    fn a_fields_emoji_scroll_it_as_wide_as_drawn() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let cv = Canvas::new(240, 320, 1.0, fonts);
        let value = format!("Love {}\u{fe0f} ", narrowest_as_text(&cv)).repeat(20);
        let rs: Vec<char> = value.chars().collect();
        for form in FORMS {
            let (from, xs, _) = caret_at_end(fonts, form, &value);
            for (k, x) in xs.iter().enumerate().filter(|&(k, _)| rs.get(from + k) != Some(&'\u{fe0f}')) {
                let want = PAD + 7.0 + cv.measure(Face::Sans, BODY, &rs[from..from + k].iter().collect::<String>());
                assert!((x - f64::from(want)).abs() < 0.02, "{form:?}: boundary {} at {x}, drawn at {want}", from + k);
            }
        }
    }

    /// Of the hearts and marks the emoji font draws asked for with U+FE0F,
    /// the one the text fonts draw narrowest beside it.
    fn narrowest_as_text(cv: &Canvas) -> char {
        let narrower = |ch: char| cv.measure(Face::Sans, BODY, &format!("{ch}\u{fe0f}")) - cv.measure(Face::Sans, BODY, &ch.to_string());
        ['\u{2764}', '\u{2665}', '\u{a9}', '\u{2122}'].into_iter().max_by(|a, b| narrower(*a).total_cmp(&narrower(*b))).filter(|&ch| narrower(ch) > 0.1).expect("a heart or a mark the text fonts draw narrower than the emoji font")
    }

    /// The field field_frame makes of field, drawn on a w x h panel at s
    /// and recorded: the layout given the Shell, the field's box (its x
    /// and width) and its selection's highlight (x and width) if drawn.
    fn highlighted(fonts: &'static crate::canvas::Fonts, (w, h, s): (u32, u32, f32), field: serde_json::Value) -> (serde_json::Value, (f32, f32), Option<(f32, f32)>) {
        use crate::canvas::Op;
        let mut cv = Canvas::recording(w, h, s, fonts);
        let mut st = State::default();
        draw(&mut cv, &field_frame(field, serde_json::json!({})), &mut st);
        let mut ops = Vec::new();
        for r in cv.take() {
            match r.op {
                Op::Body(b) => ops.extend(b.list.iter().map(|o| o.op.clone())),
                op => ops.push(op),
            }
        }
        let lit = ops.iter().find_map(|o| match o {
            Op::Round { x, w, c, a, .. } if *c == pal().accent && *a == 0.4 => Some((*x, *w)),
            _ => None,
        });
        (take_layout(&mut st).expect("laid out"), (PAD, cv.w - 2.0 * PAD), lit)
    }

    // A selection in a field with emoji asked for with U+FE0F, which the
    // text fonts draw narrower, is highlighted from and to where the
    // layout has its characters, as they are drawn: also from or to
    // between a character and its U+FE0F, and with the caret there (the
    // character drawn as text, the selector after the caret); the
    // selector alone, as wide as nothing, is not. Before, the highlight
    // measured the text before it and its own as runs apart: a fraction
    // of an emoji off. On every product's panel.
    #[test]
    fn a_fields_selection_over_emoji_is_highlighted_where_drawn() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let value = format!("Love {}\u{fe0f} ", narrowest_as_text(&Canvas::new(240, 320, 1.0, fonts))).repeat(2);
        let n = value.chars().count();
        let ends = [0, 2, 5, 6, 7, 8, 13, 14, 15, n];
        for form in FORMS {
            for caret in [n, 6, 14] {
                for (i, &a) in ends.iter().enumerate() {
                    for &b in &ends[i + 1..] {
                        let at = format!("{form:?}, caret {caret}, [{a}, {b}) selected");
                        let (l, _, lit) = highlighted(fonts, form, serde_json::json!({"value": value, "caret_back": n - caret, "selection": [a, b]}));
                        let chars = &l["nodes"][1]["chars"];
                        assert_eq!(chars["from"], 0, "{at}: scrolled");
                        let place = |k: usize| chars["x"][k].as_f64().unwrap_or_else(|| panic!("{at}: no boundary {k} laid out: {chars}"));
                        let Some((x, w)) = lit else {
                            assert!((place(b) - place(a)).abs() < 0.02, "{at}: no highlight, its characters laid out from {} to {}", place(a), place(b));
                            continue;
                        };
                        let (x0, x1) = (f64::from(x), f64::from(x + w));
                        assert!((x0 - place(a)).abs() < 0.02 && (x1 - place(b)).abs() < 0.02, "{at}: highlighted from {x0} to {x1}, its characters laid out from {} to {}", place(a), place(b));
                    }
                }
            }
        }
    }

    // Without U+FE0E or U+FE0F in a field, its selection is highlighted
    // to the bit as when the highlight measured the text before it and its
    // own as runs: Latin, Chinese, an emoji by default and a heart as
    // text, a password's dots, a long value scrolled, selections across
    // the caret and past the box. On every product's panel.
    #[test]
    fn a_fields_selection_without_selectors_is_highlighted_as_by_runs() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let long = "abcdefghij".repeat(6);
        let cases = [
            ("Kario keeps it", false, 0, [0, 5]),
            ("Kario keeps it", false, 5, [3, 12]),
            ("Kario keeps it", false, 5, [9, 14]),
            ("\u{4f60}\u{597d}\u{ff0c}\u{4e16}\u{754c}", false, 2, [1, 4]),
            ("Hi \u{1f600} and \u{2764} ok", false, 4, [2, 11]),
            ("hunter2", true, 3, [1, 6]),
            (long.as_str(), false, 0, [10, 58]),
            (long.as_str(), false, 30, [0, 60]),
        ];
        for form in FORMS {
            let cv = Canvas::new(1, 1, form.2, fonts);
            for (value, secret, back, sel) in cases {
                let at = format!("{value:?} on {form:?}, {back} back, {sel:?} selected");
                let (l, (x, w), lit) = highlighted(fonts, form, serde_json::json!({"value": value, "secret": secret, "caret_back": back, "selection": sel}));
                let start = l["nodes"][1]["chars"]["from"].as_u64().unwrap_or_else(|| panic!("{at}: not laid out")) as usize;
                let rs: Vec<char> = if secret { vec!['\u{2022}'; value.chars().count()] } else { value.chars().collect() };
                let part = |a: usize, b: usize| rs[a.min(b)..b].iter().collect::<String>();
                let (a, b) = (sel[0].clamp(start, rs.len()), sel[1].clamp(start, rs.len()));
                let sx = x + 7.0 + cv.measure(Face::Sans, BODY, &part(start, a));
                let sw = cv.measure(Face::Sans, BODY, &part(a, b)).min(x + w - 5.0 - sx);
                let (hx, hw) = lit.unwrap_or_else(|| panic!("{at}: no highlight"));
                assert_eq!((hx.to_bits(), hw.to_bits()), (sx.to_bits(), sw.to_bits()), "{at}: highlighted at {hx}, {hw} wide; by runs at {sx}, {sw} wide");
            }
        }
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
    // drawing it with its own word did, where all of the highlighted
    // candidate fits from the first; › after them where more are cut off.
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
                    cv.text(Face::Bold, BODY, cv.w - 10.0, y + 2.5, "›", pal().dim);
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
        for (sel, active, numbered) in [(0, true, true), (3, true, true), (4, true, false), (1, false, true)] {
            let row = ImeRow { items: items.clone(), sel, active, numbered, more: false };
            let mut a = Canvas::new(480, 640, 2.0, fonts);
            ime_row(&mut a, &row, 280.0, &mut None, 0, None);
            let mut b = Canvas::new(480, 640, 2.0, fonts);
            old(&mut b, &row, 280.0);
            assert!(a.pm == b.pm, "sel {sel}, active {active}: another picture");
        }
    }

    /// Five words of four characters (bank of China, the Chinese people,
    /// the Chinese nation, People's Daily, Peking University), of which
    /// three fit on the 9-key phone's candidate bar numbered.
    const FOUR_CHARACTER_WORDS: [&str; 5] = [
        "\u{4e2d}\u{56fd}\u{94f6}\u{884c}",
        "\u{4e2d}\u{56fd}\u{4eba}\u{6c11}",
        "\u{4e2d}\u{534e}\u{6c11}\u{65cf}",
        "\u{4eba}\u{6c11}\u{65e5}\u{62a5}",
        "\u{5317}\u{4eac}\u{5927}\u{5b66}",
    ];

    // The highlighted candidate is always on the bar, Nokia's way: on the
    // 9-key phone's 240 pixels, and Large text's 200 (which zooms the bar
    // too), each of the five words highlighted is drawn wholly inside it,
    // the highlight as wide as its cell. The bar dropped the cells that
    // did not fit, the highlight with them.
    #[test]
    fn the_highlighted_candidate_is_drawn_on_the_bar() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let items: Vec<String> = FOUR_CHARACTER_WORDS.iter().map(|s| s.to_string()).collect();
        let accent = pal().accent;
        let y = 200.0;
        for scale in [2.0, 2.0 * 1.2] {
            for sel in 0..5 {
                let mut cv = Canvas::new(480, 640, scale, fonts);
                let row = ImeRow { items: items.clone(), sel, active: true, numbered: true, more: false };
                ime_row(&mut cv, &row, y, &mut None, 0, None);
                let rows = ((y + 2.0) * scale) as u32..((y + IME_H - 2.0) * scale) as u32;
                let lit: Vec<u32> = (0..cv.pm.width())
                    .filter(|&px| rows.clone().any(|py| cv.pm.pixel(px, py).is_some_and(|c| (c.red(), c.green(), c.blue()) == (accent.0, accent.1, accent.2))))
                    .collect();
                let (Some(&l), Some(&r)) = (lit.first(), lit.last()) else { panic!("{} wide, sel {sel}: no highlight on the bar", cv.w) };
                let (l, r) = (l as f32 / scale, (r + 1) as f32 / scale);
                assert!(l >= PAD - 0.5 && r <= cv.w - 12.0 + 0.5, "{} wide, sel {sel}: the highlight from {l} to {r} is not wholly on the bar", cv.w);
                let cell = cv.measure(Face::Sans, BODY, &format!("{} {}", sel + 1, FOUR_CHARACTER_WORDS[sel as usize])) + 8.0;
                assert!((r - l - cell).abs() < 1.5, "{} wide, sel {sel}: the highlight is {} wide, the candidate's cell {cell}", cv.w, r - l);
            }
        }
    }

    // Which candidates the bar shows: all that fit from the first while
    // the highlighted one is among them; past them, from the first after
    // which it fits, the mark ‹ before them, and › after them where more
    // are cut off there; a word wider than the bar alone, cut. An inactive
    // row keeps its selected one on the bar too (the reading * chose). A
    // touch on a cell says its item, one on the mark none.
    #[test]
    fn the_bar_shows_the_candidates_around_the_highlighted_one() {
        let ws = [61.0; 5];
        let spans: Vec<_> = (0..5).map(|s| ime_span(&ws, Some(s), 240.0)).collect();
        assert_eq!(spans, [(0, 3), (0, 3), (0, 3), (1, 4), (2, 5)]);
        assert_eq!(ime_span(&ws, None, 240.0), (0, 3));
        assert_eq!(ime_span(&ws, Some(4), 200.0), (3, 5), "Large text's bar");
        assert_eq!(ime_span(&[300.0, 20.0], Some(0), 240.0), (0, 1), "a word wider than the bar");
        assert_eq!(ime_span(&[20.0, 300.0, 20.0], Some(1), 240.0), (1, 2), "a word wider than the bar after one that fits");
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let frame = |sel: i32, active: bool| -> Frame {
            serde_json::from_value(serde_json::json!({
                "screen": "app/compose", "body": [{"kind": "input", "focused": true}],
                "ime": [{"items": FOUR_CHARACTER_WORDS, "sel": sel, "active": active, "numbered": true}],
            }))
            .unwrap()
        };
        let mut cv = Canvas::new(480, 640, 2.0, fonts);
        let mut st = State::default();
        draw(&mut cv, &frame(4, true), &mut st);
        let top = st.drawn.bottom;
        let card = pal().card;
        let inked = |cv: &Canvas, x0: f32, x1: f32| {
            let rows = (top * cv.s).ceil() as u32 + 1..((top + IME_H) * cv.s).floor() as u32 - 1;
            ((x0 * cv.s) as u32..(x1 * cv.s) as u32).any(|px| rows.clone().any(|py| cv.pm.pixel(px, py).is_some_and(|c| (c.red(), c.green(), c.blue()) != (card.0, card.1, card.2))))
        };
        let cells = st.drawn.ime[0].clone();
        assert_eq!(cells.iter().map(|c| c.2).collect::<Vec<_>>(), [2, 3, 4], "the fifth highlighted");
        assert_eq!(cells[0].0, IME_CUT);
        assert!(inked(&cv, 0.0, IME_CUT) && !inked(&cv, cv.w - 11.0, cv.w), "the fifth highlighted: ‹ and no ›");
        let y = top + IME_H / 2.0;
        for &(x, w, k) in &cells {
            assert_eq!(hit(&st, x + w / 2.0, y), Hit::Ime(0, Some(k)));
        }
        assert_eq!(hit(&st, 8.0, y), Hit::Ime(0, None), "on the mark");
        draw(&mut cv, &frame(0, true), &mut st);
        assert_eq!(st.drawn.ime[0].iter().map(|c| c.2).collect::<Vec<_>>(), [0, 1, 2], "the first highlighted");
        assert!(!inked(&cv, 0.0, PAD - 0.5) && inked(&cv, cv.w - 11.0, cv.w), "the first highlighted: › and no ‹");
        draw(&mut cv, &frame(4, false), &mut st);
        assert_eq!(st.drawn.ime[0].iter().map(|c| c.2).collect::<Vec<_>>(), [2, 3, 4], "the fifth selected on an inactive row");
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

    // A frame's middle is in the warning colour where the time has not
    // been set since boot, as for the microphone; a developer option
    // keeping the phone awake is in the plain one.
    #[test]
    fn the_status_bar_warns_that_the_time_is_not_set() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        for (w, h, k) in FORMS {
            for (mid, kind, warns) in [("\u{25cf} Time not set", "clock", true), ("\u{25cf} Microphone", "mic", true), ("\u{25cf} Awake for the computer", "awake", false)] {
                let f: Frame = serde_json::from_value(serde_json::json!({"status": {"time": "12:34", "mid": mid, "mid_kind": kind, "signal": 3, "battery": 80}, "title": "T"})).unwrap();
                let mut cv = Canvas::new(w, h, k, fonts);
                draw(&mut cv, &f, &mut State::default());
                let lay = status_layout(&cv, &f.status);
                let mut reference = Canvas::new(w, h, k, fonts);
                reference.rect(0.0, 0.0, reference.w, STATUS_H, pal().bar);
                reference.text(Face::Bold, CAPTION, lay.mid_x, 2.0, &lay.mid, if warns { pal().warn } else { pal().fg });
                let (x0, x1) = (lay.mid_x, lay.mid_x + cv.measure(Face::Bold, CAPTION, &lay.mid));
                let colour = if warns { "warning" } else { "plain" };
                assert!(bar_cols(&cv, x0, x1) == bar_cols(&reference, x0, x1), "{w}x{h}: {kind} is not drawn in the {colour} colour");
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

    // The Shell's words for a call (shell/locale: being set up, being hung
    // up, connected, on hold) show whole in the middle of the bar on every
    // form, the 12-key bar's 240 points included, in each language offered:
    // beside the usual marks (4G, signal, 82%), which all stay, and with
    // every mark on, which give way for them.
    #[test]
    fn the_call_words_fit_the_status_bar() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let root = std::path::Path::new(env!("CARGO_MANIFEST_DIR")).parent().unwrap();
        let usual = |mid: &str| Status { time: "12:34".into(), mid: mid.into(), mid_kind: "call".into(), net: "4G".into(), signal: 3, battery: 82, percent: true, ..Default::default() };
        let mut cut = Vec::new();
        for lang in ["en", "zh-Hans", "zh-Hant", "es"] {
            let catalog: serde_json::Value = match lang {
                "en" => serde_json::Value::Null,
                _ => serde_json::from_slice(&std::fs::read(root.join(format!("shell/locale/{lang}.json"))).unwrap()).unwrap(),
            };
            crate::canvas::set_han(Han::of(lang));
            for msg in ["\u{25cf} Calling\u{2026}", "\u{25cf} Hanging up\u{2026}", "\u{25cf} Call %s", "\u{25cf} On hold %s"] {
                let text = match lang {
                    "en" => msg,
                    _ => catalog[msg].as_str().unwrap_or_else(|| panic!("shell/locale/{lang}.json has no {msg:?}")),
                }
                .replace("%s", "01:23");
                for form in FORMS {
                    let cv = Canvas::new(form.0, form.1, form.2, fonts);
                    let (usual_bar, full_bar) = (status_layout(&cv, &usual(&text)), status_layout(&cv, &crowded(&text, "call")));
                    if usual_bar.mid != text || usual_bar.shown != [Mark::Percent] || full_bar.mid != text {
                        cut.push(format!("{form:?} {lang}: {text:?} shows as {:?} beside {:?}, as {:?} with every mark on", usual_bar.mid, usual_bar.shown, full_bar.mid));
                    }
                }
            }
        }
        crate::canvas::set_han(Han::default());
        assert!(cut.is_empty(), "the call words on the status bar:\n{}", cut.join("\n"));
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

    // The data partition low or full: a memory card in the warning or the
    // danger colour that does not give way, on the 12-key bar with a call
    // too; a state not known draws nothing.
    #[test]
    fn the_storage_mark_stays_in_its_colour() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let bar = |storage: &str| {
            let mut cv = Canvas::new(480, 640, 2.0, fonts);
            status(&mut cv, &Status { time: "12:34".into(), net: "4G".into(), signal: 3, battery: 80, storage: storage.into(), ..Default::default() }, 1.0);
            cv.pm
        };
        let none = bar("");
        assert!(bar("later") == none, "a state not known is drawn");
        for (storage, c) in [("low", pal().warn), ("full", pal().danger)] {
            let got = bar(storage);
            let lit = got.pixels().iter().filter(|p| (p.red(), p.green(), p.blue()) == (c.0, c.1, c.2)).count();
            assert!(lit > 20, "{storage}: {lit} pixels of its colour");
        }
        let call = "\u{25cf} Call 01:23";
        let crowded_bar = |storage: &str| {
            let mut cv = Canvas::new(480, 640, 2.0, fonts);
            status(&mut cv, &Status { storage: storage.into(), ..crowded(call, "call") }, 1.0);
            cv.pm
        };
        assert!(crowded_bar("full") != crowded_bar(""), "the card gave way");
    }

    // The torch lit: a torch in the warning colour that does not give way,
    // on the 12-key bar with a call too.
    #[test]
    fn the_torch_mark_stays() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let bar = |torch: bool| {
            let mut cv = Canvas::new(480, 640, 2.0, fonts);
            status(&mut cv, &Status { time: "12:34".into(), net: "4G".into(), signal: 3, battery: 80, torch, ..Default::default() }, 1.0);
            cv.pm
        };
        let c = pal().warn;
        let lit = |pm: &Pixmap| pm.pixels().iter().filter(|p| (p.red(), p.green(), p.blue()) == (c.0, c.1, c.2)).count();
        assert_eq!(lit(&bar(false)), 0, "the warning colour without the torch");
        assert!(lit(&bar(true)) > 20, "{} pixels of the warning colour", lit(&bar(true)));
        let call = "\u{25cf} Call 01:23";
        let crowded_bar = |torch: bool| {
            let mut cv = Canvas::new(480, 640, 2.0, fonts);
            status(&mut cv, &Status { torch, ..crowded(call, "call") }, 1.0);
            cv.pm
        };
        assert!(crowded_bar(true) != crowded_bar(false), "the torch gave way");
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

    // A battery that has not answered yet (`battery_unknown`, a QCM6490's
    // ADSP still starting): its outline alone, dim as Wi-Fi joining, with no
    // fill whatever `battery` says and no percentage beside it; told from a
    // known empty battery with the percentage off too, and nothing but the
    // battery differs. The battery saver keeps its colour.
    #[test]
    fn a_battery_not_known_yet_is_a_dim_outline() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let bar = |battery: i32, percent: bool, unknown: bool, saver: bool| {
            let s = serde_json::json!({"time": "12:34", "net": "4G", "signal": 3, "battery": battery, "percent": percent, "battery_unknown": unknown, "saver": saver});
            let f: Frame = serde_json::from_value(serde_json::json!({"status": s, "title": "T"})).unwrap();
            let mut cv = Canvas::new(480, 640, 2.0, fonts);
            draw(&mut cv, &f, &mut State::default());
            cv
        };
        let unknown = bar(50, true, true, false);
        let (x, s) = (unknown.w - PAD - 16.0, unknown.s);
        // The colours in a box of the bar (logical pixels).
        let colours = |cv: &Canvas, (x0, y0, x1, y1): (f32, f32, f32, f32)| -> Vec<(u8, u8, u8)> {
            let rows = (y0 * s) as u32..(y1 * s) as u32;
            rows.flat_map(|py| ((x0 * s) as u32..(x1 * s) as u32).map(move |px| (px, py)))
                .map(|(px, py)| cv.pm.pixel(px, py).map_or((0, 0, 0), |p| (p.red(), p.green(), p.blue())))
                .collect()
        };
        let count = |v: &[(u8, u8, u8)], c: Rgb| v.iter().filter(|&&p| p == (c.0, c.1, c.2)).count();
        let (body, inside) = ((x, 4.0, x + 15.5, 12.0), (x + 2.0, 6.0, x + 12.0, 10.0));
        let outline = colours(&unknown, body);
        let (dim, plain) = (count(&outline, pal().dim), count(&outline, pal().fg));
        assert!(dim > 40 && plain == 0, "the outline: {dim} pixels dim, {plain} plain");
        let bg = pal().bar;
        assert!(colours(&unknown, inside).iter().all(|&p| p == (bg.0, bg.1, bg.2)), "filled to its battery's 50%");
        assert!(unknown.pm == bar(50, false, true, false).pm, "a percentage beside it");
        assert!(unknown.pm == bar(0, true, true, false).pm, "its battery's level shows");
        let (not_known, empty) = (bar(0, false, true, false), bar(0, false, false, false));
        assert!(not_known.pm != empty.pm, "drawn as an empty battery");
        let w = empty.pm.width();
        for (i, (a, b)) in not_known.pm.pixels().iter().zip(empty.pm.pixels()).enumerate() {
            let (px, py) = (i as u32 % w, i as u32 / w);
            assert!(a == b || (px as f32 >= (x - 1.0) * s && (py as f32) < STATUS_H * s), "({px}, {py}) changed, outside the battery");
        }
        let warn = count(&colours(&bar(0, true, true, true), body), pal().warn);
        assert!(warn > 40, "with the battery saver: {warn} pixels of the warning colour");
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

    // A bubble is as wide as its time and state line when that is wider
    // than the message: a short message sent showed "Delivered · 09:58"
    // cut to "Deliv…" at the message's width, and at the communicator's
    // scale its last digits by the rounding of that width.
    #[test]
    fn a_bubbles_state_line_is_not_cut_to_its_message() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let frame = |subtitle: &str| -> Frame {
            serde_json::from_value(serde_json::json!({"screen": "a/chat", "title": "T", "focus": -1, "body": [
                {"kind": "bubble", "title": "OK", "subtitle": subtitle, "out": true}]}))
            .unwrap()
        };
        for (w, h, scale) in [(240, 320, 1.0), (800, 352, 1.6), (480, 640, 2.0)] {
            for line in ["Delivered \u{b7} 09:58", "\u{5df2}\u{9001}\u{8fbe} \u{b7} 00:00"] {
                let mut cv = Canvas::recording(w, h, scale, fonts);
                draw(&mut cv, &frame(line), &mut State::default());
                let mut texts = Vec::new();
                for r in cv.take() {
                    match r.op {
                        crate::canvas::Op::Text { text, .. } => texts.push(text),
                        crate::canvas::Op::Body(b) => texts.extend(b.list.iter().filter_map(|o| if let crate::canvas::Op::Text { text, .. } = &o.op { Some(text.clone()) } else { None })),
                        _ => {}
                    }
                }
                assert!(texts.iter().any(|t| t == line), "at scale {scale}, {line:?} drawn as {texts:?}");
            }
        }
        let meta = "Delivered \u{b7} 09:58";
        let edges = |subtitle: &str| {
            let f = frame(subtitle);
            let mut st = State::default();
            let mut cv = Canvas::new(240, 320, 1.0, fonts);
            draw(&mut cv, &f, &mut st);
            let (top, h) = st.drawn.nodes[0];
            let y = (top + h / 2.0) as u32;
            let b = pal().bub_out;
            let inside: Vec<u32> = (0..240)
                .filter(|&x| {
                    let c = cv.pm.pixel(x, y).unwrap();
                    (c.red(), c.green(), c.blue()) == (b.0, b.1, b.2)
                })
                .collect();
            let width = (inside[inside.len() - 1] - inside[0] + 1) as f32;
            (width, cv.measure(Face::Sans, MICRO, meta))
        };
        let (bare, _) = edges("");
        let (width, meta_w) = edges(meta);
        assert!(width + 2.0 >= meta_w + 14.0, "a bubble {width} wide for a state line {meta_w} wide");
        assert!(width > bare, "the state line widened nothing: {width} and {bare} without it");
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
        let mut st = State {
            drawn: Drawn {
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
            },
            ..State::default()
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
        set_palette("", "", false);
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
            let ((_, y, _, ph), _, _) = overlay(&mut cv, &o, 0.0, None, &mut Vec::new()).expect("a panel");
            assert!(y >= STATUS_H && y + ph <= cv.h - SOFT_H, "{w}x{h}: the panel is {y}..{} of {}", y + ph, cv.h);
        }
    }

    // The bar phones' screens (pixels and scale): the 2.8" bar-t9 SKU's 240
    // logical pixels across, the narrowest, and bar-qwerty's 320.
    const BAR_PHONES: [(&str, u32, u32, f32); 2] = [("bar-t9", 480, 640, 2.0), ("bar-qwerty", 640, 480, 2.0)];

    // The screens with soft keys of the phones made: ref-t9's and ref-flip's
    // inner display are bar-t9's 480x640, ref-qwerty's the same panel turned
    // (bar-qwerty), and the 6T's panel as its SKU draws it, 240 logical
    // pixels across too. The flip's outer display has no soft keys.
    const SOFT_PHONES: [(&str, u32, u32, f32); 3] = [BAR_PHONES[0], BAR_PHONES[1], ("6t", 1080, 2180, 4.5)];

    // What scripts/i18n-check.py finds beside each catalog (--soft-keys,
    // --titles, --rows): each text with how each language offered shows it.
    // One run a flag serves every test reading it (three read --rows); a
    // run that fails serves none: each of them fails on a run of its own.
    fn i18n_report(flag: &str) -> &'static serde_json::Value {
        static REPORTS: std::sync::Mutex<std::collections::BTreeMap<String, &'static std::sync::OnceLock<serde_json::Value>>> = std::sync::Mutex::new(std::collections::BTreeMap::new());
        let report = *REPORTS.lock().unwrap_or_else(|e| e.into_inner()).entry(flag.into()).or_insert_with(|| &*Box::leak(Box::default()));
        report.get_or_init(|| {
            let root = std::path::Path::new(env!("CARGO_MANIFEST_DIR")).parent().unwrap();
            let out = std::process::Command::new("python3").arg(root.join("scripts/i18n-check.py")).arg(flag).arg(root).output().expect("python3");
            assert!(out.status.success(), "i18n-check.py {flag}: {}", String::from_utf8_lossy(&out.stderr));
            serde_json::from_slice(&out.stdout).unwrap()
        })
    }

    // Each of texts (its name, and its text by language) measured on each
    // of phones in each language: "<phone>: <name>: <language> “<text>”
    // shows as “<cut>”" for each one cut.
    fn cut_on_phones<'a>(
        phones: &[(&str, u32, u32, f32)],
        fonts: &'static crate::canvas::Fonts,
        texts: impl Iterator<Item = (String, &'a serde_json::Value)> + Clone,
        shown: impl Fn(&Canvas, &'a serde_json::Value, &'a str) -> std::borrow::Cow<'a, str>,
    ) -> Vec<String> {
        let mut cut = Vec::new();
        for &(phone, w, h, s) in phones {
            let cv = Canvas::new(w, h, s, fonts);
            for (name, t) in texts.clone() {
                for lang in ["en", "zh-Hans", "zh-Hant", "es"] {
                    crate::canvas::set_han(Han::of(lang));
                    let text = t["text"][lang].as_str().unwrap();
                    if let std::borrow::Cow::Owned(s) = shown(&cv, t, text) {
                        cut.push(format!("{phone}: {name}: {lang} “{text}” shows as “{s}”"));
                    }
                }
            }
        }
        crate::canvas::set_han(Han::default());
        cut
    }

    // What a report of scripts/i18n-check.py says it cannot follow against
    // what a test lists: those not listed, and those listed it follows now
    // (or that are gone).
    fn against<'a>(report: &'a serde_json::Value, listed: &[&'a str]) -> (Vec<&'a str>, Vec<&'a str>) {
        let missed: Vec<&str> = report["missed"].as_array().unwrap().iter().map(|m| m.as_str().unwrap()).collect();
        (missed.iter().copied().filter(|m| !listed.contains(m)).collect(), listed.iter().copied().filter(|m| !missed.contains(m)).collect())
    }

    // Soft key labels scripts/i18n-check.py --soft-keys cannot follow to a
    // message, so not measured ("<file>: <expression>"); the sdk's are its
    // helpers' parameters, the calling app's text.
    const NOT_FOLLOWED: &[&str] = &[
        "examples/chat-sample/main.go: peer.name",
        "sdk/choice.go: label(v)",
        "sdk/listwindow.go: label",
        "sdk/sdk.go: label",
    ];

    // Page titles scripts/i18n-check.py --titles cannot follow to a
    // message: data (a contact's name, a photo's), not measured.
    const TITLES_NOT_FOLLOWED: &[&str] = &[
        "apps/browser/read.go: firstOf(page.Title, host(u))",
        "apps/contacts/main.go: c.Name",
        "apps/contacts/main.go: g.Name",
        "apps/gallery/main.go: fmt.Sprintf(\"%s · %d/%d\", p.Title, i+1, len(g.photos))",
        "apps/gallery/main.go: title",
        "apps/messages/main.go: who",
        "apps/miniapp/runtime.go: in.Title",
        "apps/settings/datausage.go: firstOf(ap.Name, id)",
        "apps/settings/licenses.go: e.Files[n].Name",
        "apps/settings/licenses.go: e.Name",
        "apps/settings/location.go: key",
        "apps/settings/main.go: st.Title",
        "apps/settings/main.go: x.Name",
        "apps/settings/reports.go: r.Title",
        "apps/settings/vpn.go: pr.Name",
        "apps/store/main.go: e.Name",
        "examples/chat-sample/shop.go: bot.ShopName",
        "sdk/choice.go: title",
        "shell/guard.go: i18n.ToOneLine(s.Title)",
        "shell/system.go: in.Operator",
        "shell/system.go: n.app.M.Name + \" · \" + a.Label",
    ];

    // Every label a soft key can show (scripts/i18n-check.py --soft-keys
    // finds them beside each catalog: the left, centre and right keys of the
    // apps' pages, the Shell's and the data locked screen's) is shown whole
    // on its key on each of SOFT_PHONES in each language offered;
    // NOT_FOLLOWED lists exactly those the script cannot follow.
    #[test]
    fn every_soft_key_label_fits_the_narrowest_screen() {
        let _heavy = crate::tests::heavy();
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let report = i18n_report("--soft-keys");
        let labels = report["labels"].as_array().unwrap();
        assert!(labels.len() > 100, "{} soft key labels found", labels.len());
        let named = labels.iter().map(|l| (format!("{}: {}", l["where"].as_str().unwrap(), l["msg"].as_str().unwrap()), l));
        let cut = cut_on_phones(&SOFT_PHONES, fonts, named, |cv, l, text| soft_label(cv, l["slot"].as_u64().unwrap() as usize, text).1);
        let (lost, followed) = against(report, NOT_FOLLOWED);
        assert!(
            cut.is_empty() && lost.is_empty() && followed.is_empty(),
            "soft keys on the bar phones:\ncut:\n{}\nnot followed, not in NOT_FOLLOWED:\n{}\nin NOT_FOLLOWED, followed or gone:\n{}",
            cut.join("\n"),
            lost.join("\n"),
            followed.join("\n")
        );
    }

    // Every page title scripts/i18n-check.py --titles finds (the screens'
    // beside each catalog, the system apps' names) is shown whole in the
    // title bar of both bar phones in each language offered, beside the
    // spinner where one turns; TITLES_NOT_FOLLOWED lists exactly those the
    // script cannot follow.
    #[test]
    fn every_title_fits_the_bar_phones() {
        let _heavy = crate::tests::heavy();
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let report = i18n_report("--titles");
        let titles = report["titles"].as_array().unwrap();
        assert!(titles.len() > 200, "{} titles found", titles.len());
        let named = titles.iter().map(|t| (format!("{}: {}", t["where"].as_str().unwrap(), t["msg"].as_str().unwrap()), t));
        let cut = cut_on_phones(&BAR_PHONES, fonts, named, |cv, t, text| title_text(cv, text, t["spin"].as_bool().unwrap()));
        let (lost, followed) = against(report, TITLES_NOT_FOLLOWED);
        assert!(
            cut.is_empty() && lost.is_empty() && followed.is_empty(),
            "titles on the bar phones:\ncut:\n{}\nnot followed, not in TITLES_NOT_FOLLOWED:\n{}\nin TITLES_NOT_FOLLOWED, followed or gone:\n{}",
            cut.join("\n"),
            lost.join("\n"),
            followed.join("\n")
        );
    }

    // Each of rows (scripts/i18n-check.py --rows) on each bar phone in each
    // language offered, checked by check, which says what does not fit:
    // "<phone>: <where>: <msg>: <language>: <what>" for each.
    fn rows_on_bar_phones(fonts: &'static crate::canvas::Fonts, rows: &[serde_json::Value], check: impl Fn(&Canvas, &serde_json::Value, &str) -> Option<String>) -> Vec<String> {
        let mut out = Vec::new();
        for (phone, w, h, s) in BAR_PHONES {
            let cv = Canvas::new(w, h, s, fonts);
            for r in rows {
                for lang in ["en", "zh-Hans", "zh-Hant", "es"] {
                    crate::canvas::set_han(Han::of(lang));
                    if let Some(what) = check(&cv, r, lang) {
                        out.push(format!("{phone}: {}: {}: {lang}: {what}", r["where"].as_str().unwrap(), r["msg"].as_str().unwrap()));
                    }
                }
            }
        }
        crate::canvas::set_han(Han::default());
        out
    }

    // Of the texts a part of a row can be ([{language: text}]), the widest
    // in lang, face and size; "" for none.
    fn widest(cv: &Canvas, texts: &serde_json::Value, lang: &str, face: Face, size: f32) -> String {
        let all = texts.as_array().unwrap().iter().map(|t| t[lang].as_str().unwrap());
        all.max_by(|a, b| cv.measure(face, size, a).total_cmp(&cv.measure(face, size, b))).unwrap_or("").to_string()
    }

    // Every entry an Options menu can list (scripts/i18n-check.py --rows)
    // is shown whole on both bar phones in each language offered: on one
    // line beside its key or wrapped on at most ENTRY_LINES (entry_lines),
    // not cut to one; a group's header within the menu.
    #[test]
    fn every_menu_entry_fits_the_bar_phones() {
        let _heavy = crate::tests::heavy();
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let report = i18n_report("--rows");
        let menus = report["menus"].as_array().unwrap();
        assert!(menus.len() > 300, "{} menu entries found", menus.len());
        let cut = rows_on_bar_phones(fonts, menus, menu_cut);
        assert!(cut.is_empty(), "menus on the bar phones:\n{}", cut.join("\n"));
    }

    fn menu_cut(cv: &Canvas, m: &serde_json::Value, lang: &str) -> Option<String> {
        let (text, w) = (m["text"][lang].as_str().unwrap(), cv.w - 2.0 * PAD);
        if m["header"].as_bool().unwrap() {
            return (cv.measure(Face::Bold, CAPTION, text) > w - 16.0).then(|| format!("the header “{text}” is wider than the menu"));
        }
        let it = crate::frame::MenuItem { text: text.into(), key: m["key"].as_str().unwrap().into(), ..Default::default() };
        let tw = w - 22.0 - entry_key_width(cv, &it);
        (entry_lines(cv, &it, w).len() == 1 && cv.measure(Face::Sans, BODY, text) > tw).then(|| format!("“{text}” shows as “{}”", cv.fit(Face::Sans, BODY, text, tw)))
    }

    // Every list row's title (scripts/i18n-check.py --rows) is shown whole
    // on both bar phones in each language offered, as the row drawn without
    // the focus has it beside what ends the row (item_room), the widest its
    // trailing text and badge can be: on its line, or wrapped on at most
    // ITEM_TITLE_LINES where the row wraps. A trailing text or a badge the
    // script cannot follow (data) is measured as absent.
    #[test]
    fn every_list_row_title_fits_the_bar_phones() {
        let _heavy = crate::tests::heavy();
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let report = i18n_report("--rows");
        let items = report["items"].as_array().unwrap();
        assert!(items.len() > 300, "{} list rows found", items.len());
        let cut = rows_on_bar_phones(fonts, items, item_cut);
        assert!(cut.is_empty(), "list rows on the bar phones:\n{}", cut.join("\n"));
    }

    fn item_cut(cv: &Canvas, r: &serde_json::Value, lang: &str) -> Option<String> {
        let text = r["text"][lang].as_str().unwrap();
        let n = Node {
            kind: "item".into(),
            title: text.into(),
            icon: if r["icon"].as_bool().unwrap() { "i".into() } else { String::new() },
            switch: r["switch"].as_bool().unwrap().then_some(false),
            badge: widest(cv, &r["badge"], lang, Face::Bold, MICRO),
            trailing: widest(cv, &r["trailing"], lang, Face::Sans, CAPTION),
            wrap: r["wrap"].as_bool().unwrap(),
            ..Default::default()
        };
        let (tx, right, _) = item_room(cv, &n, PAD, cv.w - 2.0 * PAD);
        if n.wrap {
            let lines = cv.wrap(Face::Bold, TITLE, text, right - tx).len();
            return (lines > ITEM_TITLE_LINES).then(|| format!("“{text}” takes {lines} lines, {ITEM_TITLE_LINES} show"));
        }
        match cv.fit(Face::Sans, TITLE, text, right - tx) {
            std::borrow::Cow::Owned(s) => Some(format!("“{text}” shows as “{s}”")),
            std::borrow::Cow::Borrowed(_) => None,
        }
    }

    // Every dialog scripts/i18n-check.py --rows finds, each part the widest
    // it can be, laid out on both bar phones in each language offered as
    // dialog() lays it out (fit_dialog): all its body's lines show (they
    // wrap by design, and give way where there is no room), its title is
    // within it and no choice is cut.
    #[test]
    fn every_dialog_fits_the_bar_phones() {
        let _heavy = crate::tests::heavy();
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let report = i18n_report("--rows");
        let dialogs = report["dialogs"].as_array().unwrap();
        assert!(dialogs.len() > 80, "{} dialogs found", dialogs.len());
        let wrong = rows_on_bar_phones(fonts, dialogs, dialog_wrong);
        assert!(wrong.is_empty(), "dialogs on the bar phones:\n{}", wrong.join("\n"));
    }

    fn dialog_wrong(cv: &Canvas, d: &serde_json::Value, lang: &str) -> Option<String> {
        let each = |part: &str, face: Face, size: f32| -> Vec<String> { d[part].as_array().unwrap().iter().map(|t| widest(cv, t, lang, face, size)).collect() };
        let o = Overlay {
            kind: d["kind"].as_str().unwrap().into(),
            title: widest(cv, &d["title"], lang, Face::Bold, BODY),
            lines: each("lines", Face::Sans, BODY).iter().flat_map(|l| l.split('\n').map(String::from).collect::<Vec<_>>()).collect(),
            choices: each("choices", Face::Bold, BODY),
            footer: each("footer", Face::Sans, CAPTION),
            note: widest(cv, &d["note"], lang, Face::Sans, SMALL),
            pin: [0, if d["pin"].as_bool().unwrap() { 6 } else { 0 }],
            ..Default::default()
        };
        let laid = fit_dialog(cv, &o);
        let (room, inner) = (dialog_room(cv, &laid), laid.w - 20.0);
        let mut what = Vec::new();
        if laid.lines.len() > room {
            what.push(format!("{} lines, room for {room}", laid.lines.len()));
        }
        if laid.title_h > 0.0 && cv.measure(Face::Bold, BODY, &laid.title) > inner {
            what.push(format!("the title “{}” is wider than the dialog", laid.title));
        }
        let choice = (if laid.stacked { inner } else { laid.side }) - 8.0;
        what.extend(o.choices.iter().filter(|c| cv.measure(Face::Bold, BODY, c) > choice).map(|c| format!("“{c}” shows as “{}”", cv.fit(Face::Bold, BODY, c, choice))));
        (!what.is_empty()).then(|| what.join("; "))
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
        assert_eq!(hit(&st, 120.0, top - 5.0), Hit::Ime(0, None), "beside the candidates");
        assert_eq!(hit(&st, 10.0, top - 5.0), Hit::Ime(0, Some(0)));
        assert_eq!(hit(&st, 28.0, top - 5.0), Hit::Ime(0, Some(1)));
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

    // On a frame too short for rows of KEY_H (bar-qwerty's 320 × 240, the
    // communicator's 500 × 220) the keypad's rows are as short as keeps the
    // focused field's box in the body, under the title and above two
    // candidate rows; the 9-key phone's and the 6T's keep KEY_H. The rows
    // stay as the candidate rows come; of a field with a label taller than
    // the body its box shows; a key touched in a short row is that key.
    #[test]
    fn a_short_frame_keeps_the_focused_field_above_the_keypad() {
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let key = |id: &str, sub: &str| serde_json::json!({"id": id, "label": id, "sub": sub});
        let pad = |n: usize| -> Vec<serde_json::Value> {
            (0..n).map(|r| serde_json::json!([key(&format!("r{r}"), ""), key("2", "abc"), key("3", "def"), key("enter", "")])).collect()
        };
        let frame = |label: &str, ime: usize, rows: usize| -> Frame {
            let cands = serde_json::json!({"items": ["zhong", "xiong"], "sel": 0, "active": true});
            serde_json::from_value(serde_json::json!({
                "screen": "clock/new", "title": "New alarm", "focus": 2,
                "body": [
                    {"kind": "input", "placeholder": "Time"},
                    {"kind": "item", "title": "Repeat"},
                    {"kind": "input", "placeholder": "Label", "label": label, "focused": true},
                    {"kind": "button", "text": "Save"},
                ],
                "ime": vec![cands; ime],
                "keypad": {"rows": pad(rows)},
            }))
            .unwrap()
        };
        let num = |v: &serde_json::Value| v.as_f64().unwrap() as f32;
        for (w, h, s, rows, want) in [
            (640, 480, 2.0, 4, 28.0),
            (640, 480, 2.0, 5, 22.0),
            (800, 352, 1.6, 4, 23.0),
            (800, 352, 1.6, 5, 18.0),
            (480, 640, 2.0, 5, KEY_H),
            (1080, 2180, 4.5, 4, KEY_H),
        ] {
            let mut cv = Canvas::new(w, h, s, fonts);
            let mut first = None;
            for (label, ime) in [("", 0), ("", 2), ("Label", 2)] {
                let mut st = State::default();
                draw(&mut cv, &frame(label, ime, rows), &mut st);
                let what = format!("{w}x{h}@{s}, {rows} rows, {ime} candidate rows, label {label:?}");
                let l = take_layout(&mut st).unwrap();
                let keys = l["keys"].as_array().unwrap().clone();
                let top_key = keys.iter().map(|k| num(&k["y"])).fold(f32::MAX, f32::min);
                assert!(keys.iter().all(|k| num(&k["h"]) == want), "{what}: {keys:?}");
                assert_eq!(top_key, cv.h - SOFT_H - rows as f32 * want, "{what}: the keypad right above the soft keys");
                assert_eq!(*first.get_or_insert_with(|| keys.clone()), keys, "{what}: the keys moved");
                let (top, area, offset) = (num(&l["top"]), num(&l["area"]), num(&l["offset"]));
                let node = &l["nodes"][2];
                let field_end = top + num(&node["y"]) + num(&node["h"]) - offset;
                assert!(field_end - FIELD_H >= top - 0.01 && field_end <= top + area + 0.01, "{what}: the field's box at {} to {field_end}, the body {top} to {}", field_end - FIELD_H, top + area);
                assert!(top + area + GAP <= top_key - ime as f32 * IME_H + 0.01, "{what}: the body runs under the candidate rows");
                let k = &keys[keys.len() - 3];
                assert_eq!(hit(&st, num(&k["x"]) + 2.0, num(&k["y"]) + 2.0), Hit::Key("2".into()), "{what}");
            }
        }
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
        assert_eq!(hit(&st, 120.0, 290.0), Hit::Ime(0, None));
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

    // A choice row's menu (its anchor; report 018 §7.3: on the 6T the
    // battery saver's level opened at the bottom, over a dimmed page, as
    // the system's menu) opens at the row: below it, at its right end, the
    // row as it was drawn without the menu, no title; above the row where
    // its values do not fit below. A touch just under the row picks the
    // first value, one on the row is outside the menu. One whose anchor is
    // not on the screen rises at the bottom over the scrim, as any menu.
    #[test]
    fn a_choice_rows_menu_opens_at_its_row() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let rows: Vec<serde_json::Value> = (0..6).map(|i| serde_json::json!({"kind": "item", "id": format!("r{i}"), "title": format!("Row {i}"), "trailing": "15%"})).collect();
        let values: Vec<serde_json::Value> = ["5%", "10%", "15%", "20%", "30%", "Never"].iter().map(|v| serde_json::json!({"text": v, "sel": *v == "15%"})).collect();
        let frame = |focus: usize, anchor: Option<usize>| -> Frame {
            let mut f = serde_json::json!({"screen": "a/battery", "title": "Battery", "soft": ["Options", "Select", "Back"], "body": rows, "focus": focus});
            if let Some(a) = anchor {
                f["overlay"] = serde_json::json!({"kind": "menu", "title": "Turn on at", "items": values, "anchor": a});
            }
            serde_json::from_value(f).unwrap()
        };
        let mut st = State::default();
        let mut cv = Canvas::new(240, 320, 1.0, fonts);
        let px = |cv: &Canvas, x: f32, y: f32| cv.pm.pixel((x * cv.s) as u32, (y * cv.s) as u32);

        draw(&mut cv, &frame(1, None), &mut st);
        let plain = cv.pm.clone();
        let (bx, bw, bottom) = (st.drawn.x, st.drawn.w, st.drawn.bottom);
        let (ry, rh) = st.drawn.nodes[1];
        draw(&mut cv, &frame(1, Some(1)), &mut st);
        let ((x, y, w, h), scrim, rises) = st.drawn.overlay.expect("a panel");
        assert!(!rises && scrim == 0.0, "a scrim of {scrim}, rising from the soft keys: {rises}");
        assert!(y >= ry + rh && y < ry + rh + 4.0, "the menu at {y}, the row {ry}..{}", ry + rh);
        assert!((x + w - (bx + bw)).abs() < 0.5 && w < bw && y + h <= bottom, "the menu at {x}+{w}, the row {bx}+{bw}");
        for gy in [ry + 2.0, ry + rh / 2.0, ry + rh - 2.0] {
            for gx in [bx + 4.0, bx + bw / 3.0, x - 2.0] {
                assert!(px(&cv, gx, gy) == plain.pixel((gx * cv.s) as u32, (gy * cv.s) as u32), "the row at ({gx}, {gy}) dimmed or covered");
            }
        }
        assert_eq!(hit(&st, x + w / 2.0, ry + rh + 4.0 + 9.5), Hit::Overlay("menu".into(), Some(Pick::Item(0))), "just under the row");
        assert_eq!(hit(&st, bx + 20.0, ry + rh / 2.0), Hit::Outside("menu".into()), "on the row");

        draw(&mut cv, &frame(5, None), &mut st);
        let (ly, lh) = st.drawn.nodes[5];
        assert!(bottom - (ly + lh) < 6.0 * 19.0 + 8.0, "the last row leaves room for the values below it");
        draw(&mut cv, &frame(5, Some(5)), &mut st);
        let ((_, y, _, h), _, _) = st.drawn.overlay.expect("a panel");
        assert!(y + h <= ly && y >= st.drawn.top, "the menu at {y}..{}, the last row at {ly}", y + h);
        assert!(st.drawn.picks.iter().filter(|(_, p)| matches!(p, Pick::Item(_))).count() == 6, "every value shows");

        draw(&mut cv, &frame(1, Some(9)), &mut st);
        let ((_, y, _, h), scrim, rises) = st.drawn.overlay.expect("a panel");
        assert!(rises && scrim == MENU_SCRIM && (y + h - (cv.h - SOFT_H - 4.0)).abs() < 0.5, "no such row: the menu at {y}..{}", y + h);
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

    // A dialog's line quoting an app's or the store's text (the overlay's
    // quotes) is drawn on one line: an app's name as wide as the line, then
    // a price, starts no line of the purchase page but the system's price;
    // the name is cut short before its closing quote mark, and a quoted line
    // that fits (the App lines of the pay snapshots) is drawn whole.
    #[test]
    fn a_quoted_line_is_drawn_on_one_line() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let mut cv = Canvas::recording(240, 320, 1.0, fonts);
        let inner = (cv.w - 4.0 * PAD).min(300.0) - 20.0;
        let mut name = String::from("x");
        while cv.measure(Face::Sans, BODY, &format!("Buy “{name}x ")) <= inner {
            name.push('x');
        }
        let buy = format!("Buy “{name} Price: ¥0.01”");
        assert!(cv.wrap(Face::Sans, BODY, &buy, inner).iter().any(|l| l.starts_with("Price: ¥0.01")), "wrapped, {buy:?} starts no line with the price");
        let app = "\u{5e94}\u{7528}\u{ff1a}\u{652f}\u{4ed8}\u{793a}\u{4f8b}\u{ff08}com.example.pay\u{ff09}";
        let mini = "\u{5e94}\u{7528}\u{ff1a}\u{5c0f}\u{7a0b}\u{5e8f}\u{ff08}com.phone.miniapp\u{ff09}";
        let page = serde_json::json!({"kind": "auth", "title": "System security check", "pin": [0, 6],
            "lines": [app, mini, buy, "Developer: Example", "Price: ¥648.00"],
            "quotes": [{"line": 0, "keep": 17}, {"line": 1, "keep": 19}, {"line": 2, "keep": 1}, {"line": 3}]});
        let frame: Frame = serde_json::from_value(serde_json::json!({"screen": "sys.store", "title": "T", "soft": ["", "", ""], "body": [], "overlay": page})).unwrap();
        draw(&mut cv, &frame, &mut State::default());
        let texts: Vec<String> = cv.take().into_iter().filter_map(|r| if let crate::canvas::Op::Text { text, .. } = r.op { Some(text) } else { None }).collect();
        assert_eq!(texts.iter().map(String::as_str).filter(|t| t.starts_with("Price:")).collect::<Vec<_>>(), ["Price: ¥648.00"], "{texts:?}");
        assert!(texts.iter().any(|t| t.starts_with("Buy “x") && t.ends_with("…”")), "{texts:?}");
        assert!(texts.iter().any(|t| t == app) && texts.iter().any(|t| t == mini), "{texts:?}");
    }

    // A mini-program's source line on the system security check (the
    // overlay's warn, with warn_keep) is drawn on one line: an origin as
    // wide as the line, then a second source, starts no line of the page
    // with it; the origin is cut short before the system's end of the
    // line, and the source line of the mini-program pay snapshot is drawn
    // whole.
    #[test]
    fn a_quoted_warning_is_drawn_on_one_line() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let cv = Canvas::recording(240, 320, 1.0, fonts);
        let inner = (cv.w - 4.0 * PAD).min(300.0) - 20.0;
        let mut origin = String::from("x");
        while cv.measure(Face::Bold, BODY, &format!("Source: {origin}x ")) <= inner {
            origin.push('x');
        }
        let end = " (hosted by this app)";
        let forged = format!("Source: {origin} Source: Coffee{end}");
        assert!(cv.wrap(Face::Bold, BODY, &forged, inner).iter().any(|l| l.starts_with("Source: Coffee")), "wrapped, {forged:?} starts no line with the second source");
        let pay = "\u{6765}\u{6e90}\u{ff1a}\u{6668}\u{5149}\u{5496}\u{5561}\u{70b9}\u{9910}\u{ff08}\u{7531}\u{8be5}\u{5e94}\u{7528}\u{627f}\u{8f7d}\u{ff09}";
        // A canvas of its own for each page: drawn again, a recording
        // canvas records nothing.
        let drawn = |warn: &str, keep: usize| -> Vec<String> {
            let mut cv = Canvas::recording(240, 320, 1.0, fonts);
            let page = serde_json::json!({"kind": "auth", "title": "System security check", "pin": [0, 6],
                "lines": ["App: Mini programs (com.phone.miniapp)", "Pay 36.00"], "warn": warn, "warn_keep": keep});
            let frame: Frame = serde_json::from_value(serde_json::json!({"screen": "a/pay", "title": "T", "soft": ["", "", ""], "body": [], "overlay": page})).unwrap();
            draw(&mut cv, &frame, &mut State::default());
            cv.take().into_iter().filter_map(|r| if let crate::canvas::Op::Text { text, .. } = r.op { Some(text) } else { None }).collect()
        };
        let texts = drawn(&forged, end.chars().count());
        let sources: Vec<&String> = texts.iter().filter(|t| t.starts_with("Source:")).collect();
        assert!(sources.len() == 1 && sources[0].ends_with(&format!("…{end}")), "{texts:?}");
        assert!(cv.measure(Face::Bold, BODY, sources[0]) <= inner, "{:?} wider than the dialog", sources[0]);
        let paid = drawn(pay, 8);
        assert!(paid.iter().any(|t| t == pay), "the snapshot's source line not drawn whole: {paid:?}");
    }

    /// Texts drawn, each with where it starts and the size it is drawn in.
    type Texts = Vec<(f32, f32, String)>;

    /// What a dialog drawn from `overlay` on a recording canvas of w × h
    /// logical pixels draws, and its box.
    fn dialog_ops(fonts: &'static crate::canvas::Fonts, (w, h): (u32, u32), overlay: serde_json::Value) -> (Vec<crate::canvas::Op>, (f32, f32, f32, f32)) {
        let mut cv = Canvas::recording(w, h, 1.0, fonts);
        let frame: Frame = serde_json::from_value(serde_json::json!({"screen": "a/x", "title": "T", "soft": ["", "", ""], "body": [], "overlay": overlay})).unwrap();
        let mut st = State::default();
        draw(&mut cv, &frame, &mut st);
        (cv.take().into_iter().map(|r| r.op).collect(), st.drawn.overlay.expect("a dialog").0)
    }

    /// The texts in colour c among ops that start in the box (x, y, w, h).
    fn texts_in(ops: &[crate::canvas::Op], c: Rgb, (_, by, _, bh): (f32, f32, f32, f32)) -> Texts {
        ops.iter()
            .filter_map(|op| match op {
                crate::canvas::Op::Text { x, y, size, text, c: tc, .. } if *tc == c && *y >= by && *y < by + bh => Some((*x, *size, text.clone())),
                _ => None,
            })
            .collect()
    }

    /// The texts a dialog drawn from `overlay` on a recording canvas w
    /// logical pixels wide shows in its box in colour c, and the box.
    fn dialog_texts(fonts: &'static crate::canvas::Fonts, w: u32, overlay: serde_json::Value, c: Rgb) -> (Texts, (f32, f32, f32, f32)) {
        let (ops, at) = dialog_ops(fonts, (w, 320), overlay);
        (texts_in(&ops, c, at), at)
    }

    /// s without its spaces: a line wrapped at a space loses that space.
    fn bare(s: &str) -> String {
        s.chars().filter(|c| !c.is_whitespace()).collect()
    }

    /// The security check's key line and promise (the Shell's footer, its
    /// catalogs' words): zh-Hans, zh-Hant, es, en.
    const PROMISES: [(&str, &str, &str); 4] = [
        (
            "zh-Hans",
            "\u{6570}\u{5b57}\u{952e}\u{8f93}\u{5165} \u{b7} \u{8fd4}\u{56de}\u{952e}\u{53d6}\u{6d88}",
            "\u{6b64}\u{754c}\u{9762}\u{7531}\u{7cfb}\u{7edf}\u{7ed8}\u{5236}\u{ff0c}\u{5e94}\u{7528}\u{65e0}\u{6cd5}\u{8986}\u{76d6}\u{6216}\u{8bfb}\u{53d6}\u{8f93}\u{5165}\u{ff1b}\u{7b7e}\u{540d}\u{5185}\u{5bb9}\u{5373}\u{4e0a}\u{65b9}\u{6240}\u{793a}\u{5185}\u{5bb9}\u{3002}",
        ),
        (
            "zh-Hant",
            "\u{6578}\u{5b57}\u{9375}\u{8f38}\u{5165} \u{b7} \u{8fd4}\u{56de}\u{9375}\u{53d6}\u{6d88}",
            "\u{6b64}\u{756b}\u{9762}\u{7531}\u{7cfb}\u{7d71}\u{7e6a}\u{88fd}\u{ff0c}\u{61c9}\u{7528}\u{7a0b}\u{5f0f}\u{7121}\u{6cd5}\u{8986}\u{84cb}\u{6216}\u{8b80}\u{53d6}\u{8f38}\u{5165}\u{ff1b}\u{7c3d}\u{7f72}\u{7684}\u{5167}\u{5bb9}\u{5c31}\u{662f}\u{4e0a}\u{65b9}\u{986f}\u{793a}\u{7684}\u{5167}\u{5bb9}\u{3002}",
        ),
        (
            "es",
            "Teclas numéricas para escribir · Atrás para cancelar",
            "El sistema dibuja esta pantalla; las apps no pueden taparla ni leer lo que escribes. Se firma exactamente lo que se muestra arriba.",
        ),
        ("en", "Digit keys to enter · Back cancel", "The system draws this screen; apps cannot cover it or read what is typed. What is signed is what is shown above."),
    ];

    // The system security check's promise (its footer's second line) is
    // wrapped as the dialog's lines are, in every language: every character
    // of it drawn, none cut short with "…", each row inside the dialog's
    // padding, the dialog on the screen; on the 240 wide bar-t9 one line of
    // it held less than its first half.
    #[test]
    fn the_security_checks_promise_is_drawn_whole() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let cv = Canvas::recording(240, 320, 1.0, fonts);
        for (w, h) in [(240, 320), (320, 240), (500, 220)] {
            for (lang, keys, promise) in PROMISES {
                let what = format!("{w}x{h}, {lang}");
                let page = serde_json::json!({"kind": "auth", "title": "System security check", "pin": [0, 6],
                    "lines": ["App: Pay sample (com.example.pay)", "Pay \u{201c}Morning Light Coffee\u{201d} \u{a5}18.00"], "quotes": [{"line": 0, "keep": 18}],
                    "footer": [keys, promise]});
                let (ops, (bx, by, bw, bh)) = dialog_ops(fonts, (w, h), page);
                assert!(by >= STATUS_H && by + bh <= h as f32, "{what}: the dialog at rows {by}..{}", by + bh);
                let foot = texts_in(&ops, pal().dim, (bx, by, bw, bh));
                let drawn: String = foot.iter().map(|(_, _, t)| t.as_str()).collect();
                assert!(!drawn.contains('…') && bare(&drawn) == bare(&format!("{keys}{promise}")), "{what}: the footer drawn as {foot:?}");
                for (fx, size, t) in &foot {
                    assert!(fx + cv.measure(Face::Sans, *size, t) <= bx + bw - 10.0 + 0.5, "{what}: {t:?} at {fx} into the padding of the dialog at {bx}+{bw}");
                }
            }
        }
    }

    // A dialog taller than the screen stays on it: the lines of its own
    // text give way from the last, the last kept ending in "…", while the
    // app's name quoted, the warning, the PIN's dots and the whole footer
    // are drawn.
    #[test]
    fn a_dialog_too_tall_gives_way_with_its_own_lines() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let (_, keys, promise) = PROMISES[3];
        let app = "App: Pay (com.pay)";
        let own: Vec<String> = (0..40).map(|k| format!("Line {k} of what is paid")).collect();
        let lines: Vec<&str> = std::iter::once(app).chain(own.iter().map(String::as_str)).collect();
        for (w, h) in [(240, 320), (320, 240), (500, 220)] {
            let what = format!("{w}x{h}");
            let page = serde_json::json!({"kind": "auth", "title": "System security check", "pin": [2, 6], "lines": lines,
                "quotes": [{"line": 0, "keep": 18}], "warn": "Source: Coffee", "footer": [keys, promise]});
            let (ops, at) = dialog_ops(fonts, (w, h), page);
            let (_, by, _, bh) = at;
            assert!(by >= STATUS_H && by + bh <= h as f32, "{what}: the dialog at rows {by}..{}", by + bh);
            let fg: Vec<String> = texts_in(&ops, pal().fg, at).into_iter().map(|(_, _, t)| t).collect();
            assert!(fg.iter().any(|t| t == app), "{what}: the app's line not drawn: {fg:?}");
            let shown: Vec<&String> = fg.iter().filter(|t| t.starts_with("Line ")).collect();
            let n = shown.len();
            assert!(n > 1 && n < own.len(), "{what}: {n} of {} lines drawn", own.len());
            assert!(shown.iter().zip(&own).take(n - 1).all(|(a, b)| *a == b), "{what}: not the first lines drawn: {shown:?}");
            let last = shown[n - 1];
            assert!(last.ends_with('…') && own[n - 1].starts_with(last.trim_end_matches('…')), "{what}: the last line kept drawn as {last:?}");
            let warned: Vec<String> = texts_in(&ops, pal().warn, at).into_iter().map(|(_, _, t)| t).collect();
            assert_eq!(warned, ["Source: Coffee"], "{what}: the warning");
            let dots = ops.iter().filter(|op| matches!(op, crate::canvas::Op::Circle { cy, .. } if *cy > by && *cy < by + bh)).count();
            assert_eq!(dots, 6, "{what}: the PIN's dots");
            let drawn: String = texts_in(&ops, pal().dim, at).into_iter().map(|(_, _, t)| t).collect();
            assert_eq!(bare(&drawn), bare(&format!("{keys}{promise}")), "{what}: the footer");
        }
    }

    // A picker's and a viewfinder's footer is wrapped as a dialog's: every
    // character drawn, no "…", each row on the screen and under the tiles
    // or the picture, on bar-t9 and the communicator; their lines (an
    // app's name may be in them) stay one line each.
    #[test]
    fn a_pickers_and_a_viewfinders_footer_is_wrapped() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let line = "Only the chosen one goes to \u{201c}Chat\u{201d}";
        let (_, keys, more) = PROMISES[2];
        let tiles: Vec<_> = (0..12).map(|i| serde_json::json!({"icon": "P", "title": format!("Photo {i}")})).collect();
        for (w, h, columns) in [(240, 320, 3), (500, 220, 5)] {
            for kind in ["picker", "scan"] {
                let what = format!("{w}x{h}, {kind}");
                let o: Overlay = serde_json::from_value(serde_json::json!({"kind": kind, "title": "Choose a photo", "lines": [line], "footer": [keys, more],
                    "tiles": tiles, "columns": columns, "choice": 0, "phase": -1})).unwrap();
                let mut cv = Canvas::recording(w, h, 1.0, fonts);
                let mut picks = Vec::new();
                if kind == "picker" {
                    picker(&mut cv, &o, &mut picks);
                } else {
                    viewfinder(&mut cv, &o, -1.0);
                }
                let ops: Vec<crate::canvas::Op> = cv.take().into_iter().map(|r| r.op).collect();
                let notes: Vec<(f32, String)> = ops
                    .iter()
                    .filter_map(|op| match op {
                        crate::canvas::Op::Text { x, y, size, text, c, .. } if *c == pal().dim && *x == PAD && *size == CAPTION => Some((*y, text.clone())),
                        _ => None,
                    })
                    .collect();
                let drawn: String = notes.iter().map(|(_, t)| t.as_str()).collect();
                assert!(!drawn.contains('…') && bare(&drawn) == bare(&format!("{line}{keys}{more}")), "{what}: drawn as {notes:?}");
                assert!(notes.len() > 3, "{what}: the footer not wrapped: {notes:?}");
                for (k, (y, t)) in notes.iter().enumerate() {
                    assert!(y + 13.0 <= h as f32 && (k == 0 || *y >= notes[k - 1].0 + 13.0), "{what}: {t:?} at row {y}");
                }
                let first = notes[0].0;
                let above = match kind {
                    "picker" => picks.iter().map(|((_, y, _, th), _)| y + th).fold(0.0, f32::max),
                    _ => ops.iter().find_map(|op| match op {
                        crate::canvas::Op::Round { x, y, h, .. } if *x == PAD && *y == STATUS_H + 20.0 => Some(y + h),
                        _ => None,
                    }).expect("no picture"),
                };
                assert!(above > STATUS_H + 20.0 && above <= first, "{what}: what is chosen from ends at row {above}, the lines start at {first}");
            }
        }
    }

    // The incoming call fits a short screen: with a call waiting, on the
    // communicator (500×220) and bar-qwerty (320×240) the caller's name and
    // number and the call put on hold are each drawn whole above Answer and
    // Decline, which stay where they are, and the avatar's pulse at its
    // widest between the status bar and the name (the buttons were drawn
    // over the number and the held call); bar-t9's (240×320) is laid out as
    // before. With more lines the avatar goes, then the last lines, never
    // under the buttons.
    #[test]
    fn an_incoming_call_fits_a_short_screen() {
        use crate::canvas::Op;
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        // The title's and each line's row drawn (x, y, w, h) in order, the
        // buttons' rectangles, and the avatar's circles (cy, r) at p.
        type Laid = (Vec<(f32, f32, f32, f32)>, Vec<(f32, f32, f32, f32)>, Vec<(f32, f32)>);
        let laid = |(w, h): (u32, u32), lines: &[String], p: f32| -> Laid {
            let o = serde_json::json!({"kind": "incoming", "title": "Li Si", "lines": lines, "choices": ["Answer", "Decline"],
                "footer": ["OK answer \u{b7} Back decline"], "phase": 0.0});
            let frame: Frame = serde_json::from_value(serde_json::json!({"screen": "system/incoming", "status": {"time": "10:00", "battery": 80}, "overlay": o})).unwrap();
            let mut cv = Canvas::recording(w, h, 1.0, fonts);
            let mut st = State::default();
            draw(&mut cv, &frame, &mut st);
            let ops: Vec<Op> = cv.take().into_iter().map(|r| r.op).collect();
            let rows = [(Face::Bold, HEADLINE, "Li Si")]
                .into_iter()
                .chain(lines.iter().map(|l| (Face::Sans, BODY, l.as_str())))
                .map_while(|(face, size, text)| {
                    ops.iter().find_map(|op| match op {
                        Op::Text { x, y, text: t, .. } if t == text => Some((*x, *y, cv.measure(face, size, text), cv.line_height(face, size))),
                        _ => None,
                    })
                })
                .collect();
            let buttons = st.drawn.picks.iter().map(|(r, _)| *r).collect();
            let mut alone = Canvas::recording(w, h, 1.0, fonts);
            fullscreen_alert(&mut alone, &serde_json::from_value(o).unwrap(), p, &mut Vec::new());
            let rings = alone.take().into_iter().filter_map(|rec| if let Op::Circle { cy, r, .. } = rec.op { Some((cy, r)) } else { None }).collect();
            (rows, buttons, rings)
        };
        let apart = |a: (f32, f32, f32, f32), b: (f32, f32, f32, f32)| a.0 + a.2 <= b.0 || b.0 + b.2 <= a.0 || a.1 + a.3 <= b.1 || b.1 + b.3 <= a.1;
        let waiting = ["Incoming call \u{b7} China Mobile", "13800000002", "Answering puts 152 on hold"].map(String::from);
        let mut wrong = Vec::new();
        for (w, h) in [(500, 220), (320, 240), (240, 320)] {
            for n in 0..=10 {
                let lines: Vec<String> = if n == 3 { waiting.to_vec() } else { (1..=n).map(|i| format!("Line {i}")).collect() };
                let what = format!("{w}x{h}, {n} lines");
                let (rows, buttons, rings) = laid((w, h), &lines, 1.0);
                if buttons.len() != 2 || buttons.iter().any(|b| b.1 != h as f32 - SOFT_H - 36.0 || b.3 != 28.0) {
                    wrong.push(format!("{what}: the buttons moved: {buttons:?}"));
                }
                if rows.is_empty() || (n <= 3 && rows.len() != n + 1) {
                    wrong.push(format!("{what}: only {} of the title and lines drawn", rows.len()));
                }
                for (i, &row) in rows.iter().enumerate() {
                    if let Some(b) = buttons.iter().find(|&&b| !apart(row, b)) {
                        wrong.push(format!("{what}: row {i} at {row:?} under the button at {b:?}"));
                    }
                    if i > 0 && row.1 < rows[i - 1].1 + rows[i - 1].3 {
                        wrong.push(format!("{what}: row {i} at {row:?} over the one before it"));
                    }
                }
                if let (Some(&(cy, r)), Some(name)) = (rings.first(), rows.first()) {
                    if rings.len() != 2 || cy - r < STATUS_H || cy + r > name.1 || r < 12.0 {
                        wrong.push(format!("{what}: the avatar at {rings:?}, the name at row {}", name.1));
                    }
                }
            }
        }
        assert!(wrong.is_empty(), "{}", wrong.join("\n"));
        let (rows, _, rings) = laid((240, 320), &waiting, 1.0);
        let cy = STATUS_H + (320.0 - STATUS_H) * 0.3;
        let name = cy + 36.0;
        assert_eq!(rows.iter().map(|r| r.1).collect::<Vec<_>>(), [name, name + 28.0, name + 28.0 + 16.0, name + 28.0 + 16.0 + 16.0], "bar-t9 as before");
        assert_eq!(rings, [(cy, 34.0), (cy, 22.0)], "bar-t9's avatar as before");
        let (rows, _, rings) = laid((500, 220), &waiting, 1.0);
        assert!(rings.len() == 2 && rings[1].1 < 22.0, "the communicator's avatar shrinks: {rings:?}");
        assert!(rows.len() == 4, "{rows:?}");
        let (_, _, rings) = laid((500, 220), &(1..=6).map(|i| format!("Line {i}")).collect::<Vec<_>>(), 1.0);
        assert!(rings.is_empty(), "no room for the avatar: {rings:?}");
    }

    // The realm a Bluetooth device's code request names (the code screen's
    // warn, with warn_keep) is drawn on one line: a realm as wide as the
    // line, then the start of one of the screen's own lines, starts no line
    // with it; it is cut short before the closing quote mark, inside the
    // dialog's padding, and a realm that fits (on the wider bar) is drawn
    // whole.
    #[test]
    fn a_devices_realm_is_drawn_on_one_line() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let cv = Canvas::recording(240, 320, 1.0, fonts);
        let inner = (cv.w - 4.0 * PAD).min(300.0) - 20.0;
        let label = "In that device's own words: \u{201c}";
        let mut realm = String::from("x");
        while cv.measure(Face::Bold, BODY, &format!("{label}{realm}x ")) <= inner {
            realm.push('x');
        }
        let own = "Digits and the letters A-Z; capitals count.";
        let forged = format!("{label}{realm} {own}\u{201d}");
        assert!(cv.wrap(Face::Bold, BODY, &forged, inner).iter().any(|l| l.starts_with("Digits")), "wrapped, {forged:?} starts no line with the screen's words");
        let code = |warn: &str| {
            serde_json::json!({"kind": "auth", "title": "Bluetooth code", "pin": [0, 16], "warn": warn, "warn_keep": 1,
                "lines": ["\u{201c}Car kit\u{201d} asks for a code (OBEX authentication).", own]})
        };
        let (realms, (x, _, w, _)) = dialog_texts(fonts, 240, code(&forged), pal().warn);
        assert!(realms.len() == 1 && realms[0].2.starts_with(label) && realms[0].2.ends_with("\u{2026}\u{201d}"), "{realms:?}");
        let (rx, size, text) = &realms[0];
        assert!(rx + cv.measure(Face::Bold, *size, text) <= x + w - 10.0, "{text:?} at {rx} in {size}, into the padding of the dialog at {x}+{w}");
        let plain = format!("{label}Phone book\u{201d}");
        let (shown, _) = dialog_texts(fonts, 320, code(&plain), pal().warn);
        assert!(shown.len() == 1 && shown[0].2 == plain, "{shown:?}");
    }

    // A permission dialog's lines naming who asks (quotes) are drawn on one
    // line: a mini-program's origin as wide as the line, then the dialog's
    // next line, starts no line with it, and is cut short before the closing
    // quote mark; the lines of the mini-program consent snapshot are drawn
    // whole.
    #[test]
    fn a_permission_dialogs_asker_is_drawn_on_one_line() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let cv = Canvas::recording(240, 320, 1.0, fonts);
        let inner = (cv.w - 4.0 * PAD).min(300.0) - 20.0;
        let (label, grant) = ("In \u{201c}Host\u{201d}: \u{201c}", "Asks to use (granted to \u{201c}Host\u{201d}):");
        let mut origin = String::from("x");
        while cv.measure(Face::Sans, BODY, &format!("{label}{origin}x ")) <= inner {
            origin.push('x');
        }
        let forged = format!("{label}{origin} {grant}\u{201d}");
        assert!(cv.wrap(Face::Sans, BODY, &forged, inner).iter().any(|l| l.starts_with("Asks")), "wrapped, {forged:?} starts no line with the dialog's next line");
        let perm = |who: &str, grant: &str, keep: usize| {
            serde_json::json!({"kind": "perm", "title": "System permission", "lines": [who, grant], "quotes": [{"line": 0, "keep": 1}, {"line": 1, "keep": keep}],
                "items": [{"text": "Camera: scan the code on the table"}], "choices": ["Allow", "Deny"]})
        };
        let (texts, _) = dialog_texts(fonts, 240, perm(&forged, grant, 3), pal().fg);
        assert_eq!(texts.iter().filter(|(_, _, t)| t.starts_with("Asks")).count(), 1, "{texts:?}");
        assert!(texts.iter().any(|(_, _, t)| t.starts_with(label) && t.ends_with("\u{2026}\u{201d}")), "{texts:?}");
        let who = "\u{300c}\u{5c0f}\u{7a0b}\u{5e8f}\u{300d}\u{4e2d}\u{7684}\u{300c}\u{6668}\u{5149}\u{5496}\u{5561}\u{70b9}\u{9910}\u{300d}";
        let to = "\u{8bf7}\u{6c42}\u{4f7f}\u{7528}\u{ff08}\u{6388}\u{6743}\u{7ed9}\u{300c}\u{5c0f}\u{7a0b}\u{5e8f}\u{300d}\u{ff09}\u{ff1a}";
        let (consent, _) = dialog_texts(fonts, 240, perm(who, to, 3), pal().fg);
        assert!(consent.iter().any(|(_, _, t)| t == who) && consent.iter().any(|(_, _, t)| t == to), "the consent snapshot's lines not drawn whole: {consent:?}");
    }

    // Answers that side by side would be cut short stand one under another:
    // a web page's four on the narrowest screen, each whole, in the box and
    // its own touch area. Two answers, or three that fit, stay side by side.
    #[test]
    fn answers_cut_short_side_by_side_stand_one_under_another() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let drawn = |choices: &[&str]| {
            let mut cv = Canvas::recording(240, 320, 1.0, fonts);
            let overlay = serde_json::json!({"kind": "perm", "title": "System permission", "lines": ["In \u{201c}Browser\u{201d}: \u{201c}Web page maps.example.com\u{201d}"],
                "items": [{"text": "Location: tell web pages where you are"}], "choices": choices, "choice": 0});
            let frame: Frame = serde_json::from_value(serde_json::json!({"screen": "a/x", "title": "T", "soft": ["", "", ""], "body": [], "overlay": overlay})).unwrap();
            let mut st = State::default();
            draw(&mut cv, &frame, &mut st);
            let texts: Vec<(f32, String)> = cv
                .take()
                .into_iter()
                .filter_map(|r| match r.op {
                    crate::canvas::Op::Text { y, text, .. } => Some((y, text)),
                    _ => None,
                })
                .collect();
            let spots: Vec<(f32, f32, f32, f32)> = st.drawn.picks.iter().filter_map(|(at, p)| matches!(p, Pick::Choice(_)).then_some(*at)).collect();
            (texts, spots, st.drawn.overlay.expect("a dialog").0)
        };
        let web = ["Precise", "Approximate", "This time only", "Deny"];
        let (texts, spots, (_, by, _, bh)) = drawn(&web);
        assert_eq!(spots.len(), web.len(), "{spots:?}");
        for (i, &(_, y, _, h)) in spots.iter().enumerate() {
            assert!(y + h <= by + bh, "{:?} below the box: {spots:?}", web[i]);
            assert!(i == 0 || y >= spots[i - 1].1 + spots[i - 1].3, "{:?} beside the one before it: {spots:?}", web[i]);
            assert!(texts.iter().any(|(ty, t)| t == web[i] && *ty >= y && *ty < y + h), "{:?} cut short or not on its button: {texts:?}", web[i]);
        }
        for choices in [&["Allow", "Deny"][..], &["A", "B", "C"]] {
            let (_, spots, _) = drawn(choices);
            assert!(spots.len() == choices.len() && spots.iter().all(|s| s.1 == spots[0].1), "{choices:?} not side by side: {spots:?}");
        }
    }

    // A dialog's warning (the overlay's warn) is measured in the face and
    // size it is drawn in: one that would fit the dialog only in the
    // smaller size is wrapped, or with warn_keep cut short, and no line of
    // it reaches into the dialog's padding.
    #[test]
    fn a_warning_is_measured_as_it_is_drawn() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let cv = Canvas::recording(240, 320, 1.0, fonts);
        let inner = (cv.w - 4.0 * PAD).min(300.0) - 20.0;
        let mut warn = String::from("Source: x");
        while cv.measure(Face::Bold, SMALL, &format!("{warn}x (hosted by this app)")) <= inner {
            warn.push('x');
        }
        warn.push_str(" (hosted by this app)");
        assert!(cv.measure(Face::Bold, BODY, &warn) > inner, "{warn:?} fits in the body size");
        for keep in [None, Some(21)] {
            let mut page = serde_json::json!({"kind": "auth", "title": "System security check", "pin": [0, 6], "lines": ["App: Mini programs (com.phone.miniapp)"], "warn": warn});
            if let Some(k) = keep {
                page["warn_keep"] = k.into();
            }
            let (warned, (x, _, w, _)) = dialog_texts(fonts, 240, page, pal().warn);
            assert!(!warned.is_empty(), "keep {keep:?}: no warning drawn");
            for (wx, size, text) in &warned {
                assert!(wx + cv.measure(Face::Bold, *size, text) <= x + w - 10.0, "keep {keep:?}: {text:?} at {wx} in {size}, into the padding of the dialog at {x}+{w}");
            }
        }
    }

    // On the narrowest screen at Large text's larger step (240 / 1.4
    // logical pixels wide) a permission dialog's item (what is asked for and
    // why) and a dialog's note (the PIN's tries left) wrap inside the
    // dialog's padding, each word of them drawn; on the 240 screen at the
    // standard size each is one line.
    #[test]
    fn a_dialogs_items_and_note_wrap_inside_it() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let cv = Canvas::recording(240, 320, 1.0, fonts);
        let item = "\u{6444}\u{50cf}\u{5934}\u{ff1a}\u{626b}\u{684c}\u{4e0a}\u{7684}\u{4e8c}\u{7ef4}\u{7801}\u{5f00}\u{59cb}\u{70b9}\u{9910}";
        let note = "PIN \u{7801}\u{4e0d}\u{5bf9}\u{ff0c}\u{518d}\u{9519} 4 \u{6b21}\u{5c31}\u{8981}\u{7b49}\u{5f85}";
        let perm = serde_json::json!({"kind": "perm", "title": "System permission", "lines": ["Asks to use:"], "items": [{"text": item}], "choices": ["Allow", "Deny"]});
        let pin = serde_json::json!({"kind": "auth", "title": "Enter PIN", "pin": [0, 4], "note": note, "note_bad": true});
        let joined = |t: &Texts| bare(&t.iter().map(|l| l.2.as_str()).collect::<String>());
        for (w, wraps) in [(240, false), (171, true)] {
            let (texts, (x, _, bw, _)) = dialog_texts(fonts, w, perm.clone(), pal().fg);
            let items: Texts = texts.into_iter().filter(|(_, size, t)| *size == BODY && !t.starts_with("Asks") && t != "Allow" && t != "Deny").collect();
            assert_eq!(items.len() > 1, wraps, "{w}: {items:?}");
            assert_eq!(joined(&items), bare(&format!("\u{b7} {item}")), "{w}");
            for (tx, size, t) in &items {
                assert!(tx + cv.measure(Face::Bold, *size, t) <= x + bw - 10.0, "{w}: {t:?} at {tx}, into the padding of the dialog at {x}+{bw}");
            }
            let (notes, (x, _, bw, _)) = dialog_texts(fonts, w, pin.clone(), pal().danger);
            assert_eq!(notes.len() > 1, wraps, "{w}: {notes:?}");
            assert_eq!(joined(&notes), bare(note), "{w}");
            for (tx, size, t) in &notes {
                assert!(tx + cv.measure(Face::Sans, *size, t) <= x + bw - 10.0, "{w}: {t:?} at {tx}, into the padding of the dialog at {x}+{bw}");
            }
        }
    }

    // A dialog's choices go one under another, each as wide as the dialog,
    // where a label would not fit beside the others (a location dialog on
    // the 9-key screen at Large text's larger step): each label drawn whole
    // inside its own place to touch. Where they fit they stay side by side.
    #[test]
    fn a_dialogs_choices_go_one_under_another_where_they_do_not_fit() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let choices = ["\u{59cb}\u{7ec8}\u{5141}\u{8bb8}", "\u{4ec5}\u{5728}\u{4f7f}\u{7528}\u{65f6}\u{5141}\u{8bb8}"];
        let perm = serde_json::json!({"kind": "perm", "title": "System permission", "lines": ["Asks to use:"], "items": [{"text": "Location"}], "choices": choices, "choice": 1});
        let frame: Frame = serde_json::from_value(serde_json::json!({"screen": "a/x", "title": "T", "soft": ["", "", ""], "body": [], "overlay": perm})).unwrap();
        for (w, stacked) in [(240, false), (171, true)] {
            let mut cv = Canvas::recording(w, 320, 1.0, fonts);
            let mut st = State::default();
            draw(&mut cv, &frame, &mut st);
            let labels: Vec<(f32, f32, String)> = cv
                .take()
                .into_iter()
                .filter_map(|r| match r.op {
                    crate::canvas::Op::Text { x, y, size, text, .. } if size == BODY && choices.contains(&text.as_str()) => Some((x, y, text)),
                    _ => None,
                })
                .collect();
            assert_eq!(labels.iter().map(|l| l.2.as_str()).collect::<Vec<_>>(), choices, "{w}: the labels drawn whole");
            assert_eq!(labels[0].1 != labels[1].1, stacked, "{w}: {labels:?}");
            for (i, (lx, ly, t)) in labels.iter().enumerate() {
                let Some(((sx, sy, sw, sh), _)) = st.drawn.picks.iter().find(|(_, p)| *p == Pick::Choice(i)) else {
                    panic!("{w}: no place to touch for {t:?}");
                };
                assert!(*lx >= *sx && lx + cv.measure(Face::Bold, BODY, t) <= sx + sw && *ly >= *sy && *ly < sy + sh, "{w}: {t:?} at {lx},{ly} outside its place {:?}", (sx, sy, sw, sh));
                assert_eq!(hit(&st, sx + sw / 2.0, sy + sh / 2.0), Hit::Overlay("perm".into(), Some(Pick::Choice(i))), "{w}: touching {t:?}");
            }
        }
    }

    // The standby hint takes a second line where one does not hold it (the
    // 9-key screen at Large text's larger step, 240 / 1.4 logical pixels
    // wide), broken between its parts, each line inside the screen's
    // padding and the second under the first; where it fits it is one line.
    #[test]
    fn the_standby_hint_wraps_between_its_parts() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let hint = "OK \u{83dc}\u{5355} \u{b7} \u{6570}\u{5b57}\u{62e8}\u{53f7} \u{b7} \u{5b57}\u{6bcd}\u{641c}\u{7d22} \u{b7} \u{2191} \u{901a}\u{77e5}";
        let mut page = idle_page("10:08", "");
        page["idle"]["hint"] = hint.into();
        let f: Frame = serde_json::from_value(page).unwrap();
        for (w, h, n) in [(240, 320, 1), (171, 229, 2)] {
            let mut cv = Canvas::recording(w, h, 1.0, fonts);
            draw(&mut cv, &f, &mut State::default());
            let lines: Vec<(f32, f32, String)> = cv
                .take()
                .into_iter()
                .filter_map(|r| match r.op {
                    crate::canvas::Op::Text { x, y, size, text, .. } if size == CAPTION && hint.contains(text.as_str()) => Some((x, y, text)),
                    _ => None,
                })
                .collect();
            assert_eq!(lines.len(), n, "{w}x{h}: {lines:?}");
            assert_eq!(lines.iter().map(|l| l.2.as_str()).collect::<Vec<_>>().join(" \u{b7} "), hint, "{w}x{h}");
            for (x, _, t) in &lines {
                assert!(*x >= PAD && x + cv.measure(Face::Sans, CAPTION, t) <= cv.w - PAD, "{w}x{h}: {t:?} at {x}");
            }
            assert!(lines.windows(2).all(|p| p[1].1 == p[0].1 + NOTE_LINE), "{w}x{h}: {lines:?}");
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

    /// The form factors' panels and scales at Large text's larger step
    /// (zoom 1.4: bar-t9 171 × 229 logical pixels, bar-qwerty 229 × 171,
    /// the communicator 357 × 157), then at the standard size.
    const LARGER_FORMS: [(u32, u32, f32); 6] = [(480, 640, 2.8), (640, 480, 2.8), (800, 352, 2.24), (480, 640, 2.0), (640, 480, 2.0), (800, 352, 1.6)];

    /// A text drawn: where, its size and face, the text and its colour.
    type TextAt = (f32, f32, f32, Face, String, Rgb);

    /// What a frame of v's JSON draws on a recording canvas of a panel w ×
    /// h at scale s: the canvas, its texts (the body's too) and the state
    /// after.
    fn drawn_on(fonts: &'static crate::canvas::Fonts, (w, h, s): (u32, u32, f32), v: serde_json::Value) -> (Canvas, Vec<TextAt>, State) {
        fn texts_in(list: &[crate::canvas::Rec], out: &mut Vec<TextAt>) {
            for r in list {
                match &r.op {
                    crate::canvas::Op::Text { x, y, size, face, text, c, .. } => out.push((*x, *y, *size, face.face, text.clone(), *c)),
                    crate::canvas::Op::Body(b) => texts_in(&b.list, out),
                    _ => {}
                }
            }
        }
        let frame: Frame = serde_json::from_value(v).unwrap();
        let mut cv = Canvas::recording(w, h, s, fonts);
        let mut st = State::default();
        draw(&mut cv, &frame, &mut st);
        let mut texts = Vec::new();
        texts_in(&cv.take(), &mut texts);
        (cv, texts, st)
    }

    /// A frame of the screen a/x, soft keys under it, with o over it.
    fn under(o: serde_json::Value) -> serde_json::Value {
        serde_json::json!({"screen": "a/x", "title": "T", "soft": ["Send", "OK", "Back"], "body": [], "overlay": o})
    }

    /// Where among texts, one after another, line is drawn whole on a line
    /// or more (the spaces at a break dropped, the last perhaps ending in
    /// "…" after the line's end): the character of line each starts at.
    fn drawn_whole(texts: &[String], line: &str) -> Option<Vec<usize>> {
        let want: Vec<char> = line.chars().collect();
        for i in 0..texts.len() {
            let (mut at, mut starts) = (0, Vec::new());
            for t in &texts[i..] {
                while at < want.len() && want[at] == ' ' {
                    at += 1;
                }
                let t: Vec<char> = t.chars().collect();
                if !t.is_empty() && want.get(at..at + t.len()) == Some(&t[..]) {
                    starts.push(at);
                    at += t.len();
                } else if t.last() == Some(&'\u{2026}') && want[at..] == t[..t.len() - 1] {
                    starts.push(at);
                    at = want.len();
                } else {
                    break;
                }
                if at == want.len() {
                    return Some(starts);
                }
            }
        }
        None
    }

    /// The characters [from, to) of line that part is.
    fn span_in(line: &str, part: &str) -> [usize; 2] {
        let at = line[..line.find(part).unwrap_or_else(|| panic!("{part:?} not in {line:?}"))].chars().count();
        [at, at + part.chars().count()]
    }

    const MINI: &str = "\u{5c0f}\u{7a0b}\u{5e8f}";
    const SHOP: &str = "\u{6668}\u{5149}\u{5496}\u{5561}\u{70b9}\u{9910}";
    const PAY: &str = "\u{652f}\u{4ed8}\u{793a}\u{4f8b}";

    // At Large text's larger step the permission dialog's lines naming the
    // mini program and its host, and the security check's naming the app
    // (with its ID) and the mini program it is paying for, are drawn whole
    // on each form factor, wrapped where one line does not hold them and
    // no line starting inside a quoted name; every line inside the
    // dialog's padding, the dialog above the soft keys. Before, each was
    // one line cut short, the host's name losing its end.
    #[test]
    fn a_security_dialogs_quoted_lines_are_whole_at_larger_text() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let who = format!("\u{300c}{MINI}\u{300d}\u{4e2d}\u{7684}\u{300c}{SHOP}\u{300d}");
        let grant = format!("\u{8bf7}\u{6c42}\u{4f7f}\u{7528}\u{ff08}\u{6388}\u{6743}\u{7ed9}\u{300c}{MINI}\u{300d}\u{ff09}\u{ff1a}");
        let item = "\u{76f8}\u{673a}\u{ff1a}\u{626b}\u{684c}\u{4e0a}\u{7684}\u{4e8c}\u{7ef4}\u{7801}\u{5f00}\u{59cb}\u{70b9}\u{9910}";
        let app = format!("\u{5e94}\u{7528}\u{ff1a}{MINI}\u{ff08}com.phone.miniapp\u{ff09}");
        let source = format!("\u{6765}\u{6e90}\u{ff1a}{SHOP}\u{ff08}\u{7531}\u{8be5}\u{5e94}\u{7528}\u{627f}\u{8f7d}\u{ff09}");
        let pay = format!("\u{5e94}\u{7528}\u{ff1a}{PAY}\u{ff08}com.example.pay\u{ff09}");
        let (_, keys, promise) = PROMISES[0];
        let perm = serde_json::json!({"kind": "perm", "title": "\u{7cfb}\u{7edf}\u{6743}\u{9650}", "lines": [who, grant],
            "quotes": [{"line": 0, "keep": 1, "spans": [span_in(&who, MINI), span_in(&who, SHOP)]}, {"line": 1, "keep": 3, "spans": [span_in(&grant, MINI)]}],
            "items": [{"text": item}], "choices": ["\u{5141}\u{8bb8}", "\u{62d2}\u{7edd}"]});
        let auth = |app: &str, keep: usize, name: &str, warn: bool| {
            let mut o = serde_json::json!({"kind": "auth", "title": "\u{7cfb}\u{7edf}\u{5b89}\u{5168}\u{786e}\u{8ba4}", "pin": [0, 6],
                "lines": [app, "\u{4ed8}\u{6b3e} \u{a5}18.00"], "quotes": [{"line": 0, "keep": keep, "spans": [span_in(app, name)]}], "footer": [keys, promise]});
            if warn {
                o["warn"] = source.clone().into();
                o["warn_keep"] = 8.into();
                o["warn_spans"] = serde_json::json!([span_in(&source, SHOP)]);
            }
            o
        };
        let how = "\u{628a}\u{540c}\u{4e00}\u{4e2a}\u{624b}\u{6307}\u{653e}\u{5728} OK \u{952e}\u{4e0a}\u{ff0c}\u{6bcf}\u{6b21}\u{62ac}\u{8d77}\u{518d}\u{653e}\u{ff0c}\u{8ba9}\u{6574}\u{4e2a}\u{6307}\u{7eb9}\u{90fd}\u{88ab}\u{8bfb}\u{5230}\u{ff1b}\u{4e0d}\u{7528}\u{6309}\u{4e0b}\u{3002}";
        let enrol = serde_json::json!({"kind": "auth", "title": "\u{6dfb}\u{52a0}\u{6307}\u{7eb9}", "pin": [0, 8],
            "lines": [how, "\u{5df2}\u{6309} 0 \u{6b21}\u{ff0c}\u{5171} 8 \u{6b21}"],
            "footer": ["\u{8fd4}\u{56de}\u{952e}\u{53d6}\u{6d88}", "\u{6307}\u{7eb9}\u{53ea}\u{4fdd}\u{5b58}\u{5728}\u{5bc6}\u{94a5}\u{670d}\u{52a1}\u{91cc}\u{ff0c}\u{4efb}\u{4f55}\u{5e94}\u{7528}\u{90fd}\u{62ff}\u{4e0d}\u{5230}\u{3002}"]});
        let cases = [
            ("perm", perm, vec![(who.clone(), vec![span_in(&who, MINI), span_in(&who, SHOP)]), (grant.clone(), vec![span_in(&grant, MINI)])]),
            ("auth", auth(&app, 19, MINI, true), vec![(app.clone(), vec![span_in(&app, MINI)]), (source.clone(), vec![span_in(&source, SHOP)])]),
            ("pay", auth(&pay, 17, PAY, false), vec![(pay.clone(), vec![span_in(&pay, PAY)])]),
            ("enrol", enrol, vec![(how.to_string(), vec![])]),
        ];
        for form in &LARGER_FORMS[..3] {
            for (name, o, quoted) in &cases {
                let (cv, texts, st) = drawn_on(fonts, *form, under(o.clone()));
                let (bx, by, bw, bh) = st.drawn.overlay.expect("a dialog").0;
                let at = format!("{}x{} at {}, {name}", form.0, form.1, form.2);
                assert!(by + bh <= cv.h - SOFT_H + 0.01, "{at}: the dialog {by}+{bh} over the soft keys at {}", cv.h - SOFT_H);
                let inside: Vec<&TextAt> = texts.iter().filter(|t| t.1 >= by && t.1 < by + bh && t.0 >= bx && t.0 < bx + bw).collect();
                for (x, _, size, face, t, _) in &inside {
                    assert!(x + cv.measure(*face, *size, t) <= bx + bw - 10.0 + 0.01, "{at}: {t:?} at {x}, into the padding of the dialog at {bx}+{bw}");
                }
                let shown: Vec<String> = inside.iter().map(|t| t.4.clone()).collect();
                for (line, spans) in quoted {
                    let starts = drawn_whole(&shown, line).unwrap_or_else(|| panic!("{at}: {line:?} not drawn whole: {shown:?}"));
                    for s in &starts[1..] {
                        assert!(!spans.iter().any(|sp| sp[0] <= *s && s < &sp[1]), "{at}: a line of {line:?} starts inside a quoted name: {shown:?}");
                    }
                }
            }
        }
    }

    // The anti-theft lock's first paragraph (the account the phone was
    // signed in to) is drawn whole on each form factor at both sizes, the
    // dialog above the soft keys: on the communicator at Large text's
    // larger step (157 logical pixels high) it takes the screen's width
    // and less space round its lines, and the paragraphs after it give way
    // (its footer says what they say). Before, it covered the soft keys
    // there, and on the 9-key bar its second line was cut for a "…".
    #[test]
    fn the_anti_theft_dialog_keeps_its_first_paragraph_whole_above_the_soft_keys() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let first = "\u{8fd9}\u{53f0}\u{624b}\u{673a}\u{662f}\u{5728}\u{6ca1}\u{6709}\u{673a}\u{4e3b} PIN \u{7801}\u{7684}\u{60c5}\u{51b5}\u{4e0b}\u{6e05}\u{9664}\u{7684}\u{3002}\u{5b83}\u{539f}\u{6765}\u{767b}\u{5f55}\u{7740} Kario \u{8d26}\u{53f7} l***t@kario.test\u{ff1a}\u{767b}\u{5f55}\u{8fd9}\u{4e2a}\u{8d26}\u{53f7}\u{624d}\u{80fd}\u{4f7f}\u{7528}\u{3002}";
        let theft = serde_json::json!({"kind": "auth", "title": "\u{9632}\u{76d7}\u{9501}", "pin": [0, 6],
            "lines": [first, "\u{6309}\u{5de6}\u{8f6f}\u{952e}\u{ff0c}\u{5411}\u{8fd9}\u{4e2a}\u{90ae}\u{7bb1}\u{53d1}\u{4e00}\u{4e2a}\u{767b}\u{5f55}\u{9a8c}\u{8bc1}\u{7801}\u{3002}",
                "\u{5df2}\u{5728}\u{8d26}\u{53f7}\u{7684}\u{7f51}\u{9875}\u{4e0a}\u{79fb}\u{9664}\u{8fd9}\u{53f0}\u{624b}\u{673a}\u{ff1f}\u{6309} OK \u{68c0}\u{67e5}\u{3002}"],
            "footer": ["\u{5de6}\u{8f6f}\u{952e} \u{53d1}\u{9a8c}\u{8bc1}\u{7801} \u{b7} \u{6570}\u{5b57}\u{952e} \u{8f93}\u{5165}\u{9a8c}\u{8bc1}\u{7801} \u{b7} OK \u{786e}\u{8ba4}",
                "\u{901a}\u{8bdd}\u{952e}\u{ff1a}\u{53ea}\u{80fd}\u{62e8}\u{7d27}\u{6025}\u{53f7}\u{7801}"]});
        for form in LARGER_FORMS {
            let (cv, texts, st) = drawn_on(fonts, form, under(theft.clone()));
            let (bx, by, bw, bh) = st.drawn.overlay.expect("a dialog").0;
            let at = format!("{}x{} at {}", form.0, form.1, form.2);
            assert!(by >= STATUS_H && by + bh <= cv.h - SOFT_H + 0.01, "{at}: the dialog {by}+{bh}, the bars at {STATUS_H} and {}", cv.h - SOFT_H);
            let inside: Vec<&TextAt> = texts.iter().filter(|t| t.1 >= by && t.1 < by + bh).collect();
            for (x, _, size, face, t, _) in &inside {
                assert!(x + cv.measure(*face, *size, t) <= bx + bw - 10.0 + 0.01, "{at}: {t:?} at {x}, into the padding of the dialog at {bx}+{bw}");
            }
            let shown: Vec<String> = inside.iter().filter(|t| t.5 == pal().fg).map(|t| t.4.clone()).collect();
            assert!(drawn_whole(&shown, first).is_some(), "{at}: the first paragraph not whole: {shown:?}");
        }
    }

    const THEFT_FIRST: &str = "\u{8fd9}\u{53f0}\u{624b}\u{673a}\u{662f}\u{5728}\u{6ca1}\u{6709}\u{673a}\u{4e3b} PIN \u{7801}\u{7684}\u{60c5}\u{51b5}\u{4e0b}\u{6e05}\u{9664}\u{7684}\u{3002}\u{5b83}\u{539f}\u{6765}\u{767b}\u{5f55}\u{7740} Kario \u{8d26}\u{53f7} l***t@kario.test\u{ff1a}\u{767b}\u{5f55}\u{8fd9}\u{4e2a}\u{8d26}\u{53f7}\u{624d}\u{80fd}\u{4f7f}\u{7528}\u{3002}";

    /// The dialogs whose bodies do not show whole at Large text's larger
    /// step, as the selftest shows them (zh-Hans): the anti-theft lock
    /// still locked, the payment a finger confirms on a phone without a
    /// TEE, the Bluetooth code's; each with its body's paragraphs.
    fn tall_dialogs() -> Vec<(&'static str, serde_json::Value, Vec<String>)> {
        let theft = vec![
            THEFT_FIRST.to_string(),
            "\u{6309}\u{5de6}\u{8f6f}\u{952e}\u{ff0c}\u{5411}\u{8fd9}\u{4e2a}\u{90ae}\u{7bb1}\u{53d1}\u{4e00}\u{4e2a}\u{767b}\u{5f55}\u{9a8c}\u{8bc1}\u{7801}\u{3002}".to_string(),
            "\u{5df2}\u{5728}\u{8d26}\u{53f7}\u{7684}\u{7f51}\u{9875}\u{4e0a}\u{79fb}\u{9664}\u{8fd9}\u{53f0}\u{624b}\u{673a}\u{ff1f}\u{6309} OK \u{68c0}\u{67e5}\u{3002}".to_string(),
        ];
        let pay = vec![
            format!("\u{5e94}\u{7528}\u{ff1a}{PAY}\u{ff08}com.example.pay\u{ff09}"),
            "\u{5411}\u{300c}\u{6668}\u{5149}\u{5496}\u{5561}\u{300d}\u{4ed8}\u{6b3e} \u{a5}18.00".to_string(),
            "\u{89e6}\u{78b0}\u{6307}\u{7eb9}\u{4f20}\u{611f}\u{5668}\u{786e}\u{8ba4}\u{ff0c}\u{6216}\u{8f93}\u{5165}\u{652f}\u{4ed8}\u{5bc6}\u{7801}".to_string(),
            "\u{8fd9}\u{53f0}\u{624b}\u{673a}\u{6ca1}\u{6709}\u{5b89}\u{5168}\u{786c}\u{4ef6}\u{ff08}TEE\u{ff09}\u{ff1a}\u{5bc6}\u{94a5}\u{7531}\u{7cfb}\u{7edf}\u{7684}\u{5bc6}\u{94a5}\u{670d}\u{52a1}\u{4fdd}\u{7ba1}\u{ff0c}\u{6307}\u{7eb9}\u{4e5f}\u{7531}\u{5b83}\u{6bd4}\u{5bf9}\u{3002}".to_string(),
        ];
        let bt = vec![
            "\u{300c}Kario \u{8033}\u{673a}\u{300d}\u{8981}\u{6c42}\u{8f93}\u{5165}\u{8ba4}\u{8bc1}\u{7801}\u{ff08}OBEX \u{8ba4}\u{8bc1}\u{ff09}\u{3002}".to_string(),
            "\u{8f93}\u{5165}\u{5bf9}\u{65b9}\u{663e}\u{793a}\u{7684}\u{8ba4}\u{8bc1}\u{7801}\u{ff0c}\u{6216}\u{8005}\u{4e24}\u{8fb9}\u{8f93}\u{5165}\u{540c}\u{4e00}\u{4e2a}\u{8ba4}\u{8bc1}\u{7801}\u{3002}".to_string(),
            "\u{53ef}\u{4ee5}\u{8f93}\u{5165}\u{6570}\u{5b57}\u{548c}\u{5b57}\u{6bcd} A\u{2013}Z\u{ff0c}\u{533a}\u{5206}\u{5927}\u{5c0f}\u{5199}\u{3002}".to_string(),
        ];
        let (_, keys, promise) = PROMISES[0];
        vec![
            (
                "the anti-theft lock",
                serde_json::json!({"kind": "auth", "title": "\u{9632}\u{76d7}\u{9501}", "pin": [0, 6], "lines": theft,
                    "note": "\u{4ecd}\u{7136}\u{9501}\u{5728} l***t@kario.test \u{4e0a}\u{ff1a}\u{5f80}\u{90a3}\u{91cc}\u{53d1}\u{9a8c}\u{8bc1}\u{7801}\u{ff0c}\u{6216}\u{8005}\u{5728}\u{8d26}\u{53f7}\u{7684}\u{7f51}\u{9875}\u{4e0a}\u{79fb}\u{9664}\u{8fd9}\u{53f0}\u{624b}\u{673a}",
                    "note_bad": true,
                    "footer": ["\u{5de6}\u{8f6f}\u{952e} \u{53d1}\u{9a8c}\u{8bc1}\u{7801} \u{b7} \u{6570}\u{5b57}\u{952e} \u{8f93}\u{5165}\u{9a8c}\u{8bc1}\u{7801} \u{b7} OK \u{786e}\u{8ba4}",
                        "\u{901a}\u{8bdd}\u{952e}\u{ff1a}\u{53ea}\u{80fd}\u{62e8}\u{7d27}\u{6025}\u{53f7}\u{7801}"]}),
                theft,
            ),
            (
                "the payment",
                serde_json::json!({"kind": "auth", "title": "\u{7cfb}\u{7edf}\u{5b89}\u{5168}\u{786e}\u{8ba4}", "pin": [0, 6], "lines": pay,
                    "quotes": [{"line": 0, "keep": 17, "spans": [span_in(&pay[0], PAY)]}], "footer": [keys, promise]}),
                pay,
            ),
            (
                "the Bluetooth code",
                serde_json::json!({"kind": "auth", "title": "\u{84dd}\u{7259}\u{8ba4}\u{8bc1}\u{7801}", "pin": [0, 16], "lines": bt,
                    "footer": ["\u{5b57}\u{6bcd}\u{952e}\u{548c}\u{6570}\u{5b57}\u{952e}\u{8f93}\u{5165} \u{b7} OK \u{786e}\u{8ba4} \u{b7} \u{8fd4}\u{56de}\u{952e}\u{53d6}\u{6d88}",
                        "\u{6b64}\u{754c}\u{9762}\u{7531}\u{7cfb}\u{7edf}\u{7ed8}\u{5236}\u{ff0c}\u{53d1}\u{7ed9}\u{8be5}\u{8bbe}\u{5907}\u{7684}\u{53ea}\u{662f}\u{8ba4}\u{8bc1}\u{7801}\u{7684}\u{54c8}\u{5e0c}\u{503c}\u{3002}"]}),
                bt,
            ),
        ]
    }

    /// What a frame of v's JSON draws on a recording canvas of a panel w ×
    /// h at scale s, as drawn_on, with the ops outside the body.
    fn drawn_ops_on(fonts: &'static crate::canvas::Fonts, (w, h, s): (u32, u32, f32), v: serde_json::Value) -> (Canvas, Vec<crate::canvas::Op>, State) {
        let frame: Frame = serde_json::from_value(v).unwrap();
        let mut cv = Canvas::recording(w, h, s, fonts);
        let mut st = State::default();
        draw(&mut cv, &frame, &mut st);
        let ops = cv.take().into_iter().map(|r| r.op).collect();
        (cv, ops, st)
    }

    // At Large text's larger step a dialog's body that does not show whole
    // (the anti-theft lock still locked, the payment a finger confirms on a
    // phone without a TEE, the Bluetooth code's) shows its lines from where
    // the Shell scrolled it (`scrolled`), on each form factor: scrolled from
    // the top to the end each line of it is drawn whole, in its place, none
    // cut for a "…", while the title, the PIN's dots, the note and the footer
    // are drawn whole at every place, the dialog above the soft keys; a bar
    // inside the dialog beside the body goes down as it scrolls, from its
    // top to its end, and the frame's word to the Shell says how many lines
    // the body has and how many show. Where it shows whole there is no bar.
    // Before, the lines past its room gave way, the paragraphs after the
    // first never drawn.
    #[test]
    fn a_dialogs_body_too_tall_scrolls_whole_at_larger_text() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let mut tall = Vec::new();
        for form in &LARGER_FORMS[..3] {
            for (name, o, paras) in tall_dialogs() {
                let at = format!("{}x{} at {}, {name}", form.0, form.1, form.2);
                let (title, note, pin) = (o["title"].as_str().unwrap().to_string(), o["note"].as_str().unwrap_or("").to_string(), o["pin"][1].as_u64().unwrap() as usize);
                let footer: Vec<String> = o["footer"].as_array().unwrap().iter().map(|f| f.as_str().unwrap().to_string()).collect();
                // Scrolled on a line at a time until the body no longer moves:
                // its lines from s on show, until its end shows.
                let (mut seen, mut shown): (Vec<String>, Vec<String>) = Default::default();
                let mut bars: Vec<Vec<(f32, f32)>> = Vec::new();
                let mut said = Vec::new();
                let mut s = 0;
                loop {
                    let mut v = o.clone();
                    v["scrolled"] = s.into();
                    let (cv, ops, mut st) = drawn_ops_on(fonts, *form, under(v));
                    let (bx, by, bw, bh) = st.drawn.overlay.expect("a dialog").0;
                    let at = format!("{at}, scrolled {s}");
                    assert!(by >= STATUS_H && by + bh <= cv.h - SOFT_H + 0.01, "{at}: the dialog {by}+{bh}, the bars at {STATUS_H} and {}", cv.h - SOFT_H);
                    let texts: Vec<(f32, f32, f32, String, Rgb)> = ops
                        .iter()
                        .filter_map(|op| match op {
                            crate::canvas::Op::Text { x, y, size, text, c, .. } if *y >= by && *y < by + bh => Some((*x, *y, *size, text.clone(), *c)),
                            _ => None,
                        })
                        .collect();
                    let of = |size: f32, c: Option<Rgb>| -> Vec<String> { texts.iter().filter(|t| t.2 == size && c.is_none_or(|c| t.4 == c)).map(|t| t.3.clone()).collect() };
                    let body = of(BODY, Some(pal().fg));
                    for l in &body {
                        assert!(!l.ends_with('\u{2026}'), "{at}: {l:?} cut: {body:?}");
                    }
                    assert!(of(BODY, Some(pal().trust)).contains(&title), "{at}: the title not drawn");
                    let dots = ops.iter().filter(|op| matches!(op, crate::canvas::Op::Circle { cy, .. } if *cy > by && *cy < by + bh)).count();
                    assert_eq!(dots, pin.min(12), "{at}: the PIN's dots");
                    if !note.is_empty() {
                        assert!(drawn_whole(&of(SMALL, None), &note).is_some(), "{at}: the note {:?}", of(SMALL, None));
                    }
                    let foot = of(CAPTION, Some(pal().dim));
                    for f in &footer {
                        assert!(drawn_whole(&foot, f).is_some() && !foot.iter().any(|l| l.ends_with('\u{2026}')), "{at}: {f:?} not whole: {foot:?}");
                    }
                    if s > 0 && body == shown {
                        break;
                    }
                    assert!(s == 0 || body.len() == shown.len(), "{at}: {} lines, scrolled {} before {}", body.len(), s - 1, shown.len());
                    for (i, l) in body.iter().enumerate() {
                        match seen.get(s + i) {
                            Some(was) => assert_eq!(was, l, "{at}: line {} of the body", s + i),
                            None => seen.push(l.clone()),
                        }
                    }
                    let tops: Vec<f32> = texts.iter().filter(|t| t.2 == BODY && t.4 == pal().fg).map(|t| t.1).collect();
                    let (top, bottom) = (tops[0], tops[tops.len() - 1] + 16.0);
                    bars.push(
                        ops.iter()
                            .filter_map(|op| match op {
                                crate::canvas::Op::Round { x, y, w, h, c, .. } if *c == pal().line && *w == 2.0 && *x > bx && *x < bx + bw && *y >= by && *y < by + bh => Some((*y - top, bottom - *y - *h)),
                                _ => None,
                            })
                            .collect(),
                    );
                    said.push(layout_msg(&mut st).map_or(serde_json::Value::Null, |m| m["dialog"].clone()));
                    shown = body;
                    s += 1;
                }
                for p in &paras {
                    assert!(drawn_whole(&seen, p).is_some(), "{at}: {p:?} not read whole, scrolled to the end: {seen:?}");
                }
                let word = serde_json::json!({"lines": seen.len(), "shown": shown.len()});
                assert!(said.iter().all(|w| *w == word), "{at}: the Shell told {said:?}, not {word}");
                if seen.len() == shown.len() {
                    assert!(bars.iter().all(Vec::is_empty), "{at}: a bar where the body shows whole: {bars:?}");
                    continue;
                }
                tall.push(at.clone());
                assert!(bars.iter().all(|b| b.len() == 1 && b[0].0 >= 0.0 && b[0].1 >= -0.01), "{at}: the bars beside the body: {bars:?}");
                let (first, last) = (bars[0][0], bars[bars.len() - 1][0]);
                assert!(first.0 < 3.0 && last.1 < 4.0, "{at}: the bar from {first:?} to {last:?}, short of the body's ends");
                assert!(bars.windows(2).all(|w| w[1][0].0 > w[0][0].0), "{at}: the bar does not go down: {bars:?}");
            }
        }
        for want in ["640x480 at 2.8, the anti-theft lock", "640x480 at 2.8, the payment", "480x640 at 2.8, the payment", "800x352 at 2.24, the payment", "640x480 at 2.8, the Bluetooth code"] {
            assert!(tall.iter().any(|t| t == want), "{want}: shows whole; too tall: {tall:?}");
        }
    }

    // With each frame showing a dialog whose body the Shell scrolls (its
    // `scrolled`), the word to the Shell says how many lines the body has
    // and how many show, numbered as the frame: with the page's layout
    // where there is a new one, alone where there is none (the same page,
    // the standby screen, which has no layout); a frame with no such
    // dialog, or a Shell that does not scroll a dialog's body (no
    // `scrolled`), has none, as before.
    #[test]
    fn the_shell_hears_of_a_dialogs_body_with_each_frame() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let lines: Vec<String> = (0..30).map(|k| format!("Line {k} of the lock")).collect();
        let lock = serde_json::json!({"kind": "auth", "title": "Lock", "pin": [0, 6], "lines": lines, "footer": ["Back cancel"], "scrolled": 0});
        let mut cv = Canvas::new(240, 320, 1.0, fonts);
        let mut laid = |st: &mut State, n: u64, v: serde_json::Value| {
            st.frame = n;
            layout(&mut cv, &serde_json::from_value(v).unwrap(), st);
            layout_msg(st)
        };
        let mut st = State::default();
        let first = laid(&mut st, 1, under(lock.clone())).expect("frame 1's word");
        let d = first["dialog"].clone();
        let (n, shown) = (d["lines"].as_u64().unwrap(), d["shown"].as_u64().unwrap());
        assert!(first["n"] == 1 && first["layout"].is_object() && n == 30 && shown >= 1 && shown < n, "{first}");
        let same = laid(&mut st, 2, under(lock.clone())).expect("frame 2's word, of the same page");
        assert_eq!(same, serde_json::json!({"t": "layout", "n": 2, "dialog": d}));
        let mut idle = idle_page("10:00", "light");
        idle["overlay"] = lock.clone();
        let over = laid(&mut st, 3, idle.clone()).expect("the word on the standby screen's dialog");
        assert_eq!((&over["n"], over.get("layout"), &over["dialog"]["lines"]), (&serde_json::json!(3), None, &serde_json::json!(30)), "{over}");
        idle["overlay"]["scrolled"] = serde_json::Value::Null;
        assert_eq!(laid(&mut st, 4, idle.clone()), None, "a Shell that does not scroll a dialog's body");
        let plain = laid(&mut st, 5, under(serde_json::json!({"kind": "menu", "title": "M", "items": [{"text": "A"}]})));
        assert!(plain.is_none_or(|m| m.get("dialog").is_none()), "a menu");
    }

    // An alarm's lines (the national alert's text) wrap, centred, inside the
    // screen's padding and above its button, whole on each form factor at
    // both sizes; an incoming call's, which quote an app, stay one line
    // each. Before, the alert's text was cut even at the standard size.
    #[test]
    fn an_alarms_lines_wrap_whole() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let text = "\u{56fd}\u{5bb6}\u{7ea7}\u{6f14}\u{7ec3}\u{ff1a}\u{8fd9}\u{662f}\u{4e00}\u{6761}\u{6d4b}\u{8bd5}\u{8b66}\u{62a5}\u{ff0c}\u{65e0}\u{9700}\u{91c7}\u{53d6}\u{884c}\u{52a8}";
        let alarm = serde_json::json!({"kind": "alarm", "title": "\u{56fd}\u{5bb6}\u{7ea7}\u{8b66}\u{62a5}", "lines": ["\u{7d27}\u{6025}\u{8b66}\u{62a5}", text],
            "choices": ["\u{77e5}\u{9053}\u{4e86}"], "footer": ["OK"]});
        for form in LARGER_FORMS {
            let (cv, texts, _) = drawn_on(fonts, form, under(alarm.clone()));
            let at = format!("{}x{} at {}", form.0, form.1, form.2);
            let lines: Vec<&TextAt> = texts.iter().filter(|t| t.2 == BODY && t.5 == ON_DARK && t.4 != "\u{77e5}\u{9053}\u{4e86}").collect();
            let shown: Vec<String> = lines.iter().map(|t| t.4.clone()).collect();
            assert!(drawn_whole(&shown, text).is_some(), "{at}: {shown:?}");
            for (x, y, size, face, t, _) in &lines {
                assert!(*x >= PAD - 0.01 && x + cv.measure(*face, *size, t) <= cv.w - PAD + 0.01, "{at}: {t:?} at {x}");
                assert!(y + 16.0 <= cv.h - SOFT_H - 36.0 + 0.01, "{at}: {t:?} at {y}, under the button at {}", cv.h - SOFT_H - 36.0);
            }
        }
        let call = serde_json::json!({"kind": "incoming", "title": "Zhang San", "lines": ["Video call invitation", format!("From \u{201c}{}\u{201d}", "Chat ".repeat(20))], "choices": ["Answer", "Decline"]});
        let (_, texts, _) = drawn_on(fonts, LARGER_FORMS[0], under(call));
        assert!(texts.iter().any(|t| t.2 == BODY && t.4.starts_with("From") && t.4.ends_with('\u{2026}')), "an incoming call's line is wrapped");
    }

    // A menu's entries that do not fit beside their keys (the card wallet's
    // on standby at Large text's larger step) wrap onto more lines, those
    // after the first indented, each entry whole, its place to touch and
    // its highlight as high as its lines, the menu above the soft keys;
    // where they fit, each is one row as before.
    #[test]
    fn a_menus_entries_wrap_whole() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let entries = [format!("{PAY}\u{4ea4}\u{901a}\u{5361} \u{b7} {PAY}"), format!("{PAY}\u{4ed8}\u{6b3e} \u{b7} \u{89e3}\u{9501}\u{540e}\u{4ed8}\u{6b3e}")];
        let menu = serde_json::json!({"kind": "menu", "title": "\u{5361}\u{5305}", "items": [{"text": entries[0], "key": "1", "sel": true}, {"text": entries[1], "key": "2"}]});
        for (n, form) in LARGER_FORMS.iter().enumerate() {
            let (cv, texts, st) = drawn_on(fonts, *form, under(menu.clone()));
            let (bx, by, bw, bh) = st.drawn.overlay.expect("a menu").0;
            let at = format!("{}x{} at {}", form.0, form.1, form.2);
            assert!(by + bh <= cv.h - SOFT_H + 0.01, "{at}: the menu {by}+{bh} over the soft keys");
            for (i, e) in entries.iter().enumerate() {
                let Some(&((_, py, _, ph), _)) = st.drawn.picks.iter().find(|(_, p)| *p == Pick::Item(i)) else { panic!("{at}: no place to touch entry {i}") };
                let lines: Vec<&TextAt> = texts.iter().filter(|t| t.2 == BODY && t.0 >= bx && t.0 < bx + bw && t.1 >= py && t.1 < py + ph).collect();
                let shown: Vec<String> = lines.iter().map(|t| t.4.clone()).collect();
                let starts = drawn_whole(&shown, e).unwrap_or_else(|| panic!("{at}: entry {i} not whole: {shown:?}"));
                assert_eq!(starts.len(), lines.len(), "{at}: entry {i}: {shown:?}");
                assert!(n > 0 || lines.len() > 1, "{at}: entry {i} on one line: {shown:?}");
                for (j, (x, y, size, face, t, _)) in lines.iter().enumerate() {
                    assert!(y + 15.0 <= py + ph + 0.01, "{at}: {t:?} at {y} past entry {i}'s place {py}+{ph}");
                    assert!(x + cv.measure(*face, *size, t) <= bx + bw - 10.0, "{at}: {t:?} into the key's column");
                    assert_eq!(*x, bx + 10.0 + if j == 0 { 0.0 } else { ENTRY_INDENT }, "{at}: {t:?}");
                }
            }
        }
    }

    // A row that wraps (Node::wrap: the pay sample's transfer, a
    // notification's text in the notification center) shows its title and
    // subtitle whole on each form factor at both sizes, as high as its
    // lines, the rows after it moved down; a row that does not wrap
    // (Settings' subtitles, 26-design-system.md §6) is still cut with "…".
    #[test]
    fn a_wrapping_row_shows_its_title_and_subtitle_whole() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let transfer = "\u{8f6c}\u{8d26}\u{7ed9} 13800000000";
        let report = "\u{95ee}\u{9898}\u{62a5}\u{544a}\u{7559}\u{5728}\u{624b}\u{673a}\u{4e0a}\u{ff0c}\u{4ec0}\u{4e48}\u{90fd}\u{6ca1}\u{6709}\u{53d1}\u{51fa}\u{53bb}\u{3002}\u{53ef}\u{4ee5}\u{5b58}\u{5230}\u{300c}\u{6587}\u{4ef6}\u{300d}\u{ff08}\u{4f60}\u{4fe1}\u{4efb}\u{7684}\u{7535}\u{8111}\u{7ecf} USB \u{53d6}\u{5f97}\u{5230}\u{ff09}\u{6216}\u{5206}\u{4eab}\u{51fa}\u{53bb}\u{3002}";
        let setting = "Ask before an app uses the camera, the microphone or where the phone is";
        let page = |rows: serde_json::Value| serde_json::json!({"screen": "a/list", "title": "T", "focus": 0, "soft": ["", "", ""], "body": rows});
        let pay = serde_json::json!({"kind": "item", "id": "t", "title": transfer, "subtitle": "12-18 10:00", "trailing": "-\u{a5}0.01", "wrap": true, "focused": true});
        let note = serde_json::json!({"kind": "item", "id": "r", "icon": "R", "title": "\u{95ee}\u{9898}\u{62a5}\u{544a} \u{b7} \u{95ee}\u{9898}\u{62a5}\u{544a}\u{5df2}\u{4fdd}\u{5b58}", "subtitle": report, "trailing": "10:08", "wrap": true, "focused": true});
        let plain = serde_json::json!({"kind": "item", "id": "s", "title": "Privacy", "subtitle": setting});
        for (n, form) in LARGER_FORMS.iter().enumerate() {
            let at = format!("{}x{} at {}", form.0, form.1, form.2);
            for (row, t) in [(&pay, transfer), (&note, report)] {
                let (_, texts, st) = drawn_on(fonts, *form, page(serde_json::json!([row, plain])));
                let shown: Vec<String> = texts.iter().map(|t| t.4.clone()).collect();
                assert!(drawn_whole(&shown, t).is_some(), "{at}: {t:?} not whole: {shown:?}");
                let rows = &st.drawn.nodes;
                assert!(rows[0].1 >= 36.0 && rows[1].0 >= rows[0].0 + rows[0].1, "{at}: {t:?}: rows over each other: {rows:?}");
                if n == 0 {
                    assert!(rows[0].1 > 36.0, "{at}: {t:?} on one line: {rows:?}");
                    assert!(shown.iter().any(|s| s.ends_with('\u{2026}') && setting.starts_with(s.trim_end_matches('\u{2026}'))), "{at}: Settings' subtitle not cut: {shown:?}");
                }
            }
        }
    }

    // The line under a viewfinder naming the app that scans (with spans)
    // wraps where one line does not hold it, whole on each form factor at
    // both sizes, no line starting inside the app's name, inside the
    // screen's padding. Before, it was one line, cut at the screen's edge.
    #[test]
    fn a_viewfinders_quoted_line_wraps_whole() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let line = format!("\u{5c06}\u{4e8c}\u{7ef4}\u{7801}\u{653e}\u{5165}\u{53d6}\u{666f}\u{6846} \u{b7} \u{300c}{PAY}\u{300d}\u{8bf7}\u{6c42}");
        let span = span_in(&line, PAY);
        let scan = serde_json::json!({"kind": "scan", "title": "\u{626b}\u{4e00}\u{626b} \u{b7} \u{7cfb}\u{7edf}\u{76f8}\u{673a}", "lines": [line], "quotes": [{"line": 0, "keep": 3, "spans": [span]}],
            "footer": ["\u{5e94}\u{7528}\u{53ea}\u{4f1a}\u{6536}\u{5230}\u{8bc6}\u{522b}\u{7ed3}\u{679c}\u{ff0c}\u{62ff}\u{4e0d}\u{5230}\u{753b}\u{9762}", "\u{8fd4}\u{56de}\u{952e}\u{53d6}\u{6d88}"]});
        for form in LARGER_FORMS {
            let (cv, texts, _) = drawn_on(fonts, form, under(scan.clone()));
            let at = format!("{}x{} at {}", form.0, form.1, form.2);
            let notes: Vec<&TextAt> = texts.iter().filter(|t| t.2 == CAPTION && t.5 == pal().dim).collect();
            let shown: Vec<String> = notes.iter().map(|t| t.4.clone()).collect();
            let starts = drawn_whole(&shown, &line).unwrap_or_else(|| panic!("{at}: not whole: {shown:?}"));
            assert!(starts[1..].iter().all(|s| !(span[0]..span[1]).contains(s)), "{at}: a line starts inside the app's name: {shown:?}");
            for (x, _, size, face, t, _) in &notes {
                assert!(x + cv.measure(*face, *size, t) <= cv.w - PAD + 0.01, "{at}: {t:?} at {x}");
            }
        }
    }

    /// A frame of v's JSON with look as its appearance (null: none).
    fn looking(mut v: serde_json::Value, look: serde_json::Value) -> Frame {
        if !look.is_null() {
            v["appearance"] = look;
        }
        serde_json::from_value(v).unwrap()
    }

    fn idle_page(time: &str, theme: &str) -> serde_json::Value {
        serde_json::json!({"screen": "system/sys.idle", "theme": theme, "status": {"time": time, "battery": 80, "signal": 3}, "soft": ["Menu", "", "Contacts"],
            "idle": {"time": time, "date": "Wed 16 Dec", "operator": "Kario", "lines": ["1 missed call"], "hint": "Press Menu"}})
    }

    fn list_page(theme: &str) -> serde_json::Value {
        let body: Vec<_> = (0..4).map(|i| serde_json::json!({"kind": "item", "title": format!("Row {i}"), "subtitle": "Kario settings", "focused": i == 1})).collect();
        serde_json::json!({"screen": "a/list", "title": "Settings", "theme": theme, "focus": 1, "status": {"time": "10:08", "battery": 80}, "soft": ["Options", "Open", "Back"], "body": body})
    }

    fn grid_page(theme: &str) -> serde_json::Value {
        let tiles: Vec<_> = (0..6).map(|i| serde_json::json!({"title": format!("App {i}"), "icon": "A", "focused": i == 1})).collect();
        serde_json::json!({"screen": "system/sys.menu", "title": "Menu", "theme": theme, "focus": 0, "status": {"time": "10:08", "battery": 80},
            "body": [{"kind": "grid", "columns": 3, "sel": 1, "focused": true, "tiles": tiles}]})
    }

    fn with_overlay(mut v: serde_json::Value, o: serde_json::Value) -> serde_json::Value {
        v["overlay"] = o;
        v
    }

    fn options_menu(sel: usize) -> serde_json::Value {
        serde_json::json!({"kind": "menu", "title": "Options", "items": [{"text": "Copy", "sel": sel == 0}, {"text": "Forward", "sel": sel == 1}, {"text": "Delete", "sel": sel == 2}]})
    }

    fn confirm_dialog() -> serde_json::Value {
        serde_json::json!({"kind": "confirm", "title": "Delete?", "lines": ["It cannot be undone"], "choices": ["Cancel", "Delete"], "choice": 1})
    }

    fn shot(fonts: &'static crate::canvas::Fonts, f: &Frame, st: &mut State) -> Canvas {
        let mut cv = Canvas::new(240, 320, 1.0, fonts);
        draw(&mut cv, f, st);
        cv
    }

    fn rgb(cv: &Canvas, x: f32, y: f32) -> Rgb {
        let c = cv.pm.pixel((x * cv.s) as u32, (y * cv.s) as u32).unwrap();
        Rgb(c.red(), c.green(), c.blue())
    }

    // Appearance at its defaults is no appearance (the Shell sends none
    // then): each screen draws byte for byte as before it existed.
    #[test]
    fn appearance_at_its_defaults_draws_as_none() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let defaults = serde_json::json!({"accent": "", "icons": "", "clock": "", "wallpaper": "", "transition": "", "spring": false, "blur": false, "parallax": false});
        for v in [idle_page("10:08", ""), list_page(""), grid_page("light"), with_overlay(list_page(""), options_menu(1)), with_overlay(list_page("amber"), confirm_dialog())] {
            let plain = shot(fonts, &looking(v.clone(), serde_json::Value::Null), &mut State::default());
            let looked = shot(fonts, &looking(v.clone(), defaults.clone()), &mut State::default());
            assert!(plain.pm == looked.pm, "{}: the defaults changed the picture", v["screen"]);
        }
        set_palette("", "", false);
    }

    // True black: the page and the bars are black. Terminal: text measured
    // and drawn monospaced, corners square, rules under the title and over
    // the soft keys; the next frame of another theme as ever. An accent
    // colours the accent and the focused row, high contrast going over it.
    #[test]
    fn the_new_themes_and_the_accents() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let none = serde_json::Value::Null;
        let mut st = State::default();
        let oled = shot(fonts, &looking(list_page("oled"), none.clone()), &mut st);
        for (x, y, what) in [(2.0, 2.0, "the status bar"), (1.0, 318.0, "the soft keys' bar"), (120.0, 290.0, "the page")] {
            assert_eq!(rgb(&oled, x, y), Rgb(0, 0, 0), "true black: {what}");
        }
        let term = shot(fonts, &looking(list_page("terminal"), none.clone()), &mut st);
        assert!(crate::canvas::terminal());
        assert_eq!(term.measure(Face::Sans, BODY, "iiWW"), term.measure(Face::Mono, BODY, "iiWW"), "terminal: monospaced");
        assert_eq!(rgb(&term, 230.0, STATUS_H + TITLE_H - 3.0), pal().line, "terminal: the title's rule");
        assert_eq!(rgb(&term, 120.0, 320.0 - SOFT_H), pal().line, "terminal: the soft keys' rule");
        let (y, _) = st.drawn.nodes[1];
        assert_eq!(rgb(&term, PAD, y), pal().focus, "terminal: the focused row's corner square");
        let dark = shot(fonts, &looking(list_page(""), none.clone()), &mut st);
        assert!(!crate::canvas::terminal());
        assert_ne!(dark.measure(Face::Sans, BODY, "iiWW"), dark.measure(Face::Mono, BODY, "iiWW"));
        assert_ne!(rgb(&dark, PAD, st.drawn.nodes[1].0), pal().focus, "dark: the row's corner round");
        let pink = shot(fonts, &looking(list_page(""), serde_json::json!({"accent": "pink"})), &mut st);
        assert_eq!(pal(), accented(DARK, "pink"));
        assert_eq!(rgb(&pink, 120.0, st.drawn.nodes[1].0 + 2.0), pal().focus, "the focused row in the accent's tint");
        assert_ne!(pink.pm, dark.pm);
        let mut v = list_page("light");
        v["contrast"] = serde_json::json!(true);
        shot(fonts, &looking(v, serde_json::json!({"accent": "pink"})), &mut st);
        assert_eq!(pal(), high_contrast(accented(LIGHT, "pink")), "high contrast over the accent");
        set_palette("", "", false);
    }

    // The standby clocks: big digits (the default), flip cards, a dial,
    // or the time alone without the operator; a dial with no time it can
    // set its hands to shows the digits.
    #[test]
    fn the_standby_clocks() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let pic = |clock: &str, time: &str| shot(fonts, &looking(idle_page(time, ""), serde_json::json!({"clock": clock})), &mut State::default()).pm;
        let all: Vec<Pixmap> = ["", "flip", "analog", "minimal"].iter().map(|c| pic(c, "10:08")).collect();
        for i in 0..all.len() {
            for j in i + 1..all.len() {
                assert!(all[i] != all[j], "clocks {i} and {j} look the same");
            }
        }
        assert!(pic("analog", "--:--") == pic("", "--:--"), "no time for the hands: the digits");
        let uniform = |pm: &Pixmap, y: u32| {
            let row = &pm.data()[(y * 240 * 4) as usize..((y + 1) * 240 * 4) as usize];
            row.as_chunks::<4>().0.iter().all(|p| p == &row[..4])
        };
        let operator = (STATUS_H + 18.0) as u32;
        assert!(!uniform(&all[0], operator) && uniform(&all[3], operator), "the operator's line: drawn, but not with the minimal clock");
        assert_eq!((clock_hands("9:41"), clock_hands("21:05"), clock_hands("9:41 PM"), clock_hands("25:00"), clock_hands("--:--")), (Some((9, 41)), Some((21, 5)), Some((9, 41)), None, None));
    }

    // The standby wallpapers: the theme's gradient (the default) or one
    // colour of it; animated, the gradient with the accent's wave and glow
    // moving on a live display with standard motion, a step every WALL_MS
    // at most, from where a snapshot draws it; reduced or off it holds
    // there and wakes nothing; on no standby screen it wakes nothing.
    #[test]
    fn the_standby_wallpapers() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let mut st = State::default();
        let grad = shot(fonts, &looking(idle_page("10:08", ""), serde_json::Value::Null), &mut st);
        let solid = shot(fonts, &looking(idle_page("10:08", ""), serde_json::json!({"wallpaper": "solid"})), &mut st);
        assert_ne!(rgb(&grad, 1.0, 20.0), rgb(&grad, 1.0, 290.0), "a gradient");
        assert_eq!(rgb(&solid, 1.0, 20.0), rgb(&solid, 1.0, 290.0), "one colour");
        assert_eq!(rgb(&solid, 1.0, 20.0), pal().idle.0);
        let animated = |motion: &str| {
            let mut v = idle_page("10:08", "");
            v["motion"] = serde_json::json!(motion);
            looking(v, serde_json::json!({"wallpaper": "animated"}))
        };
        let t0 = Instant::now();
        let mut st = State { now: Some(t0), ..State::default() };
        let first = shot(fonts, &animated(""), &mut st).pm;
        let tick = next_tick(&st, t0).expect("it steps on");
        assert!(tick > t0 && tick <= t0 + WALL_STEP, "a step every WALL_MS at most: {:?}", tick - t0);
        st.now = Some(t0 + Duration::from_millis(3000));
        assert!(shot(fonts, &animated(""), &mut st).pm != first, "it moved");
        assert!(shot(fonts, &animated(""), &mut State::default()).pm == first, "a snapshot draws its start");
        assert!(first != grad.pm, "the accent's wave and glow");
        for motion in ["reduced", "off"] {
            let mut st = State { now: Some(t0), ..State::default() };
            let held = shot(fonts, &animated(motion), &mut st).pm;
            assert!(st.wall.is_none() && next_tick(&st, t0).is_none(), "{motion}: it wakes for nothing");
            assert!(held == shot(fonts, &animated(motion), &mut State::default()).pm, "{motion}: at its start");
        }
        let mut st = State { now: Some(t0), ..State::default() };
        shot(fonts, &looking(list_page(""), serde_json::json!({"wallpaper": "animated"})), &mut st);
        assert!(st.wall.is_none() && next_tick(&st, t0).is_none(), "no standby screen: nothing wakes");
    }

    // An app's glyph on a square tile (the default), a round one, or tinted
    // on the page, each its own picture.
    #[test]
    fn the_icon_styles() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let pic = |icons: &str| shot(fonts, &looking(grid_page(""), serde_json::json!({"icons": icons})), &mut State::default()).pm;
        let (tile, round, tinted) = (pic(""), pic("round"), pic("tinted"));
        assert!(tile != round && tile != tinted && round != tinted);
        assert!(pic("sparkly") == tile, "a style not known: the default");
    }

    // Blur behind a menu or dialog (Appearance › Blur): the page under it
    // soft under a light tint of the page's colour, not dimmed; live it is
    // worked out once and kept while the page stays (the menu's focus
    // moving blurs nothing again), let go of with nothing over the page;
    // as recorded it is what a snapshot draws. None under a menu at its
    // row nor under an incoming call.
    #[test]
    fn blur_behind_menus_and_dialogs() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let over = |o: serde_json::Value, blur: bool| looking(with_overlay(list_page(""), o), serde_json::json!({"blur": blur}));
        let dimmed = shot(fonts, &over(options_menu(0), false), &mut State::default()).pm;
        let mut st = State::default();
        let soft = shot(fonts, &over(options_menu(0), true), &mut st).pm;
        assert!(st.backdrop.is_some() && dimmed != soft);
        let edge = |pm: &Pixmap| {
            (40..70u32)
                .flat_map(|y| (1..239u32).map(move |x| (x, y)))
                .map(|(x, y)| {
                    let (a, b) = (pm.pixel(x - 1, y).unwrap(), pm.pixel(x, y).unwrap());
                    a.red().abs_diff(b.red()).max(a.green().abs_diff(b.green())).max(a.blue().abs_diff(b.blue()))
                })
                .max()
                .unwrap()
        };
        assert!(edge(&soft) * 3 < edge(&dimmed), "the rows under the menu soft: edges of {} against {} dimmed", edge(&soft), edge(&dimmed));
        let dialog = shot(fonts, &over(confirm_dialog(), true), &mut State::default()).pm;
        assert!(dialog != shot(fonts, &over(confirm_dialog(), false), &mut State::default()).pm, "behind a dialog too");
        let mut live = State::default();
        let recorded = |f: &Frame, st: &mut State| {
            let mut cv = Canvas::recording(240, 320, 1.0, fonts);
            draw(&mut cv, f, st);
            cv
        };
        let cv = recorded(&over(options_menu(0), true), &mut live);
        assert!(cv.drawn().unwrap() == soft, "as recorded, as a snapshot draws it");
        let kept = live.backdrop.clone().expect("kept").1;
        recorded(&over(options_menu(1), true), &mut live);
        assert!(Rc::ptr_eq(&kept, &live.backdrop.as_ref().expect("kept").1), "the menu's focus moved: blurred again");
        recorded(&looking(list_page(""), serde_json::json!({"blur": true})), &mut live);
        assert!(live.backdrop.is_none(), "nothing over the page: let go of");
        let mut anchored = options_menu(0);
        anchored["anchor"] = serde_json::json!(1);
        let incoming = serde_json::json!({"kind": "incoming", "title": "Zhang San", "lines": ["Mobile"], "choices": ["Answer", "Decline"], "phase": 0.0});
        for o in [anchored, incoming] {
            let (a, b) = (shot(fonts, &over(o.clone(), false), &mut State::default()).pm, shot(fonts, &over(o.clone(), true), &mut State::default()).pm);
            assert!(a == b, "{}: no blur", o["kind"]);
        }
    }

    // A menu rising over the page blurred ends on the frame with it up:
    // the page blurred alone (backdrop_layer) laid over the page is that
    // frame above the menu, the status bar left clear.
    #[test]
    fn a_menu_rises_over_the_frames_blur() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let blur = serde_json::json!({"blur": true});
        let mut st = State::default();
        let page = shot(fonts, &looking(list_page(""), blur.clone()), &mut st).pm;
        assert!(backdrop_layer(&st, 240, 320, 1.0, fonts).is_none() && backdrop_key(&st).is_none(), "nothing over the page");
        let up = shot(fonts, &looking(with_overlay(list_page(""), options_menu(0)), blur), &mut st).pm;
        let layer = backdrop_layer(&st, 240, 320, 1.0, fonts).expect("the page blurred");
        assert_eq!(backdrop_key(&st), st.backdrop.as_ref().map(|b| b.0));
        let row = 240 * 4;
        assert!(layer.data()[..16 * row].iter().all(|&b| b == 0), "clear over the status bar");
        let mut base = page.data().to_vec();
        crate::canvas::over(&mut base, layer.data());
        let (pn, _, _) = overlay_panel(&st, 1.0).expect("a menu");
        assert!(pn.y0 > 100 && base[..pn.y0 * row] == up.data()[..pn.y0 * row], "above the menu: the frame with it up");
    }

    // Springy (Appearance › Motion): the highlight and the scroll go past
    // their target and back, resting on it after SPRING_STRETCH times
    // their time; not springy, spring_to is retarget to the bit.
    #[test]
    fn a_springy_ease_goes_past_and_back() {
        let t0 = Instant::now();
        let ms = |n: f32| Some(t0 + Duration::from_micros((n * 1000.0) as u64));
        let mut plain = Ease::default();
        plain.jump(0.0);
        plain.retarget(100.0, ms(0.0), FOCUS_MS);
        let mut off = Ease::default();
        off.jump(0.0);
        off.spring_to(100.0, ms(0.0), FOCUS_MS);
        assert!((0..=110).all(|n| off.value(ms(n as f32)).to_bits() == plain.value(ms(n as f32)).to_bits()), "not springy: as ever");
        crate::motion::set_spring(true);
        let mut e = Ease::default();
        e.jump(0.0);
        e.spring_to(100.0, ms(0.0), FOCUS_MS);
        crate::motion::set_spring(false);
        let end = FOCUS_MS * crate::motion::SPRING_STRETCH;
        let peak = (0..end as u32).map(|n| e.value(ms(n as f32))).fold(0.0, f32::max);
        assert!(peak > 103.0 && peak < 112.0, "past the target to {peak}");
        assert!(e.running(ms(end - 1.0)) && !e.running(ms(end + 0.5)));
        assert_eq!(e.value(ms(end + 0.5)), 100.0, "resting on it");
    }

    /// The ops frame f records at 240x320, the body's rows' among them.
    fn recorded_ops(fonts: &'static crate::canvas::Fonts, f: &Frame, st: &mut State) -> Vec<crate::canvas::Op> {
        let mut cv = Canvas::recording(240, 320, 1.0, fonts);
        draw(&mut cv, f, st);
        let mut out = Vec::new();
        for r in cv.take() {
            match r.op {
                crate::canvas::Op::Body(b) => out.extend(b.list.iter().map(|o| o.op.clone())),
                op => out.push(op),
            }
        }
        out
    }

    /// Frame f drawn live at 0 s, then every 10 ms from 1 s with OK held
    /// down until 1.2 s and up until 1.4 s: the width `size` finds in what
    /// each draw records, at rest before, held, let go; and the state.
    fn pressed_widths(fonts: &'static crate::canvas::Fonts, f: &Frame, size: impl Fn(&[crate::canvas::Op]) -> f32) -> (f32, Vec<f32>, Vec<f32>, State) {
        let t0 = Instant::now();
        let mut st = State { now: Some(t0), ..State::default() };
        let rest = size(&recorded_ops(fonts, f, &mut st));
        assert!(press(&mut st, f, true), "{}: OK down, a frame due", f.screen);
        let at = |ms: u64, st: &mut State| {
            st.now = Some(t0 + Duration::from_millis(ms));
            size(&recorded_ops(fonts, f, st))
        };
        let held = (1000..1200).step_by(10).map(|ms| at(ms, &mut st)).collect();
        assert!(press(&mut st, f, false), "{}: OK up, a frame due", f.screen);
        let up = (1200..=1400).step_by(10).map(|ms| at(ms, &mut st)).collect();
        (rest, held, up, st)
    }

    /// What pressed_widths found: at rest as OK went down, shrunk past
    /// PRESS_SQUASH and back to it while held, past its size and back to
    /// it exactly once let go.
    fn squashed_and_back(what: &str, (rest, held, up): (f32, &[f32], &[f32])) {
        let k = 1.0 - crate::motion::PRESS_SQUASH;
        assert_eq!(held[0], rest, "{what}: at rest as OK goes down");
        assert!(held.iter().copied().fold(rest, f32::min) < rest * k - 0.05, "{what}: past PRESS_SQUASH on the spring: {held:?}");
        assert!((held[19] - rest * k).abs() < 1e-3, "{what}: held, PRESS_SQUASH smaller: {held:?}");
        assert!(up.iter().copied().fold(rest, f32::max) > rest + 0.05, "{what}: let go, past its size on the spring: {up:?}");
        assert_eq!(up[20], rest, "{what}: let go, at rest");
    }

    // Springy (Appearance › Motion, 37-motion.md §4): OK held, the focused
    // row is drawn shrunk about its middle by PRESS_SQUASH, there on the
    // spring, its title moved in with it (whole pixels, the same size), the
    // other rows and the layout as they were, and a snapshot meanwhile
    // draws it at rest; let go, it springs back past its size to rest, as
    // before, nothing more due. Not springy (spring off, motion reduced or
    // off) it stays at rest, and the focus moved on lets it go at once.
    // Before, it never moved.
    #[test]
    fn ok_held_squashes_the_focused_row() {
        use crate::canvas::Op;
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let page = |motion: &str, spring: bool, focus: usize| {
            let mut v = list_page("");
            v["motion"] = serde_json::json!(motion);
            v["focus"] = serde_json::json!(focus);
            for i in 0..4 {
                v["body"][i]["focused"] = serde_json::json!(i == focus);
            }
            looking(v, serde_json::json!({"spring": spring}))
        };
        let row = |ops: &[Op]| ops.iter().find_map(|o| if let Op::Round { w, c, r, .. } = o { (*c == pal().focus && *r > 5.0).then_some(*w) } else { None }).expect("the focused row");
        let titles = |ops: &[Op]| -> Vec<(i32, i32)> { (0..4).map(|i| ops.iter().find_map(|o| if let Op::Text { text, moved, .. } = o { (*text == format!("Row {i}")).then_some(*moved) } else { None }).expect("a title")).collect() };
        let f = page("", true, 1);
        let (rest, held, up, mut st) = pressed_widths(fonts, &f, row);
        squashed_and_back("the row", (rest, &held, &up));
        assert!(!animating(&st), "at rest, nothing due");
        let hash = |ops: &[Op]| ops.iter().map(Op::hash).collect::<Vec<_>>();
        let later = Instant::now() + Duration::from_secs(9);
        let mut never = State { now: Some(Instant::now()), ..State::default() };
        recorded_ops(fonts, &f, &mut never);
        (st.now, never.now) = (Some(later), Some(later));
        assert!(hash(&recorded_ops(fonts, &f, &mut st)) == hash(&recorded_ops(fonts, &f, &mut never)), "let go, as never pressed");

        let t0 = Instant::now();
        let at = |ms: u64| Some(t0 + Duration::from_millis(ms));
        let mut st = State { now: at(0), ..State::default() };
        let ops = recorded_ops(fonts, &f, &mut st);
        let laid = st.layout.clone();
        assert_eq!(titles(&ops), [(0, 0); 4]);
        press(&mut st, &f, true);
        st.now = at(1000);
        recorded_ops(fonts, &f, &mut st);
        st.now = at(1300);
        let ops = recorded_ops(fonts, &f, &mut st);
        let t = titles(&ops);
        assert!(t[1].0 > 0 && t[1].1 >= 0 && t[0] == (0, 0) && t[2] == (0, 0) && t[3] == (0, 0), "its title moved in with it, the others not: {t:?}");
        assert!(ops.iter().any(|o| matches!(o, Op::Text { text, size, .. } if text == "Row 1" && *size == TITLE)), "its title at its size");
        assert_eq!(st.layout, laid, "the layout as it was");
        st.now = None;
        assert_eq!(row(&recorded_ops(fonts, &f, &mut st)), rest, "a snapshot meanwhile: at rest");
        st.now = at(1320);
        assert_eq!(row(&recorded_ops(fonts, &f, &mut st)), rest * (1.0 - crate::motion::PRESS_SQUASH), "still held after it");
        st.now = at(1330);
        let ops = recorded_ops(fonts, &page("", true, 2), &mut st);
        assert!(st.press.is_none() && titles(&ops) == [(0, 0); 4], "the focus moved on: let go at once");

        for (motion, spring) in [("", false), ("reduced", true), ("off", true)] {
            let g = page(motion, spring, 1);
            let mut st = State { now: at(0), ..State::default() };
            let rest = row(&recorded_ops(fonts, &g, &mut st));
            assert!(!press(&mut st, &g, true), "motion {motion:?}, spring {spring}: nothing due");
            for ms in [1000, 1050, 1100] {
                st.now = at(ms);
                let ops = recorded_ops(fonts, &g, &mut st);
                assert!(row(&ops) == rest && titles(&ops) == [(0, 0); 4], "motion {motion:?}, spring {spring}: at rest at {ms} ms");
            }
            assert!(!animating(&st));
        }
        set_palette("", "", false);
    }

    // Springy: OK held on a grid's tile, a menu's entry chosen and a
    // dialog's button chosen draws that shrunk and springs it back as on a
    // row; what OK does not confirm (the row under the menu, the dialog's
    // other button) stays as it is. Before, nothing moved.
    #[test]
    fn ok_held_squashes_a_tile_an_entry_and_a_button() {
        use crate::canvas::Op;
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        let springy = serde_json::json!({"spring": true});
        let width = |ops: &[Op], colour: Rgb, r: std::ops::Range<f32>| ops.iter().find_map(|o| if let Op::Round { w, c, r: rr, .. } = o { (*c == colour && r.contains(rr)).then_some(*w) } else { None });
        let grid = looking(grid_page(""), springy.clone());
        let (rest, held, up, _) = pressed_widths(fonts, &grid, |ops| width(ops, pal().accent, 6.5..8.0).expect("the tile's highlight"));
        squashed_and_back("the tile", (rest, &held, &up));

        let menu = looking(with_overlay(list_page(""), options_menu(1)), springy.clone());
        let (rest, held, up, _) = pressed_widths(fonts, &menu, |ops| width(ops, pal().focus, 3.0..5.0).expect("the entry"));
        squashed_and_back("the entry", (rest, &held, &up));
        let (rest, held, up, _) = pressed_widths(fonts, &menu, |ops| width(ops, pal().focus, 5.5..7.0).expect("the row under"));
        assert!(held.iter().chain(&up).all(|w| *w == rest), "the row under the menu as it is");

        let dialog = looking(with_overlay(list_page(""), confirm_dialog()), springy);
        let (rest, held, up, _) = pressed_widths(fonts, &dialog, |ops| width(ops, pal().ok, 11.0..13.0).expect("the button chosen"));
        squashed_and_back("the button", (rest, &held, &up));
        let (rest, held, up, _) = pressed_widths(fonts, &dialog, |ops| width(ops, pal().card, 11.0..13.0).expect("the other button"));
        assert!(held.iter().chain(&up).all(|w| *w == rest), "the dialog's other button as it is");
        set_palette("", "", false);
    }

    // `PAINT_LOOKS=<dir> cargo test --release appearance_looks -- --ignored`:
    // each Appearance option drawn at the product's screen (480x640, scale
    // 2) beside the default, as PNGs for the owner to judge (26-design-
    // system.md §8): themes, accents, icons, clocks, wallpapers, blur, and
    // the transitions' steps on the CPU.
    #[test]
    #[ignore]
    fn appearance_looks() {
        let Ok(dir) = std::env::var("PAINT_LOOKS") else { return };
        let Ok(fonts) = crate::canvas::Fonts::load() else { return };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        std::fs::create_dir_all(&dir).unwrap();
        let save = |name: &str, f: &Frame, st: &mut State| {
            let mut cv = Canvas::new(480, 640, 2.0, fonts);
            draw(&mut cv, f, st);
            cv.pm.save_png(format!("{dir}/{name}.png")).unwrap();
            cv.pm
        };
        let none = serde_json::Value::Null;
        for t in ["", "light", "retro", "amber", "oled", "terminal"] {
            let t_name = if t.is_empty() { "dark" } else { t };
            for (screen, v) in [("idle", idle_page("10:08", t)), ("list", list_page(t)), ("menu", grid_page(t)), ("options", with_overlay(list_page(t), options_menu(1)))] {
                save(&format!("theme-{t_name}-{screen}"), &looking(v, none.clone()), &mut State::default());
            }
        }
        for (a, _) in ACCENTS {
            save(&format!("accent-{a}-list"), &looking(list_page(""), serde_json::json!({"accent": a})), &mut State::default());
            save(&format!("accent-{a}-light-list"), &looking(list_page("light"), serde_json::json!({"accent": a})), &mut State::default());
        }
        for i in ["", "round", "tinted"] {
            save(&format!("icons-{}-menu", if i.is_empty() { "tile" } else { i }), &looking(grid_page(""), serde_json::json!({"icons": i})), &mut State::default());
        }
        for c in ["", "flip", "analog", "minimal"] {
            save(&format!("clock-{}-idle", if c.is_empty() { "digits" } else { c }), &looking(idle_page("10:08", ""), serde_json::json!({"clock": c})), &mut State::default());
        }
        for w in ["", "solid", "animated"] {
            save(&format!("wallpaper-{}-idle", if w.is_empty() { "gradient" } else { w }), &looking(idle_page("10:08", ""), serde_json::json!({"wallpaper": w})), &mut State::default());
        }
        let t0 = Instant::now();
        let mut st = State { now: Some(t0), ..State::default() };
        save("wallpaper-animated-0s-live", &looking(idle_page("10:08", ""), serde_json::json!({"wallpaper": "animated"})), &mut st);
        st.now = Some(t0 + Duration::from_secs(6));
        save("wallpaper-animated-6s-live", &looking(idle_page("10:08", ""), serde_json::json!({"wallpaper": "animated"})), &mut st);
        for b in [false, true] {
            let name = if b { "on" } else { "off" };
            save(&format!("blur-{name}-menu"), &looking(with_overlay(list_page(""), options_menu(1)), serde_json::json!({"blur": b})), &mut State::default());
            save(&format!("blur-{name}-dialog"), &looking(with_overlay(list_page("light"), confirm_dialog()), serde_json::json!({"blur": b})), &mut State::default());
        }
        let mut st = State::default();
        let old = save("transition-from", &looking(idle_page("10:08", ""), none.clone()), &mut st);
        let back = idle_backdrop(&st, 480, 640, 2.0, fonts).unwrap();
        let new = save("transition-to", &looking(list_page(""), none.clone()), &mut st);
        let (top, bottom) = page_rows(&st, 2.0);
        use crate::motion::{Kind, Plan};
        let plans = [
            ("slide", Plan::Slide { kind: Kind::Push, top, bottom }),
            ("fade", Plan::Fade { top, bottom }),
            ("zoom-cpu", Plan::Zoom { kind: Kind::Push, top, bottom, from: crate::motion::zoom_from(480, top, bottom), r: 12 }),
            ("flip-cpu", Plan::Flip { kind: Kind::Push, top, bottom }),
            ("parallax-cpu", Plan::Parallax { kind: Kind::Push, top, bottom }),
        ];
        let mut out = new.clone();
        for (name, plan) in plans {
            let made = plan.made_over(Vec::new(), old.data(), new.data(), Some(back.data()), 480);
            for p in [0.3, 0.6] {
                plan.step(out.data_mut(), old.data(), new.data(), &made, 480, p);
                out.save_png(format!("{dir}/transition-{name}-{}.png", (p * 100.0) as u32)).unwrap();
            }
        }
        set_palette("", "", false);
    }

    // A web page showing an element full screen (`fullscreen`, the Shell's
    // webfull.go) is drawn alone on the whole panel: no status bar, title or
    // soft keys; its layout is a body of the panel's size with the page at
    // its top left, and a touch where the status bar and the soft keys were
    // is on the page. The same frame without `fullscreen` has its bars.
    // Before, no frame drew anything of an app's over the status bar.
    #[test]
    fn a_page_full_screen_has_the_whole_panel() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static crate::canvas::Fonts = Box::leak(Box::new(fonts));
        // 3 × 4 red pixels: fitted into 240 × 320 they fill it.
        let page = |full: bool| {
            serde_json::json!({"screen": "com.phone.browser/page", "title": "Video", "focus": 0, "fullscreen": full,
                "status": {"time": "10:00", "net": "LTE", "signal": 3, "battery": 50}, "soft": ["Options", "", "Back"],
                "body": [{"kind": "media", "fill": true, "focused": true, "image": {"w": 3, "h": 4, "rgb": "/wAA".repeat(12)}}]})
        };
        let texts = |ops: &[crate::canvas::Op]| -> Vec<String> {
            ops.iter().filter_map(|o| if let crate::canvas::Op::Text { text, .. } = o { Some(text.clone()) } else { None }).collect()
        };
        let (_, ops, mut st) = drawn_ops_on(fonts, (240, 320, 1.0), page(true));
        let images: Vec<_> = ops.iter().filter_map(|o| if let crate::canvas::Op::Image { x, y, w, h, .. } = o { Some((*x, *y, *w, *h)) } else { None }).collect();
        assert_eq!(images, vec![(0.0, 0.0, 240.0, 320.0)], "the page full screen");
        assert!(texts(&ops).is_empty(), "drawn over the page full screen: {:?}", texts(&ops));
        let l = take_layout(&mut st).expect("the layout of the page full screen");
        let at = |k: &str| l[k].as_f64();
        assert_eq!((at("top"), at("left"), at("width"), at("area"), l["nodes"][0]["y"].as_f64()), (Some(0.0), Some(0.0), Some(240.0), Some(320.0), Some(0.0)));
        for y in [1.0, 160.0, 318.0] {
            assert_eq!(hit(&st, 200.0, y), Hit::Body("com.phone.browser/page".into(), Some((0, 0))), "a touch at 200,{y} full screen");
        }
        let mut told = page(true);
        told["banner"] = serde_json::json!(["Zhang San", "Hello"]);
        told["toast"] = serde_json::json!("Copied");
        let (_, ops, _) = drawn_ops_on(fonts, (240, 320, 1.0), told);
        assert!(["Zhang San", "Hello", "Copied"].iter().all(|s| texts(&ops).iter().any(|t| t == s)), "a notification over the page full screen: {:?}", texts(&ops));
        let (_, ops, st) = drawn_ops_on(fonts, (240, 320, 1.0), page(false));
        assert!(["Options", "Back"].iter().all(|s| texts(&ops).iter().any(|t| t == s)), "the soft keys: {:?}", texts(&ops));
        assert_eq!((hit(&st, 200.0, 1.0), hit(&st, 200.0, 318.0)), (Hit::Status, Hit::Soft(2)));
    }
}
