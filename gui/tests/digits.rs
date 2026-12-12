// phone-gui draws an overlay's code to type on another device (its
// `digits`, feature "digits", 23-renderer-protocol.md §4: the passkey the
// phone gives a Bluetooth keyboard) as phone-paint does: a character a
// cell, the cells centred across, as large as the width allows up to half
// again the headline's size, a bar under each; the first pin[0], typed
// there, dim over a bar in `ok`, the others over one in the theme's rule;
// the PIN's dots not drawn as well. Where the screen is short the
// characters are as large as the room above the footer allows, the footer
// whole, never smaller than the text: run headless on the frames the
// Shell's pairing screen sends.

use std::io::{BufRead, BufReader, Write};
use std::process::{Command, Stdio};

use serde_json::{Value, json};

// The dark theme's in phone.slint: text, dim text, ok, rules, and the
// trusted surfaces' gold.
const FG: [u8; 3] = [222, 222, 228];
const DIM: [u8; 3] = [130, 132, 145];
const OK: [u8; 3] = [100, 205, 125];
const RULE: [u8; 3] = [48, 54, 74];
const TRUSTED: [u8; 3] = [232, 192, 80];
// The trusted surfaces' ground, which the overlay is.
const GROUND: [u8; 3] = [26, 22, 12];
// How far a glyph's pixels may be from its colour.
const TEXT: u8 = 6;

// phone.slint's AuthOverlay: its padding (no spacing between its parts),
// below the status bar, and its border's inset and width; Theme.text,
// Theme.small and Theme.headline. Logical pixels.
const PAD: f32 = 14.0;
const STATUS: f32 = 18.0;
const BORDER: f32 = 5.0;
const TEXT_SIZE: f32 = 14.0;
const SMALL_SIZE: f32 = 12.0;
const HEADLINE: f32 = 24.0;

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
    /// The cell of each of n characters and the most their size is,
    /// logical: as phone-paint's digit_cells, in the overlay less its
    /// padding, the text's size at least.
    fn cells(&self, n: usize) -> (f32, f32) {
        let room = self.w as f32 / self.scale - 2.0 * PAD;
        let cell = (room / n as f32).min(HEADLINE * 1.5 / 0.9);
        (cell, (cell * 0.9).clamp(TEXT_SIZE, HEADLINE * 1.5))
    }

    fn px(&self, v: f32) -> usize {
        (v * self.scale).round() as usize
    }
}

struct Snap {
    w: usize,
    h: usize,
    rgb: Vec<u8>,
}

/// A bar under a character: its first and last column and its colour.
type Bar = (usize, usize, [u8; 3]);

impl Snap {
    fn at(&self, x: usize, y: usize) -> [u8; 3] {
        let i = (y * self.w + x) * 3;
        [self.rgb[i], self.rgb[i + 1], self.rgb[i + 2]]
    }

    /// The bars under the characters, left to right, each a run of `ok` or
    /// the rule along the row that has the most of them; and that row.
    fn bars(&self) -> (usize, Vec<Bar>) {
        let is_bar = |c: [u8; 3]| c == OK || c == RULE;
        let y = (0..self.h).max_by_key(|&y| (0..self.w).filter(|&x| is_bar(self.at(x, y))).count()).unwrap();
        let mut runs = Vec::new();
        let mut x = 0;
        while x < self.w {
            let c = self.at(x, y);
            if !is_bar(c) {
                x += 1;
                continue;
            }
            let x0 = x;
            while x < self.w && self.at(x, y) == c {
                x += 1;
            }
            runs.push((x0, x - 1, c));
        }
        (y, runs)
    }

    /// Whether row y has, in columns xs, a pixel within TEXT of c.
    fn inked(&self, c: [u8; 3], xs: &std::ops::RangeInclusive<usize>, y: usize) -> bool {
        xs.clone().any(|x| self.at(x, y).iter().zip(c).all(|(a, b)| a.abs_diff(b) <= TEXT))
    }

    /// Whether row y has, in columns xs, a pixel of a glyph in c over the
    /// ground: c and the ground mixed, at least half of it c.
    fn covered(&self, c: [u8; 3], xs: &std::ops::RangeInclusive<usize>, y: usize) -> bool {
        let (g, c) = (GROUND.map(f32::from), c.map(f32::from));
        let k = (0..3).max_by(|&a, &b| (c[a] - g[a]).abs().total_cmp(&(c[b] - g[b]).abs())).unwrap();
        xs.clone().any(|x| {
            let p = self.at(x, y).map(f32::from);
            let t = (p[k] - g[k]) / (c[k] - g[k]);
            (0.5..=1.05).contains(&t) && (0..3).all(|j| (p[j] - g[j] - t * (c[j] - g[j])).abs() <= 8.0)
        })
    }

    /// The glyph in colour c in columns xs nearest above row y, at most up
    /// rows: the rows (top, bottom, inclusive) of its pixels that run
    /// unbroken; none if there are none.
    fn ink_above(&self, c: [u8; 3], xs: &std::ops::RangeInclusive<usize>, y: usize, up: usize) -> Option<(usize, usize)> {
        let mut rows = (y.saturating_sub(up)..y).rev().skip_while(|&r| !self.covered(c, xs, r));
        let bottom = rows.next()?;
        let top = rows.take_while(|&r| self.covered(c, xs, r)).last().unwrap_or(bottom);
        Some((top, bottom))
    }

    /// The first row with pixels within TEXT of c inside the overlay's
    /// border, from row y down; none if there is none.
    fn ink_below(&self, p: &Panel, c: [u8; 3], y: usize) -> Option<usize> {
        let xs = p.px(BORDER + 1.0)..=self.w - p.px(BORDER + 1.0);
        (y..self.h - p.px(BORDER + 1.0)).find(|&r| self.inked(c, &xs, r))
    }

    /// The pixels of colour c inside the overlay's border, below row y.
    fn count_below(&self, p: &Panel, c: [u8; 3], y: usize) -> usize {
        let (x0, x1, y1) = (p.px(BORDER + 1.0), self.w - p.px(BORDER + 1.0), self.h - p.px(BORDER + 1.0));
        (y..y1).flat_map(|y| (x0..x1).map(move |x| (x, y))).filter(|&(x, y)| self.at(x, y) == c).count()
    }
}

/// phone-gui headless on panel sent msgs, each snapped after it: what it
/// declared ready with, and the snapshots.
fn draw(name: &str, panel: &Panel, msgs: &[Value]) -> (Value, Vec<Snap>) {
    let dir = std::env::temp_dir().join(format!("phone-gui-digits-{}-{name}", std::process::id()));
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
    for (i, m) in msgs.iter().enumerate() {
        writeln!(to, "{m}").unwrap();
        writeln!(to, "{}", json!({"t": "snap", "name": format!("{name}-{i}")})).unwrap();
    }
    to.flush().unwrap();
    let (mut ready, mut snapped) = (Value::Null, 0);
    while snapped < msgs.len() {
        let line = from.next().expect("phone-gui ended before the snapshots").unwrap();
        let m: Value = serde_json::from_str(&line).unwrap();
        match m["t"].as_str() {
            Some("ready") => ready = m,
            Some("snapped") => {
                assert_eq!(m["err"], "", "{name}: snapshot {snapped}");
                snapped += 1;
            }
            _ => {}
        }
    }
    writeln!(to, r#"{{"t": "quit"}}"#).unwrap();
    drop(to);
    gui.wait().unwrap();
    let snaps = (0..msgs.len())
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
    (ready, snaps)
}

/// The Shell's pairing screen over the page it pairs from, the code to
/// type on the keyboard in digits, how many of them are typed in pin.
fn pairing(code: &str, pin: [i32; 2]) -> Value {
    json!({"t": "frame", "screen": "com.phone.settings/btpair", "title": "Pair new device",
        "body": [{"kind": "item", "title": "Kario keyboard", "focused": true}], "focus": 0, "soft": ["", "", "Back"],
        "status": {"time": "10:00", "net": "4G", "battery": 80},
        "overlay": {"kind": "auth", "title": "Bluetooth pairing", "phase": -1, "choice": 0, "pin": pin, "digits": code,
            "lines": ["“Kario keyboard” pairs with a code typed on it.", "Type this code on its keys, then press Enter:"],
            "footer": ["Back cancels the pairing", "This screen closes by itself once the pairing ends."]}})
}

/// Checks the code drawn in s: a bar under each character, the cells
/// centred across, the first typed marked, dim; each character no larger
/// than phone-paint's rule makes it and no smaller than the text, that
/// large unless the footer comes right under the bars; no PIN dots under
/// them, the footer whole above the border.
fn check_code(what: &str, p: &Panel, s: &Snap, code: &str, typed: usize) {
    let n = code.chars().count();
    let (cell, most) = p.cells(n);
    let (y, bars) = s.bars();
    assert_eq!(bars.len(), n, "{what}: {} bars under the characters, not {n}: {bars:?}", bars.len());
    let inset = p.px(3.0);
    let mut tallest = 0.0f32;
    for (i, &(x0, x1, c)) in bars.iter().enumerate() {
        let want = if i < typed { OK } else { RULE };
        assert_eq!(c, want, "{what}: the bar under character {i} ({typed} typed)");
        let left = (x0 - bars[0].0) as f32;
        assert!((left - i as f32 * cell * p.scale).abs() <= 1.5, "{what}: bar {i} {left} pixels from the first, not {}", i as f32 * cell * p.scale);
        let width = (x1 - x0 + 1) as f32;
        assert!((width - (cell - 6.0) * p.scale).abs() <= 1.5, "{what}: bar {i} {width} pixels wide in a cell of {}", cell * p.scale);
        // The character over it, in its own colour only.
        let (ink, other) = if i < typed { (DIM, FG) } else { (FG, DIM) };
        let xs = x0 - inset..=x1 + inset;
        let (top, bottom) = s.ink_above(ink, &xs, y, p.px(2.0 * most)).unwrap_or_else(|| panic!("{what}: character {i} not drawn"));
        assert!((top..y).any(|r| s.inked(ink, &xs, r)), "{what}: character {i} not drawn in its colour");
        assert!((top..y).all(|r| !s.inked(other, &xs, r)), "{what}: character {i} drawn in the colour of a {} one", if i < typed { "not typed" } else { "typed" });
        let tall = (bottom - top + 1) as f32;
        assert!(tall >= 0.6 * TEXT_SIZE * p.scale && tall <= most * p.scale, "{what}: character {i} {tall} pixels tall, at most a size of {}", most * p.scale);
        tallest = tallest.max(tall);
    }
    let footer = (s.ink_below(p, DIM, y + p.px(2.0)).unwrap_or(s.h) - y) as f32 / p.scale;
    assert!(tallest >= 0.6 * most * p.scale || footer <= SMALL_SIZE, "{what}: characters {tallest} pixels tall at most a size of {}, the footer {footer} below their bars", most * p.scale);
    let (left, right) = (bars[0].0 - inset, s.w - 1 - (bars[n - 1].1 + inset));
    assert!(left.abs_diff(right) <= 2, "{what}: {left} pixels left of the code, {right} right of it");
    assert_eq!(s.count_below(p, TRUSTED, y), 0, "{what}: PIN dots under the code");
    let cut = s.ink_below(p, DIM, s.h - p.px(PAD - 2.0));
    assert!(cut.is_none(), "{what}: the footer runs into the border at row {cut:?}");
}

#[test]
fn the_renderer_declares_digits() {
    let (ready, _) = draw("ready", &PANELS[0], &[pairing("482913", [0, 0])]);
    let features = ready["features"].as_array().expect("no features");
    assert!(features.iter().any(|f| f == "digits"), "features {features:?}");
}

#[test]
fn a_code_to_type_is_drawn_large_and_marked() {
    for p in &PANELS {
        // The keyboard has not said how far its user got, then two of six
        // typed, then all; then a screen with no code to type and a PIN.
        let msgs = [
            pairing("482913", [0, 0]),
            json!({"t": "patch", "patch": {"overlay": {"pin": [2, 6]}}}),
            json!({"t": "patch", "patch": {"overlay": {"pin": [6, 6]}}}),
            json!({"t": "patch", "patch": {"overlay": {"digits": null}}}),
        ];
        let (_, s) = draw(&format!("passkey-{}", p.name), p, &msgs);
        for (k, typed) in [0, 2, 6].into_iter().enumerate() {
            check_code(&format!("{}, {typed} of 6 typed", p.name), p, &s[k], "482913", typed);
        }
        let what = format!("{}, no code", p.name);
        let (_, bars) = s[3].bars();
        assert!(bars.is_empty(), "{what}: bars drawn {bars:?}");
        let title = p.px(STATUS + PAD + 24.0);
        assert!(s[3].count_below(p, TRUSTED, title) > p.px(14.0).pow(2), "{what}: the PIN's dots not drawn");

        // A PIN of sixteen characters, the longest the Shell shows: cells
        // narrower than the passkey's, still a bar under each.
        let pin = "0123456789012345";
        let (_, s) = draw(&format!("pin-{}", p.name), p, &[pairing(pin, [5, 16])]);
        check_code(&format!("{}, a PIN of 16", p.name), p, &s[0], pin, 5);
    }
}
