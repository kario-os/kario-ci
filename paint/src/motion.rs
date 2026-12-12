//! Transitions between frames (37-motion.md): the new frame is drawn once,
//! and each step only copies rows of the old and new pictures at an offset,
//! so a step costs about a copy of the screen whatever is on it. Pictures
//! are RGBA rows of the same size, opaque.

use std::time::{Duration, Instant};

use tiny_skia::Pixmap;

use crate::paint;

/// Banners and the toast come in in 150 ms and leave in 100 ms (§3).
pub const ENTER_MS: f32 = 150.0;
pub const LEAVE_MS: f32 = 100.0;

/// The text cursor shows for CARET_MS and hides for as long; a spinner
/// turns once in SPIN_MS, a dot of its SPIN_DOTS at a time (§3).
pub const CARET_MS: u64 = 500;
pub const SPIN_MS: u64 = 1000;
pub const SPIN_DOTS: u32 = 8;

/// While charging, the battery fills from its level to full in
/// CHARGE_STEPS steps of CHARGE_MS each, then again (§3).
pub const CHARGE_MS: u64 = 500;
pub const CHARGE_STEPS: u32 = 4;

/// An overlay's phase (the scan line, the ringing pulse) steps on at most
/// this often: a frame of 60 Hz (§3).
pub const PHASE_MS: u64 = 16;

/// A focused row's text cut with an ellipsis (§3) shows cut for
/// MARQUEE_DWELL_MS, scrolls its hidden end into view at about
/// MARQUEE_SPEED logical pixels a second (whole panel pixels a frame, paint's
/// marquee_step; at scale 2, a panel pixel a frame of 60 Hz),
/// stays there MARQUEE_PAUSE_MS and shows cut again; where text is hidden
/// beyond an edge it fades out over MARQUEE_FADE logical pixels.
pub const MARQUEE_DWELL_MS: u64 = 1000;
pub const MARQUEE_PAUSE_MS: u64 = 1000;
pub const MARQUEE_SPEED: f32 = 30.0;
pub const MARQUEE_FADE: f32 = 8.0;

/// Where a marquee is `elapsed` after the focus came to its row: how many
/// of its `run` hidden panel pixels it has scrolled (0: the cut text), a
/// pixel each `step`; and how long until that changes.
pub fn marquee_at(elapsed: Duration, run: u32, step: Duration) -> (u32, Duration) {
    let ns = |ms: u64| ms as u128 * 1_000_000;
    let (dwell, step, run) = (ns(MARQUEE_DWELL_MS), step.as_nanos().max(1), run as u128);
    let period = dwell + run * step + ns(MARQUEE_PAUSE_MS);
    let t = elapsed.as_nanos();
    let into = t % period;
    let k = if into < dwell { 0 } else { ((into - dwell) / step).min(run) };
    let next = if k == run { period } else { dwell + (k + 1) * step };
    (k as u32, Duration::from_nanos((next - into).min(u64::MAX as u128) as u64))
}

/// The end of a list (§3): a key that moves nothing nudges the focus
/// highlight BUMP_PX logical pixels that way and back in BUMP_MS.
pub const BUMP_MS: f32 = 120.0;
pub const BUMP_PX: f32 = 3.0;

/// How far a bump has nudged the highlight `ms` after the key: out eased
/// out in the first half, back eased in in the second, never past where
/// it rests.
pub fn nudge(ms: f32) -> f32 {
    let half = BUMP_MS / 2.0;
    let k = if ms < half { 1.0 - (1.0 - ms / half).powi(3) } else { 1.0 - ((ms - half) / half).min(1.0).powi(3) };
    BUMP_PX * k.clamp(0.0, 1.0)
}

/// Something sliding in and out (the banner, the toast), timed here, not
/// by the shell: 0 out of sight, 1 in place. Coming in eases out, leaving
/// eases in; turning round mid-way starts from where it is, from rest (as
/// a transition turns round, `Progress::back`), and takes the share of the
/// time the way back is.
#[derive(Default, Clone, Copy, Debug)]
pub struct Slide {
    from: f32,
    to: f32,
    start: Option<Instant>,
    ms: f32,
    /// Coming in, the speed at the start in averages: 3 is the ease-out
    /// cubic's (from out of sight), 0 from rest (turned round).
    a: f32,
}

impl Slide {
    fn t(&self, now: Option<Instant>) -> f32 {
        match (self.start, now) {
            (Some(s), Some(n)) if self.ms > 0.0 => (n.saturating_duration_since(s).as_secs_f32() * 1000.0 / self.ms).clamp(0.0, 1.0),
            _ => 1.0,
        }
    }

    /// Where it is at now; without now (no live display) where it goes.
    pub fn value(&self, now: Option<Instant>) -> f32 {
        let t = self.t(now);
        let e = if self.to > self.from { 1.0 - (1.0 - t).powi(3) - (3.0 - self.a) * t * (1.0 - t).powi(2) } else { t * t * t };
        self.from + (self.to - self.from) * e
    }

    /// Comes in (on) or leaves; without now, at once.
    pub fn show(&mut self, on: bool, now: Option<Instant>) {
        let to = if on { 1.0 } else { 0.0 };
        if to == self.to {
            return;
        }
        let a = if self.running(now) { 0.0 } else { 3.0 };
        let from = if now.is_some() { self.value(now) } else { to };
        let ms = if on { ENTER_MS } else { LEAVE_MS } * (to - from).abs();
        *self = Slide { from, to, start: now, ms, a };
    }

    pub fn running(&self, now: Option<Instant>) -> bool {
        now.is_some() && self.start.is_some() && self.t(now) < 1.0
    }
}

/// What the shell says happened between the last frame and this one.
#[derive(Clone, Copy, Debug, PartialEq)]
pub enum Kind {
    /// A page went on top (an app opened, the next level): it slides in from the right.
    Push,
    /// Back: the page on top slides out to the right over the one under it.
    Pop,
    /// A menu or dialog came up: its panel rises over the dimmed screen.
    Rise,
    /// It went away: its panel drops out of sight.
    Sink,
    /// A page that comes from the top (the notification centre) came: it
    /// slides down from under the status bar over the screen, dimmed.
    Drop,
    /// It went: it slides back up under the status bar off the screen.
    Lift,
}

impl Kind {
    pub fn parse(s: &str) -> Option<Kind> {
        match s {
            "push" => Some(Kind::Push),
            "pop" => Some(Kind::Pop),
            "rise" => Some(Kind::Rise),
            "sink" => Some(Kind::Sink),
            "drop" => Some(Kind::Drop),
            "lift" => Some(Kind::Lift),
            _ => None,
        }
    }

    /// Short, as keys come often: entering takes longer than leaving.
    pub fn duration(self) -> Duration {
        Duration::from_millis(match self {
            Kind::Push | Kind::Drop => 180,
            Kind::Pop | Kind::Rise | Kind::Lift => 150,
            Kind::Sink => 100,
        })
    }

    /// Eased progress: what enters or moves eases out, what only leaves eases in.
    pub fn ease(self, t: f32) -> f32 {
        let t = t.clamp(0.0, 1.0);
        if self.leaves() {
            t * t * t
        } else {
            1.0 - (1.0 - t).powi(3)
        }
    }

    /// It only leaves, nothing coming in under it moves: a panel dropping
    /// out of sight, a page going back up.
    fn leaves(self) -> bool {
        matches!(self, Kind::Sink | Kind::Lift)
    }

    /// The old page moves over the new one (Back, a page going back up),
    /// not the new over the old.
    pub fn old_over(self) -> bool {
        matches!(self, Kind::Pop | Kind::Lift)
    }

    /// The page moves up and down (one that comes from the top), not sideways.
    pub fn vertical(self) -> bool {
        matches!(self, Kind::Drop | Kind::Lift)
    }
}

/// The old page's share of the way it moves when the new one slides over it.
const UNDER_SHIFT: f32 = 1.0 / 3.0;

/// The page under a sliding one, a little darker (computed once), into
/// out.
pub fn dimmed(out: &mut Vec<u8>, src: &[u8]) {
    out.clear();
    out.extend_from_slice(src);
    dim(out);
}

fn dim(pixels: &mut [u8]) {
    darken(pixels, 184);
}

fn darken(pixels: &mut [u8], k: u32) {
    for px in pixels.chunks_exact_mut(4) {
        for c in &mut px[..3] {
            *c = ((*c as u32 * k) >> 8) as u8;
        }
    }
}

/// What a scrim of alpha a keeps of the colour under it, in 256ths.
pub fn scrim_k(a: f32) -> u32 {
    ((1.0 - a.clamp(0.0, 1.0)) * 256.0) as u32
}

/// A scrim keeping k 256ths of the colour (scrim_k) over rows top.. (as
/// the renderer dims under a dialog), into out.
pub fn scrim(out: &mut Vec<u8>, src: &[u8], width: usize, top: usize, k: u32) {
    out.clear();
    out.extend_from_slice(src);
    darken(&mut out[(top * width * 4).min(src.len())..], k);
}

/// One row: `under` at offset ux, `over` on top at offset ox (pixels, may
/// be negative or past the edge); what neither covers keeps `fill`'s pixels.
pub(crate) fn row(out: &mut [u8], under: &[u8], ux: i32, over: &[u8], ox: i32, fill: &[u8]) {
    let w = (out.len() / 4) as i32;
    out.copy_from_slice(fill);
    for (src, off) in [(under, ux), (over, ox)] {
        let (x0, x1) = (off.max(0), (off + w).min(w));
        if x0 < x1 {
            let (s0, s1) = ((x0 - off) as usize * 4, (x1 - off) as usize * 4);
            out[x0 as usize * 4..x1 as usize * 4].copy_from_slice(&src[s0..s1]);
        }
    }
}

/// Where the page under and the page over start at eased progress p of a
/// page transition over `span` pixels: sideways from the left edge, up and
/// down (one that comes from the top) from the rows they rest on, the page
/// under staying where it is; may be negative or past the edge.
pub fn offsets(kind: Kind, p: f32, span: usize) -> (i32, i32) {
    let w = span as f32;
    match kind {
        Kind::Pop => ((-(1.0 - p) * w * UNDER_SHIFT).round() as i32, (p * w).round() as i32),
        Kind::Drop => (0, (-(1.0 - p) * w).round() as i32),
        Kind::Lift => (0, (-p * w).round() as i32),
        _ => ((-p * w * UNDER_SHIFT).round() as i32, ((1.0 - p) * w).round() as i32),
    }
}

/// How far a page transition of rows top..bottom of a picture `width`
/// wide moves the page (offsets' span): its width, or its rows' height.
pub fn span(kind: Kind, width: usize, top: usize, bottom: usize) -> usize {
    if kind.vertical() {
        bottom.saturating_sub(top)
    } else {
        width
    }
}

/// A step of a page transition at eased progress p: rows top..bottom move,
/// the others (the status bar, the soft keys) are the new frame's.
/// `dim` is the old frame dimmed (Push, Drop) or the new one dimmed (Pop,
/// Lift).
#[allow(clippy::too_many_arguments)]
pub fn slide(out: &mut [u8], old: &[u8], new: &[u8], dim: &[u8], width: usize, top: usize, bottom: usize, kind: Kind, p: f32) {
    let stride = width * 4;
    let (ux, ox) = offsets(kind, p, span(kind, width, top, bottom));
    let (under, over) = match kind.old_over() {
        true if p < 1.0 => (dim, old),
        true => (new, old),
        false => (dim, new),
    };
    let rows = top as i64..bottom as i64;
    for y in 0..out.len() / stride {
        let r = y * stride..(y + 1) * stride;
        if y < top || y >= bottom {
            out[r.clone()].copy_from_slice(&new[r]);
        } else if kind.vertical() {
            let from = y as i64 - ox as i64;
            let src = if rows.contains(&from) { &over[from as usize * stride..(from as usize + 1) * stride] } else { &under[r.clone()] };
            out[r].copy_from_slice(src);
        } else {
            row(&mut out[r.clone()], &under[r.clone()], ux, &over[r.clone()], ox, &new[r]);
        }
    }
}

/// A panel in pixels: columns x0..x1, rows y0..y1.
#[derive(Clone, Copy, Debug, PartialEq)]
pub struct Panel {
    pub x0: usize,
    pub y0: usize,
    pub x1: usize,
    pub y1: usize,
}

/// A step of a panel moving: `base` everywhere, and the panel's rows of
/// `src` lowered by dy, shown only above `clip` (the soft keys' top for a
/// menu, which rises from behind them; the screen's bottom for a dialog).
pub fn panel(out: &mut [u8], base: &[u8], src: &[u8], width: usize, pn: Panel, dy: usize, clip: usize) {
    let stride = width * 4;
    out.copy_from_slice(base);
    let (x0, x1) = (pn.x0.min(width) * 4, pn.x1.min(width) * 4);
    for y in pn.y0..pn.y1 {
        let to = y + dy;
        if to >= clip || to * stride >= out.len() {
            break;
        }
        out[to * stride + x0..to * stride + x1].copy_from_slice(&src[y * stride + x0..y * stride + x1]);
    }
}

/// How far a panel is lowered at eased progress p of a Rise (from the clip
/// edge, or a short way for a dialog in the middle) or of a Sink.
pub fn panel_drop(pn: Panel, clip: usize, menu: bool, kind: Kind, p: f32) -> usize {
    let way = if menu { clip.saturating_sub(pn.y0) } else { (pn.y1 - pn.y0).min(48) / 2 };
    let k = if kind == Kind::Sink { p } else { 1.0 - p };
    (way as f32 * k).round() as usize
}

/// The corners of a page growing out of what opened it (§2.11), in logical
/// pixels at its start; square once it is the page.
pub const GROW_RADIUS: f32 = 6.0;

/// Where a page growing out of a tile or row (Push) or shrinking back into
/// it (Pop) is at eased progress p: its card (columns x0..x1, rows y0..y1)
/// and corners' radius, and the offset its picture shows at in the card
/// (the page's middle goes with the card's, so what is in it stays in the
/// page).
#[derive(Clone, Copy, Debug, PartialEq)]
pub struct Card {
    pub at: Panel,
    pub r: usize,
    pub dx: i32,
    pub dy: i32,
}

/// The card of a page in rows top..bottom of a picture `width` wide
/// growing out of `from` at eased progress p (`r`: the radius at the
/// start, in pixels).
pub fn card(kind: Kind, from: Panel, width: usize, top: usize, bottom: usize, r: usize, p: f32) -> Card {
    let q = if kind == Kind::Push { p } else { 1.0 - p }.clamp(0.0, 1.0);
    let lerp = |a: usize, b: usize| (a as f32 + (b as f32 - a as f32) * q).round() as usize;
    let at = Panel { x0: lerp(from.x0, 0), y0: lerp(from.y0, top), x1: lerp(from.x1, width), y1: lerp(from.y1, bottom) };
    let (w, h) = (at.x1 - at.x0, at.y1 - at.y0);
    let (kx, ky) = ((width - w) / 2, top + (bottom - top - h) / 2);
    let r = ((r as f32 * (1.0 - q)).round() as usize).min(w / 2).min(h / 2);
    Card { at, r, dx: at.x0 as i32 - kx as i32, dy: at.y0 as i32 - ky as i32 }
}

/// How far row y of a card is cut in at each side by its round corners: a
/// pixel is in when its centre is within the radius of the corner's
/// centre (in half pixels, whole numbers, as the GPU's test).
fn corner_cut(c: &Card, y: usize) -> usize {
    let (r, y) = (c.r as i64, y as i64);
    let ddy = (2 * (c.at.y0 as i64 + r) - (2 * y + 1)).max(0) + ((2 * y + 1) - 2 * (c.at.y1 as i64 - r)).max(0);
    if ddy == 0 {
        return 0;
    }
    (0..r).find(|k| (2 * r - 2 * k - 1).pow(2) + ddy * ddy <= 4 * r * r).unwrap_or(r) as usize
}

/// A step of a page growing out of what opened it (or shrinking back): rows
/// top..bottom are `under` (dimmed) with the card of `over` on it, the
/// others the new frame's.
#[allow(clippy::too_many_arguments)]
pub fn grow(out: &mut [u8], under: &[u8], over: &[u8], new: &[u8], width: usize, top: usize, bottom: usize, c: &Card) {
    let stride = width * 4;
    for y in 0..out.len() / stride {
        let r = y * stride..(y + 1) * stride;
        if y < top || y >= bottom {
            out[r.clone()].copy_from_slice(&new[r]);
            continue;
        }
        out[r.clone()].copy_from_slice(&under[r.clone()]);
        if y < c.at.y0 || y >= c.at.y1 {
            continue;
        }
        let cut = corner_cut(c, y);
        let (a, b) = (c.at.x0 + cut, c.at.x1.saturating_sub(cut));
        if a >= b {
            continue;
        }
        let from = (y as i64 - c.dy as i64) as usize * stride;
        let (s0, s1) = ((a as i64 - c.dx as i64) as usize * 4, (b as i64 - c.dx as i64) as usize * 4);
        out[y * stride + a * 4..y * stride + b * 4].copy_from_slice(&over[from + s0..from + s1]);
    }
}

/// The rows of a picture h rows high that one step of a transition to the
/// next can change: a page's between the bars; a panel's anywhere under
/// the status bar.
pub fn moving_rows(kind: Kind, st: &paint::State, s: f32, h: usize) -> (usize, usize) {
    let (top, bottom) = paint::page_rows(st, s);
    match kind {
        Kind::Push | Kind::Pop | Kind::Drop | Kind::Lift => (top.min(h), bottom.min(h)),
        Kind::Rise | Kind::Sink => (top.min(h), h),
    }
}

/// A transition worked out from the frames it goes between; each step
/// draws it at an eased progress from the two pictures, here by copying
/// rows, or composed by the GPU (gpu.rs) to the same pixels.
#[derive(Clone, Copy, Debug, PartialEq)]
pub enum Plan {
    /// The page sliding in (Push) or out (Pop) in rows top..bottom, or
    /// coming down into them (Drop) or going back up (Lift).
    Slide { kind: Kind, top: usize, bottom: usize },
    /// A panel rising from below clip over the old picture, scrimmed from
    /// row top keeping k 256ths of its colour (Rise), or dropping out of
    /// sight over the new picture (Sink, k 256: no scrim).
    Panel { kind: Kind, pn: Panel, clip: usize, menu: bool, top: usize, k: u32 },
    /// An app's page in rows top..bottom growing out of the tile or row it
    /// was opened from (Push), or shrinking back into it (Pop), its corners
    /// `r` pixels round at the start (37-motion.md §2.11).
    Grow { kind: Kind, top: usize, bottom: usize, from: Panel, r: usize },
}

impl Plan {
    /// The plan of a transition to the frame drawn with st, `size` pixels
    /// (width, height); before, the panel of the menu or dialog the old
    /// frame showed; from, where (on the screen it opens from or goes back
    /// to) what a page grows out of or shrinks back into is. None where the
    /// two frames cannot make one.
    pub fn new(kind: Kind, st: &paint::State, before: Option<(Panel, f32, bool)>, from: Option<Panel>, s: f32, size: (usize, usize)) -> Option<Plan> {
        let (top, bottom) = paint::page_rows(st, s);
        let (width, height) = size;
        let from = from.map(|f| Panel { x0: f.x0.min(width), y0: f.y0.max(top), x1: f.x1.min(width), y1: f.y1.min(bottom) }).filter(|f| f.x0 < f.x1 && f.y0 < f.y1);
        Some(match (kind, from) {
            (Kind::Push | Kind::Pop, Some(from)) => Plan::Grow { kind, top, bottom, from, r: (GROW_RADIUS * s).round() as usize },
            (Kind::Push | Kind::Pop | Kind::Drop | Kind::Lift, _) => Plan::Slide { kind, top, bottom },
            (Kind::Rise, _) => {
                let (pn, a, menu) = paint::overlay_panel(st, s)?;
                Plan::Panel { kind, pn, clip: if menu { bottom } else { height }, menu, top, k: scrim_k(a) }
            }
            (Kind::Sink, _) => {
                let (pn, _, menu) = before?;
                Plan::Panel { kind, pn, clip: if menu { bottom } else { height }, menu, top, k: 256 }
            }
        })
    }

    /// How far the panel is lowered at eased progress p.
    pub fn drop(&self, p: f32) -> usize {
        match *self {
            Plan::Panel { kind, pn, clip, menu, .. } => panel_drop(pn, clip, menu, kind, p),
            Plan::Slide { .. } | Plan::Grow { .. } => 0,
        }
    }

    /// Where a growing page's card is at eased progress p, in a picture
    /// `width` wide; None for the other plans, and for a page that has
    /// shrunk back (Pop at its end: the new frame).
    pub fn card(&self, width: usize, p: f32) -> Option<Card> {
        match *self {
            Plan::Grow { kind, .. } if kind == Kind::Pop && p >= 1.0 => None,
            Plan::Grow { kind, top, bottom, from, r } => Some(card(kind, from, width, top, bottom, r, p)),
            _ => None,
        }
    }

    /// The old page is over the new one (Back): what is under it is the
    /// new page, dimmed.
    fn old_over(&self) -> bool {
        matches!(*self, Plan::Slide { kind, .. } | Plan::Grow { kind, .. } if kind.old_over())
    }

    /// What does not change over the steps on the CPU, made once: the page
    /// under a slide dimmed (the old one under a push or a page coming
    /// down, the new one under a pop or a page going back up), the old
    /// picture scrimmed under a rising panel; nothing under one dropping.
    /// Into out, whose memory it keeps.
    pub fn made(&self, mut out: Vec<u8>, old: &[u8], new: &[u8], width: usize) -> Vec<u8> {
        match *self {
            Plan::Slide { .. } | Plan::Grow { .. } if self.old_over() => dimmed(&mut out, new),
            Plan::Slide { .. } | Plan::Grow { .. } => dimmed(&mut out, old),
            Plan::Panel { kind: Kind::Rise, top, k, .. } => scrim(&mut out, old, width, top, k),
            Plan::Panel { .. } => out.clear(),
        }
        out
    }

    /// `made` again where a frame drawn while the steps run changed the new
    /// picture (columns x0..x1 of rows y0..y1): only the dimmed page under
    /// a pop or a page going back up is made of it.
    #[allow(clippy::too_many_arguments)]
    pub fn remade(&self, made: &mut [u8], new: &[u8], width: usize, x0: usize, y0: usize, x1: usize, y1: usize) {
        if !self.old_over() {
            return;
        }
        let stride = width * 4;
        for y in y0..y1.min(new.len() / stride) {
            let r = y * stride + x0.min(width) * 4..y * stride + x1.min(width) * 4;
            made[r.clone()].copy_from_slice(&new[r.clone()]);
            dim(&mut made[r]);
        }
    }

    /// A step on the CPU at eased progress p, from the picture old to new
    /// (the same size) and what `made` made of them: only rows copied.
    pub fn step(&self, out: &mut [u8], old: &[u8], new: &[u8], made: &[u8], width: usize, p: f32) {
        match *self {
            Plan::Slide { kind, top, bottom } => slide(out, old, new, made, width, top, bottom, kind, p),
            Plan::Panel { kind: Kind::Rise, pn, clip, .. } => panel(out, made, new, width, pn, self.drop(p), clip),
            Plan::Panel { pn, clip, .. } => panel(out, new, old, width, pn, self.drop(p), clip),
            Plan::Grow { kind, top, bottom, .. } => match self.card(width, p) {
                Some(c) if kind == Kind::Pop => grow(out, made, old, new, width, top, bottom, &c),
                Some(c) => grow(out, made, new, new, width, top, bottom, &c),
                None => out.copy_from_slice(new),
            },
        }
    }

    /// The steps on the CPU, from the picture old to new: `made` once, then
    /// each step at eased progress p into the picture given.
    pub fn cpu<'a>(self, old: &'a Pixmap, new: &'a Pixmap) -> Step<'a> {
        let w = new.width() as usize;
        let made = self.made(Vec::new(), old.data(), new.data(), w);
        Box::new(move |o: &mut [u8], p: f32| self.step(o, old.data(), new.data(), &made, w, p))
    }
}

/// A transition's progress on the live display (§3), eased from `from` to 1
/// in `dur` seconds from `start`: what enters or moves eases out, starting
/// at `a` times the average speed ((1 - from) / dur; 3 is the ease-out
/// cubic's, 0 from rest; at most 3, so it never passes the end, Kario has
/// no overshoot), what only leaves (Sink, Lift) eases in from rest. A fresh
/// one is Kind::ease to the bit.
#[derive(Clone, Copy, Debug)]
pub struct Progress {
    pub kind: Kind,
    from: f32,
    start: Instant,
    dur: f32,
    a: f32,
}

impl Progress {
    pub fn new(kind: Kind, start: Instant) -> Progress {
        Progress { kind, from: 0.0, start, dur: kind.duration().as_secs_f32(), a: 3.0 }
    }

    fn t(&self, now: Instant) -> f32 {
        if self.dur <= 0.0 {
            return 1.0;
        }
        (now.saturating_duration_since(self.start).as_secs_f32() / self.dur).clamp(0.0, 1.0)
    }

    /// The eased progress at now, from 0 (the old picture) to 1 (the new).
    pub fn at(&self, now: Instant) -> f32 {
        let t = self.t(now);
        let e = if self.kind.leaves() { t * t * t } else { 1.0 - (1.0 - t).powi(3) - (3.0 - self.a) * t * (1.0 - t).powi(2) };
        self.from + (1.0 - self.from) * e
    }

    /// How fast it goes at now, in progress a second.
    pub fn speed(&self, now: Instant) -> f32 {
        if self.done(now) {
            return 0.0;
        }
        let t = self.t(now);
        let de = if self.kind.leaves() { 3.0 * t * t } else { (1.0 - t) * (self.a + t * (6.0 - 3.0 * self.a)) };
        (1.0 - self.from) / self.dur * de
    }

    pub fn done(&self, now: Instant) -> bool {
        self.t(now) >= 1.0
    }

    /// The transition of kind back to the picture this one comes from
    /// (Back while a page slides in, a menu asked for again while it
    /// drops), turning round where this one is at now: from rest, as it
    /// moved the other way, in the share of kind's time the way back is.
    pub fn back(&self, kind: Kind, now: Instant) -> Progress {
        let p = self.at(now);
        Progress { kind, from: 1.0 - p, start: now, dur: kind.duration().as_secs_f32() * p, a: 0.0 }
    }

    /// A transition of kind from the picture on the screen at now, taking
    /// over from this one: a page popped while one pops goes on at the
    /// speed the panel shows (the picture keeps going the same way); any
    /// other starts as a fresh one.
    pub fn after(&self, kind: Kind, now: Instant) -> Progress {
        let mut next = Progress::new(kind, now);
        if (self.kind, kind) == (Kind::Pop, Kind::Pop) {
            next.a = (self.speed(now) * next.dur).clamp(0.0, 3.0);
        }
        next
    }
}

/// What a transition running becomes when a frame asks for another (§3).
#[derive(Clone, Copy, Debug, PartialEq)]
pub enum Turn {
    /// Turned round where it is (`Progress::back`): Back to the page a push
    /// or a page coming down came from, a menu closing while it rises or
    /// asked for again while it drops.
    Back,
    /// The next one runs from the picture on the screen
    /// (`Progress::after`).
    Over,
}

/// The turn for a transition of `next` to the screen `to` while one of
/// `running` from the screen `came_from` runs.
pub fn turn(running: Kind, came_from: &str, next: Kind, to: &str) -> Turn {
    match (running, next) {
        (Kind::Rise, Kind::Sink) | (Kind::Sink, Kind::Rise) => Turn::Back,
        (Kind::Push, Kind::Pop) | (Kind::Pop, Kind::Push) | (Kind::Drop, Kind::Lift) | (Kind::Lift, Kind::Drop) if came_from == to => Turn::Back,
        _ => Turn::Over,
    }
}

/// A transition's step on the CPU: the picture it writes, at eased progress p.
pub type Step<'a> = Box<dyn Fn(&mut [u8], f32) + 'a>;

#[cfg(test)]
mod tests {
    use super::*;

    fn pic(w: usize, h: usize, v: u8) -> Vec<u8> {
        let mut p = vec![0u8; w * h * 4];
        for (i, px) in p.chunks_exact_mut(4).enumerate() {
            px.copy_from_slice(&[v, (i % w) as u8, (i / w) as u8, 255]);
        }
        p
    }

    fn px(p: &[u8], w: usize, x: usize, y: usize) -> [u8; 4] {
        let i = (y * w + x) * 4;
        [p[i], p[i + 1], p[i + 2], p[i + 3]]
    }

    #[test]
    fn a_push_slides_the_new_page_in_over_the_old() {
        let (w, h) = (12, 6);
        let (old, new) = (pic(w, h, 10), pic(w, h, 200));
        let dim = dimmed_(&old);
        let mut out = vec![0u8; w * h * 4];
        slide(&mut out, &old, &new, &dim, w, 1, 5, Kind::Push, 0.0);
        assert_eq!(px(&out, w, 0, 2)[0], dim[(2 * w) * 4], "at the start the old page, dimmed");
        assert_eq!(px(&out, w, 0, 0), px(&new, w, 0, 0), "the status bar is the new frame's");
        slide(&mut out, &old, &new, &dim, w, 1, 5, Kind::Push, 0.5);
        assert_eq!(px(&out, w, 6, 2), px(&new, w, 0, 2), "half way the new page's left edge is in the middle");
        assert_eq!(px(&out, w, 0, 2), px(&dim, w, 2, 2), "the old page moved a sixth of the width (a third of the way, half done)");
        slide(&mut out, &old, &new, &dim, w, 1, 5, Kind::Push, 1.0);
        assert_eq!(out, new, "the end is the new frame");
    }

    #[test]
    fn a_pop_slides_the_top_page_out_to_the_right() {
        let (w, h) = (12, 4);
        let (old, new) = (pic(w, h, 10), pic(w, h, 200));
        let dim = dimmed_(&new);
        let mut out = vec![0u8; w * h * 4];
        slide(&mut out, &old, &new, &dim, w, 0, h, Kind::Pop, 0.0);
        assert_eq!(out, old, "at the start the page on top covers everything");
        slide(&mut out, &old, &new, &dim, w, 0, h, Kind::Pop, 0.5);
        assert_eq!(px(&out, w, 6, 1), px(&old, w, 0, 1), "half way it has moved half the width");
        assert_eq!(px(&out, w, 0, 1), px(&dim, w, 2, 1), "the page under it comes from a sixth to the left");
        slide(&mut out, &old, &new, &dim, w, 0, h, Kind::Pop, 1.0);
        assert_eq!(out, new);
    }

    // The notification centre comes down from under the status bar over
    // the page, dimmed and still under it, its bottom edge leading; going
    // back up it leaves the page under it as the new frame. The bars are
    // the new frame's throughout.
    #[test]
    fn a_page_from_the_top_comes_down_and_goes_back_up() {
        let (w, h, top, bottom) = (6, 12, 2, 10);
        let (old, new) = (pic(w, h, 10), pic(w, h, 200));
        let dim = dimmed_(&old);
        let mut out = vec![0u8; w * h * 4];
        let row_of = |p: &[u8], y: usize| p[y * w * 4..(y + 1) * w * 4].to_vec();
        slide(&mut out, &old, &new, &dim, w, top, bottom, Kind::Drop, 0.0);
        assert_eq!(row_of(&out, 5), row_of(&dim, 5), "at the start the old page, dimmed, where it was");
        assert_eq!(row_of(&out, 0), row_of(&new, 0), "the status bar is the new frame's");
        assert_eq!(row_of(&out, 11), row_of(&new, 11), "so are the soft keys");
        slide(&mut out, &old, &new, &dim, w, top, bottom, Kind::Drop, 0.5);
        assert_eq!(row_of(&out, top), row_of(&new, 6), "half way its lower half shows under the status bar");
        assert_eq!(row_of(&out, 5), row_of(&new, 9), "its bottom row leads");
        assert_eq!(row_of(&out, 6), row_of(&dim, 6), "below it the old page has not moved");
        slide(&mut out, &old, &new, &dim, w, top, bottom, Kind::Drop, 1.0);
        assert_eq!(out, new, "the end is the new frame");

        let dim = dimmed_(&new);
        slide(&mut out, &old, &new, &dim, w, top, bottom, Kind::Lift, 0.0);
        assert_eq!(row_of(&out, 5), row_of(&old, 5), "going back up it starts where it rests");
        slide(&mut out, &old, &new, &dim, w, top, bottom, Kind::Lift, 0.25);
        assert_eq!(row_of(&out, top), row_of(&old, top + 2), "a quarter way it has gone up a quarter");
        assert_eq!(row_of(&out, bottom - 2), row_of(&dim, bottom - 2), "the page under it shows dimmed where it was");
        slide(&mut out, &old, &new, &dim, w, top, bottom, Kind::Lift, 1.0);
        assert_eq!(out, new, "the end is the page under it, not dimmed");
        assert_eq!(span(Kind::Drop, w, top, bottom), bottom - top);
        assert_eq!(span(Kind::Push, w, top, bottom), w);
    }

    #[test]
    fn a_menu_rises_from_behind_the_soft_keys() {
        let (w, h) = (10, 20);
        let (base, src) = (pic(w, h, 1), pic(w, h, 99));
        let pn = Panel { x0: 1, y0: 10, x1: 9, y1: 16 };
        let clip = 17;
        assert_eq!(panel_drop(pn, clip, true, Kind::Rise, 0.0), 7, "hidden behind the soft keys");
        assert_eq!(panel_drop(pn, clip, true, Kind::Rise, 1.0), 0);
        let mut out = vec![0u8; w * h * 4];
        panel(&mut out, &base, &src, w, pn, 4, clip);
        assert_eq!(px(&out, w, 2, 14), px(&src, w, 2, 10), "the panel's top row, lowered by 4");
        assert_eq!(px(&out, w, 2, 12), px(&base, w, 2, 12), "above it the dimmed screen");
        assert_eq!(px(&out, w, 2, 17), px(&base, w, 2, 17), "nothing drawn over the soft keys");
        assert_eq!(px(&out, w, 0, 14), px(&base, w, 0, 14), "beside the panel the screen");
        panel(&mut out, &base, &src, w, pn, 0, clip);
        assert_eq!(px(&out, w, 2, 10), px(&src, w, 2, 10));
        assert_eq!(panel_drop(pn, clip, false, Kind::Rise, 0.0), 3, "a dialog moves a short way");
        assert_eq!(panel_drop(pn, clip, false, Kind::Sink, 1.0), 3);
    }

    fn dimmed_(src: &[u8]) -> Vec<u8> {
        let mut out = Vec::new();
        dimmed(&mut out, src);
        out
    }

    // An app's page grows out of the launcher's tile it was opened from
    // over the launcher, dimmed: at the start a card the tile's size and
    // place, round-cornered, showing the page's middle; half way a bigger
    // card nearer the page's place, its corners less round; at the end the
    // new frame. The bars are the new frame's throughout.
    #[test]
    fn a_page_grows_out_of_the_tile_it_was_opened_from() {
        let (w, h, top, bottom) = (40, 50, 4, 46);
        let (old, new) = (pic(w, h, 10), pic(w, h, 200));
        let from = Panel { x0: 4, y0: 10, x1: 14, y1: 20 };
        let plan = Plan::Grow { kind: Kind::Push, top, bottom, from, r: 4 };
        let made = plan.made(Vec::new(), &old, &new, w);
        assert_eq!(made, dimmed_(&old), "under it the launcher, dimmed");
        let mut out = vec![0u8; w * h * 4];
        let c = plan.card(w, 0.0).unwrap();
        assert_eq!((c.at, c.r), (from, 4), "at the start the tile");
        assert_eq!((c.dx, c.dy), (4 - 15, 10 - 20), "showing the page's middle");
        plan.step(&mut out, &old, &new, &made, w, 0.0);
        assert_eq!(px(&out, w, 8, 14), px(&new, w, 8 + 11, 14 + 10), "the card shows the page");
        assert_eq!(px(&out, w, 4, 10), px(&made, w, 4, 10), "its corner is round");
        assert_eq!(px(&out, w, 6, 10), px(&new, w, 6 + 11, 10 + 10), "a little in from the corner the page");
        assert_eq!(px(&out, w, 20, 30), px(&made, w, 20, 30), "beside it the launcher, dimmed");
        assert_eq!(px(&out, w, 20, 1), px(&new, w, 20, 1), "the status bar is the new frame's");
        let half = plan.card(w, 0.5).unwrap();
        assert_eq!(half.at, Panel { x0: 2, y0: 7, x1: 27, y1: 33 });
        assert_eq!(half.r, 2, "corners less round");
        plan.step(&mut out, &old, &new, &made, w, 1.0);
        assert_eq!(out, new, "the end is the new frame");
    }

    // Back to the launcher the page shrinks back into the tile over the
    // launcher dimmed, from the page as it was; at its end the new frame.
    // Turned round mid-way (Progress::back) each card is the one the other
    // way showed: nothing jumps.
    #[test]
    fn a_page_shrinks_back_into_its_tile() {
        let (w, h, top, bottom) = (40, 50, 4, 46);
        let (old, new) = (pic(w, h, 10), pic(w, h, 200));
        let from = Panel { x0: 24, y0: 30, x1: 36, y1: 42 };
        let pop = Plan::Grow { kind: Kind::Pop, top, bottom, from, r: 5 };
        let made = pop.made(Vec::new(), &old, &new, w);
        assert_eq!(made, dimmed_(&new));
        let mut out = vec![0u8; w * h * 4];
        pop.step(&mut out, &old, &new, &made, w, 0.0);
        let rows = |p: &[u8]| p[top * w * 4..bottom * w * 4].to_vec();
        assert_eq!(rows(&out), rows(&old), "at the start the page as it was");
        assert_eq!(px(&out, w, 3, 0), px(&new, w, 3, 0), "the bars the new frame's");
        let c = pop.card(w, 0.999).unwrap();
        assert!(c.at.x0 >= 23 && c.at.x1 <= 37 && c.at.y0 >= 29 && c.at.y1 <= 43, "nearly back in the tile: {c:?}");
        pop.step(&mut out, &old, &new, &made, w, 1.0);
        assert_eq!(out, new, "the end is the launcher, not dimmed");
        let push = Plan::Grow { kind: Kind::Push, top, bottom, from, r: 5 };
        for p in [0.0, 0.13, 0.5, 0.77, 1.0] {
            assert_eq!(push.card(w, p), Some(card(Kind::Pop, from, w, top, bottom, 5, 1.0 - p)), "turned round at {p}");
        }
    }

    // The round corners: a pixel is in when its centre is within the
    // radius of the corner's centre; a radius of 0 cuts nothing.
    #[test]
    fn a_cards_corners_are_round() {
        let c = Card { at: Panel { x0: 0, y0: 0, x1: 20, y1: 20 }, r: 4, dx: 0, dy: 0 };
        let cuts: Vec<usize> = (0..20).map(|y| corner_cut(&c, y)).collect();
        assert_eq!(cuts[..4], [2, 1, 0, 0], "the top rows cut in, less and less");
        assert_eq!(cuts[..4].iter().rev().copied().collect::<Vec<_>>(), cuts[16..].to_vec(), "the bottom as the top");
        assert!(cuts[4..16].iter().all(|&k| k == 0));
        let square = Card { r: 0, ..c };
        assert!((0..20).all(|y| corner_cut(&square, y) == 0));
    }

    #[test]
    fn scrim_and_dim_darken_only_colour() {
        let p = pic(4, 2, 200);
        let mut s = vec![7; 3];
        scrim(&mut s, &p, 4, 1, scrim_k(0.5));
        assert_eq!(px(&s, 4, 0, 0), px(&p, 4, 0, 0), "above top untouched");
        assert_eq!(px(&s, 4, 0, 1), [100, 0, 0, 255]);
        assert_eq!(s.len(), p.len(), "nothing left of what out had");
        assert_eq!(dimmed_(&p)[0], 143);
        assert_eq!(dimmed_(&p)[3], 255);
    }

    // What a transition makes once goes into the memory the last one made
    // its in (at a whole panel's size a fresh 9 MB costs its pages), and
    // is what it makes afresh.
    #[test]
    fn made_again_in_the_memory_of_the_last() {
        let (w, h) = (6, 8);
        let (old, new) = (pic(w, h, 10), pic(w, h, 200));
        let pn = Panel { x0: 1, y0: 2, x1: 5, y1: 6 };
        let plans = [
            Plan::Slide { kind: Kind::Push, top: 1, bottom: 7 },
            Plan::Slide { kind: Kind::Pop, top: 1, bottom: 7 },
            Plan::Panel { kind: Kind::Rise, pn, clip: 7, menu: true, top: 1, k: 128 },
            Plan::Grow { kind: Kind::Push, top: 1, bottom: 7, from: pn, r: 1 },
            Plan::Grow { kind: Kind::Pop, top: 1, bottom: 7, from: pn, r: 1 },
        ];
        let mut buf = Plan::Panel { kind: Kind::Sink, pn, clip: 7, menu: true, top: 1, k: 256 }.made(vec![1; w * h * 4], &old, &new, w);
        assert!(buf.is_empty(), "a panel dropping makes nothing");
        for plan in plans {
            let (at, cap) = (buf.as_ptr(), buf.capacity());
            buf = plan.made(buf, &old, &new, w);
            assert_eq!((buf.as_ptr(), buf.capacity()), (at, cap), "{plan:?}: the same memory");
            assert_eq!(buf, plan.made(Vec::new(), &old, &new, w), "{plan:?}");
        }
        assert_eq!(plans[0].made(Vec::new(), &old, &new, w), dimmed_(&old));
        assert_eq!(plans[1].made(Vec::new(), &old, &new, w), dimmed_(&new));
    }

    // A banner comes in in 150 ms, eased out, and leaves in 100 ms, eased
    // in; sent away half way in, it turns round from where it is.
    #[test]
    fn a_banner_slides_in_and_out_on_time() {
        let t0 = Instant::now();
        let ms = |n: u64| Some(t0 + Duration::from_millis(n));
        let mut b = Slide::default();
        assert_eq!(b.value(ms(0)), 0.0, "out of sight at first");
        b.show(true, ms(0));
        assert_eq!(b.value(ms(0)), 0.0);
        assert!(b.value(ms(75)) > 0.8, "coming in eases out: {}", b.value(ms(75)));
        assert!(b.running(ms(149)));
        assert_eq!(b.value(ms(150)), 1.0);
        assert!(!b.running(ms(150)));
        b.show(true, ms(500));
        assert!(!b.running(ms(500)), "shown again: nothing moves");
        b.show(false, ms(1000));
        assert!(b.value(ms(1050)) > 0.8, "leaving eases in: {}", b.value(ms(1050)));
        assert!(b.running(ms(1099)));
        assert_eq!(b.value(ms(1100)), 0.0);
        b.show(true, ms(2000));
        let mid = b.value(ms(2040));
        b.show(false, ms(2040));
        assert!((b.value(ms(2040)) - mid).abs() < 1e-6, "no jump when it turns round");
        assert!(b.running(ms(2040 + (LEAVE_MS * mid) as u64 - 1)));
        assert_eq!(b.value(ms(2040 + (LEAVE_MS * mid).ceil() as u64)), 0.0, "the way back takes its share of the time");
        b.show(true, None);
        assert_eq!(b.value(ms(2041)), 1.0, "no live display: in place at once");
        assert!(!b.running(ms(2041)));
    }

    // Shown again while it leaves, a banner turns round where it is from
    // rest, as a transition does, not at once at an ease-out's speed; it
    // comes in without passing its place, in its share of the time. From
    // out of sight it comes in as it always did, to the bit.
    #[test]
    fn a_banner_turned_back_in_starts_from_rest() {
        let t0 = Instant::now();
        let us = |n: u64| Some(t0 + Duration::from_micros(n));
        let mut b = Slide::default();
        b.show(true, us(0));
        for n in (0..=150_000).step_by(997) {
            let t = (Duration::from_micros(n).as_secs_f32() * 1000.0 / ENTER_MS).clamp(0.0, 1.0);
            assert_eq!(b.value(us(n)).to_bits(), (1.0 - (1.0 - t).powi(3)).to_bits(), "from out of sight, at {n} µs");
        }
        b.show(false, us(200_000));
        let at = 260_000;
        let shown = b.value(us(at));
        b.show(true, us(at));
        assert!((b.value(us(at)) - shown).abs() < 1e-6, "no jump");
        let took = ENTER_MS * (1.0 - shown);
        let average = (1.0 - shown) / took;
        let first = b.value(us(at + 500)) - shown;
        assert!(first < 0.25 * average * 0.5, "it started at {} times the average speed", first / 0.5 / average);
        let path: Vec<f32> = (0..=(took * 1000.0) as u64 + 1000).step_by(250).map(|n| b.value(us(at + n))).collect();
        assert!(path.windows(2).all(|w| w[1] >= w[0]) && path.iter().all(|&v| v <= 1.0), "in, never back nor past its place");
        assert_eq!(b.value(us(at + (took * 1000.0).ceil() as u64)), 1.0, "in its share of the time");
    }

    // A marquee 30 pixels long, a pixel every 10 ms: cut for the dwell,
    // then a pixel a step to its end, there for the pause, cut again; each
    // answer says when the next change is due.
    #[test]
    fn a_marquee_dwells_scrolls_pauses_and_starts_again() {
        let (run, step) = (30, Duration::from_millis(10));
        let ms = Duration::from_millis;
        let dwell = ms(MARQUEE_DWELL_MS);
        assert_eq!(marquee_at(ms(0), run, step), (0, dwell + step));
        assert_eq!(marquee_at(dwell + ms(9), run, step), (0, ms(1)), "under a pixel: still cut");
        assert_eq!(marquee_at(dwell + ms(10), run, step), (1, ms(10)));
        assert_eq!(marquee_at(dwell + ms(125), run, step), (12, ms(5)));
        assert_eq!(marquee_at(dwell + ms(300), run, step), (30, ms(MARQUEE_PAUSE_MS)), "at its end, the pause");
        let period = dwell + ms(300) + ms(MARQUEE_PAUSE_MS);
        assert_eq!(marquee_at(period - ms(1), run, step), (30, ms(1)));
        assert_eq!(marquee_at(period, run, step), (0, dwell + step), "cut again, and the dwell");
        assert_eq!(marquee_at(period * 3 + dwell + ms(50), run, step), (5, ms(10)));
    }

    // A bump goes out eased out and back eased in, BUMP_PX at most, never
    // past where it rests, back there at BUMP_MS.
    #[test]
    fn a_bump_goes_out_and_back() {
        let at: Vec<f32> = (0..=130).map(|t| nudge(t as f32)).collect();
        let half = (BUMP_MS / 2.0) as usize;
        assert_eq!(at[0], 0.0);
        assert!((at[half] - BUMP_PX).abs() < 1e-6, "out at half time: {}", at[half]);
        assert!(at[..=half].windows(2).all(|w| w[1] >= w[0]) && at[half..].windows(2).all(|w| w[1] <= w[0]), "out, then back");
        assert!(at.iter().all(|&v| (0.0..=BUMP_PX).contains(&v)), "never past where it rests");
        assert!(at[20] > BUMP_PX * 0.6 && at[half + 10] > BUMP_PX * 0.9, "out eased out, back eased in");
        assert_eq!(at[BUMP_MS as usize], 0.0);
    }

    #[test]
    fn easing_and_durations() {
        assert_eq!(Kind::parse("push"), Some(Kind::Push));
        assert_eq!(Kind::parse("drop"), Some(Kind::Drop));
        assert_eq!(Kind::parse("lift"), Some(Kind::Lift));
        assert_eq!(Kind::parse("fade"), None);
        assert!(Kind::Push.ease(0.5) > 0.8, "entering eases out");
        assert!(Kind::Drop.ease(0.5) > 0.8, "coming down eases out");
        assert!(Kind::Sink.ease(0.5) < 0.2, "leaving eases in");
        assert!(Kind::Lift.ease(0.5) < 0.2, "going back up eases in");
        assert_eq!(Kind::Push.ease(1.2), 1.0);
        assert!(Kind::Sink.duration() < Kind::Push.duration());
        assert!(Kind::Lift.duration() < Kind::Drop.duration());
    }

    const KINDS: [Kind; 6] = [Kind::Push, Kind::Pop, Kind::Rise, Kind::Sink, Kind::Drop, Kind::Lift];

    // A transition nothing takes over from steps through the same eased
    // progress as before, to the bit, and ends on time.
    #[test]
    fn a_fresh_progress_is_the_kinds_easing() {
        let t0 = Instant::now();
        for k in KINDS {
            let p = Progress::new(k, t0);
            let dur = k.duration().as_secs_f32();
            for us in (0..=k.duration().as_micros() as u64 + 2000).step_by(397) {
                let now = t0 + Duration::from_micros(us);
                let t = now.duration_since(t0).as_secs_f32() / dur;
                assert_eq!(p.at(now).to_bits(), k.ease(t).to_bits(), "{k:?} at {us} µs");
            }
            assert!(!p.done(t0 + k.duration() - Duration::from_micros(1)) && p.done(t0 + k.duration()));
        }
    }

    // Back while a page slides in: the page turns round where it is (the
    // pop's offsets at the progress it starts from are the push's at the
    // moment), from rest, and slides back out in the share of a pop's time
    // the way back is, never past the end.
    #[test]
    fn turned_round_it_goes_back_from_where_it_is() {
        let t0 = Instant::now();
        let at = |ms: u64| t0 + Duration::from_millis(ms);
        let w = 480;
        let pairs = [(Kind::Push, Kind::Pop), (Kind::Pop, Kind::Push), (Kind::Rise, Kind::Sink), (Kind::Sink, Kind::Rise), (Kind::Drop, Kind::Lift), (Kind::Lift, Kind::Drop)];
        for (running, back) in pairs {
            let p = Progress::new(running, t0);
            let q = p.back(back, at(60));
            let shown = p.at(at(60));
            assert!((q.at(at(60)) - (1.0 - shown)).abs() < 1e-6, "{running:?}: no jump");
            if matches!(running, Kind::Push | Kind::Pop | Kind::Drop | Kind::Lift) {
                assert_eq!(offsets(back, q.at(at(60)), w), offsets(running, shown, w), "{running:?}: the pages where they were");
            }
            assert_eq!(q.speed(at(60)), 0.0, "{running:?}: from rest");
            let took = (back.duration().as_secs_f32() * 1000.0 * shown).ceil() as u64;
            assert!(!q.done(at(60 + took - 1)) && q.done(at(60 + took)), "{running:?}: the share of the time");
            let path: Vec<f32> = (60..=60 + took).map(|ms| q.at(at(ms))).collect();
            assert!(path.windows(2).all(|v| v[1] >= v[0]) && path.iter().all(|&v| v <= 1.0), "{running:?}: never back nor past the end");
        }
    }

    // Back again while the page on top slides out: the next pop starts
    // from the picture shown at the speed it moves, eases out to rest
    // without passing the end, in a pop's time.
    #[test]
    fn a_pop_after_a_pop_goes_on_at_the_speed_shown() {
        let t0 = Instant::now();
        let at = |ms: f32| t0 + Duration::from_secs_f32(ms / 1000.0);
        for when in [10.0, 40.0, 90.0, 140.0] {
            let first = Progress::new(Kind::Pop, t0);
            let next = first.after(Kind::Pop, at(when));
            assert_eq!(next.at(at(when)), 0.0);
            let (v0, v1) = (first.speed(at(when)), next.speed(at(when)));
            assert!((v1 - v0).abs() <= 1e-3 * v0.max(1.0), "at {when} ms: {v0} then {v1} a second");
            let path: Vec<f32> = (0..=150).map(|ms| next.at(at(when + ms as f32))).collect();
            assert!(path.windows(2).all(|v| v[1] >= v[0]) && path.iter().all(|&v| v <= 1.0));
            assert_eq!(path[150], 1.0);
        }
        let fresh = Progress::new(Kind::Push, t0).after(Kind::Push, at(50.0));
        assert_eq!(fresh.speed(at(50.0)).to_bits(), Progress::new(Kind::Push, at(50.0)).speed(at(50.0)).to_bits(), "a push over a push starts afresh");
    }

    #[test]
    fn which_transitions_turn_round() {
        assert_eq!(turn(Kind::Push, "a/list", Kind::Pop, "a/list"), Turn::Back, "Back to where the push came from");
        assert_eq!(turn(Kind::Pop, "a/item", Kind::Push, "a/item"), Turn::Back);
        assert_eq!(turn(Kind::Push, "a/list", Kind::Pop, "b/home"), Turn::Over, "Back further than that");
        assert_eq!(turn(Kind::Pop, "a/item", Kind::Pop, "a/list"), Turn::Over, "two Backs");
        assert_eq!(turn(Kind::Push, "a/list", Kind::Push, "a/item"), Turn::Over);
        assert_eq!(turn(Kind::Rise, "a/list", Kind::Sink, "b/other"), Turn::Back, "a menu closes whatever it opened");
        assert_eq!(turn(Kind::Sink, "a/list", Kind::Rise, "a/list"), Turn::Back);
        assert_eq!(turn(Kind::Push, "a/list", Kind::Rise, "a/item"), Turn::Over);
        assert_eq!(turn(Kind::Drop, "system/sys.idle", Kind::Lift, "system/sys.idle"), Turn::Back, "Back while the centre comes down");
        assert_eq!(turn(Kind::Lift, "system/sys.notifs", Kind::Drop, "system/sys.notifs"), Turn::Back, "asked for again while it goes up");
        assert_eq!(turn(Kind::Drop, "system/sys.menu", Kind::Lift, "system/sys.idle"), Turn::Over, "to another page than it came down over");
        assert_eq!(turn(Kind::Drop, "system/sys.idle", Kind::Push, "app/main"), Turn::Over);
    }

    // A frame carried while the steps run changes a box of the new picture:
    // what the steps take of the pictures, made again only there, is what
    // making it afresh from the changed picture makes.
    #[test]
    fn made_again_where_a_frame_changed_it() {
        let (w, h) = (12, 10);
        let pn = Panel { x0: 2, y0: 4, x1: 10, y1: 8 };
        let plans = [
            Plan::Slide { kind: Kind::Push, top: 1, bottom: 9 },
            Plan::Slide { kind: Kind::Pop, top: 1, bottom: 9 },
            Plan::Slide { kind: Kind::Drop, top: 1, bottom: 9 },
            Plan::Slide { kind: Kind::Lift, top: 1, bottom: 9 },
            Plan::Panel { kind: Kind::Rise, pn, clip: 9, menu: true, top: 1, k: scrim_k(0.4) },
            Plan::Panel { kind: Kind::Sink, pn, clip: 9, menu: true, top: 1, k: 256 },
            Plan::Grow { kind: Kind::Push, top: 1, bottom: 9, from: pn, r: 2 },
            Plan::Grow { kind: Kind::Pop, top: 1, bottom: 9, from: pn, r: 2 },
        ];
        let (old, new) = (pic(w, h, 10), pic(w, h, 200));
        for plan in plans {
            let mut made = plan.made(Vec::new(), &old, &new, w);
            let mut changed = new.clone();
            for y in 0..3 {
                for x in 3..7 {
                    changed[(y * w + x) * 4..(y * w + x) * 4 + 3].copy_from_slice(&[77, 66, 55]);
                }
            }
            if !made.is_empty() {
                plan.remade(&mut made, &changed, w, 3, 0, 7, 3);
            }
            assert_eq!(made, plan.made(Vec::new(), &old, &changed, w), "{plan:?}");
        }
    }
}
