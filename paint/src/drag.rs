//! The renderer following a finger itself (feature "drag",
//! 23-renderer-protocol.md §3 and §4; 37-motion.md §5 item 12). Where the frame
//! offers it (`drag`), a finger past the slop is taken from the Shell:
//! dragged in from the left or the right edge, the page goes with it over
//! the page Back shows; dragged sideways on an image, the image beside
//! comes in next to it; dragged up or down, the body scrolls. Each moves
//! with the finger every period of the panel, with no frame from the
//! Shell; let go, the page settles from the finger's speed, through or
//! back (gesture.rs), the body flung scrolls on, and a finger coming down
//! meanwhile catches either where it is. The Shell hears when a gesture
//! is taken, and when it goes through (it changes once, then) or ends;
//! until its frame of the page gone to comes, that page's picture stays.

use std::time::{Duration, Instant};

use serde_json::json;

use crate::gesture::{self, Fling, Settle, Tracker};
use crate::touch::Phase;
use crate::{canvas, frame, give_back, give_up, gpu, kms, look, motion, paint, spare, spare_clear, spare_pixmap, zoomed, Renderer};

/// What a finger drags.
#[derive(Clone, Copy, PartialEq, Debug)]
pub(crate) enum Kind {
    Back,
    Side,
    Scroll,
}

impl Kind {
    fn name(self) -> &'static str {
        match self {
            Kind::Back => "back",
            Kind::Side => "side",
            Kind::Scroll => "scroll",
        }
    }
}

/// What became of a finger's report.
pub(crate) enum Touch {
    /// The Shell's, as without drags.
    Shell,
    /// The Shell's, a finger that came down on the body flung and stopped
    /// it (`caught`): no tap.
    Caught,
    /// The renderer's.
    Mine,
}

/// Whose a finger is: not yet anyone's past the Shell's (within the slop,
/// the Shell is told of it as of any), the renderer's, the Shell's, or
/// nobody's (it came down on a page gone through).
#[derive(Clone, Copy, PartialEq, Debug)]
enum Took {
    Not,
    Mine(Kind),
    Shell,
    Dropped,
}

/// What the frame lets a finger that came down there drag: `back` the way
/// Back is dragged from the edge it came down at (1.0 to the right from
/// the left edge, -1.0 to the left from the right edge, 0.0 none).
#[derive(Clone, Copy, Default, Debug)]
struct Offer {
    back: f32,
    prev: bool,
    next: bool,
    scroll: bool,
}

/// The finger followed: on which touchscreen, where it came down, its
/// reports, what it may drag, whose it is; the page Back shows, drawn at
/// its coming down near the edge.
pub(crate) struct Finger {
    dev: u32,
    x0: f32,
    y0: f32,
    track: Tracker,
    offer: Offer,
    took: Took,
    under: Option<tiny_skia::Pixmap>,
}

/// The pictures a dragged page moves over: the page Back shows (and the
/// same dimmed), the same given to the GPU (gpu::Pic::Under, which dims
/// it as a pop's step does), or the frame with the image beside instead
/// (each drawn once, when first needed: `tried`).
enum Pics {
    Back { under: tiny_skia::Pixmap, dim: Vec<u8> },
    Under,
    Side { prev: Option<tiny_skia::Pixmap>, next: Option<tiny_skia::Pixmap>, tried: [bool; 2] },
}

/// A page dragged: how far (`x`, a share of the width, to the right
/// positive, within lo..hi), where the finger on it now took it (`base`),
/// let go and settling, gone through and waiting for the Shell's frame
/// since when; the panel rows it moves; the step on the panel, whether it
/// is out of date, and whether the next is compared whole.
pub(crate) struct Pull {
    kind: Kind,
    n: u64,
    screen: String,
    x: f32,
    lo: f32,
    hi: f32,
    base: f32,
    settle: Option<Settle>,
    committed: Option<Instant>,
    pics: Pics,
    rows: (usize, usize),
    out: Option<tiny_skia::Pixmap>,
    dirty: bool,
    whole: bool,
}

/// The body scrolled by the renderer: from where the finger took it, to
/// `offset` of at most `max`; flung; when the Shell last heard; ended (the
/// Shell told) until a frame of the Shell's shows it; drawn there or not.
pub(crate) struct Scroll {
    n: u64,
    screen: String,
    from: f32,
    offset: f32,
    max: f32,
    fling: Option<Fling>,
    told: Option<Instant>,
    ended: bool,
    dirty: bool,
}

/// What a frame that came while a page is dragged does to it: nothing
/// (None); goes under it (Kept: drawn, not shown; the drag goes on); ends
/// it, being the page it went through to (Landed: shown, no transition);
/// cuts it short (Cut: a transition into it starts from the picture the
/// panel shows).
pub(crate) enum Under {
    None,
    Kept,
    Landed,
    Cut(Option<tiny_skia::Pixmap>),
}

/// The members of a frame that are the page (the Shell's `drag.back`).
const PAGE: [&str; 11] = ["screen", "title", "loading", "skeleton", "busy", "layout", "body", "focus", "scroll", "soft", "idle"];

impl Pull {
    /// Its pictures' memory, for the next (`Renderer::spare`); the step
    /// on the panel, if wanted, kept.
    fn leave(self, sp: &mut Vec<Vec<u8>>, keep: bool) -> Option<tiny_skia::Pixmap> {
        let pics = match self.pics {
            Pics::Back { under, dim } => [Some(under.take()), Some(dim)],
            Pics::Under => [None, None],
            Pics::Side { prev, next, .. } => [prev.map(|p| p.take()), next.map(|n| n.take())],
        };
        let (kept, out) = if keep { (self.out, None) } else { (None, self.out) };
        for b in pics.into_iter().flatten().chain(out.map(|o| o.take())) {
            give_back(sp, b);
        }
        kept
    }

    #[cfg(test)]
    pub(crate) fn settling(&self) -> bool {
        self.settle.is_some()
    }
}

impl Renderer {
    fn tell(&self, kind: Kind, phase: &str, n: u64, screen: &str, more: serde_json::Value) {
        let mut m = json!({"t": "drag", "kind": kind.name(), "phase": phase, "n": n, "screen": screen});
        if let (Some(m), serde_json::Value::Object(more)) = (m.as_object_mut(), more) {
            m.extend(more);
        }
        (self.out)(&m);
    }

    /// The frame's width in logical pixels.
    fn logical_width(&self) -> f32 {
        self.width as f32 / zoomed(self.scale, &self.current)
    }

    /// Pages move as drawn: with standard motion, not through the
    /// magnifier or a colour filter. A page dragged back moves on either
    /// path (on the GPU as a pop's step onto the page under), the image
    /// beside only on the CPU (gesture.rs's rows).
    fn pages_move(&self) -> bool {
        self.current.motion.is_empty() && look::Look::of(&self.current).plain()
    }

    fn offer(&self, x: f32, hit: &paint::Hit) -> Offer {
        let Some(d) = self.current.drag.as_ref().filter(|_| self.run.is_none() && self.current.overlay.is_none()) else { return Offer::default() };
        let body = matches!(hit, paint::Hit::Body(s, _) if *s == self.current.screen);
        let pages = self.pages_move();
        let side = d.side.as_ref().filter(|_| pages && body && self.gpu.is_none());
        let back = match () {
            _ if !pages || d.back.is_none() => 0.0,
            _ if x < gesture::EDGE => 1.0,
            _ if x >= self.logical_width() - gesture::EDGE => -1.0,
            _ => 0.0,
        };
        Offer {
            back,
            prev: side.is_some_and(|s| s.prev.is_some()),
            next: side.is_some_and(|s| s.next.is_some()),
            scroll: d.scroll && body && self.current.motion != "off" && paint::scroll_room(&self.state).0 > 0.0,
        }
    }

    /// A finger's report at (x, y) (logical pixels) at `at` (a monotonic
    /// clock); `takes`: the renderer passes touches on now (lit, not
    /// magnified); hit: what it came down on.
    #[allow(clippy::too_many_arguments)]
    pub(crate) fn dragged(&mut self, dev: u32, phase: Phase, x: f32, y: f32, at: Duration, takes: bool, hit: Option<&paint::Hit>) -> Touch {
        let now = Instant::now();
        match phase {
            Phase::Down => self.finger_down(dev, x, y, at, takes, hit, now),
            _ if self.finger.as_ref().is_none_or(|f| f.dev != dev) => Touch::Shell,
            Phase::Move => self.finger_move(x, y, at, now),
            Phase::Up | Phase::Cancel => self.finger_up(phase == Phase::Cancel, x, y, at, now),
        }
    }

    #[allow(clippy::too_many_arguments)]
    fn finger_down(&mut self, dev: u32, x: f32, y: f32, at: Duration, takes: bool, hit: Option<&paint::Hit>, now: Instant) -> Touch {
        if self.finger.as_ref().is_some_and(|f| f.dev != dev) {
            return Touch::Shell;
        }
        let mut f = Finger { dev, x0: x, y0: y, track: Tracker::default(), offer: Offer::default(), took: Took::Not, under: None };
        f.track.add(at, x, y);
        // A page let go and still moving is caught where it is, and the
        // finger drags it on; one gone through takes no finger.
        if let Some(p) = self.pull.as_mut() {
            f.took = Took::Dropped;
            if p.committed.is_none() && takes {
                (p.settle, p.base, f.took) = (None, p.x, Took::Mine(p.kind));
            }
            self.finger = Some(f);
            return Touch::Mine;
        }
        let caught = self.scroll.as_ref().is_some_and(|s| s.fling.is_some());
        if caught {
            if let Some(s) = self.scroll.as_mut() {
                s.offset = s.fling.take().map_or(s.offset, |fl| fl.at(now));
                s.dirty = true;
            }
            self.end_scroll();
        }
        if !takes {
            self.finger = None;
            return Touch::Shell;
        }
        f.offer = hit.map_or_else(Offer::default, |h| self.offer(x, h));
        // Drawn now, while the finger is still within the slop.
        if f.offer.back != 0.0 {
            f.under = self.back_page();
            if f.under.is_none() {
                f.offer.back = 0.0;
            }
        }
        self.finger = Some(f);
        if caught {
            Touch::Caught
        } else {
            Touch::Shell
        }
    }

    fn finger_move(&mut self, x: f32, y: f32, at: Duration, now: Instant) -> Touch {
        let lw = self.logical_width();
        let Some(f) = self.finger.as_mut() else { return Touch::Shell };
        f.track.add(at, x, y);
        let (dx, dy) = (x - f.x0, y - f.y0);
        match f.took {
            Took::Shell => Touch::Shell,
            Took::Dropped => Touch::Mine,
            Took::Mine(Kind::Scroll) => {
                self.scroll_to(dy, now);
                Touch::Mine
            }
            Took::Mine(_) => {
                if let Some(p) = self.pull.as_mut() {
                    p.x = (p.base + dx / lw).clamp(p.lo, p.hi);
                    p.dirty = true;
                }
                self.side_pics();
                self.wake();
                Touch::Mine
            }
            Took::Not if dx.hypot(dy) < gesture::SLOP => Touch::Shell,
            Took::Not => {
                let o = f.offer;
                let sideways = dy.abs() < dx.abs();
                let kind = match () {
                    _ if sideways && dx * o.back > 0.0 => Some(Kind::Back),
                    _ if sideways && (dx > 0.0 && o.prev || dx < 0.0 && o.next) => Some(Kind::Side),
                    _ if !sideways && o.scroll => Some(Kind::Scroll),
                    _ => None,
                };
                match kind {
                    Some(k) => {
                        self.take(k, dx, dy, now);
                        Touch::Mine
                    }
                    None => {
                        f.took = Took::Shell;
                        Touch::Shell
                    }
                }
            }
        }
    }

    /// The finger past the slop is the renderer's from now: the Shell
    /// forgets its touch and hears no more of it.
    fn take(&mut self, kind: Kind, dx: f32, dy: f32, now: Instant) {
        let Some(f) = self.finger.as_mut() else { return };
        f.took = Took::Mine(kind);
        let (dev, under, offer) = (f.dev, f.under.take(), f.offer);
        self.touching.remove(&dev);
        self.drags += 1;
        let (n, screen) = (self.drags, self.current.screen.clone());
        self.tell(kind, "start", n, &screen, json!({}));
        let s = zoomed(self.scale, &self.current);
        match kind {
            Kind::Scroll => {
                let (max, shown) = paint::scroll_room(&self.state);
                let from = self.state.held.unwrap_or(shown);
                self.scroll = Some(Scroll { n, screen, from, offset: from, max, fling: None, told: None, ended: false, dirty: true });
                self.state.held = Some(from);
                self.scroll_to(dy, now);
            }
            Kind::Back | Kind::Side => {
                let h = self.height as usize;
                let under = under.map(|u| self.under_to_gpu(u));
                let (pics, lo, hi, (top, bottom)) = match (kind, under) {
                    (Kind::Back, Some(Ok(()))) => (Pics::Under, offer.back.min(0.0), offer.back.max(0.0), paint::page_rows(&self.state, s)),
                    (Kind::Back, Some(Err(under))) => {
                        let mut dim = spare(&mut self.spare, under.data().len());
                        motion::dimmed(&mut dim, under.data());
                        (Pics::Back { under, dim }, offer.back.min(0.0), offer.back.max(0.0), paint::page_rows(&self.state, s))
                    }
                    _ => (
                        Pics::Side { prev: None, next: None, tried: [false; 2] },
                        if offer.next { -1.0 } else { 0.0 },
                        if offer.prev { 1.0 } else { 0.0 },
                        paint::body_rows(&self.state, s),
                    ),
                };
                let x = (dx / self.logical_width()).clamp(lo, hi);
                // Unless a step is on the panel it shows the layers' screen,
                // which the first step differs from only in the rows moved.
                let whole = self.stepped;
                self.pull = Some(Pull { kind, n, screen, x, lo, hi, base: 0.0, settle: None, committed: None, pics, rows: (top.min(h), bottom.min(h)), out: None, dirty: true, whole });
                self.side_pics();
                self.wake();
            }
        }
    }

    /// The page under a page dragged back, given to the GPU where it
    /// composes (its memory spare again), else the CPU's to step (Err; so
    /// too when the GPU fails: the CPU takes the panel).
    fn under_to_gpu(&mut self, under: tiny_skia::Pixmap) -> Result<(), tiny_skia::Pixmap> {
        let Some(g) = self.gpu.as_mut() else { return Err(under) };
        if let Err(e) = g.put_under(&under) {
            if let Some(d) = self.display.as_mut() {
                give_up(d, &mut self.gpu, &mut self.layers, self.fonts, e);
            }
            (self.redo, self.on_panel) = (true, false);
            return Err(under);
        }
        give_back(&mut self.spare, under.take());
        Ok(())
    }

    fn finger_up(&mut self, cancel: bool, x: f32, y: f32, at: Duration, now: Instant) -> Touch {
        let Some(mut f) = self.finger.take() else { return Touch::Shell };
        if let Some(u) = f.under.take() {
            give_back(&mut self.spare, u.take());
        }
        f.track.lift(at, x, y);
        let (vx, vy) = f.track.velocity(at);
        let lw = self.logical_width();
        let headless = self.display.is_none();
        match f.took {
            Took::Not | Took::Shell => Touch::Shell,
            Took::Dropped => Touch::Mine,
            Took::Mine(Kind::Scroll) => {
                if let Some(s) = self.scroll.as_mut() {
                    s.fling = Fling::new(s.offset, -vy, s.max, now).filter(|_| !cancel);
                    // Headless, nothing is drawn between: it stops at once.
                    if let Some(fl) = s.fling.filter(|_| headless) {
                        (s.offset, s.fling) = (fl.end(), None);
                    }
                }
                if self.scroll.as_ref().is_some_and(|s| s.fling.is_none()) {
                    self.end_scroll();
                }
                self.wake();
                Touch::Mine
            }
            Took::Mine(kind) => {
                let Some(p) = self.pull.as_mut() else { return Touch::Mine };
                let way = if p.x != 0.0 { p.x.signum() } else { 0.0 };
                let far = if kind == Kind::Back { gesture::SWIPE } else { lw / 2.0 };
                let to = if !cancel && way != 0.0 && gesture::commits(p.x.abs() * lw, vx * way, far) { way } else { 0.0 };
                p.settle = Some(Settle::new(p.x, to, vx / lw, (p.lo, p.hi), now));
                if headless {
                    p.x = to;
                    self.pull_ends(to, now);
                } else {
                    self.wake();
                }
                Touch::Mine
            }
        }
    }

    /// The body scrolled as the finger dragged it dy since it came down;
    /// the Shell hears where at most every gesture::REPORT.
    fn scroll_to(&mut self, dy: f32, now: Instant) {
        self.drag_anchored();
        if let Some(s) = self.scroll.as_mut() {
            s.offset = (s.from - dy).clamp(0.0, s.max);
            s.dirty = true;
            self.state.held = Some(s.offset);
        }
        self.report_scroll(now);
        self.wake();
    }

    /// Frames of a page updated under the finger kept a node of the body
    /// in place (paint::arrange, the Shell's `scroll.anchor`): the body
    /// dragged, flung or let go goes on from where that moved it, as far
    /// as it goes now.
    pub(crate) fn drag_anchored(&mut self) {
        let by = std::mem::take(&mut self.state.anchored);
        let Some(s) = self.scroll.as_mut().filter(|_| by != 0.0) else { return };
        let max = paint::scroll_room(&self.state).0;
        (s.from, s.offset, s.max, s.dirty) = (s.from + by, (s.offset + by).clamp(0.0, max), max, true);
        s.fling = s.fling.map(|f| f.shifted(by, max));
    }

    fn report_scroll(&mut self, now: Instant) {
        let Some(s) = self.scroll.as_mut().filter(|s| s.told.is_none_or(|t| now.duration_since(t) >= gesture::REPORT)) else { return };
        s.told = Some(now);
        let (n, screen, offset) = (s.n, s.screen.clone(), s.offset);
        self.tell(Kind::Scroll, "move", n, &screen, json!({"offset": tenth(offset)}));
    }

    /// The scroll stopped where it is (the tenth the Shell's frames will
    /// say): the Shell hears it, and the body stays there until a frame of
    /// the Shell's shows it.
    fn end_scroll(&mut self) {
        let Some(s) = self.scroll.as_mut().filter(|s| !s.ended) else { return };
        (s.ended, s.fling, s.offset) = (true, None, tenth(s.offset));
        let (n, screen, offset) = (s.n, s.screen.clone(), s.offset);
        self.state.held = Some(offset);
        self.tell(Kind::Scroll, "end", n, &screen, json!({"offset": offset}));
    }

    /// A pull at rest at `to`: back where it was (the Shell hears it went
    /// back, the page is on the panel again) or through (the Shell hears
    /// to go there; its picture stays until the Shell's frame of it).
    fn pull_ends(&mut self, to: f32, now: Instant) {
        let Some(p) = self.pull.as_mut() else { return };
        p.settle = None;
        let (kind, n, screen) = (p.kind, p.n, p.screen.clone());
        if to == 0.0 {
            self.drop_pull();
            self.tell(kind, "cancel", n, &screen, json!({}));
            return;
        }
        let more = if kind == Kind::Side { json!({"dir": if to > 0.0 { -1 } else { 1 }}) } else { json!({}) };
        if self.display.is_some() {
            p.committed = Some(now);
        } else {
            self.drop_pull();
        }
        self.tell(kind, "commit", n, &screen, more);
    }

    /// The next step at once, unless one is due already or the panel is
    /// dark.
    fn wake(&mut self) {
        if self.display.is_some() && self.lit && self.due_at.is_none() {
            self.due_at = Some(Instant::now());
        }
    }

    /// Whether a drag needs steps: a finger on what it drags (resting a
    /// moment, it is still motion to the panel's rate), a page moved or
    /// settling, the body moved or flung.
    pub(crate) fn drag_moving(&self) -> bool {
        self.finger.as_ref().is_some_and(|f| matches!(f.took, Took::Mine(_)))
            || self.pull.as_ref().is_some_and(|p| p.committed.is_none() && (p.dirty || p.settle.is_some()))
            || self.scroll.as_ref().is_some_and(|s| s.dirty || s.fling.is_some())
    }

    /// When a page gone through has waited for the Shell's frame long
    /// enough.
    pub(crate) fn drag_deadline(&self) -> Option<Instant> {
        self.pull.as_ref().and_then(|p| p.committed).map(|t| t + gesture::HOLD)
    }

    /// The Shell's frame of the page gone through did not come: the frame
    /// it last sent shows.
    pub(crate) fn drag_expire(&mut self) {
        if self.drag_deadline().is_none_or(|t| Instant::now() < t) {
            return;
        }
        self.drop_pull();
        self.show_layers();
    }

    /// The page dragged is done with, its pictures' memory spare.
    fn drop_pull(&mut self) {
        if let Some(p) = self.pull.take() {
            p.leave(&mut self.spare, false);
        }
    }

    /// A finger coming down on a transition into a frame that offers a drag
    /// ends it there, the page settled on the panel: what the finger drags,
    /// flings or pulls back is that page, as on one at rest (nothing is
    /// offered while one runs). With no drag offered the Shell takes every
    /// report, on the page settled already, and the transition runs on.
    pub(crate) fn finger_ends_run(&mut self) {
        if !self.lit || self.current.drag.is_none() || self.current.overlay.is_some() || look::Look::of(&self.current).zoom > 0.0 {
            return;
        }
        let Some(r) = self.run.take() else { return };
        r.leave(&mut self.spare);
        self.state.moving = false;
        self.show_layers();
        self.schedule(true);
    }

    /// The layers' screen onto the panel, compared whole (a drag's step was there).
    fn show_layers(&mut self) {
        let (width, height, fonts) = (self.width, self.height, self.fonts);
        let s = zoomed(self.scale, &self.current);
        let Some(d) = self.display.as_mut() else { return };
        self.redo |= crate::show(d, &mut self.gpu, &mut self.layers, &[], true, width, height, s, fonts, &self.current, &mut self.state, &mut self.ptr);
        self.stepped = false;
        self.on_panel = !self.redo;
    }

    /// A step of what a finger drags or let go of, if anything: the page
    /// composed where it is, the body drawn where it is scrolled; then the
    /// next is scheduled.
    pub(crate) fn drag_step(&mut self) -> bool {
        if !self.drag_moving() {
            return false;
        }
        let now = Instant::now();
        let shown = if self.pull.is_some() { self.pull_step(now) } else { self.scroll_step(now) };
        self.schedule(shown);
        true
    }

    fn pull_step(&mut self, now: Instant) -> bool {
        self.side_pics();
        let Some(p) = self.pull.as_mut() else { return false };
        if let Some(s) = p.settle {
            (p.x, p.dirty) = (s.at(now), true);
        }
        let mut shown = false;
        let on_gpu = matches!(p.pics, Pics::Under);
        if let (true, true, Some(d)) = (p.dirty, on_gpu, self.display.as_mut()) {
            let t0 = Instant::now();
            let plan = motion::Plan::Slide { kind: motion::Kind::Pop, top: p.rows.0, bottom: p.rows.1 };
            let res = match self.gpu.as_mut() {
                Some(g) => g.transition(&plan, p.x, gpu::Pic::Screen(g.front()), gpu::Pic::Under).and_then(|()| {
                    self.trace.step(t0);
                    let t1 = Instant::now();
                    g.show(d, gpu::Pic::Step, None).map(|()| t1)
                }),
                None => Err("the GPU took the panel no longer".to_string()),
            };
            match res {
                Ok(t1) => {
                    p.dirty = false;
                    let wait = self.trace.shown(t1, d);
                    self.cost = t0.elapsed().saturating_sub(wait).max(self.cost * 7 / 8);
                    self.stepped = true;
                    shown = true;
                }
                // The page under was the GPU's: the drag goes back, the CPU
                // has the panel.
                Err(e) => {
                    if self.gpu.is_some() {
                        give_up(d, &mut self.gpu, &mut self.layers, self.fonts, e);
                    }
                    let (kind, n, screen) = (p.kind, p.n, p.screen.clone());
                    self.drop_pull();
                    self.drop_finger(kind);
                    self.tell(kind, "cancel", n, &screen, json!({}));
                    (self.redo, self.on_panel, self.stepped) = (true, false, false);
                    return false;
                }
            }
        } else if let (true, Some(d)) = (p.dirty, self.display.as_mut()) {
            let t0 = Instant::now();
            let page = self.layers.screen();
            let w = page.width() as usize;
            // Each step writes every pixel of it.
            let out = p.out.get_or_insert_with(|| spare_pixmap(&mut self.spare, page, false));
            match &p.pics {
                Pics::Back { under, dim } => gesture::back_step(out.data_mut(), page.data(), under.data(), dim, w, p.rows.0, p.rows.1, p.x),
                Pics::Under => {}
                Pics::Side { prev, next, .. } => gesture::side_step(out.data_mut(), page.data(), prev.as_ref().map(|p| p.data()), next.as_ref().map(|n| n.data()), w, p.rows.0, p.rows.1, p.x),
            }
            self.trace.step(t0);
            let t1 = Instant::now();
            let moving = [kms::Rect { x0: 0, y0: p.rows.0, x1: w, y1: p.rows.1 }];
            d.show(out, (!p.whole).then_some(&moving[..]));
            (p.dirty, p.whole) = (false, false);
            let wait = self.trace.shown(t1, d);
            self.cost = t0.elapsed().saturating_sub(wait).max(self.cost * 7 / 8);
            self.stepped = true;
            shown = true;
        }
        if let Some(s) = p.settle.filter(|s| s.done(now)) {
            self.pull_ends(s.to(), now);
        }
        shown
    }

    /// The picture beside the image the way it is dragged now, drawn the
    /// first time it is: as the finger goes that way, before the steps.
    fn side_pics(&mut self) {
        let want = match self.pull.as_ref() {
            Some(Pull { pics: Pics::Side { tried, .. }, x, .. }) if *x > 0.0 && !tried[0] => true,
            Some(Pull { pics: Pics::Side { tried, .. }, x, .. }) if *x < 0.0 && !tried[1] => false,
            _ => return,
        };
        let pic = self.side_page(want);
        if let Some(Pull { pics: Pics::Side { prev, next, tried }, .. }) = self.pull.as_mut() {
            tried[usize::from(!want)] = true;
            *(if want { prev } else { next }) = pic;
        }
    }

    fn scroll_step(&mut self, now: Instant) -> bool {
        self.drag_anchored();
        let Some(s) = self.scroll.as_mut() else { return false };
        let mut stopped = false;
        if let Some(f) = s.fling {
            (s.offset, s.dirty) = (f.at(now), true);
            stopped = f.done(now);
        }
        let draw = std::mem::take(&mut s.dirty);
        let offset = s.offset;
        if stopped {
            self.end_scroll();
        } else if self.scroll.as_ref().is_some_and(|s| s.fling.is_some()) {
            self.report_scroll(now);
        }
        if !(draw || self.state.now.is_some() && paint::animating(&self.state)) {
            return false;
        }
        self.state.held = Some(offset);
        let (width, height, fonts) = (self.width, self.height, self.fonts);
        let s = zoomed(self.scale, &self.current);
        let Some(d) = self.display.as_mut() else { return false };
        let t0 = Instant::now();
        self.trace.puts = d.puts;
        self.state.now = if self.current.motion == "off" { None } else { Some(t0) };
        let changed = crate::redraw(&mut self.layers, width, height, s, fonts, &self.current, &mut self.state);
        let painted: usize = changed.iter().map(|r| (r.x1 - r.x0) * (r.y1 - r.y0)).sum();
        self.trace.drawn(t0, painted as f32 / (width * height) as f32);
        let t1 = Instant::now();
        let moved = std::mem::take(&mut self.stepped);
        if crate::show(d, &mut self.gpu, &mut self.layers, &changed, moved, width, height, s, fonts, &self.current, &mut self.state, &mut self.ptr) {
            (self.redo, self.on_panel) = (true, false);
        }
        let wait = self.trace.shown(t1, d);
        self.cost = t0.elapsed().saturating_sub(wait).max(self.cost * 7 / 8);
        true
    }

    /// What the drags make of the frame just taken, before it is drawn
    /// (`fresh`: it starts a transition). A finger not yet taken is the
    /// Shell's once another page or a menu shows; the body scrolled goes
    /// back to the Shell's frames once one shows where it stopped, or
    /// another page; a page dragged goes on under a frame of its page (the
    /// clock), lands on the Shell's frame of the page it went through to,
    /// and is cut short by any other.
    pub(crate) fn drag_frame(&mut self, fresh: bool) -> Under {
        let screen = self.current.screen.clone();
        let over = self.current.overlay.is_some();
        if let Some(f) = self.finger.as_mut().filter(|f| f.took == Took::Not && (over || screen != self.screen)) {
            f.took = Took::Shell;
        }
        if let Some(s) = self.scroll.as_ref() {
            let gone = s.screen != screen || over;
            let shown = s.ended && self.current.scroll.offset.is_none_or(|o| (o - s.offset).abs() < 0.5);
            if gone {
                self.end_scroll();
            }
            if gone || shown {
                self.scroll = None;
                self.state.held = None;
                self.drop_finger(Kind::Scroll);
            }
        }
        let Some(p) = self.pull.as_ref() else { return Under::None };
        let landed = self.current.drag.as_ref().is_some_and(|d| d.done == p.n);
        let moved = screen != p.screen;
        let under = match p.committed {
            Some(_) if landed || moved && !over => Under::Landed,
            Some(_) if over => Under::Cut(None),
            None if moved || over || fresh || !self.pages_move() => Under::Cut(None),
            _ => return Under::Kept,
        };
        let p = self.pull.take().expect("a pull");
        self.drop_finger(p.kind);
        if p.committed.is_none() {
            self.tell(p.kind, "cancel", p.n, &p.screen, json!({}));
        }
        let shown = p.leave(&mut self.spare, matches!(under, Under::Cut(_)));
        match under {
            Under::Cut(_) => Under::Cut(shown),
            u => u,
        }
    }

    /// The finger dragging what kind was dragging takes nothing more.
    fn drop_finger(&mut self, kind: Kind) {
        if let Some(f) = self.finger.as_mut().filter(|f| f.took == Took::Mine(kind)) {
            f.took = Took::Dropped;
        }
    }

    /// A frame of the page dragged, drawn under the drag: its next step
    /// shows it.
    pub(crate) fn draw_under(&mut self) {
        let (width, height, fonts) = (self.width, self.height, self.fonts);
        let s = zoomed(self.scale, &self.current);
        self.state.now = if self.current.motion == "off" { None } else { Some(Instant::now()) };
        let changed = crate::redraw(&mut self.layers, width, height, s, fonts, &self.current, &mut self.state);
        self.last_s = s;
        // On the GPU the steps go from the screen composed last.
        if let Some(Err(e)) = self.gpu.as_mut().filter(|_| !changed.is_empty()).map(|g| g.compose(&mut self.layers)) {
            if let Some(d) = self.display.as_mut() {
                give_up(d, &mut self.gpu, &mut self.layers, self.fonts, e);
            }
            (self.redo, self.on_panel) = (true, false);
        }
        if let Some(p) = self.pull.as_mut().filter(|p| p.committed.is_none() && !changed.is_empty()) {
            (p.dirty, p.whole) = (true, true);
            self.wake();
        }
    }

    /// The drags as they stand, for the stats file: whose the finger is,
    /// the page dragged (settling, or gone through and waiting for the
    /// Shell's frame so long), the body scrolled (ended and held until a
    /// frame of the Shell's shows it, or flung).
    pub(crate) fn drag_report(&self) -> serde_json::Value {
        let finger = match self.finger.as_ref().map(|f| f.took) {
            None => "none".to_string(),
            Some(Took::Not) => "not taken".to_string(),
            Some(Took::Mine(k)) => format!("the renderer's: {}", k.name()),
            Some(Took::Shell) => "the Shell's".to_string(),
            Some(Took::Dropped) => "dropped".to_string(),
        };
        let pull = self.pull.as_ref().map(|p| json!({"kind": p.kind.name(), "settling": p.settle.is_some(), "waited_ms": p.committed.map(|t| t.elapsed().as_millis() as u64)}));
        let scroll = self.scroll.as_ref().map(|s| json!({"offset": s.offset, "ended": s.ended, "flung": s.fling.is_some()}));
        json!({"finger": finger, "pull": pull, "scroll": scroll})
    }

    /// The panel went dark: what was dragged goes back to the Shell, and
    /// the next picture on the panel is compared whole if a step of it was
    /// there.
    pub(crate) fn drag_reset(&mut self) {
        if let Some(p) = self.pull.take() {
            if p.committed.is_none() {
                self.tell(p.kind, "cancel", p.n, &p.screen, json!({}));
            }
            self.stepped |= p.out.is_some();
            p.leave(&mut self.spare, false);
        }
        self.end_scroll();
        (self.finger, self.scroll, self.state.held) = (None, None, None);
    }

    /// The frame drawn settled with the page Back shows in place of its own
    /// (the Shell's `drag.back`, the rest of the frame its own).
    fn back_page(&mut self) -> Option<tiny_skia::Pixmap> {
        let back = self.current.drag.as_ref()?.back.clone()?;
        self.peer(|m| {
            for k in PAGE.iter().chain(&["ime", "keypad", "toast", "banner", "overlay"]) {
                m.remove(*k);
            }
            m.extend(back);
        })
    }

    /// The frame drawn settled with the image beside (prev: ←'s, else
    /// →'s) in place of body node `side.node`'s.
    fn side_page(&mut self, prev: bool) -> Option<tiny_skia::Pixmap> {
        let side = self.current.drag.as_ref()?.side.clone()?;
        let img = if prev { side.prev } else { side.next }?;
        self.peer(|m| {
            if let Some(n) = m.get_mut("body").and_then(|b| b.get_mut(side.node)) {
                n["image"] = img;
            }
        })
    }

    /// The frame drawn settled as `page` makes it, in spare memory.
    fn peer(&mut self, page: impl FnOnce(&mut serde_json::Map<String, serde_json::Value>)) -> Option<tiny_skia::Pixmap> {
        let mut doc = self.doc.clone();
        let m = doc.as_object_mut()?;
        for k in ["transition", "bump", "drag"] {
            m.remove(k);
        }
        page(m);
        let f: frame::Frame = serde_json::from_value(doc).ok()?;
        let pm = spare_clear(&mut self.spare, self.width, self.height)?;
        let mut cv = canvas::Canvas::over(pm, zoomed(self.scale, &f), self.fonts);
        paint::draw(&mut cv, &f, &mut paint::State::default());
        Some(cv.pm)
    }
}

/// A tenth of a logical pixel is enough.
fn tenth(v: f32) -> f32 {
    (v * 10.0).round() / 10.0
}
