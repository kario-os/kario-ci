//! A flip's outer display (24-sku-framework.md §9.10.14): the Shell says
//! what it shows in "outer" messages (23-renderer-protocol.md §9); this
//! lays each out, draws it in black and white, puts it on the outer
//! display's own DRM device and answers once the panel holds it.
//!
//! The memory LCD's driver turns each pixel black or white at half gray
//! and dithers nothing, so the picture is 1-bit before it goes there: text
//! from a bitmap font (anti-aliased edges cut at a threshold come out
//! ragged), black on white (a reflective panel is brightest white), and
//! anything gray through a 4x4 Bayer matrix, the same pattern every frame,
//! so a picture that does not change does not shimmer.

use std::fs::OpenOptions;
use std::os::fd::{AsFd, BorrowedFd};
use std::path::{Path, PathBuf};

use ab_glyph::{Font, PxScale, ScaleFont};
use drm::buffer::{Buffer, DrmFourcc};
use drm::control::{connector, crtc, framebuffer, ClipRect, Device as ControlDevice, Mode, ModeTypeFlags};
use drm::Device as _;
use serde::Deserialize;

use crate::canvas::{as_emoji, presented, spaced, unseen, wrap_by, wrap_quote_by, Face, Fonts, Han, Shown};
use crate::frame;

/// What the Shell says the outer display shows (shell/outer.go's
/// OuterFrame): its number, its mode (idle, ring, call, alarm, off),
/// whether it is drawn whole, the status row, what is going on, the lines
/// under it, and whether the title and the detail are the system's own
/// text, which may wrap (`wrap`; else either may quote an app).
#[derive(Deserialize, Default, Clone, Debug, PartialEq)]
#[serde(default)]
pub struct Frame {
    pub n: u64,
    pub mode: String,
    pub full: bool,
    /// The UI language, as a frame's `lang`: the forms its Han characters
    /// are drawn in. "" from a Shell that does not say.
    pub lang: String,
    pub time: String,
    pub date: String,
    pub net: String,
    pub signal: i64,
    pub battery: i64,
    pub charging: bool,
    /// The battery has not answered yet: `battery` says nothing.
    pub battery_unknown: bool,
    pub head: String,
    pub title: String,
    pub detail: String,
    #[serde(deserialize_with = "frame::nullable")]
    pub lines: Vec<String>,
    pub wrap: bool,
}

/// The status row's net in airplane mode (shell/airplane.go's
/// airplaneMark): no signal bars then.
const AIRPLANE: &str = "\u{2708}";

/// The status row's height, the Shell's text UI's first row; its last
/// pixel row is the dotted line under it.
const STATUS: i32 = 16;
/// Left and right of the text.
const MARGIN: i32 = 2;
/// Between lines of text.
const LEADING: i32 = 2;
/// The idle time at most this many times the font's size: about 40 px
/// high at 12 px.
const TIME_SCALE: i32 = 4;
/// What is drawn half dark: the signal bars not lit, the status row's line.
const DIM: u8 = 128;
/// The most lines who calls takes.
const CALLER_LINES: usize = 2;

/// A space inside a number while a line is broken: no line breaks there.
const GLUED: char = '\u{a0}';
/// What a number is written with besides its digits ("+86 (10)
/// 6552-9988,,1234#"), GLUED among them.
const NUMBER_MARKS: &str = "+-()#*,.;/\u{a0}";

/// Whether a and b are both of a number, one of them a digit.
fn in_number(a: char, b: char) -> bool {
    let part = |c: char| c.is_ascii_digit() || NUMBER_MARKS.contains(c);
    part(a) && part(b) && (a.is_ascii_digit() || b.is_ascii_digit())
}

/// Whether s is a number and nothing else.
fn number(s: &str) -> bool {
    s.chars().any(|c| c.is_ascii_digit()) && s.chars().all(|c| c == ' ' || c.is_ascii_digit() || NUMBER_MARKS.contains(c))
}

/// s with each space inside a number GLUED.
fn glue(s: &str) -> String {
    let c: Vec<char> = s.chars().collect();
    (0..c.len()).map(|i| if c[i] == ' ' && i > 0 && i + 1 < c.len() && in_number(c[i - 1], c[i + 1]) { GLUED } else { c[i] }).collect()
}

/// The status row's level of a battery that has not answered yet, as the
/// Shell's text renderer writes it (shell/power.go's unknownLevel).
const UNKNOWN_LEVEL: &str = "--%";

/// The charging mark left of the battery's level, 5 dots wide.
const BOLT: [u8; 8] = [0b00011, 0b00110, 0b01100, 0b11111, 0b00110, 0b01100, 0b11000, 0b10000];

/// The Bayer matrix of order 4: a gray pixel is black where it is darker
/// than its place's threshold, (m + 1/2) / 16 of white.
const BAYER: [[u8; 4]; 4] = [[0, 8, 2, 10], [12, 4, 14, 6], [3, 11, 1, 9], [15, 7, 13, 5]];

/// Whether a gray (0 black, 255 white) at (x, y) is drawn black.
fn dark(v: u8, x: usize, y: usize) -> bool {
    u16::from(v) < u16::from(BAYER[y % 4][x % 4]) * 16 + 8
}

/// The outer display drawn, before it goes 1-bit: a gray a pixel, 0
/// black, 255 white.
struct Gray {
    w: usize,
    h: usize,
    px: Vec<u8>,
}

impl Gray {
    fn new(w: usize, h: usize) -> Gray {
        Gray { w, h, px: vec![255; w * h] }
    }

    fn set(&mut self, x: i32, y: i32, v: u8) {
        if x >= 0 && y >= 0 && (x as usize) < self.w && (y as usize) < self.h {
            self.px[y as usize * self.w + x as usize] = v;
        }
    }

    fn fill(&mut self, x0: i32, y0: i32, x1: i32, y1: i32, v: u8) {
        for y in y0.max(0)..y1.min(self.h as i32) {
            for x in x0.max(0)..x1.min(self.w as i32) {
                self.set(x, y, v);
            }
        }
    }

    fn bits(&self) -> Bits {
        let px = self.px.iter().enumerate().map(|(i, &v)| dark(v, i % self.w, i / self.w)).collect();
        Bits { w: self.w, h: self.h, px }
    }
}

/// The outer display's 1-bit picture, true where black.
#[derive(Clone, Debug, PartialEq)]
pub struct Bits {
    pub w: usize,
    pub h: usize,
    px: Vec<bool>,
}

impl Bits {
    pub fn white(w: usize, h: usize) -> Bits {
        Bits { w, h, px: vec![false; w * h] }
    }

    pub fn black(&self, x: usize, y: usize) -> bool {
        x < self.w && y < self.h && self.px[y * self.w + x]
    }

    /// As a binary PBM (netpbm's P4): rows of bits, the leftmost the
    /// highest, 1 black, each row padded to a byte.
    pub fn pbm(&self) -> Vec<u8> {
        let mut out = format!("P4\n{} {}\n", self.w, self.h).into_bytes();
        if self.w == 0 {
            return out;
        }
        for row in self.px.chunks(self.w) {
            for byte in row.chunks(8) {
                out.push(byte.iter().enumerate().fold(0, |b, (i, &on)| b | (u8::from(on) << (7 - i))));
            }
        }
        out
    }
}

/// A glyph of a bitmap font as BDF has it: its box, w x h dots whose
/// bottom left is x right of the pen and y up from the baseline, how far
/// the pen moves, and where its rows start in BitFont::rows (each
/// ceil(w / 8) bytes, the leftmost dot the highest bit).
#[derive(Clone, Copy, Debug, PartialEq)]
struct Glyph {
    w: u8,
    h: u8,
    x: i8,
    y: i8,
    adv: u8,
    at: u32,
}

/// A bitmap font (X11's BDF), each glyph found by its code point.
pub struct BitFont {
    /// Its size in pixels (PIXEL_SIZE), and its line's height above and
    /// below the baseline.
    size: i32,
    ascent: i32,
    descent: i32,
    glyphs: Vec<(u32, Glyph)>,
    rows: Vec<u8>,
}

impl BitFont {
    pub fn parse(text: &str) -> Result<BitFont, String> {
        let mut f = BitFont { size: 0, ascent: 0, descent: 0, glyphs: Vec::new(), rows: Vec::new() };
        let mut bbox = [0i32; 4];
        let (mut code, mut adv, mut bbx) = (None::<u32>, 0i32, None::<[i32; 4]>);
        // The glyph whose rows are being read (None: one left out), a row's bytes.
        let mut glyph: Option<(u32, Glyph)> = None;
        let mut bitmap = false;
        let mut row_bytes = 0usize;
        for line in text.lines() {
            let mut words = line.split_ascii_whitespace();
            let Some(key) = words.next() else { continue };
            if bitmap {
                if key == "ENDCHAR" {
                    bitmap = false;
                    if let Some((c, g)) = glyph.take() {
                        if f.rows.len() - g.at as usize == row_bytes * usize::from(g.h) {
                            f.glyphs.push((c, g));
                        } else {
                            f.rows.truncate(g.at as usize);
                        }
                    }
                } else if let Some((_, g)) = glyph {
                    for i in 0..row_bytes {
                        match key.get(2 * i..2 * i + 2).and_then(|h| u8::from_str_radix(h, 16).ok()) {
                            Some(b) => f.rows.push(b),
                            None => {
                                f.rows.truncate(g.at as usize);
                                glyph = None;
                                break;
                            }
                        }
                    }
                }
                continue;
            }
            let nums: Vec<i32> = words.filter_map(|w| w.parse().ok()).collect();
            match (key, nums.as_slice()) {
                ("PIXEL_SIZE", [n, ..]) => f.size = *n,
                ("FONT_ASCENT", [n, ..]) => f.ascent = *n,
                ("FONT_DESCENT", [n, ..]) => f.descent = *n,
                ("FONTBOUNDINGBOX", [w, h, x, y, ..]) => bbox = [*w, *h, *x, *y],
                ("STARTCHAR", _) => (code, adv, bbx) = (None, 0, None),
                ("ENCODING", [n, ..]) => code = u32::try_from(*n).ok(),
                ("DWIDTH", [n, ..]) => adv = *n,
                ("BBX", [w, h, x, y, ..]) => bbx = Some([*w, *h, *x, *y]),
                ("BITMAP", _) => {
                    bitmap = true;
                    let at = f.rows.len() as u32;
                    glyph = code.zip(bbx).and_then(|(c, [w, h, x, y])| {
                        let g = Glyph { w: u8::try_from(w).ok()?, h: u8::try_from(h).ok()?, x: i8::try_from(x).ok()?, y: i8::try_from(y).ok()?, adv: u8::try_from(adv).ok()?, at };
                        Some((c, g))
                    });
                    row_bytes = glyph.map_or(0, |(_, g)| usize::from(g.w).div_ceil(8));
                }
                _ => {}
            }
        }
        if f.glyphs.is_empty() {
            return Err("no glyphs".into());
        }
        if f.ascent == 0 && f.descent == 0 {
            (f.ascent, f.descent) = (bbox[1] + bbox[3], -bbox[3]);
        }
        if f.size <= 0 {
            f.size = f.ascent + f.descent;
        }
        f.glyphs.sort_by_key(|g| g.0);
        f.glyphs.dedup_by_key(|g| g.0);
        Ok(f)
    }

    pub fn load(path: &Path) -> Result<BitFont, String> {
        let raw = std::fs::read(path).map_err(|e| format!("{}: {e}", path.display()))?;
        BitFont::parse(&String::from_utf8_lossy(&raw)).map_err(|e| format!("{}: {e}", path.display()))
    }

    fn get(&self, c: char) -> Option<(Glyph, &[u8])> {
        let i = self.glyphs.binary_search_by_key(&(c as u32), |g| g.0).ok()?;
        let g = self.glyphs[i].1;
        let n = usize::from(g.w).div_ceil(8) * usize::from(g.h);
        Some((g, &self.rows[g.at as usize..g.at as usize + n]))
    }

    #[cfg(test)]
    fn has(&self, c: char) -> bool {
        self.get(c).is_some()
    }
}

/// Where the bitmap font is when PHONE_PAINT_OUTER_FONTS does not say:
/// Fusion Pixel's (OFL 1.1), as the image would install it.
pub const FONT_DIR: &str = "/usr/share/fonts/fusion-pixel";

/// The bitmap font's files for the Han forms, the first there taken:
/// Fusion Pixel's 12 px, proportional (else monospaced), in the forms the
/// UI language asks for, else the Simplified ones. Hong Kong's come from
/// Taiwan's where zh_hk is not there (the image has zh_hans and zh_tw).
pub fn font_files(dir: &Path, han: Han) -> Vec<PathBuf> {
    let forms: &[&str] = match han {
        Han::Sc => &["zh_hans"],
        Han::Tc => &["zh_tw", "zh_hant", "zh_hans"],
        Han::Hk => &["zh_hk", "zh_tw", "zh_hant", "zh_hans"],
    };
    let mut files = Vec::new();
    for form in forms {
        for spacing in ["proportional", "monospaced"] {
            files.push(dir.join(format!("fusion-pixel-12px-{spacing}-{form}.bdf")));
        }
    }
    files
}

/// The outer display's text: the bitmap font, and for a character it
/// lacks (or without it) the renderer's vector fonts at its size, cut at
/// half coverage; failing both, a box.
struct Pen<'a> {
    font: Option<&'a BitFont>,
    fonts: Option<&'static Fonts>,
    han: Han,
}

impl Pen<'_> {
    fn size(&self) -> i32 {
        self.font.map_or(12, |f| f.size)
    }

    fn ascent(&self) -> i32 {
        self.font.map_or(10, |f| f.ascent)
    }

    fn descent(&self) -> i32 {
        self.font.map_or(2, |f| f.descent)
    }

    fn line(&self) -> i32 {
        self.ascent() + self.descent()
    }

    /// How high s's glyphs reach above the baseline at k times the size:
    /// big text is placed by its ink, not by the font's line.
    fn reach(&self, s: &str, k: i32) -> i32 {
        let ink = s.chars().filter_map(|c| self.font?.get(c)).map(|(g, _)| i32::from(g.y) + i32::from(g.h)).max();
        ink.unwrap_or(self.ascent()) * k
    }

    /// The pen's advance over c, shown as an emoji or not (`as_emoji`), at
    /// k times the font's size, drawing it at (x, base) into g when given:
    /// a tab or a line break as a space, any other control character not at
    /// all (canvas.rs's `spaced`, `unseen`), never a box.
    fn glyph(&self, mut g: Option<&mut Gray>, c: char, emoji: bool, x: i32, base: i32, k: i32) -> i32 {
        if unseen(c) {
            return 0;
        }
        let c = if spaced(c) { ' ' } else { c };
        if let Some((gl, rows)) = self.font.and_then(|f| f.get(c)) {
            if let Some(g) = g {
                let stride = usize::from(gl.w).div_ceil(8);
                let top = base - (i32::from(gl.y) + i32::from(gl.h)) * k;
                for r in 0..usize::from(gl.h) {
                    for col in 0..usize::from(gl.w) {
                        if rows[r * stride + col / 8] & (0x80 >> (col % 8)) != 0 {
                            let (px, py) = (x + (i32::from(gl.x) + col as i32) * k, top + r as i32 * k);
                            g.fill(px, py, px + k, py + k, 0);
                        }
                    }
                }
            }
            return i32::from(gl.adv) * k;
        }
        if let Some(adv) = self.vector(g.as_deref_mut(), c, emoji, x, base, k) {
            return adv;
        }
        let em = self.size() * k;
        let w = if (c as u32) < 0x1100 { em / 2 } else { em };
        if let Some(g) = g {
            let (x0, x1, y0, y1) = (x + k, x + w - k, base - self.ascent() * k + k, base);
            g.fill(x0, y0, x1, y0 + k, 0);
            g.fill(x0, y1 - k, x1, y1, 0);
            g.fill(x0, y0, x0 + k, y1, 0);
            g.fill(x1 - k, y0, x1, y1, 0);
        }
        w
    }

    /// c in the renderer's vector fonts (canvas.rs's order, an emoji as
    /// wide as a Han character) at the bitmap font's size, if one has it:
    /// black where it covers half a pixel.
    fn vector(&self, g: Option<&mut Gray>, c: char, emoji: bool, x: i32, base: i32, k: i32) -> Option<i32> {
        let fonts = self.fonts?;
        let shown = Shown { face: Face::Sans, han: self.han };
        let font = fonts.order(shown, emoji).find(|f| f.glyph_id(c).0 != 0)?;
        let id = font.glyph_id(c);
        let (em, rise) = fonts.em_rise(font);
        let size = (self.size() * k) as f32;
        let px = PxScale::from(size * font.height_unscaled() / em);
        if let Some(g) = g {
            if let Some(og) = font.outline_glyph(id.with_scale_and_position(px, ab_glyph::point(x as f32, base as f32 - rise * size))) {
                let bb = og.px_bounds();
                og.draw(|gx, gy, cov| {
                    if cov >= 0.5 {
                        g.set(bb.min.x as i32 + gx as i32, bb.min.y as i32 + gy as i32, 0);
                    }
                });
            }
        }
        Some(font.as_scaled(px).h_advance(id).round() as i32)
    }

    fn width(&self, s: &str, k: i32) -> i32 {
        presented(s).map(|(c, emoji)| self.glyph(None, c, emoji, 0, 0, k)).sum()
    }

    fn text(&self, g: &mut Gray, s: &str, x: i32, base: i32, k: i32) {
        let mut x = x;
        for (c, emoji) in presented(s) {
            x += self.glyph(Some(g), c, emoji, x, base, k);
        }
    }

    fn center(&self, g: &mut Gray, s: &str, base: i32, k: i32) {
        let s = self.fit(s, g.w as i32 - 2 * MARGIN, k);
        let x = (g.w as i32 - self.width(&s, k)) / 2;
        self.text(g, &s, x, base, k);
    }

    /// s cut with an ellipsis to fit max pixels at k.
    fn fit(&self, s: &str, max: i32, k: i32) -> String {
        if self.width(s, k) <= max {
            return s.to_string();
        }
        self.ended(s, max, k)
    }

    /// s ending in an ellipsis, cut to fit max pixels at k ("" where not
    /// even that fits), never between a character and its variation
    /// selector (cut from its U+FE0F, it would be drawn as text).
    fn ended(&self, s: &str, max: i32, k: i32) -> String {
        let mut cut: Vec<char> = s.chars().collect();
        let mut next = None;
        loop {
            let t = format!("{}\u{2026}", cut.iter().collect::<String>().trim_end());
            if (cut.is_empty() || !matches!(next, Some('\u{fe0e}' | '\u{fe0f}'))) && self.width(&t, k) <= max {
                return t;
            }
            next = cut.pop();
            if next.is_none() {
                return String::new();
            }
        }
    }

    /// The pen's advance over c, next the character after it, at the
    /// font's size, a GLUED space a space's.
    fn adv(&self, c: char, next: Option<char>) -> f32 {
        self.glyph(None, if c == GLUED { ' ' } else { c }, as_emoji(c, next), 0, 0, 1) as f32
    }

    /// s in lines of max pixels, broken where the inner display breaks its
    /// lines (canvas.rs's wrap_by: beside a CJK character, at a space, a
    /// word longer than a line cut; never before closing or after opening
    /// marks) but not at a space inside a number; and whether a line is
    /// broken inside a number all the same (one longer than a line).
    fn wrap(&self, s: &str, max: i32) -> (Vec<String>, bool) {
        let lines = wrap_by(&glue(s), max as f32, |c, next| self.adv(c, next));
        let split = lines.windows(2).any(|p| p[0].chars().next_back().zip(p[1].chars().next()).is_some_and(|(a, b)| in_number(a, b)));
        (lines.iter().map(|l| l.replace(GLUED, " ")).collect(), split)
    }

    /// s on one line of max pixels: where it is longer, cut in its middle
    /// and its end kept, as the inner display cuts an app's text it quotes
    /// (canvas.rs's wrap_quote_by, all of s quoted); failing that, at its end.
    fn quote(&self, s: &str, max: i32) -> String {
        if self.width(s, 1) <= max {
            return s.to_string();
        }
        wrap_quote_by(s, &[[0, s.chars().count()]], max as f32, |c, next| self.adv(c, next))
            .filter(|l| l.len() == 1 && self.width(&l[0], 1) <= max)
            .map_or_else(|| self.fit(s, max, 1), |mut l| l.remove(0))
    }

    /// Who calls, as the system names them (a contact's name, a number), on
    /// at most CALLER_LINES lines of max pixels (`wrap`): a number, and a
    /// name that would break inside one, on one line (`quote`); a longer
    /// name keeps its first lines and its end, its middle cut.
    fn caller(&self, s: &str, max: i32) -> Vec<String> {
        let s: String = s.chars().map(|c| if c.is_control() || spaced(c) { ' ' } else { c }).collect();
        let (lines, split) = self.wrap(&s, max);
        if lines.len() <= 1 || split || number(&s) || lines[0].is_empty() {
            return vec![self.quote(&s, max)];
        }
        if lines.len() <= CALLER_LINES {
            return lines;
        }
        let mut rest = s.as_str();
        for l in &lines[..CALLER_LINES - 1] {
            let at = rest.char_indices().nth(l.chars().count()).map_or(rest.len(), |(i, _)| i);
            rest = rest[at..].trim_start_matches(' ');
        }
        let mut out = lines[..CALLER_LINES - 1].to_vec();
        out.push(self.quote(rest, max));
        out
    }

    /// An alarm's or alert's text in lines of max pixels (`wrap`), at most
    /// rows of them, the last ending in an ellipsis where there is more.
    fn paragraph(&self, s: &str, max: i32, rows: usize) -> Vec<String> {
        let (mut lines, _) = self.wrap(s, max);
        if lines.len() > rows {
            lines.truncate(rows.max(1));
            if let Some(last) = lines.last_mut() {
                *last = self.ended(last, max, 1);
            }
        }
        lines
    }

    /// The picture of f on a w x h panel.
    fn draw(&self, f: &Frame, w: usize, h: usize) -> Bits {
        let mut g = Gray::new(w, h);
        match f.mode.as_str() {
            "off" => {}
            "idle" => {
                self.status(&mut g, f);
                self.idle(&mut g, f);
            }
            _ => {
                self.status(&mut g, f);
                self.event(&mut g, f);
            }
        }
        g.bits()
    }

    /// The status row: signal bars and the network on the left, the
    /// battery's level (a bolt left of it while charging; UNKNOWN_LEVEL
    /// before the battery answers) on the right, a dotted line under it.
    fn status(&self, g: &mut Gray, f: &Frame) {
        let w = g.w as i32;
        let base = (STATUS - 1 - self.line()) / 2 + self.ascent();
        let mut x = MARGIN - 1;
        if f.net != AIRPLANE {
            for i in 0..4 {
                let bar = 3 + 2 * i as i32;
                g.fill(x, base - bar, x + 2, base, if i < f.signal { 0 } else { DIM });
                x += 3;
            }
            x += 2;
        }
        let level = if f.battery_unknown { UNKNOWN_LEVEL.to_string() } else { format!("{}%", f.battery) };
        let mut right = w - MARGIN - self.width(&level, 1);
        self.text(g, &level, right, base, 1);
        if f.charging {
            right -= 6;
            for (r, row) in BOLT.iter().enumerate() {
                for c in 0..5 {
                    if row & (0x10 >> c) != 0 {
                        g.set(right + c, base - 9 + r as i32, 0);
                    }
                }
            }
        }
        let net = self.fit(&f.net, right - 3 - x, 1);
        self.text(g, &net, x, base, 1);
        g.fill(0, STATUS - 1, w, STATUS, DIM);
    }

    /// Idle: the time as large as fits, the date under it, then as many of
    /// the lines (missed calls, messages, charging, the next alarm) as fit.
    fn idle(&self, g: &mut Gray, f: &Frame) {
        let (w, h) = (g.w as i32, g.h as i32);
        let k = (1..=TIME_SCALE).rev().find(|&k| self.width(&f.time, k) <= w - 2 * MARGIN).unwrap_or(1);
        let mut base = STATUS + 4 + self.reach(&f.time, k);
        self.center(g, &f.time, base, k);
        if !f.date.is_empty() {
            base += 2 * LEADING + self.ascent();
            self.center(g, &f.date, base, 1);
        }
        base += LEADING;
        for l in &f.lines {
            base += self.line() + LEADING;
            if base + self.descent() > h {
                break;
            }
            let l = self.fit(l, w - 2 * MARGIN, 1);
            self.text(g, &l, MARGIN, base, 1);
        }
    }

    /// Ringing, a call, an alarm: what it is, who or when (twice the size
    /// where it fits on a line), more about it and the lines, each centred.
    /// The system's own title (`wrap`) takes up to CALLER_LINES lines
    /// (`caller`) and an alarm's or alert's text as many as there are above
    /// the lines; otherwise each, which may be an app's, stays on one line,
    /// cut in its middle (`quote`).
    fn event(&self, g: &mut Gray, f: &Frame) {
        let h = g.h as i32;
        let wide = g.w as i32 - 2 * MARGIN;
        let step = self.line() + LEADING;
        let mut top = STATUS + 4;
        if !f.head.is_empty() {
            self.center(g, &f.head, top + self.ascent(), 1);
            top += step;
        }
        if !f.title.is_empty() {
            let (k, lines) = if self.width(&f.title, 2) <= wide {
                (2, vec![f.title.clone()])
            } else if f.wrap {
                (1, self.caller(&f.title, wide))
            } else {
                (1, vec![self.quote(&f.title, wide)])
            };
            let base = top + LEADING + self.reach(&lines[0], k);
            for (i, l) in lines.iter().enumerate() {
                self.center(g, l, base + i as i32 * step, k);
            }
            top = base + (lines.len() as i32 - 1) * step + self.descent() * k + LEADING;
        }
        if !f.detail.is_empty() {
            let lines = if f.wrap && f.mode == "alarm" {
                let below = f.lines.len() as i32 * step - if f.lines.is_empty() { LEADING } else { 0 };
                self.paragraph(&f.detail, wide, ((h - top - below) / step).max(1) as usize)
            } else {
                vec![self.quote(&f.detail, wide)]
            };
            for l in &lines {
                self.center(g, l, top + self.ascent(), 1);
                top += step;
            }
        }
        top += LEADING;
        for l in &f.lines {
            if top + self.line() > h {
                break;
            }
            self.center(g, l, top + self.ascent(), 1);
            top += step;
        }
    }
}

/// Where a picture goes: the panel, or a test's.
pub trait Show {
    fn show(&mut self, b: &Bits) -> Result<(), String>;
}

/// The outer display a renderer drives: its size, the bitmap font in each
/// Han form asked for so far, the panel (None headless; an error where it
/// was not found) and the picture it holds, which a snapshot writes.
pub struct Outer {
    w: usize,
    h: usize,
    dir: PathBuf,
    bitmaps: Vec<(Han, Option<BitFont>)>,
    fonts: Option<&'static Fonts>,
    panel: Option<Result<Box<dyn Show>, String>>,
    shown: Option<Bits>,
}

impl Outer {
    /// The bitmap font is looked for in dir (PHONE_PAINT_OUTER_FONTS, else
    /// FONT_DIR): the UI language's forms now, others when a frame's
    /// language asks (Landlock leaves /usr readable).
    pub fn new(size: (u32, u32), dir: PathBuf, fonts: Option<&'static Fonts>, panel: Option<Result<Box<dyn Show>, String>>) -> Outer {
        let mut o = Outer { w: size.0 as usize, h: size.1 as usize, dir, bitmaps: Vec::new(), fonts, panel, shown: None };
        o.bitmap(Han::of(crate::i18n::lang()));
        o
    }

    /// The outer display of the handshake, on its panel unless headless.
    pub fn open(spec: &frame::Outer, fonts: &'static Fonts, panel: Option<Result<Panel, String>>) -> Outer {
        let dir = std::env::var_os("PHONE_PAINT_OUTER_FONTS").filter(|d| !d.is_empty()).map_or_else(|| PathBuf::from(FONT_DIR), PathBuf::from);
        let panel = panel.map(|p| p.map(|p| Box::new(p) as Box<dyn Show>));
        Outer::new((spec.width, spec.height), dir, Some(fonts), panel)
    }

    fn bitmap(&mut self, han: Han) -> Option<&BitFont> {
        if !self.bitmaps.iter().any(|(h, _)| *h == han) {
            let mut said = Vec::new();
            let font = font_files(&self.dir, han).iter().find_map(|p| BitFont::load(p).map_err(|e| said.push(e)).ok());
            if font.is_none() {
                eprintln!("phone-paint: outer display: no bitmap font for {han:?} ({}); its text in the vector fonts", said.last().map_or("", String::as_str));
            }
            self.bitmaps.push((han, font));
        }
        self.bitmaps.iter().find(|(h, _)| *h == han).and_then(|(_, f)| f.as_ref())
    }

    /// The picture of f in the Han forms of its language (PHONE_LANG's
    /// where it names none).
    pub fn draw(&mut self, f: &Frame) -> Bits {
        let han = Han::of(if f.lang.is_empty() { crate::i18n::lang() } else { &f.lang });
        let (w, h, fonts) = (self.w, self.h, self.fonts);
        Pen { font: self.bitmap(han), fonts, han }.draw(f, w, h)
    }

    /// An "outer" message: drawn, put on the panel unless it holds that
    /// already (a frame to draw whole always goes), and the answer to it.
    /// One that names no language (an old Shell's) is drawn in inner's,
    /// that of the inner display's last frame taken, drawn or not (a panel
    /// draws none while dark; "" before the first).
    pub fn take(&mut self, line: &str, inner: &str) -> serde_json::Value {
        let mut f = match serde_json::from_str::<Frame>(line) {
            Ok(f) => f,
            Err(e) => {
                let n = serde_json::from_str::<serde_json::Value>(line).ok().and_then(|v| v["n"].as_u64()).unwrap_or(0);
                return serde_json::json!({"t": "outer", "n": n, "err": format!("bad outer frame: {e}")});
            }
        };
        if f.lang.is_empty() {
            f.lang = inner.to_string();
        }
        let bits = self.draw(&f);
        let res = match self.panel.as_mut() {
            None => Ok(()),
            Some(Err(e)) => Err(format!("no outer display: {e}")),
            Some(Ok(_)) if !f.full && self.shown.as_ref() == Some(&bits) => Ok(()),
            Some(Ok(p)) => p.show(&bits),
        };
        let mut reply = serde_json::json!({"t": "outer", "n": f.n});
        match res {
            Ok(()) => self.shown = Some(bits),
            Err(e) => {
                self.shown = None;
                reply["err"] = e.into();
            }
        }
        reply
    }

    /// What the panel holds (white before the first frame): a snapshot's.
    pub fn picture(&self) -> Bits {
        self.shown.clone().unwrap_or_else(|| Bits::white(self.w, self.h))
    }
}

struct Card(std::fs::File);

impl AsFd for Card {
    fn as_fd(&self) -> BorrowedFd<'_> {
        self.0.as_fd()
    }
}
impl drm::Device for Card {}
impl ControlDevice for Card {}

fn s(e: impl std::fmt::Display) -> String {
    e.to_string()
}

/// What tells a card apart: its driver (DRM_IOCTL_VERSION's name) and the
/// size its first connected connector prefers.
#[derive(Debug, Clone, PartialEq)]
pub struct CardFacts {
    pub driver: String,
    pub size: Option<(u32, u32)>,
}

/// Whether a card drives the outer display: of its driver and preferring
/// its size. On a phone the driver alone tells (sharp_memory_display next
/// to msm); in QEMU both are virtio_gpu, and the size tells.
pub fn is_outer(c: &CardFacts, spec: &frame::Outer) -> bool {
    c.driver == spec.drm_driver && c.size == Some((spec.width, spec.height))
}

/// The connector's preferred mode, else its first.
fn preferred(con: &connector::Info) -> Option<Mode> {
    con.modes().iter().find(|m| m.mode_type().contains(ModeTypeFlags::PREFERRED)).or_else(|| con.modes().first()).copied()
}

/// The outer display's DRM device: one XRGB8888 dumb buffer written in
/// place, its CRTC set once and never turned off (the sharp-memory driver
/// clears the panel when its CRTC goes on and when it goes off).
pub struct Panel {
    card: Card,
    pub path: &'static str,
    fb: framebuffer::Handle,
    map: drm::control::dumbbuffer::DumbMapping<'static>,
    pitch: usize,
    size: (usize, usize),
}

impl Panel {
    /// The first card that is_outer, set up showing white.
    pub fn open(spec: &frame::Outer) -> Result<Panel, String> {
        let mut seen = Vec::new();
        for &path in &crate::kms::CARDS {
            let Ok(f) = OpenOptions::new().read(true).write(true).open(path) else { continue };
            let card = Card(f);
            let driver = card.get_driver().map(|d| d.name().to_string_lossy().into_owned()).unwrap_or_default();
            let Ok(res) = card.resource_handles() else {
                seen.push(format!("{path} {driver} (no modesetting)"));
                continue;
            };
            let con = res.connectors().iter().filter_map(|&h| card.get_connector(h, false).ok()).find(|c| c.state() == connector::State::Connected);
            let mode = con.as_ref().and_then(preferred);
            let facts = CardFacts { driver, size: mode.map(|m| (u32::from(m.size().0), u32::from(m.size().1))) };
            if let (true, Some(con), Some(mode)) = (is_outer(&facts, spec), con, mode) {
                return Panel::setup(card, path, &res, &con, mode).map_err(|e| format!("{path}: {e}"));
            }
            seen.push(format!("{path} {}{}", facts.driver, facts.size.map_or(String::new(), |(w, h)| format!(" {w}x{h}"))));
        }
        let seen = if seen.is_empty() { "no /dev/dri/card*".to_string() } else { seen.join(", ") };
        Err(format!("no {} card at {}x{} ({seen})", spec.drm_driver, spec.width, spec.height))
    }

    fn setup(card: Card, path: &'static str, res: &drm::control::ResourceHandles, con: &connector::Info, mode: Mode) -> Result<Panel, String> {
        let current = con.current_encoder().and_then(|e| card.get_encoder(e).ok()).and_then(|e| e.crtc());
        let possible: Vec<Vec<crtc::Handle>> = con.encoders().iter().filter_map(|&e| card.get_encoder(e).ok()).map(|e| res.filter_crtcs(e.possible_crtcs())).collect();
        let crtc = crate::kms::crtc_for(current, &possible, res.crtcs()).ok_or("no CRTC drives it")?;
        let (w, h) = mode.size();
        let db = card.create_dumb_buffer((u32::from(w), u32::from(h)), DrmFourcc::Xrgb8888, 32).map_err(s)?;
        let fb = card.add_framebuffer(&db, 24, 32).map_err(s)?;
        let pitch = db.pitch() as usize;
        let mut map = card.map_dumb_buffer(Box::leak(Box::new(db))).map_err(s)?;
        map.as_mut().fill(0xff);
        card.set_crtc(crtc, Some(fb), (0, 0), &[con.handle()], Some(mode)).map_err(s)?;
        Ok(Panel { card, path, fb, map, pitch, size: (usize::from(w), usize::from(h)) })
    }
}

impl Show for Panel {
    fn show(&mut self, b: &Bits) -> Result<(), String> {
        let (w, h, pitch) = (self.size.0, self.size.1, self.pitch);
        let px = self.map.as_mut();
        for y in 0..h {
            for (x, p) in px[y * pitch..y * pitch + w * 4].as_chunks_mut::<4>().0.iter_mut().enumerate() {
                p.copy_from_slice(if b.black(x, y) { &[0, 0, 0, 0xff] } else { &[0xff; 4] });
            }
        }
        // The whole panel each time: the 6.18 driver sends its whole buffer
        // anyway, and puts damage that starts below the top line there.
        let all = ClipRect::new(0, 0, w as u16, h as u16);
        match self.card.dirty_framebuffer(self.fb, &[all]) {
            // ENOSYS: a driver that scans its buffer out needs no damage.
            Err(e) if e.raw_os_error() != Some(libc::ENOSYS) => Err(format!("{}: DIRTYFB: {e}", self.path)),
            _ => Ok(()),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::cell::RefCell;
    use std::rc::Rc;

    /// A BDF of block glyphs for chars: Latin 5 x 9 on the baseline, pen
    /// moving 6; wide ones 11 x 11 from a dot under it, moving 12; a space
    /// moving 4 with no dots.
    fn blocks(chars: &str) -> String {
        let mut bdf = String::from("STARTFONT 2.1\nFONTBOUNDINGBOX 12 12 0 -2\nSTARTPROPERTIES 3\nPIXEL_SIZE 12\nFONT_ASCENT 10\nFONT_DESCENT 2\nENDPROPERTIES\n");
        bdf += &format!("CHARS {}\n", chars.chars().count());
        for c in chars.chars() {
            bdf += &format!("STARTCHAR u{:04X}\nENCODING {}\n", c as u32, c as u32);
            if c == ' ' {
                bdf += "DWIDTH 4 0\nBBX 0 0 0 0\nBITMAP\n";
            } else if (c as u32) < 0x1100 {
                bdf += "DWIDTH 6 0\nBBX 5 9 0 0\nBITMAP\n";
                bdf += &"F8\n".repeat(9);
            } else {
                bdf += "DWIDTH 12 0\nBBX 11 11 0 -1\nBITMAP\n";
                bdf += &"FFE0\n".repeat(11);
            }
            bdf += "ENDCHAR\n";
        }
        bdf + "ENDFONT\n"
    }

    const ASCII: &str = " !\"#$%&'()*+,-./0123456789:;<=>?@ABCDEFGHIJKLMNOPQRSTUVWXYZ[\\]^_`abcdefghijklmnopqrstuvwxyz{|}~\u{2026}\u{5f20}\u{4e09}";

    fn pen(font: &BitFont) -> Pen<'_> {
        Pen { font: Some(font), fonts: None, han: Han::Sc }
    }

    /// The ink's box in rows y0..y1 and columns x0..x1: (left, top, right,
    /// bottom), inclusive.
    fn ink(b: &Bits, (x0, y0, x1, y1): (usize, usize, usize, usize)) -> Option<(usize, usize, usize, usize)> {
        let mut bx: Option<(usize, usize, usize, usize)> = None;
        for y in y0..y1 {
            for x in x0..x1 {
                if b.black(x, y) {
                    bx = Some(bx.map_or((x, y, x, y), |(l, t, r, bo)| (l.min(x), t.min(y), r.max(x), bo.max(y))));
                }
            }
        }
        bx
    }

    fn count(b: &Bits, (x0, y0, x1, y1): (usize, usize, usize, usize)) -> usize {
        (y0..y1).flat_map(|y| (x0..x1).map(move |x| (x, y))).filter(|&(x, y)| b.black(x, y)).count()
    }

    fn idle() -> Frame {
        Frame {
            n: 1,
            mode: "idle".into(),
            time: "09:41".into(),
            date: "Tue Dec 15".into(),
            net: "Kario".into(),
            signal: 3,
            battery: 82,
            charging: true,
            lines: vec!["Missed calls: 2".into(), "Messages: 1".into()],
            ..Frame::default()
        }
    }

    // 4x4 Bayer: black and white stay so, half gray is half the dots, each
    // gray a fixed pattern (no shimmer), darker never fewer dots.
    #[test]
    fn grays_are_dithered_with_a_4x4_bayer_matrix() {
        let dots = |v: u8| (0..4).flat_map(|y| (0..4).map(move |x| (x, y))).filter(|&(x, y)| dark(v, x, y)).count();
        assert_eq!((dots(0), dots(255), dots(128), dots(64), dots(192)), (16, 0, 8, 12, 4));
        for v in 0..255u8 {
            assert!(dots(v) >= dots(v + 1), "{v}");
        }
        let mut g = Gray::new(8, 8);
        g.fill(0, 0, 8, 8, DIM);
        let b = g.bits();
        assert_eq!(b, g.bits());
        for (x, y) in [(0, 0), (4, 0), (0, 4), (5, 6)] {
            assert_eq!(b.black(x, y), b.black(x % 4, y % 4));
        }
        assert!(!b.black(0, 0) && b.black(1, 0) && b.black(0, 1) && !b.black(1, 1) && b.black(2, 1) && !b.black(3, 3));
    }

    #[test]
    fn a_picture_is_written_as_a_binary_pbm() {
        let mut b = Bits::white(10, 2);
        b.px[0] = true;
        b.px[9] = true;
        b.px[10 + 8] = true;
        assert_eq!(b.pbm(), [b"P4\n10 2\n".as_slice(), &[0x80, 0x40, 0x00, 0x80]].concat());
        assert_eq!(Bits::white(0, 0).pbm(), b"P4\n0 0\n");
    }

    #[test]
    fn a_bdf_font_is_read() {
        let bdf = "STARTFONT 2.1\nCOMMENT \u{a9} someone\nFONTBOUNDINGBOX 9 13 0 -3\nSTARTCHAR wide\nENCODING 65\nDWIDTH 10 0\nBBX 9 2 0 -1\nBITMAP\nFF80\n0080\nENDCHAR\nSTARTCHAR unencoded\nENCODING -1\nDWIDTH 4 0\nBBX 1 1 0 0\nBITMAP\n80\nENDCHAR\nSTARTCHAR short\nENCODING 66\nDWIDTH 4 0\nBBX 1 2 0 0\nBITMAP\n80\nENDCHAR\nENDFONT\n";
        let f = BitFont::parse(bdf).unwrap();
        assert_eq!((f.size, f.ascent, f.descent), (13, 10, 3));
        let (g, rows) = f.get('A').unwrap();
        assert_eq!((g.w, g.h, g.x, g.y, g.adv), (9, 2, 0, -1, 10));
        assert_eq!(rows, [0xff, 0x80, 0x00, 0x80]);
        assert!(!f.has('B'), "a glyph short of rows is left out");
        assert_eq!(f.glyphs.len(), 1);
        assert!(BitFont::parse("STARTFONT 2.1\nENDFONT\n").is_err());
        let f = BitFont::parse("STARTCHAR a\nENCODING 97\nDWIDTH 6 0\nBBX 5 1 0 0\nBITMAP\nZZ\nENDCHAR\nSTARTCHAR b\nENCODING 98\nDWIDTH 6 0\nBBX 5 1 0 0\nBITMAP\nF8\nENDCHAR\n").unwrap();
        assert!(!f.has('a'), "a glyph with a bad row is left out, not the font");
        assert_eq!(f.get('b').unwrap().1, [0xf8]);
        let f = BitFont::parse(&blocks("a")).unwrap();
        assert_eq!((f.size, f.ascent, f.descent), (12, 10, 2));
    }

    #[test]
    fn the_font_is_looked_for_in_the_languages_han_forms() {
        let names = |han| font_files(Path::new("/f"), han).iter().map(|p| p.file_name().unwrap().to_string_lossy().into_owned()).collect::<Vec<_>>();
        assert_eq!(names(Han::Sc), ["fusion-pixel-12px-proportional-zh_hans.bdf", "fusion-pixel-12px-monospaced-zh_hans.bdf"]);
        assert_eq!(names(Han::Hk)[0], "fusion-pixel-12px-proportional-zh_hk.bdf");
        assert_eq!(names(Han::Tc)[0], "fusion-pixel-12px-proportional-zh_tw.bdf");
        assert_eq!(names(Han::Tc).last().unwrap(), "fusion-pixel-12px-monospaced-zh_hans.bdf");
    }

    // The forms the image installs (yocto's fusion-pixel-font, where
    // FONT_DIR is): each language finds its file there, Hong Kong's
    // Taiwan's.
    #[test]
    fn the_images_font_files_are_found_for_every_han_form() {
        let dir = Path::new(env!("CARGO_MANIFEST_DIR")).join("../yocto/meta-phone/recipes-graphics/fusion-pixel-font");
        let recipe = std::fs::read_dir(&dir).unwrap().map(|e| e.unwrap().path()).find(|p| p.extension().is_some_and(|x| x == "bb")).unwrap();
        let text = std::fs::read_to_string(&recipe).unwrap();
        assert!(text.contains(&format!("${{D}}{}/", FONT_DIR.replace("/usr/share", "${datadir}"))), "{} installs into {FONT_DIR}", recipe.display());
        let forms = text.lines().find_map(|l| l.strip_prefix("FUSION_PIXEL_FORMS = \"")).and_then(|l| l.strip_suffix('"')).unwrap();
        let installed: Vec<PathBuf> = forms.split_whitespace().map(|f| Path::new(FONT_DIR).join(format!("fusion-pixel-12px-proportional-{f}.bdf"))).collect();
        let found = |han| font_files(Path::new(FONT_DIR), han).into_iter().find(|p| installed.contains(p)).map(|p| p.file_name().unwrap().to_string_lossy().into_owned());
        assert_eq!(found(Han::Sc).as_deref(), Some("fusion-pixel-12px-proportional-zh_hans.bdf"));
        assert_eq!(found(Han::Tc).as_deref(), Some("fusion-pixel-12px-proportional-zh_tw.bdf"));
        assert_eq!(found(Han::Hk).as_deref(), Some("fusion-pixel-12px-proportional-zh_tw.bdf"));
    }

    #[test]
    fn the_outer_card_is_told_by_its_driver_and_size() {
        let spec = |driver: &str| frame::Outer { width: 144, height: 168, drm_driver: driver.into(), ..frame::Outer::default() };
        let card = |driver: &str, size: Option<(u32, u32)>| CardFacts { driver: driver.into(), size };
        let sharp = spec("sharp_memory_display");
        assert!(!is_outer(&card("msm", Some((1080, 2340))), &sharp));
        assert!(is_outer(&card("sharp_memory_display", Some((144, 168))), &sharp));
        assert!(!is_outer(&card("sharp_memory_display", None), &sharp), "no panel connected");
        let qemu = spec("virtio_gpu");
        assert!(!is_outer(&card("virtio_gpu", Some((480, 640))), &qemu), "the inner display's");
        assert!(is_outer(&card("virtio_gpu", Some((144, 168))), &qemu));
    }

    #[test]
    fn off_is_all_white() {
        let font = BitFont::parse(&blocks(ASCII)).unwrap();
        let b = pen(&font).draw(&Frame { mode: "off".into(), ..idle() }, 144, 168);
        assert_eq!(b, Bits::white(144, 168));
    }

    // The status row as laid out for 144 x 168: bars from x 1, the net
    // after them, the level right-aligned with the bolt left of it, the
    // dotted line on row 15.
    #[test]
    fn the_status_row_has_signal_network_and_battery() {
        let font = BitFont::parse(&blocks(ASCII)).unwrap();
        let p = pen(&font);
        let b = p.draw(&idle(), 144, 168);
        let base = 11;
        assert_eq!(ink(&b, (1, 0, 3, 15)), Some((1, base - 3, 2, base - 1)), "the first bar");
        assert_eq!(ink(&b, (7, 0, 9, 15)), Some((7, base - 7, 8, base - 1)), "the third bar, lit");
        assert_eq!(count(&b, (10, 0, 12, 15)), 9, "the fourth, not lit: half its 18 dots");
        assert_eq!(ink(&b, (14, 0, 46, 15)), Some((15, base - 9, 15 + 6 * 4 + 4, base - 1)), "Kario");
        let level = 144 - 2 - 3 * 6;
        assert_eq!(ink(&b, (level, 0, 144, 15)), Some((level, base - 9, 140, base - 1)), "82%");
        assert_eq!(ink(&b, (level - 6, 0, level, 15)), Some((level - 6, base - 9, level - 2, base - 2)), "the bolt");
        assert_eq!(count(&b, (0, 15, 144, 16)), 72, "the line under it");
        let full = p.draw(&Frame { charging: false, battery: 100, signal: 4, ..idle() }, 144, 168);
        assert_eq!(ink(&full, (100, 0, 144, 15)).map(|i| i.0), Some(144 - 2 - 4 * 6));
        assert_eq!(count(&full, (10, 0, 12, 15)), 18);
        let air = p.draw(&Frame { net: AIRPLANE.into(), ..idle() }, 144, 168);
        assert_eq!(ink(&air, (0, 0, 14, 15)).map(|i| i.0), Some(2), "no bars: the mark (a box here) from the margin");
    }

    // A battery that has not answered yet (the Shell sends battery 0 then):
    // UNKNOWN_LEVEL right-aligned where the level goes, not 0%. The dash is
    // a line of 5 dots here, told from a digit's block.
    #[test]
    fn a_battery_not_known_yet_has_no_level() {
        let block = String::from("ENCODING 45\nDWIDTH 6 0\nBBX 5 9 0 0\nBITMAP\n") + &"F8\n".repeat(9);
        let font = BitFont::parse(&blocks(ASCII).replace(&block, "ENCODING 45\nDWIDTH 6 0\nBBX 5 1 0 4\nBITMAP\nF8\n")).unwrap();
        let p = pen(&font);
        let frame = |unknown: bool| -> Frame {
            serde_json::from_value(serde_json::json!({"mode": "idle", "time": "09:41", "net": "Kario", "signal": 3, "battery": 0, "battery_unknown": unknown})).unwrap()
        };
        let b = p.draw(&frame(true), 144, 168);
        let level = 144 - 2 - 3 * 6;
        assert_eq!(ink(&b, (60, 0, 144, 15)).map(|i| i.0), Some(level), "three characters from the right margin");
        assert_eq!(count(&b, (level, 0, level + 12, 15)), 2 * 5, "two dashes");
        assert_eq!(count(&b, (level + 12, 0, 144, 15)), 5 * 9, "the percent sign");
        let known = p.draw(&frame(false), 144, 168);
        assert_eq!(ink(&known, (60, 0, 144, 15)).map(|i| i.0), Some(144 - 2 - 2 * 6), "a known 0%");
    }

    #[test]
    fn idle_shows_the_time_large_the_date_and_lines() {
        let font = BitFont::parse(&blocks(ASCII)).unwrap();
        let p = pen(&font);
        let b = p.draw(&idle(), 144, 168);
        // 5 glyphs of 6 at 4 times: 120 wide, from x 12; 36 high from row 20.
        assert_eq!(ink(&b, (0, 16, 144, 57)), Some((12, 20, 12 + 4 * (6 * 4 + 5) - 1, 55)));
        // "Tue Dec 15": 8 glyphs and 2 spaces, 56 wide.
        assert_eq!(ink(&b, (0, 57, 144, 70)).map(|i| (i.0, i.3)), Some(((144 - 56) / 2, 69)), "the date, centred");
        assert_eq!(ink(&b, (0, 71, 144, 86)).map(|i| (i.0, i.3)), Some((2, 85)), "the first line, from the margin");
        assert_eq!(ink(&b, (0, 86, 144, 100)).map(|i| (i.0, i.3)), Some((2, 99)));
        assert_eq!(ink(&b, (0, 100, 144, 168)), None);
        // "12:59 PM", 46 wide: 184 at 4 times is too wide, 138 at 3 fits.
        let pm = p.draw(&Frame { time: "12:59 PM".into(), ..idle() }, 144, 168);
        assert_eq!(ink(&pm, (0, 16, 144, 50)), Some((3, 20, 3 + 138 - 3 - 1, 46)));
        let many = p.draw(&Frame { lines: (0..20).map(|i| format!("Line {i}")).collect(), ..idle() }, 144, 168);
        assert_eq!(ink(&many, (0, 100, 144, 168)).map(|i| i.3), Some(155), "lines as fit, none cut at the bottom");
    }

    #[test]
    fn a_call_is_centred_its_name_twice_the_size() {
        let font = BitFont::parse(&blocks(ASCII)).unwrap();
        let p = pen(&font);
        let ring = Frame { mode: "ring".into(), head: "Incoming call".into(), title: "\u{5f20}\u{4e09}".into(), detail: "+86 138".into(), lines: vec!["Open the lid".into()], ..idle() };
        let b = p.draw(&ring, 144, 168);
        // "Incoming call": 12 glyphs and a space, 76 wide.
        let x = (144 - 76) / 2;
        assert_eq!(ink(&b, (0, 16, 144, 32)), Some((x, 21, x + 76 - 2, 29)), "the head");
        // Two wide glyphs of 12 at twice: 48 wide, their 11 x 11 dots 22 high.
        let name = ink(&b, (0, 34, 144, 60)).unwrap();
        assert_eq!((name.0, name.2 - name.0 + 1, name.3 - name.1 + 1), (48, 46, 22));
        assert!(ink(&b, (0, 60, 144, 168)).is_some_and(|i| i.0 > 2), "the rest centred");
        let long = p.draw(&Frame { title: "A name far too long to fit".into(), ..ring.clone() }, 144, 168);
        let title = ink(&long, (0, 34, 144, 48)).unwrap();
        assert!(title.0 >= 2 && title.2 <= 141 && title.3 - title.1 < 12, "{title:?}: once, cut");
        let alarm = p.draw(&Frame { mode: "alarm".into(), head: String::new(), title: "07:00".into(), detail: String::new(), lines: vec![], ..ring }, 144, 168);
        assert_eq!(ink(&alarm, (0, 16, 144, 168)).map(|i| (i.0, i.1)), Some(((144 - 60) / 2, 22)), "no head: the title first");
    }

    #[test]
    fn a_line_too_long_ends_in_an_ellipsis() {
        let font = BitFont::parse(&blocks(ASCII)).unwrap();
        let p = pen(&font);
        assert_eq!(p.fit("short", 140, 1), "short");
        let cut = p.fit("Answering puts someone on hold", 60, 1);
        assert!(cut.ends_with('\u{2026}') && p.width(&cut, 1) <= 60 && p.width(&cut, 1) > 48, "{cut}");
    }

    // A line cut with an ellipsis never ends with a character whose
    // variation selector the cut took (U+FE0F asks for it as an emoji; cut
    // from it, it is drawn as text): the cut goes before that character.
    #[test]
    fn an_ellipsis_never_parts_a_character_from_its_selector() {
        let font = BitFont::parse(&blocks(ASCII)).unwrap();
        let p = pen(&font);
        // a to d 6 wide; the ellipsis, and the heart and its selector
        // (boxes: no font has them here), 12.
        let s = "ab\u{2764}\u{fe0f}cd";
        assert_eq!(p.ended(s, 40, 1), "ab\u{2026}");
        assert_eq!(p.fit(s, 40, 1), "ab\u{2026}");
        assert_eq!(p.ended(s, 48, 1), "ab\u{2764}\u{fe0f}\u{2026}");
    }

    // A tab or a line break is drawn as a space and any other control
    // character not at all, as on the inner display and in the text
    // renderer, and measured so: a centred line holding one stands in the
    // middle; a line breaks at a line break. Before, each was a box (no
    // font has them), 6 dots wide, and U+2028 joined two lines.
    #[test]
    fn a_tab_is_a_space_and_another_control_nothing_never_a_box() {
        let font = BitFont::parse(&blocks(ASCII)).unwrap();
        let p = pen(&font);
        let controls = (0..=0x9f_u32).filter_map(char::from_u32).filter(|c| c.is_control()).chain(['\u{2028}', '\u{2029}']);
        for c in controls {
            let (s, want) = (format!("a{c}b"), if spaced(c) { "a b" } else { "ab" });
            assert_eq!(p.width(&s, 1), p.width(want, 1), "{c:?}");
            assert!(alone(&p, &s) == alone(&p, want), "{c:?}: not drawn as {want:?}");
        }
        assert_eq!(p.wrap("Ann\tLee\u{2028}Smith", 140).0, ["Ann Lee", "Smith"]);
    }

    /// A BDF for chars sized as blocks()'s whose glyphs tell them apart: a
    /// bar along the top, the bottom and the left (so that each row of a
    /// line has ink), the code point's bits beside it.
    fn coded(chars: &str) -> String {
        let mut chars: Vec<char> = chars.chars().collect();
        chars.sort_unstable();
        chars.dedup();
        let mut bdf = String::from("STARTFONT 2.1\nFONTBOUNDINGBOX 12 12 0 -2\nSTARTPROPERTIES 3\nPIXEL_SIZE 12\nFONT_ASCENT 10\nFONT_DESCENT 2\nENDPROPERTIES\n");
        bdf += &format!("CHARS {}\n", chars.len());
        for c in chars {
            let n = c as u32;
            bdf += &format!("STARTCHAR u{n:04X}\nENCODING {n}\n");
            if c == ' ' {
                bdf += "DWIDTH 4 0\nBBX 0 0 0 0\nBITMAP\n";
            } else if n < 0x1100 {
                bdf += "DWIDTH 6 0\nBBX 5 9 0 0\nBITMAP\nF8\n";
                bdf += &(0..7).map(|r| format!("{:02X}\n", 0x80 | ((n.checked_shr(4 * r).unwrap_or(0) & 0xf) << 3))).collect::<String>();
                bdf += "F8\n";
            } else {
                bdf += "DWIDTH 12 0\nBBX 11 11 0 -1\nBITMAP\nFFE0\n";
                bdf += &(0..9).map(|r| format!("{:04X}\n", 0x8000 | ((n.checked_shr(10 * r).unwrap_or(0) & 0x3ff) << 5))).collect::<String>();
                bdf += "FFE0\n";
            }
            bdf += "ENDCHAR\n";
        }
        bdf + "ENDFONT\n"
    }

    /// A Uyghur name as Chinese writes it, 15 Han characters and two middle
    /// dots, in the two lines 140 pixels break it into.
    const UYGHUR: [&str; 2] = ["\u{963f}\u{535c}\u{675c}\u{70ed}\u{5408}\u{66fc}\u{b7}\u{4e70}\u{4e70}\u{63d0}\u{4f9d}", "\u{660e}\u{b7}\u{827e}\u{5219}\u{5b5c}"];
    const SPANISH: &str = "Juan Carlos Fern\u{e1}ndez de la Sant\u{ed}sima Trinidad";
    const PICASSO: &str = "Pablo Diego Jos\u{e9} Francisco de Paula Juan Nepomuceno Mar\u{ed}a de los Remedios Cipriano de la Sant\u{ed}sima Trinidad Ruiz y Picasso";
    /// A national alert, its title and 60 characters of its text.
    const NATIONAL: &str = "\u{56fd}\u{5bb6}\u{7ea7}\u{8b66}\u{62a5}";
    const ALERT: &str = "\u{56fd}\u{5bb6}\u{7ea7}\u{6f14}\u{7ec3}\u{ff1a}\u{8fd9}\u{662f}\u{4e00}\u{6761}\u{6d4b}\u{8bd5}\u{8b66}\u{62a5}\u{ff0c}\u{65e0}\u{9700}\u{91c7}\u{53d6}\u{884c}\u{52a8}\u{3002}\u{4eca}\u{5929}\u{4e0b}\u{5348}\u{4e09}\u{70b9}\u{81f3}\u{56db}\u{70b9}\u{ff0c}\u{672c}\u{5e02}\u{5c06}\u{8fdb}\u{884c}\u{9632}\u{7a7a}\u{8b66}\u{62a5}\u{8bd5}\u{9e23}\u{ff0c}\u{8bf7}\u{4fdd}\u{6301}\u{51b7}\u{9759}\u{ff0c}\u{542c}\u{5230}\u{8b66}\u{62a5}\u{540e}\u{4e0d}\u{5fc5}\u{60ca}\u{614c}\u{3002}";

    /// A name of n Han characters.
    fn han(n: u32) -> String {
        (0..n).filter_map(|i| char::from_u32(0x4e00 + 7 * i)).collect()
    }

    /// The coded font with every character of the tests below.
    fn coded_font() -> BitFont {
        BitFont::parse(&coded(&format!("{ASCII}{}{SPANISH}{PICASSO}{}{NATIONAL}{ALERT}", UYGHUR.concat(), han(30)))).unwrap()
    }

    /// A frame as the Shell sends it.
    fn from_shell(v: serde_json::Value) -> Frame {
        serde_json::from_value(v).unwrap()
    }

    /// A call ringing from title (detail under it), wrap as the Shell says.
    fn ring(title: &str, detail: &str, wrap: bool) -> Frame {
        from_shell(serde_json::json!({"mode": "ring", "net": "Kario", "signal": 3, "battery": 82, "head": "Incoming call", "title": title, "detail": detail,
            "lines": ["Open the lid to answer"], "wrap": wrap}))
    }

    /// The runs of rows y0..y1 with ink: each line of text drawn there.
    fn bands(b: &Bits, y0: usize, y1: usize) -> Vec<(usize, usize)> {
        let mut out: Vec<(usize, usize)> = Vec::new();
        for y in (y0..y1).filter(|&y| (0..b.w).any(|x| b.black(x, y))) {
            match out.last_mut() {
                Some(r) if r.1 == y => r.1 = y + 1,
                _ => out.push((y, y + 1)),
            }
        }
        out
    }

    /// The ink of rows y0..y1 in its box: a line of text wherever it is.
    fn shape(b: &Bits, (y0, y1): (usize, usize)) -> Vec<Vec<bool>> {
        let Some((l, t, r, bo)) = ink(b, (0, y0, b.w, y1)) else { return Vec::new() };
        (t..=bo).map(|y| (l..=r).map(|x| b.black(x, y)).collect()).collect()
    }

    /// s drawn alone at the font's size.
    fn alone(p: &Pen, s: &str) -> Bits {
        let mut g = Gray::new(p.width(s, 1) as usize + 8, 32);
        p.text(&mut g, s, 4, 20, 1);
        g.bits()
    }

    fn alone_shape(p: &Pen, s: &str) -> Vec<Vec<bool>> {
        let b = alone(p, s);
        shape(&b, (0, b.h))
    }

    fn dots(p: &Pen, s: &str) -> usize {
        let b = alone(p, s);
        count(&b, (0, 0, b.w, b.h))
    }

    /// The columns from hay's left where needle's shape is in it, at any
    /// height.
    fn find(hay: &[Vec<bool>], needle: &[Vec<bool>]) -> Vec<usize> {
        let (hw, nw) = (hay.first().map_or(0, Vec::len), needle.first().map_or(0, Vec::len));
        if needle.is_empty() || needle.len() > hay.len() || nw > hw {
            return Vec::new();
        }
        (0..=hw - nw).filter(|&x| (0..=hay.len() - needle.len()).any(|y| needle.iter().enumerate().all(|(r, row)| hay[y + r][x..x + nw] == row[..]))).collect()
    }

    fn ends_with(hay: &[Vec<bool>], needle: &[Vec<bool>]) -> bool {
        let (hw, nw) = (hay.first().map_or(0, Vec::len), needle.first().map_or(0, Vec::len));
        nw <= hw && find(hay, needle).contains(&(hw - nw))
    }

    /// Whether the ink of rows r is within the margins and centred.
    fn centred(b: &Bits, r: (usize, usize)) -> bool {
        ink(b, (0, r.0, b.w, r.1)).is_some_and(|(l, _, rt, _)| l >= MARGIN as usize && rt < b.w - MARGIN as usize && l.abs_diff(b.w - 1 - rt) <= 2)
    }

    // Who calls, as the system names them (wrap: a contact's name), on two
    // lines where one does not hold them, each whole and centred, broken
    // where the inner display breaks lines (beside a Han character but not
    // before a middle dot; at a space); the number and the line under them
    // as before. An app's call (no wrap) keeps who calls on one line, cut
    // in its middle, its end kept. Before, either was one line ending in
    // an ellipsis.
    #[test]
    fn a_long_name_calling_is_shown_whole_on_two_lines() {
        let font = coded_font();
        let p = pen(&font);
        for (name, want) in [(UYGHUR.concat(), UYGHUR), (SPANISH.to_string(), ["Juan Carlos Fern\u{e1}ndez de", "la Sant\u{ed}sima Trinidad"])] {
            let b = p.draw(&ring(&name, "13800000002", true), 144, 168);
            let rows = bands(&b, STATUS as usize, 168);
            let shown: Vec<_> = rows.iter().map(|&r| shape(&b, r)).collect();
            let wanted: Vec<_> = ["Incoming call", want[0], want[1], "13800000002", "Open the lid to answer"].iter().map(|s| alone_shape(&p, s)).collect();
            assert!(shown == wanted, "{name}: {} rows of text, want the head, the name whole on two, the number and the line", rows.len());
            assert!(rows.iter().all(|&r| centred(&b, r)), "{name}: {rows:?} not centred");
        }
        let b = p.draw(&ring(SPANISH, "Chat", false), 144, 168);
        let rows = bands(&b, STATUS as usize, 168);
        assert_eq!(rows.len(), 4, "an app's call: who calls on one line");
        let title = shape(&b, rows[1]);
        assert!(ends_with(&title, &alone_shape(&p, "Trinidad")), "an app's caller keeps its end");
        assert!(!find(&title, &alone_shape(&p, "\u{2026}")).is_empty(), "an app's caller cut in its middle");
    }

    // A name too long for two lines keeps its first line whole and its
    // end, the second line cut in its middle ("Francisco...Ruiz y
    // Picasso"), as the inner display keeps a quoted name's end. Before,
    // one line, its end lost.
    #[test]
    fn a_name_too_long_for_two_lines_keeps_its_start_and_end() {
        let font = coded_font();
        let p = pen(&font);
        let long = han(30);
        for (name, start, end) in [(PICASSO.to_string(), "Pablo Diego Jos\u{e9}".to_string(), "Picasso".to_string()), (long.clone(), long.chars().take(11).collect(), long.chars().skip(27).collect())] {
            let b = p.draw(&ring(&name, "13800000002", true), 144, 168);
            let rows = bands(&b, STATUS as usize, 168);
            assert_eq!(rows.len(), 5, "{name}: the head, the name on two lines, the number, the line");
            assert!(shape(&b, rows[1]) == alone_shape(&p, &start), "{name}: the first line is not {start}");
            let second = shape(&b, rows[2]);
            assert!(ends_with(&second, &alone_shape(&p, &end)), "{name}: the second line does not end in {end}");
            assert!(!find(&second, &alone_shape(&p, "\u{2026}")).is_empty(), "{name}: the second line is not cut");
            assert!(rows.iter().all(|&r| centred(&b, r)), "{name}: {rows:?} not centred");
        }
    }

    // A number is never broken: a name ending in one breaks before it, not
    // at its spaces; a number alone stays on one line, whole where it fits
    // at the font's size, else cut in its middle with its end kept. Before,
    // the name and the long number were one line, their ends lost.
    #[test]
    fn a_number_is_never_broken() {
        let font = coded_font();
        let p = pen(&font);
        let b = p.draw(&ring("Kario Hotline 400 820 8820", "4008208820", true), 144, 168);
        let rows = bands(&b, STATUS as usize, 168);
        assert_eq!(rows.len(), 5, "the name on two lines");
        assert!(shape(&b, rows[1]) == alone_shape(&p, "Kario Hotline") && shape(&b, rows[2]) == alone_shape(&p, "400 820 8820"), "broken inside the number");
        let b = p.draw(&ring("+86 138 0013 8000", "", true), 144, 168);
        let rows = bands(&b, STATUS as usize, 168);
        assert!(rows.len() == 3 && shape(&b, rows[1]) == alone_shape(&p, "+86 138 0013 8000"), "a number that fits: one line, whole");
        let b = p.draw(&ring("4008208820,,123456#,,7890#", "", true), 144, 168);
        let rows = bands(&b, STATUS as usize, 168);
        assert_eq!(rows.len(), 3, "a number longer than a line: one line");
        let title = shape(&b, rows[1]);
        assert!(ends_with(&title, &alone_shape(&p, "7890#")) && !find(&title, &alone_shape(&p, "\u{2026}")).is_empty(), "the number cut in its middle, its end kept");
        assert!(centred(&b, rows[1]));
    }

    // An alert's text (wrap: the system's) takes as many lines as there are
    // under its title, each centred: 60 characters whole on the 144 x 168
    // panel; one too long for it fills the rows to the bottom, the last
    // ending in an ellipsis. A clock alarm's label wraps above the line
    // under it, which stays. Before, each was one line, cut.
    #[test]
    fn an_alerts_text_takes_the_rows_under_its_title() {
        let font = coded_font();
        let p = pen(&font);
        assert_eq!(ALERT.chars().count(), 60);
        let alert = |text: &str| from_shell(serde_json::json!({"mode": "alarm", "net": "Kario", "signal": 3, "battery": 82, "title": NATIONAL, "detail": text, "wrap": true}));
        let b = p.draw(&alert(ALERT), 144, 168);
        let rows = bands(&b, STATUS as usize, 168);
        assert_eq!(rows.first().map(|r| r.1 - r.0), Some(22), "the title twice the size");
        let text = &rows[1..];
        assert!(text.len() >= 6, "{} lines for 60 characters", text.len());
        assert_eq!(text.iter().map(|&(t, bo)| count(&b, (0, t, b.w, bo))).sum::<usize>(), dots(&p, ALERT), "each character drawn once, no ellipsis");
        assert!(text.iter().all(|&r| centred(&b, r)), "{text:?} not centred");
        // Rows of 14 from row 48 under the title: 8 to the bottom.
        let b = p.draw(&alert(&ALERT.repeat(3)), 144, 168);
        let rows = bands(&b, STATUS as usize, 168);
        assert_eq!(rows.len(), 1 + 8, "the title and the rows to the bottom");
        assert!(ends_with(&shape(&b, rows[8]), &alone_shape(&p, "\u{2026}")), "the last row ends in an ellipsis");
        let label = "Take the blue pills with breakfast, then call Mom about Sunday lunch";
        let alarm = from_shell(serde_json::json!({"mode": "alarm", "net": "Kario", "signal": 3, "battery": 82, "head": "The alarm is ringing", "title": "07:00", "detail": label,
            "lines": ["Power key snoozes"], "wrap": true}));
        let b = p.draw(&alarm, 144, 168);
        let rows = bands(&b, STATUS as usize, 168);
        let lines = &rows[2..rows.len() - 1];
        assert!(lines.len() >= 2, "the label on {} lines", lines.len());
        assert_eq!(lines.iter().map(|&(t, bo)| count(&b, (0, t, b.w, bo))).sum::<usize>(), dots(&p, label), "the label whole");
        assert!(shape(&b, rows[rows.len() - 1]) == alone_shape(&p, "Power key snoozes"), "the line under it");
    }

    // A character neither font has is a box, not nothing.
    #[test]
    fn a_character_without_a_glyph_is_a_box() {
        let font = BitFont::parse(&blocks("a")).unwrap();
        let p = pen(&font);
        let mut g = Gray::new(20, 16);
        assert_eq!(p.glyph(Some(&mut g), '\u{4e00}', false, 2, 12, 1), 12);
        let b = g.bits();
        assert!(b.black(3, 3) && b.black(12, 11) && !b.black(7, 7));
        assert_eq!(p.width("b", 1), 6, "a narrow one half as wide");
    }

    // An emoji neither the bitmap font nor the CJK faces have is the
    // renderer's emoji font's, as wide as a Han character, not a box.
    #[test]
    fn an_emoji_is_drawn_from_the_vector_fonts() {
        let Ok(fonts) = Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let font = BitFont::parse(&blocks("a")).unwrap();
        let p = Pen { font: Some(&font), fonts: Some(Box::leak(Box::new(fonts))), han: Han::Sc };
        let drawn = |c: char| {
            let mut g = Gray::new(40, 32);
            let adv = p.glyph(Some(&mut g), c, as_emoji(c, None), 2, 26, 2);
            (adv, g.bits())
        };
        let (tears, han, none) = (drawn('\u{1f602}'), drawn('\u{56fd}'), drawn('\u{10fffd}'));
        assert_eq!(tears.0, han.0, "U+1F602 as wide as a Han character");
        assert!(tears.1 != none.1, "U+1F602 drawn as a box");
        assert!(tears.1 != Gray::new(40, 32).bits(), "U+1F602 not drawn");
    }

    // Hearts asked for as emoji (U+FE0F after them) that the bitmap font
    // lacks are the emoji font's, as wide as a Han character, not the text
    // fonts' (Noto CJK's suit, DejaVu's heart where it is installed); the
    // football Noto CJK has is the emoji font's unless asked for as text
    // (U+FE0E after it); a smiling face so asked for stays the text fonts'.
    #[test]
    fn an_emoji_asked_for_is_the_emoji_fonts_on_the_outer_display() {
        let Ok(fonts) = Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static Fonts = Box::leak(Box::new(fonts));
        let font = BitFont::parse(&blocks("a")).unwrap();
        let p = Pen { font: Some(&font), fonts: Some(fonts), han: Han::Sc };
        let drawn = |s: &str| {
            let mut g = Gray::new(40, 32);
            p.text(&mut g, s, 2, 26, 2);
            (p.width(s, 2), g.bits())
        };
        let text = |ch: char| fonts.fallback.iter().chain([&fonts.sans]).any(|f| f.glyph_id(ch).0 != 0);
        assert!(text('\u{2665}'), "no text font has U+2665");
        let han = drawn("\u{56fd}");
        for heart in ['\u{2764}', '\u{2665}'] {
            let (asked, alone) = (drawn(&format!("{heart}\u{fe0f}")), drawn(&heart.to_string()));
            assert_eq!(asked.0, han.0, "{heart:?} U+FE0F as wide as a Han character");
            assert!(!text(heart) || asked.1 != alone.1, "{heart:?} drawn alike with U+FE0F and without");
        }
        assert!(drawn("\u{26bd}").1 != drawn("\u{26bd}\u{fe0e}").1, "U+26BD drawn alike as an emoji and as text");
        assert!(drawn("\u{263a}\u{fe0e}").1 == drawn("\u{263a}").1, "U+263A U+FE0E not drawn as U+263A");
    }

    #[derive(Default)]
    struct Seen {
        pictures: Vec<Bits>,
        fail: Option<String>,
    }

    struct Fake(Rc<RefCell<Seen>>);

    impl Show for Fake {
        fn show(&mut self, b: &Bits) -> Result<(), String> {
            let mut s = self.0.borrow_mut();
            s.pictures.push(b.clone());
            s.fail.clone().map_or(Ok(()), Err)
        }
    }

    fn outer(panel: Option<Result<Box<dyn Show>, String>>) -> (Outer, tempfile_dir::Dir) {
        let dir = tempfile_dir::Dir::new();
        std::fs::write(dir.0.join("fusion-pixel-12px-proportional-zh_hans.bdf"), blocks(ASCII)).unwrap();
        (Outer::new((144, 168), dir.0.clone(), None, panel), dir)
    }

    mod tempfile_dir {
        pub struct Dir(pub std::path::PathBuf);

        impl Dir {
            pub fn new() -> Dir {
                static N: std::sync::atomic::AtomicU32 = std::sync::atomic::AtomicU32::new(0);
                let n = N.fetch_add(1, std::sync::atomic::Ordering::Relaxed);
                let p = std::env::temp_dir().join(format!("phone-paint-outer-{}-{n}", std::process::id()));
                std::fs::create_dir_all(&p).unwrap();
                Dir(p)
            }
        }

        impl Drop for Dir {
            fn drop(&mut self) {
                let _ = std::fs::remove_dir_all(&self.0);
            }
        }
    }

    fn line(f: &Frame) -> String {
        let mut v = serde_json::json!({"t": "outer", "n": f.n, "mode": f.mode, "time": f.time, "date": f.date, "net": f.net, "signal": f.signal, "battery": f.battery, "charging": f.charging, "lines": f.lines});
        if f.full {
            v["full"] = true.into();
        }
        if !f.lang.is_empty() {
            v["lang"] = f.lang.as_str().into();
        }
        v.to_string()
    }

    #[test]
    fn each_frame_is_answered_once_drawn() {
        let (mut o, _d) = outer(None);
        assert_eq!(o.picture(), Bits::white(144, 168));
        assert_eq!(o.take(&line(&idle()), ""), serde_json::json!({"t": "outer", "n": 1}));
        let font = BitFont::parse(&blocks(ASCII)).unwrap();
        assert_eq!(o.picture(), pen(&font).draw(&idle(), 144, 168), "headless, the picture kept for a snapshot");
        assert_eq!(o.take(&line(&Frame { n: 2, mode: "off".into(), ..idle() }), ""), serde_json::json!({"t": "outer", "n": 2}));
        assert_eq!(o.picture(), Bits::white(144, 168));
        let bad = o.take(r#"{"t":"outer","n":3,"lines":7}"#, "");
        assert_eq!(bad["n"], 3);
        assert!(bad["err"].as_str().is_some_and(|e| e.starts_with("bad outer frame")), "{bad}");
        assert_eq!(o.take(r#"{"t":"outer","n":4,"mode":"idle","lines":null}"#, ""), serde_json::json!({"t": "outer", "n": 4}));
    }

    #[test]
    fn a_panel_gets_each_change_and_whole_frames() {
        let seen = Rc::new(RefCell::new(Seen::default()));
        let (mut o, _d) = outer(Some(Ok(Box::new(Fake(seen.clone())))));
        o.take(&line(&idle()), "");
        o.take(&line(&Frame { n: 2, ..idle() }), "");
        assert_eq!(seen.borrow().pictures.len(), 1, "the same picture is not sent again");
        o.take(&line(&Frame { n: 3, full: true, ..idle() }), "");
        assert_eq!(seen.borrow().pictures.len(), 2, "a frame drawn whole goes");
        // The block font draws every digit alike: levels of other lengths.
        o.take(&line(&Frame { n: 4, battery: 100, ..idle() }), "");
        assert_eq!(seen.borrow().pictures.len(), 3);
        assert_eq!(seen.borrow().pictures[2], o.picture());
        seen.borrow_mut().fail = Some("DIRTYFB: EIO".into());
        assert_eq!(o.take(&line(&Frame { n: 5, battery: 9, ..idle() }), ""), serde_json::json!({"t": "outer", "n": 5, "err": "DIRTYFB: EIO"}));
        seen.borrow_mut().fail = None;
        assert_eq!(o.take(&line(&Frame { n: 6, battery: 9, ..idle() }), ""), serde_json::json!({"t": "outer", "n": 6}));
        assert_eq!(seen.borrow().pictures.len(), 5, "after a failure the picture goes again");
    }

    #[test]
    fn no_outer_card_answers_each_frame_with_why() {
        let (mut o, _d) = outer(Some(Err("no virtio_gpu card at 144x168".into())));
        let r = o.take(&line(&idle()), "");
        assert_eq!(r, serde_json::json!({"t": "outer", "n": 1, "err": "no outer display: no virtio_gpu card at 144x168"}));
    }

    // The Han forms are those of the frame's language, whatever the inner
    // display drew last; a frame that names none (an old Shell's) has the
    // inner display's last frame's, before one PHONE_LANG's. Taiwan's file
    // here draws Han characters hollow.
    #[test]
    fn a_frame_is_drawn_in_its_languages_han_forms() {
        let (mut o, dir) = outer(None);
        let hollow = blocks(ASCII).replace(&"FFE0\n".repeat(11), &format!("FFE0\n{}FFE0\n", "8020\n".repeat(9)));
        std::fs::write(dir.0.join("fusion-pixel-12px-proportional-zh_tw.bdf"), &hollow).unwrap();
        let (sc, tc) = (BitFont::parse(&blocks(ASCII)).unwrap(), BitFont::parse(&hollow).unwrap());
        let f = Frame { net: "\u{5f20}\u{4e09}".into(), ..idle() };
        let (simplified, traditional) = (pen(&sc).draw(&f, 144, 168), pen(&tc).draw(&f, 144, 168));
        assert_ne!(simplified, traditional);
        let mut drawn = |lang: &str, inner: &str| {
            o.take(&line(&Frame { lang: lang.into(), ..f.clone() }), inner);
            o.picture()
        };
        crate::canvas::set_han(Han::Sc);
        assert_eq!(drawn("zh-Hant", ""), traditional, "the inner display last drawn in Simplified forms");
        assert_eq!(drawn("zh-Hant-HK", ""), traditional, "Hong Kong's: Taiwan's file");
        crate::canvas::set_han(Han::Tc);
        assert_eq!(drawn("zh-Hans", "zh-Hant"), simplified);
        assert_eq!(drawn("", "zh-Hant"), traditional, "an old Shell's: the inner display's language");
        assert_eq!(drawn("", "en"), simplified);
        let own = if Han::of(crate::i18n::lang()) == Han::Sc { &simplified } else { &traditional };
        assert_eq!(&drawn("", ""), own, "before the inner display's first frame: PHONE_LANG's");
        crate::canvas::set_han(Han::default());
    }

    #[test]
    fn without_the_bitmap_font_text_is_still_drawn() {
        let dir = tempfile_dir::Dir::new();
        let mut o = Outer::new((144, 168), dir.0.clone(), None, None);
        let b = o.draw(&idle());
        assert!(ink(&b, (0, 16, 144, 60)).is_some(), "the time, in boxes");
    }

    /// The Shell's outer strings (shell/outer.go, clock.go, telephony.go,
    /// simpin.go, cellcall.go, messaging.go) whose characters Fusion Pixel
    /// must have.
    const SHELL_STRINGS: &[&str] = &[
        "No service", "Incoming call", "Video call invitation", "The alarm is ringing", "Power key snoozes", "Unknown number", "Open the lid to answer", "Power key silences",
        "National alert", "Extreme alert", "Severe alert", "AMBER alert", "Test alert",
        "Missed calls: %d", "Messages: %d", "Notifications: %d", "Fully charged", "Fast charging", "Charging", "Alarm %s", "Alarm %s (snoozed)", "Playing %s",
        "Answering puts %s on hold", "Ringtone silenced", "Silent mode \u{b7} vibrate", "Silent mode \u{b7} no vibration", "SIM locked", "No SIM card", "SIM card fault",
        "\u{25cf} Call %s", "\u{25cf} On hold %s", "\u{25cf} Calling\u{2026}", "{weekday}, {month} {day}", "%d:%02d AM", "%d:%02d PM",
        "Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday",
        "January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December",
    ];

    /// What of s is drawn: the placeholders and verbs gone.
    fn drawn(s: &str) -> String {
        let mut out = String::new();
        let mut rest = s;
        while let Some(i) = rest.find(['{', '%']) {
            out += &rest[..i];
            let tail = &rest[i..];
            let end = if tail.starts_with('{') { tail.find('}').map_or(tail.len(), |j| j + 1) } else { tail.find(|c: char| c.is_ascii_alphabetic()).map_or(tail.len(), |j| j + 1) };
            rest = &tail[end..];
        }
        out + rest
    }

    // PHONE_PAINT_OUTER_FONTS: Fusion Pixel's BDFs there have every
    // character of the Shell's outer strings, in each catalog's language,
    // and of what the status row shows (digits, %, UNKNOWN_LEVEL, the
    // airplane mark).
    #[test]
    fn the_bitmap_font_has_the_shells_outer_strings() {
        let Some(dir) = std::env::var_os("PHONE_PAINT_OUTER_FONTS").filter(|d| !d.is_empty()) else {
            println!("PHONE_PAINT_OUTER_FONTS unset: the bitmap font's coverage is not checked");
            return;
        };
        let locale = Path::new(env!("CARGO_MANIFEST_DIR")).join("../shell/locale");
        let mut missing = Vec::new();
        for (lang, han) in [("en", Han::Sc), ("zh-Hans", Han::Sc), ("zh-Hant", Han::Tc), ("es", Han::Sc)] {
            let file = font_files(Path::new(&dir), han).into_iter().find(|p| p.exists()).unwrap_or_else(|| panic!("no Fusion Pixel BDF for {han:?} in {dir:?}"));
            let font = BitFont::load(&file).unwrap();
            let catalog: serde_json::Value = if lang == "en" { serde_json::Value::Null } else { serde_json::from_slice(&std::fs::read(locale.join(format!("{lang}.json"))).unwrap()).unwrap() };
            let mut text = String::from("0123456789:% ") + UNKNOWN_LEVEL;
            for id in SHELL_STRINGS {
                let t = catalog[id].as_str().filter(|t| !t.is_empty()).unwrap_or(id);
                assert!(lang == "en" || catalog[id].is_string(), "{lang}: {id:?} has no translation");
                text += &drawn(t);
            }
            let mut lacks: Vec<char> = text.chars().filter(|&c| !font.has(c)).collect();
            lacks.sort();
            lacks.dedup();
            println!("{lang}: {} of {} characters in {}", text.chars().count() - lacks.len(), text.chars().count(), file.display());
            if !lacks.is_empty() {
                missing.push(format!("{lang} ({}): {}", file.display(), lacks.iter().map(|c| format!("U+{:04X}", *c as u32)).collect::<Vec<_>>().join(" ")));
            }
        }
        let air = font_files(Path::new(&dir), Han::Sc).into_iter().find(|p| p.exists()).map(|p| BitFont::load(&p).unwrap());
        println!("the airplane mark U+2708: {}", if air.is_some_and(|f| f.has('\u{2708}')) { "in the font" } else { "from the vector fonts" });
        assert!(missing.is_empty(), "the bitmap font lacks {}", missing.join("; "));
    }

    // PHONE_PAINT_OUTER_FONTS: each mode in Simplified Chinese drawn with
    // Fusion Pixel at 144 x 168, printed two pixel rows a line, for a look.
    #[test]
    fn the_modes_drawn_with_the_bitmap_font() {
        let Some(dir) = std::env::var_os("PHONE_PAINT_OUTER_FONTS").filter(|d| !d.is_empty()) else {
            println!("PHONE_PAINT_OUTER_FONTS unset: the modes are not drawn with the bitmap font");
            return;
        };
        let file = font_files(Path::new(&dir), Han::Sc).into_iter().find(|p| p.exists()).unwrap();
        let font = BitFont::load(&file).unwrap();
        println!("{}: {} glyphs, {} px, ascent {}, descent {}", file.display(), font.glyphs.len(), font.size, font.ascent, font.descent);
        let catalog: serde_json::Value = serde_json::from_slice(&std::fs::read(Path::new(env!("CARGO_MANIFEST_DIR")).join("../shell/locale/zh-Hans.json")).unwrap()).unwrap();
        let tr = |id: &str| catalog[id].as_str().unwrap_or(id).to_string();
        let p = pen(&font);
        let idle = Frame {
            net: tr("No service"),
            date: tr("{weekday}, {month} {day}").replace("{weekday}", &tr("Tuesday")).replace("{month}", &tr("December")).replace("{day}", "15"),
            lines: vec![tr("Missed calls: %d").replace("%d", "2"), tr("Messages: %d").replace("%d", "1"), tr("Charging"), tr("Alarm %s").replace("%s", "07:00")],
            ..idle()
        };
        let ring = Frame { mode: "ring".into(), head: tr("Incoming call"), title: "Li Si".into(), detail: "13800000002".into(), lines: vec![tr("Open the lid to answer"), tr("Power key silences")], ..idle.clone() };
        let call = Frame { mode: "call".into(), head: tr("\u{25cf} Call %s").replace("%s", "03:12"), title: "Li Si".into(), detail: "13800000002".into(), lines: vec![], ..idle.clone() };
        let alarm = Frame { mode: "alarm".into(), head: tr("The alarm is ringing"), title: "07:00".into(), detail: "Wake up".into(), lines: vec![tr("Power key snoozes")], ..idle.clone() };
        let air = Frame { net: AIRPLANE.into(), ..idle.clone() };
        let named = |f: &Frame, title: &str, detail: &str| {
            from_shell(serde_json::json!({"mode": f.mode, "net": f.net, "signal": f.signal, "battery": f.battery, "head": f.head, "title": title, "detail": detail, "lines": f.lines, "wrap": true}))
        };
        let long = named(&ring, &format!("{}{}", UYGHUR.concat(), UYGHUR.concat()), "13800000002");
        let alert = named(&Frame { head: String::new(), lines: vec![], ..alarm.clone() }, &tr("National alert"), ALERT);
        for (name, f) in [("idle", &idle), ("ring", &ring), ("ring, a long name", &long), ("call", &call), ("alarm", &alarm), ("alert", &alert), ("airplane", &air)] {
            let b = p.draw(f, 144, 168);
            println!("{name}:");
            for y in (0..b.h).step_by(2) {
                let row: String = (0..b.w).map(|x| match (b.black(x, y), b.black(x, y + 1)) {
                    (true, true) => '\u{2588}',
                    (true, false) => '\u{2580}',
                    (false, true) => '\u{2584}',
                    (false, false) => '.',
                }).collect();
                println!("|{row}|");
            }
        }
    }
}
