// phone-gui draws an auth overlay's lines (the system's PIN screens: the
// lock screen's, the SIM card's, the anti-theft lock's, minor mode's,
// 23-renderer-protocol.md §4) as phone-paint's dialog does: every one of
// them, one under the other in the order sent, each wrapped, all in one
// style, under the title; the PIN's dots under them, centred, no label,
// at most 12; the note on one line, ended with an ellipsis where it is
// too long; the footer under them, each of its lines wrapped. Where they
// do not fit at the text's size they are all at the small size, and where
// they still do not the last are left out above the dots, each whole, the
// footer whole above the border; the Shell's own SIM card, anti-theft and
// payment screens keep their footer whole: run headless on frames as the
// Shell sends them.

use std::io::{BufRead, BufReader, Write};
use std::ops::RangeInclusive;
use std::process::{Command, Stdio};

use serde_json::{Value, json};

// The dark theme's text, dim text and danger, and the trusted surfaces'
// gold and ground, which the overlay is.
const FG: [u8; 3] = [222, 222, 228];
const DIM: [u8; 3] = [130, 132, 145];
const DANGER: [u8; 3] = [240, 95, 95];
const TRUSTED: [u8; 3] = [232, 192, 80];
const GROUND: [u8; 3] = [26, 22, 12];
// How far the border's pixels may be from its colour.
const TEXT: u8 = 6;

// phone.slint's AuthOverlay below the status bar: its border's inset,
// width and corner radius, the clip at the border's inner edge;
// Theme.small. Logical pixels.
const STATUS: f32 = 18.0;
const INSET: f32 = 3.0;
const RADIUS: f32 = 6.0;
const BORDER: f32 = 5.0;
const SMALL_SIZE: f32 = 12.0;

struct Panel {
    name: &'static str,
    w: u32,
    h: u32,
    scale: f32,
}

const PANELS: [Panel; 4] = [
    Panel { name: "bar-t9", w: 480, h: 640, scale: 2.0 },
    Panel { name: "bar-qwerty", w: 640, h: 480, scale: 2.0 },
    Panel { name: "communicator", w: 800, h: 352, scale: 1.6 },
    Panel { name: "small", w: 240, h: 320, scale: 1.0 },
];

impl Panel {
    fn px(&self, v: f32) -> usize {
        (v * self.scale).round() as usize
    }

    /// The columns inside the overlay's border.
    fn inside(&self) -> RangeInclusive<usize> {
        self.px(BORDER + 1.0)..=self.w as usize - self.px(BORDER + 1.0)
    }
}

struct Snap {
    w: usize,
    h: usize,
    rgb: Vec<u8>,
}

/// A run of rows with a colour's glyphs: its first and last row and its
/// leftmost and rightmost column, inclusive.
type Band = (usize, usize, usize, usize);

impl Snap {
    fn at(&self, x: usize, y: usize) -> [u8; 3] {
        let i = (y * self.w + x) * 3;
        [self.rgb[i], self.rgb[i + 1], self.rgb[i + 2]]
    }

    /// Whether (x, y) is a pixel of a glyph in c over the ground: c and the
    /// ground mixed, at least half of it c.
    fn glyph(&self, c: [u8; 3], x: usize, y: usize) -> bool {
        let (g, c) = (GROUND.map(f32::from), c.map(f32::from));
        let k = (0..3).max_by(|&a, &b| (c[a] - g[a]).abs().total_cmp(&(c[b] - g[b]).abs())).unwrap();
        let p = self.at(x, y).map(f32::from);
        let t = (p[k] - g[k]) / (c[k] - g[k]);
        (0.5..=1.05).contains(&t) && (0..3).all(|j| (p[j] - g[j] - t * (c[j] - g[j])).abs() <= 8.0)
    }

    /// The runs of rows from row y down with glyphs in c in columns xs, top
    /// to bottom.
    fn bands(&self, c: [u8; 3], xs: &RangeInclusive<usize>, y: usize) -> Vec<Band> {
        let mut out: Vec<Band> = Vec::new();
        let mut open = false;
        for r in y..self.h {
            let inked: Vec<usize> = xs.clone().filter(|&x| self.glyph(c, x, r)).collect();
            match (inked.first(), inked.last(), open) {
                (Some(&x0), Some(&x1), true) => {
                    let b = out.last_mut().unwrap();
                    *b = (b.0, r, b.2.min(x0), b.3.max(x1));
                }
                (Some(&x0), Some(&x1), false) => out.push((r, r, x0, x1)),
                _ => {}
            }
            open = !inked.is_empty();
        }
        out
    }

    /// The runs of columns in xs with glyphs in c in rows ys, left to
    /// right: each its first and last column, inclusive.
    fn runs(&self, c: [u8; 3], xs: &RangeInclusive<usize>, ys: RangeInclusive<usize>) -> Vec<(usize, usize)> {
        let mut out: Vec<(usize, usize)> = Vec::new();
        for x in xs.clone() {
            if !ys.clone().any(|y| self.glyph(c, x, y)) {
                continue;
            }
            match out.last_mut() {
                Some(r) if r.1 + 1 == x => r.1 = x,
                _ => out.push((x, x)),
            }
        }
        out
    }

    /// The first row where s and o differ; none if none.
    fn differs(&self, o: &Snap) -> Option<usize> {
        (0..self.h).find(|&y| (0..self.w).any(|x| self.at(x, y) != o.at(x, y)))
    }

    /// The overlay's title: the first run of rows in the gold inside the
    /// border, clear of its rounded corners.
    fn title(&self, p: &Panel) -> Band {
        let xs = p.px(INSET + RADIUS)..=self.w - p.px(INSET + RADIUS);
        let bands = self.bands(TRUSTED, &xs, p.px(STATUS + BORDER + 1.0));
        *bands.first().expect("no title drawn")
    }
}

/// phone-gui headless on panel sent frames, each snapped after it.
fn draw(name: &str, panel: &Panel, frames: &[Value]) -> Vec<Snap> {
    let dir = std::env::temp_dir().join(format!("phone-gui-auth-{}-{name}", std::process::id()));
    let mut gui = Command::new(env!("CARGO_BIN_EXE_phone-gui"))
        .arg("--headless")
        .arg("--snap-dir")
        .arg(&dir)
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .spawn()
        .expect("phone-gui");
    let mut to = gui.stdin.take().unwrap();
    let mut from = BufReader::new(gui.stdout.take().unwrap()).lines();
    let device = json!({"id": panel.name, "keypad": "t9", "width": panel.w, "height": panel.h, "scale": panel.scale});
    writeln!(to, "{}", json!({"t": "hello", "proto": "phone.frame/1", "device": device})).unwrap();
    for (i, f) in frames.iter().enumerate() {
        writeln!(to, "{f}").unwrap();
        writeln!(to, "{}", json!({"t": "snap", "name": format!("{name}-{i}")})).unwrap();
    }
    to.flush().unwrap();
    let mut snapped = 0;
    while snapped < frames.len() {
        let line = from.next().expect("phone-gui ended before the snapshots").unwrap();
        let m: Value = serde_json::from_str(&line).unwrap();
        if m["t"] == "snapped" {
            assert_eq!(m["err"], "", "{name}: snapshot {snapped}");
            snapped += 1;
        }
    }
    writeln!(to, r#"{{"t": "quit"}}"#).unwrap();
    drop(to);
    gui.wait().unwrap();
    let snaps = (0..frames.len())
        .map(|i| {
            let file = dir.join(format!("{name}-{i}.png"));
            let mut dec = png::Decoder::new(BufReader::new(std::fs::File::open(&file).unwrap()));
            dec.set_transformations(png::Transformations::normalize_to_color8());
            let mut reader = dec.read_info().unwrap();
            let mut rgb = vec![0; reader.output_buffer_size().unwrap()];
            let info = reader.next_frame(&mut rgb).unwrap();
            assert_eq!(info.color_type, png::ColorType::Rgb);
            assert_eq!((info.width, info.height), (panel.w, panel.h), "{name}: the snapshot's size");
            rgb.truncate(info.buffer_size());
            Snap { w: info.width as usize, h: info.height as usize, rgb }
        })
        .collect();
    let _ = std::fs::remove_dir_all(&dir);
    snaps
}

/// The Shell's anti-theft lines (shell/antitheft.go), a call going on: the
/// first wraps on every panel.
const THEFT: [&str; 4] = [
    "This phone was erased without its owner's PIN. It was signed in to the Kario account owner@example.com: sign in to that account to use it.",
    "Enter the code sent to owner@example.com.",
    "Removed the phone on the account's page? Press OK to check.",
    "A call is going on with 112: the end key hangs up.",
];

/// The overlay over the idle screen, as the Shell's lock screens send it.
fn framed(overlay: Value) -> Value {
    json!({"t": "frame", "screen": "sys.idle", "title": "", "body": [{"kind": "item", "title": "Behind", "focused": true}],
        "focus": 0, "soft": ["", "", ""], "status": {"time": "10:00", "net": "4G", "battery": 80, "locked": true},
        "overlay": overlay})
}

/// An auth overlay with lines, two of four typed, no note.
fn auth<S: AsRef<str>>(lines: &[S]) -> Value {
    let lines: Vec<&str> = lines.iter().map(AsRef::as_ref).collect();
    framed(json!({"kind": "auth", "title": "Anti-theft lock", "phase": -1, "choice": 0, "pin": [2, 4], "lines": lines,
        "footer": ["Left soft key: send a code · Digits: the code · OK: confirm", "Call key: emergency numbers only"]}))
}

// Each line between digits, which are all as wide: one changed, the
// first row that differs is where it is drawn, nothing else moved. No
// footer: with the anti-theft lock's, wrapped, these lines are more than
// bar-qwerty holds, and the last give way.
#[test]
fn an_auth_overlay_draws_all_its_lines() {
    let marked = |first: [char; 4], last: [char; 4]| -> Value {
        let mut f = auth(&(0..4).map(|k| format!("{} {} {}", first[k], THEFT[k], last[k])).collect::<Vec<_>>());
        f["overlay"]["footer"] = json!([]);
        f
    };
    let mut frames = vec![marked(['0'; 4], ['0'; 4])];
    for k in 0..4 {
        let mut first = ['0'; 4];
        first[k] = '8';
        frames.push(marked(first, ['0'; 4]));
        let mut last = ['0'; 4];
        last[k] = '8';
        frames.push(marked(['0'; 4], last));
    }
    for p in &PANELS {
        let s = draw(&format!("lines-{}", p.name), p, &frames);
        let (_, title, _, _) = s[0].title(p);
        let mut above = title;
        for k in 0..4 {
            let what = format!("{}, line {k}", p.name);
            let top = s[0].differs(&s[1 + 2 * k]).unwrap_or_else(|| panic!("{what}: not drawn"));
            let end = s[0].differs(&s[2 + 2 * k]).unwrap_or_else(|| panic!("{what}: not drawn to its end"));
            assert!(top > above, "{what}: starts at row {top}, not under row {above}");
            assert!(end >= top, "{what}: ends at row {end}, above its start at {top}");
            if k == 0 {
                assert!(end >= top + p.px(SMALL_SIZE), "{what}: not wrapped, at rows {top}..{end}");
            }
            above = end;
        }
        let dots = s[0].bands(TRUSTED, &p.inside(), above + 1);
        let &(top, bottom, left, right) = dots.first().unwrap_or_else(|| panic!("{}: no dots under the lines", p.name));
        let (l, r) = (left, s[0].w - 1 - right);
        assert!(l.abs_diff(r) <= 2, "{}: {l} pixels left of the dots, {r} right of them", p.name);
        for c in [FG, DIM] {
            let label = s[0].bands(c, &p.inside(), top).into_iter().find(|b| b.0 <= bottom);
            assert!(label.is_none(), "{}: a label by the dots, at {label:?}", p.name);
        }
    }
}

// Four lines alike drawn alike, as far apart.
#[test]
fn an_auth_overlays_lines_share_one_style() {
    for p in &PANELS {
        let s = draw(&format!("style-{}", p.name), p, &[auth(&["Hg"; 4])]);
        let (_, title, _, _) = s[0].title(p);
        let bands = s[0].bands(FG, &p.inside(), title + 1);
        assert_eq!(bands.len(), 4, "{}: {} lines in the text's colour, not 4: {bands:?}", p.name, bands.len());
        let (t0, b0, l0, r0) = bands[0];
        for (k, &(t, b, l, r)) in bands.iter().enumerate() {
            assert!((b - t).abs_diff(b0 - t0) <= 1, "{}: line {k} {} pixels tall, line 0 {}", p.name, b - t + 1, b0 - t0 + 1);
            assert!(l.abs_diff(l0) <= 1 && r.abs_diff(r0) <= 1, "{}: line {k} at columns {l}..{r}, line 0 at {l0}..{r0}", p.name);
            if k > 0 {
                let (gap, gap0) = (t - bands[k - 1].0, bands[1].0 - t0);
                assert!(gap.abs_diff(gap0) <= 1, "{}: line {k} {gap} rows under the one above, line 1 {gap0}", p.name);
            }
        }
    }
}

// The same first line alone and over more than any panel holds, each row
// of it from the top of an H to the foot of a g: the lines smaller, the
// last left out above the PIN's dots, no row cut through, and the footer
// under the dots, each of its lines above the border.
#[test]
fn an_auth_overlay_too_tall_is_smaller_and_cut() {
    let row = "Hg ".repeat(80);
    let mut many = vec!["Hg"];
    many.extend([row.trim_end(); 5]);
    for p in &PANELS {
        let s = draw(&format!("cut-{}", p.name), p, &[auth(&["Hg"]), auth(&many)]);
        let (_, title, _, _) = s[0].title(p);
        let what = |k: usize| format!("{}, {} lines", p.name, [1, many.len()][k]);
        let first = s[0].differs(&s[1]).unwrap_or_else(|| panic!("{}: drawn the same", what(1)));
        assert!(first > title, "{}: the title moved, rows from {first} differ", what(1));
        let line = |k: usize| *s[k].bands(FG, &p.inside(), title + 1).first().unwrap_or_else(|| panic!("{}: no line drawn", what(k)));
        let (tall, small) = (line(0).1 - line(0).0, line(1).1 - line(1).0);
        assert!(small < tall, "{}: the first line {} pixels tall, {} alone", what(1), small + 1, tall + 1);

        let s = &s[1];
        let bottom = s.h - p.px(BORDER);
        let rows = s.bands(FG, &p.inside(), title + 1);
        let (t0, b0, _, _) = rows[0];
        let cut = rows.iter().find(|b| (b.1 - b.0).abs_diff(b0 - t0) > 1);
        assert!(cut.is_none(), "{}: a row of the lines cut through, at {cut:?}; a whole one is rows {t0}..{b0}", what(1));
        let &(_, end, _, _) = rows.last().unwrap();
        let dots = s.bands(TRUSTED, &p.inside(), end + 1).into_iter().find(|b| b.1 + p.px(1.0) < bottom);
        let (_, below, _, _) = dots.unwrap_or_else(|| panic!("{}: no dots under the lines, which end at row {end}", what(1)));
        let foot = s.bands(DIM, &p.inside(), below + 1);
        assert!(foot.len() >= 2, "{}: {} lines of the footer under the dots: {foot:?}", what(1), foot.len());
        let &(_, last, _, _) = foot.last().unwrap();
        assert!(last + p.px(2.0) < bottom, "{}: the footer cut by the border at row {last}", what(1));
        let mid = (s.h as f32 - (INSET + 1.0) * p.scale) as usize;
        let xs = p.px(INSET + 8.0)..s.w - p.px(INSET + 8.0);
        let near = |c: [u8; 3], x: usize, y: usize| s.at(x, y).iter().zip(c).all(|(a, b)| a.abs_diff(b) <= TEXT);
        let over = xs.clone().find(|&x| !near(TRUSTED, x, mid));
        assert!(over.is_none(), "{}: the border's bottom drawn over at column {over:?}", what(1));
        let under = (s.h - p.px(INSET) + 1..s.h).find(|&y| xs.clone().any(|x| !near(GROUND, x, y)));
        assert!(under.is_none(), "{}: drawn under the border at row {under:?}", what(1));
    }
}

// A PIN of sixteen digits, all typed: twelve dots, each whole inside the
// border, along the row through their middle.
#[test]
fn a_long_pin_shows_at_most_12_dots() {
    let mut long = auth(&["Hg"]);
    long["overlay"]["pin"] = json!([16, 16]);
    for p in &PANELS {
        let s = &draw(&format!("dots-{}", p.name), p, &[long.clone()])[0];
        let (_, title, _, _) = s.title(p);
        let bands = s.bands(TRUSTED, &p.inside(), title + 1);
        let &(top, bottom, _, _) = bands.first().unwrap_or_else(|| panic!("{}: no dots", p.name));
        let mid = (top + bottom) / 2;
        let dots = s.runs(TRUSTED, &p.inside(), mid..=mid);
        assert_eq!(dots.len(), 12, "{}: {} dots inside the border, not 12: {dots:?}", p.name, dots.len());
        let tall = bottom - top + 1;
        for (k, &(x0, x1)) in dots.iter().enumerate() {
            assert!((x1 - x0 + 1).abs_diff(tall) <= 2, "{}: dot {k} {} pixels wide, {tall} tall", p.name, x1 - x0 + 1);
        }
        let (left, right) = (dots[0].0, dots[11].1);
        assert!(left > *p.inside().start() && right < *p.inside().end(), "{}: the dots at columns {left}..{right}, the border's inside {:?}", p.name, p.inside());
    }
}

/// The Shell's note when the anti-theft lock is still on, wider than any
/// panel at the small size.
const NOTE: &str = "Still locked to l***t@kario.test: send a code there, or remove the phone on the account's page";

// A note too long for the width stays on its line, ends before the
// border, and its last three glyphs are an ellipsis: dots alike, on one
// row, as far apart.
#[test]
fn a_long_note_ends_in_an_ellipsis() {
    let mut f = auth(&["Hg"]);
    f["overlay"]["note"] = json!(NOTE);
    f["overlay"]["note_bad"] = json!(true);
    for p in &PANELS {
        let s = &draw(&format!("note-{}", p.name), p, &[f.clone()])[0];
        let (_, title, _, _) = s.title(p);
        let bands = s.bands(DANGER, &p.inside(), title + 1);
        assert_eq!(bands.len(), 1, "{}: the note on {} lines: {bands:?}", p.name, bands.len());
        let (top, bottom, _, right) = bands[0];
        assert!(right + p.px(4.0) < *p.inside().end(), "{}: the note runs to column {right}, the border's inside ends at {}", p.name, p.inside().end());
        let glyphs = s.runs(DANGER, &p.inside(), top..=bottom);
        let dots: Vec<(usize, usize, usize, usize)> = glyphs[glyphs.len().saturating_sub(3)..]
            .iter()
            .map(|&(x0, x1)| {
                let rows: Vec<usize> = (top..=bottom).filter(|&y| (x0..=x1).any(|x| s.glyph(DANGER, x, y))).collect();
                (x0, x1, rows[0], rows[rows.len() - 1])
            })
            .collect();
        let most = p.px(0.3 * SMALL_SIZE);
        for &(x0, x1, y0, y1) in &dots {
            assert!(x1 - x0 < most && y1 - y0 < most, "{}: the note ends in glyphs at {dots:?}, not dots under {most} pixels", p.name);
        }
        let (d0, d1, d2) = (dots[0], dots[1], dots[2]);
        assert!(d0.2.max(d1.2).max(d2.2) <= d0.3.min(d1.3).min(d2.3), "{}: the last dots not on one row: {dots:?}", p.name);
        assert!((d1.0 - d0.0).abs_diff(d2.0 - d1.0) <= 1, "{}: the last dots not as far apart: {dots:?}", p.name);
    }
}

// The SIM card's and the anti-theft lock's screens as the Shell sends them
// (their lines as in its text snapshots 47-sim-pin and 99-anti-theft, the
// footer its frame's own, and the SIM card's once the PIN is blocked, a
// line more), each line of the footer, the dim lines under the note (a
// line of it wrapped is more than one), drawn whole: none cut by the
// border at the bottom or the side. Every screen on every panel is
// checked before the test fails.
#[test]
fn the_shells_auth_screens_keep_their_footer_whole() {
    let screens: serde_json::Map<String, Value> = serde_json::from_str(include_str!("testdata/auth.json")).unwrap();
    let frames: Vec<Value> = screens.values().map(|o| framed(o.clone())).collect();
    let mut wrong = Vec::new();
    for p in &PANELS {
        let snaps = draw(&format!("footer-{}", p.name), p, &frames);
        for ((name, o), s) in screens.iter().zip(&snaps) {
            let what = format!("{}, {name}", p.name);
            let (_, title, _, _) = s.title(p);
            let note = s.bands(DANGER, &p.inside(), title + 1);
            let &(_, under, _, _) = note.first().unwrap_or_else(|| panic!("{what}: no note"));
            let lines = s.bands(DIM, &p.inside(), under + 1);
            let n = o["footer"].as_array().unwrap().len();
            if lines.len() < n {
                wrong.push(format!("{what}: {} lines of the footer drawn, fewer than {n}: {lines:?}", lines.len()));
            }
            for (k, &(top, bottom, _, right)) in lines.iter().enumerate() {
                if bottom + p.px(2.0) >= s.h - p.px(BORDER) {
                    wrong.push(format!("{what}: footer line {k} cut by the border at row {bottom}"));
                }
                if bottom - top + 1 < p.px(0.6 * SMALL_SIZE) {
                    wrong.push(format!("{what}: footer line {k} {} rows tall", bottom - top + 1));
                }
                if right + p.px(2.0) >= *p.inside().end() {
                    wrong.push(format!("{what}: footer line {k} runs to column {right}"));
                }
            }
        }
    }
    assert!(wrong.is_empty(), "{}", wrong.join("\n"));
}

// The system security check (a payment's) as the Shell sends it in each
// of its languages: the promise ending its footer ("what is signed is what
// is shown above") is drawn to its last character on every panel, which
// one line ended in an ellipsis on the 240 wide ones cut in half. With
// that character changed the overlay differs first in the footer's last
// line, under the PIN's dots and above the border. Every language on
// every panel is checked before the test fails.
#[test]
fn the_security_checks_promise_is_drawn_to_its_end() {
    let screens: serde_json::Map<String, Value> = serde_json::from_str(include_str!("testdata/promise.json")).unwrap();
    let mut frames = Vec::new();
    for o in screens.values() {
        let mut changed = o.clone();
        let promise = o["footer"][1].as_str().unwrap();
        let end = if promise.ends_with('.') { '!' } else { '\u{ff01}' };
        changed["footer"][1] = json!(format!("{}{end}", &promise[..promise.len() - promise.chars().last().unwrap().len_utf8()]));
        frames.extend([framed(o.clone()), framed(changed)]);
    }
    let mut wrong = Vec::new();
    for p in &PANELS {
        let snaps = draw(&format!("promise-{}", p.name), p, &frames);
        for (lang, s) in screens.keys().zip(snaps.chunks(2)) {
            let what = format!("{}, {lang}", p.name);
            let (_, title, _, _) = s[0].title(p);
            let Some(&(_, under, _, _)) = s[0].bands(TRUSTED, &p.inside(), title + 1).first() else {
                wrong.push(format!("{what}: no dots"));
                continue;
            };
            let last = |k: usize| s[k].bands(DIM, &p.inside(), under + 1).last().copied();
            let (Some(a), Some(b)) = (last(0), last(1)) else {
                wrong.push(format!("{what}: no footer under the dots"));
                continue;
            };
            let (top, bottom) = (a.0.min(b.0), a.1.max(b.1));
            if bottom + p.px(2.0) >= s[0].h - p.px(BORDER) {
                wrong.push(format!("{what}: the footer cut by the border at row {bottom}"));
            }
            match s[0].differs(&s[1]) {
                None => wrong.push(format!("{what}: the promise's last character not drawn")),
                Some(y) if !(top..=bottom).contains(&y) => wrong.push(format!("{what}: its last character changed, row {y} differs first, not one of the footer's last line {top}..{bottom}")),
                Some(_) => {}
            }
        }
    }
    assert!(wrong.is_empty(), "{}", wrong.join("\n"));
}
