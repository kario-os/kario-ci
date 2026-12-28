//! The live display's pictures (37-motion.md §5): the page layer (the
//! page, its title, the input method's rows and the soft keys), the screen
//! (the page with the top layer over it: the status bar, the banner,
//! overlays and the toast), the bands of the page's body and a scratch
//! picture. Each frame is recorded as a list of ops (canvas.rs); comparing
//! it with the last frame's gives the damage, and only the damage is
//! painted. A clock tick repaints the clock; a banner sliding in is the
//! page's pixels copied back with the banner over them; a scroll step is
//! rows of the body's bands copied, the body painted nowhere; a frame that
//! changed nothing paints nothing.
//!
//! For the GPU path (gpu.rs) the pictures are split instead of merged on
//! the CPU: the page layer without the body (transparent in the body's
//! rows but for what is drawn over it there: the scroll bar, a spinner),
//! the top layer on its own over transparent pixels, the bands, and the
//! banner and toast sliding as pictures of their own. The GPU uploads what
//! was painted and composes them: a scroll step or a slide paints and
//! uploads nothing.
//!
//! Rasterized by the GPU (L2, raster.rs) the pictures are split the same
//! way, but the CPU paints none of them: each rectangle it would paint is
//! a job, the ops to paint there, which the GPU paints into its textures.

use std::collections::HashMap;
use std::hash::{Hash, Hasher};
use std::rc::Rc;

use tiny_skia::Pixmap;

use crate::canvas::{Body, Fonts, IRect, Op, Rec, Rgb};

/// Damage over this share of the screen is painted as the whole screen.
const WHOLE: f32 = 0.6;
/// At most this many rectangles; more become their bounding box.
const MAX_RECTS: usize = 8;
/// Rectangles closer than this are joined.
const JOIN: i32 = 4;
/// At most this many bands of the body are kept (a screen's height each).
const MAX_BANDS: usize = 4;

/// Where two frames differ: in the page layer, and on the screen (the
/// page's damage and the top layer's).
#[derive(Debug, Default, Clone)]
pub struct Damage {
    pub page: Vec<IRect>,
    pub screen: Vec<IRect>,
}

impl Damage {
    fn whole(bounds: IRect) -> Damage {
        Damage { page: vec![bounds], screen: vec![bounds] }
    }

    /// The pixels the screen's damage covers.
    pub fn area(&self) -> usize {
        self.screen.iter().map(IRect::area).sum()
    }
}

/// What changed between two display lists. An op in one list and not in
/// the other damages where it paints; ops in both but in another order
/// damage where they paint from the first one out of order (the pixels
/// under both depend on the order). A body scrolled as far in both
/// damages where its own ops changed, as they show.
fn damage(d: &mut Diff, old: &[Rec], new: &[Rec], bounds: IRect) -> Damage {
    let (mut page, top) = changes(d, old, new);
    if let (Some((ha, a)), Some((hb, b))) = (body_of(old), body_of(new)) {
        if ha == hb && a.n == b.n {
            let rows = IRect::new(bounds.x0, b.rows.0, bounds.x1, b.rows.1);
            page.extend(changes(d, &a.list, &b.list).0.iter().map(|r| IRect::new(r.x0, r.y0 - b.n, r.x1, r.y1 - b.n).intersect(&rows)));
        }
    }
    let page = merge(page, bounds);
    let mut screen = page.clone();
    screen.extend(top);
    Damage { page, screen: merge(screen, bounds) }
}

/// The list's body, and its op's hash.
fn body_of(list: &[Rec]) -> Option<(u64, &Rc<Body>)> {
    list.iter().find_map(|r| match &r.op {
        Op::Body(b) => Some((r.hash, b)),
        _ => None,
    })
}

/// What comparing two lists keeps from one frame to the next: each list's
/// count of every key and the ops found in the other (their storage), and
/// how many ops were compared by more than their place.
#[derive(Default)]
struct Diff {
    counts: [HashMap<(u64, bool), usize>; 2],
    kept: [Vec<usize>; 2],
    compared: usize,
}

/// Where two lists differ, not merged: in the page, and in the top layer.
/// Lists alike op for op (an idle step's, mostly) differ nowhere.
fn changes(d: &mut Diff, old: &[Rec], new: &[Rec]) -> (Vec<IRect>, Vec<IRect>) {
    let (mut page, mut top) = (Vec::new(), Vec::new());
    let key = |r: &Rec| (r.hash, r.top);
    if old.len() == new.len() && old.iter().zip(new).all(|(a, b)| key(a) == key(b)) {
        return (page, top);
    }
    d.compared += old.len() + new.len();
    let mut add = |r: &Rec| if r.top { top.push(r.bbox) } else { page.push(r.bbox) };
    let Diff { counts: [in_new, in_old], kept: [kept_old, kept_new], .. } = d;
    for (m, list) in [(&mut *in_new, new), (&mut *in_old, old)] {
        m.clear();
        for r in list {
            *m.entry(key(r)).or_default() += 1;
        }
    }
    let kept = |list: &[Rec], other: &mut HashMap<(u64, bool), usize>, out: &mut Vec<usize>, add: &mut dyn FnMut(&Rec)| {
        out.clear();
        for (i, r) in list.iter().enumerate() {
            match other.get_mut(&key(r)) {
                Some(n) if *n > 0 => {
                    *n -= 1;
                    out.push(i);
                }
                _ => add(r),
            }
        }
    };
    kept(old, in_new, kept_old, &mut add);
    kept(new, in_old, kept_new, &mut add);
    if let Some(i) = kept_old.iter().zip(kept_new.iter()).position(|(&a, &b)| key(&old[a]) != key(&new[b])) {
        for &k in &kept_old[i..] {
            add(&old[k]);
        }
        for &k in &kept_new[i..] {
            add(&new[k]);
        }
    }
    (page, top)
}

/// The rectangles inside bounds, those that overlap or nearly joined; many,
/// or most of the screen, become one.
pub fn merge(rects: Vec<IRect>, bounds: IRect) -> Vec<IRect> {
    let out = join(rects, bounds);
    let area: usize = out.iter().map(IRect::area).sum();
    if area as f32 > WHOLE * bounds.area() as f32 {
        return vec![bounds];
    }
    out
}

/// The rectangles inside bounds, those that overlap or nearly joined; many
/// become their bounding box.
fn join(rects: Vec<IRect>, bounds: IRect) -> Vec<IRect> {
    let mut out: Vec<IRect> = Vec::new();
    for r in rects {
        let mut r = r.intersect(&bounds);
        if r.is_empty() {
            continue;
        }
        while let Some(i) = out.iter().position(|o| o.grow(JOIN).intersects(&r)) {
            r = r.union(&out.swap_remove(i));
        }
        out.push(r);
    }
    bound(out)
}

/// More than MAX_RECTS rectangles as their bounding box.
fn bound(rects: Vec<IRect>) -> Vec<IRect> {
    if rects.len() <= MAX_RECTS {
        return rects;
    }
    vec![rects.iter().fold(IRect::default(), |a, r| a.union(r))]
}

/// Boxes, which may overlap, joined where that adds nothing: the union
/// covers no more than the two (one inside the other, two of a row).
fn boxes(rects: Vec<IRect>) -> Vec<IRect> {
    let mut out: Vec<IRect> = Vec::new();
    for mut r in rects.into_iter().filter(|r| !r.is_empty()) {
        while let Some(i) = out.iter().position(|o| o.union(&r).area() <= o.area() + r.area()) {
            r = r.union(&out.swap_remove(i));
        }
        out.push(r);
    }
    bound(out)
}

fn copy(from: &Pixmap, to: &mut Pixmap, r: IRect) {
    let w = from.width() as usize;
    let (x0, x1) = (r.x0 as usize * 4, r.x1 as usize * 4);
    let (src, dst) = (from.data(), to.data_mut());
    for y in r.y0 as usize..r.y1 as usize {
        dst[y * w * 4 + x0..y * w * 4 + x1].copy_from_slice(&src[y * w * 4 + x0..y * w * 4 + x1]);
    }
}

fn zero(pm: &mut Pixmap, r: IRect) {
    let w = pm.width() as usize;
    let data = pm.data_mut();
    for y in r.y0 as usize..r.y1 as usize {
        data[(y * w + r.x0 as usize) * 4..(y * w + r.x1 as usize) * 4].fill(0);
    }
}

/// A banner or the toast sliding (canvas.rs's Op::Layer) that the GPU
/// path composes itself: its picture (the screen's size), the part of it
/// that slides, how far down, and the screen rows it shows in.
#[derive(Clone)]
pub struct Slide {
    pub key: u64,
    pub src: Rc<Pixmap>,
    pub from: IRect,
    pub dy: i32,
    pub clip: (i32, i32),
}

impl Slide {
    /// The screen pixels it covers.
    pub fn shown(&self, bounds: IRect) -> IRect {
        let moved = IRect::new(self.from.x0, self.from.y0 + self.dy, self.from.x1, self.from.y1 + self.dy);
        moved.intersect(&IRect::new(bounds.x0, self.clip.0, bounds.x1, self.clip.1)).intersect(&bounds)
    }

    fn same(&self, o: &Slide) -> bool {
        (self.key, self.from, self.dy, self.clip) == (o.key, o.from, o.dy, o.clip)
    }
}

/// A video of the body that the GPU path composes under its bands
/// (canvas.rs's Op::Video, lifted): its surface, the frame named (a web
/// page's in its buffer buf, 0: none), its pixels' size, its box on the
/// screen (panel pixels, any fraction) and the screen pixels it shows in
/// (the bands' hole there).
#[derive(Clone, Debug, PartialEq)]
pub struct Video {
    pub id: String,
    pub seq: u32,
    pub buf: u32,
    pub src: (u32, u32),
    pub at: (f32, f32, f32, f32),
    pub rect: IRect,
    pub pixelated: bool,
}

/// At most this many videos are composed by the GPU (a video call's two);
/// more are painted into the bands.
pub const MAX_VIDEOS: usize = 2;

/// Lifts the first videos of the list's body whose surfaces are there as
/// big as the frame says: their ops paint holes from now on (and hash so).
/// Their places on the screen, the body scrolled n rows at scale s.
fn lift_videos(list: &mut [Rec], s: f32, bounds: IRect) -> Vec<Video> {
    let Some(b) = list.iter_mut().find_map(|r| if let Op::Body(b) = &mut r.op { Rc::get_mut(b) } else { None }) else { return Vec::new() };
    let rows = IRect::new(bounds.x0, b.rows.0, bounds.x1, b.rows.1).intersect(&bounds);
    let mut out = Vec::new();
    for r in b.list.iter_mut() {
        let Op::Video { id, seq, buf, src, x, y, w, h, pixelated, lifted } = &mut r.op else { continue };
        if out.len() == MAX_VIDEOS || crate::surfaces::size(id) != Some(*src) {
            continue;
        }
        *lifted = true;
        let rect = crate::canvas::video_rect(s, b.n as f32, (*x, *y, *w, *h)).intersect(&rows);
        out.push(Video { id: id.clone(), seq: *seq, buf: *buf, src: *src, at: (*x * s, *y * s - b.n as f32, *w * s, *h * s), rect, pixelated: *pixelated });
        r.hash = r.op.hash();
    }
    out
}

/// What the GPU has to upload since it last took this: rectangles painted
/// in the page layer, in the top layer and in the body's bands (by band
/// number).
#[derive(Default, Debug)]
pub struct Dirty {
    pub page: Vec<IRect>,
    pub top: Vec<IRect>,
    pub bands: Vec<(i32, IRect)>,
}

/// Which picture a job paints: the page layer, the top layer, a band of
/// the body (by number).
#[derive(Clone, Copy, Debug, PartialEq)]
pub enum Onto {
    Page,
    Top,
    Band(i32),
}

/// A rectangle of a picture for the GPU to paint as the CPU would: filled
/// with base (None: transparent), then the ops at scale s, moved up oy
/// rows (a band of the body).
#[derive(Clone)]
pub struct Job {
    pub onto: Onto,
    pub rect: IRect,
    pub base: Option<Rgb>,
    pub ops: Vec<Rec>,
    pub oy: i32,
    pub s: f32,
}

/// The GPU path's own pictures: the top layer, the slides taken out of it;
/// rasterized by the GPU, the jobs instead of what was painted.
struct Split {
    top: Pixmap,
    slides: Vec<Slide>,
    videos: Vec<Video>,
    dirty: Dirty,
    jobs: Option<Vec<Job>>,
}

/// At most this many slides are composed by the GPU (the banner and the
/// toast); more are painted into the top layer.
const MAX_SLIDES: usize = 2;

/// Takes the sliding layers that nothing drawn after them in the top
/// layer covers out of the list: the GPU composes them over everything,
/// at their place. Others stay, painted into the top layer.
fn lift(list: &mut Vec<Rec>, bounds: IRect) -> Vec<Slide> {
    let mut out = Vec::new();
    let mut i = 0;
    while i < list.len() {
        if let (Op::Layer { src, key, from, dy, clip }, true) = (&list[i].op, list[i].top) {
            let r = list[i].bbox.intersect(&bounds);
            if out.len() < MAX_SLIDES && !list[i + 1..].iter().any(|x| x.top && x.bbox.intersects(&r)) {
                out.push(Slide { key: *key, src: src.clone(), from: *from, dy: *dy, clip: *clip });
                list.remove(i);
                continue;
            }
        }
        i += 1;
    }
    out
}

/// The body's op told apart by its place only: the GPU path moves the
/// bands, so a scroll changes nothing in the page layer.
fn unscrolled(list: &mut [Rec]) {
    for r in list {
        if let Op::Body(b) = &r.op {
            let mut h = std::collections::hash_map::DefaultHasher::new();
            ("body", b.rows, b.band, b.bg.0, b.bg.1, b.bg.2).hash(&mut h);
            r.hash = h.finish();
        }
    }
}

/// A rectangle split at the body's rows: the part inside them (true) and
/// the parts above and below.
fn parts(r: IRect, rows: IRect) -> Vec<(IRect, bool)> {
    let inside = r.intersect(&rows);
    if inside.is_empty() {
        return vec![(r, false)];
    }
    let above = IRect::new(r.x0, r.y0, r.x1, r.y1.min(rows.y0));
    let below = IRect::new(r.x0, r.y0.max(rows.y1), r.x1, r.y1);
    std::iter::once((inside, true)).chain([above, below].into_iter().filter(|p| !p.is_empty()).map(|p| (p, false))).collect()
}

/// Screen rectangle q, in the body's rows (all of them shown from its
/// bands), as the CPU path shows it without the page layer there: the
/// bands copied on; where the page's ops after the body and the top
/// layer's paint, the bands again on the scratch picture, those ops over
/// them, copied on (so boxes may overlap). Ops before the body are under
/// it. Returns the pixels written.
#[allow(clippy::too_many_arguments)]
fn compose_body(screen: &mut Pixmap, scratch: &mut Pixmap, b: &Body, bands: &[(i32, Pixmap)], list: &[Rec], at: usize, q: IRect, s: f32, fonts: &'static Fonts) -> usize {
    let show = |to: &mut Pixmap, r: IRect| bands.iter().for_each(|(k, band)| b.show_band(band, *k, to, Some(r)));
    show(screen, q);
    let over = |r: IRect| {
        let page = list.iter().enumerate().filter(move |&(i, x)| !x.top && i > at && x.bbox.intersects(&r));
        page.chain(list.iter().enumerate().filter(move |(_, x)| x.top && x.bbox.intersects(&r))).map(|(_, x)| x)
    };
    let mut written = q.area();
    for r in boxes(over(q).map(|x| x.bbox.intersect(&q)).collect()) {
        show(scratch, r);
        for rec in over(r) {
            rec.op.paint(scratch, s, fonts, Some(r), 0);
            written += rec.bbox.intersect(&r).area();
        }
        copy(scratch, screen, r);
        written += 2 * r.area();
    }
    written
}

pub struct Layers {
    page: Pixmap,
    screen: Pixmap,
    scratch: Pixmap,
    size: (u32, u32),
    list: Vec<Rec>,
    /// The list before the last, its pictures let go: the next frame is
    /// recorded into its storage (`reuse`).
    old: Vec<Rec>,
    diff: Diff,
    s: f32,
    fonts: &'static Fonts,
    /// The body's bands drawn (each band's number and picture, as the
    /// body last recorded paints it), and pictures for more.
    bands: Vec<(i32, Pixmap)>,
    spare: Vec<Pixmap>,
    body: Option<Rc<Body>>,
    /// What the last update painted; and of the body's bands, how many
    /// pixels.
    pub last: Damage,
    pub band_painted: usize,
    /// The CPU path: the pixels the last update wrote into the page, the
    /// screen and the scratch picture, each time it wrote them (a
    /// rectangle cleared or copied; an op painting, its box).
    pub written: usize,
    split: Option<Box<Split>>,
}

impl Layers {
    pub fn new(width: u32, height: u32, fonts: &'static Fonts) -> Layers {
        Self::make(width, height, fonts, false, false)
    }

    /// The pictures split for the GPU path: no screen picture; `composed`
    /// is what the GPU makes of them.
    pub fn split(width: u32, height: u32, fonts: &'static Fonts) -> Layers {
        Self::make(width, height, fonts, true, false)
    }

    /// Split, and painted by the GPU (L2): no pictures at all, the jobs
    /// (`take_jobs`) instead.
    pub fn raster(width: u32, height: u32, fonts: &'static Fonts) -> Layers {
        Self::make(width, height, fonts, true, true)
    }

    fn make(width: u32, height: u32, fonts: &'static Fonts, split: bool, raster: bool) -> Layers {
        let pm = || Pixmap::new(width.max(1), height.max(1)).unwrap();
        let none = || Pixmap::new(1, 1).unwrap();
        Layers {
            page: if raster { none() } else { pm() },
            screen: if split { none() } else { pm() },
            scratch: if raster { none() } else { pm() },
            size: (width.max(1), height.max(1)),
            list: Vec::new(),
            old: Vec::new(),
            diff: Diff::default(),
            s: 0.0,
            fonts,
            bands: Vec::new(),
            spare: Vec::new(),
            body: None,
            last: Damage::default(),
            band_painted: 0,
            written: 0,
            split: split.then(|| Box::new(Split { top: if raster { none() } else { pm() }, slides: Vec::new(), videos: Vec::new(), dirty: Dirty::default(), jobs: raster.then(Vec::new) })),
        }
    }

    /// The picture for the panel (not kept when split).
    pub fn screen(&self) -> &Pixmap {
        &self.screen
    }

    /// The screen's size in pixels.
    pub fn size(&self) -> (u32, u32) {
        self.size
    }

    /// Whether the GPU paints the pictures (L2).
    pub fn rastered(&self) -> bool {
        self.split.as_ref().is_some_and(|sp| sp.jobs.is_some())
    }

    /// L2: what to paint since the last call, in order, and the fonts.
    pub fn take_jobs(&mut self) -> (Vec<Job>, &'static Fonts) {
        (self.split.as_mut().and_then(|sp| sp.jobs.as_mut()).map(std::mem::take).unwrap_or_default(), self.fonts)
    }

    /// L2: the jobs not taken yet.
    pub fn jobs(&self) -> &[Job] {
        self.split.as_ref().and_then(|sp| sp.jobs.as_deref()).unwrap_or(&[])
    }

    /// The numbers of the body's bands drawn.
    pub fn band_numbers(&self) -> Vec<i32> {
        self.bands.iter().map(|(k, _)| *k).collect()
    }

    /// The last frame's ops, and its body's (where they are on the page
    /// not scrolled).
    pub fn recs(&self) -> (&[Rec], &[Rec]) {
        (&self.list, self.body.as_ref().map_or(&[], |b| &b.list))
    }

    /// The storage to record the next frame into (Canvas::refill): the
    /// list before the last.
    pub fn reuse(&mut self) -> Vec<Rec> {
        std::mem::take(&mut self.old)
    }

    /// How many ops the last update compared by more than their place:
    /// none when each list (the page's and the top layer's, the body's)
    /// is the last frame's op for op.
    pub fn compared(&self) -> usize {
        self.diff.compared
    }

    /// The last frame's list goes for list: it is kept to record into,
    /// without the pictures it holds (they may go meanwhile).
    fn keep(&mut self, list: Vec<Rec>) {
        self.old = std::mem::replace(&mut self.list, list);
        let let_go = |list: &mut [Rec]| {
            for r in list {
                if matches!(r.op, Op::Image { .. } | Op::Layer { .. }) {
                    r.op = Op::Clear(Rgb(0, 0, 0));
                }
            }
        };
        let_go(&mut self.old);
        if let Some(b) = self.old.iter_mut().find_map(|r| if let Op::Body(b) = &mut r.op { Rc::get_mut(b) } else { None }) {
            let_go(&mut b.list);
        }
    }

    /// The page layer: split, transparent where the bands show.
    pub fn page(&self) -> &Pixmap {
        &self.page
    }

    /// Split: the top layer, over transparent pixels.
    pub fn top(&self) -> Option<&Pixmap> {
        self.split.as_ref().map(|sp| &sp.top)
    }

    /// The body shown: scrolled n rows, in screen rows rows.0..rows.1,
    /// in bands `band` rows tall.
    pub fn body(&self) -> Option<(i32, (i32, i32), i32)> {
        self.body.as_ref().map(|b| (b.n, b.rows, b.band))
    }

    /// The body's bands drawn: each band's number and picture.
    pub fn bands(&self) -> &[(i32, Pixmap)] {
        &self.bands
    }

    /// The bytes of the pictures held: the page layer, the screen, the
    /// scratch picture and the top layer; the bands drawn; the spare band.
    pub fn held(&self) -> (usize, usize, usize) {
        let top = self.split.as_ref().map_or(0, |sp| sp.top.data().len());
        let pics = self.page.data().len() + self.screen.data().len() + self.scratch.data().len() + top;
        (pics, self.bands.iter().map(|(_, p)| p.data().len()).sum(), self.spare.iter().map(|p| p.data().len()).sum())
    }

    /// The spare band goes (the panel is off): a scroll draws a new one.
    pub fn release(&mut self) {
        self.spare = Vec::new();
    }

    /// Split: the slides the GPU composes over the rest, in order.
    pub fn slides(&self) -> &[Slide] {
        self.split.as_ref().map_or(&[], |sp| &sp.slides)
    }

    /// Split: the videos the GPU composes under the bands, in order.
    pub fn videos(&self) -> &[Video] {
        self.split.as_ref().map_or(&[], |sp| &sp.videos)
    }

    /// Whether the frames recorded for these layers may have videos the
    /// GPU composes (canvas.rs's `videos`): split and painted by the CPU.
    pub fn lifts_videos(&self) -> bool {
        self.split.as_ref().is_some_and(|sp| sp.jobs.is_none())
    }

    /// Split: what was painted since the last call.
    pub fn take_dirty(&mut self) -> Dirty {
        self.split.as_mut().map(|sp| std::mem::take(&mut sp.dirty)).unwrap_or_default()
    }

    /// Split: the screen as the GPU composes it from the pictures (the
    /// compose shader in gpu.rs does the same sums, but for the videos'
    /// scaling), for tests and --bench: the videos, the bands over them,
    /// the page layer, the top layer, the slides.
    pub fn composed(&self) -> Option<Pixmap> {
        let sp = self.split.as_ref().filter(|sp| sp.jobs.is_none())?;
        let (w, h) = self.size();
        let mut out = Pixmap::new(w, h)?;
        if let Some(b) = &self.body {
            for (k, band) in &self.bands {
                b.show_band(band, *k, &mut out, None);
            }
            if !sp.videos.is_empty() {
                let mut under = Pixmap::new(w, h)?;
                for v in &sp.videos {
                    crate::canvas::film(&mut under, v);
                }
                crate::canvas::over(under.data_mut(), out.data());
                out = under;
            }
        }
        crate::canvas::over(out.data_mut(), self.page.data());
        crate::canvas::over(out.data_mut(), sp.top.data());
        for sl in &sp.slides {
            crate::canvas::layer(&mut out, &sl.src, sl.from, sl.dy, sl.clip, None);
        }
        Some(out)
    }

    /// Puts the frame recorded in list on the screen, painting only where
    /// it differs from the last one; returns the screen's damage.
    ///
    /// Where the body's bands show in all its rows, the page layer is not
    /// painted in those rows (nothing reads it there): the screen's damage
    /// in them is composed from the bands (`compose_body`), and a scroll step,
    /// the body's op told apart by its place only, composes the rows and
    /// paints nothing else that did not change.
    pub fn update(&mut self, mut list: Vec<Rec>, s: f32) -> &Damage {
        if self.split.is_some() {
            return self.update_split(list, s);
        }
        let bounds = IRect::new(0, 0, self.size.0 as i32, self.size.1 as i32);
        let mut whole = self.list.is_empty() || s != self.s;
        unscrolled(&mut list);
        self.diff.compared = 0;
        let before = self.body.as_ref().map(|b| (b.n, b.rows));
        let mut d = if whole { Damage::whole(bounds) } else { damage(&mut self.diff, &self.list, &list, bounds) };
        self.follow(body_of(&list).map(|(_, b)| b.clone()), whole, s);
        let rows = self.shown_rows(bounds);
        if !whole && rows.is_empty() && self.body.as_ref().is_some_and(|b| b.rows.0.max(0) < b.rows.1.min(bounds.y1)) {
            (whole, d) = (true, Damage::whole(bounds));
        }
        let rows = if whole { IRect::default() } else { rows };
        let moved = !rows.is_empty() && self.body.as_ref().is_some_and(|b| before != Some((b.n, b.rows)));
        let at = list.iter().position(|r| matches!(r.op, Op::Body(_))).unwrap_or(0);
        // Ops that reach outside the rectangle (shapes, glyphs) paint the
        // scratch picture there: only the rectangle is copied on. The
        // whole screen needs no scratch.
        let cleared = matches!(list.first(), Some(Rec { op: Op::Clear(_), top: false, .. }));
        let Layers { page, screen, scratch, fonts, bands, body, written, .. } = self;
        *written = 0;
        for &r in &d.page {
            for (r, inside) in parts(r, rows) {
                if inside {
                    continue;
                }
                let to = if r == bounds { &mut *page } else { &mut *scratch };
                if !cleared {
                    zero(to, r);
                    *written += r.area();
                }
                for rec in list.iter().filter(|x| !x.top && x.bbox.intersects(&r)) {
                    match &rec.op {
                        Op::Body(b) => bands.iter().for_each(|(k, band)| b.show_band(band, *k, to, Some(r))),
                        op => op.paint(to, s, fonts, Some(r), 0),
                    }
                    *written += rec.bbox.intersect(&r).area();
                }
                if r != bounds {
                    copy(scratch, page, r);
                    *written += r.area();
                }
            }
        }
        let b = body.as_deref();
        for &r in &d.screen {
            for (r, inside) in parts(r, rows) {
                match (inside, b) {
                    (true, _) if moved => {}
                    (true, Some(b)) => *written += compose_body(screen, scratch, b, bands, &list, at, r, s, fonts),
                    _ => {
                        let to = if r == bounds { &mut *screen } else { &mut *scratch };
                        copy(page, to, r);
                        *written += r.area();
                        for rec in list.iter().filter(|x| x.top && x.bbox.intersects(&r)) {
                            rec.op.paint(to, s, fonts, Some(r), 0);
                            *written += rec.bbox.intersect(&r).area();
                        }
                        if r != bounds {
                            copy(scratch, screen, r);
                            *written += r.area();
                        }
                    }
                }
            }
        }
        if let (true, Some(b)) = (moved, b) {
            *written += compose_body(screen, scratch, b, bands, &list, at, rows, s, fonts);
            d.screen.push(rows);
            d.screen = join(std::mem::take(&mut d.screen), bounds);
        }
        self.keep(list);
        (self.s, self.last) = (s, d);
        &self.last
    }

    /// The body's rows on the screen, if its bands show in every one of
    /// them; else none.
    fn shown_rows(&self, bounds: IRect) -> IRect {
        let Some(b) = &self.body else { return IRect::default() };
        let rows = IRect::new(bounds.x0, b.rows.0, bounds.x1, b.rows.1).intersect(&bounds);
        let drawn = |k: i32| self.bands.iter().any(|(j, pm)| *j == k && pm.width() as i32 >= bounds.x1 && pm.height() as i32 == b.band);
        if rows.is_empty() || !b.bands(rows.y0 + b.n, rows.y1 + b.n).all(drawn) {
            return IRect::default();
        }
        rows
    }

    /// The split update: the page layer and the top layer painted where
    /// they changed (each over transparent pixels), the bands brought to
    /// the body, the slides taken out; returns where the composed screen
    /// may differ.
    fn update_split(&mut self, mut list: Vec<Rec>, s: f32) -> &Damage {
        let bounds = IRect::new(0, 0, self.size.0 as i32, self.size.1 as i32);
        let whole = self.list.is_empty() || s != self.s;
        let slides = lift(&mut list, bounds);
        let videos = if self.lifts_videos() { lift_videos(&mut list, s, bounds) } else { Vec::new() };
        unscrolled(&mut list);
        self.diff.compared = 0;
        let (page, top) = if whole {
            (vec![bounds], vec![bounds])
        } else {
            let (p, t) = changes(&mut self.diff, &self.list, &list);
            (merge(p, bounds), merge(t, bounds))
        };
        let before = self.body.as_ref().map(|b| (b.n, b.rows));
        let painted = self.follow(body_of(&list).map(|(_, b)| b.clone()), whole, s);
        let body = self.body.clone();
        let rows = body.as_ref().map_or(IRect::default(), |b| IRect::new(bounds.x0, b.rows.0, bounds.x1, b.rows.1).intersect(&bounds));
        // Ops before the body are under it: where it shows they are not seen.
        let at = list.iter().position(|r| matches!(r.op, Op::Body(_)));
        let Layers { page: pg, scratch, fonts, split, .. } = self;
        let sp = split.as_mut().expect("split layers");
        for &r in &page {
            for (part, inside) in parts(r, rows) {
                let ops = list.iter().enumerate().filter(|(i, x)| !x.top && x.bbox.intersects(&part) && !matches!(x.op, Op::Body(_)) && (!inside || at.is_none_or(|a| *i >= a))).map(|(_, x)| x);
                if let Some(jobs) = sp.jobs.as_mut() {
                    jobs.push(Job { onto: Onto::Page, rect: part, base: None, ops: ops.cloned().collect(), oy: 0, s });
                    continue;
                }
                let to = if part == bounds { &mut *pg } else { &mut *scratch };
                zero(to, part);
                for rec in ops {
                    rec.op.paint(to, s, fonts, Some(part), 0);
                }
                if part != bounds {
                    copy(scratch, pg, part);
                }
            }
        }
        for &r in &top {
            let ops = list.iter().filter(|x| x.top && x.bbox.intersects(&r));
            if let Some(jobs) = sp.jobs.as_mut() {
                jobs.push(Job { onto: Onto::Top, rect: r, base: None, ops: ops.cloned().collect(), oy: 0, s });
                continue;
            }
            let to = if r == bounds { &mut sp.top } else { &mut *scratch };
            zero(to, r);
            for rec in ops {
                rec.op.paint(to, s, fonts, Some(r), 0);
            }
            if r != bounds {
                copy(scratch, &mut sp.top, r);
            }
        }
        let mut screen: Vec<IRect> = page.iter().chain(&top).copied().collect();
        if let Some(b) = &body {
            if before != Some((b.n, b.rows)) {
                screen.push(rows);
            }
            screen.extend(painted.iter().map(|&(k, r)| IRect::new(r.x0, r.y0 + k * b.band - b.n, r.x1, r.y1 + k * b.band - b.n).intersect(&rows)));
        }
        if sp.slides.len() != slides.len() || sp.slides.iter().zip(&slides).any(|(a, b)| !a.same(b)) {
            screen.extend(sp.slides.iter().chain(&slides).map(|sl| sl.shown(bounds)));
        }
        sp.slides = slides;
        if sp.videos != videos {
            screen.extend(sp.videos.iter().chain(&videos).map(|v| v.rect));
        }
        sp.videos = videos;
        if sp.jobs.is_none() {
            sp.dirty.page.extend_from_slice(&page);
            sp.dirty.top.extend_from_slice(&top);
            sp.dirty.bands.extend(painted);
        }
        self.keep(list);
        self.s = s;
        self.last = Damage { page, screen: merge(screen, bounds) };
        &self.last
    }

    /// Brings the bands to the body just recorded: where its ops changed
    /// is painted again in the bands there are, the bands it neither shows
    /// nor keeps go, and those it does that are missing are drawn. Returns
    /// what it painted: each band's number and rectangle.
    fn follow(&mut self, body: Option<Rc<Body>>, whole: bool, s: f32) -> Vec<(i32, IRect)> {
        let mut painted = Vec::new();
        self.band_painted = 0;
        let old = self.body.take();
        let Some(b) = body else {
            self.spare.extend(self.bands.drain(..).map(|(_, pm)| pm));
            self.spare.truncate(1);
            return painted;
        };
        let (w, h) = (self.size.0 as i32, self.size.1 as i32);
        let old = old.filter(|o| !whole && o.bg == b.bg && o.band == b.band && b.band == h);
        let mut need = b.bands(b.keep.0.min(b.rows.0 + b.n), b.keep.1.max(b.rows.1 + b.n));
        if need.len() > MAX_BANDS {
            need = b.bands(b.rows.0 + b.n, b.rows.1 + b.n);
        }
        let mut i = 0;
        while i < self.bands.len() {
            if old.is_some() && need.contains(&self.bands[i].0) {
                i += 1;
            } else {
                let (_, pm) = self.bands.remove(i);
                self.spare.push(pm);
            }
        }
        self.spare.truncate(1);
        let area = IRect::new(0, 0, w, b.band);
        let mut todo = Vec::new();
        if let Some(o) = old {
            let (moved, _) = changes(&mut self.diff, &o.list, &b.list);
            for (k, _) in &self.bands {
                let at = *k * b.band;
                todo.extend(merge(moved.iter().map(|r| IRect::new(r.x0, r.y0 - at, r.x1, r.y1 - at)).collect(), area).into_iter().map(|r| (*k, r)));
            }
        }
        let rastered = self.rastered();
        for k in need {
            if self.bands.iter().any(|(j, _)| *j == k) {
                continue;
            }
            let pm = if rastered { Pixmap::new(1, 1) } else { self.spare.pop().filter(|p| p.width() as i32 == w && p.height() as i32 == b.band).or_else(|| Pixmap::new(w as u32, b.band as u32)) };
            let Some(pm) = pm else { continue };
            self.bands.push((k, pm));
            todo.push((k, area));
        }
        for (k, r) in todo {
            self.paint_band(&b, k, r, s);
            self.band_painted += r.area();
            painted.push((k, r));
        }
        self.body = Some(b);
        painted
    }

    /// Paints rectangle r of band k as body b paints it, or lists it for
    /// the GPU.
    fn paint_band(&mut self, b: &Body, k: i32, r: IRect, s: f32) {
        let Layers { bands, scratch, fonts, split, size, .. } = self;
        if let Some(jobs) = split.as_mut().and_then(|sp| sp.jobs.as_mut()) {
            let at = k * b.band;
            let moved = IRect::new(r.x0, r.y0 + at, r.x1, r.y1 + at);
            jobs.push(Job { onto: Onto::Band(k), rect: r, base: Some(b.bg), ops: b.list.iter().filter(|x| x.bbox.intersects(&moved)).cloned().collect(), oy: at, s });
            return;
        }
        let Some((_, pm)) = bands.iter_mut().find(|(j, _)| *j == k) else { return };
        if r == IRect::new(0, 0, size.0 as i32, b.band) {
            b.paint_band(pm, k, s, fonts, None);
        } else {
            b.paint_band(scratch, k, s, fonts, Some(r));
            copy(scratch, pm, r);
        }
    }
}

#[cfg(test)]
mod tests {
    use std::time::{Duration, Instant};

    use base64::Engine as _;
    use serde_json::{json, Value};

    use super::*;
    use crate::canvas::{Canvas, Rgb};
    use crate::design::{on_black, DARK, ON_DARK_DIM};
    use crate::frame::{self, Frame};
    use crate::paint::{self, State};

    const W: u32 = 480;
    const H: u32 = 640;
    const S: f32 = 2.0;
    const BOUNDS: IRect = IRect { x0: 0, y0: 0, x1: W as i32, y1: H as i32 };

    fn fonts() -> Option<&'static Fonts> {
        let Ok(f) = Fonts::load() else {
            eprintln!("no fonts: skipped");
            return None;
        };
        Some(Box::leak(Box::new(f)))
    }

    fn parse(v: &Value) -> Frame {
        serde_json::from_value(v.clone()).unwrap()
    }

    fn damage(old: &[Rec], new: &[Rec], bounds: IRect) -> Damage {
        super::damage(&mut Diff::default(), old, new, bounds)
    }

    fn patched(v: &Value, p: Value) -> Value {
        let mut v = v.clone();
        frame::merge(&mut v, &p);
        v
    }

    /// The whole screen drawn at once, as before layers (and as snapshots).
    fn full(f: &Frame, st: &mut State, fonts: &'static Fonts) -> Pixmap {
        full_at(f, st, fonts, S)
    }

    fn full_at(f: &Frame, st: &mut State, fonts: &'static Fonts, s: f32) -> Pixmap {
        let mut cv = Canvas::new(W, H, s, fonts);
        cv.mask_secure = false;
        paint::draw(&mut cv, f, st);
        cv.pm
    }

    fn record(f: &Frame, st: &mut State, fonts: &'static Fonts) -> Vec<Rec> {
        record_at(f, st, fonts, S)
    }

    fn record_at(f: &Frame, st: &mut State, fonts: &'static Fonts, s: f32) -> Vec<Rec> {
        let mut cv = Canvas::recording(W, H, s, fonts);
        cv.mask_secure = false;
        paint::draw(&mut cv, f, st);
        cv.take()
    }

    /// The live display going from frame a (settled) to b, a step a period
    /// of 60 Hz apart until b's motion settles, each step checked against
    /// a full draw at the same moment; for each step, the pixels painted
    /// into the body's bands and the screen's damage.
    fn live(a: &Value, b: &Value, s: f32, fonts: &'static Fonts) -> Vec<(usize, usize)> {
        live_from(a, b, s, fonts, false)
    }

    /// As live, a drawn again a second later first (settled: a list
    /// scrolled to its end has stopped scrolling).
    fn live_from(a: &Value, b: &Value, s: f32, fonts: &'static Fonts, settle: bool) -> Vec<(usize, usize)> {
        let (fa, fb) = (parse(a), parse(b));
        let t0 = Instant::now();
        let (mut sd, mut sr) = (State::default(), State::default());
        let mut layers = Layers::new(W, H, fonts);
        let mut now = t0;
        for _ in 0..1 + settle as usize {
            (sd.now, sr.now) = (Some(now), Some(now));
            full_at(&fa, &mut sd, fonts, s);
            layers.update(record_at(&fa, &mut sr, fonts, s), s);
            now += Duration::from_secs(1);
        }
        let mut out = Vec::new();
        loop {
            (sd.now, sr.now) = (Some(now), Some(now));
            let want = full_at(&fb, &mut sd, fonts, s);
            let d = layers.update(record_at(&fb, &mut sr, fonts, s), s).area();
            assert!(layers.screen() == &want, "{}: step {} is not what a full draw shows", fb.screen, out.len());
            assert!(layers.bands.len() <= MAX_BANDS, "{} bands kept", layers.bands.len());
            out.push((layers.band_painted, d));
            if !paint::animating(&sr) {
                break;
            }
            now += crate::pace::period(crate::pace::DEFAULT_HZ);
        }
        out
    }

    fn doc(pos: f32, paragraphs: usize) -> Value {
        let body: Vec<Value> = (0..paragraphs).map(|i| json!({"kind": "text", "text": format!("Paragraph {i}: words to wrap over the line, and more words after them.")})).collect();
        json!({"screen": "app/doc", "title": "Document", "focus": -1, "scroll": {"pos": pos, "frac": -1}, "body": body, "soft": ["Options", "", "Back"],
            "status": {"time": "10:00", "battery": 80}})
    }

    fn long_list(focus: i32, n: i32) -> Value {
        let body: Vec<Value> = (0..n)
            .map(|i| {
                let mut v = json!({"kind": "item", "title": format!("Contact {i}"), "subtitle": format!("+86 138 0000 {i:04}"), "focused": i == focus});
                if i % 5 == 2 {
                    v = json!({"kind": "image", "label": format!("Picture {i}"), "image": picture(), "focused": i == focus});
                }
                v
            })
            .collect();
        json!({"screen": "app/contacts", "title": "Contacts", "focus": focus, "body": body, "soft": ["Options", "Open", "Back"],
            "status": {"time": "10:00", "battery": 80}})
    }

    // A scroll step copies the body's rows: what the scroll goes over is
    // painted once, when the frame comes, and each step after it paints
    // nothing of the body (37-motion.md §3); every step is what a full
    // draw at that moment shows.
    #[test]
    fn scrolling_copies_the_body() {
        let Some(fonts) = fonts() else { return };
        for (a, b) in [(doc(0.0, 40), doc(0.15, 40)), (doc(0.15, 40), doc(0.05, 40))] {
            let steps = live(&a, &b, S, fonts);
            assert!(steps.len() >= 6, "{} steps for 140 ms at 60 Hz", steps.len());
            for (i, &(band, _)) in steps.iter().enumerate().skip(1) {
                assert_eq!(band, 0, "step {i} painted the body");
            }
        }
    }

    // The focus going down a long list, with pictures, scrolls it across
    // the bands; at 2.4 (Large text) the bars' edges fall inside rows; a
    // jump to the end keeps only the bands it shows.
    #[test]
    fn scrolled_steps_are_full_draws() {
        let Some(fonts) = fonts() else { return };
        for (a, b, s) in [
            (long_list(1, 14), long_list(13, 14), S),
            (long_list(13, 14), long_list(2, 14), S),
            (long_list(1, 14), long_list(13, 14), 2.4),
            (doc(0.0, 40), doc(0.3, 40), 2.4),
            (long_list(0, 60), long_list(59, 60), S),
            (long_list(59, 60), long_list(0, 60), S),
        ] {
            live(&a, &b, s, fonts);
        }
    }

    // A scroll step writes the body's rows once (37-motion.md §2.16): its
    // bands copied onto the screen, not cleared, painted into the page
    // under them and copied on twice, nor the rest of the screen again;
    // only what is drawn over the body (the scroll bar, the soft keys'
    // edge) goes through the scratch picture. The Shell's scroll and the
    // renderer's fling (`held`), on the product's screen and the 6T's;
    // every step what a full draw shows.
    #[test]
    fn a_scroll_step_writes_the_bodys_rows_once() {
        let Some(fonts) = fonts() else { return };
        for (w, h, s) in [(W, H, S), (1080, 2340, 4.5)] {
            let draw = |f: &Frame, st: &mut State, rec: bool| {
                let mut cv = if rec { Canvas::recording(w, h, s, fonts) } else { Canvas::new(w, h, s, fonts) };
                cv.mask_secure = false;
                paint::draw(&mut cv, f, st);
                (cv.take(), cv.pm)
            };
            let fling: Vec<Option<f32>> = (0..12).map(|k| Some(240.0 * (1.0 - 0.8f32.powi(k)))).collect();
            let shell = (doc(0.0, 40), doc(0.3, 40), vec![None; 30]);
            let far = (long_list(0, 60), long_list(30, 60), vec![None; 30]);
            let flung = (doc(0.0, 40), doc(0.0, 40), fling);
            for (name, (a, b, held)) in [("the Shell's scroll", shell), ("the focus far down a list", far), ("a fling", flung)] {
                let (fa, fb) = (parse(&a), parse(&b));
                let t0 = Instant::now();
                let (mut sd, mut sr) = (State::default(), State::default());
                let mut layers = Layers::new(w, h, fonts);
                (sd.now, sr.now) = (Some(t0), Some(t0));
                draw(&fa, &mut sd, false);
                layers.update(draw(&fa, &mut sr, true).0, s);
                let mut now = t0 + Duration::from_secs(1);
                let mut passes = Vec::new();
                for held in held {
                    (sd.now, sr.now, sd.held, sr.held) = (Some(now), Some(now), held, held);
                    let want = draw(&fb, &mut sd, false).1;
                    let n = layers.body().map(|b| b.0);
                    layers.update(draw(&fb, &mut sr, true).0, s);
                    assert!(layers.screen() == &want, "{w}x{h}, {name}: step {} is not what a full draw shows", passes.len());
                    let (m, rows, _) = layers.body().expect("a body");
                    if n != Some(m) {
                        passes.push(layers.written as f32 / ((rows.1 - rows.0) * w as i32) as f32);
                    }
                    if held.is_none() && !paint::animating(&sr) {
                        break;
                    }
                    now += crate::pace::period(crate::pace::DEFAULT_HZ);
                }
                eprintln!("{w}x{h}, {name}: the body's rows written {passes:.2?} times a step");
                assert!(passes.len() >= 5, "{w}x{h}, {name}: {} scroll steps", passes.len());
                assert!(passes.iter().skip(1).all(|&p| p < 1.1), "{w}x{h}, {name}: the body's rows written {passes:.2?} times a step");
            }
            // Another page in the same rows (the page Back lands on), at
            // the top of its list: its scroll bar reaches the title bar's
            // edge.
            for (a, b) in [(long_list(3, 60), list(1, "10:00")), (doc(0.3, 40), long_list(0, 60))] {
                let mut layers = Layers::new(w, h, fonts);
                let mut st = State::default();
                layers.update(draw(&parse(&a), &mut st, true).0, s);
                layers.update(draw(&parse(&b), &mut st, true).0, s);
                let screens = layers.written as f32 / (w * h) as f32;
                eprintln!("{w}x{h}, {} after {}: {screens:.2} screens written", parse(&b).screen, parse(&a).screen);
                assert!(layers.screen() == &draw(&parse(&b), &mut State::default(), false).1, "{w}x{h}: {} is not what a full draw shows", parse(&b).screen);
                assert!(screens < 1.8, "{w}x{h}, {} after {}: {screens:.2} screens written", parse(&b).screen, parse(&a).screen);
            }
        }
    }

    // What the renderer's fling costs a step on the CPU path (37-motion.md
    // §2.16): recording it, and putting it on the screen (update), on the
    // product's screen and the 6T's (and the gate's full size); a long
    // page flung down and up, 23 logical pixels a step, the median of 400
    // steps and the share of the screen damaged. Then two pages in the
    // same rows in turn (as Back lands on the page under), the median of
    // 40 updates. By hand:
    // cargo test --release scroll_steps_cost -- --ignored --nocapture --test-threads=1
    #[test]
    #[ignore]
    fn scroll_steps_cost() {
        let Some(fonts) = fonts() else { return };
        let f = parse(&doc(0.0, 120));
        let median = |mut v: Vec<f64>| {
            v.sort_by(f64::total_cmp);
            v[v.len() / 2]
        };
        for (w, h, s) in [(480, 640, 2.0), (1080, 2180, 4.5), (1080, 2340, 4.5)] {
            let mut layers = Layers::new(w, h, fonts);
            let mut st = State::default();
            let t0 = Instant::now();
            let (mut rec, mut upd, mut damaged) = (Vec::new(), Vec::new(), Vec::new());
            for k in 0..440u64 {
                st.now = Some(t0 + Duration::from_millis(16 * k));
                st.held = Some(23.0 * (k % 200).min(200 - k % 200) as f32);
                let t = Instant::now();
                let mut cv = Canvas::recording(w, h, s, fonts);
                cv.refill(layers.reuse());
                cv.mask_secure = false;
                paint::draw(&mut cv, &f, &mut st);
                let list = cv.take();
                let t1 = Instant::now();
                let area = layers.update(list, s).area();
                if k >= 40 {
                    rec.push((t1 - t).as_secs_f64() * 1000.0);
                    upd.push(t1.elapsed().as_secs_f64() * 1000.0);
                    damaged.push(area as f64 / (w * h) as f64);
                }
            }
            let n = damaged.len();
            println!(
                "{w}x{h}@{s}: a fling step recorded in {:.2} ms, put on the screen in {:.2} ms, {:.0}% of the screen damaged (medians of {n})",
                median(rec),
                median(upd),
                100.0 * median(damaged)
            );
            let pages = [parse(&long_list(3, 60)), parse(&list(1, "10:00"))];
            let mut upd = Vec::new();
            for k in 0..42u64 {
                st.now = Some(t0 + Duration::from_secs(10 + k));
                st.held = None;
                let mut cv = Canvas::recording(w, h, s, fonts);
                cv.refill(layers.reuse());
                cv.mask_secure = false;
                paint::draw(&mut cv, &pages[k as usize % 2], &mut st);
                let list = cv.take();
                let t = Instant::now();
                layers.update(list, s);
                if k >= 2 {
                    upd.push(t.elapsed().as_secs_f64() * 1000.0);
                }
            }
            let n = upd.len();
            println!("{w}x{h}@{s}: another page in the same rows put on the screen in {:.2} ms (median of {n})", median(upd));
        }
    }

    // The text cursor blinks, 500 ms on and 500 ms off, painting only
    // itself; typing shows it at once. A snapshot always shows it.
    #[test]
    fn the_cursor_blinks_in_its_own_rectangle() {
        let Some(fonts) = fonts() else { return };
        let field = |v: &str| {
            json!({"screen": "app/compose", "title": "To Zhang", "focus": 1, "soft": ["Options", "Send", "Back"], "status": {"time": "10:00"},
                "body": [{"kind": "bubble", "title": "Hello", "subtitle": "09:58"}, {"kind": "input", "placeholder": "Message", "value": v, "focused": true}]})
        };
        let t0 = Instant::now();
        let (mut sd, mut sr) = (State::default(), State::default());
        let mut layers = Layers::new(W, H, fonts);
        let mut at = |ms: u64, f: &Frame| {
            let now = t0 + Duration::from_millis(ms);
            (sd.now, sr.now) = (Some(now), Some(now));
            let want = full(f, &mut sd, fonts);
            let d = layers.update(record(f, &mut sr, fonts), S).clone();
            assert!(layers.screen() == &want, "{ms} ms: not what a full draw shows");
            (d.area(), paint::next_tick(&sr, now).map(|t| t.duration_since(t0).as_millis()))
        };
        let f = parse(&field("ni hao"));
        assert_eq!(at(0, &f).1, Some(500));
        assert_eq!(at(300, &f), (0, Some(500)), "still shown");
        let (hide, next) = at(500, &f);
        assert!(hide > 0 && hide < (W * H / 100) as usize, "hiding it painted {hide} pixels");
        assert_eq!(next, Some(1000));
        assert!(at(1000, &f).0 > 0, "shown again");
        let typed = parse(&field("ni hao a"));
        assert!(at(1700, &typed).0 > 0);
        assert_eq!(at(1800, &typed), (0, Some(2200)), "typing shows it at once, for 500 ms");
        let menu = json!({"overlay": {"kind": "menu", "title": "Message", "items": [{"text": "Copy", "sel": true}], "phase": -1}});
        let covered = parse(&patched(&field("ni hao a"), menu));
        assert_eq!(at(1900, &covered).1, None, "under a menu it does not blink");
        let standby = parse(&json!({"screen": "system/sys.idle", "status": {"time": "10:00"}, "idle": {"time": "10:00", "date": "Friday"}}));
        assert_eq!(at(2000, &typed).1, Some(2500));
        assert_eq!(at(2100, &standby).1, None, "nothing blinks on standby");
        let mut snap = State::default();
        let shown = full(&typed, &mut snap, fonts);
        sd.now = None;
        assert!(full(&typed, &mut sd, fonts) == shown, "a snapshot shows the cursor");
    }

    // While an app has not sent its first page: the outline of one under
    // its title, and a spinner turning a dot every 125 ms, painting only
    // itself. The first page ends it.
    #[test]
    fn a_skeleton_page_and_its_spinner() {
        let Some(fonts) = fonts() else { return };
        let start = json!({"screen": "", "title": "Notes", "loading": "Starting \u{201c}Notes\u{201d}\u{2026}", "skeleton": true, "soft": ["Options", "", ""],
            "status": {"time": "10:00", "battery": 80}});
        let plain = patched(&start, json!({"skeleton": null}));
        let mut st = State::default();
        let (sk, generic) = (full(&parse(&start), &mut st, fonts), full(&parse(&plain), &mut State::default(), fonts));
        let at = |pm: &Pixmap, x: f32, y: f32| pm.pixel((x * S) as u32, (y * S) as u32).unwrap();
        let line = crate::design::DARK.line;
        let (x, y) = (crate::design::PAD + 15.0, crate::design::STATUS_H + crate::design::TITLE_H + crate::design::GAP + 18.0);
        assert_eq!((at(&sk, x, y).red(), at(&sk, x, y).green(), at(&sk, x, y).blue()), (line.0, line.1, line.2), "a row's shape under the title");
        assert!(at(&generic, x, y) != at(&sk, x, y), "the plain loading page has none");
        let f = parse(&start);
        let t0 = Instant::now();
        let (mut sd, mut sr) = (State::default(), State::default());
        let mut layers = Layers::new(W, H, fonts);
        for k in 0..10u64 {
            let now = t0 + Duration::from_millis(125 * k);
            (sd.now, sr.now) = (Some(now), Some(now));
            let want = full(&f, &mut sd, fonts);
            let d = layers.update(record(&f, &mut sr, fonts), S).area();
            assert!(layers.screen() == &want, "step {k}: not what a full draw shows");
            assert!(k == 0 || (d > 0 && d < (W * H / 100) as usize), "step {k} painted {d} pixels");
            assert_eq!(paint::next_tick(&sr, now), Some(now + Duration::from_millis(125)));
        }
        let page = parse(&list(1, "10:00"));
        sr.now = Some(t0 + Duration::from_secs(2));
        layers.update(record(&page, &mut sr, fonts), S);
        assert_eq!(paint::next_tick(&sr, t0 + Duration::from_secs(2)), None, "the first page has no spinner");
    }

    // A page waiting for a service (busy): the page as it is, with a
    // spinner at the end of its title turning a dot every 125 ms, painting
    // only itself; the same page without busy has none.
    #[test]
    fn a_busy_page_turns_its_spinner() {
        let Some(fonts) = fonts() else { return };
        let (f, plain) = (parse(&patched(&list(1, "10:00"), json!({"busy": true}))), parse(&list(1, "10:00")));
        assert!(full(&f, &mut State::default(), fonts) != full(&plain, &mut State::default(), fonts), "no spinner drawn");
        let t0 = Instant::now();
        let (mut sd, mut sr) = (State::default(), State::default());
        let mut layers = Layers::new(W, H, fonts);
        for k in 0..10u64 {
            let now = t0 + Duration::from_millis(125 * k);
            (sd.now, sr.now) = (Some(now), Some(now));
            let want = full(&f, &mut sd, fonts);
            let d = layers.update(record(&f, &mut sr, fonts), S).area();
            assert!(layers.screen() == &want, "step {k}: not what a full draw shows");
            assert!(k == 0 || (d > 0 && d < (W * H / 100) as usize), "step {k} painted {d} pixels");
            assert_eq!(paint::next_tick(&sr, now), Some(now + Duration::from_millis(125)));
        }
        sr.now = Some(t0 + Duration::from_secs(2));
        layers.update(record(&plain, &mut sr, fonts), S);
        assert_eq!(paint::next_tick(&sr, t0 + Duration::from_secs(2)), None, "the page without busy has no spinner");
    }

    fn list(focus: i32, time: &str) -> Value {
        let body: Vec<Value> = (0..14)
            .map(|i| json!({"kind": "item", "title": format!("Item {i}"), "subtitle": format!("line {i}"), "focused": i == focus}))
            .collect();
        json!({"screen": "app/list", "title": "Messages", "focus": focus, "body": body, "soft": ["Options", "Open", "Back"],
            "status": {"time": time, "net": "4G", "signal": 3, "battery": 80, "percent": true}})
    }

    fn picture() -> Value {
        let (w, h) = (24u32, 16u32);
        let px: Vec<u8> = (0..w * h).flat_map(|i| [(i * 7) as u8, (i * 3) as u8, 200]).collect();
        json!({"w": w, "h": h, "rgb": base64::engine::general_purpose::STANDARD.encode(px)})
    }

    fn icon() -> String {
        // A file for each call: the icon cache knows a file by its time,
        // and tests running at once would write each other's again.
        static N: std::sync::atomic::AtomicUsize = std::sync::atomic::AtomicUsize::new(0);
        let n = N.fetch_add(1, std::sync::atomic::Ordering::Relaxed);
        let path = std::env::temp_dir().join(format!("phone-paint-test-icon-{}-{n}.png", std::process::id()));
        let mut pm = Pixmap::new(32, 32).unwrap();
        pm.fill(tiny_skia::Color::from_rgba8(0xd0, 0x40, 0x40, 255));
        pm.save_png(&path).unwrap();
        path.to_string_lossy().into_owned()
    }

    fn grid(sel: i32, icon: &str) -> Value {
        let tiles: Vec<Value> = (0..9).map(|i| json!({"title": format!("App {i}"), "icon": "A", "image": if i == 4 { icon } else { "" }, "focused": i == sel})).collect();
        json!({"screen": "system/sys.menu", "title": "Menu", "focus": 0, "body": [{"kind": "grid", "columns": 3, "sel": sel, "focused": true, "tiles": tiles}],
            "soft": ["Options", "Open", "Back"], "status": {"time": "10:00", "battery": 80}})
    }

    /// Pairs of frames, one after the other, and whether the page under
    /// the top layer (status bar, banner, overlays, toast) may change.
    fn pairs() -> Vec<(&'static str, Value, Value, bool)> {
        let l = list(1, "10:00");
        let menu = |sel: usize| {
            let items: Vec<Value> = ["Reply", "Forward", "Delete", "Copy"].iter().enumerate().map(|(i, t)| json!({"text": t, "sel": i == sel})).collect();
            patched(&l, json!({"overlay": {"kind": "menu", "title": "Message", "items": items, "phase": -1}}))
        };
        let input = |v: &str| {
            json!({"screen": "app/compose", "title": "To Zhang", "focus": 1, "soft": ["Options", "Send", "Back"],
                "status": {"time": "10:00", "battery": 80, "ime": "Pinyin"},
                "body": [{"kind": "bubble", "title": "Hello there, see you at eight", "subtitle": "09:58"},
                         {"kind": "input", "placeholder": "Message", "value": v, "focused": true}],
                "ime": [{"items": ["zhong", "zhongguo"], "sel": 0, "active": true}, {"items": ["\u{4e2d}", "\u{79cd}", "\u{91cd}"], "sel": 0, "numbered": true}]})
        };
        let idle = |t: &str| json!({"screen": "system/sys.idle", "status": {"time": t, "battery": 80}, "soft": ["Menu", "", "Contacts"],
            "idle": {"time": t, "date": "Wednesday 18 November", "operator": "Kario", "lines": ["2 messages"], "hint": "OK: menu"}});
        let pic = json!({"screen": "app/photo", "title": "Photo", "focus": 0, "status": {"time": "10:00"},
            "body": [{"kind": "image", "label": "Evening", "image": picture(), "focused": true}, {"kind": "text", "text": "A caption"}]});
        let wall = |t: &str| patched(&idle(t), json!({"idle": {"wallpaper": picture()}}));
        let ic = icon();
        vec![
            ("clock tick", l.clone(), list(1, "10:01"), false),
            ("focus moves down two rows", l.clone(), list(3, "10:00"), true),
            ("focus scrolls the list", l.clone(), list(13, "10:00"), true),
            ("banner comes", l.clone(), patched(&l, json!({"banner": ["New message", "Hello there"]})), false),
            ("banner goes", patched(&l, json!({"banner": ["New message", "Hello there"]})), l.clone(), false),
            ("toast", l.clone(), patched(&l, json!({"toast": "Copied"})), false),
            ("menu opens", l.clone(), menu(0), false),
            ("menu selection moves", menu(0), menu(2), false),
            ("dialog over the list", l.clone(), patched(&l, json!({"overlay": {"kind": "confirm", "title": "Delete?", "lines": ["It cannot be undone"], "choices": ["Cancel", "Delete"], "choice": 1, "phase": -1}})), false),
            ("theme", l.clone(), patched(&l, json!({"theme": "light"})), true),
            ("typing with candidates", input("ni"), input("nih"), true),
            ("standby clock", idle("10:00"), idle("10:01"), true),
            ("grid focus with an icon", grid(0, &ic), grid(4, &ic), true),
            ("picture page, caption changes", pic.clone(), patched(&pic, json!({"body": {"$set": {"1": {"text": "Another caption"}}}})), true),
            ("another page", l.clone(), pic.clone(), true),
            ("standby clock over a wallpaper", wall("10:00"), wall("10:01"), true),
            ("a long page scrolled", doc(0.0, 40), doc(0.6, 40), true),
            ("a list with pictures scrolled to its end", long_list(1, 30), long_list(29, 30), true),
        ]
    }

    // Every pixel that differs between two full draws lies in the damage,
    // and painting only the damage gives exactly the full draw; changes in
    // the top layer leave the page alone.
    #[test]
    fn every_changed_pixel_is_inside_the_damage() {
        let Some(fonts) = fonts() else { return };
        for (name, a, b, page) in pairs() {
            let (a, b) = (parse(&a), parse(&b));
            let mut st = State::default();
            let pa = full(&a, &mut st, fonts);
            let pb = full(&b, &mut st, fonts);
            let mut sr = State::default();
            let (la, lb) = (record(&a, &mut sr, fonts), record(&b, &mut sr, fonts));
            let d = damage(&la, &lb, BOUNDS);
            let mut changed = 0;
            for (i, (x, y)) in pa.pixels().iter().zip(pb.pixels()).enumerate() {
                if x != y {
                    changed += 1;
                    let (px, py) = ((i as u32 % W) as i32, (i as u32 / W) as i32);
                    assert!(d.screen.iter().any(|r| r.contains(px, py)), "{name}: ({px}, {py}) changed outside {:?}", d.screen);
                }
            }
            assert!(changed > 0, "{name}: the frames look the same");
            assert!(page || d.page.is_empty(), "{name}: repainted the page at {:?}", d.page);
            let mut layers = Layers::new(W, H, fonts);
            layers.update(la, S);
            layers.update(lb, S);
            assert!(layers.screen().data() == pb.data(), "{name}: the painted damage differs from a full draw");
        }
    }

    #[test]
    fn unchanged_frames_paint_nothing() {
        let Some(fonts) = fonts() else { return };
        for (name, a, _, _) in pairs() {
            let a = parse(&a);
            let mut st = State::default();
            let mut layers = Layers::new(W, H, fonts);
            assert_eq!(layers.update(record(&a, &mut st, fonts), S).area(), (W * H) as usize, "{name}: the first frame paints everything");
            let before = layers.screen().clone();
            let d = layers.update(record(&a, &mut st, fonts), S);
            assert!(d.page.is_empty() && d.screen.is_empty(), "{name}: the same frame damaged {:?}", d.screen);
            assert!(layers.screen() == &before, "{name}");
        }
    }

    // How much of the 480x640 screen the common changes repaint.
    #[test]
    fn small_changes_paint_little() {
        let Some(fonts) = fonts() else { return };
        let screen = (W * H) as f32;
        for (name, a, b, most) in [
            ("clock tick", list(1, "10:00"), list(1, "10:01"), 0.01),
            ("focus moves down a row (two rows of 72 pixels)", list(1, "10:00"), list(2, "10:00"), 0.25),
            ("banner comes (its strip)", list(1, "10:00"), patched(&list(1, "10:00"), json!({"banner": ["New message", "Hello"]})), 0.15),
        ] {
            let mut st = State::default();
            let la = record(&parse(&a), &mut st, fonts);
            let lb = record(&parse(&b), &mut st, fonts);
            let share = damage(&la, &lb, BOUNDS).area() as f32 / screen;
            assert!(share > 0.0 && share <= most, "{name}: {:.1}% of the screen", share * 100.0);
        }
    }

    // A banner and the toast sliding in and out: each step is what a full
    // draw at that moment shows, only their strip is painted, and the
    // page under them is never repainted; the picture each slides in is
    // kept while it shows (it leaves in it) and goes once it is out of
    // sight. Reduced motion: no slide.
    #[test]
    fn banners_slide_over_the_page_without_repainting_it() {
        let Some(fonts) = fonts() else { return };
        let l = list(1, "10:00");
        let seq = [
            ("banner", patched(&l, json!({"banner": ["New message", "Hello there"]}))),
            ("no banner", l.clone()),
            ("toast", patched(&l, json!({"toast": "Copied"}))),
            ("no toast", l.clone()),
        ];
        let t0 = Instant::now();
        let (mut sd, mut sr) = (State::default(), State::default());
        let mut layers = Layers::new(W, H, fonts);
        sd.now = Some(t0);
        sr.now = Some(t0);
        full(&parse(&l), &mut sd, fonts);
        layers.update(record(&parse(&l), &mut sr, fonts), S);
        for (k, (name, v)) in seq.iter().enumerate() {
            let f = parse(v);
            let mut now = t0 + Duration::from_secs(k as u64 + 1);
            let mut steps = 0;
            loop {
                (sd.now, sr.now) = (Some(now), Some(now));
                let want = full(&f, &mut sd, fonts);
                let d = layers.update(record(&f, &mut sr, fonts), S).clone();
                assert!(layers.screen() == &want, "{name}, step {steps}: not what a full draw shows");
                assert!(d.page.is_empty(), "{name}, step {steps}: the page repainted at {:?}", d.page);
                assert!(d.area() as f32 <= 0.15 * (W * H) as f32, "{name}, step {steps}: painted {:?}", d.screen);
                steps += 1;
                if !paint::animating(&sr) {
                    break;
                }
                now += crate::pace::period(crate::pace::DEFAULT_HZ);
            }
            assert!((6..=12).contains(&steps), "{name}: {steps} steps for 100-150 ms at 60 Hz");
            let kept = paint::sliding_bytes(&sr);
            if name.starts_with("no ") {
                assert_eq!(kept, 0, "{name}: what it slid in is kept after it went");
            } else {
                assert!(kept > 0, "{name}: what it slid in went while it shows");
            }
        }
        let reduced = parse(&patched(&seq[0].1, json!({"motion": "reduced"})));
        sr.now = Some(t0 + Duration::from_secs(9));
        record(&reduced, &mut sr, fonts);
        assert!(!paint::animating(&sr), "reduced motion: the banner is there at once");
    }

    fn month(sel: i32) -> Value {
        let tiles: Vec<Value> = (1..=35).map(|d| json!({"title": format!("{}", (d - 1) % 31 + 1), "subtitle": "\u{521d}\u{4e00}", "focused": d - 1 == sel})).collect();
        json!({"screen": "com.phone.calendar/month", "title": "November 2026", "focus": 0, "soft": ["Options", "Open", "Back"], "status": {"time": "10:00", "battery": 80},
            "body": [{"kind": "grid", "columns": 7, "sel": sel, "focused": true, "tiles": tiles}]})
    }

    fn compose(sel: i32, more: bool) -> Value {
        json!({"screen": "app/compose", "title": "To Zhang", "focus": 1, "soft": ["Options", "Send", "Back"],
            "status": {"time": "10:00", "battery": 80, "ime": "Pinyin"},
            "body": [{"kind": "bubble", "title": "Hello there", "subtitle": "09:58"}, {"kind": "input", "placeholder": "Message", "value": "", "preedit": "zhong", "focused": true}],
            "ime": [{"items": ["zhong", "zhongguo"], "sel": 0}, {"items": if more { json!(["\u{949f}", "\u{7ec8}"]) } else { json!(["\u{4e2d}", "\u{79cd}", "\u{91cd}", "\u{4f17}"]) }, "sel": sel, "active": true, "numbered": true}]})
    }

    // The focus moving in a grid (the menu's icons, a calendar's days) and
    // along the candidates: the highlight glides in 100 ms as the list's,
    // each step what a full draw shows, painting only the cells it passes;
    // new candidates (another page) put it in place and cross-fade in the
    // row (morph.rs). Reduced motion glides as a list's focus does; motion
    // off: no glide.
    #[test]
    fn highlights_glide_over_grids_and_candidates() {
        let Some(fonts) = fonts() else { return };
        let ic = icon();
        let screen = (W * H) as usize;
        for (name, a, b, most) in [
            ("menu, a tile right", grid(0, &ic), grid(1, &ic), 0.18),
            ("menu, a row up", grid(4, &ic), grid(1, &ic), 0.18),
            ("month, a week down", month(10), month(17), 0.06),
            ("candidates, two on", compose(0, false), compose(2, false), 0.06),
        ] {
            let steps = live(&a, &b, S, fonts);
            assert!((6..=9).contains(&steps.len()), "{name}: {} steps for 100 ms at 60 Hz", steps.len());
            for (i, &(band, d)) in steps.iter().enumerate() {
                assert!((i == 0 || d > 0) && d as f32 <= most * screen as f32, "{name}, step {i}: painted {:.1}% of the screen", 100.0 * d as f32 / screen as f32);
                assert!(band <= d, "{name}, step {i}: the body painted {band}");
            }
            let with = |v: &Value, m: &str| patched(v, json!({"motion": m}));
            assert_eq!(live(&with(&a, "reduced"), &with(&b, "reduced"), S, fonts).len(), steps.len(), "{name}: reduced motion glides as a list does");
            assert_eq!(live(&with(&a, "off"), &with(&b, "off"), S, fonts).len(), 1, "{name}: motion off, no glide");
        }
        let paged = live(&compose(1, false), &compose(1, true), S, fonts);
        assert!((9..=11).contains(&paged.len()) && paged.iter().all(|&(_, d)| d as f32 <= 0.1 * screen as f32), "another page of candidates: the highlight in place, the row cross-fading: {paged:?}");
        let off = |v: Value| patched(&v, json!({"motion": "off"}));
        assert_eq!(live(&off(compose(1, false)), &off(compose(1, true)), S, fonts).len(), 1, "motion off: another page at once");
    }

    // While charging, the battery fills from its level to full and again,
    // a step every 500 ms, painting only itself (on the standby screen the
    // big one under the date too); a snapshot shows its level, as the
    // frame at the start; full, or with motion off, it stays.
    #[test]
    fn the_charging_battery_fills_in_its_own_rectangle() {
        let Some(fonts) = fonts() else { return };
        let charging = |v: &Value, level: i32| patched(v, json!({"status": {"charging": true, "battery": level}}));
        let standby = json!({"screen": "system/sys.idle", "status": {"time": "10:00", "battery": 80}, "soft": ["Menu", "", "Contacts"],
            "idle": {"time": "10:00", "date": "Saturday 21 November", "operator": "Kario", "lines": ["2 messages"]}});
        let screen = (W * H) as f32;
        for (name, v, most) in [("list", charging(&list(1, "10:00"), 40), 0.002), ("standby", charging(&standby, 40), 0.01)] {
            let f = parse(&v);
            let t0 = Instant::now();
            let (mut sd, mut sr) = (State::default(), State::default());
            let mut layers = Layers::new(W, H, fonts);
            let mut at = |ms: u64| {
                let now = t0 + Duration::from_millis(ms);
                (sd.now, sr.now) = (Some(now), Some(now));
                let want = full(&f, &mut sd, fonts);
                let d = layers.update(record(&f, &mut sr, fonts), S).area();
                assert!(layers.screen() == &want, "{name}, {ms} ms: not what a full draw shows");
                (d, paint::next_tick(&sr, now).map(|t| t.duration_since(t0).as_millis()), want)
            };
            let (_, next, first) = at(0);
            assert_eq!(next, Some(500), "{name}");
            assert_eq!(at(300).0, 0, "{name}: nothing between the steps");
            for k in 1..=4u64 {
                let (d, next, _) = at(500 * k);
                assert!(d > 0 && d as f32 <= most * screen, "{name}, step {k}: painted {:.2}% of the screen", 100.0 * d as f32 / screen);
                assert_eq!(next, Some(500 * (k as u128 + 1)), "{name}");
            }
            assert!(at(2000).2 == first, "{name}: after the fourth step it starts again from its level");
            assert!(full(&f, &mut State::default(), fonts) == first, "{name}: a snapshot shows its level");
        }
        for (name, v) in [("full", charging(&list(1, "10:00"), 100)), ("not charging", list(1, "10:00")), ("motion off", patched(&charging(&list(1, "10:00"), 40), json!({"motion": "off"})))] {
            let mut st = State::default();
            st.now = if name == "motion off" { None } else { Some(Instant::now()) };
            record(&parse(&v), &mut st, fonts);
            assert_eq!(paint::next_tick(&st, Instant::now()), None, "{name}: the battery moves");
        }
    }

    /// The box (x0, y0, x1, y1 in pixels, inclusive) where two pictures differ.
    fn differ_box(a: &Pixmap, b: &Pixmap) -> Option<(u32, u32, u32, u32)> {
        let mut out: Option<(u32, u32, u32, u32)> = None;
        for (i, (p, q)) in a.pixels().iter().zip(b.pixels()).enumerate() {
            if p != q {
                let (x, y) = (i as u32 % a.width(), i as u32 / a.width());
                out = Some(out.map_or((x, y, x, y), |(x0, y0, x1, y1)| (x0.min(x), y0.min(y), x1.max(x), y1.max(y))));
            }
        }
        out
    }

    // The charger's hold (28-battery.md §10): a bar over the hint, filled
    // from the left as far as the progress; the empty bar shows too, and
    // without a progress nothing is there.
    #[test]
    fn the_idle_progress_fills_a_bar_over_the_hint() {
        let Some(fonts) = fonts() else { return };
        let charger = |hint: &str, p: Value| {
            json!({"screen": "charger", "status": {"time": "10:00", "battery": 40, "charging": true, "percent": true}, "body": [],
                "idle": {"time": "10:00", "date": "Saturday 21 November", "lines": ["Charging, 40%"], "hint": hint, "progress": p}})
        };
        let draw = |hint: &str, p: Value| full(&parse(&charger(hint, p)), &mut State::default(), fonts);
        let none = draw("Keep holding to start", Value::Null);
        let all = draw("Keep holding to start", json!(1.0));
        let bar = differ_box(&none, &all).expect("no bar at 1");
        assert!(differ_box(&none, &draw("Keep holding to start", json!(0.0))).is_some(), "no empty bar at 0");
        let rest = differ_box(&draw("Keep holding to start", json!(0.5)), &all).expect("half a bar is all of it");
        assert_eq!((rest.1, rest.2, rest.3), (bar.1, bar.2, bar.3), "half a bar: {rest:?} of {bar:?}");
        assert!(rest.0.abs_diff((bar.0 + bar.2) / 2) <= 3, "half a bar: {rest:?} of {bar:?}");
        assert!(bar.2 - bar.0 > W / 3, "the bar {bar:?}");
        let hint = differ_box(&draw("", Value::Null), &none).expect("no hint");
        assert!(bar.3 < hint.1, "the bar {bar:?} is not over the hint {hint:?}");
    }

    /// A frame of charger mode's own screen (phone-charger with a renderer
    /// that has "charger"), the status bar empty as it sends it.
    fn charger_frame(theme: &str, hc: bool, c: Value) -> Value {
        json!({"screen": "charger", "status": {"time": "", "net": "", "signal": 0, "battery": 0}, "body": [], "theme": theme, "contrast": hc, "charger": c})
    }

    fn charging(level: i32) -> Value {
        json!({"level": level, "percent": true, "charging": true, "head": "Off · Charging", "lines": ["USB"], "hint": "Hold the power key to start"})
    }

    /// How many of a picture's pixels are c.
    fn count(pm: &Pixmap, c: Rgb) -> usize {
        pm.pixels().iter().filter(|p| (p.red(), p.green(), p.blue()) == (c.0, c.1, c.2)).count()
    }

    fn pixel_at(pm: &Pixmap, x: u32, y: u32) -> (u8, u8, u8) {
        let p = pm.pixels()[(y * pm.width() + x) as usize];
        (p.red(), p.green(), p.blue())
    }

    // Charger mode's screen (28-battery.md §10) is told from the boot and
    // standby screens at a glance, in every theme and with high contrast:
    // black, an OLED's pixels off, where they are the theme's colours;
    // nothing else of a frame shows on it: no status bar, clock, boot logo
    // or soft keys (the owner, 2026-12-15: charger mode showed the standby
    // screen and looked like the phone was on).
    #[test]
    fn charger_mode_has_a_screen_of_its_own() {
        let Some(fonts) = fonts() else { return };
        let draw = |v: Value| full(&parse(&v), &mut State::default(), fonts);
        let (screen, black) = ((W * H) as usize, Rgb(0, 0, 0));
        for theme in ["", "light", "retro", "amber"] {
            for hc in [false, true] {
                let charger = draw(charger_frame(theme, hc, charging(47)));
                let boot = draw(json!({"screen": "boot", "theme": theme, "contrast": hc, "boot": {"progress": 0.4, "brand": "Kario"}}));
                let standby = draw(json!({"screen": "charger", "theme": theme, "contrast": hc, "body": [],
                    "status": {"time": "10:00", "battery": 47, "charging": true, "percent": true},
                    "idle": {"time": "10:00", "date": "Saturday 21 November", "lines": ["Charging, 47%"], "hint": "Hold the power key to start"}}));
                let n = count(&charger, black);
                assert!(n * 10 >= screen * 8, "{theme:?} hc {hc}: {n} of {screen} pixels black");
                for (name, pm) in [("boot", &boot), ("standby", &standby)] {
                    assert!(count(pm, black) * 20 < screen, "{theme:?} hc {hc}: the {name} screen is black");
                }
                if hc {
                    assert!(charger != draw(charger_frame(theme, false, charging(47))), "{theme:?}: high contrast changes nothing");
                }
            }
        }
        let alone = draw(charger_frame("", false, charging(47)));
        let more = patched(&charger_frame("", false, charging(47)), json!({"status": {"time": "10:00", "battery": 47, "charging": true}, "title": "Settings",
            "soft": ["Menu", "", "Contacts"], "boot": {"progress": 0.4, "brand": "Kario"}, "idle": {"time": "10:00", "date": "Saturday 21 November"}}));
        assert!(draw(more) == alone, "something else of the frame shows on charger mode's screen");
    }

    // The battery fills from the bottom as far as the level: in the theme's
    // colour while charging, the danger colour too low to start, grey not
    // charging; charged, all of it.
    #[test]
    fn charger_modes_battery_shows_the_level() {
        let Some(fonts) = fonts() else { return };
        let draw = |c: Value| full(&parse(&charger_frame("", false, c)), &mut State::default(), fonts);
        let grey = |level: i32| count(&draw(json!({"level": level, "percent": true, "head": "Off · Not charging"})), ON_DARK_DIM);
        let all = grey(100);
        assert!(all > 0 && grey(0) == 0, "{all} pixels at 100%, {} at 0%", grey(0));
        for level in [25, 50, 75] {
            let k = grey(level) as f32 / all as f32;
            assert!((k - level as f32 / 100.0).abs() < 0.06, "{level}%: {k:.3} of the battery filled");
        }
        let (ok, low) = (on_black(DARK.ok, 3.0), on_black(DARK.danger, 3.0));
        let on = draw(json!({"level": 47, "percent": true, "charging": true, "head": "Off · Charging"}));
        assert!(count(&on, ok) > all / 3 && count(&on, low) == 0 && count(&on, ON_DARK_DIM) == 0, "charging at 47%");
        let too_low = draw(json!({"level": 2, "percent": true, "charging": true, "low": true, "head": "Off · Charging", "warn": "Too low to start"}));
        assert!(count(&too_low, low) > 0 && count(&too_low, ok) == 0, "too low to start");
        let charged = draw(json!({"level": 100, "percent": true, "charging": true, "full": true, "head": "Off · Charged"}));
        assert!(count(&charged, ok) >= all, "charged: {} of {all}", count(&charged, ok));
    }

    // While it charges below full, a band over the level shows for a
    // second and hides for a second, painting only itself (under 1% of the
    // screen); a snapshot shows it, as the frame at the start; charged, not
    // charging or with motion off nothing moves.
    #[test]
    fn charger_modes_band_pulses_slowly_in_its_own_rectangle() {
        let Some(fonts) = fonts() else { return };
        let f = parse(&charger_frame("", false, charging(47)));
        let screen = (W * H) as f32;
        let t0 = Instant::now();
        let (mut sd, mut sr) = (State::default(), State::default());
        let mut layers = Layers::new(W, H, fonts);
        let mut at = |ms: u64| {
            let now = t0 + Duration::from_millis(ms);
            (sd.now, sr.now) = (Some(now), Some(now));
            let want = full(&f, &mut sd, fonts);
            let d = layers.update(record(&f, &mut sr, fonts), S).area();
            assert!(layers.screen() == &want, "{ms} ms: not what a full draw shows");
            (d, paint::next_tick(&sr, now).map(|t| t.duration_since(t0).as_millis()), want)
        };
        let (_, next, first) = at(0);
        assert_eq!(next, Some(1000));
        assert_eq!(at(500).0, 0, "nothing between the steps");
        let (d, next, hidden) = at(1000);
        assert!(d > 0 && d as f32 <= 0.01 * screen, "painted {:.2}% of the screen", 100.0 * d as f32 / screen);
        assert_eq!(next, Some(2000));
        assert!(at(2000).2 == first, "shown again two seconds on");
        let band = differ_box(&first, &hidden).expect("no band");
        let ok = on_black(DARK.ok, 3.0);
        let cx = (band.0 + band.2) / 2;
        let fill = (0..H).find(|&y| pixel_at(&first, cx, y) == (ok.0, ok.1, ok.2)).expect("no fill under the band");
        assert!(band.3 < fill && fill - band.3 <= 4, "the band {band:?} is not just over the fill from row {fill}");
        assert!(full(&f, &mut State::default(), fonts) == first, "a snapshot shows the band");
        let still = [
            ("charged", json!({"level": 100, "percent": true, "charging": true, "full": true, "head": "Off · Charged"}), false),
            ("not charging", json!({"level": 47, "percent": true, "head": "Off · Not charging"}), false),
            ("motion off", charging(47), true),
        ];
        for (name, c, off) in still {
            let mut st = State::default();
            st.now = if off { None } else { Some(Instant::now()) };
            record(&parse(&charger_frame("", false, c)), &mut st, fonts);
            assert_eq!(paint::next_tick(&st, Instant::now()), None, "{name}: the band moves");
        }
    }

    // The hold of the power key on charger mode's screen: a bar over the
    // hint, filled from the left as far as the progress.
    #[test]
    fn charger_modes_hold_fills_a_bar_over_the_hint() {
        let Some(fonts) = fonts() else { return };
        let draw = |hint: &str, p: Value| {
            let mut c = charging(47);
            c["hint"] = json!(hint);
            c["progress"] = p;
            full(&parse(&charger_frame("", false, c)), &mut State::default(), fonts)
        };
        let none = draw("Keep holding to start", Value::Null);
        let all = draw("Keep holding to start", json!(1.0));
        let bar = differ_box(&none, &all).expect("no bar at 1");
        assert!(differ_box(&none, &draw("Keep holding to start", json!(0.0))).is_some(), "no empty bar at 0");
        let rest = differ_box(&draw("Keep holding to start", json!(0.5)), &all).expect("half a bar is all of it");
        assert_eq!((rest.1, rest.2, rest.3), (bar.1, bar.2, bar.3), "half a bar: {rest:?} of {bar:?}");
        assert!(rest.0.abs_diff((bar.0 + bar.2) / 2) <= 3, "half a bar: {rest:?} of {bar:?}");
        let hint = differ_box(&draw("", Value::Null), &none).expect("no hint");
        assert!(bar.3 < hint.1, "the bar {bar:?} is not over the hint {hint:?}");
    }

    // The text stands under the battery, or right of it on a screen wider
    // than high (bar-qwerty, the communicator); the hint under both, on
    // every form factor's panel and the OnePlus 6T's.
    #[test]
    fn charger_modes_text_stands_by_the_battery() {
        let Some(fonts) = fonts() else { return };
        for (w, h, s) in [(480u32, 640u32, 2.0f32), (1080, 2180, 4.5), (640, 480, 2.0), (800, 352, 1.6), (1080, 2340, 3.0)] {
            let draw = |c: Value| {
                let mut cv = Canvas::new(w, h, s, fonts);
                paint::draw(&mut cv, &parse(&charger_frame("", false, c)), &mut State::default());
                cv.pm
            };
            let plain = draw(json!({"head": "Off · Charging"}));
            let battery = differ_box(&plain, &draw(json!({"head": "Off · Charging", "full": true}))).expect("no battery");
            let head = differ_box(&plain, &draw(json!({"head": "Off · Charged"}))).expect("no head");
            let hint = differ_box(&plain, &draw(json!({"head": "Off · Charging", "hint": "Hold the power key to start"}))).expect("no hint");
            if w > h {
                assert!(battery.2 < w / 2 && head.0 > w / 2, "{w}x{h}: battery {battery:?}, head {head:?}");
            } else {
                assert!(head.1 > battery.3, "{w}x{h}: battery {battery:?}, head {head:?}");
            }
            assert!(hint.1 > battery.3 && hint.1 > head.3, "{w}x{h}: hint {hint:?}, battery {battery:?}, head {head:?}");
        }
    }

    // An incoming call's pulse and the scan line run by themselves from
    // the phase sent, a step at most every 16 ms, each painting only the
    // ring or the line, and only when they move by a panel pixel; a cycle
    // later the picture is the first again; a snapshot shows the phase
    // sent. Without a period (the shell steps it) nothing runs.
    #[test]
    fn an_overlays_phase_runs_by_itself() {
        let Some(fonts) = fonts() else { return };
        let call = json!({"screen": "system/incoming", "status": {"time": "10:00", "battery": 80},
            "overlay": {"kind": "incoming", "title": "Zhang San", "lines": ["Mobile"], "choices": ["Answer", "Decline"], "phase": 0.0, "period": 1500}});
        let scan = json!({"screen": "system/scan", "status": {"time": "10:00", "battery": 80},
            "overlay": {"kind": "scan", "title": "Scan", "lines": ["Put the code in the frame"], "footer": ["Back cancel"], "phase": 0.0, "period": 2400}});
        let screen = (W * H) as f32;
        for (name, v, period, most) in [("pulse", call.clone(), 1500u64, 0.07), ("scan line", scan, 2400, 0.02)] {
            let f = parse(&v);
            let t0 = Instant::now();
            let (mut sd, mut sr) = (State::default(), State::default());
            let mut layers = Layers::new(W, H, fonts);
            let (mut painted, mut still) = (0, 0);
            let mut first = None;
            // Each step's ms, whether it painted, and when the step after
            // it was due.
            let mut steps: Vec<(u64, bool, Option<Instant>)> = Vec::new();
            let mut ms = 0;
            while ms < 2 * period + 16 {
                let now = t0 + Duration::from_millis(ms);
                (sd.now, sr.now) = (Some(now), Some(now));
                let want = full(&f, &mut sd, fonts);
                let d = layers.update(record(&f, &mut sr, fonts), S).area();
                assert!(layers.screen() == &want, "{name}, {ms} ms: not what a full draw shows");
                steps.push((ms, d > 0, paint::next_tick(&sr, now)));
                assert!(ms == 0 || d as f32 <= most * screen, "{name}, {ms} ms: painted {:.1}% of the screen", 100.0 * d as f32 / screen);
                if ms > 0 && ms <= period {
                    if d > 0 { painted += 1 } else { still += 1 }
                }
                let first = first.get_or_insert_with(|| want.clone());
                if ms % period < 16 && ms >= period {
                    assert!(&want == first, "{name}: a cycle later it is where it began");
                }
                ms += 16;
            }
            // The step due next is the next that paints: none that moves
            // nothing wakes the renderer, none that moves it is missed.
            for (i, (ms, _, due)) in steps.iter().enumerate() {
                if let Some(&(next, ..)) = steps[i + 1..].iter().find(|s| s.1) {
                    assert_eq!(*due, Some(t0 + Duration::from_millis(next)), "{name}, {ms} ms: the next step that paints is at {next} ms");
                }
            }
            assert!(painted >= 8, "{name}: {painted} steps moved it");
            assert!(full(&f, &mut State::default(), fonts) == first.unwrap(), "{name}: a snapshot shows the phase sent");
            if name == "pulse" {
                assert!(still > painted, "{name}: {still} steps moved it less than a pixel, {painted} more");
            }
        }
        let mut st = State::default();
        st.now = Some(Instant::now());
        record(&parse(&patched(&call, json!({"overlay": {"period": null}}))), &mut st, fonts);
        assert_eq!(paint::next_tick(&st, Instant::now()), None, "without a period it does not run");
    }

    /// Devices: row 1 cut in its title and subtitle, the Wi-Fi row (3)
    /// fitting, the others cut in their titles.
    fn devices(focus: i32, motion: &str) -> Value {
        let body: Vec<Value> = (0..6)
            .map(|i| match i {
                1 => json!({"kind": "item", "title": "Headset in the family car, front seat", "subtitle": "Hands-free profile, connected, battery at 80 percent", "icon": "B", "focused": i == focus}),
                3 => json!({"kind": "item", "title": "Wi-Fi", "subtitle": "Home", "focused": i == focus}),
                _ => json!({"kind": "item", "title": format!("Speaker {i} in the living room upstairs"), "focused": i == focus}),
            })
            .collect();
        json!({"screen": "app/devices", "title": "Devices", "focus": focus, "body": body, "soft": ["Options", "Open", "Back"], "motion": motion,
            "status": {"time": "10:00", "battery": 80}})
    }

    /// A marquee drawn: where its text starts, its box, its fading edges
    /// and the text.
    type Scrolled = (f32, (f32, f32, f32, f32), (f32, f32), String);

    /// The marquees a frame drew (its ops' and its body's).
    fn marquees(list: &[Rec]) -> Vec<Scrolled> {
        let mut out = Vec::new();
        for r in list {
            match &r.op {
                Op::Marquee { x, clip, fade, text, .. } => out.push((*x, *clip, *fade, text.clone())),
                Op::Body(b) => out.extend(marquees(&b.list)),
                _ => {}
            }
        }
        out
    }

    /// The panel rows of body node i as the frame just recorded laid it out.
    fn node_rows(st: &mut State, i: usize) -> (i32, i32) {
        let l = paint::take_layout(st).expect("a layout");
        let top = crate::design::STATUS_H + crate::design::TITLE_H + crate::design::GAP - l["offset"].as_f64().unwrap() as f32;
        let (y, h) = (l["nodes"][i]["y"].as_f64().unwrap() as f32, l["nodes"][i]["h"].as_f64().unwrap() as f32);
        (((top + y) * S).round() as i32, ((top + y + h) * S).round() as i32)
    }

    // A focused row's text cut with an ellipsis (37-motion.md §3): cut for
    // the dwell, then a panel pixel a step its hidden end scrolls into view
    // (both lines of the row, together), stays there for the pause and
    // shows cut again. Every step is what a full draw shows and paints only
    // inside that row (the steps to and from the cut text: inside it and
    // the text's own margin); the cut text is the snapshot's byte for byte,
    // also when one is taken mid-way. A row that fits, a row under a menu
    // (the menu's chosen entry scrolls instead) and motion off do not
    // move; reduced motion does; the focus moving on stops it at once.
    #[test]
    fn a_focused_rows_cut_text_scrolls_into_view() {
        let Some(fonts) = fonts() else { return };
        use crate::motion::{MARQUEE_DWELL_MS, MARQUEE_PAUSE_MS};
        let f = parse(&devices(1, ""));
        let snap = full(&f, &mut State::default(), fonts);
        let t0 = Instant::now();
        let step = crate::paint::marquee_step(S, Duration::ZERO);
        let rows = {
            let mut st = State::default();
            record(&f, &mut st, fonts);
            node_rows(&mut st, 1)
        };
        let (mut sd, mut sr) = (State::default(), State::default());
        let mut layers = Layers::new(W, H, fonts);
        let at = |layers: &mut Layers, sd: &mut State, sr: &mut State, t: Instant, f: &Frame, check: bool| {
            (sd.now, sr.now) = (Some(t), Some(t));
            let list = record(f, sr, fonts);
            let found = marquees(&list);
            let d = layers.update(list, S).clone();
            if check {
                assert!(layers.screen() == &full(f, sd, fonts), "{:?}: not what a full draw shows", t - t0);
            }
            (d, found, paint::next_tick(sr, t), layers.screen().clone())
        };
        let (_, found, next, first) = at(&mut layers, &mut sd, &mut sr, t0, &f, true);
        assert!(first == snap && found.is_empty(), "at first the cut text, as a snapshot");
        assert_eq!(next, Some(t0 + Duration::from_millis(MARQUEE_DWELL_MS) + step - step / 2), "the first step after the dwell, half a frame early");
        let (d, _, _, still) = at(&mut layers, &mut sd, &mut sr, t0 + Duration::from_millis(500), &f, false);
        assert!(d.screen.is_empty() && still == snap, "nothing moves in the dwell");
        let pad = (crate::design::TITLE * 0.5 * S).ceil() as i32 + 1;
        let mut t = next.unwrap();
        let (mut scrolled, mut end) = (0, None);
        loop {
            let (d, found, next, shown) = at(&mut layers, &mut sd, &mut sr, t, &f, scrolled % 8 == 0);
            let back = found.is_empty();
            let margin = if scrolled == 0 || back { pad } else { 0 };
            assert!(!d.screen.is_empty(), "step {scrolled} painted nothing");
            for r in &d.screen {
                assert!(r.y0 >= rows.0 - margin && r.y1 <= rows.1 + margin, "step {scrolled} painted {r:?} outside the row {rows:?}");
            }
            if back {
                assert!(shown == snap, "back to the cut text");
                assert_eq!(next, Some(t + Duration::from_millis(MARQUEE_DWELL_MS) + step), "and the dwell again");
                break;
            }
            assert_eq!(found.len(), 2, "both lines scroll");
            let title = found.iter().find(|m| m.3.starts_with("Headset")).unwrap();
            assert!(title.1 .1 >= rows.0 as f32 / S - 0.01 && title.1 .3 <= rows.1 as f32 / S + 0.01, "the box is the row's");
            if scrolled == 3 {
                assert!(full(&f, &mut State::default(), fonts) == snap, "a snapshot mid-way draws the cut text");
                sd.now = None;
                assert!(full(&f, &mut sd, fonts) == snap, "a snapshot with the live state, too");
            }
            if next.unwrap() - t > step {
                end = Some((t, found.clone()));
            }
            scrolled += 1;
            t = next.unwrap();
        }
        let (end_at, found) = end.expect("a pause at the end");
        assert!(scrolled >= 10, "{scrolled} steps");
        let title = found.iter().find(|m| m.3.starts_with("Headset")).unwrap();
        let shown = Canvas::new(1, 1, S, fonts).measure(crate::canvas::Face::Bold, crate::design::TITLE, &title.3);
        let right = title.1 .2;
        assert!(title.2 .1 == 0.0 && title.2 .0 > 0.0, "at the end only the left edge fades: {:?}", title.2);
        assert!(title.0 + shown <= right + 0.01 && title.0 + shown > right - 1.0 / S, "its end at the box's right edge");
        assert_eq!(t - end_at, Duration::from_millis(MARQUEE_PAUSE_MS), "the pause");

        // The focus moving on: no marquee from that frame on, none due; to
        // another cut row, its dwell starts.
        let t = t + Duration::from_millis(MARQUEE_DWELL_MS) + step * 3;
        assert_eq!(at(&mut layers, &mut sd, &mut sr, t, &f, false).1.len(), 2, "scrolling again");
        let (_, found, next, _) = at(&mut layers, &mut sd, &mut sr, t, &parse(&devices(3, "")), true);
        assert!(found.is_empty() && next.is_none(), "the focus on a row that fits: nothing scrolls");
        let (_, found, next, _) = at(&mut layers, &mut sd, &mut sr, t + step, &parse(&devices(0, "")), true);
        assert!(found.is_empty() && next == Some(t + step + Duration::from_millis(MARQUEE_DWELL_MS) + step - step / 2), "another cut row: its dwell");

        let later = t + Duration::from_secs(10);
        let in_dwell = |v: Value| {
            let mut st = State::default();
            st.now = Some(later);
            let list = record(&parse(&v), &mut st, fonts);
            (paint::next_tick(&st, later), list)
        };
        assert!(in_dwell(devices(1, "off")).0.is_none(), "motion off: nothing scrolls");
        assert!(in_dwell(devices(1, "reduced")).0.is_some(), "reduced motion: it shows text that is cut");
        // An entry too long for a menu's three lines: one line, cut.
        let long = "Forward to everybody in the family group chat, to the neighbours on our street, to the parents at the school gate and to the whole of the Sunday football club";
        let items: Vec<Value> = ["Reply", long, "Delete"].iter().enumerate().map(|(i, t)| json!({"text": t, "sel": i == 1})).collect();
        let menu = parse(&patched(&devices(1, ""), json!({"overlay": {"kind": "menu", "title": "Device", "items": items, "phase": -1}})));
        let mut st = State::default();
        st.now = Some(later);
        record(&menu, &mut st, fonts);
        st.now = Some(later + Duration::from_millis(MARQUEE_DWELL_MS) + step * 4);
        let list = record(&menu, &mut st, fonts);
        let found = marquees(&list);
        assert!(found.len() == 1 && found[0].3.starts_with("Forward") && list.iter().any(|r| r.top && matches!(r.op, Op::Marquee { .. })), "under a menu its entry scrolls, not the row: {found:?}");
    }

    // The end of a list (37-motion.md §3): a frame with a new `bump`
    // nudges the focus highlight BUMP_PX that way and back in BUMP_MS,
    // each step what a full draw shows and painting only around the
    // focused row (in a grid, the tiles it touches); after it the screen is
    // the settled one. The same bump kept by a patch does nothing; a held
    // key's next bump waits for the first to end; motion off does nothing,
    // reduced motion as standard.
    #[test]
    fn a_bump_nudges_the_highlight_and_back() {
        let Some(fonts) = fonts() else { return };
        let bump = |v: &Value, dx: i32, dy: i32, n: u64| patched(v, json!({"bump": {"dx": dx, "dy": dy, "n": n}}));
        let screen = (W * H) as f32;
        let ic = icon();
        let l = list(13, "10:00");
        for (name, a, most) in [("list, down at the end", l.clone(), 0.15), ("list, up at the top", list(0, "10:00"), 0.15), ("grid, right at the edge", grid(8, &ic), 0.18)] {
            let (dx, dy) = if name.starts_with("grid") { (1, 0) } else if name.contains("up") { (0, -1) } else { (0, 1) };
            let b = bump(&a, dx, dy, 1);
            let steps = live_from(&a, &b, S, fonts, true);
            assert!((6..=9).contains(&steps.len()), "{name}: {} steps for 120 ms at 60 Hz", steps.len());
            assert!(steps.iter().filter(|s| s.1 > 0).count() >= 4, "{name}: {steps:?}");
            for (i, &(_, d)) in steps.iter().enumerate() {
                assert!(d as f32 <= most * screen, "{name}, step {i}: painted {:.1}% of the screen", 100.0 * d as f32 / screen);
            }
            let with = |v: &Value, m: &str| patched(v, json!({"motion": m}));
            assert_eq!(live_from(&with(&a, "reduced"), &with(&b, "reduced"), S, fonts, true).len(), steps.len(), "{name}: reduced motion bumps");
            assert_eq!(live_from(&with(&a, "off"), &with(&b, "off"), S, fonts, true).len(), 1, "{name}: motion off, no bump");
            let ticked = |v: &Value| patched(v, json!({"status": {"time": "10:01"}}));
            assert_eq!(live_from(&b, &ticked(&b), S, fonts, true), live_from(&a, &ticked(&a), S, fonts, true), "{name}: the same bump again, only the clock moves");
        }
        // The last step is the frame settled, byte for byte.
        let b = parse(&bump(&l, 0, 1, 1));
        let t0 = Instant::now();
        let mut st = State::default();
        st.now = Some(t0);
        record(&parse(&l), &mut st, fonts);
        let mut layers = Layers::new(W, H, fonts);
        let ms = |n: u64| Some(t0 + Duration::from_millis(n));
        for (n, f) in [(1000, &b), (1060, &b), (1200, &b)] {
            st.now = ms(n);
            layers.update(record(f, &mut st, fonts), S);
        }
        assert!(layers.screen() == &full(&parse(&l), &mut State::default(), fonts), "back where it rests");
        // A held key: the next bump while one runs waits.
        let mut st = State::default();
        st.now = ms(0);
        record(&parse(&l), &mut st, fonts);
        st.now = ms(1000);
        record(&b, &mut st, fonts);
        st.now = ms(1033);
        record(&parse(&bump(&l, 0, 1, 2)), &mut st, fonts);
        st.now = ms(1121);
        assert!(!paint::animating(&st), "not drawn out by the second");
        st.now = ms(1140);
        record(&parse(&bump(&l, 0, 1, 3)), &mut st, fonts);
        assert!(paint::animating(&st), "the next knocks again");
    }

    /// A list of rows with ids, in the order given, the one at focus focused.
    fn rows_of(ids: &[usize], focus: i32) -> Value {
        let body: Vec<Value> = ids
            .iter()
            .enumerate()
            .map(|(i, id)| json!({"id": format!("r{id}"), "kind": "item", "title": format!("Item {id}"), "subtitle": format!("line {id}"), "focused": i as i32 == focus}))
            .collect();
        json!({"screen": "app/rows", "title": "Messages", "focus": focus, "body": body, "soft": ["Options", "Open", "Back"], "status": {"time": "10:00", "battery": 80}})
    }

    /// A conversation of n bubbles, anchored at the bottom.
    fn chat(n: usize) -> Value {
        let body: Vec<Value> = (0..n).map(|i| json!({"id": format!("m{i}"), "kind": "bubble", "title": format!("Message {i}"), "subtitle": "09:58", "out": i % 2 == 1})).collect();
        json!({"screen": "app/chat", "title": "Zhang", "focus": -1, "layout": "bottom", "body": body, "soft": ["Options", "Reply", "Back"], "status": {"time": "10:00", "battery": 80}})
    }

    /// The layers laid in the body (Op::Layer): the rows of the picture,
    /// how far down, the rows they show in.
    fn laid(list: &[Rec]) -> Vec<(IRect, i32, (i32, i32))> {
        layers_in(list).into_iter().map(|(_, from, dy, clip)| (from, dy, clip)).collect()
    }

    fn layers_in(list: &[Rec]) -> Vec<(u64, IRect, i32, (i32, i32))> {
        let mut out = Vec::new();
        for r in list {
            if let Op::Body(b) = &r.op {
                out.extend(b.list.iter().filter_map(|r| match &r.op {
                    Op::Layer { key, from, dy, clip, .. } => Some((*key, *from, *dy, *clip)),
                    _ => None,
                }));
            }
        }
        out
    }

    // Rows removed, inserted and moved (37-motion.md §2.11): the rows go
    // to their new places in MOVE_MS, each step what a full draw shows and
    // only around the rows that move, which are laid on from one picture
    // drawn when the frame came; mid-way the screen is neither end, at the
    // end the new frame's snapshot byte for byte, the picture let go.
    // Reduced motion and motion off: at once.
    #[test]
    fn rows_move_to_their_new_places() {
        let Some(fonts) = fonts() else { return };
        let all: Vec<usize> = (0..10).collect();
        let without = [0, 1, 2, 4, 5, 6, 7, 8, 9];
        let with = [0, 1, 10, 2, 3, 4, 5, 6, 7, 8, 9];
        let moved = [5, 0, 1, 2, 3, 4, 6, 7, 8, 9];
        for (name, a, b) in [
            ("a row removed", rows_of(&all, 1), rows_of(&without, 1)),
            ("a row inserted", rows_of(&all, 1), rows_of(&with, 1)),
            ("a row moved up", rows_of(&all, 1), rows_of(&moved, 1)),
            ("the focused row removed", rows_of(&all, 3), rows_of(&without, 3)),
            ("a bubble come", chat(3), chat(4)),
        ] {
            let steps = live(&a, &b, S, fonts);
            assert!((10..=13).contains(&steps.len()), "{name}: {} steps for {} ms at 60 Hz", steps.len(), crate::reflow::MOVE_MS);
            let (fa, fb) = (parse(&a), parse(&b));
            let t0 = Instant::now();
            let mut st = State::default();
            let ms = |n: u64| Some(t0 + Duration::from_millis(n));
            st.now = ms(0);
            let start = full(&fa, &mut st, fonts);
            st.now = ms(1000);
            let first = record(&fb, &mut st, fonts);
            let pic = paint::sliding_bytes(&st);
            assert!(pic > 0 && !laid(&first).is_empty(), "{name}: the rows that move laid on from a picture");
            st.now = ms(1030);
            let step = layers_in(&record(&fb, &mut st, fonts));
            let keys = |l: &[(u64, IRect, i32, (i32, i32))]| l.iter().map(|x| x.0).collect::<std::collections::BTreeSet<_>>();
            assert!(keys(&step).len() == 1 && keys(&step) == keys(&layers_in(&first)), "{name}: the picture drawn once, the next step only lays it on");
            assert!(step.iter().zip(layers_in(&first)).any(|(a, b)| a.2 != b.2 || a.3 != b.3), "{name}: and lays it elsewhere");
            st.now = ms(1060);
            let mid = full(&fb, &mut st, fonts);
            let end = full(&fb, &mut State::default(), fonts);
            assert!(mid != start && mid != end, "{name}: mid-way neither end");
            st.now = None;
            assert!(full(&fb, &mut st, fonts) == end, "{name}: a snapshot mid-way shows the end");
            st.now = ms(1100);
            assert!(paint::animating(&st), "{name}: and the rows move on after it");
            st.now = ms(1180);
            assert!(full(&fb, &mut st, fonts) == end && !paint::animating(&st), "{name}: the end, byte for byte");
            assert_eq!(paint::sliding_bytes(&st), 0, "{name}: the picture let go");
            let with = |v: &Value, m: &str| patched(v, json!({"motion": m}));
            for m in ["reduced", "off"] {
                assert_eq!(live(&with(&a, m), &with(&b, m), S, fonts).len(), 1, "{name}: motion {m}, at once");
            }
        }
    }

    // A new bubble rises into its slot from the slot's bottom; a removed
    // row's slot closes, the rows after it moving up; a frame mid-way
    // takes over where the rows show, ending on its snapshot.
    #[test]
    fn a_bubble_rises_and_a_row_closes() {
        let Some(fonts) = fonts() else { return };
        let t0 = Instant::now();
        let ms = |n: u64| Some(t0 + Duration::from_millis(n));
        let mut st = State::default();
        st.now = ms(0);
        record(&parse(&chat(3)), &mut st, fonts);
        st.now = ms(1000);
        record(&parse(&chat(4)), &mut st, fonts);
        st.now = ms(1040);
        let ls = laid(&record(&parse(&chat(4)), &mut st, fonts));
        let opening: Vec<_> = ls.iter().filter(|(_, _, clip)| clip.1 - clip.0 < 1000).collect();
        assert_eq!(opening.len(), 1, "one slot opening: {ls:?}");
        let (from, dy, clip) = *opening[0];
        assert!(clip.1 > clip.0 && from.y0 + dy > clip.0, "the bubble's top below its slot's: rising {from:?} {dy} {clip:?}");

        let all: Vec<usize> = (0..10).collect();
        let mut st = State::default();
        st.now = ms(0);
        record(&parse(&rows_of(&all, 1)), &mut st, fonts);
        st.now = ms(1000);
        record(&parse(&rows_of(&[0, 1, 2, 4, 5, 6, 7, 8, 9], 1)), &mut st, fonts);
        st.now = ms(1040);
        let ls = laid(&record(&parse(&rows_of(&[0, 1, 2, 4, 5, 6, 7, 8, 9], 1)), &mut st, fonts));
        let closing: Vec<_> = ls.iter().filter(|(_, _, clip)| clip.1 - clip.0 < 1000).collect();
        assert!(closing.len() == 1 && ls.len() > 1, "one slot closing, the rows after it moving: {ls:?}");
        let next = parse(&rows_of(&[0, 1, 2, 5, 6, 7, 8, 9], 1));
        let mut layers = Layers::new(W, H, fonts);
        for n in [1080, 1100, 1140, 1200, 1240] {
            st.now = ms(n);
            layers.update(record(&next, &mut st, fonts), S);
            assert!(paint::animating(&st), "{n} ms: moving on from where the rows show");
        }
        st.now = ms(1260);
        layers.update(record(&next, &mut st, fonts), S);
        assert!(layers.screen() == &full(&next, &mut State::default(), fonts) && !paint::animating(&st), "taken over mid-way, it ends on the frame's snapshot");
    }

    type Clip = (f32, f32, f32, f32);

    /// The tops and clips of the clipped text drawn (Op::Marquee), with
    /// the text.
    fn clipped(list: &[Rec]) -> Vec<(f32, Clip, String)> {
        let mut out = Vec::new();
        for r in list {
            match &r.op {
                Op::Marquee { y, clip, text, .. } => out.push((*y, *clip, text.clone())),
                Op::Body(b) => out.extend(clipped(&b.list)),
                _ => {}
            }
        }
        out
    }

    // Text changing in place (37-motion.md §2.11): the clock's minute, the
    // battery's percent, a title's count, a calculator's display, a soft
    // key's label and a letter cycled on a 12-key pad move for MORPH_MS,
    // each step what a full draw shows, painting only around the text.
    // Reduced motion takes as long (a cross-fade), motion off none.
    #[test]
    fn text_changing_in_place_moves_in_its_place() {
        let Some(fonts) = fonts() else { return };
        let screen = (W * H) as f32;
        let calc = |t: &str| {
            json!({"screen": "app/calc", "title": "Calculator", "focus": -1, "soft": ["", "=", "Back"], "status": {"time": "10:00", "battery": 80},
                "body": [{"kind": "text", "style": "display", "text": t}]})
        };
        let typing = |p: &str| {
            json!({"screen": "app/compose", "title": "To Zhang", "focus": 0, "soft": ["Options", "Send", "Back"], "status": {"time": "10:00", "battery": 80, "ime": "abc"},
                "body": [{"id": "n1", "kind": "input", "placeholder": "Message", "value": "Hi ", "preedit": p, "focused": true}]})
        };
        let l = list(1, "10:00");
        for (name, a, b, most) in [
            ("the clock", l.clone(), list(1, "10:01"), 0.01),
            ("the battery", l.clone(), patched(&l, json!({"status": {"battery": 79}})), 0.01),
            ("the title", patched(&l, json!({"title": "Messages (9)"})), patched(&l, json!({"title": "Messages (10)"})), 0.05),
            ("the display", calc("12+3"), calc("12+34"), 0.2),
            ("a soft key", l.clone(), patched(&l, json!({"soft": ["Options", "Call", "Back"]})), 0.02),
            ("a letter cycled", typing("a"), typing("b"), 0.02),
        ] {
            let steps = live(&a, &b, S, fonts);
            assert!((9..=11).contains(&steps.len()), "{name}: {} steps for {} ms at 60 Hz", steps.len(), crate::morph::MORPH_MS);
            for (i, &(_, d)) in steps.iter().enumerate() {
                assert!(d as f32 <= most * screen, "{name}, step {i}: painted {:.2}% of the screen", 100.0 * d as f32 / screen);
            }
            let with = |v: &Value, m: &str| patched(v, json!({"motion": m}));
            assert_eq!(live(&with(&a, "reduced"), &with(&b, "reduced"), S, fonts).len(), steps.len(), "{name}: reduced motion cross-fades");
            assert_eq!(live(&with(&a, "off"), &with(&b, "off"), S, fonts).len(), 1, "{name}: motion off, at once");
        }
    }

    // A clock's minute changing: mid-way the screen is neither end, the
    // digits that change rolling by whole pixels inside the clock's line
    // (on a bar phone's panel, one pixel a unit, too), the colon and the
    // digits that stay where they are; reduced motion cross-fades in place;
    // a snapshot mid-way shows the end and the roll goes on after it; at
    // its end the new frame's snapshot byte for byte; changed again
    // mid-way, the newest at once.
    #[test]
    fn digits_roll_and_give_way() {
        let Some(fonts) = fonts() else { return };
        let snap = |f: &Frame| full(f, &mut State::default(), fonts);
        let t0 = Instant::now();
        let ms = |n: u64| Some(t0 + Duration::from_millis(n));
        let (a, b, c) = (parse(&list(1, "10:00")), parse(&list(1, "10:01")), parse(&list(1, "10:02")));
        let (start, end) = (snap(&a), snap(&b));
        let mut st = State::default();
        let mut at = |n: Option<u64>, f: &Frame| {
            st.now = n.and_then(ms);
            let pm = full(f, &mut st, fonts);
            (pm, st.now.is_some() && paint::animating(&st))
        };
        at(Some(0), &a);
        at(Some(1000), &b);
        let (mid, moving) = at(Some(1060), &b);
        assert!(moving && mid != start && mid != end, "mid-way neither end");
        assert!(at(None, &b).0 == end, "a snapshot mid-way: the end");
        assert!(at(Some(1075), &b).1, "the roll goes on after it");
        let (last, moving) = at(Some(1150), &b);
        assert!(!moving && last == end, "at its end the snapshot, byte for byte");
        at(Some(2000), &b);
        at(Some(3000), &c);
        let (now, moving) = at(Some(3050), &b);
        assert!(!moving && now == end, "changed again mid-way: the newest at once");
        let pushed = parse(&patched(&list(1, "10:02"), json!({"transition": {"kind": "push", "n": 1}})));
        let (now, moving) = at(Some(4000), &pushed);
        assert!(!moving && now == snap(&pushed), "a frame starting a transition: its end, the transition moves it");

        let mut whole = 0.0;
        for (s, reduced) in [(S, true), (S, false), (1.0, false)] {
            let m = if reduced { json!({"motion": "reduced"}) } else { json!({}) };
            let (a, b) = (parse(&patched(&list(1, "10:09"), m.clone())), parse(&patched(&list(1, "10:10"), m)));
            let mut st = State::default();
            st.now = ms(0);
            record_at(&a, &mut st, fonts, s);
            st.now = ms(1000);
            record_at(&b, &mut st, fonts, s);
            st.now = ms(1060);
            let clock: Vec<_> = clipped(&record_at(&b, &mut st, fonts, s)).into_iter().filter(|(_, clip, _)| clip.1 < 10.0).collect();
            let what = format!("scale {s}, reduced {reduced}: {clock:?}");
            let Some(&(_, line, _)) = clock.first() else { panic!("{what}: nothing moves") };
            let top = line.1;
            assert!(clock.iter().all(|(_, clip, _)| (clip.1, clip.3) == (line.1, line.3)) && top == 2.0, "{what}: in the clock's line");
            assert!(clock.iter().all(|(y, ..)| ((y - top) * s).fract() == 0.0), "{what}: by whole pixels");
            let rolled: Vec<&str> = clock.iter().filter(|(y, ..)| *y != top).map(|(_, _, t)| t.as_str()).collect();
            if reduced {
                assert!(rolled.is_empty() && clock.len() == 2, "{what}: the old and the new cross-fade whole");
                whole = line.2 - line.0;
            } else {
                assert!(rolled == ["0", "1", "9", "0"] && clock.len() == 4, "{what}: the minute's two digits roll, the rest stays as it is");
                assert!(clock.iter().all(|(_, clip, _)| clip.2 - clip.0 < whole / 2.0), "{what}: each digit cut to its own column of the {whole}");
            }
        }
    }

    /// Settings rows that are switches: Wi-Fi (focused, with a subtitle)
    /// on or off, Bluetooth on beside a value, airplane mode off, and a
    /// row that says its state in words.
    fn switches(wifi: bool, motion: &str) -> Value {
        json!({"screen": "settings/wireless", "title": "Wireless", "focus": 0, "motion": motion, "soft": ["Options", "Switch", "Back"],
            "status": {"time": "10:00", "battery": 80},
            "body": [
                {"id": "wifi", "kind": "item", "title": "Wi-Fi", "subtitle": "Home", "switch": wifi, "focused": true},
                {"id": "bt", "kind": "item", "title": "Bluetooth", "trailing": "2 devices", "switch": true},
                {"id": "air", "kind": "item", "title": "Airplane mode", "switch": false},
                {"id": "anim", "kind": "item", "title": "Animations", "trailing": "Reduced"}]})
    }

    /// The knobs of the Wi-Fi row's switch (the body's topmost) a frame
    /// drew: centre x, colour.
    fn wifi_knobs(list: &[Rec]) -> Vec<(f32, Rgb)> {
        let r = crate::design::SWITCH_H / 2.0 - crate::design::SWITCH_INSET;
        let mut all = Vec::new();
        for rec in list {
            if let Op::Body(b) = &rec.op {
                for o in &b.list {
                    if let Op::Circle { cx, cy, r: rr, c } = &o.op {
                        if *rr == r {
                            all.push((*cx, *cy, *c));
                        }
                    }
                }
            }
        }
        let top = all.iter().map(|k| k.1).fold(f32::MAX, f32::min);
        all.into_iter().filter(|k| k.1 == top).map(|k| (k.0, k.2)).collect()
    }

    /// As live, on a screen w by h at scale s: each step's damage.
    fn live_on(a: &Value, b: &Value, (w, h, s): (u32, u32, f32), fonts: &'static Fonts) -> Vec<Vec<IRect>> {
        let (fa, fb) = (parse(a), parse(b));
        let draw = |f: &Frame, st: &mut State| {
            let mut cv = Canvas::new(w, h, s, fonts);
            cv.mask_secure = false;
            paint::draw(&mut cv, f, st);
            cv.pm
        };
        let record = |f: &Frame, st: &mut State| {
            let mut cv = Canvas::recording(w, h, s, fonts);
            cv.mask_secure = false;
            paint::draw(&mut cv, f, st);
            cv.take()
        };
        let (mut sd, mut sr) = (State::default(), State::default());
        let mut layers = Layers::new(w, h, fonts);
        let mut now = Instant::now();
        (sd.now, sr.now) = (Some(now), Some(now));
        draw(&fa, &mut sd);
        layers.update(record(&fa, &mut sr), s);
        now += Duration::from_secs(1);
        let mut out = Vec::new();
        loop {
            (sd.now, sr.now) = (Some(now), Some(now));
            let want = draw(&fb, &mut sd);
            let d = layers.update(record(&fb, &mut sr), s).screen.clone();
            assert!(layers.screen() == &want, "{}: step {} is not what a full draw shows", fb.screen, out.len());
            out.push(d);
            if !paint::animating(&sr) || out.len() > 60 {
                break;
            }
            now += crate::pace::period(crate::pace::DEFAULT_HZ);
        }
        out
    }

    // A switch flipped (26-design-system.md §4, 37-motion.md §3): its knob
    // slides and its track's colours blend for SWITCH_MS, each step what a
    // full draw shows, painting nothing outside the switch, on a bar
    // phone's 2.8-inch screen and on the OnePlus 6T's. Reduced motion takes
    // as long (a cross-fade), motion off none.
    #[test]
    fn a_switch_flips_in_its_own_rectangle() {
        use crate::design::{SWITCH_H, SWITCH_MS, SWITCH_W};
        let Some(fonts) = fonts() else { return };
        for (w, h, s) in [(W, H, S), (1080, 2340, 4.5)] {
            let snap = |v: &Value| {
                let mut cv = Canvas::new(w, h, s, fonts);
                cv.mask_secure = false;
                paint::draw(&mut cv, &parse(v), &mut State::default());
                cv.pm
            };
            for motion in ["", "reduced", "off"] {
                let what = format!("{w}x{h} at scale {s}, motion {motion:?}");
                let (a, b) = (switches(false, motion), switches(true, motion));
                let (pa, pb) = (snap(&a), snap(&b));
                let mut changed: Option<(u32, u32, u32, u32)> = None;
                for (i, (p, q)) in pa.pixels().iter().zip(pb.pixels()).enumerate() {
                    if p != q {
                        let (x, y) = (i as u32 % w, i as u32 / w);
                        changed = Some(changed.map_or((x, y, x, y), |(x0, y0, x1, y1)| (x0.min(x), y0.min(y), x1.max(x), y1.max(y))));
                    }
                }
                let (x0, y0, x1, y1) = changed.unwrap_or_else(|| panic!("{what}: flipping changes nothing"));
                let (bw, bh) = ((x1 - x0 + 1) as f32 / s, (y1 - y0 + 1) as f32 / s);
                assert!((bw - SWITCH_W).abs() <= 1.0 && (bh - SWITCH_H).abs() <= 1.0, "{what}: only the switch changes, {bw}x{bh}");
                assert!(x1 as f32 >= w as f32 - 12.0 * s, "{what}: at the row's end, {x1}");
                let switch = IRect::new(x0 as i32, y0 as i32, x1 as i32 + 1, y1 as i32 + 1).grow(2);
                let steps = live_on(&a, &b, (w, h, s), fonts);
                let want = if motion == "off" { 1..=1 } else { 8..=10 };
                assert!(want.contains(&steps.len()), "{what}: {} steps for {SWITCH_MS} ms at 60 Hz", steps.len());
                for (i, d) in steps.iter().enumerate() {
                    let inside = |r: &IRect| r.x0 >= switch.x0 && r.y0 >= switch.y0 && r.x1 <= switch.x1 && r.y1 <= switch.y1;
                    assert!(d.iter().all(inside), "{what}, step {i}: painted {d:?} outside the switch {switch:?}");
                }
                assert!(steps.iter().flatten().count() > 0, "{what}: painted nothing");
            }
        }
    }

    // A switch's knob flipped on: mid-way the screen is neither end, a
    // snapshot mid-way shows the end and the slide goes on after it, at
    // its end the new frame's snapshot byte for byte. The knob moves on
    // each step, less at the end than at the start (eased out), never past
    // the end; flipped back mid-way it turns from where it is. With
    // reduced motion it stays at the ends, fading from one to the other.
    #[test]
    fn a_switchs_knob_slides_and_turns_back() {
        use crate::design::{pal, switch_colors, SWITCH_H, SWITCH_W};
        let Some(fonts) = fonts() else { return };
        let snap = |v: &Value| full(&parse(v), &mut State::default(), fonts);
        let t0 = Instant::now();
        let ms = |n: u64| Some(t0 + Duration::from_millis(n));
        let (off, on) = (switches(false, ""), switches(true, ""));
        let (start, end) = (snap(&off), snap(&on));
        let mut st = State::default();
        let mut at = |n: Option<u64>, v: &Value| {
            st.now = n.and_then(ms);
            let pm = full(&parse(v), &mut st, fonts);
            (pm, st.now.is_some() && paint::animating(&st))
        };
        at(Some(0), &off);
        at(Some(1000), &on);
        let (mid, moving) = at(Some(1060), &on);
        assert!(moving && mid != start && mid != end, "mid-way neither end");
        assert!(at(None, &on).0 == end, "a snapshot mid-way: the end");
        assert!(at(Some(1075), &on).1, "the slide goes on after it");
        let (last, moving) = at(Some(1120), &on);
        assert!(!moving && last == end, "at its end the snapshot, byte for byte");

        let knob = |st: &mut State, n: u64, v: &Value| {
            st.now = ms(n);
            wifi_knobs(&record(&parse(v), st, fonts))
        };
        let (k0, k1) = (wifi_knobs(&record(&parse(&off), &mut State::default(), fonts)), wifi_knobs(&record(&parse(&on), &mut State::default(), fonts)));
        let ((x0, c0), (x1, c1)) = (k0[0], k1[0]);
        assert!(k0.len() == 1 && k1.len() == 1 && (x1 - x0 - (SWITCH_W - SWITCH_H)).abs() < 1e-3, "off at the left, on at the right: {k0:?} {k1:?}");
        assert!(c0 == switch_colors(&pal(), false).2 && c1 == switch_colors(&pal(), true).2, "the knob's colours: {c0:?} {c1:?}");
        let mut st = State::default();
        knob(&mut st, 0, &off);
        let xs: Vec<f32> = (1000..=1130).step_by(10).map(|n| knob(&mut st, n, &on)).inspect(|k| assert_eq!(k.len(), 1)).map(|k| k[0].0).collect();
        assert!(xs[0] == x0 && xs[12] == x1 && xs[13] == x1, "from the left to the right in SWITCH_MS: {xs:?}");
        assert!(xs[..13].windows(2).all(|p| p[1] > p[0]), "moving on each step: {xs:?}");
        assert!(xs[1] - xs[0] > xs[11] - xs[10], "eased out: {xs:?}");
        knob(&mut st, 2000, &on);
        knob(&mut st, 3000, &off);
        let part = knob(&mut st, 3040, &off)[0].0;
        assert!(part > x0 && part < x1, "flipped off, part of the way: {part}");
        assert_eq!(knob(&mut st, 3040, &on)[0].0, part, "flipped back: from where it is");
        let mut was = part;
        for n in (3050..=3170).step_by(10) {
            let x = knob(&mut st, n, &on)[0].0;
            assert!(x >= was && x <= x1, "back on without passing the end: {x} after {was} at {n} ms");
            was = x;
        }
        assert_eq!(was, x1);

        let (off, on) = (switches(false, "reduced"), switches(true, "reduced"));
        let mut st = State::default();
        knob(&mut st, 0, &off);
        assert_eq!(knob(&mut st, 1000, &on), vec![(x0, c0)], "reduced: at first as it was");
        let k = knob(&mut st, 1060, &on);
        assert!(k.len() == 2 && k[0].0 == x0 && k[1].0 == x1 && k[0].1 != c0 && k[1].1 != c1, "reduced: a knob at each end, fading: {k:?}");
        assert_eq!(knob(&mut st, 1120, &on), vec![(x1, c1)], "reduced: at its end, one knob");
    }

    /// The live display going from frame a (settled) to b at 1 s, OK held
    /// down then for held ms if some (paint::press, as the renderer's loop
    /// is told), on a screen w by h at scale s until it settles, each step
    /// checked against a full draw at the same moment: each step's damage,
    /// and the display lists (a's first).
    fn stepped(a: &Value, b: &Value, held: Option<u64>, (w, h, s): (u32, u32, f32), fonts: &'static Fonts) -> (Vec<Vec<IRect>>, Vec<Vec<Rec>>) {
        let (fa, fb) = (parse(a), parse(b));
        let draw = |f: &Frame, st: &mut State| {
            let mut cv = Canvas::new(w, h, s, fonts);
            cv.mask_secure = false;
            paint::draw(&mut cv, f, st);
            cv.pm
        };
        let record = |f: &Frame, st: &mut State| {
            let mut cv = Canvas::recording(w, h, s, fonts);
            cv.mask_secure = false;
            paint::draw(&mut cv, f, st);
            cv.take()
        };
        let (mut sd, mut sr) = (State::default(), State::default());
        let mut layers = Layers::new(w, h, fonts);
        let t0 = Instant::now();
        (sd.now, sr.now) = (Some(t0), Some(t0));
        draw(&fa, &mut sd);
        let first = record(&fa, &mut sr);
        layers.update(first.clone(), s);
        let (mut damage, mut lists) = (Vec::new(), vec![first]);
        let mut now = t0 + Duration::from_secs(1);
        let up = held.map(|ms| now + Duration::from_millis(ms));
        if held.is_some() {
            let due = (paint::press(&mut sd, &fa, true), paint::press(&mut sr, &fa, true));
            assert_eq!(due, (true, true), "{}: OK down, a frame due", fa.screen);
        }
        let mut down = held.is_some();
        loop {
            if up.is_some_and(|at| down && now >= at) {
                let due = (paint::press(&mut sd, &fb, false), paint::press(&mut sr, &fb, false));
                assert_eq!(due, (true, true), "{}: OK up, a frame due", fb.screen);
                down = false;
            }
            (sd.now, sr.now) = (Some(now), Some(now));
            let want = draw(&fb, &mut sd);
            let list = record(&fb, &mut sr);
            damage.push(layers.update(list.clone(), s).screen.clone());
            lists.push(list);
            assert!(layers.screen() == &want, "{}: step {} is not what a full draw shows", fb.screen, damage.len() - 1);
            if (!down && !paint::animating(&sr)) || damage.len() > 60 {
                break;
            }
            now += crate::pace::period(crate::pace::DEFAULT_HZ);
        }
        (damage, lists)
    }

    /// The hashes of a display list's ops, the body's rows' too.
    fn hashes(list: &[Rec]) -> Vec<u64> {
        let mut out = Vec::new();
        for r in list {
            out.push(r.hash);
            if let Op::Body(b) = &r.op {
                out.extend(b.list.iter().map(|o| o.hash));
            }
        }
        out
    }

    // On Appearance's spring (37-motion.md §4) a switch flipped goes past
    // its end and back in SWITCH_MS × SPRING_STRETCH: each step what a full
    // draw shows, painting nothing outside the switch, on a bar phone's
    // screen and the 6T's; its knob, in the end's colour, past the end by
    // less than SWITCH_INSET (inside the track), then at rest at the end.
    // Before, it stopped at the end.
    #[test]
    fn a_springy_switch_overshoots_in_its_own_rectangle() {
        use crate::design::SWITCH_INSET;
        let Some(fonts) = fonts() else { return };
        let sprung = |on: bool| patched(&switches(on, ""), json!({"appearance": {"spring": true}}));
        let (off, on) = (sprung(false), sprung(true));
        for (w, h, s) in [(W, H, S), (1080, 2340, 4.5)] {
            let snap = |v: &Value| {
                let mut cv = Canvas::new(w, h, s, fonts);
                cv.mask_secure = false;
                paint::draw(&mut cv, &parse(v), &mut State::default());
                cv.pm
            };
            let (x0, y0, x1, y1) = differ_box(&snap(&off), &snap(&on)).expect("flipping changes the switch");
            let switch = IRect::new(x0 as i32, y0 as i32, x1 as i32 + 1, y1 as i32 + 1).grow(2);
            let (steps, _) = stepped(&off, &on, None, (w, h, s), fonts);
            assert!((11..=13).contains(&steps.len()), "{w}x{h}: {} steps for 180 ms at 60 Hz", steps.len());
            for (i, d) in steps.iter().enumerate() {
                let inside = |r: &IRect| r.x0 >= switch.x0 && r.y0 >= switch.y0 && r.x1 <= switch.x1 && r.y1 <= switch.y1;
                assert!(d.iter().all(inside), "{w}x{h}, step {i}: painted {d:?} outside the switch {switch:?}");
            }
        }
        let knob = |v: &Value| wifi_knobs(&record(&parse(v), &mut State::default(), fonts))[0];
        let ((left, _), (right, c1)) = (knob(&off), knob(&on));
        let t0 = Instant::now();
        let mut st = State::default();
        st.now = Some(t0);
        record(&parse(&off), &mut st, fonts);
        let ks: Vec<(f32, Rgb)> = (1000..=1180)
            .step_by(10)
            .map(|n| {
                st.now = Some(t0 + Duration::from_millis(n));
                let k = wifi_knobs(&record(&parse(&on), &mut st, fonts));
                assert_eq!(k.len(), 1, "at {n} ms: {k:?}");
                k[0]
            })
            .collect();
        let top = ks.iter().map(|k| k.0).fold(left, f32::max);
        assert!(ks[0].0 == left && top > right + 0.5 && top < right + SWITCH_INSET, "past the right end, inside the track: {ks:?}");
        assert!(ks.iter().all(|k| k.0 < right || k.1 == c1), "past the end in the end's colour: {ks:?}");
        assert!(ks[18] == (right, c1) && !paint::animating(&st), "at rest at the end: {ks:?}");
    }

    // OK held on the focused row with Appearance's springs (37-motion.md
    // §4), on a bar phone's screen and the 6T's: each step of the row
    // shrinking and of its spring back is what a full draw shows, painting
    // nothing but around that row (with its text's margins); held still
    // after the spring, nothing is painted; at rest again, the display
    // list is the one before. Before, nothing moved.
    #[test]
    fn a_pressed_row_squashes_around_itself() {
        let Some(fonts) = fonts() else { return };
        let f = patched(&switches(false, ""), json!({"appearance": {"spring": true}}));
        for (w, h, s) in [(W, H, S), (1080, 2340, 4.5)] {
            let what = format!("{w}x{h} at scale {s}");
            let mut st = State::default();
            paint::draw(&mut Canvas::new(w, h, s, fonts), &parse(&f), &mut st);
            let l = paint::take_layout(&mut st).unwrap();
            let num = |v: &Value| v.as_f64().unwrap() as f32;
            let (x, rw) = (num(&l["left"]) - 2.0, num(&l["width"]) + 4.0);
            let (y, rh) = (num(&l["top"]) + num(&l["nodes"][0]["y"]) - num(&l["offset"]), num(&l["nodes"][0]["h"]));
            // Op::Text's box: half its size round it.
            let pad = 7.0;
            let row = IRect::around((x - pad) * s, (y - pad) * s, (x + rw + pad) * s, (y + rh + pad) * s).grow(2);
            let (steps, lists) = stepped(&f, &f, Some(300), (w, h, s), fonts);
            assert!((24..=32).contains(&steps.len()), "{what}: {} steps", steps.len());
            for (i, d) in steps.iter().enumerate() {
                let inside = |r: &IRect| r.x0 >= row.x0 && r.y0 >= row.y0 && r.x1 <= row.x1 && r.y1 <= row.y1;
                assert!(d.iter().all(inside), "{what}, step {i}: painted {d:?} outside the row {row:?}");
            }
            assert!(!steps[1].is_empty() && !steps[20].is_empty(), "{what}: pressed and let go, painted");
            assert!(steps[11..18].iter().all(Vec::is_empty), "{what}: held still, nothing painted: {steps:?}");
            assert!(hashes(&lists[0]) == hashes(lists.last().unwrap()), "{what}: at rest, as before");
        }
    }

    // OK held on a focused switch row and let go, and the switch flipped,
    // on Appearance's springs (37-motion.md §4): every step composed on the
    // GPU is Layers::composed and within gpu::LEVELS of the CPU path's
    // screen; painted by the GPU from the display list (L2), every layer of
    // every step is the CPU's. Before, neither moved.
    #[test]
    fn the_gpu_draws_a_press_and_a_springy_switch() {
        let Some(fonts) = fonts() else { return };
        let sprung = |on: bool| patched(&switches(on, ""), json!({"appearance": {"spring": true}}));
        let mut lists = stepped(&sprung(false), &sprung(true), None, (W, H, S), fonts).1;
        lists.extend(stepped(&sprung(true), &sprung(true), Some(100), (W, H, S), fonts).1);
        let Some(mut g) = gpu() else { return };
        let (mut soft, mut split) = (Layers::new(W, H, fonts), Layers::split(W, H, fonts));
        for (i, list) in lists.iter().enumerate() {
            soft.update(list.clone(), S);
            split.update(list.clone(), S);
            g.compose(&mut split).unwrap();
            let got = g.read(crate::gpu::Pic::Screen(g.front()));
            assert!(got == split.composed().unwrap().data(), "step {i}: the GPU's screen is not Layers::composed");
            let (n, m) = differ(&got, soft.screen().data());
            assert!(m <= crate::gpu::LEVELS && n * 1000 < (W * H) as usize, "step {i}: {n} pixels differ by up to {m} levels");
        }
        drop(g);
        let Some(mut g) = gpu() else { return };
        let (mut soft, mut cpu, mut ras) = (Layers::new(W, H, fonts), Layers::split(W, H, fonts), Layers::raster(W, H, fonts));
        for (i, list) in lists.iter().enumerate() {
            soft.update(list.clone(), S);
            cpu.update(list.clone(), S);
            ras.update(list.clone(), S);
            g.compose(&mut ras).unwrap();
            rastered_as_cpu(&mut g, &cpu, &ras, &soft, &format!("step {i}"));
        }
    }

    // Pictures, icons and glyph outlines kept between frames draw the
    // same pixels as decoding them each time (snapshots stay the same).
    #[test]
    fn kept_pictures_and_glyphs_draw_the_same() {
        let Some(fonts) = fonts() else { return };
        let ic = icon();
        // CJK titles: Noto CJK's outlines are CFF.
        let pic = json!({"screen": "app/photo", "title": "\u{7167}\u{7247}", "focus": 0, "status": {"time": "10:00"},
            "body": [{"kind": "image", "label": "\u{508d}\u{665a}", "image": picture(), "focused": true}]});
        for v in [grid(4, &ic), pic, list(2, "10:00")] {
            let f = parse(&v);
            let draw = |keep: bool| {
                crate::canvas::CACHING.store(keep, std::sync::atomic::Ordering::Relaxed);
                let pm = full(&f, &mut State::default(), fonts);
                crate::canvas::CACHING.store(true, std::sync::atomic::Ordering::Relaxed);
                pm
            };
            let fresh = draw(false);
            assert!(draw(true) == fresh, "{}: first draw with the caches", f.screen);
            assert!(draw(true) == fresh, "{}: from the caches", f.screen);
        }
    }

    // The language changed at run time, the text the same (a name, a
    // word written alike in both): the live display paints the new
    // language's forms, as a full draw does, and back again.
    #[test]
    fn a_language_switch_repaints_the_same_text() {
        let Some(fonts) = fonts() else { return };
        let hans = json!({"screen": "app/list", "title": "\u{9aa8}\u{79d1}", "focus": 0, "status": {"time": "10:00"}, "lang": "zh-Hans",
            "body": [{"kind": "item", "title": "\u{9aa8}\u{79d1} \u{76f4}\u{64ad}", "focused": true}, {"kind": "item", "title": "\u{9ad4}\u{80b2}"}]});
        let hant = patched(&hans, json!({"lang": "zh-Hant"}));
        assert!(full(&parse(&hans), &mut State::default(), fonts) != full(&parse(&hant), &mut State::default(), fonts));
        for (a, b) in [(&hans, &hant), (&hant, &hans)] {
            let steps = live(a, b, S, fonts);
            assert!(steps.iter().any(|&(_, damage)| damage > 0), "{}: nothing painted", b["lang"]);
        }
    }

    // A touch on the panel, where the frame is recorded for the layers (on
    // the CPU path and the GPU's alike), hits what it hits on the frame
    // drawn whole, as the headless renderer of the selftest's touch steps
    // draws it: each frame of the pairs, every 8 logical pixels.
    #[test]
    fn a_touch_hits_the_same_on_the_live_display() {
        let Some(fonts) = fonts() else { return };
        for (name, a, b, _) in pairs() {
            for f in [parse(&a), parse(&b)] {
                let (mut sd, mut sr) = (State::default(), State::default());
                full(&f, &mut sd, fonts);
                record(&f, &mut sr, fonts);
                for y in (0..(H as f32 / S) as u32).step_by(8) {
                    for x in (0..(W as f32 / S) as u32).step_by(8) {
                        let (x, y) = (x as f32, y as f32);
                        assert_eq!(paint::hit(&sr, x, y), paint::hit(&sd, x, y), "{name}, {}: at ({x}, {y})", f.screen);
                    }
                }
            }
        }
    }

    fn gpu() -> Option<crate::gpu::Gpu> {
        match crate::gpu::Gpu::headless(W, H) {
            Ok(g) => Some(g),
            Err(e) => {
                eprintln!("no GPU ({e}): skipped");
                None
            }
        }
    }

    /// How many pixels of two RGBA pictures differ, and by how many levels
    /// at most in a channel.
    fn differ(a: &[u8], b: &[u8]) -> (usize, u8) {
        a.as_chunks::<4>().0.iter().zip(b.as_chunks::<4>().0).fold((0, 0), |(n, m), (p, q)| {
            let d = p.iter().zip(q).map(|(x, y)| x.abs_diff(*y)).max().unwrap_or(0);
            (n + (d > 0) as usize, m.max(d))
        })
    }

    // The GPU path (gpu.rs, on llvmpipe here) on the pairs of frames: what
    // it composes is exactly what Layers::composed sums on the CPU, and
    // within gpu::LEVELS of the CPU path's screen; apart from the dialog's
    // scrim (translucent over most of the screen), the pixels that differ
    // are a few edges.
    #[test]
    fn the_gpu_composes_the_cpu_screen() {
        let Some(fonts) = fonts() else { return };
        let Some(mut g) = gpu() else { return };
        for (name, a, b, _) in pairs() {
            let (mut soft, mut split) = (Layers::new(W, H, fonts), Layers::split(W, H, fonts));
            let (mut s1, mut s2) = (State::default(), State::default());
            for f in [parse(&a), parse(&b)] {
                soft.update(record(&f, &mut s1, fonts), S);
                split.update(record(&f, &mut s2, fonts), S);
                g.compose(&mut split).unwrap();
                let got = g.read(crate::gpu::Pic::Screen(g.front()));
                assert!(got == split.composed().unwrap().data(), "{name}: the GPU's screen is not Layers::composed");
                let (n, m) = differ(&got, soft.screen().data());
                assert!(m <= crate::gpu::LEVELS, "{name}: {n} pixels differ by up to {m} levels");
                assert!(name.starts_with("dialog") || n * 1000 < (W * H) as usize, "{name}: {n} pixels differ");
            }
        }
    }

    /// A video player's page as the Shell sends one: the picture (surface
    /// id's frame seq, of src pixels) focused, a call's small picture (pip)
    /// over it, a progress bar under it.
    fn video_page(id: &str, src: (u32, u32), pip: Option<(&str, (u32, u32))>, seq: u32) -> Value {
        let mut media = json!({"kind": "media", "label": "Clip", "focused": true, "image": {"w": src.0, "h": src.1, "surface": id, "seq": seq}});
        if let Some((p, (w, h))) = pip {
            media["pip"] = json!({"w": w, "h": h, "surface": p, "seq": seq});
        }
        json!({"screen": "app/video", "title": "Video", "focus": 0, "body": [media, {"kind": "progress", "fraction": 0.25, "text": "0:03", "trailing": "0:15"}],
            "soft": ["Options", "Pause", "Back"], "status": {"time": "10:00", "battery": 80}})
    }

    /// Frame seq of a video of src pixels: smooth, a colour each frame.
    fn film(src: (u32, u32), seq: u32) -> Vec<u8> {
        let (w, h) = src;
        (0..w * h).flat_map(|i| [(i % w * 255 / w) as u8, (i / w * 255 / h) as u8, (seq * 40) as u8]).collect()
    }

    /// As record, the videos recorded for the GPU's composition.
    fn record_videos(f: &Frame, st: &mut State, fonts: &'static Fonts, s: f32) -> Vec<Rec> {
        let mut cv = Canvas::recording(W, H, s, fonts);
        cv.mask_secure = false;
        cv.videos = true;
        paint::draw(&mut cv, f, st);
        cv.take()
    }

    // A video on the GPU path is a picture of its own, composed under the
    // body's bands (they have a hole there): what is drawn over it (the
    // call's small picture and its frame, the focus bar) shows over it, the
    // screen is the CPU path's but for the scaling of the frames, and a new
    // frame paints nothing on the CPU and uploads only the frames. Recorded
    // so for the CPU path, a video draws exactly as a picture.
    #[test]
    fn a_video_is_composed_under_the_body() {
        let Some(fonts) = fonts() else { return };
        let Some(mut g) = gpu() else { return };
        let (big, small) = ((160, 90), (64, 48));
        let (main, pip) = (crate::surfaces::Fake::new("v-main", big.0, big.1), crate::surfaces::Fake::new("v-pip", small.0, small.1));
        let (mut soft, mut soft_videos, mut split) = (Layers::new(W, H, fonts), Layers::new(W, H, fonts), Layers::split(W, H, fonts));
        let (mut s1, mut s2, mut s3) = (State::default(), State::default(), State::default());
        let held = |g: &crate::gpu::Gpu| (g.held().iter().find(|(w, _)| *w == "videos").map_or(0, |(_, b)| *b), g.held().iter().map(|(_, b)| b).sum::<usize>());
        for seq in 1..4 {
            main.publish(seq, &film(big, seq));
            pip.publish(seq, &film(small, seq + 3));
            let f = parse(&video_page("v-main", big, Some(("v-pip", small)), seq));
            soft.update(record(&f, &mut s1, fonts), S);
            soft_videos.update(record_videos(&f, &mut s2, fonts, S), S);
            assert!(soft_videos.screen() == soft.screen(), "frame {seq}: a video recorded for the CPU path is not its picture");
            split.update(record_videos(&f, &mut s3, fonts, S), S);
            let rects: Vec<IRect> = split.videos().iter().map(|v| v.rect).collect();
            assert_eq!(rects.len(), 2, "frame {seq}: videos lifted");
            if seq > 1 {
                assert_eq!((split.band_painted, split.last.page.len()), (0, 0), "frame {seq}: the CPU painted for a new frame");
                assert!(split.last.screen.iter().all(|r| rects.iter().any(|v| r.intersect(v) == *r) || rects.iter().any(|v| v.intersect(r) == *v)), "frame {seq}: damage {:?} off the videos {rects:?}", split.last.screen);
            }
            g.compose(&mut split).unwrap();
            if seq > 1 {
                assert_eq!(g.uploaded, (big.0 * big.1 + small.0 * small.1) as usize, "frame {seq}: uploaded");
            }
            assert_eq!(held(&g), ((big.0 * big.1 + small.0 * small.1) as usize * 4, g.mem.bytes()), "frame {seq}: the videos' textures counted");
            let got = g.read(crate::gpu::Pic::Screen(g.front()));
            let want = split.composed().unwrap();
            let (cpu, w) = (soft.screen().data(), W as usize);
            let mut worst = (0u8, 0u8);
            for (i, ((p, q), c)) in got.as_chunks::<4>().0.iter().zip(want.data().as_chunks::<4>().0).zip(cpu.as_chunks::<4>().0).enumerate() {
                let (x, y) = ((i % w) as i32, (i / w) as i32);
                let d = |a: &[u8], b: &[u8]| a.iter().zip(b).map(|(x, y)| x.abs_diff(*y)).max().unwrap_or(0);
                if rects.iter().any(|r| r.contains(x, y)) {
                    worst = (worst.0.max(d(p, q)), worst.1.max(d(p, c)));
                } else {
                    assert!(p == q && d(p, c) <= crate::gpu::LEVELS, "frame {seq}: ({x}, {y}) off the videos is {p:?}, composed {q:?}, the CPU's {c:?}");
                }
            }
            assert!(worst.0 <= FILM_LEVELS && worst.1 <= FILM_LEVELS, "frame {seq}: in the videos {worst:?} levels from Layers::composed and the CPU's");
        }
        // Without its surface a video is painted as a picture (here, none).
        let f = parse(&video_page("v-none", big, None, 1));
        split.update(record_videos(&f, &mut s3, fonts, S), S);
        soft.update(record(&f, &mut s1, fonts), S);
        assert!(split.videos().is_empty(), "a video without its surface lifted");
        g.compose(&mut split).unwrap();
        assert_eq!(held(&g), (0, g.mem.bytes()), "the videos' textures outlived them");
        assert!(differ(&g.read(crate::gpu::Pic::Screen(g.front())), soft.screen().data()).1 <= crate::gpu::LEVELS, "no surface: not the CPU's screen");
    }

    // An image node's picture in shared memory (an app's picture a page
    // shows alone, kept at the panel pixels of its place: bar-t9's body is
    // 456 wide) is a still where the GPU composes videos too: recorded as a
    // picture of its own pixels laid 1:1 into its place, never lifted, and
    // on the screen exactly the surface's pixels there, each its own; the
    // GPU path, which rasters the same patch (canvas::image_patch from
    // raster.rs), shows the CPU's screen.
    #[test]
    fn a_picture_in_shared_memory_is_painted_as_a_picture() {
        let Some(fonts) = fonts() else { return };
        let src = (456, 342);
        let (w, h) = (src.0 as usize, src.1 as usize);
        // No two neighbours alike: a picture moved or scaled by any part of
        // a pixel is not these pixels.
        let pix: Vec<u8> = (0..(w * h) as u32).flat_map(|i| i.wrapping_mul(2_654_435_761).to_le_bytes()[..3].to_vec()).collect();
        let still = crate::surfaces::Fake::new("picture:a/p", src.0, src.1);
        still.publish(1, &pix);
        let mut page = video_page("picture:a/p", src, None, 1);
        page["body"][0]["kind"] = json!("image");
        // Unfocused: a focused picture is underlined over its last rows.
        page["body"][0]["focused"] = json!(false);
        page["focus"] = json!(-1);
        let f = parse(&page);
        let list = record_videos(&f, &mut State::default(), fonts, S);
        let body = list.iter().find_map(|r| if let Op::Body(b) = &r.op { Some(&b.list[..]) } else { None }).expect("no body recorded");
        let placed: Vec<_> = body.iter().filter_map(|r| if let Op::Image { src, x, y, w, h, .. } = &r.op { Some((src.clone(), x * S, y * S, w * S, h * S)) } else { None }).collect();
        let [(pm, px, py, pw, ph)] = &placed[..] else { panic!("{} pictures recorded", placed.len()) };
        assert_eq!((pm.width(), pm.height(), *pw, *ph), (src.0, src.1, src.0 as f32, src.1 as f32), "the picture's pixels and its place on the panel");
        assert!(px.fract() == 0.0 && py.fract() == 0.0, "the place at ({px}, {py}) is not on whole pixels");
        assert!(!body.iter().any(|r| matches!(r.op, Op::Video { .. })), "the still recorded as a video");
        let mut soft = Layers::new(W, H, fonts);
        soft.update(list.clone(), S);
        let (sx, sy, cpu) = (*px as usize, *py as usize, soft.screen().data());
        for (y, x) in (0..h).flat_map(|y| (0..w).map(move |x| (y, x))) {
            let (on, at) = (4 * ((sy + y) * W as usize + sx + x), 3 * (y * w + x));
            assert_eq!(cpu[on..on + 3], pix[at..at + 3], "({x}, {y}) of the picture on the CPU's screen");
        }
        let mut split = Layers::split(W, H, fonts);
        split.update(list, S);
        assert!(split.videos().is_empty(), "the still lifted as a video");
        let Some(mut g) = gpu() else { return };
        g.compose(&mut split).unwrap();
        let got = g.read(crate::gpu::Pic::Screen(g.front()));
        let (n, m) = differ(&got, soft.screen().data());
        assert!(m <= crate::gpu::LEVELS, "the GPU's screen: {n} pixels differ from the CPU's by up to {m} levels");
    }

    // A video whose frames come as dmabufs (the kernel's udmabuf over the
    // shared memory laid out for import, 23-renderer-protocol.md §4.3) is
    // composed from its two slots imported once: nothing of it is uploaded,
    // its frames hold none of the GPU's texture memory, and every screen is
    // exactly the one composed from the same frames uploaded, within the
    // filter's levels of Layers::composed (the newest slot shown, not the
    // other). Where the driver refuses the import the frames are uploaded,
    // the same screens; the video gone, its imports go. One GPU at a time:
    // a GPU's context is made current where it is made.
    #[test]
    fn a_video_imported_as_dmabufs_is_composed_without_uploading() {
        use crate::surfaces::{Fake, Kind};
        let Some(fonts) = fonts() else { return };
        let (big, small) = ((160, 90), (64, 48));
        let pixels = (big.0 * big.1 + small.0 * small.1) as usize;
        let held = |g: &crate::gpu::Gpu| g.held().iter().find(|(w, _)| *w == "videos").map_or(0, |(_, b)| *b);
        let mut screens: Vec<Vec<Vec<u8>>> = Vec::new();
        for (way, kind, refuse, up) in [("imported", Kind::Udmabufs, false, 0), ("uploaded", Kind::Xbgr, false, pixels), ("the import refused", Kind::Udmabufs, true, pixels)] {
            let Some(mut g) = gpu() else { return };
            if !g.imports() {
                eprintln!("no dmabuf import (EGL_EXT_image_dma_buf_import, GL_OES_EGL_image): skipped");
                return;
            }
            g.refuse_import = refuse;
            let (main, pip) = (format!("d-main-{}", screens.len()), format!("d-pip-{}", screens.len()));
            let (Some(fm), Some(fp)) = (Fake::of(&main, big.0, big.1, kind), Fake::of(&pip, small.0, small.1, kind)) else {
                eprintln!("no /dev/udmabuf to open: skipped");
                return;
            };
            let (mut layers, mut st, mut shots) = (Layers::split(W, H, fonts), State::default(), Vec::new());
            for seq in 1..5 {
                fm.publish(seq, &film(big, seq));
                fp.publish(seq, &film(small, seq + 3));
                layers.update(record_videos(&parse(&video_page(&main, big, Some((&pip, small)), seq)), &mut st, fonts, S), S);
                assert_eq!(layers.videos().len(), 2, "{way}, frame {seq}: videos lifted");
                g.compose(&mut layers).unwrap();
                if seq > 1 {
                    assert_eq!(g.uploaded, up, "{way}, frame {seq}: pixels uploaded");
                }
                assert_eq!(held(&g), up * 4, "{way}, frame {seq}: the videos' texture memory");
                let got = g.read(crate::gpu::Pic::Screen(g.front()));
                let want = layers.composed().unwrap();
                let rects: Vec<IRect> = layers.videos().iter().map(|v| v.rect).collect();
                for (i, (p, q)) in got.as_chunks::<4>().0.iter().zip(want.data().as_chunks::<4>().0).enumerate() {
                    let (x, y) = ((i % W as usize) as i32, (i / W as usize) as i32);
                    let d = p.iter().zip(q).map(|(a, b)| a.abs_diff(*b)).max().unwrap_or(0);
                    let most = if rects.iter().any(|r| r.contains(x, y)) { FILM_LEVELS } else { 0 };
                    assert!(d <= most, "{way}, frame {seq}: ({x}, {y}) is {p:?}, Layers::composed {q:?}");
                }
                shots.push(got);
            }
            layers.update(record_videos(&parse(&video_page("d-none", big, None, 9)), &mut st, fonts, S), S);
            g.compose(&mut layers).unwrap();
            assert!(layers.videos().is_empty() && held(&g) == 0, "{way}: the videos' textures outlived them");
            assert_eq!(g.films(), 0, "{way}: the video's frames outlived it");
            screens.push(shots);
        }
        for (seq, ((imported, uploaded), refused)) in screens[0].iter().zip(&screens[1]).zip(&screens[2]).enumerate() {
            assert_eq!(differ(imported, uploaded), (0, 0), "frame {}: pixels of the imported video's screen differing from the uploaded one's, and by how many levels", seq + 1);
            assert!(refused == uploaded, "frame {}: the import refused, not the uploaded screen", seq + 1);
        }
    }

    /// A web page whose frame seq is handed over in its buffer buf (0: in
    /// its surface), as video_page's picture.
    fn web_page(id: &str, src: (u32, u32), seq: u32, buf: u32) -> Value {
        let mut page = video_page(id, src, None, seq);
        page["body"][0]["image"]["buf"] = json!(buf);
        page
    }

    // A web page whose frames are handed over in the buffers its web
    // process drew them into (feature "handover", 23-renderer-protocol.md
    // §4.4: the kernel's udmabuf here, XR24, rows padded, buffers taller
    // than the frame) is composed from each buffer imported once: nothing
    // of it is uploaded, its frames hold none of the GPU's texture memory,
    // and every screen is exactly the one composed from the same frames in
    // its surface (uploaded), within the filter's levels of
    // Layers::composed. Where the driver refuses the import, the frames
    // are copied out of the buffers and uploaded: the same screens. A
    // buffer the Shell lets go of is no longer imported; the page gone,
    // nothing is. One GPU at a time.
    #[test]
    fn a_web_page_handed_over_in_its_buffers_is_composed_without_uploading() {
        use crate::surfaces::{Fake, FakeBuffer};
        let Some(fonts) = fonts() else { return };
        let src = (160, 90);
        let pixels = (src.0 * src.1) as usize;
        let held = |g: &crate::gpu::Gpu| g.held().iter().find(|(w, _)| *w == "videos").map_or(0, |(_, b)| *b);
        let mut screens: Vec<Vec<Vec<u8>>> = Vec::new();
        for (way, handed, refuse, up) in [("imported", true, false, 0), ("in its surface", false, false, pixels), ("the import refused", true, true, pixels)] {
            let Some(mut g) = gpu() else { return };
            if !g.imports() {
                eprintln!("no dmabuf import (EGL_EXT_image_dma_buf_import, GL_OES_EGL_image): skipped");
                return;
            }
            g.refuse_import = refuse;
            let id = format!("web:h-{}", screens.len());
            let surface = Fake::new(&id, src.0, src.1);
            let Some(bufs) = (1..=3).map(|n| FakeBuffer::of(&id, n, src.0, src.1)).collect::<Option<Vec<_>>>() else {
                eprintln!("no /dev/udmabuf to open: skipped");
                return;
            };
            let (mut layers, mut st, mut shots) = (Layers::split(W, H, fonts), State::default(), Vec::new());
            for seq in 1..7 {
                let buf = if handed { (seq - 1) % 3 + 1 } else { 0 };
                if handed {
                    bufs[buf as usize - 1].draw(&film(src, seq));
                } else {
                    surface.publish(seq, &film(src, seq));
                }
                layers.update(record_videos(&parse(&web_page(&id, src, seq, buf)), &mut st, fonts, S), S);
                assert_eq!(layers.videos().len(), 1, "{way}, frame {seq}: the page lifted");
                g.compose(&mut layers).unwrap();
                if seq > 1 {
                    assert_eq!(g.uploaded, up, "{way}, frame {seq}: pixels uploaded");
                }
                assert_eq!(held(&g), up * 4, "{way}, frame {seq}: the page's texture memory");
                assert_eq!(g.imported(), if handed && !refuse { seq.min(3) as usize } else { 0 }, "{way}, frame {seq}: buffers imported");
                let got = g.read(crate::gpu::Pic::Screen(g.front()));
                let want = layers.composed().unwrap();
                let rect = layers.videos()[0].rect;
                for (i, (p, q)) in got.as_chunks::<4>().0.iter().zip(want.data().as_chunks::<4>().0).enumerate() {
                    let (x, y) = ((i % W as usize) as i32, (i / W as usize) as i32);
                    let d = p.iter().zip(q).map(|(a, b)| a.abs_diff(*b)).max().unwrap_or(0);
                    let most = if rect.contains(x, y) { FILM_LEVELS } else { 0 };
                    assert!(d <= most, "{way}, frame {seq}: ({x}, {y}) is {p:?}, Layers::composed {q:?}");
                }
                shots.push(got);
            }
            if handed && !refuse {
                crate::surfaces::let_go(&id, 1);
                bufs[1].draw(&film(src, 7));
                layers.update(record_videos(&parse(&web_page(&id, src, 7, 2)), &mut st, fonts, S), S);
                g.compose(&mut layers).unwrap();
                assert_eq!((g.uploaded, g.imported()), (0, 2), "a buffer let go of still imported");
            }
            layers.update(record_videos(&parse(&video_page("d-none", src, None, 9)), &mut st, fonts, S), S);
            g.compose(&mut layers).unwrap();
            assert!(layers.videos().is_empty() && held(&g) == 0, "{way}: the page's textures outlived it");
            assert_eq!((g.films(), g.imported()), (0, 0), "{way}: the page's frames outlived it");
            crate::surfaces::let_go(&id, 0);
            screens.push(shots);
        }
        for (seq, ((imported, surface), refused)) in screens[0].iter().zip(&screens[1]).zip(&screens[2]).enumerate() {
            assert_eq!(differ(imported, surface), (0, 0), "frame {}: pixels of the imported page's screen differing from the uploaded one's, and by how many levels", seq + 1);
            assert!(refused == surface, "frame {}: the import refused, not the uploaded screen", seq + 1);
        }
    }

    // On the CPU path a frame handed over in a buffer paints exactly as
    // the same frame in the page's surface; one naming a buffer the Shell
    // never handed over (or let go of) paints no picture.
    #[test]
    fn a_handed_over_frame_paints_as_in_its_surface() {
        use crate::surfaces::{Fake, FakeBuffer};
        let Some(fonts) = fonts() else { return };
        let src = (64, 48);
        let (a, b) = ("web:c-surface", "web:c-handed");
        let (sa, _sb) = (Fake::new(a, src.0, src.1), Fake::new(b, src.0, src.1));
        sa.publish(1, &film(src, 1));
        let Some(buf) = FakeBuffer::of(b, 4, src.0, src.1) else {
            eprintln!("no /dev/udmabuf to open: skipped");
            return;
        };
        buf.draw(&film(src, 1));
        let screen = |page: Value| {
            let mut l = Layers::new(W, H, fonts);
            l.update(record(&parse(&page), &mut State::default(), fonts), S);
            l.screen().data().to_vec()
        };
        let in_surface = screen(web_page(a, src, 1, 0));
        assert!(screen(web_page(b, src, 1, 4)) == in_surface, "a handed-over frame painted otherwise");
        assert!(screen(web_page(b, src, 2, 5)) != in_surface, "a buffer never handed over painted");
        crate::surfaces::let_go(b, 0);
        crate::surfaces::let_go(a, 0);
    }

    /// How far the GPU's scaling of a video's frame (GL's bilinear filter)
    /// may be from tiny-skia's, in levels of a channel.
    const FILM_LEVELS: u8 = 2;

    // What a played frame of a video costs the GPU path (42-gpu-rendering.md
    // §4.7): the renderer's CPU time, its threads and llvmpipe's, and the
    // wall time from the frame recorded to the screen composed and the GPU
    // done, with the video painted into the bands as before, composed by
    // the GPU from its frames uploaded (RGB; 4 bytes a pixel, as where an
    // import fails) and from its frames imported as dmabufs (where the
    // driver imports them and /dev/udmabuf opens). By hand:
    // cargo test --release video_frames_cost -- --ignored --nocapture --test-threads=1
    #[test]
    #[ignore]
    fn video_frames_cost() {
        let Some(fonts) = fonts() else { return };
        let cpu = |who| {
            // SAFETY: getrusage fills the struct.
            let mut u: libc::rusage = unsafe { std::mem::zeroed() };
            unsafe { libc::getrusage(who, &mut u) };
            let us = |t: libc::timeval| t.tv_sec as f64 * 1e6 + t.tv_usec as f64;
            us(u.ru_utime) + us(u.ru_stime)
        };
        let now = || (cpu(libc::RUSAGE_THREAD), cpu(libc::RUSAGE_SELF), Instant::now());
        let src = (480, 270);
        let frames: Vec<Vec<u8>> = (0..8).map(|k| film(src, k)).collect();
        let (warm, n) = (15, 300);
        for (w, h, s) in [(480, 640, 2.0), (1080, 2180, 2.25)] {
            let Ok(mut g) = crate::gpu::Gpu::headless(w, h) else { return };
            use crate::surfaces::Kind;
            let ways = [
                (false, Kind::Rgb, "painted into the bands"),
                (true, Kind::Rgb, "composed by the GPU, uploaded"),
                (true, Kind::Xbgr, "composed by the GPU, uploaded 4 bytes a pixel"),
                (true, Kind::Udmabufs, "composed by the GPU, imported"),
            ];
            for (n_way, (lifted, kind, way)) in ways.into_iter().enumerate() {
                let id = format!("v-cost-{w}-{n_way}");
                let Some(fake) = crate::surfaces::Fake::of(&id, src.0, src.1, kind).filter(|_| kind != Kind::Udmabufs || g.imports()) else {
                    println!("video {}x{} on {w}x{h}@{s}, {way}: no dmabuf import here", src.0, src.1);
                    continue;
                };
                let mut layers = Layers::split(w, h, fonts);
                let mut st = State::default();
                let (mut own, mut all, mut wall, mut up) = (0.0, 0.0, Duration::ZERO, 0);
                for seq in 1..=warm + n {
                    fake.publish(seq, &frames[seq as usize % frames.len()]);
                    let f = parse(&video_page(&id, src, None, seq));
                    let (o0, a0, t0) = now();
                    crate::canvas::next_frame();
                    let mut cv = Canvas::recording(w, h, s, fonts);
                    cv.refill(layers.reuse());
                    cv.mask_secure = false;
                    cv.videos = lifted;
                    paint::draw(&mut cv, &f, &mut st);
                    layers.update(cv.take(), s);
                    g.compose(&mut layers).unwrap();
                    g.finish();
                    if seq > warm {
                        let (o1, a1, _) = now();
                        (own, all, wall, up) = (own + o1 - o0, all + a1 - a0, wall + t0.elapsed(), up + g.uploaded);
                    }
                }
                assert_eq!(layers.videos().len(), lifted as usize);
                let k = n as f64;
                println!(
                    "video {}x{} on {w}x{h}@{s}, {way}: CPU {:.2} ms a frame in the renderer's thread, {:.2} ms with llvmpipe's, wall {:.2} ms, {:.0} pixels uploaded",
                    src.0,
                    src.1,
                    own / k / 1000.0,
                    all / k / 1000.0,
                    wall.as_secs_f64() * 1000.0 / k,
                    up as f64 / k
                );
            }
        }
    }

    // Steps of a scroll and of a banner sliding in and out, on the GPU path:
    // each composed screen is Layers::composed and within gpu::LEVELS of a
    // full draw. After the step the frame came in, a scroll step uploads
    // only the scroll bar (the bands move); after the banner's picture is
    // uploaded (the first step it shows, or leaves the top layer), a slide
    // step uploads nothing (the picture moves) until the last, where it
    // settles into the top layer.
    #[test]
    fn gpu_steps_move_pictures_without_uploading_them() {
        let Some(fonts) = fonts() else { return };
        let Some(mut g) = gpu() else { return };
        let l = list(1, "10:00");
        let banner = patched(&l, json!({"banner": ["New message", "Hello there"]}));
        for (name, a, b, from, most) in [
            ("scroll down", doc(0.0, 40), doc(0.15, 40), 1, 0.02),
            ("scroll up", doc(0.15, 40), doc(0.05, 40), 1, 0.02),
            ("banner comes", l.clone(), banner.clone(), 2, 0.0),
            ("banner goes", banner, l, 2, 0.0),
        ] {
            let (fa, fb) = (parse(&a), parse(&b));
            let t0 = Instant::now();
            let (mut sd, mut sr) = (State::default(), State::default());
            let mut split = Layers::split(W, H, fonts);
            (sd.now, sr.now) = (Some(t0), Some(t0));
            full(&fa, &mut sd, fonts);
            split.update(record(&fa, &mut sr, fonts), S);
            g.compose(&mut split).unwrap();
            let mut now = t0 + Duration::from_secs(1);
            for step in 0.. {
                (sd.now, sr.now) = (Some(now), Some(now));
                let want = full(&fb, &mut sd, fonts);
                split.update(record(&fb, &mut sr, fonts), S);
                let drew = g.drew.composed;
                g.compose(&mut split).unwrap();
                let share = g.drew.composed - drew;
                let got = g.read(crate::gpu::Pic::Screen(g.front()));
                assert!(got == split.composed().unwrap().data(), "{name}, step {step}: not Layers::composed");
                assert!(differ(&got, want.data()).1 <= crate::gpu::LEVELS, "{name}, step {step}: not a full draw");
                let last = !paint::animating(&sr);
                assert!(step < from || last || g.uploaded as f32 <= most * (W * H) as f32, "{name}, step {step}: uploaded {} pixels", g.uploaded);
                assert!(!name.starts_with("banner") || step < from || last || share < 0.5, "{name}, step {step}: composed {share:.2} of the screen");
                if last {
                    assert!(step >= 5, "{name}: {step} steps");
                    break;
                }
                now += crate::pace::period(crate::pace::DEFAULT_HZ);
            }
        }
    }

    /// After the same update of CPU split layers and GPU rastered ones
    /// (composed): each layer the GPU painted is the CPU's, but where it
    /// painted ops on the CPU (within raster::FALLBACK_LEVELS); the screen
    /// is Layers::composed where nothing went to the CPU, and within
    /// gpu::LEVELS of the CPU path's (soft) otherwise. Returns the ops
    /// painted on the GPU and on the CPU.
    fn rastered_as_cpu(g: &mut crate::gpu::Gpu, cpu: &Layers, ras: &Layers, soft: &Layers, name: &str) -> (usize, usize) {
        use crate::raster::{compare, Kind, FALLBACK_LEVELS};
        let fallbacks = g.raster().expect("rastered").inexact.clone();
        let ops = |list: &[Rec], top: bool, oy: i32| -> Vec<(IRect, Kind)> {
            list.iter().filter(|x| x.top == top).map(|x| (IRect::new(x.bbox.x0, x.bbox.y0 - oy, x.bbox.x1, x.bbox.y1 - oy), Kind::of(&x.op))).collect()
        };
        let (list, body) = cpu.recs();
        let mut layers = vec![(Onto::Page, cpu.page(), ops(list, false, 0)), (Onto::Top, cpu.top().unwrap(), ops(list, true, 0))];
        assert_eq!(cpu.band_numbers(), ras.band_numbers(), "{name}: other bands");
        for (k, pm) in cpu.bands() {
            layers.push((Onto::Band(*k), pm, ops(body, false, k * cpu.body().unwrap().2)));
        }
        for (onto, pm, ops) in layers {
            let on_cpu: Vec<IRect> = fallbacks.iter().filter(|f| f.0 == onto).map(|f| f.1).collect();
            let d = compare(&g.read_layer(onto).unwrap(), pm.data(), W, &ops, &on_cpu);
            assert_eq!(d.over, 0, "{name}, {onto:?}: {:?} ({:?})", d.first_over, d.kinds);
        }
        let got = g.read(crate::gpu::Pic::Screen(g.front()));
        if fallbacks.is_empty() {
            assert!(got == cpu.composed().unwrap().data(), "{name}: the screen is not Layers::composed");
        }
        let (n, m) = differ(&got, soft.screen().data());
        assert!(m <= crate::gpu::LEVELS + if fallbacks.is_empty() { 0 } else { FALLBACK_LEVELS }, "{name}: {n} pixels of the screen differ by up to {m} levels");
        let c = &g.raster().unwrap().counts;
        (c.gpu.iter().map(|k| k.0).sum(), c.cpu.iter().map(|k| k.0).sum())
    }

    // L2: the GPU paints every layer from the display list (on llvmpipe
    // here) as the CPU does, on the pairs of frames and through each step
    // of scrolls, slides and glides; all but the polygon (the charging
    // bolt) is painted by the GPU.
    #[test]
    fn the_gpu_rasters_the_cpu_layers() {
        let Some(fonts) = fonts() else { return };
        let Some(mut g) = gpu() else { return };
        for (name, a, b, _) in pairs() {
            let (mut soft, mut cpu, mut ras) = (Layers::new(W, H, fonts), Layers::split(W, H, fonts), Layers::raster(W, H, fonts));
            let (mut s1, mut s2, mut s3) = (State::default(), State::default(), State::default());
            for f in [parse(&a), parse(&b)] {
                soft.update(record(&f, &mut s1, fonts), S);
                cpu.update(record(&f, &mut s2, fonts), S);
                ras.update(record(&f, &mut s3, fonts), S);
                g.compose(&mut ras).unwrap();
                rastered_as_cpu(&mut g, &cpu, &ras, &soft, name);
            }
        }
        let l = list(1, "10:00");
        let charging = |v: &Value| patched(v, json!({"status": {"charging": true, "battery": 40}}));
        let ic = icon();
        for (name, a, b) in [
            ("scroll down", doc(0.0, 40), doc(0.15, 40)),
            ("scroll a list with pictures", long_list(1, 30), long_list(29, 30)),
            ("banner comes", l.clone(), patched(&l, json!({"banner": ["New message", "Hello there"]}))),
            ("toast", l.clone(), patched(&l, json!({"toast": "Copied"}))),
            ("menu, a tile right", grid(0, &ic), grid(1, &ic)),
            ("month, a week down", month(10), month(17)),
            ("candidates, two on", compose(0, false), compose(2, false)),
            ("charging", charging(&l), charging(&list(2, "10:00"))),
        ] {
            let (fa, fb) = (parse(&a), parse(&b));
            let t0 = Instant::now();
            let (mut soft, mut cpu, mut ras) = (Layers::new(W, H, fonts), Layers::split(W, H, fonts), Layers::raster(W, H, fonts));
            let (mut s1, mut s2, mut s3) = (State::default(), State::default(), State::default());
            let mut now = t0;
            let (mut on_gpu, mut on_cpu) = (0, 0);
            for (i, f) in std::iter::once(&fa).chain(std::iter::repeat_n(&fb, 40)).enumerate() {
                (s1.now, s2.now, s3.now) = (Some(now), Some(now), Some(now));
                soft.update(record(f, &mut s1, fonts), S);
                cpu.update(record(f, &mut s2, fonts), S);
                ras.update(record(f, &mut s3, fonts), S);
                g.compose(&mut ras).unwrap();
                let (a, b) = rastered_as_cpu(&mut g, &cpu, &ras, &soft, &format!("{name}, step {i}"));
                (on_gpu, on_cpu) = (on_gpu + a, on_cpu + b);
                g.raster().unwrap().counts = Default::default();
                if i > 0 && !paint::animating(&s3) {
                    break;
                }
                now += if i == 0 { Duration::from_secs(1) } else { crate::pace::period(crate::pace::DEFAULT_HZ) };
            }
            assert!(on_gpu > 0 && on_cpu * 20 <= on_gpu, "{name}: {on_gpu} ops on the GPU, {on_cpu} on the CPU");
        }
    }

    #[test]
    fn ops_in_another_order_damage_where_they_overlap() {
        let Some(fonts) = fonts() else { return };
        let draw = |first: Rgb, second: Rgb| {
            let mut cv = Canvas::recording(W, H, S, fonts);
            cv.clear(Rgb(0, 0, 0));
            cv.rect(10.0, 10.0, 20.0, 20.0, first);
            cv.rect(20.0, 20.0, 20.0, 20.0, second);
            cv.take()
        };
        let (red, blue) = (Rgb(255, 0, 0), Rgb(0, 0, 255));
        let mut a = draw(red, blue);
        let b = draw(blue, red);
        let d = damage(&a, &b, BOUNDS);
        assert!(d.screen.iter().any(|r| r.contains(50, 50) && r.contains(70, 70)), "{:?}", d.screen);
        // The same ops, the overlapping two swapped.
        a.swap(1, 2);
        let d = damage(&draw(red, blue), &a, BOUNDS);
        assert!(d.screen.iter().any(|r| r.contains(45, 45)), "swapped: {:?}", d.screen);
        assert!(damage(&a, &a, BOUNDS).screen.is_empty());
    }

    #[test]
    fn damage_rectangles_join_and_give_way_to_the_screen() {
        let r = |x0, y0, x1, y1| IRect::new(x0, y0, x1, y1);
        assert_eq!(merge(vec![r(0, 0, 10, 10), r(8, 8, 20, 20), r(100, 100, 110, 110)], BOUNDS), vec![r(0, 0, 20, 20), r(100, 100, 110, 110)]);
        assert_eq!(merge(vec![r(-5, -5, 10, 10), r(470, 630, 500, 700)], BOUNDS), vec![r(0, 0, 10, 10), r(470, 630, 480, 640)]);
        assert_eq!(merge(vec![r(0, 0, 400, 600)], BOUNDS), vec![BOUNDS], "most of the screen is the screen");
        let many: Vec<IRect> = (0..20).map(|i| r(i * 20, i * 20, i * 20 + 5, i * 20 + 5)).collect();
        assert_eq!(merge(many, BOUNDS), vec![r(0, 0, 385, 385)]);
        assert!(merge(vec![r(5, 5, 5, 9)], BOUNDS).is_empty());
    }

    /// An op as damage tells it from others: its hash, layer and box, and
    /// a body's ops'.
    type Key = (u64, bool, IRect, Vec<(u64, IRect)>);

    fn keys(list: &[Rec]) -> Vec<Key> {
        let body = |r: &Rec| if let Op::Body(b) = &r.op { b.list.iter().map(|x| (x.hash, x.bbox)).collect() } else { Vec::new() };
        list.iter().map(|r| (r.hash, r.top, r.bbox, body(r))).collect()
    }

    // Recorded into the storage of the list before the last, as the live
    // display records, each list is the one recorded afresh op for op,
    // and every way of the layers shows what it shows from fresh lists:
    // the screen a full draw's, the split layers the same composed, L2 the
    // same jobs. The list kept to record into holds no pictures.
    #[test]
    fn recording_into_old_lists_changes_nothing() {
        let Some(fonts) = fonts() else { return };
        let mut seqs: Vec<(&str, Vec<Value>)> = pairs().into_iter().map(|(name, a, b, _)| (name, vec![a.clone(), b, a])).collect();
        seqs.push(("every pair one after the other", pairs().into_iter().flat_map(|(_, a, b, _)| [a, b]).collect()));
        let field = |v: &str| json!({"screen": "app/compose", "title": "To Zhang", "focus": 1, "status": {"time": "10:00"}, "body": [{"kind": "input", "value": v, "focused": true}]});
        seqs.push(("typing, the cursor blinking", vec![field("n"), field("ni"), field("ni h"), field("")]));
        seqs.push(("a busy page", vec![patched(&list(1, "10:00"), json!({"busy": true})), list(2, "10:00")]));
        for (name, seq) in seqs {
            let t0 = Instant::now();
            let mut st: [State; 7] = Default::default();
            let mut fresh = [Layers::new(W, H, fonts), Layers::split(W, H, fonts), Layers::raster(W, H, fonts)];
            let mut kept = [Layers::new(W, H, fonts), Layers::split(W, H, fonts), Layers::raster(W, H, fonts)];
            for (i, v) in seq.iter().enumerate() {
                let f = parse(v);
                for k in 0..6u64 {
                    let now = t0 + Duration::from_millis(1000 * i as u64 + 100 * k);
                    st.iter_mut().for_each(|s| s.now = Some(now));
                    let want = full(&f, &mut st[6], fonts);
                    for (j, (a, b)) in fresh.iter_mut().zip(kept.iter_mut()).enumerate() {
                        let la = record(&f, &mut st[2 * j], fonts);
                        let mut cv = Canvas::recording(W, H, S, fonts);
                        cv.refill(b.reuse());
                        cv.mask_secure = false;
                        paint::draw(&mut cv, &f, &mut st[2 * j + 1]);
                        let lb = cv.take();
                        assert!(keys(&la) == keys(&lb), "{name}, frame {i}, step {k}: another list recorded into the old one's storage");
                        a.update(la, S);
                        b.update(lb, S);
                        let pictures = |l: &[Rec]| l.iter().any(|r| matches!(r.op, Op::Image { .. } | Op::Layer { .. }));
                        let old_body = b.old.iter().find_map(|r| if let Op::Body(x) = &r.op { Some(&x.list[..]) } else { None }).unwrap_or(&[]);
                        assert!(!pictures(&b.old) && !pictures(old_body), "{name}, frame {i}, step {k}: the list kept to record into holds pictures");
                        match j {
                            0 => assert!(b.screen() == &want && a.screen() == &want, "{name}, frame {i}, step {k}: not what a full draw shows"),
                            1 => assert!(a.composed().unwrap() == b.composed().unwrap(), "{name}, frame {i}, step {k}: the split layers compose otherwise"),
                            _ => {
                                let jobs = |l: &mut Layers| l.take_jobs().0.into_iter().map(|j| (j.onto, j.rect, j.oy, j.ops.iter().map(|r| r.hash).collect::<Vec<_>>())).collect::<Vec<_>>();
                                assert!(jobs(a) == jobs(b), "{name}, frame {i}, step {k}: other jobs for the GPU");
                            }
                        }
                    }
                }
            }
        }
    }

    /// A step on the live display: recording it (allocations, their
    /// bytes, ms) and putting it on the screen (the same); its ops (the
    /// body's too), those compared by more than their place, and the
    /// pixels painted.
    #[derive(Clone, Copy)]
    struct Cost {
        rec: (u64, u64, f32),
        upd: (u64, u64, f32),
        ops: usize,
        compared: usize,
        painted: usize,
    }

    /// Frames at the given ms on a live display w x h at s, recorded as
    /// it records them: the last step's cost (its times the fastest of
    /// seven runs).
    fn step_cost(seq: &[(&Frame, u64)], (w, h, s): (u32, u32, f32), fonts: &'static Fonts) -> Cost {
        let mut best: Option<Cost> = None;
        for _ in 0..7 {
            let t0 = Instant::now();
            let mut st = State::default();
            let mut layers = Layers::new(w, h, fonts);
            let mut c = None;
            for (f, ms) in seq {
                st.now = Some(t0 + Duration::from_millis(*ms));
                let t = Instant::now();
                let (list, rn, rb) = crate::tests::allocs(|| {
                    let mut cv = Canvas::recording(w, h, s, fonts);
                    cv.refill(layers.reuse());
                    cv.mask_secure = false;
                    paint::draw(&mut cv, f, &mut st);
                    cv.take()
                });
                let rms = t.elapsed().as_secs_f32() * 1000.0;
                let ops = list.iter().map(|r| if let Op::Body(b) = &r.op { 1 + b.list.len() } else { 1 }).sum();
                let t = Instant::now();
                let (painted, un, ub) = crate::tests::allocs(|| layers.update(list, s).area());
                let ums = t.elapsed().as_secs_f32() * 1000.0;
                c = Some(Cost { rec: (rn, rb, rms), upd: (un, ub, ums), ops, compared: layers.compared(), painted });
            }
            let c = c.unwrap();
            best = Some(best.map_or(c, |b| Cost { rec: (c.rec.0, c.rec.1, b.rec.2.min(c.rec.2)), upd: (c.upd.0, c.upd.1, b.upd.2.min(c.upd.2)), ..c }));
        }
        best.unwrap()
    }

    // An idle step (37-motion.md §2.10), at the product's screen and the
    // 6T's: recorded into the last frame but one's storage, it allocates
    // next to nothing whatever the screen's size; a list alike op for op
    // is not compared further nor painted, and one where only the body
    // changed compares only the body's ops.
    #[test]
    fn an_idle_step_reuses_the_last_lists() {
        let Some(fonts) = fonts() else { return };
        let field = json!({"screen": "app/compose", "title": "To Zhang", "focus": 1, "soft": ["Options", "Send", "Back"], "status": {"time": "10:00", "battery": 80},
            "body": [{"kind": "bubble", "title": "Hello", "subtitle": "09:58"}, {"kind": "input", "placeholder": "Message", "value": "ni hao", "focused": true}]});
        let boot = |b: i32| json!({"screen": "", "boot": {"progress": 0.4, "brand": "Kario"}, "status": {"time": "10:00", "battery": b}});
        let call = patched(&list(1, "10:00"), json!({"overlay": {"kind": "incoming", "title": "Zhang San", "lines": ["Mobile"], "choices": ["Answer", "Decline"], "phase": 0.0, "period": 1500}}));
        let (l, f, busy) = (parse(&list(1, "10:00")), parse(&field), parse(&patched(&list(1, "10:00"), json!({"busy": true}))));
        let (b80, b79, call) = (parse(&boot(80)), parse(&boot(79)), parse(&call));
        for dims in [(480, 640, 2.0), (1080, 2340, 4.5)] {
            for (what, seq, same) in [
                ("the same frame again (a clock in the same minute)", vec![(&l, 0), (&l, 1000), (&l, 2000), (&l, 3000)], true),
                ("a status it does not show (boot)", vec![(&b80, 0), (&b79, 1000), (&b80, 2000), (&b79, 3000)], true),
                ("the cursor blinks", vec![(&f, 0), (&f, 500), (&f, 1000), (&f, 1500), (&f, 2000)], false),
                ("a spinner steps", vec![(&busy, 0), (&busy, 125), (&busy, 250), (&busy, 375), (&busy, 500)], false),
                ("the pulse grows", vec![(&call, 0), (&call, 100), (&call, 200), (&call, 300), (&call, 400)], false),
            ] {
                let c = step_cost(&seq, dims, fonts);
                let row = format!(
                    "{}x{}: {what}: {} ops ({:.1} KB); recorded: {} allocations, {:.1} KB, {:.3} ms; put on the screen: {} allocations, {:.1} KB, {:.3} ms, {} ops compared, {} pixels painted",
                    dims.0,
                    dims.1,
                    c.ops,
                    (c.ops * std::mem::size_of::<Rec>()) as f64 / 1024.0,
                    c.rec.0,
                    c.rec.1 as f64 / 1024.0,
                    c.rec.2,
                    c.upd.0,
                    c.upd.1 as f64 / 1024.0,
                    c.upd.2,
                    c.compared,
                    c.painted
                );
                eprintln!("{row}");
                assert!(c.rec.0 <= 24 && c.rec.1 <= 4 << 10, "{row}");
                if same {
                    assert!(c.upd.0 == 0 && c.compared == 0 && c.painted == 0, "{row}");
                }
            }
            let body = f.body.len();
            let c = step_cost(&[(&f, 0), (&f, 500), (&f, 1000)], dims, fonts);
            assert!(c.compared > 0 && c.compared < c.ops, "the cursor blinking: {} of {} ops compared ({body} body nodes)", c.compared, c.ops);
        }
    }
}
