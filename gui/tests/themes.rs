// phone-gui draws the themes the Shell sends (the frame's `theme`,
// 23-renderer-protocol.md §4) in their own colours: true black's page is
// black and the terminal's green-black, not the default's dark grey: run
// headless on frames as the Shell sends them.

use std::io::{BufRead, BufReader, Write};
use std::process::{Command, Stdio};

use serde_json::{Value, json};

const W: u32 = 240;
const H: u32 = 320;

/// A theme and its page's background.
const PAGES: [(&str, [u8; 3]); 3] = [("", [18, 18, 24]), ("oled", [0, 0, 0]), ("terminal", [5, 10, 5])];

/// phone-gui headless on a W × H panel sent frame, snapped: the snapshot's RGB.
fn snap(name: &str, frame: &Value) -> Vec<u8> {
    let dir = std::env::temp_dir().join(format!("phone-gui-themes-{}-{name}", std::process::id()));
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
    let device = json!({"id": "test", "keypad": "t9", "width": W, "height": H, "scale": 1.0});
    writeln!(to, "{}", json!({"t": "hello", "proto": "phone.frame/1", "device": device})).unwrap();
    writeln!(to, "{frame}").unwrap();
    writeln!(to, "{}", json!({"t": "snap", "name": name})).unwrap();
    to.flush().unwrap();
    loop {
        let line = from.next().expect("phone-gui ended before the snapshot").unwrap();
        let m: Value = serde_json::from_str(&line).unwrap();
        if m["t"] == "snapped" {
            assert_eq!(m["err"], "", "{name}: the snapshot");
            break;
        }
    }
    writeln!(to, r#"{{"t": "quit"}}"#).unwrap();
    drop(to);
    gui.wait().unwrap();
    let file = dir.join(format!("{name}.png"));
    let mut dec = png::Decoder::new(BufReader::new(std::fs::File::open(&file).unwrap()));
    dec.set_transformations(png::Transformations::normalize_to_color8());
    let mut reader = dec.read_info().unwrap();
    let mut rgb = vec![0; reader.output_buffer_size().unwrap()];
    let info = reader.next_frame(&mut rgb).unwrap();
    assert_eq!(info.color_type, png::ColorType::Rgb);
    assert_eq!((info.width, info.height), (W, H), "{name}: the snapshot's size");
    rgb.truncate(info.buffer_size());
    let _ = std::fs::remove_dir_all(&dir);
    rgb
}

/// A page with nothing in its body, in theme.
fn page(theme: &str) -> Value {
    json!({"t": "frame", "screen": "a/notes", "title": "Notes", "theme": theme, "soft": ["Options", "", "Back"],
        "status": {"time": "10:00", "net": "4G", "signal": 3, "battery": 80}, "body": []})
}

#[test]
fn a_theme_draws_its_page_in_its_colours() {
    for (theme, bg) in PAGES {
        let rgb = snap(&format!("page-{theme}"), &page(theme));
        let at = ((H / 2 * W + 1) * 3) as usize;
        assert_eq!(&rgb[at..at + 3], &bg[..], "theme {theme:?}: the page's background halfway down its left edge");
    }
}
