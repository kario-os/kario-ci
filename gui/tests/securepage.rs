// phone-gui masks a secure page (the frame's `secure`,
// 23-renderer-protocol.md §5) in its snapshots as phone-paint does: the
// status bar as it is, one secure mask under it whatever the page, its
// menu or its toast hold; a frame without the member, or with it false,
// is drawn as before: run headless on frames as the Shell sends them.

use std::io::{BufRead, BufReader, Write};
use std::process::{Command, Stdio};

use serde_json::{Value, json};

struct Panel {
    w: u32,
    h: u32,
    scale: f32,
}

const PANELS: [Panel; 2] = [Panel { w: 240, h: 320, scale: 1.0 }, Panel { w: 480, h: 960, scale: 2.0 }];

/// The status bar's height in logical pixels (phone.slint's StatusBar).
const STATUS_H: f32 = 18.0;

/// phone-gui headless on panel sent frame, snapped: the snapshot's RGB.
fn snap(name: &str, panel: &Panel, frame: &Value) -> Vec<u8> {
    let dir = std::env::temp_dir().join(format!("phone-gui-securepage-{}-{name}", std::process::id()));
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
    let device = json!({"id": "test", "keypad": "t9", "width": panel.w, "height": panel.h, "scale": panel.scale});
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
    assert_eq!((info.width, info.height), (panel.w, panel.h), "{name}: the snapshot's size");
    rgb.truncate(info.buffer_size());
    let _ = std::fs::remove_dir_all(&dir);
    rgb
}

/// A bills page; secure None leaves the member out (an older Shell).
fn page(title: &str, line: &str, secure: Option<bool>, menu: bool) -> Value {
    let mut f = json!({"t": "frame", "screen": "a/bills", "title": title, "focus": 1, "soft": ["Options", "Open", "Back"], "toast": "Copied",
        "status": {"time": "10:00", "net": "4G", "signal": 3, "battery": 80},
        "body": [{"kind": "text", "text": line}, {"kind": "item", "title": "Morning Coffee", "trailing": "-30.00", "focused": true}]});
    if let Some(s) = secure {
        f["secure"] = s.into();
    }
    if menu {
        f["overlay"] = json!({"kind": "menu", "title": "Options", "phase": -1, "choice": -1, "items": [{"text": "Show the card number", "sel": true}]});
    }
    f
}

#[test]
fn a_secure_page_shows_only_its_status_bar_in_snapshots() {
    for p in &PANELS {
        let what = format!("{}x{}", p.w, p.h);
        let bar = (STATUS_H * p.scale).round() as usize * p.w as usize * 3;
        let plain = snap(&format!("plain-{what}"), p, &page("Bills", "December", None, false));
        let off = snap(&format!("off-{what}"), p, &page("Bills", "December", Some(false), false));
        assert!(plain == off, "{what}: secure: false changed the snapshot");
        let a = snap(&format!("a-{what}"), p, &page("Bills", "December", Some(true), false));
        let b = snap(&format!("b-{what}"), p, &page("Card 6222 0000 1234", "Balance 9,999.00", Some(true), true));
        assert!(a[..bar] == plain[..bar], "{what}: the status bar changed");
        assert!(a[bar..] != plain[bar..], "{what}: the page shows in the snapshot");
        assert!(a[bar..] == b[bar..], "{what}: what the page holds shows under the mask");
    }
}
