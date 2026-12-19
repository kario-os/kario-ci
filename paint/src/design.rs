//! phone-paint's design system: the palettes of the six themes and the
//! accents, the type scale, spacing, radii and motion.
//! docs/26-design-system.md is the same table in words; the tests below
//! hold the two together and check the contrast rules on every theme and
//! accent.
//!
//! Units are the canvas's logical pixels (a 480×640 panel at scale 2 is
//! 240×320 of them).

use crate::canvas::Rgb;

#[derive(Clone, Copy, PartialEq, Debug)]
pub struct Palette {
    pub bg: Rgb,
    pub fg: Rgb,
    /// Secondary text: subtitles, hints, metadata.
    pub dim: Rgb,
    pub accent: Rgb,
    pub ok: Rgb,
    pub warn: Rgb,
    pub danger: Rgb,
    /// The system's own trusted surfaces (secure confirmations).
    pub trust: Rgb,
    pub bar: Rgb,
    pub title: Rgb,
    pub focus: Rgb,
    pub card: Rgb,
    /// Raised surfaces over the page: menus, the command palette, dialogs,
    /// notification banners.
    pub sheet: Rgb,
    pub line: Rgb,
    pub bub_in: Rgb,
    pub bub_out: Rgb,
    /// The standby screen's gradient, top to bottom.
    pub idle: (Rgb, Rgb),
}

/// The themes of Settings › Theme (Frame.theme); dark is the default.
pub const DARK: Palette = Palette {
    bg: Rgb(0x10, 0x12, 0x18),
    fg: Rgb(0xe6, 0xe6, 0xea),
    dim: Rgb(0x8a, 0x8d, 0x99),
    accent: Rgb(0x4c, 0xa3, 0xff),
    ok: Rgb(0x5c, 0xc8, 0x7a),
    warn: Rgb(0xf0, 0xa8, 0x3c),
    danger: Rgb(0xef, 0x5a, 0x5a),
    trust: Rgb(0xf2, 0xc9, 0x4c),
    bar: Rgb(0x07, 0x08, 0x0c),
    title: Rgb(0x1b, 0x1e, 0x2a),
    focus: Rgb(0x1f, 0x33, 0x52),
    card: Rgb(0x1a, 0x1c, 0x25),
    sheet: Rgb(0x20, 0x23, 0x30),
    line: Rgb(0x2c, 0x2f, 0x3b),
    bub_in: Rgb(0x2c, 0x2f, 0x3a),
    bub_out: Rgb(0x24, 0x5a, 0x3a),
    idle: (Rgb(0x1c, 0x2a, 0x4a), Rgb(0x2a, 0x1c, 0x3a)),
};

pub const LIGHT: Palette = Palette {
    bg: Rgb(0xf4, 0xf5, 0xf7),
    fg: Rgb(0x1d, 0x21, 0x29),
    dim: Rgb(0x5f, 0x66, 0x75),
    accent: Rgb(0x1f, 0x6f, 0xeb),
    ok: Rgb(0x1a, 0x8f, 0x4a),
    warn: Rgb(0xc2, 0x6a, 0x00),
    danger: Rgb(0xd0, 0x3a, 0x3a),
    trust: Rgb(0xa8, 0x76, 0x00),
    bar: Rgb(0xe4, 0xe6, 0xeb),
    title: Rgb(0xff, 0xff, 0xff),
    focus: Rgb(0xd6, 0xe6, 0xff),
    card: Rgb(0xff, 0xff, 0xff),
    sheet: Rgb(0xff, 0xff, 0xff),
    line: Rgb(0xd5, 0xd9, 0xe0),
    bub_in: Rgb(0xe4, 0xe7, 0xec),
    bub_out: Rgb(0xcf, 0xec, 0xd6),
    idle: (Rgb(0xdc, 0xe8, 0xfa), Rgb(0xf6, 0xe9, 0xf2)),
};

/// A monochrome LCD's green, for the retro line.
pub const RETRO: Palette = Palette {
    bg: Rgb(0xb4, 0xc6, 0x9c),
    fg: Rgb(0x1c, 0x28, 0x14),
    dim: Rgb(0x3a, 0x48, 0x30),
    accent: Rgb(0x24, 0x38, 0x18),
    ok: Rgb(0x24, 0x38, 0x18),
    warn: Rgb(0x5a, 0x40, 0x10),
    danger: Rgb(0x6a, 0x20, 0x10),
    trust: Rgb(0x3a, 0x30, 0x08),
    bar: Rgb(0xa2, 0xb6, 0x88),
    title: Rgb(0xa8, 0xbb, 0x8e),
    focus: Rgb(0x92, 0xa8, 0x76),
    card: Rgb(0xa9, 0xbc, 0x90),
    sheet: Rgb(0xa9, 0xbc, 0x90),
    line: Rgb(0x8a, 0x9e, 0x70),
    bub_in: Rgb(0xa9, 0xbc, 0x90),
    bub_out: Rgb(0x92, 0xa8, 0x76),
    idle: (Rgb(0xb8, 0xca, 0xa0), Rgb(0xa6, 0xba, 0x8c)),
};

pub const AMBER: Palette = Palette {
    bg: Rgb(0x15, 0x12, 0x0c),
    fg: Rgb(0xf3, 0xe6, 0xc8),
    dim: Rgb(0xa8, 0x9a, 0x7c),
    accent: Rgb(0xff, 0xb0, 0x00),
    ok: Rgb(0x9c, 0xc8, 0x5a),
    warn: Rgb(0xff, 0x8a, 0x3c),
    danger: Rgb(0xef, 0x5a, 0x4a),
    trust: Rgb(0xff, 0xd0, 0x50),
    bar: Rgb(0x0c, 0x0a, 0x06),
    title: Rgb(0x24, 0x1e, 0x13),
    focus: Rgb(0x3e, 0x30, 0x12),
    card: Rgb(0x22, 0x1d, 0x14),
    sheet: Rgb(0x22, 0x1d, 0x14),
    line: Rgb(0x3b, 0x33, 0x26),
    bub_in: Rgb(0x2a, 0x24, 0x18),
    bub_out: Rgb(0x46, 0x34, 0x10),
    idle: (Rgb(0x2a, 0x1e, 0x0c), Rgb(0x16, 0x10, 0x08)),
};

/// True black for OLED panels, where a black pixel is a pixel off: the
/// page, the bars and the standby screen are black.
pub const OLED: Palette = Palette {
    bg: Rgb(0x00, 0x00, 0x00),
    fg: Rgb(0xe6, 0xe6, 0xea),
    dim: Rgb(0x8a, 0x8d, 0x99),
    accent: Rgb(0x4c, 0xa3, 0xff),
    ok: Rgb(0x5c, 0xc8, 0x7a),
    warn: Rgb(0xf0, 0xa8, 0x3c),
    danger: Rgb(0xef, 0x5a, 0x5a),
    trust: Rgb(0xf2, 0xc9, 0x4c),
    bar: Rgb(0x00, 0x00, 0x00),
    title: Rgb(0x00, 0x00, 0x00),
    focus: Rgb(0x1f, 0x33, 0x52),
    card: Rgb(0x0e, 0x0f, 0x14),
    sheet: Rgb(0x16, 0x18, 0x20),
    line: Rgb(0x26, 0x28, 0x31),
    bub_in: Rgb(0x1e, 0x20, 0x28),
    bub_out: Rgb(0x1d, 0x48, 0x2e),
    idle: (Rgb(0x00, 0x00, 0x00), Rgb(0x00, 0x00, 0x00)),
};

/// A green phosphor terminal, drawn in the monospaced face with square
/// corners and ruled bars (`terminal`).
pub const TERMINAL: Palette = Palette {
    bg: Rgb(0x05, 0x0a, 0x05),
    fg: Rgb(0x4a, 0xf6, 0x26),
    dim: Rgb(0x2f, 0xa8, 0x3f),
    accent: Rgb(0x5d, 0xf2, 0xd6),
    ok: Rgb(0x6c, 0xf0, 0x5a),
    warn: Rgb(0xe6, 0xc2, 0x29),
    danger: Rgb(0xff, 0x5f, 0x56),
    trust: Rgb(0xf2, 0xc9, 0x4c),
    bar: Rgb(0x00, 0x00, 0x00),
    title: Rgb(0x08, 0x12, 0x08),
    focus: Rgb(0x12, 0x3d, 0x1a),
    card: Rgb(0x08, 0x12, 0x08),
    sheet: Rgb(0x0b, 0x17, 0x0b),
    line: Rgb(0x1c, 0x3a, 0x1c),
    bub_in: Rgb(0x0f, 0x22, 0x0f),
    bub_out: Rgb(0x16, 0x40, 0x1d),
    idle: (Rgb(0x00, 0x00, 0x00), Rgb(0x04, 0x12, 0x04)),
};

/// Settings › Display › Appearance › Accent (the frame's
/// `appearance.accent`): each a colour the theme's accent and focus are
/// made of (`accented`), "" the theme's own.
pub const ACCENTS: [(&str, Rgb); 8] = [
    ("blue", Rgb(0x4c, 0xa3, 0xff)),
    ("teal", Rgb(0x2e, 0xc4, 0xb6)),
    ("green", Rgb(0x5c, 0xc8, 0x7a)),
    ("yellow", Rgb(0xf2, 0xc9, 0x4c)),
    ("orange", Rgb(0xff, 0x9f, 0x43)),
    ("red", Rgb(0xff, 0x6b, 0x6b)),
    ("pink", Rgb(0xff, 0x79, 0xc6)),
    ("purple", Rgb(0xb0, 0x7c, 0xff)),
];

/// How much of the accent the focused row's colour has over the page,
/// at most (`accented`).
pub const FOCUS_TINT: f32 = 0.28;

/// The incoming call and the alarm keep their own dark colours whatever the
/// theme (they must be recognised at a glance); their text is these.
pub const ON_DARK: Rgb = Rgb(0xec, 0xee, 0xf4);
pub const ON_DARK_DIM: Rgb = Rgb(0xa0, 0xa6, 0xb8);
pub const CALL_BG: Rgb = Rgb(0x10, 0x32, 0x22);
pub const ALARM_BG: Rgb = Rgb(0x3a, 0x24, 0x10);

/// Charger mode's screen (the phone off and charging) is black whatever
/// the theme, an OLED's pixels off; its battery's outline is this. The
/// theme's colours on it are lifted with on_black.
pub const CHARGER_BG: Rgb = Rgb(0, 0, 0);
pub const CHARGER_LINE: Rgb = Rgb(0x60, 0x64, 0x72);

/// c moved towards white until it is at least min:1 on CHARGER_BG.
pub fn on_black(c: Rgb, min: f64) -> Rgb {
    let mut t = 0.0;
    let mut out = c;
    while contrast(out, CHARGER_BG) < min && t < 1.0 {
        t += 1.0 / 16.0;
        out = c.mix(Rgb(0xff, 0xff, 0xff), t);
    }
    out
}

thread_local! {
    static PAL: std::cell::Cell<Palette> = const { std::cell::Cell::new(DARK) };
}

pub fn pal() -> Palette {
    PAL.with(|p| p.get())
}

pub fn theme(name: &str) -> Palette {
    match name {
        "light" => LIGHT,
        "retro" => RETRO,
        "amber" => AMBER,
        "oled" => OLED,
        "terminal" => TERMINAL,
        _ => DARK,
    }
}

/// The theme draws its text in the monospaced face, its corners square
/// and its bars ruled (paint's `set_look`).
pub fn terminal(name: &str) -> bool {
    name == "terminal"
}

/// Every frame names its theme (unknown names are the default), its
/// accent over the theme's (`accented`; "": the theme's own), and says
/// whether its text is high-contrast.
pub fn set_palette(name: &str, accent: &str, contrast: bool) {
    let p = accented(theme(name), accent);
    PAL.with(|c| c.set(if contrast { high_contrast(p) } else { p }));
}

/// The black or the white farthest from the colour.
fn ink(bg: Rgb) -> Rgb {
    let (black, white) = (Rgb(0, 0, 0), Rgb(0xff, 0xff, 0xff));
    if contrast(black, bg) > contrast(white, bg) { black } else { white }
}

/// c, or nearer black or white until it has min contrast on bg.
pub fn readable(c: Rgb, bg: Rgb, min: f64) -> Rgb {
    toward(c, ink(bg), bg, min)
}

/// c mixed towards to a sixteenth at a time until it has min against bg.
fn toward(c: Rgb, to: Rgb, bg: Rgb, min: f64) -> Rgb {
    let mut t = 0.0;
    let mut out = c;
    while contrast(out, bg) < min && t < 1.0 {
        t += 1.0 / 16.0;
        out = c.mix(to, t);
    }
    out
}

/// A theme in an accent of ACCENTS (another name: the theme as it is):
/// the accent is that colour moved towards the theme's ink until it keeps
/// §5's 3:1 on the page; the focused row is the page with FOCUS_TINT of
/// it, less where the text would not keep 4.5:1 on it, or the black or
/// white of high-contrast text 7:1 (§5.1).
pub fn accented(p: Palette, name: &str) -> Palette {
    let Some(&(_, base)) = ACCENTS.iter().find(|(n, _)| *n == name) else { return p };
    let accent = toward(base, ink(p.bg), p.bg, 3.0);
    let mut t = FOCUS_TINT;
    let mut focus = p.bg.mix(accent, t);
    while t > 0.0 && (contrast(p.fg, focus) < 4.5 || contrast(ink(p.bg), focus) < 7.0) {
        t -= 1.0 / 32.0;
        focus = p.bg.mix(accent, t.max(0.0));
    }
    Palette { accent, focus, ..p }
}

/// Relative luminance (WCAG 2).
pub fn lum(c: Rgb) -> f64 {
    let ch = |v: u8| {
        let v = v as f64 / 255.0;
        if v <= 0.03928 { v / 12.92 } else { ((v + 0.055) / 1.055).powf(2.4) }
    };
    0.2126 * ch(c.0) + 0.7152 * ch(c.1) + 0.0722 * ch(c.2)
}

/// WCAG 2 contrast ratio.
pub fn contrast(a: Rgb, b: Rgb) -> f64 {
    let (x, y) = (lum(a), lum(b));
    (x.max(y) + 0.05) / (x.min(y) + 0.05)
}

/// The least contrast of the colours' text on the page under high
/// contrast (§5.1): the status colours become text colours.
pub const HC_TEXT: f64 = 4.5;

/// A theme with high-contrast text (Settings › Accessibility, Android's
/// "high contrast text"): the text and the secondary text are the black
/// or white farthest from the page, the status colours are moved towards
/// it until they read as text; the surfaces stay, so nothing moves.
pub fn high_contrast(p: Palette) -> Palette {
    let ink = ink(p.bg);
    let toward = |c: Rgb| toward(c, ink, p.bg, HC_TEXT);
    Palette {
        fg: ink,
        dim: ink,
        accent: toward(p.accent),
        ok: toward(p.ok),
        warn: toward(p.warn),
        danger: toward(p.danger),
        trust: toward(p.trust),
        ..p
    }
}

// The type scale. Every text is one of these sizes.
/// Badges, message times.
pub const MICRO: f32 = 8.5;
/// The status bar, subtitles, trailing values, section headers, hints.
pub const CAPTION: f32 = 9.5;
/// Banners, toasts, the standby lines, secondary paragraphs.
pub const SMALL: f32 = 10.5;
/// Body text, soft keys, buttons, menu items.
pub const BODY: f32 = 11.0;
/// Title bars, headings, the operator and date on standby.
pub const TITLE: f32 = 12.5;
/// The caller's name on the incoming call, the alarm's time.
pub const HEADLINE: f32 = 18.0;
/// Text nodes styled "big".
pub const LARGE: f32 = 22.0;
/// The name on the boot screen.
pub const BRAND: f32 = 26.0;
/// The standby clock; also the most a "display" text grows to.
pub const DISPLAY: f32 = 40.0;
/// The least a "display" text shrinks to before it is cut.
pub const DISPLAY_MIN: f32 = 16.0;

// Bars and spacing.
pub const STATUS_H: f32 = 16.0;
pub const TITLE_H: f32 = 22.0;
pub const SOFT_H: f32 = 20.0;
pub const IME_H: f32 = 18.0;
/// The margin at the screen's edges and inside cards.
pub const PAD: f32 = 6.0;
/// Between the body's nodes.
pub const GAP: f32 = 3.0;
/// A section without a title: the gap between a list's groups of rows,
/// a hairline across its middle.
pub const SECTION_GAP: f32 = 9.0;
/// A switch (an item's `switch`): a pill this wide and high at the row's
/// end, its round knob this far inside the track's edge.
pub const SWITCH_W: f32 = 26.0;
pub const SWITCH_H: f32 = 16.0;
pub const SWITCH_INSET: f32 = 2.0;

// Corner radii; pills (badges, toasts, buttons in a row, progress bars) use
// half their height.
/// Tiles, fields, candidates, small highlights.
pub const R_S: f32 = 4.0;
/// Rows, cards, the standby lines.
pub const R_M: f32 = 6.0;
/// Bubbles, sheets, dialogs.
pub const R_L: f32 = 8.0;

// Motion: ease-out cubic (37-motion.md §3).
pub const SCROLL_MS: f32 = 140.0;
pub const FOCUS_MS: f32 = 100.0;
pub const SWITCH_MS: f32 = 120.0;

/// A switch's colours off or on: its track, the track's edge and its
/// knob. Off, a knob of secondary text on a track of lines edged alike
/// (Material's outlined track); on, the page's colour on the accent, as
/// text on the selected candidate.
pub fn switch_colors(p: &Palette, on: bool) -> (Rgb, Rgb, Rgb) {
    if on {
        (p.accent, p.accent, p.bg)
    } else {
        (p.line, p.dim, p.dim)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    const THEMES: [(&str, Palette); 6] = [("dark", DARK), ("light", LIGHT), ("retro", RETRO), ("amber", AMBER), ("oled", OLED), ("terminal", TERMINAL)];

    /// Every theme in every accent, and as it is.
    fn accented_themes() -> Vec<(String, Palette)> {
        let mut out = Vec::new();
        for (name, p) in THEMES {
            out.push((name.to_string(), p));
            for (a, _) in ACCENTS {
                out.push((format!("{name} in {a}"), accented(p, a)));
            }
        }
        out
    }

    /// An accent changes the accent and the focused row and nothing else,
    /// none (or a name not known) nothing; the theme's own accent named
    /// over it is the theme where it already keeps the rules.
    #[test]
    fn an_accent_changes_the_accent_and_the_focus() {
        for (name, p) in THEMES {
            assert_eq!(accented(p, ""), p, "{name}: no accent");
            assert_eq!(accented(p, "chartreuse"), p, "{name}: an accent not known");
            for (a, _) in ACCENTS {
                let q = accented(p, a);
                assert_eq!(Palette { accent: p.accent, focus: p.focus, ..q }, p, "{name} in {a}: more than the accent and focus changed");
                assert_ne!(q.accent, p.bg, "{name} in {a}");
            }
        }
        assert_eq!(accented(DARK, "blue").accent, DARK.accent);
        set_palette("light", "pink", false);
        assert_eq!(pal(), accented(LIGHT, "pink"));
        set_palette("light", "pink", true);
        assert_eq!(pal(), high_contrast(accented(LIGHT, "pink")));
        set_palette("", "", false);
        assert_eq!(pal(), DARK);
    }

    /// §5 and §5.1 hold on every theme in every accent (the accent and the
    /// focused row are what an accent changes).
    #[test]
    fn accents_keep_the_contrast_rules() {
        let mut bad = Vec::new();
        for (name, p) in accented_themes() {
            for (what, a, b, min) in [("accent/bg", p.accent, p.bg, 3.0), ("fg/focus", p.fg, p.focus, 4.5)] {
                if contrast(a, b) < min {
                    bad.push(format!("{name} {what}: {:.2} < {min}", contrast(a, b)));
                }
            }
            let hc = high_contrast(p);
            for (what, a, b, min) in [("high-contrast fg/focus", hc.fg, hc.focus, 7.0), ("high-contrast accent/bg", hc.accent, hc.bg, HC_TEXT)] {
                if contrast(a, b) < min {
                    bad.push(format!("{name} {what}: {:.2} < {min}", contrast(a, b)));
                }
            }
        }
        assert!(bad.is_empty(), "accents below the rules:\n{}", bad.join("\n"));
    }

    /// The accents' table (§2.1) is ACCENTS.
    #[test]
    fn document_has_the_accents() {
        let rows = table_rows(&doc(), "### 2.1");
        let got: Vec<(String, String)> = rows.iter().map(|r| (r[0].clone(), r[1].clone())).collect();
        let want: Vec<(String, String)> = ACCENTS.iter().map(|(n, c)| (n.to_string(), hex(*c))).collect();
        assert_eq!(got, want, "26-design-system.md §2.1 differs from design.rs");
    }

    /// §5.1: with high-contrast text every text colour is at least 7:1 on
    /// every surface it is drawn on (WCAG's AAA for body text), the status
    /// colours read as text on the page, the surfaces are the theme's.
    #[test]
    fn high_contrast_rules() {
        let mut bad = Vec::new();
        for (name, theme) in THEMES {
            let p = high_contrast(theme);
            assert!(p.fg == Rgb(0, 0, 0) || p.fg == Rgb(0xff, 0xff, 0xff), "{name}: text {:?}", p.fg);
            assert_eq!(p.dim, p.fg, "{name}: secondary text");
            for (s, c) in [("bg", p.bg), ("bar", p.bar), ("title", p.title), ("focus", p.focus), ("card", p.card), ("sheet", p.sheet), ("bub_in", p.bub_in), ("bub_out", p.bub_out)] {
                if contrast(p.fg, c) < 7.0 {
                    bad.push(format!("{name} fg/{s}: {:.2}", contrast(p.fg, c)));
                }
            }
            for (s, c) in [("accent", p.accent), ("ok", p.ok), ("warn", p.warn), ("danger", p.danger), ("trust", p.trust)] {
                if contrast(c, p.bg) < HC_TEXT {
                    bad.push(format!("{name} {s}/bg: {:.2}", contrast(c, p.bg)));
                }
            }
            let same = |a: &Palette, b: &Palette| (a.bg, a.bar, a.title, a.focus, a.card, a.sheet, a.line, a.bub_in, a.bub_out, a.idle) == (b.bg, b.bar, b.title, b.focus, b.card, b.sheet, b.line, b.bub_in, b.bub_out, b.idle);
            assert!(same(&p, &theme), "{name}: the surfaces changed");
        }
        assert!(bad.is_empty(), "high contrast below §5.1:\n{}", bad.join("\n"));
        set_palette("light", "", true);
        assert_eq!(pal().fg, Rgb(0, 0, 0));
        set_palette("light", "", false);
        assert_eq!(pal().fg, LIGHT.fg);
        set_palette("", "", false);
    }

    #[test]
    fn contrast_rules() {
        let mut bad = Vec::new();
        let mut need = |what: String, a: Rgb, b: Rgb, min: f64| {
            let r = contrast(a, b);
            if r < min {
                bad.push(format!("{what}: {r:.2} < {min}"));
            }
        };
        for (name, p) in THEMES {
            need(format!("{name} fg/bg"), p.fg, p.bg, 7.0);
            for (s, c) in [("bar", p.bar), ("title", p.title), ("focus", p.focus), ("card", p.card), ("sheet", p.sheet), ("bub_in", p.bub_in), ("bub_out", p.bub_out)] {
                need(format!("{name} fg/{s}"), p.fg, c, 4.5);
            }
            for (s, c) in [("bg", p.bg), ("card", p.card), ("sheet", p.sheet)] {
                need(format!("{name} dim/{s}"), p.dim, c, 4.5);
            }
            for (s, c) in [("accent", p.accent), ("ok", p.ok), ("warn", p.warn), ("danger", p.danger), ("trust", p.trust)] {
                need(format!("{name} {s}/bg"), c, p.bg, 3.0);
            }
            need(format!("{name} bg/accent"), p.bg, p.accent, 3.0);
        }
        for (s, c) in [("call", CALL_BG), ("alarm", ALARM_BG), ("charger", CHARGER_BG)] {
            need(format!("on-dark/{s}"), ON_DARK, c, 7.0);
            need(format!("on-dark-dim/{s}"), ON_DARK_DIM, c, 4.5);
        }
        need("charger line/charger".into(), CHARGER_LINE, CHARGER_BG, 3.0);
        assert!(bad.is_empty(), "contrast below the rule:\n{}", bad.join("\n"));
    }

    /// §5: a switch's knob on its track, and the track's edge on the row
    /// under it, focused or not, at least 3:1 (WCAG's for the parts of a
    /// control), off and on, in every theme, with high-contrast text too.
    #[test]
    fn switch_contrast_rules() {
        let mut bad = Vec::new();
        for (name, theme) in THEMES {
            for (hc, p) in [("", theme), (" high contrast", high_contrast(theme))] {
                for on in [false, true] {
                    let (track, edge, knob) = switch_colors(&p, on);
                    let state = if on { "on" } else { "off" };
                    let mut pairs = vec![("knob/track".to_string(), knob, track)];
                    for (s, c) in [("bg", p.bg), ("focus", p.focus)] {
                        pairs.push((format!("edge/{s}"), edge, c));
                    }
                    for (what, a, b) in pairs {
                        if contrast(a, b) < 3.0 {
                            bad.push(format!("{name}{hc} {state} {what}: {:.2}", contrast(a, b)));
                        }
                    }
                }
            }
        }
        assert!(bad.is_empty(), "switch contrast below 3:1:\n{}", bad.join("\n"));
    }

    /// Charger mode's battery: its fill charging and too low to start, in
    /// every theme with and without high contrast, show on the black (3:1,
    /// 4.5:1 under high contrast) and are told apart from each other and
    /// from the outline.
    #[test]
    fn charger_colours_show_on_black() {
        for (name, theme) in THEMES {
            for (hc, min) in [(false, 3.0), (true, HC_TEXT)] {
                let p = if hc { high_contrast(theme) } else { theme };
                let (ok, low) = (on_black(p.ok, min), on_black(p.danger, min));
                for (s, c) in [("ok", ok), ("danger", low), ("accent", on_black(p.accent, min)), ("warn", on_black(p.warn, min))] {
                    assert!(contrast(c, CHARGER_BG) >= min, "{name} hc {hc}: {s} {:.2}", contrast(c, CHARGER_BG));
                }
                assert!(ok != low && ok != CHARGER_LINE && low != CHARGER_LINE, "{name} hc {hc}: {ok:?} {low:?}");
            }
        }
        assert_eq!(on_black(ON_DARK, 7.0), ON_DARK);
    }

    fn hex(c: Rgb) -> String {
        format!("#{:02x}{:02x}{:02x}", c.0, c.1, c.2)
    }

    fn roles(p: &Palette) -> Vec<(&'static str, Rgb)> {
        vec![
            ("bg", p.bg), ("fg", p.fg), ("dim", p.dim), ("accent", p.accent), ("ok", p.ok), ("warn", p.warn),
            ("danger", p.danger), ("trust", p.trust), ("bar", p.bar), ("title", p.title), ("focus", p.focus),
            ("card", p.card), ("sheet", p.sheet), ("line", p.line), ("bub_in", p.bub_in), ("bub_out", p.bub_out),
            ("idle_top", p.idle.0), ("idle_bottom", p.idle.1),
        ]
    }

    /// The document's tables, row by row: the first cell in backticks, the
    /// rest as written.
    fn table_rows(doc: &str, heading: &str) -> Vec<Vec<String>> {
        let Some(at) = doc.find(heading) else { panic!("no section {heading:?} in the design document") };
        doc[at..]
            .lines()
            .skip(1)
            .skip_while(|l| !l.starts_with('|'))
            .take_while(|l| l.starts_with('|'))
            .skip(2)
            .map(|l| l.trim_matches('|').split('|').map(|c| c.trim().trim_matches('`').to_string()).collect())
            .collect()
    }

    fn doc() -> String {
        let path = concat!(env!("CARGO_MANIFEST_DIR"), "/../docs/26-design-system.md");
        std::fs::read_to_string(path).unwrap_or_else(|e| panic!("{path}: {e}"))
    }

    #[test]
    fn document_has_the_palettes() {
        let rows = table_rows(&doc(), "## 2.");
        let mut want: Vec<Vec<String>> = Vec::new();
        let all: Vec<Vec<(&str, Rgb)>> = THEMES.iter().map(|(_, p)| roles(p)).collect();
        for (i, (role, _)) in all[0].iter().enumerate() {
            let mut row = vec![role.to_string()];
            row.extend(all.iter().map(|r| hex(r[i].1)));
            want.push(row);
        }
        let got: Vec<Vec<String>> = rows.iter().map(|r| r.iter().take(1 + THEMES.len()).cloned().collect()).collect();
        assert_eq!(got, want, "26-design-system.md §2 differs from design.rs");
    }

    #[test]
    fn document_has_the_scale() {
        let rows = table_rows(&doc(), "## 3.");
        let want = [
            ("MICRO", MICRO), ("CAPTION", CAPTION), ("SMALL", SMALL), ("BODY", BODY), ("TITLE", TITLE),
            ("HEADLINE", HEADLINE), ("LARGE", LARGE), ("BRAND", BRAND), ("DISPLAY", DISPLAY), ("DISPLAY_MIN", DISPLAY_MIN),
        ];
        let got: Vec<(String, String)> = rows.iter().map(|r| (r[0].clone(), r[1].clone())).collect();
        let want: Vec<(String, String)> = want.iter().map(|(n, v)| (n.to_string(), format!("{v}"))).collect();
        assert_eq!(got, want, "26-design-system.md §3 differs from design.rs");
    }

    #[test]
    fn document_has_the_spacing() {
        let rows = table_rows(&doc(), "## 4.");
        let want = [
            ("STATUS_H", STATUS_H), ("TITLE_H", TITLE_H), ("SOFT_H", SOFT_H), ("IME_H", IME_H), ("PAD", PAD), ("GAP", GAP),
            ("SECTION_GAP", SECTION_GAP), ("SWITCH_W", SWITCH_W), ("SWITCH_H", SWITCH_H), ("SWITCH_INSET", SWITCH_INSET),
            ("R_S", R_S), ("R_M", R_M), ("R_L", R_L), ("SCROLL_MS", SCROLL_MS), ("FOCUS_MS", FOCUS_MS), ("SWITCH_MS", SWITCH_MS),
        ];
        let got: Vec<(String, String)> = rows.iter().map(|r| (r[0].clone(), r[1].clone())).collect();
        let want: Vec<(String, String)> = want.iter().map(|(n, v)| (n.to_string(), format!("{v}"))).collect();
        assert_eq!(got, want, "26-design-system.md §4 differs from design.rs");
    }
}
