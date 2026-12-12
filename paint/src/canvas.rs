//! Drawing primitives in logical units: shapes with tiny-skia, text with
//! ab_glyph (CJK needs no shaping), images from frames and PNG files. A
//! canvas paints at once, or records what it is asked to draw as a list of
//! ops (the live display: layers.rs paints only where the list changed);
//! both paint each op with the same code, so the pixels are the same.

use std::cell::RefCell;
use std::collections::HashMap;
use std::hash::{Hash, Hasher};
use std::rc::Rc;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::Arc;

use ab_glyph::{Font, FontRef, GlyphId, PxScale, ScaleFont};
use base64::Engine as _;
use tiny_skia::{Color, FillRule, FilterQuality, Paint, PathBuilder, Pixmap, PixmapPaint, Rect, Stroke, Transform};

use crate::frame::Image;
use crate::i18n::t;

#[derive(Clone, Copy, PartialEq, Debug)]
pub struct Rgb(pub u8, pub u8, pub u8);

impl Rgb {
    pub fn hex(s: &str) -> Option<Rgb> {
        let s = s.trim_start_matches('#');
        if s.len() != 6 {
            return None;
        }
        let v = u32::from_str_radix(s, 16).ok()?;
        Some(Rgb((v >> 16) as u8, (v >> 8) as u8, v as u8))
    }
    pub fn mix(self, o: Rgb, t: f32) -> Rgb {
        let m = |a: u8, b: u8| (a as f32 + (b as f32 - a as f32) * t).round() as u8;
        Rgb(m(self.0, o.0), m(self.1, o.1), m(self.2, o.2))
    }
}

pub struct Fonts {
    pub sans: FontRef<'static>,
    pub bold: FontRef<'static>,
    pub mono: FontRef<'static>,
    /// Sans, bold and mono in Taiwan's and Hong Kong's forms, faces of the
    /// same collections (None where a collection lacks them).
    tc: Option<[FontRef<'static>; 3]>,
    hk: Option<[FontRef<'static>; 3]>,
    pub fallback: Vec<FontRef<'static>>,
    /// Which collections these are (build_of).
    build: u64,
}

/// Which font files these are: their lengths and heads (a collection's
/// table directories, the tables' checksums in them), so what warm.rs
/// learned of one build is not taken for another's.
fn build_of(files: &[&[u8]]) -> u64 {
    let mut h: u64 = 0xcbf2_9ce4_8422_2325;
    for f in files {
        for b in (f.len() as u64).to_le_bytes().iter().chain(&f[..f.len().min(16 << 10)]) {
            h = (h ^ u64::from(*b)).wrapping_mul(0x0100_0000_01b3);
        }
    }
    h
}

#[derive(Clone, Copy, PartialEq, Debug, Hash)]
pub enum Face {
    Sans,
    Bold,
    Mono,
}

/// The forms Han characters are drawn in: one code point may be written
/// differently in Simplified Chinese and in Taiwan's and Hong Kong's
/// Traditional Chinese (U+9AA8 in all three, U+76F4 in Hong Kong's), and
/// the UI language picks them, as Android picks the face by locale.
#[derive(Clone, Copy, PartialEq, Eq, Debug, Hash, Default)]
pub enum Han {
    #[default]
    Sc,
    Tc,
    Hk,
}

impl Han {
    /// The forms a language tag asks for (zh-Hant and zh-TW Taiwan's,
    /// zh-Hant-HK and zh-HK Hong Kong's); every language but Traditional
    /// Chinese has the Simplified ones.
    pub fn of(tag: &str) -> Han {
        let tag = tag.trim().to_ascii_lowercase().replace('_', "-");
        let mut parts = tag.split('-');
        if parts.next() != Some("zh") {
            return Han::Sc;
        }
        let rest: Vec<&str> = parts.collect();
        if rest.contains(&"hans") {
            Han::Sc
        } else if rest.contains(&"hk") {
            Han::Hk
        } else if rest.iter().any(|p| matches!(*p, "hant" | "tw" | "mo")) {
            Han::Tc
        } else {
            Han::Sc
        }
    }
}

/// A face as text is drawn in it: bold for the regular one under Bold
/// text, in the Han forms of the frame's language.
#[derive(Clone, Copy, PartialEq, Debug, Hash)]
pub struct Shown {
    pub face: Face,
    pub han: Han,
}

thread_local! {
    static BOLD: std::cell::Cell<bool> = const { std::cell::Cell::new(false) };
    static HAN: std::cell::Cell<Han> = const { std::cell::Cell::new(Han::Sc) };
}

/// Settings › Accessibility › Bold text, for the frame being drawn: the
/// regular face is drawn bold (measured so too, so text still fits).
pub fn set_bold(on: bool) {
    BOLD.with(|b| b.set(on));
}

pub fn bold_text() -> bool {
    BOLD.with(|b| b.get())
}

/// The Han forms of the frame being drawn's language.
pub fn set_han(h: Han) {
    HAN.with(|c| c.set(h));
}

pub fn han() -> Han {
    HAN.with(|c| c.get())
}

fn shown_face(f: Face) -> Shown {
    Shown { face: if f == Face::Sans && bold_text() { Face::Bold } else { f }, han: han() }
}

// Where the packages of the CJK collections put them: the image's
// fonts-noto-cjk, RHEL 8's google-noto-sans-cjk-ttc-fonts, Fedora's
// google-noto-sans-cjk-fonts, Debian's and Ubuntu's fonts-noto-cjk.
const FONT_DIRS: &[&str] = &[
    "/usr/share/fonts/noto-cjk",
    "/usr/share/fonts/google-noto-cjk",
    "/usr/share/fonts/google-noto-sans-cjk-fonts",
    "/usr/share/fonts/opentype/noto",
];

/// A font file mapped read-only for as long as the program runs: its
/// pages are the page cache's, shared by every renderer, where a copy on
/// the heap (about 20 MB a CJK collection) is resident in each. All of it
/// is mapped at once and locked in memory: a page left to be read in when
/// a glyph on it is first drawn, or one the kernel took back under memory
/// pressure, is read from storage by that draw, which waits for the disk
/// (37-motion.md §2.12). Locking needs root (the panel's renderer loads
/// its fonts before it drops it) or a big enough RLIMIT_MEMLOCK; without,
/// the pages are still mapped at once and stay as long as memory allows.
/// The fonts are on the read-only root; a file replaced elsewhere is a new
/// inode and the mapping keeps the old.
fn font_file(path: &std::path::Path) -> Option<&'static [u8]> {
    use std::os::fd::AsRawFd;
    let f = std::fs::File::open(path).ok()?;
    let len = usize::try_from(f.metadata().ok()?.len()).ok().filter(|&n| n > 0)?;
    // SAFETY: a fresh read-only mapping of the whole file, never unmapped:
    // the slice lives as long as the program.
    let p = unsafe { libc::mmap(std::ptr::null_mut(), len, libc::PROT_READ, libc::MAP_PRIVATE | libc::MAP_POPULATE, f.as_raw_fd(), 0) };
    if p == libc::MAP_FAILED {
        return std::fs::read(path).ok().map(|b| &*Box::leak(b.into_boxed_slice()));
    }
    // SAFETY: len bytes mapped at p, read-only, for good; a lock refused
    // leaves them as they are.
    unsafe {
        libc::mlock(p, len);
        Some(std::slice::from_raw_parts(p as *const u8, len))
    }
}

/// Picks a face out of a collection by family name.
fn face_in(data: &'static [u8], family: &str) -> Option<FontRef<'static>> {
    let n = ttf_parser::fonts_in_collection(data).unwrap_or(1);
    for i in 0..n {
        let Ok(face) = ttf_parser::Face::parse(data, i) else { continue };
        let name = face.names().into_iter().find(|nm| nm.name_id == ttf_parser::name_id::FAMILY && nm.is_unicode());
        if name.and_then(|nm| nm.to_string()).is_some_and(|f| f == family) {
            return FontRef::try_from_slice_and_index(data, i).ok();
        }
    }
    None
}

/// The first collection whose name starts with stem in PHONE_PAINT_FONTS
/// or FONT_DIRS.
fn font_path(stem: &str) -> Option<std::path::PathBuf> {
    let mut dirs: Vec<String> = std::env::var("PHONE_PAINT_FONTS").ok().into_iter().collect();
    dirs.extend(FONT_DIRS.iter().map(|s| s.to_string()));
    for d in &dirs {
        let Ok(rd) = std::fs::read_dir(d) else { continue };
        let mut names: Vec<_> = rd.flatten().map(|e| e.path()).collect();
        names.sort();
        for p in names {
            let f = p.file_name().and_then(|f| f.to_str()).unwrap_or("");
            if f.starts_with(stem) && (f.ends_with(".ttc") || f.ends_with(".otc")) {
                return Some(p);
            }
        }
    }
    None
}

impl Fonts {
    pub fn load() -> Result<Fonts, String> {
        let find = |stem: &str| font_path(stem).and_then(|p| font_file(&p));
        let regular = find("NotoSansCJK-Regular").ok_or("no NotoSansCJK-Regular font (set PHONE_PAINT_FONTS)")?;
        let bold = find("NotoSansCJK-Bold").unwrap_or(regular);
        let set = |forms: &str| -> Option<[FontRef<'static>; 3]> {
            let sans = face_in(regular, &format!("Noto Sans CJK {forms}"))?;
            let mono = face_in(regular, &format!("Noto Sans Mono CJK {forms}")).unwrap_or_else(|| sans.clone());
            let boldf = face_in(bold, &format!("Noto Sans CJK {forms}")).unwrap_or_else(|| sans.clone());
            Some([sans, boldf, mono])
        };
        let [sans, boldf, mono] = set("SC").ok_or("no Noto Sans CJK SC face")?;
        let (tc, hk) = (set("TC"), set("HK"));
        let mut fallback = Vec::new();
        for p in [
            "/usr/share/fonts/truetype/DejaVuSans.ttf",
            "/usr/share/fonts/dejavu/DejaVuSans.ttf",
            "/usr/share/fonts/dejavu-sans-fonts/DejaVuSans.ttf",
        ] {
            if let Some(d) = font_file(std::path::Path::new(p)) {
                if let Ok(f) = FontRef::try_from_slice(d) {
                    fallback.push(f);
                }
            }
        }
        Ok(Fonts { sans, bold: boldf, mono, tc, hk, fallback, build: build_of(&[regular, bold]) })
    }

    pub fn build(&self) -> u64 {
        self.build
    }

    /// The faces of the CJK collections, in an order that holds from one
    /// start to the next with the same files (None: a collection lacks
    /// the forms).
    fn numbered_faces(&self) -> [Option<&FontRef<'static>>; 9] {
        let [t, h] = [&self.tc, &self.hk].map(|s| s.as_ref().map(|s| [&s[0], &s[1], &s[2]]));
        let [t0, t1, t2] = t.map_or([None; 3], |s| s.map(Some));
        let [h0, h1, h2] = h.map_or([None; 3], |s| s.map(Some));
        [Some(&self.sans), Some(&self.bold), Some(&self.mono), t0, t1, t2, h0, h1, h2]
    }

    /// The number of face f (one of these fonts' CJK faces), for keeping
    /// what is learned of it across starts (warm.rs).
    pub(crate) fn number(&self, f: &FontRef<'static>) -> Option<u8> {
        self.numbered_faces().iter().position(|g| g.is_some_and(|g| std::ptr::eq(g, f))).map(|i| i as u8)
    }

    pub(crate) fn numbered(&self, n: u8) -> Option<&FontRef<'static>> {
        self.numbered_faces().get(usize::from(n)).copied().flatten()
    }

    /// Hong Kong's forms are Taiwan's where the collection lacks them;
    /// without Taiwan's, Traditional Chinese is drawn in the Simplified
    /// forms (said once in the log).
    pub(crate) fn face(&self, f: Shown) -> &FontRef<'static> {
        let set = match f.han {
            Han::Sc => None,
            Han::Tc => self.tc.as_ref(),
            Han::Hk => self.hk.as_ref().or(self.tc.as_ref()),
        };
        if set.is_none() && f.han != Han::Sc {
            static SAID: std::sync::Once = std::sync::Once::new();
            SAID.call_once(|| eprintln!("phone-paint: no Noto Sans CJK TC face: Traditional Chinese drawn in the Simplified forms"));
        }
        let i = match f.face {
            Face::Sans => 0,
            Face::Bold => 1,
            Face::Mono => 2,
        };
        match set {
            Some(s) => &s[i],
            None => [&self.sans, &self.bold, &self.mono][i],
        }
    }

    /// The font that has the character, the requested face first.
    fn glyph(&self, f: Shown, ch: char) -> (&FontRef<'static>, GlyphId) {
        #[cfg(test)]
        tests::TABLE_READS.with(|n| n.set(n.get() + 1));
        let main = self.face(f);
        let id = main.glyph_id(ch);
        if id.0 != 0 || ch.is_whitespace() {
            return (main, id);
        }
        for fb in std::iter::once(self.face(Shown { face: Face::Sans, ..f })).chain(self.fallback.iter()) {
            let id = fb.glyph_id(ch);
            if id.0 != 0 {
                return (fb, id);
            }
        }
        (main, id)
    }

    /// `glyph`, with what laying the character out reads of its font,
    /// kept (`METRICS`) whether CACHING is on or not: it is what the
    /// tables say.
    fn laid(&'static self, f: Shown, ch: char) -> Laid {
        let key = (u64::from(f.face as u8 * 3 + f.han as u8) << 32) | u64::from(ch);
        METRICS.with(|m| {
            let mut m = m.borrow_mut();
            let of = self as *const Fonts as usize;
            if m.of != of {
                *m = Metrics { of, ..Metrics::default() };
            }
            if let Some(l) = m.chars.get(&key) {
                return *l;
            }
            let l = self.lay(f, ch);
            if m.chars.len() >= LAID_MAX {
                m.chars.clear();
            }
            m.chars.insert(key, l);
            l
        })
    }

    fn lay(&'static self, f: Shown, ch: char) -> Laid {
        let (font, id) = self.glyph(f, ch);
        Laid { font, id, advance: font.h_advance_unscaled(id), ascent: font.ascent_unscaled(), height: font.height_unscaled(), em: font.units_per_em().unwrap_or(1000.0) }
    }

    /// The face's own font, laid as `laid` lays a character of it: a space
    /// is always the face's (`glyph`).
    fn face_laid(&'static self, f: Shown) -> Laid {
        self.laid(f, ' ')
    }
}

/// A character as text lays it out: the font that has it, its glyph, the
/// glyph's advance and the font's ascent, height (ascent − descent) and
/// units per em, in the font's units. Scaled as ab_glyph scales them, so a
/// width or a pen position is the same float as through `as_scaled`.
#[derive(Clone, Copy)]
struct Laid {
    font: &'static FontRef<'static>,
    id: GlyphId,
    advance: f32,
    ascent: f32,
    height: f32,
    em: f32,
}

impl Laid {
    /// The scale of its font for an em size (as in CSS) at s: ab_glyph
    /// scales by the font's height.
    fn scale(&self, s: f32, size: f32) -> PxScale {
        PxScale::from(size * s * (self.height / self.em))
    }

    /// Its advance at px (ab_glyph's `h_advance`).
    fn advance_at(&self, px: PxScale) -> f32 {
        px.x / self.height * self.advance
    }

    /// Its font's ascent at px (ab_glyph's `ascent`).
    fn ascent_at(&self, px: PxScale) -> f32 {
        px.y / self.height * self.ascent
    }
}

/// Text is laid out again each time a frame or a step of its motion is
/// recorded: the characters' fonts, glyphs and metrics as their tables
/// give them (a search of the cmap for each, the face's ascent and descent
/// for each) are kept, per thread, for the fonts they are of.
#[derive(Default)]
struct Metrics {
    of: usize,
    chars: HashMap<u64, Laid, std::hash::BuildHasherDefault<Mix>>,
}

/// Characters kept laid out at most (40 bytes each, under 0.7 MB with the
/// table's room).
const LAID_MAX: usize = 8192;

thread_local! {
    static METRICS: RefCell<Metrics> = RefCell::new(Metrics::default());
}

/// A multiplying hash for `Metrics`' keys, one word each: the default
/// hash's rounds cost as much as the search they save.
#[derive(Default)]
struct Mix(u64);

impl Hasher for Mix {
    fn finish(&self) -> u64 {
        self.0
    }

    fn write(&mut self, bytes: &[u8]) {
        for &b in bytes {
            self.write_u64(u64::from(b));
        }
    }

    fn write_u64(&mut self, v: u64) {
        self.0 = (self.0.rotate_left(5) ^ v).wrapping_mul(0x517c_c1b7_2722_0a95);
    }
}

/// A rectangle of panel pixels: columns x0..x1, rows y0..y1.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Default)]
pub struct IRect {
    pub x0: i32,
    pub y0: i32,
    pub x1: i32,
    pub y1: i32,
}

impl IRect {
    pub fn new(x0: i32, y0: i32, x1: i32, y1: i32) -> IRect {
        IRect { x0, y0, x1, y1 }
    }

    /// The pixels a shape spanning x0..x1, y0..y1 (panel pixels, any
    /// fraction) may touch, anti-aliasing included.
    pub fn around(x0: f32, y0: f32, x1: f32, y1: f32) -> IRect {
        let (x0, x1) = (x0.min(x1), x0.max(x1));
        let (y0, y1) = (y0.min(y1), y0.max(y1));
        let c = |v: f32| v.clamp(-1e6, 1e6);
        IRect { x0: c(x0).floor() as i32 - 1, y0: c(y0).floor() as i32 - 1, x1: c(x1).ceil() as i32 + 1, y1: c(y1).ceil() as i32 + 1 }
    }

    pub fn is_empty(&self) -> bool {
        self.x0 >= self.x1 || self.y0 >= self.y1
    }

    pub fn area(&self) -> usize {
        if self.is_empty() { 0 } else { (self.x1 - self.x0) as usize * (self.y1 - self.y0) as usize }
    }

    pub fn intersect(&self, o: &IRect) -> IRect {
        IRect { x0: self.x0.max(o.x0), y0: self.y0.max(o.y0), x1: self.x1.min(o.x1), y1: self.y1.min(o.y1) }
    }

    pub fn intersects(&self, o: &IRect) -> bool {
        !self.intersect(o).is_empty()
    }

    pub fn union(&self, o: &IRect) -> IRect {
        if self.is_empty() {
            return *o;
        }
        if o.is_empty() {
            return *self;
        }
        IRect { x0: self.x0.min(o.x0), y0: self.y0.min(o.y0), x1: self.x1.max(o.x1), y1: self.y1.max(o.y1) }
    }

    pub fn grow(&self, n: i32) -> IRect {
        IRect { x0: self.x0 - n, y0: self.y0 - n, x1: self.x1 + n, y1: self.y1 + n }
    }

    pub fn contains(&self, x: i32, y: i32) -> bool {
        x >= self.x0 && x < self.x1 && y >= self.y0 && y < self.y1
    }
}

/// One thing drawn, in the canvas's logical units, colours resolved.
#[derive(Clone)]
pub enum Op {
    Clear(Rgb),
    Rect { x: f32, y: f32, w: f32, h: f32, c: Rgb, a: f32 },
    Round { x: f32, y: f32, w: f32, h: f32, r: f32, c: Rgb, a: f32 },
    Circle { cx: f32, cy: f32, r: f32, c: Rgb },
    Polygon { pts: Vec<(f32, f32)>, fill: Rgb, edge: Rgb, t: f32 },
    Fade { x: f32, y: f32, w: f32, h: f32, c: Rgb, a0: f32, a1: f32 },
    Text { face: Shown, size: f32, x: f32, y: f32, text: String, c: Rgb },
    /// Text shown only in a box (x0, y0, x1, y1), its coverage fading out
    /// over the box's first fade.0 and last fade.1 logical pixels and
    /// taken a times: a marquee's line scrolled (37-motion.md §3), a
    /// character of text that changes in place (§2.11).
    Marquee { face: Shown, size: f32, x: f32, y: f32, text: String, c: Rgb, clip: (f32, f32, f32, f32), fade: (f32, f32), a: f32 },
    /// A picture scaled into a box; key names its pixels.
    Image { src: Rc<Pixmap>, key: u64, x: f32, y: f32, w: f32, h: f32, pixelated: bool },
    /// A video's frame (media surface `id`, src pixels, frame `seq`)
    /// scaled into a box, as Image from the surface's newest frame; lifted
    /// (layers.rs, the GPU path), a transparent hole the GPU composes the
    /// frame under (gpu.rs). A lifted one's hash leaves out seq: a new
    /// frame damages nothing the CPU paints.
    Video { id: String, seq: u32, src: (u32, u32), x: f32, y: f32, w: f32, h: f32, pixelated: bool, lifted: bool },
    /// Rows of a premultiplied picture the screen's size (a banner drawn
    /// once) put over what is there, moved down by dy panel pixels, shown
    /// only in rows clip.0..clip.1: a layer sliding in or out.
    Layer { src: Rc<Pixmap>, key: u64, from: IRect, dy: i32, clip: (i32, i32) },
    /// The page's body, scrolled (Body).
    Body(Rc<Body>),
}

/// The page's body (37-motion.md §5): its ops where they are on the page
/// not scrolled, shown in screen rows rows.0..rows.1 moved up n rows. It
/// is painted in bands, `band` rows of the body each from its top, the
/// same way whether drawn at once or kept by the live display (layers.rs),
/// so a scroll step there copies rows of the bands it has. Body rows
/// keep.0..keep.1 are worth keeping (where the last scroll went).
pub struct Body {
    pub list: Vec<Rec>,
    pub n: i32,
    pub rows: (i32, i32),
    pub keep: (i32, i32),
    pub bg: Rgb,
    pub band: i32,
}

impl Body {
    /// The bands body rows a..b are in.
    pub fn bands(&self, a: i32, b: i32) -> std::ops::Range<i32> {
        if b <= a || self.band <= 0 {
            return 0..0;
        }
        a.div_euclid(self.band)..(b - 1).div_euclid(self.band) + 1
    }

    /// Band k painted onto pm (a band's size) where it is in clip.
    pub fn paint_band(&self, pm: &mut Pixmap, k: i32, s: f32, fonts: &'static Fonts, clip: Option<IRect>) {
        let oy = k * self.band;
        clear(pm, self.bg, clip);
        let r = clip.unwrap_or(IRect::new(0, 0, pm.width() as i32, pm.height() as i32));
        let r = IRect::new(r.x0, r.y0 + oy, r.x1, r.y1 + oy);
        for rec in self.list.iter().filter(|x| x.bbox.intersects(&r)) {
            rec.op.paint(pm, s, fonts, clip, oy);
        }
    }

    /// The rows of band k (painted) that show, copied to the screen's
    /// rows inside clip.
    pub fn show_band(&self, band: &Pixmap, k: i32, to: &mut Pixmap, clip: Option<IRect>) {
        let (w, h) = (to.width() as i32, to.height() as i32);
        let at = k * self.band - self.n;
        let mut r = IRect::new(0, self.rows.0.max(at), w.min(band.width() as i32), self.rows.1.min(at + self.band)).intersect(&IRect::new(0, 0, w, h));
        if let Some(c) = clip {
            r = r.intersect(&c);
        }
        if r.is_empty() {
            return;
        }
        let (bw, tw) = (band.width() as usize * 4, w as usize * 4);
        let (x0, x1) = (r.x0 as usize * 4, r.x1 as usize * 4);
        let (src, dst) = (band.data(), to.data_mut());
        for y in r.y0..r.y1 {
            let (si, di) = ((y - at) as usize * bw, y as usize * tw);
            dst[di + x0..di + x1].copy_from_slice(&src[si + x0..si + x1]);
        }
    }
}

/// An op as recorded: where it may paint (panel pixels), what tells it
/// from another, and whether it is in the top layer (the status bar, the
/// banner, overlays and the toast) or the page under it.
#[derive(Clone)]
pub struct Rec {
    pub op: Op,
    pub bbox: IRect,
    pub hash: u64,
    pub top: bool,
}

fn hash_f(h: &mut impl Hasher, v: &[f32]) {
    for x in v {
        x.to_bits().hash(h);
    }
}

fn hash_c(h: &mut impl Hasher, c: Rgb) {
    [c.0, c.1, c.2].hash(h);
}

impl Op {
    pub fn hash(&self) -> u64 {
        let mut h = std::collections::hash_map::DefaultHasher::new();
        std::mem::discriminant(self).hash(&mut h);
        match self {
            Op::Clear(c) => hash_c(&mut h, *c),
            Op::Rect { x, y, w, h: hh, c, a } => {
                hash_f(&mut h, &[*x, *y, *w, *hh, *a]);
                hash_c(&mut h, *c);
            }
            Op::Round { x, y, w, h: hh, r, c, a } => {
                hash_f(&mut h, &[*x, *y, *w, *hh, *r, *a]);
                hash_c(&mut h, *c);
            }
            Op::Circle { cx, cy, r, c } => {
                hash_f(&mut h, &[*cx, *cy, *r]);
                hash_c(&mut h, *c);
            }
            Op::Polygon { pts, fill, edge, t } => {
                for (x, y) in pts {
                    hash_f(&mut h, &[*x, *y]);
                }
                hash_f(&mut h, &[*t]);
                hash_c(&mut h, *fill);
                hash_c(&mut h, *edge);
            }
            Op::Fade { x, y, w, h: hh, c, a0, a1 } => {
                hash_f(&mut h, &[*x, *y, *w, *hh, *a0, *a1]);
                hash_c(&mut h, *c);
            }
            Op::Text { face, size, x, y, text, c } => {
                face.hash(&mut h);
                hash_f(&mut h, &[*size, *x, *y]);
                text.hash(&mut h);
                hash_c(&mut h, *c);
            }
            Op::Marquee { face, size, x, y, text, c, clip, fade, a } => {
                face.hash(&mut h);
                hash_f(&mut h, &[*size, *x, *y, clip.0, clip.1, clip.2, clip.3, fade.0, fade.1, *a]);
                text.hash(&mut h);
                hash_c(&mut h, *c);
            }
            Op::Image { key, x, y, w, h: hh, pixelated, .. } => {
                key.hash(&mut h);
                hash_f(&mut h, &[*x, *y, *w, *hh]);
                pixelated.hash(&mut h);
            }
            Op::Video { id, seq, src, x, y, w, h: hh, pixelated, lifted } => {
                (id, src, pixelated, lifted).hash(&mut h);
                if !lifted {
                    seq.hash(&mut h);
                }
                hash_f(&mut h, &[*x, *y, *w, *hh]);
            }
            Op::Layer { key, from, dy, clip, .. } => {
                (key, from.x0, from.y0, from.x1, from.y1, dy, clip).hash(&mut h);
            }
            Op::Body(b) => {
                (b.n, b.rows, b.band).hash(&mut h);
                hash_c(&mut h, b.bg);
            }
        }
        h.finish()
    }

    /// Paints the op onto pm, moved up oy panel rows (a band of the body);
    /// with a clip, it may leave pixels outside the clip changed in any
    /// way, and those inside are exactly as without.
    pub fn paint(&self, pm: &mut Pixmap, s: f32, fonts: &'static Fonts, clip: Option<IRect>, oy: i32) {
        let up = oy as f32;
        match self {
            Op::Clear(c) => clear(pm, *c, clip),
            Op::Rect { x, y, w, h, c, a } => {
                if let Some(r) = Rect::from_xywh(x * s, y * s - up, w * s, h * s) {
                    fill_rect(pm, r, &paint_of(*c, *a), clip);
                }
            }
            Op::Round { x, y, w, h, r, c, a } => round(pm, s, up, (*x, *y, *w, *h), *r, *c, *a),
            Op::Circle { cx, cy, r, c } => {
                if let Some(path) = circle_path(s, up, *cx, *cy, *r) {
                    pm.fill_path(&path, &paint_of(*c, 1.0), FillRule::Winding, Transform::identity(), None);
                }
            }
            Op::Polygon { pts, fill, edge, t } => polygon(pm, s, up, pts, *fill, *edge, *t),
            Op::Fade { x, y, w, h, c, a0, a1 } => fade(pm, s, up, (*x, *y, *w, *h), *c, *a0, *a1, clip),
            Op::Text { face, size, x, y, text, c } => {
                draw_text(Some((pm, clip, oy)), fonts, s, *face, *size, *x, *y, text, *c, None);
            }
            Op::Marquee { face, size, x, y, text, c, clip: b, fade: f, a } => {
                let r = cut_rect(*b, s);
                let cut = Cut { r: IRect::new(r.x0, r.y0 - oy, r.x1, r.y1 - oy), fade: (f.0 * s, f.1 * s), a: *a };
                draw_text(Some((pm, clip, oy)), fonts, s, *face, *size, *x, *y, text, *c, Some(cut));
            }
            Op::Image { src, key, x, y, w, h, pixelated } => blit(pm, s, up, src, *key, (*x, *y, *w, *h), *pixelated, clip),
            Op::Video { lifted: true, x, y, w, h, .. } => hole(pm, video_rect(s, up, (*x, *y, *w, *h)), clip),
            Op::Video { id, seq, src, x, y, w, h, pixelated, .. } => {
                let img = Image { w: src.0, h: src.1, surface: id.clone(), seq: *seq, ..Image::default() };
                if let Some((px, key)) = decoded(&img) {
                    blit(pm, s, up, &px, key, (*x, *y, *w, *h), *pixelated, clip);
                }
            }
            Op::Layer { src, from, dy, clip: rows, .. } => layer(pm, src, *from, *dy - oy, (rows.0 - oy, rows.1 - oy), clip),
            Op::Body(b) => {
                // At once: each band it shows painted and copied on.
                let rows = clip.map_or(b.rows, |c| (b.rows.0.max(c.y0), b.rows.1.min(c.y1)));
                let ks = b.bands(rows.0 + b.n, rows.1 + b.n);
                if ks.is_empty() {
                    return;
                }
                let Some(mut band) = Pixmap::new(pm.width(), b.band as u32) else { return };
                for k in ks {
                    b.paint_band(&mut band, k, s, fonts, None);
                    b.show_band(&band, k, pm, clip);
                }
            }
        }
    }

    /// The panel pixels it may touch.
    fn bbox(&self, s: f32, fonts: &Fonts, width: f32) -> IRect {
        let r = |x: f32, y: f32, w: f32, h: f32| IRect::around(x * s, y * s, (x + w) * s, (y + h) * s);
        match self {
            Op::Clear(_) => IRect::new(i32::MIN / 2, i32::MIN / 2, i32::MAX / 2, i32::MAX / 2),
            Op::Rect { x, y, w, h, .. } | Op::Round { x, y, w, h, .. } | Op::Fade { x, y, w, h, .. } => r(*x, *y, *w, *h),
            Op::Image { x, y, w, h, .. } | Op::Video { x, y, w, h, .. } => r(*x, *y, *w, *h),
            Op::Circle { cx, cy, r: rr, .. } => r(cx - rr, cy - rr, 2.0 * rr, 2.0 * rr),
            Op::Polygon { pts, t, .. } => {
                let (mut x0, mut y0, mut x1, mut y1) = (f32::MAX, f32::MAX, f32::MIN, f32::MIN);
                for &(x, y) in pts {
                    (x0, y0, x1, y1) = (x0.min(x), y0.min(y), x1.max(x), y1.max(y));
                }
                // A sharp corner's miter reaches out to the miter limit (4)
                // times half the edge's width.
                let m = 2.0 * t;
                r(x0 - m, y0 - m, x1 - x0 + 2.0 * m, y1 - y0 + 2.0 * m)
            }
            Op::Text { face, size, x, y, .. } => {
                // Ascent to descent, with room for marks above and below
                // and for glyphs reaching past their advance.
                let main = fonts.face(*face);
                let line = size * main.height_unscaled() / main.units_per_em().unwrap_or(1000.0);
                let pad = size * 0.5;
                r(x - pad, y - pad, width + 2.0 * pad, line + 2.0 * pad)
            }
            Op::Marquee { clip, .. } => cut_rect(*clip, s),
            Op::Layer { from, dy, clip, .. } => {
                IRect::new(from.x0, from.y0 + dy, from.x1, from.y1 + dy).intersect(&IRect::new(i32::MIN / 2, clip.0, i32::MAX / 2, clip.1))
            }
            Op::Body(b) => IRect::new(i32::MIN / 2, b.rows.0, i32::MAX / 2, b.rows.1),
        }
    }
}

fn paint_of(c: Rgb, a: f32) -> Paint<'static> {
    let mut p = Paint::default();
    p.set_color_rgba8(c.0, c.1, c.2, (a.clamp(0.0, 1.0) * 255.0) as u8);
    p.anti_alias = true;
    p
}

/// A rectangle cut to the clip and a margin around it: what the cut
/// changes is outside the clip, and tiny-skia cuts at the pixmap's edge
/// the same way.
fn cut(r: Rect, clip: Option<IRect>) -> Option<Rect> {
    let Some(c) = clip else { return Some(r) };
    let c = c.grow(2);
    Rect::from_ltrb(r.left().max(c.x0 as f32), r.top().max(c.y0 as f32), r.right().min(c.x1 as f32), r.bottom().min(c.y1 as f32))
}

fn clear(pm: &mut Pixmap, c: Rgb, clip: Option<IRect>) {
    let Some(clip) = clip else {
        pm.fill(Color::from_rgba8(c.0, c.1, c.2, 255));
        return;
    };
    let (w, h) = (pm.width() as i32, pm.height() as i32);
    let r = clip.intersect(&IRect::new(0, 0, w, h));
    if r.is_empty() {
        return;
    }
    let row: Vec<u8> = [c.0, c.1, c.2, 255].repeat((r.x1 - r.x0) as usize);
    let data = pm.data_mut();
    for y in r.y0..r.y1 {
        data[(y * w + r.x0) as usize * 4..(y * w + r.x1) as usize * 4].copy_from_slice(&row);
    }
}

fn fill_rect(pm: &mut Pixmap, r: Rect, paint: &Paint, clip: Option<IRect>) {
    let Some(r) = cut(r, clip) else { return };
    // tiny-skia 0.11's debug build asserts on a rect whose left and right
    // edges cut into two neighbouring columns, no whole one between (its
    // release build, as 0.12, fills just the two): widened a pixel to the
    // right its left column is filled the same, widened to the left its
    // right one; the other pixels those fill are put back.
    match edges(r, (pm.width(), pm.height())) {
        Some([l, t, rr, b]) if l & 0xff != 0 && rr & 0xff != 0 && rr >> 8 == (l >> 8) + 1 => {
            let (x, w) = (l >> 8, pm.width() as usize);
            let (cols, rows) = ((x - 1).max(0)..(x + 3).min(w as i32), (t >> 8)..(b + 255) >> 8);
            let at = |x: i32, y: i32| (y as usize * w + x as usize) * 4;
            for (keep, dl, dr) in [(x, 0.0, 1.0), (x + 1, -1.0, 0.0)] {
                let Some(wide) = Rect::from_ltrb(r.left() + dl, r.top(), r.right() + dr, r.bottom()) else { continue };
                let under: Vec<u8> = rows.clone().flat_map(|y| pm.data()[at(cols.start, y)..at(cols.end, y)].to_vec()).collect();
                pm.fill_rect(wide, paint, Transform::identity(), None);
                let d = pm.data_mut();
                for (y, row) in rows.clone().zip(under.chunks_exact((cols.end - cols.start) as usize * 4)) {
                    for (c, px) in cols.clone().zip(row.chunks_exact(4)).filter(|(c, _)| *c != keep) {
                        d[at(c, y)..at(c, y) + 4].copy_from_slice(px);
                    }
                }
            }
        }
        _ => pm.fill_rect(r, paint, Transform::identity(), None),
    }
}

#[allow(clippy::too_many_arguments)]
fn round(pm: &mut Pixmap, s: f32, up: f32, b: (f32, f32, f32, f32), r: f32, c: Rgb, a: f32) {
    if let Some(path) = round_path(s, up, b, r) {
        pm.fill_path(&path, &paint_of(c, a), FillRule::Winding, Transform::identity(), None);
    }
}

/// The path a rounded rectangle op fills, moved up `up` rows.
pub fn round_path(s: f32, up: f32, (x, y, w, h): (f32, f32, f32, f32), r: f32) -> Option<tiny_skia::Path> {
    if w <= 0.0 || h <= 0.0 {
        return None;
    }
    let (x, y, w, h) = (x * s, y * s - up, w * s, h * s);
    let r = (r * s).min(w / 2.0).min(h / 2.0);
    let k = 0.5523 * r;
    let mut pb = PathBuilder::new();
    pb.move_to(x + r, y);
    pb.line_to(x + w - r, y);
    pb.cubic_to(x + w - r + k, y, x + w, y + r - k, x + w, y + r);
    pb.line_to(x + w, y + h - r);
    pb.cubic_to(x + w, y + h - r + k, x + w - r + k, y + h, x + w - r, y + h);
    pb.line_to(x + r, y + h);
    pb.cubic_to(x + r - k, y + h, x, y + h - r + k, x, y + h - r);
    pb.line_to(x, y + r);
    pb.cubic_to(x, y + r - k, x + r - k, y, x + r, y);
    pb.close();
    pb.finish()
}

/// The path a circle op fills, moved up `up` rows.
pub fn circle_path(s: f32, up: f32, cx: f32, cy: f32, r: f32) -> Option<tiny_skia::Path> {
    PathBuilder::from_circle(cx * s, cy * s - up, r * s)
}

#[allow(clippy::too_many_arguments)]
fn polygon(pm: &mut Pixmap, s: f32, up: f32, pts: &[(f32, f32)], fill: Rgb, edge: Rgb, t: f32) {
    let mut pb = PathBuilder::new();
    for (i, &(x, y)) in pts.iter().enumerate() {
        if i == 0 {
            pb.move_to(x * s, y * s - up);
        } else {
            pb.line_to(x * s, y * s - up);
        }
    }
    pb.close();
    let Some(path) = pb.finish() else { return };
    pm.fill_path(&path, &paint_of(fill, 1.0), FillRule::Winding, Transform::identity(), None);
    let stroke = Stroke { width: t * s, ..Stroke::default() };
    pm.stroke_path(&path, &paint_of(edge, 1.0), &stroke, Transform::identity(), None);
}

/// A solid paint's colour as tiny-skia's pipeline blends it: premultiplied,
/// 0..255 a channel.
pub fn paint_rgba(c: Rgb, a: f32) -> [u16; 4] {
    let p = Color::from_rgba8(c.0, c.1, c.2, (a.clamp(0.0, 1.0) * 255.0) as u8).premultiply();
    [p.red(), p.green(), p.blue(), p.alpha()].map(|v| (v * 255.0 + 0.5) as u16)
}

/// A rect op's edges as tiny-skia fills them, in 1/256 pixels, cut to the
/// clip and to a picture of `size`; None where it fills nothing.
pub fn rect_edges((x, y, w, h): (f32, f32, f32, f32), s: f32, up: f32, clip: Option<IRect>, size: (u32, u32)) -> Option<[i32; 4]> {
    edges(cut(Rect::from_xywh(x * s, y * s - up, w * s, h * s)?, clip)?, size)
}

/// r's edges as tiny-skia fills it on a picture of `size`, in 1/256 pixels.
fn edges(r: Rect, size: (u32, u32)) -> Option<[i32; 4]> {
    let r = r.intersect(&Rect::from_xywh(0.0, 0.0, size.0 as f32, size.1 as f32)?)?;
    let dot8 = |v: f32| (((v * 65536.0) as i32) + 0x80) >> 8;
    let e = [dot8(r.left()), dot8(r.top()), dot8(r.right()), dot8(r.bottom())];
    (e[0] < e[2] && e[1] < e[3]).then_some(e)
}

/// The pixels whose centres are in v0..v1.
fn centres(v0: f32, v1: f32) -> (i32, i32) {
    let c = |v: f32| (v.clamp(-1e6, 1e6) - 0.5).ceil() as i32;
    (c(v0), c(v1))
}

/// The pixels a fade fills on a picture of `size` inside the clip, and
/// each of their rows' alpha.
#[allow(clippy::too_many_arguments)]
pub fn fade_rows((x, y, w, h): (f32, f32, f32, f32), s: f32, up: f32, a0: f32, a1: f32, clip: Option<IRect>, size: (u32, u32)) -> Option<(IRect, Vec<u8>)> {
    let (top, bottom) = (y * s - up, (y + h) * s - up);
    if bottom <= top {
        return None;
    }
    let (x0, x1) = centres(x * s, (x + w) * s);
    let (y0, y1) = centres(top, bottom);
    let mut r = IRect::new(x0, y0, x1, y1).intersect(&IRect::new(0, 0, size.0 as i32, size.1 as i32));
    if let Some(cl) = clip {
        r = r.intersect(&cl);
    }
    if r.is_empty() {
        return None;
    }
    let rows = (r.y0..r.y1)
        .map(|row| {
            let t = ((row as f32 + 0.5 - top) / (bottom - top)).clamp(0.0, 1.0);
            ((a0 + (a1 - a0) * t).clamp(0.0, 1.0) * 255.0 + 0.5) as u8
        })
        .collect();
    Some((r, rows))
}

/// One colour from alpha a0 at the box's top to a1 at its bottom, a row
/// at a time (each row one alpha), in integers: a gradient's per-pixel
/// floating point is most of drawing the standby screen's scrim.
#[allow(clippy::too_many_arguments)]
fn fade(pm: &mut Pixmap, s: f32, up: f32, b: (f32, f32, f32, f32), c: Rgb, a0: f32, a1: f32, clip: Option<IRect>) {
    let pw = pm.width() as i32;
    let Some((r, rows)) = fade_rows(b, s, up, a0, a1, clip, (pm.width(), pm.height())) else { return };
    let d = pm.data_mut();
    for (row, &a) in (r.y0..r.y1).zip(&rows) {
        let a = a as u32;
        if a == 0 {
            continue;
        }
        let pre = |v: u8| (v as u32 * a + 127) / 255;
        let px = [pre(c.0), pre(c.1), pre(c.2), a];
        let k = 255 - a;
        let at = (row * pw) as usize * 4;
        for p in d[at + r.x0 as usize * 4..at + r.x1 as usize * 4].chunks_exact_mut(4) {
            for i in 0..4 {
                p[i] = (px[i] + (p[i] as u32 * k + 127) / 255).min(255) as u8;
            }
        }
    }
}

/// A glyph's coverage of one pixel, in integers.
fn blend(pm: &mut Pixmap, x: i32, y: i32, c: Rgb, cov: f32) {
    if cov > 0.0 {
        blend_byte(pm, x, y, c, (cov.min(1.0) * 255.0 + 0.5) as u32);
    }
}

/// `blend_byte` of a glyph's coverage, w bytes a row, its top left at
/// (x, y): the rows and columns inside the pixmap found once, not for
/// each pixel.
fn blend_coverage(pm: &mut Pixmap, x: i32, y: i32, w: usize, cov: &[u8], c: Rgb) {
    let (pw, ph) = (pm.width() as i32, pm.height() as i32);
    let inside = |at: i32, n: usize, size: i32| ((-at).max(0) as usize).min(n)..((size - at).max(0) as usize).min(n);
    let (cols, rows) = (inside(x, w, pw), inside(y, cov.len().checked_div(w).unwrap_or(0), ph));
    if cols.is_empty() {
        return;
    }
    let d = pm.data_mut();
    for r in rows {
        let line = &cov[r * w + cols.start..r * w + cols.end];
        let at = ((y + r as i32) * pw + x + cols.start as i32) as usize * 4;
        for (px, &a) in d[at..at + line.len() * 4].chunks_exact_mut(4).zip(line) {
            if a == 0 {
                continue;
            }
            let (a, k) = (u32::from(a), 255 - u32::from(a));
            for (o, v) in px.iter_mut().zip([c.0 as u32, c.1 as u32, c.2 as u32, 255]) {
                *o = ((v * a + u32::from(*o) * k + 127) / 255) as u8;
            }
        }
    }
}

/// `blend` with the coverage as a byte (0 to 255).
fn blend_byte(pm: &mut Pixmap, x: i32, y: i32, c: Rgb, a: u32) {
    let (w, h) = (pm.width() as i32, pm.height() as i32);
    if x < 0 || y < 0 || x >= w || y >= h || a == 0 {
        return;
    }
    let k = 255 - a;
    let i = ((y * w + x) * 4) as usize;
    let d = pm.data_mut();
    for (j, v) in [c.0 as u32, c.1 as u32, c.2 as u32, 255].into_iter().enumerate() {
        d[i + j] = ((v * a + d[i + j] as u32 * k + 127) / 255) as u8;
    }
}

/// A glyph's font, id, scale (x, y) and the fractions of the pen and the
/// baseline, as bits.
pub type GlyphKey = (usize, u16, u32, u32, u32, u32);

/// A glyph as text lays it on (raster.rs keeps its coverage in an atlas):
/// where its coverage's top left pixel goes (moved up whole rows), its
/// size, and what tells its coverage from any other's. ab_glyph places the
/// outline by the fractions of the pen and the baseline, so the same glyph
/// at the same scale and fractions has the same coverage anywhere.
pub struct Glyph {
    pub key: GlyphKey,
    pub at: (i32, i32),
    pub size: (u32, u32),
    og: ab_glyph::OutlinedGlyph,
}

impl Glyph {
    /// Its coverage as `blend` lays it on, a byte a pixel, rows from the top.
    pub fn coverage(&self) -> Vec<u8> {
        coverage(&self.og)
    }
}

pub(crate) fn coverage(og: &ab_glyph::OutlinedGlyph) -> Vec<u8> {
    let bb = og.px_bounds();
    let w = bb.width() as usize;
    let mut out = vec![0u8; w * bb.height() as usize];
    og.draw(|x, y, cov| {
        if cov > 0.0 {
            out[y as usize * w + x as usize] = (cov.min(1.0) * 255.0 + 0.5) as u8;
        }
    });
    out
}

/// Bytes of glyph coverage the CPU keeps on a small panel, and at most on
/// any (37-motion.md §2.8, §2.14).
const COVERAGE_BYTES: usize = 1 << 20;
const COVERAGE_MAX: usize = 8 << 20;
/// Coverage bytes kept per panel pixel: three screens of a list of Han
/// characters, one keeping 0.28 bytes a pixel at 480x640@2 and at
/// 1080x2340@4.5 (first_use_bench, 37-motion.md §2.14).
const COVERAGE_PER_PIXEL: f64 = 0.84;

#[derive(Default)]
struct Coverages {
    at: HashMap<GlyphKey, Arc<[u8]>>,
    bytes: usize,
    cap: usize,
    hits: u64,
    ahead: u64,
    misses: u64,
}

impl Coverages {
    fn cap(&self) -> usize {
        if self.cap == 0 { COVERAGE_BYTES } else { self.cap }
    }
}

/// The bytes of coverage kept for a panel of w x h pixels.
pub fn coverage_cap(w: u32, h: u32) -> usize {
    ((f64::from(w) * f64::from(h) * COVERAGE_PER_PIXEL) as usize).clamp(COVERAGE_BYTES, COVERAGE_MAX)
}

/// Sizes this thread's kept coverage for a panel of w x h pixels.
pub fn size_coverage(w: u32, h: u32) {
    COVERAGES.with(|c| c.borrow_mut().cap = coverage_cap(w, h));
}

thread_local! {
    static COVERAGES: RefCell<Coverages> = RefCell::new(Coverages::default());
}

/// Glyph og's coverage, rasterized the first time its key is drawn (or
/// taken from the warm-up's store, warm.rs); a coverage of another size
/// than og's (its key the same) is not used. A Han character's font
/// (learn) tells the warm-up where the glyph was newly drawn.
fn kept_coverage(key: GlyphKey, og: &ab_glyph::OutlinedGlyph, learn: Option<&'static FontRef<'static>>) -> Arc<[u8]> {
    let bb = og.px_bounds();
    let n = bb.width() as usize * bb.height() as usize;
    COVERAGES.with(|c| {
        let mut c = c.borrow_mut();
        if let Some(v) = c.at.get(&key).filter(|v| v.len() == n).cloned() {
            c.hits += 1;
            return v;
        }
        if let Some(f) = learn {
            crate::warm::drawn(f, key, og.glyph());
        }
        let v = match crate::warm::GATE.coverage(&key).filter(|v| v.len() == n) {
            Some(v) => {
                c.ahead += 1;
                v
            }
            None => {
                c.misses += 1;
                Arc::from(coverage(og))
            }
        };
        if c.bytes + n > c.cap() {
            c.at.clear();
            c.bytes = 0;
        }
        c.bytes += n;
        if let Some(old) = c.at.insert(key, v.clone()) {
            c.bytes -= old.len();
        }
        v
    })
}

/// Glyphs drawn on the CPU from kept coverage, from the warm-up's
/// (each the first time since the kept coverage last went), and
/// rasterized, so far (this thread).
pub fn coverage_counts() -> (u64, u64, u64) {
    COVERAGES.with(|c| {
        let c = c.borrow();
        (c.hits, c.ahead, c.misses)
    })
}

/// Bytes of glyph coverage kept (this thread).
pub fn coverage_bytes() -> usize {
    COVERAGES.with(|c| c.borrow().bytes)
}

/// The glyphs of a text op as `draw_text` lays them on.
#[allow(clippy::too_many_arguments)]
pub fn glyphs(fonts: &'static Fonts, s: f32, face: Shown, size: f32, x: f32, y: f32, text: &str, up: i32) -> Vec<Glyph> {
    let main = fonts.face_laid(face);
    let base = (y * s) + main.ascent_at(main.scale(s, size));
    let mut pen = x * s;
    let mut out = Vec::new();
    for ch in text.chars() {
        let l = fonts.laid(face, ch);
        let px = l.scale(s, size);
        if let Some(og) = outline_glyph(l.font, l.id.with_scale_and_position(px, ab_glyph::point(pen, base))) {
            let bb = og.px_bounds();
            let key = (l.font as *const FontRef as usize, l.id.0, px.x.to_bits(), px.y.to_bits(), pen.fract().to_bits(), base.fract().to_bits());
            out.push(Glyph { key, at: (bb.min.x as i32, bb.min.y as i32 - up), size: (bb.width() as u32, bb.height() as u32), og });
        }
        pen += l.advance_at(px);
    }
    out
}

/// The panel pixels a marquee's box (logical x0, y0, x1, y1) shows text in.
fn cut_rect((x0, y0, x1, y1): (f32, f32, f32, f32), s: f32) -> IRect {
    let p = |v: f32| (v * s).clamp(-1e6, 1e6).round() as i32;
    IRect::new(p(x0), p(y0), p(x1), p(y1))
}

/// Where text shows (panel pixels), over how many columns from each side
/// its coverage fades in (none at 0), and the share of it taken.
#[derive(Clone, Copy)]
struct Cut {
    r: IRect,
    fade: (f32, f32),
    a: f32,
}

impl Cut {
    /// What share of a glyph's coverage shows at pixel (x, y).
    fn cover(&self, x: i32, y: i32) -> f32 {
        if !self.r.contains(x, y) {
            return 0.0;
        }
        let c = x as f32 + 0.5;
        let side = |d: f32, f: f32| if f > 0.0 { (d / f).clamp(0.0, 1.0) } else { 1.0 };
        side(c - self.r.x0 as f32, self.fade.0) * side(self.r.x1 as f32 - c, self.fade.1) * self.a.clamp(0.0, 1.0)
    }
}

/// Text with its top at y: painted onto the pixmap given (only the glyphs
/// that reach into the clip), moved up whole rows, shown only where cut
/// lets it, or only measured; returns the width.
#[allow(clippy::too_many_arguments)]
fn draw_text(mut to: Option<(&mut Pixmap, Option<IRect>, i32)>, fonts: &'static Fonts, s: f32, face: Shown, size: f32, x: f32, y: f32, text: &str, c: Rgb, cut: Option<Cut>) -> f32 {
    let main = fonts.face_laid(face);
    let base = (y * s) + main.ascent_at(main.scale(s, size));
    let mut pen = x * s;
    for ch in text.chars() {
        let l = fonts.laid(face, ch);
        let (f, id, px) = (l.font, l.id, l.scale(s, size));
        if let Some((pm, clip, up)) = to.as_mut() {
            let g = id.with_scale_and_position(px, ab_glyph::point(pen, base));
            if let Some(og) = outline_glyph(f, g) {
                let bb = og.px_bounds();
                let (bx, by) = (bb.min.x as i32, bb.min.y as i32 - *up);
                let reach = IRect::new(bx, by, bb.max.x.ceil() as i32 + 1, bb.max.y.ceil() as i32 + 1 - *up);
                let inside = clip.is_none_or(|c| c.intersects(&reach)) && cut.is_none_or(|k| k.r.intersects(&reach));
                if inside {
                    match cut {
                        None if caching() => {
                            let key = (f as *const FontRef as usize, id.0, px.x.to_bits(), px.y.to_bits(), pen.fract().to_bits(), base.fract().to_bits());
                            let cov = kept_coverage(key, &og, crate::warm::han(ch).then_some(f));
                            blend_coverage(pm, bx, by, bb.width() as usize, &cov, c);
                        }
                        None => og.draw(|gx, gy, cov| blend(pm, bx + gx as i32, by + gy as i32, c, cov)),
                        Some(k) => og.draw(|gx, gy, cov| {
                            let (px, py) = (bx + gx as i32, by + gy as i32);
                            blend(pm, px, py, c, cov * k.cover(px, py));
                        }),
                    }
                }
            }
        }
        pen += l.advance_at(px);
    }
    pen / s - x
}

/// A picture scaled into its box at once (the phone body around a
/// snapshot).
fn scaled(pm: &mut Pixmap, s: f32, src: &Pixmap, (x, y, w, h): (f32, f32, f32, f32), pixelated: bool) {
    let t = Transform::from_scale(w * s / src.width() as f32, h * s / src.height() as f32).post_translate(x * s, y * s);
    let quality = if pixelated { FilterQuality::Nearest } else { FilterQuality::Bilinear };
    pm.draw_pixmap(0, 0, src.as_ref(), &PixmapPaint { quality, ..PixmapPaint::default() }, t, None);
}

/// A picture as it is shown: scaled into its box once, at its size and
/// place on the panel (premultiplied pixels of the rectangle it covers).
/// Drawing it again lays these on, so a repaint, a band or a snapshot
/// scales nothing: every way of drawing goes through the same pixels.
/// The GPU (raster.rs) keeps its texture by key.
pub struct Patch {
    pub key: u64,
    pub rect: IRect,
    pub px: Vec<u8>,
}

fn patch(size: (u32, u32), src: &Pixmap, key: u64, t: Transform, quality: FilterQuality) -> Option<Rc<Patch>> {
    let pk = {
        let mut h = std::collections::hash_map::DefaultHasher::new();
        (key, size, matches!(quality, FilterQuality::Nearest)).hash(&mut h);
        hash_f(&mut h, &[t.sx, t.kx, t.ky, t.sy, t.tx, t.ty]);
        h.finish()
    };
    if caching() {
        let hit = CACHE.with(|c| {
            let mut c = c.borrow_mut();
            let frame = c.frame;
            c.patches.get_mut(&pk).map(|(p, used)| {
                *used = frame;
                p.clone()
            })
        });
        if hit.is_some() {
            return hit;
        }
    }
    let full = Rect::from_xywh(0.0, 0.0, src.width() as f32, src.height() as f32)?;
    let b = PathBuilder::from_rect(full).transform(t)?.bounds();
    let c = |v: f32| v.clamp(-1e6, 1e6);
    let r = IRect::new(c(b.left()).floor() as i32, c(b.top()).floor() as i32, c(b.right()).ceil() as i32, c(b.bottom()).ceil() as i32)
        .intersect(&IRect::new(0, 0, size.0 as i32, size.1 as i32));
    if r.is_empty() {
        return None;
    }
    let mut tmp = Pixmap::new((r.x1 - r.x0) as u32, (r.y1 - r.y0) as u32)?;
    tmp.draw_pixmap(0, 0, src.as_ref(), &PixmapPaint { quality, ..PixmapPaint::default() }, t.post_translate(-r.x0 as f32, -r.y0 as f32), None);
    let p = Rc::new(Patch { key: pk, rect: r, px: tmp.take() });
    if caching() {
        CACHE.with(|c| {
            let mut c = c.borrow_mut();
            let frame = c.frame;
            c.patches.insert(pk, (p.clone(), frame));
        });
    }
    Some(p)
}

/// The patch an image op lays on a picture of `size`, moved up `up` rows.
pub fn image_patch(size: (u32, u32), s: f32, up: f32, src: &Pixmap, key: u64, (x, y, w, h): (f32, f32, f32, f32), pixelated: bool) -> Option<Rc<Patch>> {
    let t = Transform::from_scale(w * s / src.width() as f32, h * s / src.height() as f32).post_translate(x * s, y * s - up);
    let quality = if pixelated { FilterQuality::Nearest } else { FilterQuality::Bilinear };
    patch(size, src, key, t, quality)
}

/// A frame's picture scaled into its box (through its patch), where it is
/// in the clip.
#[allow(clippy::too_many_arguments)]
fn blit(pm: &mut Pixmap, s: f32, up: f32, src: &Pixmap, key: u64, b: (f32, f32, f32, f32), pixelated: bool, clip: Option<IRect>) {
    let Some(p) = image_patch((pm.width(), pm.height()), s, up, src, key, b, pixelated) else { return };
    let mut r = p.rect;
    if let Some(c) = clip {
        r = r.intersect(&c);
    }
    if r.is_empty() {
        return;
    }
    let (w, pw) = (pm.width() as i32, (p.rect.x1 - p.rect.x0) as usize);
    let n = (r.x1 - r.x0) as usize * 4;
    let d = pm.data_mut();
    for y in r.y0..r.y1 {
        let si = ((y - p.rect.y0) as usize * pw + (r.x0 - p.rect.x0) as usize) * 4;
        let di = (y * w + r.x0) as usize * 4;
        over(&mut d[di..di + n], &p.px[si..si + n]);
    }
}

/// The panel pixels a video's box covers, moved up `up` rows: those its
/// picture's patch would (`patch`), the GPU putting the frame in all of
/// them.
pub fn video_rect(s: f32, up: f32, (x, y, w, h): (f32, f32, f32, f32)) -> IRect {
    let c = |v: f32| v.clamp(-1e6, 1e6);
    IRect::new(c(x * s).floor() as i32, c(y * s - up).floor() as i32, c((x + w) * s).ceil() as i32, c((y + h) * s - up).ceil() as i32)
}

/// A lifted video's newest frame as the GPU puts it (layers.rs's
/// `composed`): scaled into its box, its edge pixels repeated out to the
/// whole of its rectangle.
pub fn film(pm: &mut Pixmap, v: &crate::layers::Video) {
    let img = Image { w: v.src.0, h: v.src.1, surface: v.id.clone(), seq: v.seq, ..Image::default() };
    let Some((src, _)) = decoded(&img) else { return };
    let t = Transform::from_scale(v.at.2 / src.width() as f32, v.at.3 / src.height() as f32).post_translate(v.at.0, v.at.1);
    let quality = if v.pixelated { FilterQuality::Nearest } else { FilterQuality::Bilinear };
    let p = Paint { shader: tiny_skia::Pattern::new((*src).as_ref(), tiny_skia::SpreadMode::Pad, quality, 1.0, t), anti_alias: false, ..Paint::default() };
    if let Some(r) = Rect::from_ltrb(v.rect.x0 as f32, v.rect.y0 as f32, v.rect.x1 as f32, v.rect.y1 as f32) {
        pm.fill_rect(r, &p, Transform::identity(), None);
    }
}

/// Pixels made transparent where r is in the clip: a lifted video's place.
fn hole(pm: &mut Pixmap, r: IRect, clip: Option<IRect>) {
    let (w, h) = (pm.width() as i32, pm.height() as i32);
    let mut r = r.intersect(&IRect::new(0, 0, w, h));
    if let Some(c) = clip {
        r = r.intersect(&c);
    }
    if r.is_empty() {
        return;
    }
    let d = pm.data_mut();
    for y in r.y0..r.y1 {
        d[(y * w + r.x0) as usize * 4..(y * w + r.x1) as usize * 4].fill(0);
    }
}

/// Premultiplied pixels laid over others, in integers (the GPU path's
/// compose shader does the same sums, gpu.rs).
pub fn over(d: &mut [u8], s: &[u8]) {
    for (dp, sp) in d.chunks_exact_mut(4).zip(s.chunks_exact(4)) {
        match sp[3] {
            0 => {}
            255 => dp.copy_from_slice(sp),
            a => {
                let k = 255 - a as u32;
                for i in 0..4 {
                    dp[i] = (sp[i] as u32 + (dp[i] as u32 * k + 127) / 255).min(255) as u8;
                }
            }
        }
    }
}

/// Rows of src (premultiplied) over pm, moved down by dy, in rows
/// rows.0..rows.1 and the clip.
pub fn layer(pm: &mut Pixmap, src: &Pixmap, from: IRect, dy: i32, rows: (i32, i32), clip: Option<IRect>) {
    let (w, h) = (pm.width() as i32, pm.height() as i32);
    if (src.width() as i32, src.height() as i32) != (w, h) {
        return;
    }
    let mut r = IRect::new(from.x0, from.y0 + dy, from.x1, from.y1 + dy).intersect(&IRect::new(0, rows.0.max(0), w, rows.1.min(h)));
    if let Some(c) = clip {
        r = r.intersect(&c);
    }
    if r.is_empty() {
        return;
    }
    let s = src.data();
    let d = pm.data_mut();
    for y in r.y0..r.y1 {
        let (si, di) = (((y - dy) * w + r.x0) as usize * 4, (y * w + r.x0) as usize * 4);
        let n = (r.x1 - r.x0) as usize * 4;
        over(&mut d[di..di + n], &s[si..si + n]);
    }
}

/// Decoded pictures and icons kept between frames, and the pictures as
/// shown (Patch): decoding a photo, reading an icon's PNG and scaling them
/// is most of a full draw on the screens that have them. Cleared of what
/// the last frames did not use.
#[derive(Default)]
struct Cache {
    images: HashMap<u64, (Rc<Pixmap>, u64)>,
    icons: HashMap<String, (u64, Option<Rc<Pixmap>>, u64)>,
    patches: HashMap<u64, (Rc<Patch>, u64)>,
    frame: u64,
}

/// What the cache may hold of pictures the last frames did not use, and
/// how many icons and of what size.
const CACHE_SPARE: usize = 16 << 20;
const CACHE_ICONS: usize = 256;
const CACHE_ICON_SPARE: usize = 4 << 20;

thread_local! {
    static CACHE: RefCell<Cache> = RefCell::new(Cache::default());
}

/// Off, every draw decodes again (the benchmark's "before").
pub static CACHING: AtomicBool = AtomicBool::new(true);

fn caching() -> bool {
    CACHING.load(Ordering::Relaxed)
}

/// A frame begins: what the one before last did not use may go.
pub fn next_frame() {
    CACHE.with(|c| {
        let mut c = c.borrow_mut();
        c.frame += 1;
        let keep = c.frame.saturating_sub(2);
        let bytes: usize = c.images.values().filter(|(_, f)| *f < keep).map(|(p, _)| p.data().len()).sum();
        if bytes > CACHE_SPARE {
            c.images.retain(|_, (_, f)| *f >= keep);
        }
        let bytes: usize = c.patches.values().filter(|(_, f)| *f < keep).map(|(p, _)| p.px.len()).sum();
        if bytes > CACHE_SPARE {
            c.patches.retain(|_, (_, f)| *f >= keep);
        }
        let bytes: usize = c.icons.values().filter(|(_, _, f)| *f < keep).filter_map(|(_, p, _)| p.as_ref()).map(|p| p.data().len()).sum();
        if c.icons.len() > CACHE_ICONS || bytes > CACHE_ICON_SPARE {
            c.icons.retain(|_, (_, _, f)| *f >= keep);
        }
    });
}

/// The panel off: what is redrawn cheaply goes (glyph outlines and
/// coverage, characters laid out, the icons the last frame did not use); decoded and scaled
/// pictures stay within CACHE_SPARE.
pub fn release() {
    CACHE.with(|c| {
        let mut c = c.borrow_mut();
        let last = c.frame;
        c.icons.retain(|_, (_, _, f)| *f >= last);
    });
    OUTLINES.with(|o| *o.borrow_mut() = (HashMap::new(), 0));
    COVERAGES.with(|c| {
        let mut c = c.borrow_mut();
        (c.at, c.bytes) = (HashMap::new(), 0);
    });
    METRICS.with(|m| *m.borrow_mut() = Metrics::default());
}

/// What the caches hold (bytes): decoded pictures, pictures as shown,
/// icons, glyph outlines; and how many icons.
pub fn cached() -> (usize, usize, usize, usize, usize) {
    let (images, patches, icons, n) = CACHE.with(|c| {
        let c = c.borrow();
        let icons = c.icons.values().filter_map(|(_, p, _)| p.as_ref()).map(|p| p.data().len()).sum();
        (c.images.values().map(|(p, _)| p.data().len()).sum(), c.patches.values().map(|(p, _)| p.px.len()).sum(), icons, c.icons.len())
    });
    (images, patches, icons, OUTLINES.with(|o| o.borrow().1), n)
}

fn image_key(img: &Image) -> u64 {
    let mut h = std::collections::hash_map::DefaultHasher::new();
    (img.w, img.h).hash(&mut h);
    if img.surface.is_empty() {
        img.rgb.hash(&mut h);
        if let Some(b) = &img.blur {
            (b.w, b.h, &b.rgb).hash(&mut h);
        }
    } else {
        (&img.surface, img.seq).hash(&mut h);
    }
    h.finish()
}

fn decode(img: &Image) -> Option<Pixmap> {
    if img.rgb.is_empty() && img.surface.is_empty() {
        return img.blur.as_ref().and_then(blurred);
    }
    let raw = if img.surface.is_empty() {
        base64::engine::general_purpose::STANDARD.decode(&img.rgb).ok()?
    } else {
        match crate::surfaces::get(&img.surface) {
            Some((sw, sh, px)) if sw == img.w && sh == img.h => px,
            _ => return None,
        }
    };
    if raw.len() < (img.w * img.h * 3) as usize {
        return None;
    }
    let mut src = Pixmap::new(img.w, img.h)?;
    for (i, px) in src.data_mut().chunks_exact_mut(4).enumerate() {
        px[0] = raw[i * 3];
        px[1] = raw[i * 3 + 1];
        px[2] = raw[i * 3 + 2];
        px[3] = 255;
    }
    Some(src)
}

/// Times a thumbnail's pixels are scaled up before they are smoothed.
const BLUR_UP: usize = 4;
/// The most pixels a side a thumbnail is taken with (the Shell sends 32).
const BLUR_MAX: u32 = 64;

/// A thumbnail's few pixels made ready to fill a picture's place: scaled up
/// BLUR_UP times (bilinear) and smoothed by two box blurs as wide (about a
/// Gaussian), so the place shows soft colour rather than squares, however
/// large it is drawn.
fn blurred(b: &crate::frame::Blur) -> Option<Pixmap> {
    let (sw, sh) = (b.w as usize, b.h as usize);
    if sw == 0 || sh == 0 || b.w > BLUR_MAX || b.h > BLUR_MAX {
        return None;
    }
    let raw = base64::engine::general_purpose::STANDARD.decode(&b.rgb).ok()?;
    if raw.len() < sw * sh * 3 {
        return None;
    }
    let (w, h) = (sw * BLUR_UP, sh * BLUR_UP);
    let mut px = vec![0f32; w * h * 3];
    let near = |v: usize, n: usize| {
        let f = ((v as f32 + 0.5) / BLUR_UP as f32 - 0.5).clamp(0.0, (n - 1) as f32);
        (f.floor() as usize, (f.floor() as usize + 1).min(n - 1), f.fract())
    };
    for y in 0..h {
        let (y0, y1, ty) = near(y, sh);
        for x in 0..w {
            let (x0, x1, tx) = near(x, sw);
            for c in 0..3 {
                let at = |xx: usize, yy: usize| raw[(yy * sw + xx) * 3 + c] as f32;
                let top = at(x0, y0) * (1.0 - tx) + at(x1, y0) * tx;
                let bottom = at(x0, y1) * (1.0 - tx) + at(x1, y1) * tx;
                px[(y * w + x) * 3 + c] = top * (1.0 - ty) + bottom * ty;
            }
        }
    }
    for _ in 0..2 {
        box_blur(&mut px, w, h, BLUR_UP);
    }
    let mut pm = Pixmap::new(w as u32, h as u32)?;
    for (i, p) in pm.data_mut().chunks_exact_mut(4).enumerate() {
        p[0] = px[i * 3].round() as u8;
        p[1] = px[i * 3 + 1].round() as u8;
        p[2] = px[i * 3 + 2].round() as u8;
        p[3] = 255;
    }
    Some(pm)
}

/// A box blur of radius r of w × h RGB, across and then down, the edge
/// pixels repeated past the edges.
fn box_blur(px: &mut [f32], w: usize, h: usize, r: usize) {
    let mut tmp = vec![0f32; px.len()];
    let n = (2 * r + 1) as f32;
    for y in 0..h {
        for x in 0..w {
            for c in 0..3 {
                let s: f32 = (0..2 * r + 1).map(|k| px[(y * w + (x + k).saturating_sub(r).min(w - 1)) * 3 + c]).sum();
                tmp[(y * w + x) * 3 + c] = s / n;
            }
        }
    }
    for y in 0..h {
        for x in 0..w {
            for c in 0..3 {
                let s: f32 = (0..2 * r + 1).map(|k| tmp[((y + k).saturating_sub(r).min(h - 1) * w + x) * 3 + c]).sum();
                px[(y * w + x) * 3 + c] = s / n;
            }
        }
    }
}

fn decoded(img: &Image) -> Option<(Rc<Pixmap>, u64)> {
    let key = image_key(img);
    if !caching() {
        return decode(img).map(|p| (Rc::new(p), key));
    }
    CACHE.with(|c| {
        let mut c = c.borrow_mut();
        let frame = c.frame;
        if let Some((p, used)) = c.images.get_mut(&key) {
            *used = frame;
            return Some((p.clone(), key));
        }
        let p = Rc::new(decode(img)?);
        c.images.insert(key, (p.clone(), frame));
        Some((p, key))
    })
}

/// An icon PNG from an app package: size-checked before decoding.
fn load_icon(path: &str) -> Option<Pixmap> {
    const MAX_BYTES: u64 = 512 << 10;
    const MAX_SIDE: u32 = 256;
    if std::fs::metadata(path).map(|m| m.len() > MAX_BYTES).unwrap_or(true) {
        return None;
    }
    let p = Pixmap::load_png(path).ok()?;
    (p.width() <= MAX_SIDE && p.height() <= MAX_SIDE).then_some(p)
}

/// The icon at path, read again when the file changed (its size and time).
fn icon_of(path: &str) -> Option<(Rc<Pixmap>, u64)> {
    let stamp = {
        let m = std::fs::metadata(path).ok()?;
        let mut h = std::collections::hash_map::DefaultHasher::new();
        (path, m.len(), m.modified().ok()).hash(&mut h);
        h.finish()
    };
    if !caching() {
        return load_icon(path).map(|p| (Rc::new(p), stamp));
    }
    CACHE.with(|c| {
        let mut c = c.borrow_mut();
        let frame = c.frame;
        if let Some((st, p, used)) = c.icons.get_mut(path) {
            if *st == stamp {
                *used = frame;
                return p.clone().map(|p| (p, stamp));
            }
        }
        let p = load_icon(path).map(Rc::new);
        c.icons.insert(path.to_string(), (stamp, p.clone(), frame));
        p.map(|p| (p, stamp))
    })
}

/// Glyph outlines by face and glyph, and their curves' bytes.
type Outlines = (HashMap<(usize, u16), Option<ab_glyph::Outline>>, usize);

thread_local! {
    static OUTLINES: RefCell<Outlines> = RefCell::new((HashMap::new(), 0));
    /// Outlines this thread took from the warm-up's store, and parsed.
    static OUTLINED: std::cell::Cell<(u64, u64)> = const { std::cell::Cell::new((0, 0)) };
}

/// Glyph outlines this thread took from the warm-up's store (warm.rs) and
/// parsed itself, so far.
pub fn outline_counts() -> (u64, u64) {
    OUTLINED.with(|c| c.get())
}

/// The outlines kept at most: so many glyphs, so many bytes of curves.
const OUTLINES_MAX: usize = 4096;
const OUTLINE_BYTES: usize = 8 << 20;

/// Glyph outlines kept: Noto CJK's outlines are CFF, interpreted anew
/// every time a glyph is drawn otherwise. One the warm-up's store has is
/// taken from there each time, not kept twice. Full, they all go.
fn outline_glyph(f: &FontRef<'static>, g: ab_glyph::Glyph) -> Option<ab_glyph::OutlinedGlyph> {
    if !caching() {
        return f.outline_glyph(g);
    }
    let key = (f as *const FontRef as usize, g.id.0);
    let outline = OUTLINES.with(|o| {
        let (o, bytes) = &mut *o.borrow_mut();
        if let Some(out) = o.get(&key) {
            return out.clone();
        }
        let ahead = crate::warm::GATE.outline(key);
        OUTLINED.with(|c| {
            let (w, p) = c.get();
            c.set(if ahead.is_some() { (w + 1, p) } else { (w, p + 1) });
        });
        if let Some(out) = ahead {
            return out;
        }
        let out = f.outline(g.id);
        let size = out.as_ref().map_or(0, |l| l.curves.len() * std::mem::size_of::<ab_glyph::OutlineCurve>());
        if o.len() >= OUTLINES_MAX || *bytes + size > OUTLINE_BYTES {
            o.clear();
            *bytes = 0;
        }
        *bytes += size;
        o.insert(key, out.clone());
        out
    })?;
    Some(outlined(f, g, outline))
}

/// Glyph g of font f laid on as text draws it, from its outline.
pub(crate) fn outlined(f: &FontRef<'static>, g: ab_glyph::Glyph, outline: ab_glyph::Outline) -> ab_glyph::OutlinedGlyph {
    let scale = f.as_scaled(g.scale).scale_factor();
    ab_glyph::OutlinedGlyph::new(g, outline, scale)
}

/// A list recorded over the storage of an older one (layers.rs keeps the
/// one before the last): ops ..n are this frame's, the old ones after
/// them are written over in place, their text and points kept for the
/// new ops'.
#[derive(Default)]
struct Fill {
    list: Vec<Rec>,
    n: usize,
}

impl Fill {
    /// The old op's text in the next slot, emptied, if it has some.
    fn string(&mut self) -> String {
        match self.list.get_mut(self.n).map(|r| &mut r.op) {
            Some(Op::Text { text, .. } | Op::Marquee { text, .. }) => {
                let mut t = std::mem::take(text);
                t.clear();
                t
            }
            _ => String::new(),
        }
    }

    /// The old op's points in the next slot, emptied, if it has some.
    fn points(&mut self) -> Vec<(f32, f32)> {
        match self.list.get_mut(self.n).map(|r| &mut r.op) {
            Some(Op::Polygon { pts, .. }) => {
                let mut p = std::mem::take(pts);
                p.clear();
                p
            }
            _ => Vec::new(),
        }
    }

    fn push(&mut self, rec: Rec) {
        match self.list.get_mut(self.n) {
            Some(slot) => *slot = rec,
            None => self.list.push(rec),
        }
        self.n += 1;
    }

    fn done(mut self) -> Vec<Rec> {
        self.list.truncate(self.n);
        self.list
    }
}

pub struct Canvas {
    pub pm: Pixmap,
    pub s: f32,
    pub w: f32,
    pub h: f32,
    pub fonts: &'static Fonts,
    /// Secure images (payment codes) are masked in snapshots, never on the
    /// panel: the user must see them, nothing else may.
    pub mask_secure: bool,
    /// How far the focus highlight has faded in (paint's focus motion);
    /// below 0 the focused row draws none (paint slides one over it).
    pub focus_mix: f32,
    /// What is drawn from here on is in the top layer (the status bar,
    /// banner, overlays and toast), over the page.
    pub top: bool,
    /// Whether a focused field draws its text cursor (it blinks).
    pub caret: bool,
    /// How far the end of a list nudges the focused row's highlight
    /// (paint's bump), logical pixels.
    pub nudge: (f32, f32),
    /// For the row drawn next: how long it has had the focus, where its
    /// text cut with an ellipsis scrolls into view (paint's marquee), and
    /// how long the text takes a panel pixel; None, it shows cut. And how
    /// many panel pixels that text scrolls.
    pub marquee: Option<(std::time::Duration, std::time::Duration)>,
    pub marquee_run: u32,
    /// How far what the overlay's phase moves goes in a cycle (logical
    /// pixels, rounded to panel pixels where drawn); None: nothing drawn
    /// said.
    pub phase_run: Option<f32>,
    /// Where the focus was drawn (logical x, y, width, height): the
    /// focused row or tile, the menu entry chosen, the dialog; the
    /// magnifier zooms around it.
    pub focus_box: Option<(f32, f32, f32, f32)>,
    /// Text changing in place morphs (morph.rs) while a frame is drawn;
    /// None: pictures drawn once to move show text as it is.
    pub morphs: Option<crate::morph::Morphs>,
    /// Recording for the GPU's composition: videos are Op::Video, which
    /// the GPU may compose itself (`video`).
    pub videos: bool,
    /// Recording: ops go here, not onto pm.
    rec: Option<Fill>,
    /// Between begin_body and end_body: the body's ops, recorded either way.
    body: Option<Fill>,
    /// The older list's body, written over by the body recorded.
    spare_body: Option<Rc<Body>>,
    size: (u32, u32),
}

impl Canvas {
    pub fn new(width: u32, height: u32, scale: f32, fonts: &'static Fonts) -> Canvas {
        let s = if scale > 0.0 { scale } else { 1.0 };
        let (width, height) = (width.max(1), height.max(1));
        Canvas {
            pm: Pixmap::new(width, height).unwrap(),
            s,
            w: width as f32 / s,
            h: height as f32 / s,
            fonts,
            mask_secure: true,
            focus_mix: 1.0,
            top: false,
            caret: true,
            nudge: (0.0, 0.0),
            marquee: None,
            marquee_run: 0,
            phase_run: None,
            focus_box: None,
            morphs: None,
            videos: false,
            rec: None,
            body: None,
            spare_body: None,
            size: (width, height),
        }
    }

    /// A canvas that lists what is drawn on it (take it with `take`).
    pub fn recording(width: u32, height: u32, scale: f32, fonts: &'static Fonts) -> Canvas {
        let mut cv = Canvas::new(1, 1, scale, fonts);
        let (width, height) = (width.max(1), height.max(1));
        (cv.w, cv.h, cv.size) = (width as f32 / cv.s, height as f32 / cv.s, (width, height));
        cv.rec = Some(Fill::default());
        cv
    }

    /// A recording canvas records into list's storage (an older frame's,
    /// nothing else holding its body): its ops are written over. What it
    /// records is the same.
    pub fn refill(&mut self, mut list: Vec<Rec>) {
        let Some(rec) = self.rec.as_mut().filter(|r| r.n == 0) else { return };
        self.spare_body = list.iter_mut().find(|r| matches!(&r.op, Op::Body(b) if Rc::strong_count(b) == 1 && Rc::weak_count(b) == 0)).and_then(|r| match std::mem::replace(&mut r.op, Op::Clear(Rgb(0, 0, 0))) {
            Op::Body(b) => Some(b),
            _ => None,
        });
        rec.list = list;
    }

    /// What a recording canvas recorded.
    pub fn take(&mut self) -> Vec<Rec> {
        self.rec.take().map(Fill::done).unwrap_or_default()
    }

    /// The canvas's size in panel pixels.
    pub fn size(&self) -> (u32, u32) {
        self.size
    }

    /// A canvas that paints over a picture already drawn (the pointer over
    /// the frame under it).
    pub fn over(pm: Pixmap, scale: f32, fonts: &'static Fonts) -> Canvas {
        let s = if scale > 0.0 { scale } else { 1.0 };
        let (w, h) = (pm.width() as f32 / s, pm.height() as f32 / s);
        let size = (pm.width(), pm.height());
        Canvas { pm, s, w, h, fonts, mask_secure: false, focus_mix: 1.0, top: false, caret: true, nudge: (0.0, 0.0), marquee: None, marquee_run: 0, phase_run: None, focus_box: None, morphs: None, videos: false, rec: None, body: None, spare_body: None, size }
    }

    /// Where the next op is recorded, if it is.
    fn fill(&mut self) -> Option<&mut Fill> {
        self.body.as_mut().or(self.rec.as_mut())
    }

    fn put(&mut self, op: Op, width: f32) {
        if self.rec.is_none() && self.body.is_none() {
            op.paint(&mut self.pm, self.s, self.fonts, None, 0);
            return;
        }
        let rec = Rec { bbox: op.bbox(self.s, self.fonts, width), hash: op.hash(), top: self.top, op };
        if let Some(list) = self.fill() {
            list.push(rec);
        }
    }

    /// What is drawn from here to end_body is the page's body, at its
    /// place on the page not scrolled.
    pub fn begin_body(&mut self) {
        let list = self.spare_body.as_mut().and_then(Rc::get_mut).map(|b| std::mem::take(&mut b.list)).unwrap_or_default();
        self.body = Some(Fill { list, n: 0 });
    }

    /// The body drawn since begin_body, shown in screen rows rows.0..rows.1
    /// scrolled n rows, over bg; keep: see Body.
    pub fn end_body(&mut self, n: i32, rows: (i32, i32), keep: (i32, i32), bg: Rgb) {
        let Some(fill) = self.body.take() else { return };
        let b = Body { list: fill.done(), n, rows, keep, bg, band: self.size.1 as i32 };
        let body = match self.spare_body.take() {
            Some(mut rc) => match Rc::get_mut(&mut rc) {
                Some(slot) => {
                    *slot = b;
                    rc
                }
                None => Rc::new(b),
            },
            None => Rc::new(b),
        };
        self.put(Op::Body(body), 0.0);
    }

    /// A filled polygon with an edge of width t.
    pub fn polygon(&mut self, pts: &[(f32, f32)], fill: Rgb, edge: Rgb, t: f32) {
        let mut p = self.fill().map(Fill::points).unwrap_or_default();
        p.extend_from_slice(pts);
        self.put(Op::Polygon { pts: p, fill, edge, t }, 0.0);
    }

    pub fn clear(&mut self, c: Rgb) {
        self.put(Op::Clear(c), 0.0);
    }

    pub fn rect(&mut self, x: f32, y: f32, w: f32, h: f32, c: Rgb) {
        self.rect_a(x, y, w, h, c, 1.0);
    }

    /// One colour fading from alpha a0 at the top to a1 at the bottom, in one
    /// fill (bands would add up where they meet).
    #[allow(clippy::too_many_arguments)]
    pub fn fade(&mut self, x: f32, y: f32, w: f32, h: f32, c: Rgb, a0: f32, a1: f32) {
        self.put(Op::Fade { x, y, w, h, c, a0, a1 }, 0.0);
    }

    pub fn rect_a(&mut self, x: f32, y: f32, w: f32, h: f32, c: Rgb, a: f32) {
        if Rect::from_xywh(x * self.s, y * self.s, w * self.s, h * self.s).is_some() {
            self.put(Op::Rect { x, y, w, h, c, a }, 0.0);
        }
    }

    pub fn round(&mut self, x: f32, y: f32, w: f32, h: f32, r: f32, c: Rgb) {
        self.round_a(x, y, w, h, r, c, 1.0);
    }

    #[allow(clippy::too_many_arguments)]
    pub fn round_a(&mut self, x: f32, y: f32, w: f32, h: f32, r: f32, c: Rgb, a: f32) {
        if w <= 0.0 || h <= 0.0 {
            return;
        }
        self.put(Op::Round { x, y, w, h, r, c, a }, 0.0);
    }

    /// A rounded outline of width t.
    #[allow(clippy::too_many_arguments)]
    pub fn frame(&mut self, x: f32, y: f32, w: f32, h: f32, r: f32, t: f32, c: Rgb, inner: Rgb) {
        self.round(x, y, w, h, r, c);
        self.round(x + t, y + t, w - 2.0 * t, h - 2.0 * t, (r - t).max(0.0), inner);
    }

    pub fn circle(&mut self, cx: f32, cy: f32, r: f32, c: Rgb) {
        self.put(Op::Circle { cx, cy, r, c }, 0.0);
    }

    /// Width of text at a logical size.
    pub fn measure(&self, face: Face, size: f32, text: &str) -> f32 {
        let face = shown_face(face);
        let mut wsum = 0.0;
        for ch in text.chars() {
            let l = self.fonts.laid(face, ch);
            wsum += l.advance_at(l.scale(self.s, size));
        }
        wsum / self.s
    }

    /// Draws text with its top at y; returns the width.
    pub fn text(&mut self, face: Face, size: f32, x: f32, y: f32, text: &str, c: Rgb) -> f32 {
        let face = shown_face(face);
        if self.rec.is_none() && self.body.is_none() {
            return draw_text(Some((&mut self.pm, None, 0)), self.fonts, self.s, face, size, x, y, text, c, None);
        }
        let w = draw_text(None, self.fonts, self.s, face, size, x, y, text, c, None);
        let mut t = self.fill().map(Fill::string).unwrap_or_default();
        t.push_str(text);
        self.put(Op::Text { face, size, x, y, text: t, c }, w);
        w
    }

    /// Text with its top at y shown only in clip (x0, y0, x1, y1), fading
    /// in over its first and last columns (fade: left, right; 0 for none).
    #[allow(clippy::too_many_arguments)]
    pub fn marquee_text(&mut self, face: Face, size: f32, x: f32, y: f32, text: &str, c: Rgb, clip: (f32, f32, f32, f32), fade: (f32, f32)) {
        let mut t = self.fill().map(Fill::string).unwrap_or_default();
        t.push_str(text);
        self.put(Op::Marquee { face: shown_face(face), size, x, y, text: t, c, clip, fade, a: 1.0 }, 0.0);
    }

    /// Text with its top at y shown only in clip (x0, y0, x1, y1), its
    /// coverage taken a times: a character of text that changes in place.
    #[allow(clippy::too_many_arguments)]
    pub fn clipped_text(&mut self, face: Face, size: f32, x: f32, y: f32, text: &str, c: Rgb, clip: (f32, f32, f32, f32), a: f32) {
        if a > 0.0 && clip.0 < clip.2 && clip.1 < clip.3 {
            self.put(Op::Marquee { face: shown_face(face), size, x, y, text: text.to_string(), c, clip, fade: (0.0, 0.0), a }, 0.0);
        }
    }

    /// The height of a line of text at a logical size, ascent to descent.
    pub fn line_height(&self, face: Face, size: f32) -> f32 {
        let main = self.fonts.face(shown_face(face));
        size * main.height_unscaled() / main.units_per_em().unwrap_or(1000.0)
    }

    /// Cuts text to fit max_w, with an ellipsis.
    pub fn fit<'a>(&self, face: Face, size: f32, text: &'a str, max_w: f32) -> std::borrow::Cow<'a, str> {
        if self.measure(face, size, text) <= max_w {
            return text.into();
        }
        let ell = self.measure(face, size, "…");
        let mut out = String::new();
        let mut wsum = 0.0;
        for ch in text.chars() {
            let cw = self.measure(face, size, ch.encode_utf8(&mut [0; 4]));
            if wsum + cw + ell > max_w {
                break;
            }
            wsum += cw;
            out.push(ch);
        }
        (out + "…").into()
    }

    /// Breaks text into lines of at most max_w: anywhere between CJK
    /// characters, at spaces in Latin text.
    pub fn wrap(&self, face: Face, size: f32, text: &str, max_w: f32) -> Vec<String> {
        let mut lines = Vec::new();
        for para in text.split('\n') {
            let mut line = String::new();
            let mut wsum = 0.0;
            for ch in para.chars() {
                let cw = self.measure(face, size, ch.encode_utf8(&mut [0; 4]));
                if wsum + cw > max_w && !line.is_empty() {
                    let cut = if ch.is_ascii_alphanumeric() { line.rfind(' ') } else { None };
                    match cut {
                        Some(i) if i > 0 => {
                            let rest = line[i + 1..].to_string();
                            line.truncate(i);
                            lines.push(std::mem::take(&mut line));
                            line = rest;
                            wsum = self.measure(face, size, &line);
                        }
                        _ => {
                            lines.push(std::mem::take(&mut line));
                            wsum = 0.0;
                        }
                    }
                }
                line.push(ch);
                wsum += cw;
            }
            lines.push(line);
        }
        lines
    }

    /// A frame image drawn into the box, keeping its aspect ratio; returns the
    /// height used. Secure images are masked (snapshots never show them).
    pub fn image(&mut self, img: &Image, x: f32, y: f32, max_w: f32, max_h: f32) -> f32 {
        if img.w == 0 || img.h == 0 {
            return 0.0;
        }
        let k = (max_w / img.w as f32).min(max_h / img.h as f32);
        let (w, h) = (img.w as f32 * k, img.h as f32 * k);
        self.image_in(img, (x + (max_w - w) / 2.0, y, w, h));
        h
    }

    /// A video's frame (an image in a media surface) drawn as `image` does;
    /// recorded for the GPU's composition (`videos`), an Op::Video.
    pub fn video(&mut self, img: &Image, x: f32, y: f32, max_w: f32, max_h: f32) -> f32 {
        if !self.videos || img.surface.is_empty() || img.w == 0 || img.h == 0 || (img.secure && self.mask_secure) {
            return self.image(img, x, y, max_w, max_h);
        }
        let k = (max_w / img.w as f32).min(max_h / img.h as f32);
        let (w, h) = (img.w as f32 * k, img.h as f32 * k);
        let op = Op::Video { id: img.surface.clone(), seq: img.seq, src: (img.w, img.h), x: x + (max_w - w) / 2.0, y, w, h, pixelated: img.pixelated, lifted: false };
        self.put(op, 0.0);
        h
    }

    /// A frame image drawn filling the box; secure images masked.
    pub fn image_in(&mut self, img: &Image, (x, y, w, h): (f32, f32, f32, f32)) {
        if img.secure && self.mask_secure {
            self.secure_mask(x, y, w, h);
            return;
        }
        if let Some((src, key)) = decoded(img) {
            self.put(Op::Image { src, key, x, y, w, h, pixelated: img.pixelated }, 0.0);
        }
    }

    /// What a snapshot shows in place of a secure picture or text.
    pub fn secure_mask(&mut self, x: f32, y: f32, w: f32, h: f32) {
        self.rect(x, y, w, h, Rgb(0x2a, 0x2c, 0x36));
        let mut yy = y;
        while yy < y + h {
            self.rect(x, yy, w, 1.0, Rgb(0x3a, 0x3d, 0x4a));
            yy += 4.0;
        }
        let label = t("Secure screen");
        let lw = self.measure(Face::Bold, 11.0, label);
        self.text(Face::Bold, 11.0, x + (w - lw) / 2.0, y + h / 2.0 - 7.0, label, Rgb(0xf2, 0xc9, 0x4c));
    }

    /// Where a system-drawn code (an image with `code`) goes in a box w
    /// wide and at most max_h high: a whole number of panel pixels a
    /// module, as many as fit (a barcode, whose rows are all alike, may be
    /// cut down to its image's height), left and top on whole pixels,
    /// centred across; None when one pixel a module does not fit.
    pub fn code_box(&self, img: &Image, x: f32, y: f32, w: f32, max_h: f32) -> Option<(f32, f32, f32, f32)> {
        if img.w == 0 || img.h == 0 {
            return None;
        }
        let s = self.s;
        let (bw, bh, iw, ih) = ((w * s).floor(), (max_h * s).floor(), img.w as f32, img.h as f32);
        let bar = img.code == "bar";
        let k = if bar { (bw / iw).floor() } else { (bw / iw).min(bh / ih).floor() };
        let ph = if bar { (ih * k).min(bh) } else { ih * k };
        if k < 1.0 || ph < ih {
            return None;
        }
        let pw = iw * k;
        let (px, py) = ((x * s + (bw - pw) / 2.0).round(), (y * s).round());
        Some((px / s, py / s, pw / s, ph / s))
    }

    /// A picture drawn scaled into a box, at once (not recorded).
    pub fn blit(&mut self, src: &Pixmap, x: f32, y: f32, w: f32, h: f32, pixelated: bool) {
        scaled(&mut self.pm, self.s, src, (x, y, w, h), pixelated);
    }

    /// An icon PNG from an app package: size-checked before decoding.
    pub fn icon(&mut self, path: &str, x: f32, y: f32, size: f32) -> bool {
        if path.is_empty() {
            return false;
        }
        let Some((src, key)) = icon_of(path) else { return false };
        self.put(Op::Image { src, key, x, y, w: size, h: size, pixelated: false }, 0.0);
        true
    }

    /// Rows `from` of src (a premultiplied picture the canvas's size) over
    /// what is drawn, moved down dy pixels, only in rows clip.0..clip.1.
    pub fn layer(&mut self, src: Rc<Pixmap>, key: u64, from: IRect, dy: i32, clip: (i32, i32)) {
        self.put(Op::Layer { src, key, from, dy, clip }, 0.0);
    }

    pub fn png(&self) -> Result<Vec<u8>, String> {
        self.pm.encode_png().map_err(|e| e.to_string())
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    // The CJK collections are mapped from their files, not copied onto the
    // heap (about 40 MB resident in each renderer).
    #[test]
    fn the_fonts_are_mapped_not_copied() {
        if Fonts::load().is_err() {
            eprintln!("no fonts: skipped");
            return;
        }
        let maps = std::fs::read_to_string("/proc/self/maps").unwrap();
        assert!(maps.lines().any(|l| l.contains("NotoSansCJK-Regular")), "no mapping of the font file");
    }

    #[test]
    fn the_fonts_are_looked_for_where_fedora_and_debian_put_them() {
        for d in ["/usr/share/fonts/google-noto-sans-cjk-fonts", "/usr/share/fonts/opentype/noto"] {
            assert!(FONT_DIRS.contains(&d), "{d} is not looked in");
        }
    }

    /// This thread's page faults so far: minor, major.
    fn faults() -> (i64, i64) {
        // SAFETY: getrusage only fills in the struct it is given.
        let mut u: libc::rusage = unsafe { std::mem::zeroed() };
        unsafe { libc::getrusage(libc::RUSAGE_THREAD, &mut u) };
        (u.ru_minflt, u.ru_majflt)
    }

    struct Segments(usize);

    impl ttf_parser::OutlineBuilder for Segments {
        fn move_to(&mut self, _: f32, _: f32) {
            self.0 += 1;
        }
        fn line_to(&mut self, _: f32, _: f32) {
            self.0 += 1;
        }
        fn quad_to(&mut self, _: f32, _: f32, _: f32, _: f32) {
            self.0 += 1;
        }
        fn curve_to(&mut self, _: f32, _: f32, _: f32, _: f32, _: f32, _: f32) {
            self.0 += 1;
        }
        fn close(&mut self) {}
    }

    // A glyph drawn for the first time reads nothing of its font in: the
    // file is all mapped (and locked where allowed) when loaded, so no draw
    // waits for a page of it from the page cache or the disk (37-motion.md
    // §2.12). Outlining glyphs from all over a CJK collection, in each of
    // its faces, takes no page fault (mapped as a glyph needed it, about
    // 230); not locked (not root), a page or two may be taken back
    // meanwhile on a machine short of memory.
    #[test]
    fn a_glyph_drawn_first_reads_nothing_of_its_font_in() {
        let Some(data) = font_path("NotoSansCJK-Regular").and_then(|p| font_file(&p)) else {
            eprintln!("no fonts: skipped");
            return;
        };
        let faces: Vec<ttf_parser::Face> = (0..ttf_parser::fonts_in_collection(data).unwrap_or(1)).filter_map(|i| ttf_parser::Face::parse(data, i).ok()).collect();
        let mut seg = Segments(0);
        // The stack the interpreter of CFF's charstrings goes down to.
        std::hint::black_box([0u8; 64 << 10]);
        faces[0].outline_glyph(ttf_parser::GlyphId(1), &mut seg);
        let before = faults();
        let mut glyphs = 0;
        for face in &faces {
            let n = face.number_of_glyphs();
            for id in (0..n).step_by(usize::from(n / 500).max(1)) {
                glyphs += usize::from(face.outline_glyph(ttf_parser::GlyphId(id), &mut seg).is_some());
            }
        }
        let after = faults();
        let (minor, major) = (after.0 - before.0, after.1 - before.1);
        assert!(glyphs > 1000, "{glyphs} glyphs outlined");
        assert!(minor + major <= 2, "{minor} minor and {major} major page faults outlining {glyphs} glyphs ({} segments)", seg.0);
    }

    // What the caches keep of what the last two frames did not draw stays
    // within its bounds however much was drawn before: icons (each up to
    // 256 KB) within CACHE_ICON_SPARE though fewer than CACHE_ICONS, and
    // decoded pictures within CACHE_SPARE; glyph outlines within
    // OUTLINE_BYTES.
    #[test]
    fn the_caches_keep_within_their_bounds() {
        let Ok(fonts) = Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static Fonts = Box::leak(Box::new(fonts));
        let dir = std::env::temp_dir().join(format!("paint-icons-{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();
        let mut icon = Pixmap::new(256, 256).unwrap();
        for n in 0..64u8 {
            icon.fill(tiny_skia::Color::from_rgba8(n, 0, 0, 255));
            let p = dir.join(format!("{n}.png"));
            icon.save_png(&p).unwrap();
            next_frame();
            assert!(icon_of(p.to_str().unwrap()).is_some());
        }
        let _ = std::fs::remove_dir_all(&dir);
        let (_, _, icons, _, n) = cached();
        assert!(icons <= CACHE_ICON_SPARE + 3 * 256 * 1024, "{n} icons kept, {} KB", icons / 1024);
        let px = |n: u8| base64::engine::general_purpose::STANDARD.encode(vec![n; 512 * 512 * 3]);
        for n in 0..40u8 {
            next_frame();
            let img = Image { w: 512, h: 512, rgb: px(n), ..Image::default() };
            assert!(decoded(&img).is_some());
        }
        let (images, ..) = cached();
        assert!(images <= CACHE_SPARE + 3 * 512 * 512 * 4, "{} KB of pictures kept", images / 1024);
        let mut cv = Canvas::new(64, 64, 1.0, fonts);
        let han: String = (0x4e00..0x4e00 + 6000).filter_map(char::from_u32).collect();
        for chunk in han.chars().collect::<Vec<_>>().chunks(200) {
            cv.text(Face::Sans, 12.0, 0.0, 0.0, &chunk.iter().collect::<String>(), Rgb(0, 0, 0));
            let (.., outlines, _) = cached();
            assert!(outlines <= OUTLINE_BYTES, "{} KB of outlines kept", outlines / 1024);
            assert!(OUTLINES.with(|o| o.borrow().0.len()) <= OUTLINES_MAX);
        }
    }

    // A polygon with a thick edge and sharp corners paints only inside its
    // box: the miters reach twice the edge's width out (they reached past
    // a box of one width, so the damage and the GPU missed them).
    #[test]
    fn a_polygon_paints_inside_its_box() {
        let Ok(fonts) = Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static Fonts = Box::leak(Box::new(fonts));
        // Apex angles from just over the miter limit's (29 degrees) up.
        for (half, t) in [(0.27, 1.1), (0.3, 2.0), (0.4, 0.2), (0.58, 1.5)] {
            let pts = [(10.0, 30.0), (50.0, 30.0 - 40.0 * half), (50.0, 30.0 + 40.0 * half)];
            let mut cv = Canvas::recording(200, 180, 3.0, fonts);
            cv.polygon(&pts, Rgb(255, 255, 255), Rgb(200, 0, 0), t);
            let rec = cv.take().remove(0);
            let mut pm = Pixmap::new(200, 180).unwrap();
            rec.op.paint(&mut pm, 3.0, fonts, None, 0);
            for (i, px) in pm.data().chunks_exact(4).enumerate() {
                let (x, y) = (i as i32 % 200, i as i32 / 200);
                assert!(px[3] == 0 || rec.bbox.contains(x, y), "edge {t}: ({x}, {y}) painted outside {:?}", rec.bbox);
            }
        }
    }

    // The integer blending against the floating point it replaced: a
    // glyph's coverage and the scrim's rows land within a level of it.
    #[test]
    fn integer_blending_stays_within_a_level() {
        let mut pm = Pixmap::new(1, 1).unwrap();
        for d in (0..=255u8).step_by(15) {
            for v in (0..=255u8).step_by(17) {
                for k in 0..=64 {
                    let cov = k as f32 / 64.0;
                    pm.data_mut().copy_from_slice(&[d, d, d, 255]);
                    blend(&mut pm, 0, 0, Rgb(v, v, v), cov);
                    let want = (v as f32 * cov + d as f32 * (1.0 - cov)).round();
                    assert!((pm.data()[0] as f32 - want).abs() <= 1.0, "{v} over {d} at {cov}: {} for {want}", pm.data()[0]);
                    assert_eq!(pm.data()[3], 255);
                }
            }
        }
        let h = 300;
        let mut pm = Pixmap::new(2, h).unwrap();
        for (c, d, a0, a1) in [(Rgb(0, 0, 0), 200u8, 0.57, 0.12), (Rgb(255, 255, 255), 30, 0.0, 1.0), (Rgb(90, 140, 220), 128, 0.9, 0.3)] {
            pm.fill(Color::from_rgba8(d, d, d, 255));
            fade(&mut pm, 1.0, 0.0, (0.0, 0.0, 2.0, h as f32), c, a0, a1, None);
            for row in 0..h as usize {
                let t = (row as f32 + 0.5) / h as f32;
                let a = a0 + (a1 - a0) * t;
                let want = (c.0 as f32 * a + d as f32 * (1.0 - a)).round();
                let got = pm.data()[row * 8];
                assert!((got as f32 - want).abs() <= 1.0, "row {row}: {got} for {want}");
            }
        }
    }

    // A rect whose left and right edges cut into two neighbouring columns,
    // no whole column between (tiny-skia 0.11's debug build asserted on it):
    // each column at the coverage fill_dot8 gives it, the pixels tiny-skia's
    // release build paints, at the picture's edges and inside a clip too.
    #[test]
    fn a_rect_between_two_columns_paints_both() {
        let Ok(fonts) = Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static Fonts = Box::leak(Box::new(fonts));
        let (w, h) = (160u32, 12u32);
        let paint = |r: (f32, f32, f32, f32), s: f32, c: Rgb, a: f32, clip: Option<IRect>| {
            let mut pm = Pixmap::new(w, h).unwrap();
            for (i, px) in pm.data_mut().chunks_exact_mut(4).enumerate() {
                let v = (i * 37 % 251) as u8;
                px.copy_from_slice(&[v, 255 - v, v / 2, 255]);
            }
            let before = pm.clone();
            Op::Rect { x: r.0, y: r.1, w: r.2, h: r.3, c, a }.paint(&mut pm, s, fonts, clip, 0);
            (before, pm)
        };
        let mut pm = Pixmap::new(w, h).unwrap();
        pm.fill(Color::WHITE);
        Op::Rect { x: 10.25, y: 2.5, w: 1.25, h: 4.25, c: Rgb(0, 0, 0), a: 1.0 }.paint(&mut pm, 1.0, fonts, None, 0);
        let col = |x: usize| (1..8).map(|y| pm.data()[(y * w as usize + x) * 4]).collect::<Vec<_>>();
        assert_eq!(col(10), [255, 159, 63, 63, 63, 111, 255]);
        assert_eq!(col(11), [255, 191, 127, 127, 127, 159, 255]);
        assert!([9, 12].iter().all(|&x| col(x).iter().all(|&v| v == 255)));
        let cases = [
            ((137.45854, 1.52812, 0.85160094, 9.313683), 1.0, 1.0, None),
            ((0.3, 0.2, 1.3, 11.5), 1.0, 0.6, None),
            ((158.6, 3.0, 1.2, 8.75), 1.0, 1.0, None),
            ((4.1, 1.25, 0.3, 0.5), 2.4, 0.35, None),
            ((20.7, 5.2, 0.5, 0.4), 1.0, 1.0, None),
            ((6.3, 0.4, 0.62, 3.1), 1.7, 1.0, Some(IRect::new(8, 2, 14, 9))),
        ];
        for (r, s, a, clip) in cases {
            let (before, pm) = paint(r, s, Rgb(200, 30, 90), a, clip);
            assert_ne!(before.data(), pm.data(), "{r:?} at {s}: nothing painted");
            if !cfg!(debug_assertions) {
                let mut want = before.clone();
                let r = cut(Rect::from_xywh(r.0 * s, r.1 * s, r.2 * s, r.3 * s).unwrap(), clip).unwrap();
                want.fill_rect(r, &paint_of(Rgb(200, 30, 90), a), Transform::identity(), None);
                assert_eq!(want.data(), pm.data(), "{r:?} at {s}: not tiny-skia's pixels");
            }
        }
    }

    const TEXTS: [&str; 4] = ["Kario 12:45 \u{901a}\u{8bdd} \u{8bbe}\u{7f6e}", "\u{9ad4}\u{8a2d} caf\u{e9} \u{3b1}\u{3b2} \u{416}", "\u{1f600}\u{260e} \u{2192} 99%", "mmmm \u{4e00}\u{4e00}\u{4e00} .,:;"];

    fn noise(w: u32, h: u32) -> Pixmap {
        let mut pm = Pixmap::new(w, h).unwrap();
        for (i, px) in pm.data_mut().chunks_exact_mut(4).enumerate() {
            let v = (i * 37 % 251) as u8;
            px.copy_from_slice(&[v, 255 - v, v / 2, 255]);
        }
        pm
    }

    // Text drawn from kept glyph coverage is byte for byte what
    // rasterizing every glyph from its outline draws (a marquee's line
    // with no fade still does that), at the bar phones' small sizes and
    // the scales and pen fractions the screens use, CJK, Latin, symbols
    // and a glyph no font has; drawn again, nothing is rasterized.
    #[test]
    fn kept_glyph_coverage_draws_what_rasterizing_did() {
        let Ok(fonts) = Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static Fonts = Box::leak(Box::new(fonts));
        let (w, h) = (300u32, 60u32);
        let whole = Cut { r: IRect::new(0, 0, w as i32, h as i32), fade: (0.0, 0.0), a: 1.0 };
        let mut draws = Vec::new();
        for s in [1.0, 1.5, 2.0, 2.4] {
            for size in [9.0, 11.0, 12.5, 14.0, 20.0] {
                for (k, text) in TEXTS.iter().enumerate() {
                    for face in [Face::Sans, Face::Bold, Face::Mono] {
                        draws.push((s, size, face, 3.0 + k as f32 * 0.37, 2.0 + k as f32 * 0.29, *text));
                    }
                }
            }
        }
        // Over every edge: a band's top and bottom cut its rows' glyphs.
        for (k, text) in TEXTS.iter().enumerate() {
            for (x, y) in [(-9.3, -7.1), (-4.6, 50.0), (125.0, -10.4), (115.0, 22.6)] {
                draws.push((2.0, 20.0 + k as f32, Face::Sans, x, y, *text));
            }
        }
        let draw = |cut: Option<Cut>| {
            draws
                .iter()
                .map(|&(s, size, face, x, y, text)| {
                    let mut pm = noise(w, h);
                    draw_text(Some((&mut pm, None, 0)), fonts, s, sc(face), size, x, y, text, Rgb(20, 40, 200), cut);
                    pm
                })
                .collect::<Vec<_>>()
        };
        let fresh = draw(Some(whole));
        let first = draw(None);
        let again = draw(None);
        for (i, d) in draws.iter().enumerate() {
            assert!(first[i] == fresh[i], "{d:?}: first draw from the kept coverage");
            assert!(again[i] == fresh[i], "{d:?}: drawn again");
        }
        // CACHING may be off a while for another test: asked directly.
        let keep = |pass: u32| {
            let (hits, _, misses) = coverage_counts();
            for &(s, size, face, x, y, text) in &draws {
                for g in glyphs(fonts, s, sc(face), size, x, y, text, 0) {
                    assert!(*kept_coverage(g.key, &g.og, None) == g.coverage(), "pass {pass}: {:?}", g.key);
                }
            }
            let (hits2, _, misses2) = coverage_counts();
            (hits2 - hits, misses2 - misses)
        };
        keep(1);
        let (hits, misses) = keep(2);
        assert_eq!(misses, 0, "asked again, nothing rasterized");
        assert!(hits > 0);
    }

    // The kept coverage stays within its bytes: big glyphs past them
    // start it over.
    #[test]
    fn kept_glyph_coverage_stays_within_its_bytes() {
        let Ok(fonts) = Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static Fonts = Box::leak(Box::new(fonts));
        let mut pm = Pixmap::new(400, 400).unwrap();
        for ch in "\u{6c38}\u{9f98}\u{9e70}\u{9b31}\u{56fd}\u{5bb6}\u{8bed}\u{8a00}\u{7535}\u{8bdd}".chars() {
            draw_text(Some((&mut pm, None, 0)), fonts, 2.0, sc(Face::Sans), 160.0, 10.0, 10.0, &ch.to_string(), Rgb(0, 0, 0), None);
            COVERAGES.with(|c| {
                let c = c.borrow();
                assert!(c.bytes <= c.cap() && c.bytes == c.at.values().map(|v| v.len()).sum::<usize>(), "{} bytes kept", c.bytes);
            });
        }
    }

    fn sc(face: Face) -> Shown {
        Shown { face, han: Han::Sc }
    }

    // U+9AA8 has a Simplified form and Taiwan's (Hong Kong's is a third);
    // U+76F4 is the same in both, Hong Kong's differs. Each set of forms
    // draws its own, Latin is the same in all, and a language tag picks
    // the set.
    #[test]
    fn each_language_has_its_own_han_forms() {
        for (tag, han) in [
            ("zh-Hans", Han::Sc),
            ("zh-Hant", Han::Tc),
            ("zh-Hant-HK", Han::Hk),
            ("zh_HK", Han::Hk),
            ("zh-TW", Han::Tc),
            ("zh-MO", Han::Tc),
            ("zh-Hans-HK", Han::Sc),
            ("zh", Han::Sc),
            ("en", Han::Sc),
            ("es", Han::Sc),
            ("ja", Han::Sc),
            ("", Han::Sc),
        ] {
            assert_eq!(Han::of(tag), han, "{tag:?}");
        }
        let Ok(fonts) = Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        if fonts.tc.is_none() || fonts.hk.is_none() {
            eprintln!("no TC or HK face: skipped");
            return;
        }
        let fonts: &'static Fonts = Box::leak(Box::new(fonts));
        let cover = |face: Face, han: Han, text: &str| -> Vec<Vec<u8>> {
            glyphs(fonts, 2.0, Shown { face, han }, 14.0, 1.0, 1.0, text, 0).iter().map(|g| g.coverage()).collect()
        };
        for face in [Face::Sans, Face::Bold, Face::Mono] {
            assert_ne!(cover(face, Han::Sc, "\u{9aa8}"), cover(face, Han::Tc, "\u{9aa8}"), "{face:?}");
            assert_eq!(cover(face, Han::Sc, "\u{76f4}"), cover(face, Han::Tc, "\u{76f4}"), "{face:?}");
            assert_ne!(cover(face, Han::Tc, "\u{76f4}"), cover(face, Han::Hk, "\u{76f4}"), "{face:?}");
            assert_eq!(cover(face, Han::Sc, "Kario 12:45"), cover(face, Han::Tc, "Kario 12:45"), "{face:?}");
        }
        let cv = Canvas::new(1, 1, 2.0, fonts);
        set_han(Han::Tc);
        let tc = cv.measure(Face::Sans, 14.0, "\u{9aa8}\u{8aaa} Kario");
        set_han(Han::Sc);
        assert_eq!(tc, cv.measure(Face::Sans, 14.0, "\u{9aa8}\u{8aaa} Kario"), "the same widths: a language lays text out alike");
    }

    // Switching the language back and forth, the same text at the same
    // place, size and pen fractions: the kept coverage never hands one
    // language's glyph to the other (each draw is what rasterizing its
    // own glyphs draws), and the keys the GPU's atlas keeps glyphs by
    // (raster.rs) differ as well.
    #[test]
    fn a_language_switch_draws_no_glyph_of_the_other() {
        let Ok(fonts) = Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        if fonts.tc.is_none() || fonts.hk.is_none() {
            eprintln!("no TC or HK face: skipped");
            return;
        }
        let fonts: &'static Fonts = Box::leak(Box::new(fonts));
        let (w, h, text) = (120u32, 50u32, "\u{9aa8}\u{76f4}\u{8aaa}");
        let whole = Cut { r: IRect::new(0, 0, w as i32, h as i32), fade: (0.0, 0.0), a: 1.0 };
        let draw = |han: Han, cut: Option<Cut>| {
            let mut pm = noise(w, h);
            draw_text(Some((&mut pm, None, 0)), fonts, 2.0, Shown { face: Face::Sans, han }, 14.0, 3.3, 2.7, text, Rgb(20, 40, 200), cut);
            pm
        };
        let fresh = [Han::Sc, Han::Tc, Han::Hk].map(|han| draw(han, Some(whole)));
        assert!(fresh[0] != fresh[1] && fresh[1] != fresh[2] && fresh[0] != fresh[2]);
        for (i, han) in [Han::Sc, Han::Tc, Han::Sc, Han::Hk, Han::Tc, Han::Sc, Han::Hk].into_iter().enumerate() {
            assert!(draw(han, None) == fresh[han as usize], "draw {i}: {han:?}");
        }
        let keys = |han: Han| -> Vec<GlyphKey> { glyphs(fonts, 2.0, Shown { face: Face::Sans, han }, 14.0, 3.3, 2.7, text, 0).iter().map(|g| g.key).collect() };
        let (s, t, k) = (keys(Han::Sc), keys(Han::Tc), keys(Han::Hk));
        assert!(s.iter().all(|g| !t.contains(g) && !k.contains(g)) && t.iter().all(|g| !k.contains(g)), "{s:?} {t:?} {k:?}");
    }

    thread_local! {
        /// The characters looked up in the fonts' tables (`Fonts::glyph`).
        pub static TABLE_READS: std::cell::Cell<u64> = const { std::cell::Cell::new(0) };
    }

    const LAID_TEXTS: [&str; 6] = ["Kario 12:45 Wi-Fi", "\u{8bbe}\u{7f6e} \u{8054}\u{7cfb}\u{4eba}\u{ff1a}\u{5f20}\u{4e09}", "\u{9aa8}\u{76f4}\u{8aaa}", "\u{2192}\u{2713}\u{2026}\u{00e9}\u{00df}", "\u{0627}\u{0644}\u{0639}", " \t"];

    // Text laid out from the kept metrics is where the fonts' tables put
    // it, to the bit: each character's font and glyph, its advance at
    // every scale and size, and the line's ascent are ab_glyph's own,
    // in every face and Han form, for fallback characters and spaces, the
    // first time and kept.
    #[test]
    fn kept_metrics_lay_text_where_the_fonts_tables_do() {
        let Ok(fonts) = Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static Fonts = Box::leak(Box::new(fonts));
        for face in [Face::Sans, Face::Bold, Face::Mono] {
            for han in [Han::Sc, Han::Tc, Han::Hk] {
                let f = Shown { face, han };
                for round in 0..2 {
                    for (s, size) in [(1.0, 12.0), (2.0, 13.5), (3.0, 17.0), (4.5, 14.0), (4.5, 24.0), (2.75, 11.0)] {
                        let main = fonts.face(f);
                        let px = |font: &FontRef<'static>| PxScale::from(size * s * (font.height_unscaled() / font.units_per_em().unwrap_or(1000.0)));
                        let m = fonts.face_laid(f);
                        assert!(std::ptr::eq(m.font, main), "{f:?}: the face's font");
                        assert_eq!(m.ascent_at(m.scale(s, size)).to_bits(), main.as_scaled(px(main)).ascent().to_bits(), "{f:?} at {s}, {size}: ascent");
                        for ch in LAID_TEXTS.iter().flat_map(|t| t.chars()) {
                            let (font, id) = fonts.glyph(f, ch);
                            let l = fonts.laid(f, ch);
                            assert!(std::ptr::eq(l.font, font) && l.id == id, "{f:?} {ch:?} (round {round}): font and glyph");
                            let (a, b) = (l.scale(s, size), px(font));
                            assert!(a.x.to_bits() == b.x.to_bits() && a.y.to_bits() == b.y.to_bits(), "{f:?} {ch:?} at {s}, {size}: scale");
                            assert_eq!(l.advance_at(a).to_bits(), font.as_scaled(b).h_advance(id).to_bits(), "{f:?} {ch:?} at {s}, {size}: advance");
                        }
                    }
                }
            }
        }
    }

    // Text measured, wrapped, cut and recorded again (every frame, every
    // step of a scroll or a glide records the screen again) looks up none
    // of its characters in the fonts' tables again.
    #[test]
    fn text_recorded_again_reads_no_font_table() {
        let Ok(fonts) = Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static Fonts = Box::leak(Box::new(fonts));
        let record = || {
            let mut cv = Canvas::recording(480, 640, 2.0, fonts);
            for (i, t) in LAID_TEXTS.iter().enumerate() {
                let y = i as f32 * 20.0;
                cv.text(Face::Sans, 13.0, 4.0, y, t, Rgb(0, 0, 0));
                cv.text(Face::Bold, 15.0, 4.0, y + 10.0, &cv.fit(Face::Bold, 15.0, t, 60.0), Rgb(0, 0, 0));
                for line in cv.wrap(Face::Sans, 12.0, &t.repeat(4), 200.0) {
                    cv.text(Face::Sans, 12.0, 4.0, y, &line, Rgb(0, 0, 0));
                }
            }
            cv.take().len()
        };
        let before = TABLE_READS.with(|n| n.get());
        assert!(record() > 0);
        let first = TABLE_READS.with(|n| n.get()) - before;
        assert!(record() > 0);
        let again = TABLE_READS.with(|n| n.get()) - before - first;
        assert!(first > 0 && again == 0, "recorded first: {first} characters looked up in the fonts' tables; again: {again}");
    }

    // `cargo test --release han_forms_resident -- --ignored --nocapture`:
    // the fonts' pages resident (the mappings' Rss) after a bar phone's
    // screen of the Shell's Traditional Chinese text is drawn in the
    // Simplified forms, then in Taiwan's; then the whole catalog in both
    // (37-motion.md §2.8).
    #[test]
    #[ignore]
    fn han_forms_resident() {
        let fonts: &'static Fonts = Box::leak(Box::new(Fonts::load().expect("fonts")));
        let src = std::fs::read_to_string(concat!(env!("CARGO_MANIFEST_DIR"), "/../shell/locale/zh-Hant.json")).expect("catalog");
        let mut lines: Vec<String> = serde_json::from_str::<HashMap<String, String>>(&src).unwrap().into_values().collect();
        lines.sort();
        let rss = || -> usize {
            let smaps = std::fs::read_to_string("/proc/self/smaps").unwrap();
            let (mut font, mut kb) = (false, 0);
            for l in smaps.lines() {
                if l.contains(" /") && !l.starts_with("Rss") {
                    font = l.contains("NotoSansCJK");
                } else if font && l.starts_with("Rss:") {
                    kb += l.split_whitespace().nth(1).unwrap().parse::<usize>().unwrap();
                }
            }
            kb
        };
        let draw = |han: Han, lines: &[String]| {
            let mut pm = Pixmap::new(480, 640).unwrap();
            for (i, l) in lines.iter().enumerate() {
                let face = Shown { face: if i % 5 == 0 { Face::Bold } else { Face::Sans }, han };
                draw_text(Some((&mut pm, None, 0)), fonts, 2.0, face, 13.0, 6.0, (i % 20) as f32 * 15.5, l, Rgb(0, 0, 0), None);
            }
        };
        let at_load = rss();
        let screen = &lines[..20];
        draw(Han::Sc, screen);
        let sc = rss();
        draw(Han::Tc, screen);
        let tc = rss();
        draw(Han::Sc, &lines);
        let all_sc = rss();
        draw(Han::Tc, &lines);
        let all_tc = rss();
        let chars: usize = screen.iter().map(|l| l.chars().count()).sum();
        println!("han_forms_resident: fonts' Rss {at_load} KB loaded; a screen ({chars} characters) in SC {sc} KB, then in TC {tc} KB (+{} KB)", tc - sc);
        println!("han_forms_resident: the catalog ({} strings) in SC {all_sc} KB, then in TC {all_tc} KB (+{} KB); a FontRef is {} bytes", lines.len(), all_tc - all_sc, std::mem::size_of::<FontRef>());
    }

    // `cargo test --release text_bench -- --ignored --nocapture`: a bar
    // phone's screen of text (480x640 at 2), drawn with and without the
    // kept coverage (37-motion.md §2.8).
    #[test]
    #[ignore]
    fn text_bench() {
        let fonts: &'static Fonts = Box::leak(Box::new(Fonts::load().expect("fonts")));
        let mut pm = Pixmap::new(480, 640).unwrap();
        let screen = |pm: &mut Pixmap| {
            for row in 0..20 {
                let text = TEXTS[row % TEXTS.len()];
                draw_text(Some((pm, None, 0)), fonts, 2.0, sc(if row % 5 == 0 { Face::Bold } else { Face::Sans }), 12.0 + (row % 3) as f32, 6.0, row as f32 * 15.5, text, Rgb(0, 0, 0), None);
            }
        };
        for keep in [false, true] {
            CACHING.store(keep, Ordering::Relaxed);
            let (h0, _, m0) = coverage_counts();
            let mut best = f64::MAX;
            for _ in 0..5 {
                let t = std::time::Instant::now();
                for _ in 0..20 {
                    screen(&mut pm);
                }
                best = best.min(t.elapsed().as_secs_f64() * 1000.0 / 20.0);
            }
            let (h1, _, m1) = coverage_counts();
            println!("text_bench: kept coverage {keep}: {best:.3} ms a screen; {} glyphs from kept coverage, {} rasterized", h1 - h0, m1 - m0);
        }
        CACHING.store(true, Ordering::Relaxed);
    }
}
