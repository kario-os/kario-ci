//! The frame of the renderer protocol (phone.frame/1, 23-renderer-protocol.md §4).
//! Every field is optional on the wire; unknown fields are ignored.

use serde::{Deserialize, Deserializer};

/// Go encodes empty slices as null.
pub(crate) fn nullable<'de, D: Deserializer<'de>, T: Default + Deserialize<'de>>(d: D) -> Result<T, D::Error> {
    Ok(Option::<T>::deserialize(d)?.unwrap_or_default())
}

#[derive(Deserialize, Default, Clone)]
#[serde(default)]
pub struct Device {
    pub id: String,
    pub keypad: String,
    pub width: u32,
    pub height: u32,
    pub scale: f32,
    /// A full keyboard's Fn layer: the character typed with Fn held, by the
    /// key's own character (sku.json, 24-sku-framework.md).
    #[serde(rename = "fn", deserialize_with = "nullable")]
    pub fn_layer: std::collections::HashMap<String, String>,
    /// How a keyboard without a Ctrl key presses it: "fn+sym", Fn then Sym
    /// (Chr), as on the E71; empty: the Ctrl key.
    pub ctrl: String,
    /// A whole phone's own keypad (sku.json's keymap, 24-sku-framework.md
    /// §7.4): the code its kernel reports for a key -> the code to read it
    /// as. Codes not in it are read as they are.
    #[serde(deserialize_with = "nullable")]
    pub keymap: std::collections::HashMap<u16, u16>,
    /// The phone has a keypad of its own (sku.json's factory keypad), not a
    /// USB or Bluetooth keyboard standing in for one (the emulator's, a
    /// whole phone's): a keyboard plugged in or paired beside it is another
    /// keyboard, not the 9-key pad (kms::nine_key_pad).
    pub own_keypad: bool,
    /// The board's GPU path when PHONE_PAINT_GPU is not set (sku.json's
    /// paint_gpu, 42-gpu-rendering.md §3): "compose", "raster", else off.
    pub gpu: String,
    /// The kernel driver of the GPU's render node where the display's
    /// device cannot render (sku.json's gpu_render, node.rs).
    pub gpu_render: String,
    /// The phone has a touchscreen (sku.json's touch, 24-sku-framework.md):
    /// the renderer reads it (touch.rs).
    pub touch: bool,
    /// The input device's name of the phone's sound switch (sku.json's
    /// sound_switch): the renderer reports its position (sound_switch.rs).
    pub sound_switch: String,
    /// The input device's name of a flip's lid switch (sku.json's lid):
    /// the renderer reports whether the lid is shut (lid.rs).
    pub lid: String,
    /// A flip's outer display (sku.json's outer): the renderer draws the
    /// Shell's "outer" frames on it (outer.rs).
    pub outer: Option<Outer>,
}

/// The outer display as the handshake gives it (24-sku-framework.md
/// §9.10.14): its name, its size in pixels and the kernel driver of its
/// DRM device, which tells its card from the inner display's. The rest
/// (kind, color, size in mm) the renderer does not need: it draws in
/// black and white whatever the panel.
#[derive(Deserialize, Default, Clone, Debug, PartialEq)]
#[serde(default)]
pub struct Outer {
    pub display: String,
    pub width: u32,
    pub height: u32,
    pub drm_driver: String,
}

#[derive(Deserialize, Default)]
#[serde(default)]
pub struct Frame {
    pub screen: String,
    pub status: Status,
    pub title: String,
    pub loading: String,
    /// The app has not sent its first page: the outline of one is drawn
    /// under the title instead of `loading`'s words (37-motion.md §3).
    pub skeleton: bool,
    /// The page waits for a service to finish what the user asked: a
    /// spinner turns where its title ends (22-developer-api.md §3.1).
    pub busy: bool,
    /// The page is a secure screen: a snapshot shows nothing of the frame
    /// below the status bar (23-renderer-protocol.md §5).
    pub secure: bool,
    /// The body's one node, a web page showing an element full screen,
    /// fills the whole panel: no status bar, title or soft keys (feature
    /// "fullscreen", 23-renderer-protocol.md §2).
    pub fullscreen: bool,
    #[serde(deserialize_with = "nullable")]
    pub body: Vec<Node>,
    pub focus: i32,
    pub scroll: Scroll,
    pub soft: [String; 3],
    #[serde(deserialize_with = "nullable")]
    pub ime: Vec<ImeRow>,
    /// The keypad drawn on screen of a phone with a touchscreen and no keys
    /// that type (23-renderer-protocol.md §4), above the soft keys.
    pub keypad: Option<Keypad>,
    pub toast: String,
    #[serde(deserialize_with = "nullable")]
    pub banner: Vec<String>,
    pub overlay: Option<Overlay>,
    pub boot: Option<Boot>,
    pub idle: Option<Idle>,
    /// Charger mode's screen, the phone off and charging, in place of
    /// everything else (feature "charger"; 28-battery.md §10).
    pub charger: Option<Charger>,
    /// A test pattern on the whole panel in place of everything else
    /// (factory mode's display and touch checks; feature "pattern").
    pub pattern: Option<Pattern>,
    /// Where content shorter than the body sits: "", "center", "bottom".
    pub layout: String,
    /// Settings › Theme: "" (dark), "light", "retro", "amber", "oled",
    /// "terminal".
    pub theme: String,
    /// Settings › Large text: everything drawn this much bigger, 0 for the normal size.
    pub zoom: f32,
    /// How this frame follows the one before (37-motion.md): a page pushed
    /// or popped, a menu or dialog rising or sinking; `n` tells one from the
    /// next (a patch can keep the member).
    pub transition: Option<Transition>,
    /// A key that moved neither the focus nor the scroll (the end of a
    /// list): which way (37-motion.md §3); `n` tells one from the next.
    pub bump: Option<Bump>,
    /// What this renderer may move under a finger itself (feature "drag",
    /// 23-renderer-protocol.md §4; drag.rs).
    pub drag: Option<Drag>,
    /// Settings › Animations: "" (standard), "reduced" (no transitions),
    /// "off" (nothing moves).
    pub motion: String,
    /// Settings › Accessibility: text in black or white, all text bold,
    /// the colours inverted and corrected ("deuteranomaly",
    /// "protanomaly", "tritanomaly"), the screen zoomed this much around
    /// the focus (0: not).
    pub contrast: bool,
    pub bold: bool,
    pub invert: bool,
    pub daltonize: String,
    pub magnify: f32,
    /// The UI language (zh-Hans, zh-Hant, zh-Hant-HK, en): the forms its
    /// Han characters are drawn in. "" from a Shell that does not say:
    /// PHONE_LANG's.
    pub lang: String,
    /// Settings › Display › Appearance beyond the theme (26-design-system.md
    /// §8, 37-motion.md §4); absent, everything as by default.
    pub appearance: Appearance,
}

/// The frame's `appearance` (23-renderer-protocol.md §4): each member
/// absent or empty is the default look.
#[derive(Deserialize, Default, Clone, Debug, PartialEq)]
#[serde(default)]
pub struct Appearance {
    /// An accent of design::ACCENTS over the theme's.
    pub accent: String,
    /// The icons of grids: "" tiles, "round", "tinted".
    pub icons: String,
    /// The standby clock: "" large digits, "flip", "analog", "minimal".
    pub clock: String,
    /// The standby background without a picture: "" the theme's gradient,
    /// "solid", "animated".
    pub wallpaper: String,
    /// How a page is pushed and popped: "" sliding, "fade", "zoom", "flip".
    pub transition: String,
    /// Motion eased by an underdamped spring, past the end and back
    /// (standard motion only).
    pub spring: bool,
    /// Menus and dialogs over the page blurred, not dimmed.
    pub blur: bool,
    /// The standby background moves less than the page over it as a page
    /// is pushed from or popped to the standby screen.
    pub parallax: bool,
}

#[derive(Deserialize, Default, Clone)]
#[serde(default)]
pub struct Transition {
    pub kind: String,
    pub n: u64,
    /// What the page opened from (push) or goes back to (pop): a body node
    /// of the frame before (push) or of this one (pop), a tile of it if it
    /// is a grid; the page grows out of it and shrinks back into it.
    pub origin: Option<Origin>,
    /// A pop to the standby screen made by the swipe up from the bottom
    /// edge: the page goes the way the finger took it (motion::home_to).
    pub home: bool,
}

#[derive(Deserialize, Default, Clone, Debug, PartialEq)]
#[serde(default)]
pub struct Origin {
    pub node: usize,
    pub tile: Option<usize>,
}

/// The page Back shows (`back`: a frame's members of the page, drawn with
/// this frame's status bar and look), the images beside a body node that
/// ← and → put in its place (`side`), whether the body scrolls under a
/// finger (`scroll`), and the last of this renderer's drags the Shell
/// has gone through with by this frame (`done`, the drag's `n`).
#[derive(Deserialize, Default, Clone)]
#[serde(default)]
pub struct Drag {
    pub back: Option<serde_json::Map<String, serde_json::Value>>,
    pub side: Option<Side>,
    pub scroll: bool,
    pub done: u64,
}

/// Body node `node`'s images beside it: `prev` (←), `next` (→), each an
/// image as a node's.
#[derive(Deserialize, Default, Clone)]
#[serde(default)]
pub struct Side {
    pub node: usize,
    pub prev: Option<serde_json::Value>,
    pub next: Option<serde_json::Value>,
}

#[derive(Deserialize, Default, Clone)]
#[serde(default)]
pub struct Bump {
    pub dx: i32,
    pub dy: i32,
    pub n: u64,
}

#[derive(Deserialize, Default)]
#[serde(default)]
pub struct Status {
    pub time: String,
    pub mid: String,
    pub mid_kind: String,
    pub ime: String,
    pub net: String,
    pub signal: i32,
    /// Calls go over VoLTE: a mark left of the network type, where it fits.
    pub volte: bool,
    pub battery: i32,
    /// On external power: the battery fills up again and again (37-motion.md §3).
    pub charging: bool,
    /// The battery has not answered yet: `battery` says nothing; drawn
    /// without a level (no fill, no percentage), dim.
    pub battery_unknown: bool,
    pub locked: bool,
    pub percent: bool,
    pub location: bool,
    /// An app not in the foreground uses the location: the pin takes the
    /// colour of the other privacy marks.
    pub location_bg: bool,
    pub vpn: bool,
    pub hotspot: bool,
    pub speed: String,
    /// The sound mode when it is not ring: "vibrate", "silent".
    pub sound: String,
    /// The battery saver is on (in force, or waiting on external power):
    /// the battery takes the warning colour.
    pub saver: bool,
    /// The Wi-Fi station: "connected" (`wifi_signal` its bars, 0-4),
    /// "connecting", "no_internet"; empty (or a state not known here),
    /// nothing drawn.
    pub wifi: String,
    pub wifi_signal: i32,
    /// The data partition is "low" or "full": a memory card beside the
    /// location's pin, in the warning or the danger colour, that never
    /// gives way; empty (or a state not known here), nothing drawn.
    pub storage: String,
    /// The torch is lit: a torch beside the storage mark, in the warning
    /// colour, that never gives way.
    pub torch: bool,
}

#[derive(Deserialize, Default)]
#[serde(default)]
pub struct Scroll {
    pub pos: f32,
    pub frac: f32,
    /// A finger dragged the body this far down its content (logical
    /// pixels): it shows so, wherever the focus is.
    pub offset: Option<f32>,
    /// The page was updated, its body dragged or moved by keys: one of its
    /// nodes stays where it showed, in place of `offset`; without one, the
    /// focus is kept in view after.
    pub anchor: Option<Anchor>,
}

/// Body node `node` is drawn `y` below the top of the body's area
/// (logical pixels; negative, above it). With `tile`, the node is a grid
/// and what stays is the row of that tile: `y` is where the grid's top goes
/// as the Shell reckons it from the rows it last heard of.
#[derive(Deserialize, Default, Clone, Copy)]
#[serde(default)]
pub struct Anchor {
    pub node: i64,
    pub y: f32,
    pub tile: Option<i64>,
}

#[derive(Deserialize, Default, Clone)]
#[serde(default)]
pub struct Node {
    /// What the node is in the app (a row's id), the same from frame to
    /// frame: rows inserted, removed and moved are matched by it.
    pub id: String,
    pub kind: String,
    pub style: String,
    pub text: String,
    pub title: String,
    pub subtitle: String,
    pub trailing: String,
    pub badge: String,
    pub icon: String,
    pub icon_image: String,
    /// An item's Wi-Fi signal, drawn as its icon (feature "wifi").
    pub wifi: Option<WifiIcon>,
    /// An item that is a switch, on or off, drawn at its end (feature
    /// "switch").
    pub switch: Option<bool>,
    pub label: String,
    pub placeholder: String,
    pub value: String,
    pub preedit: String,
    /// The caret is this many characters before the end of value.
    pub caret_back: usize,
    /// The characters [from, to) of value are selected.
    #[serde(deserialize_with = "nullable")]
    pub selection: Vec<usize>,
    pub secret: bool,
    pub out: bool,
    pub focused: bool,
    pub image: Option<Image>,
    pub pip: Option<Image>,
    pub waiting: String,
    /// A media node filling the body (a web page).
    pub fill: bool,
    #[serde(deserialize_with = "nullable")]
    pub doc: Vec<Vec<Run>>,
    pub columns: i32,
    #[serde(deserialize_with = "nullable")]
    pub tiles: Vec<Tile>,
    pub sel: i32,
    pub fraction: f32,
    /// An item whose title and subtitle wrap onto more lines rather than
    /// end in "…".
    pub wrap: bool,
}

/// A Wi-Fi network's mark on an item: `bars` (0-4) of the fan lit, a lock
/// on it for a secured network.
#[derive(Deserialize, Default, Clone, PartialEq, Hash)]
#[serde(default)]
pub struct WifiIcon {
    pub bars: i32,
    pub secured: bool,
}

#[derive(Deserialize, Default, Clone)]
#[serde(default)]
pub struct Tile {
    /// What the tile is in the app, the same from frame to frame: an
    /// anchor naming the tile (`Anchor::tile`) keeps its row by it.
    pub id: String,
    pub icon: String,
    pub image: String,
    pub pixels: Option<Image>,
    pub title: String,
    /// A key-like tile's second line, under the title (a calendar day's lunar date).
    pub subtitle: String,
    pub badge: String,
    pub focused: bool,
    /// A photo grid's cell: the picture fills it, no label.
    pub photo: bool,
}

#[derive(Deserialize, Default, Clone)]
#[serde(default)]
pub struct Image {
    pub w: u32,
    pub h: u32,
    pub rgb: String,
    /// Shared memory holding the pixels instead of rgb (feature "shm").
    pub surface: String,
    pub seq: u32,
    /// A web page's frame in the surface's buffer of this number, handed
    /// over on the side channel (feature "handover"); 0: in the surface.
    pub buf: u32,
    pub secure: bool,
    pub pixelated: bool,
    /// A code the system draws ("qr", "bar"): its pixels are the modules,
    /// quiet zones included (`Canvas::code_box`); code_note, and code_text
    /// under it, show instead when one panel pixel a module does not fit.
    pub code: String,
    pub code_note: String,
    pub code_text: String,
    /// A picture not there yet (an app's, still coming), in place of rgb:
    /// a few pixels drawn blurred to fill the w × h the picture will take.
    pub blur: Option<Blur>,
}

/// A thumbnail's pixels: w × h, RGB in base64.
#[derive(Deserialize, Default, Clone)]
#[serde(default)]
pub struct Blur {
    pub w: u32,
    pub h: u32,
    pub rgb: String,
}

#[derive(Deserialize, Default, Clone)]
#[serde(default)]
pub struct Run {
    pub text: String,
    pub col: i32,
    pub width: i32,
    #[serde(rename = "box")]
    pub boxed: bool,
    pub fg: String,
    pub bg: String,
    pub bold: bool,
    pub italic: bool,
    pub under: bool,
}

#[derive(Deserialize, Default)]
#[serde(default)]
pub struct ImeRow {
    #[serde(deserialize_with = "nullable")]
    pub items: Vec<String>,
    pub sel: i32,
    pub active: bool,
    pub numbered: bool,
    pub more: bool,
}

/// The on-screen keypad's rows, top first, each row's keys sharing its
/// width by their shares: what a key presses is the Shell's; a touch on
/// it says its id.
#[derive(Deserialize, Default)]
#[serde(default)]
pub struct Keypad {
    #[serde(deserialize_with = "nullable")]
    pub rows: Vec<Vec<KeypadKey>>,
}

#[derive(Deserialize, Default)]
#[serde(default)]
pub struct KeypadKey {
    pub id: String,
    pub label: String,
    /// The smaller line under the label: a 9-key pad's letters.
    pub sub: String,
    /// "ok": OK's key, drawn in the accent; "fn": a key that edits or
    /// moves (backspace, the arrows), drawn apart from the ones that type;
    /// "on": one of those that is on (Shift), its label in the accent.
    pub style: String,
    /// Its share of the row's width in keys; 0 (absent) is one key.
    pub w: f32,
}

#[derive(Deserialize, Default)]
#[serde(default)]
pub struct Overlay {
    pub kind: String,
    pub title: String,
    #[serde(deserialize_with = "nullable")]
    pub lines: Vec<String>,
    pub warn: String,
    #[serde(deserialize_with = "nullable")]
    pub items: Vec<MenuItem>,
    pub query: Option<String>,
    #[serde(deserialize_with = "nullable")]
    pub choices: Vec<String>,
    pub choice: i32,
    pub pin: [i32; 2],
    /// A code the user types on another device, drawn large, its first
    /// `pin[0]` characters marked typed (feature "digits").
    pub digits: String,
    pub note: String,
    pub note_bad: bool,
    #[serde(deserialize_with = "nullable")]
    pub footer: Vec<String>,
    pub image: Option<Image>,
    pub phase: f32,
    /// With a period (ms), the phase runs by itself from `phase`, a cycle
    /// each period, from when the overlay came (feature "phase").
    pub period: u32,
    #[serde(deserialize_with = "nullable")]
    pub tiles: Vec<Tile>,
    pub columns: i32,
    /// A menu's: the body node (index in `body`) it opens at, below or
    /// above it (a choice row's values).
    pub anchor: Option<usize>,
    /// Lines quoting an app's or the store's text, each drawn on one line
    /// or, with its spans, wrapped only where a line starts with the
    /// system's words.
    #[serde(deserialize_with = "nullable")]
    pub quotes: Vec<Quote>,
    /// With it, `warn` quotes an app's or a device's text and is drawn on
    /// one line as a line of `quotes` is, its last `warn_keep` characters
    /// the system's.
    pub warn_keep: Option<usize>,
    /// The quoted texts in `warn`, as a Quote's spans.
    #[serde(deserialize_with = "nullable")]
    pub warn_spans: Vec<[usize; 2]>,
    /// A dialog's: how many lines of its body are scrolled out above
    /// where it does not show whole (the Shell's arrow keys move it).
    /// Without it (a Shell that does not scroll a dialog), the lines of a
    /// body too tall give way.
    pub scrolled: Option<usize>,
}

/// Line (an index in `lines`) quotes an app's or the store's text: where it
/// is too long for one line, what comes before its last `keep` characters
/// (the system's: a closing quote mark, a quantity, the app's ID) ends in
/// "…", and those stay. With `spans`, the characters [from, to) of each
/// text it quotes, it wraps instead (Canvas::wrap_quote).
#[derive(Deserialize, Default)]
#[serde(default)]
pub struct Quote {
    pub line: usize,
    pub keep: usize,
    #[serde(deserialize_with = "nullable")]
    pub spans: Vec<[usize; 2]>,
}

#[derive(Deserialize, Default)]
#[serde(default)]
pub struct MenuItem {
    pub header: bool,
    pub text: String,
    pub key: String,
    pub sel: bool,
}

/// `color` everywhere; with `grid` (columns, rows) the panel's cells
/// outlined in `line`, those in `done` (row-major) filled with `mark`.
#[derive(Deserialize, Default)]
#[serde(default)]
pub struct Pattern {
    pub color: String,
    pub grid: [u32; 2],
    pub line: String,
    #[serde(deserialize_with = "nullable")]
    pub done: Vec<u32>,
    pub mark: String,
}

#[derive(Deserialize, Default)]
#[serde(default)]
pub struct Boot {
    pub progress: f32,
    pub brand: String,
}

#[derive(Deserialize, Default)]
#[serde(default)]
pub struct Idle {
    pub time: String,
    pub date: String,
    pub operator: String,
    #[serde(deserialize_with = "nullable")]
    pub lines: Vec<String>,
    pub hint: String,
    /// The standby wallpaper, the screen's size (a shared-memory surface).
    pub wallpaper: Option<Image>,
    /// A bar over the hint, filled this far (0 to 1): the charger's hold
    /// of the power key.
    pub progress: Option<f32>,
}

#[derive(Deserialize, Default)]
#[serde(default)]
pub struct Charger {
    /// The battery's level, 0 to 100, when `percent`.
    pub level: i32,
    pub percent: bool,
    pub charging: bool,
    pub full: bool,
    /// Too low to start the system.
    pub low: bool,
    /// "Off · Charging" and the like: the phone is off.
    pub head: String,
    pub warn: String,
    #[serde(deserialize_with = "nullable")]
    pub lines: Vec<String>,
    pub hint: String,
    /// The hold of the power key, 0 to 1: the hint's pill fills this far.
    pub progress: Option<f32>,
}

/// Applies a JSON merge patch (RFC 7386, the "patch" message) to the last
/// frame: null removes a member, objects merge member by member, anything
/// else replaces; {"$set": {"<index>": patch}} patches an array in place.
pub fn merge(target: &mut serde_json::Value, patch: &serde_json::Value) {
    let serde_json::Value::Object(p) = patch else {
        *target = patch.clone();
        return;
    };
    // Our one extension: an array patched element by element.
    if let (Some(serde_json::Value::Object(set)), serde_json::Value::Array(arr)) = (p.get("$set"), &mut *target) {
        for (i, v) in set {
            if let Some(e) = i.parse::<usize>().ok().and_then(|i| arr.get_mut(i)) {
                merge(e, v);
            }
        }
        return;
    }
    if !target.is_object() {
        *target = serde_json::Value::Object(Default::default());
    }
    let t = target.as_object_mut().expect("object");
    for (k, v) in p {
        if v.is_null() {
            t.remove(k);
        } else {
            merge(t.entry(k.clone()).or_insert(serde_json::Value::Null), v);
        }
    }
}

#[cfg(test)]
mod tests {
    use super::{merge, Device};
    use serde_json::json;

    #[test]
    fn the_shells_keymap() {
        let d: Device = serde_json::from_value(json!({"id": "bar-t9", "keypad": "t9", "keymap": {"139": 59, "2": 513}})).unwrap();
        assert_eq!((d.keymap.get(&139), d.keymap.get(&2), d.keymap.len()), (Some(&59), Some(&513), 2));
        let d: Device = serde_json::from_value(json!({"id": "bar-t9", "keymap": null})).unwrap();
        assert!(d.keymap.is_empty());
    }

    // A Shell that does not send own_keypad: every keyboard on a 9-key
    // phone is the pad, as before.
    #[test]
    fn the_shells_own_keypad() {
        let d: Device = serde_json::from_value(json!({"id": "bar-t9", "keypad": "t9", "own_keypad": true})).unwrap();
        assert!(d.own_keypad);
        let d: Device = serde_json::from_value(json!({"id": "bar-t9", "keypad": "t9"})).unwrap();
        assert!(!d.own_keypad);
    }

    #[test]
    fn merge_patch() {
        let mut doc = json!({"status": {"time": "10:00", "bat": 80}, "body": [1], "toast": "x"});
        merge(&mut doc, &json!({"status": {"time": "10:01"}, "toast": null, "body": [1, 2], "idle": {"time": "10:01"}}));
        assert_eq!(doc, json!({"status": {"time": "10:01", "bat": 80}, "body": [1, 2], "idle": {"time": "10:01"}}));
        let mut doc = json!({"body": [{"t": "a", "focused": true}, {"t": "b"}], "soft": ["Options", "", "Back"]});
        merge(&mut doc, &json!({"body": {"$set": {"0": {"focused": null}, "1": {"focused": true}}}, "soft": {"$set": {"1": "Open"}}}));
        assert_eq!(doc, json!({"body": [{"t": "a"}, {"t": "b", "focused": true}], "soft": ["Options", "Open", "Back"]}));
    }
}
