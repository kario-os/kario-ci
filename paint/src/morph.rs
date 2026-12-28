//! Text that changes in place (37-motion.md §2.11): where a clock, a count
//! or a calculator's display changes, its digits roll to the new ones and
//! what stays slides to its new place; a changed label cross-fades within
//! its box; a letter cycled on a 12-key pad rolls to the next. Each piece
//! of text drawn keeps what it showed and since when it changes; changing
//! again before it is done, or more often than a morph takes, it shows the
//! new text at once. Snapshots and motion off show the end; reduced motion
//! only cross-fades. A switch flipped slides its knob over (Morphs::switch).

use std::time::Instant;

use crate::canvas::{Canvas, Face, Rgb};
use crate::design::SWITCH_MS;
use crate::paint::Ease;

/// A change takes MORPH_MS, eased out.
pub const MORPH_MS: f32 = 150.0;

/// Texts longer than this cross-fade whole.
const MAX_CHARS: usize = 40;

/// How a piece of text changes.
#[derive(Clone, Copy, PartialEq, Debug)]
pub enum How {
    /// Digits roll (a clock, a count, a display); other characters that
    /// change cross-fade in place, and too much changed cross-fades whole.
    Digits,
    /// Letters roll as digits do (a letter cycled on a 12-key pad).
    Letters,
    /// The whole cross-fades (a label).
    Fade,
}

/// One character's part in a change, by its index in the old text and in
/// the new.
#[derive(Clone, Copy, PartialEq, Debug)]
pub enum Piece {
    /// In both: it slides from where it was to where it is.
    Kept(usize, usize),
    /// One in the place of the other: digits roll, others cross-fade.
    Swap(usize, usize),
    /// Only in the old text: it fades out.
    Gone(usize),
    /// Only in the new: it fades in.
    Came(usize),
}

struct Slot {
    key: u64,
    shown: String,
    old: String,
    since: Option<Instant>,
    last: Option<Instant>,
    seen: bool,
}

/// A switch drawn: how far on it is (0 off, 1 on).
struct Toggle {
    key: u64,
    on: Ease,
    seen: bool,
}

/// The pieces of text and the switches drawn and their changes; `now`
/// None (snapshots, motion off) shows each as it is, `fade` (reduced
/// motion) only cross-fades.
#[derive(Default)]
pub struct Morphs {
    slots: Vec<Slot>,
    toggles: Vec<Toggle>,
    pub now: Option<Instant>,
    pub fade: bool,
}

impl Morphs {
    /// Before a frame is drawn.
    pub fn begin(&mut self, now: Option<Instant>, fade: bool) {
        (self.now, self.fade) = (now, fade);
        for s in &mut self.slots {
            s.seen = false;
        }
        for t in &mut self.toggles {
            t.seen = false;
        }
    }

    /// After: the pieces of text and the switches it did not draw are
    /// forgotten (shown again, they start as they are).
    pub fn end(&mut self) {
        self.slots.retain(|s| s.seen);
        self.toggles.retain(|t| t.seen);
    }

    /// A change is under way.
    pub fn running(&self, now: Option<Instant>) -> bool {
        let Some(now) = now else { return false };
        self.slots.iter().any(|s| s.since.is_some_and(|t| ms(t, now) < MORPH_MS))
    }

    /// A switch is sliding.
    pub fn switching(&self, now: Option<Instant>) -> bool {
        self.toggles.iter().any(|t| t.on.running(now))
    }

    /// How far on the switch key is (0 off, 1 on): the first time as it
    /// is; flipped, sliding there in SWITCH_MS, eased out, and flipped back
    /// mid-way, from where it is without passing either end (37-motion.md
    /// §3); on Appearance's spring past the end and back (below 0 or over
    /// 1 meanwhile); without now, at once.
    pub fn switch(&mut self, key: u64, on: bool) -> f32 {
        let (to, now) = (if on { 1.0 } else { 0.0 }, self.now);
        let Some(t) = self.toggles.iter_mut().find(|t| t.key == key) else {
            let mut e = Ease::default();
            e.jump(to);
            self.toggles.push(Toggle { key, on: e, seen: true });
            return to;
        };
        t.seen = true;
        t.on.spring_to(to, now, SWITCH_MS);
        if t.on.running(now) {
            t.on.value(now)
        } else {
            to
        }
    }

    /// The text the piece key shows changes from, and the eased share of
    /// the way it has gone, while it changes; None: it shows text as it is.
    pub fn at(&mut self, key: u64, text: &str) -> Option<(String, f32)> {
        let now = self.now;
        let Some(i) = self.slots.iter().position(|s| s.key == key) else {
            self.slots.push(Slot { key, shown: text.to_string(), old: String::new(), since: None, last: None, seen: true });
            return None;
        };
        let s = &mut self.slots[i];
        s.seen = true;
        if s.shown != text {
            let old = std::mem::replace(&mut s.shown, text.to_string());
            let fast = matches!((s.last, now), (Some(l), Some(n)) if ms(l, n) < MORPH_MS);
            s.last = now;
            match now {
                Some(n) if !fast => (s.old, s.since) = (old, Some(n)),
                _ => s.since = None,
            }
        }
        let (since, now) = (s.since?, now?);
        let t = ms(since, now) / MORPH_MS;
        if t >= 1.0 {
            s.since = None;
            return None;
        }
        Some((s.old.clone(), 1.0 - (1.0 - t).powi(3)))
    }
}

fn ms(from: Instant, to: Instant) -> f32 {
    to.saturating_duration_since(from).as_secs_f32() * 1000.0
}

/// What each character does going from old to new; None where the whole
/// cross-fades (a label, a long text, too much changed). Where both are
/// the same words around numbers, a number keeping its length changes
/// digit by digit (a clock's minute, a percentage), one that grows or
/// shrinks as in other text: what stays is the longest common run of
/// characters, between two of them the changed ones pair up from the
/// right (a count's last digits; a calculator's next digit comes in).
pub fn pieces(old: &[char], new: &[char], how: How) -> Option<Vec<Piece>> {
    let (n, m) = (old.len(), new.len());
    if how == How::Fade || n > MAX_CHARS || m > MAX_CHARS {
        return None;
    }
    let out = numbers(old, new, how).unwrap_or_else(|| common(old, new));
    let rolls = |c: char| if how == How::Letters { c.is_alphanumeric() } else { c.is_ascii_digit() };
    let kept = out.iter().filter(|p| matches!(p, Piece::Kept(..))).count();
    let changed_roll = out.iter().all(|p| match *p {
        Piece::Kept(..) => true,
        Piece::Swap(a, b) => rolls(old[a]) && rolls(new[b]),
        Piece::Gone(a) => rolls(old[a]),
        Piece::Came(b) => rolls(new[b]),
    });
    (changed_roll || kept * 2 >= n.max(m)).then_some(out)
}

/// The pieces of two texts of the same words around numbers, number by
/// number; None for other texts.
fn numbers(old: &[char], new: &[char], how: How) -> Option<Vec<Piece>> {
    let (a, b) = (runs(old), runs(new));
    if how != How::Digits || a.len() != b.len() {
        return None;
    }
    let mut out = Vec::new();
    for (ra, rb) in a.into_iter().zip(b) {
        let digits = old[ra.start].is_ascii_digit();
        if digits != new[rb.start].is_ascii_digit() || (!digits && old[ra.clone()] != new[rb.clone()]) {
            return None;
        }
        if ra.len() == rb.len() {
            out.extend(ra.zip(rb).map(|(i, j)| if old[i] == new[j] { Piece::Kept(i, j) } else { Piece::Swap(i, j) }));
        } else {
            let (i0, j0) = (ra.start, rb.start);
            out.extend(common(&old[ra], &new[rb]).into_iter().map(|p| match p {
                Piece::Kept(i, j) => Piece::Kept(i0 + i, j0 + j),
                Piece::Swap(i, j) => Piece::Swap(i0 + i, j0 + j),
                Piece::Gone(i) => Piece::Gone(i0 + i),
                Piece::Came(j) => Piece::Came(j0 + j),
            }));
        }
    }
    Some(out)
}

/// The runs of digits and of other characters in s.
fn runs(s: &[char]) -> Vec<std::ops::Range<usize>> {
    let mut out: Vec<std::ops::Range<usize>> = Vec::new();
    for (i, c) in s.iter().enumerate() {
        match out.last_mut() {
            Some(r) if s[r.start].is_ascii_digit() == c.is_ascii_digit() => r.end = i + 1,
            _ => out.push(i..i + 1),
        }
    }
    out
}

/// The pieces by the longest common run of characters, the changed ones
/// between two of its characters paired up from the right.
fn common(old: &[char], new: &[char]) -> Vec<Piece> {
    let (n, m) = (old.len(), new.len());
    let at = |i: usize, j: usize| i * (m + 1) + j;
    let mut t = vec![0u8; (n + 1) * (m + 1)];
    for i in (0..n).rev() {
        for j in (0..m).rev() {
            t[at(i, j)] = if old[i] == new[j] { t[at(i + 1, j + 1)] + 1 } else { t[at(i + 1, j)].max(t[at(i, j + 1)]) };
        }
    }
    let mut out = Vec::new();
    let (mut gone, mut came) = (Vec::new(), Vec::new());
    let flush = |out: &mut Vec<Piece>, gone: &mut Vec<usize>, came: &mut Vec<usize>| {
        let k = gone.len().min(came.len());
        let (g, c) = (gone.len() - k, came.len() - k);
        out.extend(gone[..g].iter().map(|&i| Piece::Gone(i)));
        out.extend(came[..c].iter().map(|&j| Piece::Came(j)));
        out.extend((0..k).map(|q| Piece::Swap(gone[g + q], came[c + q])));
        gone.clear();
        came.clear();
    };
    let (mut i, mut j) = (0, 0);
    while i < n || j < m {
        if i < n && j < m && old[i] == new[j] && t[at(i, j)] == t[at(i + 1, j + 1)] + 1 {
            flush(&mut out, &mut gone, &mut came);
            out.push(Piece::Kept(i, j));
            (i, j) = (i + 1, j + 1);
        } else if j >= m || (i < n && t[at(i + 1, j)] >= t[at(i, j + 1)]) {
            gone.push(i);
            i += 1;
        } else {
            came.push(j);
            j += 1;
        }
    }
    flush(&mut out, &mut gone, &mut came);
    out
}

/// Whether a swap of a rolls: digits (letters too, for How::Letters).
fn rolls(how: How, a: char, b: char) -> bool {
    match how {
        How::Digits => a.is_ascii_digit() && b.is_ascii_digit(),
        How::Letters => a.is_alphanumeric() && b.is_alphanumeric(),
        How::Fade => false,
    }
}

/// Digits roll up (the new from below) when the number grows or a letter
/// cycles on, down when it shrinks (a timer counting down).
fn up(old: &[char], new: &[char], how: How) -> bool {
    let digits = |s: &[char]| s.iter().filter(|c| c.is_ascii_digit()).copied().collect::<Vec<_>>();
    let (a, b) = (digits(old), digits(new));
    how == How::Letters || (b.len(), &b) >= (a.len(), &a)
}

/// Draws text whose left edge is at x, top at y, changing from old (its
/// left edge where the anchor k keeps the same: 0 the left edges, 0.5 the
/// middles, 1 the right edges) at eased share e of the way, within the
/// line both take; `fade`: cross-fade only (reduced motion).
#[allow(clippy::too_many_arguments)]
pub fn draw(cv: &mut Canvas, how: How, fade: bool, face: Face, size: f32, (x, k): (f32, f32), y: f32, old: &str, new: &str, c: Rgb, e: f32) {
    let (s, w, ow) = (cv.s, cv.measure(face, size, new), cv.measure(face, size, old));
    let ox = x + k * (w - ow);
    let line = cv.line_height(face, size);
    let pad = size * 0.5;
    let clip = (ox.min(x) - pad, y, (ox + ow).max(x + w) + pad, y + line);
    let px = |v: f32| (v * s).round() / s;
    let (oc, nc): (Vec<char>, Vec<char>) = (old.chars().collect(), new.chars().collect());
    let Some(ps) = pieces(&oc, &nc, how).filter(|_| !fade) else {
        cv.clipped_text(face, size, ox, y, old, c, clip, 1.0 - e);
        cv.clipped_text(face, size, x, y, new, c, clip, e);
        return;
    };
    let cells = |cv: &Canvas, chars: &[char], from: f32| {
        let mut at = from;
        (0..chars.len())
            .map(|i| {
                let l = at;
                at += cv.measure_char(face, size, chars[i], chars.get(i + 1).copied());
                (l, at - l)
            })
            .collect::<Vec<(f32, f32)>>()
    };
    let (oc_at, nc_at) = (cells(cv, &oc, ox), cells(cv, &nc, x));
    let (ol, nl): (Vec<f32>, Vec<f32>) = (oc_at.iter().map(|c| c.0).collect(), nc_at.iter().map(|c| c.0).collect());
    let dir = if up(&oc, &nc, how) { 1.0 } else { -1.0 };
    // What an op covers is its clip: a character's is its own column.
    let column = |l: f32, w: f32| (l - pad * 0.5, clip.1, l + w + pad * 0.5, clip.3);
    let put = |cv: &mut Canvas, t: &str, (x, w): (f32, f32), dy: f32, a: f32| cv.clipped_text(face, size, x, y + dy, t, c, column(x, w), a);
    for p in ps {
        match p {
            Piece::Kept(i, j) if (nl[j] - ol[i]).abs() < 0.01 => _ = cv.text(face, size, nl[j], y, &alone(&nc, j), c),
            Piece::Kept(i, j) => put(cv, &alone(&nc, j), (ol[i] + (nl[j] - ol[i]) * e, nc_at[j].1), 0.0, 1.0),
            Piece::Swap(i, j) if rolls(how, oc[i], nc[j]) => {
                put(cv, &alone(&oc, i), oc_at[i], -dir * px(line * e), 1.0);
                put(cv, &alone(&nc, j), nc_at[j], dir * px(line * (1.0 - e)), 1.0);
            }
            Piece::Swap(i, j) => {
                put(cv, &alone(&oc, i), oc_at[i], 0.0, 1.0 - e);
                put(cv, &alone(&nc, j), nc_at[j], 0.0, e);
            }
            Piece::Gone(i) => put(cv, &alone(&oc, i), oc_at[i], 0.0, 1.0 - e),
            Piece::Came(j) => put(cv, &alone(&nc, j), nc_at[j], dir * px(line * 0.5 * (1.0 - e)), e),
        }
    }
}

/// Character i of chars to draw on its own: with the variation selector
/// after it, which asks for it as text or as an emoji.
fn alone(chars: &[char], i: usize) -> String {
    let n = if chars.get(i + 1).is_some_and(|&c| matches!(c, '\u{fe0e}' | '\u{fe0f}')) { 2 } else { 1 };
    chars[i..i + n].iter().collect()
}

/// Text whose left edge is at x, top at y, as cv.text draws it; while the
/// piece key changes (Canvas::morphs), from what it showed (`how`, the
/// anchor k: see draw). Returns its width.
#[allow(clippy::too_many_arguments)]
pub fn text(cv: &mut Canvas, key: u64, how: How, face: Face, size: f32, x: f32, k: f32, y: f32, new: &str, c: Rgb) -> f32 {
    let Some(m) = cv.morphs.as_mut() else {
        return cv.text(face, size, x, y, new, c);
    };
    let fade = m.fade;
    match m.at(key, new) {
        Some((old, e)) => {
            draw(cv, how, fade, face, size, (x, k), y, &old, new, c, e);
            cv.measure(face, size, new)
        }
        None => cv.text(face, size, x, y, new, c),
    }
}

/// A key for a piece of text.
pub fn key(what: &impl std::hash::Hash) -> u64 {
    use std::hash::Hasher;
    let mut h = std::collections::hash_map::DefaultHasher::new();
    what.hash(&mut h);
    h.finish()
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::time::Duration;

    fn ch(s: &str) -> Vec<char> {
        s.chars().collect()
    }

    // A clock's minute: the colon stays, the digits that change roll in
    // their places (a 0 that moves over is not taken for one that stays);
    // a count that grows a digit has it come in on the left, one that
    // loses one has it go; the calculator's next digit comes in, what was
    // there stays.
    #[test]
    fn digits_pair_up_from_the_right() {
        use Piece::*;
        assert_eq!(pieces(&ch("12:59"), &ch("13:00"), How::Digits), Some(vec![Kept(0, 0), Swap(1, 1), Kept(2, 2), Swap(3, 3), Swap(4, 4)]));
        assert_eq!(pieces(&ch("10:09"), &ch("10:10"), How::Digits), Some(vec![Kept(0, 0), Kept(1, 1), Kept(2, 2), Swap(3, 3), Swap(4, 4)]));
        assert_eq!(pieces(&ch("100%"), &ch("99%"), How::Digits), Some(vec![Gone(0), Swap(1, 0), Swap(2, 1), Kept(3, 2)]));
        assert_eq!(pieces(&ch("9"), &ch("10"), How::Digits), Some(vec![Came(0), Swap(0, 1)]));
        assert_eq!(pieces(&ch("12+3"), &ch("12+34"), How::Digits), Some(vec![Kept(0, 0), Kept(1, 1), Kept(2, 2), Kept(3, 3), Came(4)]));
        assert_eq!(pieces(&ch("50%"), &ch("49%"), How::Digits), Some(vec![Swap(0, 0), Swap(1, 1), Kept(2, 2)]));
        assert_eq!(pieces(&ch("Volume 5"), &ch("Volume 6"), How::Digits).map(|p| p[7]), Some(Swap(7, 7)));
    }

    // A label, a word changed for another, a long text: the whole
    // cross-fades; letters roll only where they are cycled.
    #[test]
    fn labels_cross_fade_whole() {
        assert_eq!(pieces(&ch("Open"), &ch("Call"), How::Digits), None);
        assert_eq!(pieces(&ch("On"), &ch("Off"), How::Digits), None);
        assert_eq!(pieces(&ch("Error"), &ch("0"), How::Digits), None);
        assert_eq!(pieces(&ch("1"), &ch("2"), How::Fade), None);
        assert_eq!(pieces(&ch(&"9".repeat(41)), &ch(&"8".repeat(41)), How::Digits), None);
        assert_eq!(pieces(&ch("a"), &ch("b"), How::Letters), Some(vec![Piece::Swap(0, 0)]));
        assert!(pieces(&ch("ab"), &ch("ac"), How::Digits).is_some(), "half of it stays: c cross-fades in place");
        assert!(up(&ch("9"), &ch("10"), How::Digits) && !up(&ch("10"), &ch("09"), How::Digits) && up(&ch("c"), &ch("a"), How::Letters));
    }

    // While a number beside a heart asked for as an emoji (U+FE0F after
    // it) rolls, the heart is drawn with its selector, and the number
    // where the text drawn at once has it.
    #[test]
    fn an_emoji_asked_for_stays_one_while_a_number_rolls() {
        let Ok(fonts) = crate::canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let mut cv = Canvas::recording(480, 640, 2.0, Box::leak(Box::new(fonts)));
        let (size, x) = (14.0, 10.0);
        draw(&mut cv, How::Digits, false, Face::Sans, size, (x, 0.0), 20.0, "\u{2665}\u{fe0f} 3", "\u{2665}\u{fe0f} 4", Rgb(0, 0, 0), 0.5);
        let drawn: Vec<(String, f32)> = cv
            .take()
            .into_iter()
            .filter_map(|r| match r.op {
                crate::canvas::Op::Text { text, x, .. } | crate::canvas::Op::Marquee { text, x, .. } => Some((text, x)),
                _ => None,
            })
            .collect();
        assert!(drawn.iter().any(|(t, at)| t == "\u{2665}\u{fe0f}" && (at - x).abs() < 0.01), "the heart alone: {drawn:?}");
        let four = x + cv.measure(Face::Sans, size, "\u{2665}\u{fe0f} ");
        assert!(drawn.iter().any(|(t, at)| t == "4" && (at - four).abs() < 0.01), "4 not at {four}: {drawn:?}");
    }

    // A piece of text drawn: the first time as it is; changed, from what
    // it showed, eased out over MORPH_MS, then as it is; changed again
    // mid-way, at once to the new text (nothing queues, nothing waits);
    // changing more often than a morph takes, at once each time; without
    // now (snapshots, motion off), at once; not drawn, forgotten.
    #[test]
    fn a_change_runs_its_time_and_gives_way() {
        let t0 = Instant::now();
        let at = |ms: u64| Some(t0 + Duration::from_millis(ms));
        let mut m = Morphs::default();
        m.begin(at(0), false);
        assert_eq!(m.at(1, "10:00"), None, "the first time as it is");
        m.begin(at(1000), false);
        assert_eq!(m.at(1, "10:01"), Some(("10:00".into(), 0.0)), "changed: from what it showed");
        m.begin(at(1075), false);
        let (old, e) = m.at(1, "10:01").unwrap();
        assert!(old == "10:00" && e > 0.8 && e < 1.0, "eased out: {e}");
        assert!(m.running(at(1075)) && !m.running(at(1150)));
        m.begin(at(1150), false);
        assert_eq!(m.at(1, "10:01"), None, "done");
        m.begin(at(2000), false);
        assert!(m.at(1, "10:02").is_some());
        m.begin(at(2050), false);
        assert_eq!(m.at(1, "10:03"), None, "changed again mid-way: the new text at once");
        m.begin(at(2100), false);
        assert_eq!(m.at(1, "10:04"), None, "changing faster than a morph: at once");
        m.begin(at(3000), false);
        assert!(m.at(1, "10:05").is_some(), "slow again: it morphs");
        m.begin(None, false);
        assert_eq!(m.at(1, "10:06"), None, "a snapshot: the end");
        m.begin(at(4000), false);
        m.end();
        m.begin(at(5000), false);
        assert_eq!(m.at(1, "10:07"), None, "not drawn last time: as it is");
    }

    // A switch drawn: the first time as it is; flipped, sliding over
    // SWITCH_MS, eased out; flipped back mid-way, on from where it is and
    // never past either end; without now (snapshots, motion off), at once;
    // not drawn, forgotten.
    #[test]
    fn a_switch_slides_and_turns_back() {
        let t0 = Instant::now();
        let at = |ms: u64| Some(t0 + Duration::from_millis(ms));
        let mut m = Morphs::default();
        m.begin(at(0), false);
        assert_eq!(m.switch(1, false), 0.0, "the first time as it is");
        assert!(!m.switching(at(0)));
        m.begin(at(1000), false);
        assert_eq!(m.switch(1, true), 0.0, "flipped: from where it was");
        assert!(m.switching(at(1000)));
        m.begin(at(1060), false);
        let half = m.switch(1, true);
        assert!(half > 0.8 && half < 0.95, "half the time, eased out: {half}");
        m.begin(at(1120), false);
        assert_eq!(m.switch(1, true), 1.0, "done in SWITCH_MS");
        assert!(!m.switching(at(1120)));
        m.begin(at(2000), false);
        assert_eq!(m.switch(1, false), 1.0);
        m.begin(at(2030), false);
        let mid = m.switch(1, false);
        assert!(mid > 0.2 && mid < 0.8, "on its way: {mid}");
        assert_eq!(m.switch(1, true), mid, "flipped back: from where it is");
        let mut last = mid;
        for ms in (2040..=2160).step_by(10) {
            m.begin(at(ms), false);
            let v = m.switch(1, true);
            assert!(v >= last && v <= 1.0, "back on without passing the end: {v} after {last} at {ms}");
            last = v;
        }
        assert_eq!(last, 1.0);
        m.begin(None, false);
        assert_eq!(m.switch(1, false), 0.0, "without now: at once");
        m.begin(at(3000), false);
        m.end();
        m.begin(at(4000), false);
        assert_eq!(m.switch(1, true), 1.0, "not drawn last time: as it is");
        assert!(!m.switching(at(4000)));
    }

    // On Appearance's spring (motion::springy) a switch flipped slides
    // past its end and back, at rest SPRING_STRETCH times SWITCH_MS after;
    // flipped back while past the end, it turns from where it is, with no
    // jump, and springs past the other end. Before, it stopped at the end.
    #[test]
    fn a_springy_switch_goes_past_its_end_and_back() {
        let t0 = Instant::now();
        let at = |ms: u64| Some(t0 + Duration::from_millis(ms));
        let mut m = Morphs::default();
        crate::motion::set_spring(true);
        m.begin(at(0), false);
        assert_eq!(m.switch(1, false), 0.0, "the first time as it is");
        let mut on = Vec::new();
        for ms in (1000..=1180).step_by(10) {
            m.begin(at(ms), false);
            on.push(m.switch(1, true));
        }
        let top = on.iter().copied().fold(0.0, f32::max);
        let peak = on.iter().position(|&v| v == top).unwrap();
        assert!(on[0] == 0.0 && on.iter().all(|&v| v >= 0.0), "from the left end on: {on:?}");
        assert!(top > 1.05 && top < 1.15, "past the right end: {on:?}");
        assert!(on[peak + 1..].iter().all(|&v| v < top) && on[17] < 1.0 + (top - 1.0) / 4.0, "and back: {on:?}");
        assert!(on[18] == 1.0 && !m.switching(at(1180)), "at rest in SWITCH_MS × SPRING_STRETCH: {on:?}");
        m.begin(at(2000), false);
        assert_eq!(m.switch(1, false), 1.0);
        m.begin(at(2070), false);
        let past = m.switch(1, false);
        assert!(past < 0.0 && past > -0.15, "past the left end: {past}");
        assert_eq!(m.switch(1, true), past, "flipped back: from where it is");
        let mut last = past;
        for ms in (2080..=2250).step_by(10) {
            m.begin(at(ms), false);
            let v = m.switch(1, true);
            assert!((v - last).abs() < 0.35, "no jump: {v} after {last} at {ms} ms");
            last = v;
        }
        assert_eq!(last, 1.0);
        crate::motion::set_spring(false);
    }
}
