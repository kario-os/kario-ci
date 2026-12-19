// phone-gui draws the storage mark (the frame's status.storage,
// 23-renderer-protocol.md §4) as phone-paint does: a memory card on the
// status bar's right, left of the location pin, an exclamation mark cut
// out of it, in the warning colour while the storage runs low and the
// danger colour once it is full; a value it does not know draws nothing.
// Run headless.

use std::io::{BufRead, BufReader, Write};
use std::process::{Command, Stdio};

use serde_json::{Value, json};

// The dark theme's in phone.slint: the status bar, the accent (the
// location pin), warning and danger.
const STATUS: [u8; 3] = [8, 8, 12];
const ACCENT: [u8; 3] = [95, 170, 255];
const WARN: [u8; 3] = [240, 175, 70];
const DANGER: [u8; 3] = [240, 95, 95];
// How far a filled pixel may be from its colour.
const FILL: u8 = 2;

// phone.slint's StatusBar and its storage card. Logical pixels.
const BAR_H: f32 = 18.0;
const CARD_W: f32 = 8.0;
const CARD_H: f32 = 10.5;

struct Panel {
    name: &'static str,
    w: u32,
    h: u32,
    scale: f32,
}

// The 2.8-inch bar phone's and the 6T's.
const PANELS: [Panel; 2] = [
    Panel { name: "bar-t9", w: 480, h: 640, scale: 2.0 },
    Panel { name: "6t", w: 1080, h: 2340, scale: 4.5 },
];

impl Panel {
    fn px(&self, v: f32) -> usize {
        (v * self.scale).round() as usize
    }
}

struct Snap {
    w: usize,
    h: usize,
    rgb: Vec<u8>,
}

impl Snap {
    fn at(&self, x: usize, y: usize) -> [u8; 3] {
        let i = (y * self.w + x) * 3;
        [self.rgb[i], self.rgb[i + 1], self.rgb[i + 2]]
    }

    fn near(&self, x: usize, y: usize, c: [u8; 3], by: u8) -> bool {
        self.at(x, y).iter().zip(c).all(|(a, b)| a.abs_diff(b) <= by)
    }
}

/// The smallest box (left, top, right, bottom, inclusive) holding every
/// pixel that differs between a and b; none if none does.
fn differ(a: &Snap, b: &Snap) -> Option<(usize, usize, usize, usize)> {
    let mut boxed: Option<(usize, usize, usize, usize)> = None;
    for y in 0..a.h {
        for x in 0..a.w {
            if a.at(x, y) != b.at(x, y) {
                let (x0, y0, x1, y1) = boxed.unwrap_or((x, y, x, y));
                boxed = Some((x0.min(x), y0.min(y), x1.max(x), y1.max(y)));
            }
        }
    }
    boxed
}

/// phone-gui headless on panel sent msgs, each snapped after it.
fn draw(name: &str, panel: &Panel, msgs: &[Value]) -> Vec<Snap> {
    let dir = std::env::temp_dir().join(format!("phone-gui-storagemark-{}-{name}", std::process::id()));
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
    let mut snapped = 0;
    while snapped < msgs.len() {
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
    snaps
}

/// An empty page under a status bar with storage, and the location pin.
fn page(storage: &str, location: bool) -> Value {
    json!({"t": "frame", "screen": "com.phone.notes/main", "title": "Notes", "body": [],
        "focus": 0, "soft": ["", "", ""],
        "status": {"time": "10:00", "net": "4G", "signal": 3, "battery": 80, "storage": storage, "location": location}})
}

#[test]
fn the_storage_mark_is_a_card_in_its_colour() {
    for p in &PANELS {
        let msgs = [page("", false), page("low", false), page("full", false), page("huge", false), page("", true), page("full", true)];
        let s = draw(&format!("storage-{}", p.name), p, &msgs);
        assert!(differ(&s[0], &s[3]).is_none(), "{}: a storage value it does not know drew something", p.name);
        for (k, what, tone) in [(1, "low", WARN), (2, "full", DANGER)] {
            let what = format!("{}, {what}", p.name);
            let (x0, y0, x1, y1) = differ(&s[0], &s[k]).unwrap_or_else(|| panic!("{what}: no mark"));
            let (w, h) = ((x1 - x0 + 1) as f32 / p.scale, (y1 - y0 + 1) as f32 / p.scale);
            assert!((w - CARD_W).abs() <= 1.0 && (h - CARD_H).abs() <= 1.0, "{what}: what changed is {w}×{h}, not the card");
            assert!(y1 < p.px(BAR_H) && x0 > s[k].w / 2, "{what}: the card at ({x0}, {y0})–({x1}, {y1}), not on the status bar's right");
            // The card's left part is its colour; the exclamation mark's
            // stroke down its middle is the bar's.
            let (side, mid, y) = (x0 + p.px(1.5), (x0 + x1) / 2, y0 + p.px(4.5));
            assert!(s[k].near(side, y, tone, FILL), "{what}: {:?} on the card, not {tone:?}", s[k].at(side, y));
            assert!(s[k].near(mid, y, STATUS, FILL), "{what}: {:?} where the exclamation mark is cut, not the bar's {STATUS:?}", s[k].at(mid, y));
        }

        // With the location in use, the pin stays right of the card.
        let what = format!("{}, full, location", p.name);
        let (_, _, x1, _) = differ(&s[4], &s[5]).unwrap_or_else(|| panic!("{what}: no mark"));
        let pin = (0..p.px(BAR_H)).any(|y| (x1 + 1..(x1 + p.px(16.0)).min(s[5].w)).any(|x| s[5].near(x, y, ACCENT, FILL)));
        assert!(pin, "{what}: no location pin right of the card");
    }
}
