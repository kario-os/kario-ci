// phone-gui draws a list item's switch (its `switch`, feature "switch",
// 23-renderer-protocol.md §4) as phone-paint does (26-design-system.md
// §4): a pill at the row's end, its knob at the right on the accent when
// on, at the left in dim text on a rule when off, the row's trailing text
// left of it: run headless on the frames the Shell's Settings send.

use std::io::{BufRead, BufReader, Write};
use std::process::{Command, Stdio};

use serde_json::{Value, json};

// The dark theme's in phone.slint: the page, dim text, the accent, rules.
const BG: [u8; 3] = [18, 18, 24];
const DIM: [u8; 3] = [130, 132, 145];
const ACCENT: [u8; 3] = [95, 170, 255];
const RULE: [u8; 3] = [48, 54, 74];
// How far a pixel may be from its colour: a glyph's, or a fill's.
const TEXT: u8 = 6;
const FILL: u8 = 2;

// phone.slint's Switch, and ItemView's padding after it. Logical pixels.
const SWITCH_W: f32 = 26.0;
const SWITCH_H: f32 = 16.0;
const KNOB_R: f32 = 6.0;
const PAD_END: f32 = 8.0;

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

/// phone-gui headless on panel sent msgs, each snapped after it: what it
/// declared ready with, and the snapshots.
fn draw(name: &str, panel: &Panel, msgs: &[Value]) -> (Value, Vec<Snap>) {
    let dir = std::env::temp_dir().join(format!("phone-gui-switch-{}-{name}", std::process::id()));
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

/// Settings' wireless page as the Shell sends it to a renderer with
/// "switch": Wi-Fi on and focused, Bluetooth on or off with its own
/// trailing text, airplane mode off, and a row that is no switch.
fn wireless(bt: bool) -> Value {
    json!({"t": "frame", "screen": "com.phone.settings/wireless", "title": "Wireless",
        "body": [
            {"kind": "item", "id": "wifi", "title": "Wi-Fi", "subtitle": "Home", "switch": true, "focused": true},
            {"kind": "item", "id": "bt", "title": "Bluetooth", "trailing": "2 devices", "switch": bt},
            {"kind": "item", "id": "air", "title": "Airplane mode", "switch": false},
            {"kind": "item", "id": "anim", "title": "Animations", "trailing": "Reduced"}],
        "focus": 0, "soft": ["Options", "OK", "Back"],
        "status": {"time": "10:00", "net": "4G", "battery": 80}})
}

#[test]
fn the_renderer_declares_switch() {
    let (ready, _) = draw("ready", &PANELS[0], &[wireless(true)]);
    let features = ready["features"].as_array().expect("no features");
    assert!(features.iter().any(|f| f == "switch"), "features {features:?}");
}

#[test]
fn a_switch_is_drawn_at_the_rows_end() {
    for p in &PANELS {
        let (_, s) = draw(&format!("wireless-{}", p.name), p, &[wireless(false), wireless(true)]);
        let (x0, y0, x1, y1) = differ(&s[0], &s[1]).unwrap_or_else(|| panic!("{}: turning Bluetooth on changed nothing", p.name));
        let (w, h) = ((x1 - x0 + 1) as f32 / p.scale, (y1 - y0 + 1) as f32 / p.scale);
        assert!((w - SWITCH_W).abs() <= 1.0 && (h - SWITCH_H).abs() <= 1.0, "{}: what changed is {w}×{h}, not the switch", p.name);
        let end = (s[0].w - 1 - x1) as f32 / p.scale;
        assert!((end - PAD_END).abs() <= 1.0, "{}: the switch {end} from the row's end", p.name);

        // The knob's middle at either end, and the track's at the other.
        let cy = (y0 + y1) / 2;
        let (left, right) = (x0 + p.px(SWITCH_H / 2.0), x1 - p.px(SWITCH_H / 2.0));
        for (k, (at_left, at_right)) in [(DIM, RULE), (ACCENT, BG)].into_iter().enumerate() {
            let what = format!("{}, Bluetooth {}", p.name, if k == 0 { "off" } else { "on" });
            assert!(s[k].near(left, cy, at_left, FILL), "{what}: {:?} at the left, not {at_left:?}", s[k].at(left, cy));
            assert!(s[k].near(right, cy, at_right, FILL), "{what}: {:?} at the right, not {at_right:?}", s[k].at(right, cy));
        }
        let off_knob = (left - p.px(KNOB_R - 1.0)..=left + p.px(KNOB_R - 1.0)).all(|x| s[0].near(x, cy, DIM, FILL));
        assert!(off_knob, "{}: the knob off is not a dim disc across", p.name);

        // The row's own trailing text stands left of the switch.
        let xs = x0.saturating_sub(p.px(90.0))..x0.saturating_sub(p.px(4.0));
        let trailing = (y0..=y1).any(|y| xs.clone().any(|x| s[0].near(x, y, DIM, TEXT)));
        assert!(trailing, "{}: no trailing text left of the switch", p.name);
    }
}
