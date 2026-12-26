// phone-gui keeps the highlighted candidate on the bar as phone-paint
// does (23-renderer-protocol.md §4, FrameIMERow): where it would not fit
// after those before it, the bar starts at a later one, ‹ before them, so
// its highlight is drawn wholly on the bar: run headless on rows of five
// long words, each highlighted in turn. The bar ran off the screen's
// edge, the highlight with it.

use std::io::{BufRead, BufReader, Write};
use std::process::{Command, Stdio};

use serde_json::{Value, json};

// The dark theme's highlighted candidate in phone.slint, and how far a
// pixel of the fill may be from it.
const MENU_SEL: [u8; 3] = [66, 98, 160];
const FILL: u8 = 2;

// phone.slint's ImeRowView: its padding at either end, and its height
// and the soft keys' bar's under it. Logical pixels.
const PAD: f32 = 6.0;
const ROW: f32 = 24.0;

struct Panel {
    name: &'static str,
    w: u32,
    h: u32,
    scale: f32,
}

// The 2.8-inch bar phone's and the small screen's: 240 logical pixels.
const PANELS: [Panel; 2] = [Panel { name: "bar-t9", w: 480, h: 640, scale: 2.0 }, Panel { name: "small", w: 240, h: 320, scale: 1.0 }];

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
    fn near(&self, x: usize, y: usize, c: [u8; 3], by: u8) -> bool {
        let i = (y * self.w + x) * 3;
        self.rgb[i..i + 3].iter().zip(c).all(|(a, b)| a.abs_diff(b) <= by)
    }
}

/// phone-gui headless on panel sent msgs, each snapped after it.
fn draw(name: &str, panel: &Panel, msgs: &[Value]) -> Vec<Snap> {
    let dir = std::env::temp_dir().join(format!("phone-gui-imerow-{}-{name}", std::process::id()));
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

/// A message being written with candidate words, numbered, sel highlighted.
fn composing(words: &[&str], sel: usize) -> Value {
    json!({"t": "frame", "screen": "com.example.chat/chat", "title": "Message",
        "body": [{"kind": "input", "id": "m", "placeholder": "Message", "focused": true}],
        "focus": 0, "soft": ["Options", "Pick", "Back"],
        "ime": [{"items": words, "sel": sel, "active": true, "numbered": true}],
        "status": {"time": "10:00", "net": "4G", "battery": 80}})
}

#[test]
fn the_highlighted_candidate_is_drawn_on_the_bar() {
    // Long English words, and five of four characters (bank of China, the
    // Chinese people, the Chinese nation, People's Daily, Peking
    // University).
    let rows: [[&str; 5]; 2] = [
        ["international", "interesting", "internet", "interview", "interface"],
        ["\u{4e2d}\u{56fd}\u{94f6}\u{884c}", "\u{4e2d}\u{56fd}\u{4eba}\u{6c11}", "\u{4e2d}\u{534e}\u{6c11}\u{65cf}", "\u{4eba}\u{6c11}\u{65e5}\u{62a5}", "\u{5317}\u{4eac}\u{5927}\u{5b66}"],
    ];
    for p in &PANELS {
        for (k, words) in rows.iter().enumerate() {
            let msgs: Vec<Value> = (0..words.len()).map(|sel| composing(words, sel)).collect();
            for (sel, s) in draw(&format!("{}-{k}", p.name), p, &msgs).iter().enumerate() {
                let band = s.h - p.px(2.0 * ROW)..s.h - p.px(ROW);
                let lit: Vec<usize> = (0..s.w).filter(|&x| band.clone().any(|y| s.near(x, y, MENU_SEL, FILL))).collect();
                let (Some(&l), Some(&r)) = (lit.first(), lit.last()) else { panic!("{}, {}, sel {sel}: no highlight on the bar", p.name, words[0]) };
                assert!(l + 1 >= p.px(PAD) && r < s.w - p.px(PAD), "{}, {}, sel {sel}: the highlight from {l} to {r} of {} is not wholly on the bar", p.name, words[0], s.w);
            }
        }
    }
}
