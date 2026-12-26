> English translation of [the Chinese original](../26-design-system.md). The Chinese text is authoritative; keep both in sync.

# phone-paint design system

> The finalized look of the product renderer phone-paint: the colors, accent colours, font sizes, spacing, corner radii, animation and contrast rules of the six themes, and the appearance the user picks (§8). The same table lives in code in `paint/src/design.rs`; `cargo test` (part of `make test`) checks row by row that the tables in §2–§4 of the Chinese original (§2.1's accents included) match the code, and checks the §5 contrast rules (§5.1's high-contrast text's too) on all six themes, each in every accent; when changing colors, font sizes or spacing, change both sides together. phone-gui has its own styling and is not bound by this document ([23](23-renderer-protocol.md) §10). On 2026-12-16 the true black (OLED) and terminal themes, eight accent colours and the Appearance page were added (§8; the product owner's decision of 2026-12-15: the interface as customisable as possible, the costly effects offered to the user too, all off by default).

## 1. Principles

- **Flat, high contrast, grid-aligned**: no shadows or gradients (except on the idle screen); hierarchy comes from the shade of the background and a thin border line.
- **A screen uses only the colors and font sizes defined here**: every piece of text on screen is one of the §3 levels, and every background is one of the §2 roles; for a new screen, look here first, and if nothing fits, add a row here — never write values in code.
- **Themes change only colors, not layout**: all themes share the same font sizes, spacing and corner radii, so switching themes never makes text rewrap or the screen jump. The terminal theme is the one exception (§2.2): it switches to the monospaced face and square corners on purpose, so text widths change and a long line may wrap differently.
- **Screens that are always dark**: the incoming-call and alarm screens do not follow the theme (they must be recognizable at a glance); their backgrounds are `CALL_BG` / `ALARM_BG`, and the text on them uses `ON_DARK` / `ON_DARK_DIM`. Charger mode's screen ([28](28-battery.md) §10) does not follow the theme either: pure black `CHARGER_BG` (an OLED's pixels off, and unlike every theme's boot and standby screens), the battery's outline `CHARGER_LINE`, text in `ON_DARK` / `ON_DARK_DIM`; the theme's `ok`, `danger`, `warn` and `accent` on the black are lifted towards white by `on_black` until they show (3:1 for graphics, 4.5:1 for text; 4.5:1 and 7:1 with high contrast).
- **Text over photos is always white**: the idle wallpaper is overlaid with a black layer that fades from top to bottom (opacity 0.57 to 0.12), and the status line sits on a semi-transparent black plate.
- Units are logical pixels of the canvas: on a 480×640 screen at scale 2 that is 240×320.

## 2. Color palette

| Role | Dark (default) | Light | Retro green | Amber | True black (OLED) | Terminal | Usage |
|------|------|------|------|------|------|------|------|
| `bg` | `#101218` | `#f4f5f7` | `#b4c69c` | `#15120c` | `#000000` | `#050a05` | Page background |
| `fg` | `#e6e6ea` | `#1d2129` | `#1c2814` | `#f3e6c8` | `#e6e6ea` | `#4af626` | Body text |
| `dim` | `#8a8d99` | `#5f6675` | `#3a4830` | `#a89a7c` | `#8a8d99` | `#2fa83f` | Secondary text: subtitles, hints, times |
| `accent` | `#4ca3ff` | `#1f6feb` | `#243818` | `#ffb000` | `#4ca3ff` | `#5df2d6` | Focus bar, selected candidate, progress, links |
| `ok` | `#5cc87a` | `#1a8f4a` | `#243818` | `#9cc85a` | `#5cc87a` | `#6cf05a` | Success, answer |
| `warn` | `#f0a83c` | `#c26a00` | `#5a4010` | `#ff8a3c` | `#f0a83c` | `#e6c229` | Alerts |
| `danger` | `#ef5a5a` | `#d03a3a` | `#6a2010` | `#ef5a4a` | `#ef5a5a` | `#ff5f56` | Errors, hang up, unread badges |
| `trust` | `#f2c94c` | `#a87600` | `#3a3008` | `#ffd050` | `#f2c94c` | `#f2c94c` | The system's own trusted UI (border and title of secure confirmations) |
| `bar` | `#07080c` | `#e4e6eb` | `#a2b688` | `#0c0a06` | `#000000` | `#000000` | Status bar, soft-key bar |
| `title` | `#1b1e2a` | `#ffffff` | `#a8bb8e` | `#241e13` | `#000000` | `#081208` | Title bar |
| `focus` | `#1f3352` | `#d6e6ff` | `#92a876` | `#3e3012` | `#1f3352` | `#123d1a` | The row or cell that has focus |
| `card` | `#1a1c25` | `#ffffff` | `#a9bc90` | `#221d14` | `#0e0f14` | `#081208` | Cards, cells, input fields, IME candidate row |
| `sheet` | `#202330` | `#ffffff` | `#a9bc90` | `#221d14` | `#161820` | `#0b170b` | Surfaces floating over the page: options menu, command palette, dialogs, notification banners |
| `line` | `#2c2f3b` | `#d5d9e0` | `#8a9e70` | `#3b3326` | `#262831` | `#1c3a1c` | Borders, dividers, progress bar track |
| `bub_in` | `#2c2f3a` | `#e4e7ec` | `#a9bc90` | `#2a2418` | `#1e2028` | `#0f220f` | Received message bubble |
| `bub_out` | `#245a3a` | `#cfecd6` | `#92a876` | `#463410` | `#1d482e` | `#16401d` | Sent message bubble |
| `idle_top` | `#1c2a4a` | `#dce8fa` | `#b8caa0` | `#2a1e0c` | `#000000` | `#000000` | Idle-screen gradient when there is no wallpaper (top) |
| `idle_bottom` | `#2a1c3a` | `#f6e9f2` | `#a6ba8c` | `#161008` | `#000000` | `#041204` | Same as above (bottom) |

Fixed colors: `CALL_BG` `#103222` (incoming call), `ALARM_BG` `#3a2410` (alarm), `CHARGER_BG` `#000000` (charger mode), `CHARGER_LINE` `#606472` (charger mode's battery outline), text `ON_DARK` `#eceef4`, `ON_DARK_DIM` `#a0a6b8`. Toasts are inverted: the background is `fg` and the text is `bg`, so they stand out on any page. App icon backgrounds are picked by name from `accent`, `ok`, `warn`, `danger` and two fixed colors (purple `#b07cff`, cyan `#3cc8c8`); the text on icons and on badges is white.

### 2.1 Accent colours

The Appearance page's "Accent colour" (the frame's `appearance.accent`, [23](23-renderer-protocol.md) §4) replaces `accent` and `focus` in any theme and nothing else (`accented` in `design.rs`): `accent` is the colour in the table below, mixed 1/16 at a time towards the black or white farthest from `bg` until it has §5's 3:1 on `bg`; `focus` is `bg` with 0.28 of the new `accent` in it (`FOCUS_TINT`), 1/32 less at a time while body text on it would be under 4.5:1 or high-contrast black or white text under 7:1. So one accent looks lighter or darker in dark and light themes, but the contrast rules hold on six themes × eight accents (the test `accents_keep_the_contrast_rules`). None chosen is the theme's own accent.

| Name | Colour | Notes |
|------|------|------|
| `blue` | `#4ca3ff` | Blue, the dark theme's own accent |
| `teal` | `#2ec4b6` | Teal |
| `green` | `#5cc87a` | Green, the same as `ok` |
| `yellow` | `#f2c94c` | Yellow, the same as `trust` |
| `orange` | `#ff9f43` | Orange |
| `red` | `#ff6b6b` | Red |
| `pink` | `#ff79c6` | Pink |
| `purple` | `#b07cff` | Purple, the same as the icons' fixed purple |

### 2.2 The true black and terminal themes

- **True black (OLED)**: the page, the status bar, the title bar and the standby screen are `#000000` — on an OLED panel a black pixel is off and draws nothing; cards and sheets are only a little lighter than black, set apart by `line`'s thin borders. Text and status colours are the dark theme's.
- **Terminal**: a green phosphor screen. Besides the colours phone-paint changes three things (`terminal` in `design.rs`, `set_look` in `paint.rs`): all regular and bold text is drawn in the monospaced face (with "Bold text" on it is not monospaced but all in the bold face: bold text is there to be easier to read); rounded rectangles are drawn square; two 1-pixel rules under the title bar and one above the soft-key bar (in `line`, like a terminal UI's box lines). Text widths change, so this is the one theme that may make a long line wrap differently (§1). The text UI (a character grid) only changes colours.

## 3. Font sizes

| Level | Size | Usage |
|------|------|------|
| `MICRO` | 8.5 | Badges, message times |
| `CAPTION` | 9.5 | Status bar, subtitles, values at the end of rows, section headers, action hints on the idle screen, dialog footnotes |
| `SMALL` | 10.5 | Notification banners, toasts, information lines on the idle screen, paragraphs in `dim` style, dialog descriptions |
| `BODY` | 11 | Body text, soft keys, buttons, menu items, input fields |
| `TITLE` | 12.5 | Title bar, `title` style, operator and date on the idle screen |
| `HEADLINE` | 18 | Caller name on the incoming-call screen, alarm time |
| `LARGE` | 22 | `big` style |
| `BRAND` | 26 | Name on the boot screen |
| `DISPLAY` | 40 | Clock on the idle screen; the largest size of the `display` style (calculator result) |
| `DISPLAY_MIN` | 16 | The smallest size the `display` style shrinks to; anything longer is truncated |

The fonts are Noto Sans CJK regular and bold (`Face::Sans`, `Face::Bold`); monospaced content (code, Mermaid diagrams) uses the monospaced glyphs of the same family. Bold is used only for titles, the confirm key in the middle of the soft-key bar, buttons, badges and senders.

## 4. Spacing, corner radii, animation

| Name | Value | Usage |
|------|------|------|
| `STATUS_H` | 16 | Status bar height |
| `TITLE_H` | 22 | Title bar height |
| `SOFT_H` | 20 | Soft-key bar height |
| `IME_H` | 18 | IME candidate row height |
| `PAD` | 6 | Screen margin, card padding |
| `GAP` | 3 | Gap between adjacent nodes in body content |
| `SECTION_GAP` | 9 | A section without a title: the gap between groups of rows in a list, a hairline across its middle (the blocks of the Settings home) |
| `SWITCH_W` | 26 | Width of a switch (see "Switch" below) |
| `SWITCH_H` | 16 | Height of a switch, centred vertically in its row |
| `SWITCH_INSET` | 2 | Distance from a switch's knob to the edge of its track (a knob 12 across) |
| `R_S` | 4 | Corner radius of cells, input fields, candidate highlight, small blocks |
| `R_M` | 6 | Corner radius of rows, cards, idle-screen information lines |
| `R_L` | 8 | Corner radius of bubbles, overlays, dialogs |
| `SCROLL_MS` | 140 | Scroll easing (cubic ease-out) |
| `FOCUS_MS` | 100 | The focus highlight sliding between two rows (a fade in grids, [37](37-motion.md) §3) |
| `SWITCH_MS` | 120 | A switch flipping: the knob slides to the other end, the track's color blends along ([37](37-motion.md) §3) |

Pill shapes (badges, toasts, a row of buttons, progress bars, switches) have a corner radius of half their own height.

**Switch** (added 2026-12-15): rows in Settings and the setup wizard that turn something on or off (items with `role: "switch"`, [22](22-developer-api.md) §3; in the frame the item's `switch`, [23](23-renderer-protocol.md) §4) draw a switch at the row's end, like iOS's and Android's, instead of the words "On" and "Off": a round knob in a pill-shaped track. On: an `accent` track, the knob on the right in `bg`; off: a `line` track with a `dim` edge 1 wide, the knob on the left in `dim` (`switch_colors` in `design.rs`). The row's trailing value and badge sit left of the switch. The aspect ratio is Material 3's switch's (26:16); on the 480×640 screen at scale 2 it is 52×32 pixels, on the OnePlus 6T at scale 4.5 it is 117×72 pixels.

## 5. Contrast rules

Computed with the WCAG 2 contrast ratio; the tests in `design.rs` check these on all six themes (and the `accent` and `focus` an accent replaces on six themes × eight accents, §2.1):

| Text | Background | At least |
|------|------|------|
| `fg` | `bg` | 7:1 |
| `fg` | `bar`, `title`, `focus`, `card`, `sheet`, `bub_in`, `bub_out` | 4.5:1 |
| `dim` | `bg`, `card`, `sheet` | 4.5:1 |
| `accent`, `ok`, `warn`, `danger`, `trust` (only for bold text, graphics and color blocks) | `bg` | 3:1 |
| `bg` (text on the selected candidate) | `accent` | 3:1 |
| `ON_DARK` / `ON_DARK_DIM` | `CALL_BG`, `ALARM_BG`, `CHARGER_BG` | 7:1 / 4.5:1 |
| `CHARGER_LINE` (graphics) | `CHARGER_BG` | 3:1 |
| `ok`, `danger`, `warn`, `accent` lifted by `on_black` (charger mode, high contrast on and off) | `CHARGER_BG` | 3:1 (4.5:1 with high contrast) |
| A switch's knob (`bg` on, `dim` off; not text but part of a control) | Its track (`accent` on, `line` off) | 3:1 |
| The edge of a switch's track (`accent` on, `dim` off) | The row under it: `bg`, `focus` | 3:1 |

The switch's two rows are also checked with §5.1's high-contrast text (`switch_contrast_rules`).

Two things were adjusted when this version was finalized: `dim` in the light and retro-green themes was originally only 4.4:1 and 3.5:1, and was darkened to above 4.5:1; chat bubbles, the options menu, the command palette, dialogs and notification banners used to be hard-coded dark colors, so in the light and retro-green themes dark text sat on a dark background and was hard to read; they now all take the theme's `bub_in` / `bub_out` / `sheet`.

### 5.1 High-contrast text

Settings › Accessibility › High-contrast text (the frame's `contrast`, [23](23-renderer-protocol.md) §4) is not another theme but derived from the theme in use (`high_contrast` in `design.rs`): `fg` and `dim` both become the pure black or white farthest from `bg` (white for dark, amber, true black and terminal, black for light and retro green), and `accent`, `ok`, `warn`, `danger` and `trust` are mixed 1/16 at a time towards it until they reach 4.5:1 on `bg`; the surfaces, lines, bubbles and the standby gradient do not change, so turning it on moves nothing. With an accent chosen the accent comes first, then the high contrast (`set_palette`). The tests in `design.rs` check, on all six themes:

| Text | Background | At least |
|------|------|------|
| `fg`, `dim` (pure black or white) | `bg`, `bar`, `title`, `focus`, `card`, `sheet`, `bub_in`, `bub_out` | 7:1 |
| `accent`, `ok`, `warn`, `danger`, `trust` (usable as text) | `bg` | 4.5:1 |
| `bg` (text on the selected candidate) | `accent` | 4.5:1 (the same pair of colours as the row above) |

Bold text (the frame's `bold`) draws every regular text in the bold face, measured bold too; sizes and line heights stay. Colour inversion and colour correction act on the whole picture drawn; they change none of these tables, and an inverted picture is not promised to keep §5 (inversion keeps light against dark, not WCAG's ratios).

## 6. Review

- Screenshots: `make pixel-selftest` draws every selftest step as a PNG (`build/pixel/<形态>/`, where `<形态>` is the form factor), and `make skins` additionally saves a copy placed in a phone body (`build/skins/<形态>/`); review the look from these.
- Large text: Settings › Display and brightness › Large text (also under Accessibility › Seeing, and in the 9-key phones' setup wizard) has three steps, off, large and larger: the frame carries no `zoom`, `zoom: 1.2` or `zoom: 1.4` (the two values are `ui.LargeTextZooms`), and phone-paint draws the whole frame at that scale; text, line height, margins, the status bar and the bottom bar all grow together, the proportions and line-breaking rules stay the same, and fewer lines fit on screen (the 240×320 9-key screen is 171×229 logical pixels at larger); the layout report changes accordingly, and the Shell's scrolling, visible range and touch coordinates adjust with it (like the "display size" setting on phones, rather than enlarging only the font and squeezing it into the original line height). Text that does not fit is cut with "…" as always (phone-paint's `fit`); what must be read whole wraps: a dialog's permission purposes and its note (the PIN's tries left, say) wrap inside the dialog, a dialog's choices go one under another, each as wide as the dialog, where one does not fit beside the others, and the hint at the bottom of the standby and lock screens takes a second line, broken at a " · ", where one line does not hold it, the notification lines and the progress bar moving up (as on the 9-key screen at larger; phone-paint's unit tests `a_dialogs_items_and_note_wrap_inside_it`, `a_dialogs_choices_go_one_under_another_where_they_do_not_fit` and `the_standby_hint_wraps_between_its_parts`). Since 2026-12-19 these are read whole too ([23](23-renderer-protocol.md) §4): the lines of the system's dialogs saying who asks and for whom (the permission dialog's 「「小程序」中的「晨光咖啡点餐」」 and 「请求使用（授权给「小程序」）：」, the security check's 「应用：…（com.…）」 and 「来源：…（由该应用承载）」) wrap before the system's words, never inside an app's name or at its start, a name too long for a line cut in its middle with its end kept; the two lines under the scan and capture viewfinders; an emergency alert's text; menus such as the standby card wallet, an entry wrapping onto at most 3 lines (a longer one keeps one line, scrolling when selected); rows marked `wrap` (the notification center's notifications, the pay sample's 「转账给 13800000000」); a dialog that does not fit first grows wider and tighter, never covering the soft-key bar, before its own lines give way (the anti-theft lock's 「它原来登录着 Kario 账号…」 paragraph is drawn whole on the three form factors; on the screen after a code was sent, with its 「仍然锁在……上」 "Still locked to …" note, bar-qwerty at larger text still has no room for it by estimate, and the paragraph's end gives way, ending in "…": reading all of it there needs a dialog body that scrolls, **not implemented**). Still cut: Settings' list subtitles (by design: what does not fit on a line is on the page the row opens), lines quoting an app's name without `spans` (the pay page's item and developer, an incoming call), the small menu beside a row. The case 「大字号」 (Large text) captures Settings' Display and brightness page (`91-large-text-settings` at large, `91-larger-text-settings` at larger) and the idle screen at larger (`91-large-text-idle`), and the elderly day's cases all run at larger. The character grid of the text UI does not change; phone-gui is only used for comparison and does not handle `zoom`.
- Six themes: the selftest takes its screenshots in the default theme; the case 「四套主题的截图」 (Screenshots of the four themes) switches the theme in Settings to light, retro green, amber and dark in turn, 「纯黑和终端主题的截图」 (Screenshots of the true black and terminal themes) to true black, terminal and back to dark, and for each captures the idle screen, the main menu and the Settings home page (`90-theme-<主题>-<界面>.png`, where `<主题>` is the theme and `<界面>` the screen).
- Appearance (§8): the case 「外观」 (Appearance) captures the Appearance page with its preview (`93-appearance.png`), the preview drawing Light while the focus is on it (`93-appearance-preview.png`; the page itself still dark), the pink accent (`93-accent-pink.png`), the flip clock on the animated wallpaper (`93-clock-flip.png`; a snapshot draws the animated wallpaper where it starts), the main menu's round icons (`93-icons-round.png`), an options menu over the blurred Effects page (`93-blur-menu.png`), the dial on one colour (`93-clock-analog.png`), the old Minimal's standby screen (`93-preset-minimal.png`: with no presets any more, true black, tinted icons, a one-colour wallpaper, the time alone and No effects chosen one by one, the same as the old snapshot) and the preview drawing the blur and the animated wallpaper while the focus is on All effects (`93-effects-preview.png`). Snapshots cannot catch transitions, springs, parallax and the animated wallpaper moving; `PAINT_LOOKS=<dir> cargo test --release appearance_looks -- --ignored` draws each as PNGs into that directory (a transition at 30% and 60% of its way, drawn the CPU's way), and the review looks at those ([37](37-motion.md) §4).
- Accessibility: the case 「辅助功能·视觉」 (Accessibility: seeing) captures the Settings page with high-contrast text, bold text, colour inversion and the deuteranomaly correction on together (`93-a11y-seeing.png`), 「辅助功能·放大」 (Accessibility: magnifier) the Settings page magnified 2× (`93-a11y-magnifier.png`). By default (all of them off) the picture does not change by a byte.

## 7. Not implemented

| Item | Notes |
|------|------|
| GPU rendering | GPU composition and rasterisation are implemented and optional, the CPU still drawing by default (every board's `paint_gpu` is `off`, [42](42-gpu-rendering.md)); both have been used on the OnePlus 6T's Adreno 630 (report 009, 2026-11-28). What is left is passing video through as dmabuf (R21, [23](23-renderer-protocol.md) §9) |
| Appearance's GPU ways | Composed on the GPU, parallax and the blur under a rising menu are drawn too, each step byte for byte the CPU's (2026-12-17, tested on Mesa's llvmpipe, [37](37-motion.md) §4), **not tried on a phone**. Zoom and the 3D flip differ between the two ways: on the GPU a true scaling and perspective, on the CPU a look-alike ([37](37-motion.md) §4) |
| Appearance on a phone | Every Appearance option, the six themes and the eight accents, the three effects levels and the preview have been drawn on the developer machine only (Rust and Go unit tests, selftest snapshots), **not tried on a phone**; how much true black saves on an OLED screen is **not measured** |
| Switch overshoot, press squash | With Animations › Springy only: a switch's knob sliding on the spring past its end (inside the track) and back, 180 ms; while OK is held, the row, tile, menu entry or button it confirms drawn 4% smaller about its middle (the layout stays), springing back as OK goes up ([37](37-motion.md) §4): Rust unit tests ✓, the GPU's steps the CPU's (tested on Mesa's llvmpipe), **not tried on a phone** |

## 8. Appearance

Settings › Display and brightness › Appearance opens the Appearance page (`apps/settings/appearance.go`). Each option is its own (§8.1): a theme changes the colours alone, keeping the accent, the effects, large text and the standby screen and icons; the effects have three levels (§8.2), and a level sets only the effects that cost battery, never the theme or anything else. A preview at the top of the page (§8.4) draws a theme or an effects level as soon as the focus is on it; OK changes to it. The Display page's row is called "Appearance" (外观), with the current theme's name on its right and the subtitle "Accent colour, icons, clock, wallpaper and effects" saying what else is there; its ID is still `theme` (`settings.set`'s key). In the command palette "Settings · Appearance" (设置 · 外观) and the old "Settings · Theme" (设置 · 主题) both go to that row (two commands in the manifest, both with the deep link `theme`; `TestMenuCommands` requires a command of another ID to be named as a heading of the page the row opens). The choices are kept in the Shell's settings (the keys in `ui/display.go`; `settings.set` takes the index in the list) and outlive a restart; the Shell puts those beyond the theme into the frame's `appearance` ([23](23-renderer-protocol.md) §4). While all are the defaults the frame has none, and the picture is the same as before byte for byte (test `appearance_at_its_defaults_draws_as_none`).

The Appearance page, top to bottom: the preview and a line under it (§8.4); under "Theme" (主题) the six themes, the one in use marked "Current", the focus on it as the page opens, OK changing to the one the focus is on; the note "The system and every app change colour together; web pages and photos stay as they are"; under "Besides the theme" (主题之外) the accent (left and right change it at once), "Effects" (特效; the level now or "Custom" on its right, OK opening the Effects page), large text (the same row as on the Display page) and "Standby screen and icons" (待机界面和图标; the clock, wallpaper and icons as they are in its subtitle, OK opening that page); last the note "A theme keeps your accent, effects, text size and styles". The Effects page: the preview, the three levels, and under "Each effect" (逐项设置) Animations (the same row as on the Display page), page transitions, blur behind menus and parallax. The Standby screen and icons page: the preview, the wallpaper and clock styles under "Standby screen" (待机界面) and the icon style under "Main menu" (主菜单).

### 8.1 Each option

On the Appearance page are the theme, the accent and large text (§6); on the Effects page Animations, page transitions, blur behind menus and parallax; on the Standby screen and icons page the wallpaper, clock and icon styles.

| Option | Choices (the first the default) | Notes |
|------|------|------|
| Theme | Dark, light, retro green, amber, true black, terminal | §2, §2.2 |
| Accent colour | The theme's own, blue, teal, green, yellow, orange, red, pink, purple | §2.1; high-contrast text is derived as usual (§5.1) |
| Icon style | Square tiles, round, tinted with no tile | The icons of the main menu and other grids; the third has no tile, the icon itself coloured |
| Wallpaper style | Photo or gradient, one colour, animated | The standby screen's background without a photo; with one colour or animated chosen a photo is not shown but kept, and used again when the first is chosen again |
| Clock style | Large digits, flip cards, dial, the time alone | The standby clock; the dial shows digits as before where the time has no hours and minutes to read; "the time alone" is a size smaller, without the operator, the date dimmed |
| Parallax | Off, on | The wallpaper moves less than the page as a page is pushed from or popped to the standby screen (only while page transitions slide) |
| Animations | Standard, reduced, off, springy | The same row as on the Display page ([37](37-motion.md) §3); springy: the focus, pages, menus and switches' knobs ease past the end and back, within a time cap, and what OK confirms squashes slightly while it is held (§7) |
| Page transitions | Slide, fade, zoom, 3D flip | Pages pushed and popped, apps opened and closed |
| Blur behind menus | Off, on | The page under the options menu, the command palette and dialogs blurred instead of dimmed; a choice row's little menu (never dimmed), scanning, the camera, pickers, incoming calls and alarms are not blurred |

With Animations reduced or off (an accessibility choice), or the battery saver in force, what moves (springs, parallax, the animated wallpaper, every transition) stays still, and the battery saver turns the blur off too ([37](37-motion.md) §4). The screen reader works as before: Appearance changes colours, drawing and motion, never the nodes or what is read aloud. High-contrast text is derived as usual on all six themes in every accent (§5.1, test `accents_keep_the_contrast_rules`). Bold text, colour inversion and correction and the magnifier combined with Appearance's choices are **not verified**.

### 8.2 The three effects levels

| Level | Sets | About a day of light use |
|------|------|------|
| No effects | Springs, blur and parallax off, pages sliding; an animated wallpaper back to the photo or gradient, one colour kept. The level every phone starts at | 0 |
| Some effects | Springs, blur behind menus and parallax on, pages sliding; the wallpaper as with No effects | 0.8 mAh |
| All effects | Those and the animated wallpaper | 2.8 mAh, and about 17 mAh for each hour the standby screen shows |

A level sets these five alone: whether Animations is springy, page transitions, whether the wallpaper is animated, blur and parallax (`ui.EffectsAt`); the theme, the accent, the icons, the clock and the text size stay (test `TestAppearanceEffects`). With Animations reduced or off a level leaves them so (the accessibility choice comes first), and the level still counts as current. All three levels slide pages, which parallax and springy transitions both need; fade, zoom and the 3D flip are one's own choice. Where the five match no level, the Appearance page's Effects row says "Custom" on its right, no level on the Effects page is marked "Current", and under the levels a line says "Custom: the effects below as you set them". The level is not kept on its own but worked out from the five (`ui.EffectLevel`; `settings.set effects` only sets the five at once), so the two can never disagree.

Here there used to be three presets (Classic, Minimal, Vivid), each setting the theme and every option at once: Classic and Vivid both changed a theme one had picked back to dark, Minimal to true black (the owner's finding on report 019, 2026-12-23: the presets and the theme were coupled). Now no combination sets the theme along with the rest, and what is left of the presets is the three effects levels; the old combinations can all be chosen one by one: Classic is dark, every option at its default and No effects, Minimal true black, tinted icons, a one-colour wallpaper, the time alone and No effects, Vivid the purple accent, round icons, flip cards and All effects. A preset was never kept (the settings keep each option), so an update has nothing to move: a phone that chose one keeps every option, looks the same, and is at the effects level of its preset's effects (Minimal and Classic at No effects, Vivid at All effects; tests `TestAppearanceOldPresets` in `shell` and in `apps/settings`). The words Vivid, Minimal and Classic are gone from Settings and the command palette.

### 8.3 The battery warnings

Turning on an effect that costs battery shows a toast "Uses more battery: about X mAh a day with light use", and while it is on its row's subtitle says the same; the animated wallpaper's adds "N mAh for each hour the standby screen shows" (17 mAh); choosing Some effects shows the 0.8 mAh of all together, All effects the 2.8 mAh with the animated wallpaper's addition, and the levels' subtitles give those numbers too. Choices that cost nothing (theme, accent, icons, clock, one-colour wallpaper, standard animations, No effects) show none. The numbers are `ui/display.go`'s `Cost*MAh`; how they were measured and worked out is in [37](37-motion.md) §4.1: frame times measured on the developer machine, scaled to the phone's CPU and the counts of light use, **not tried on a phone**.

### 8.4 The preview

At the top of the Appearance, Effects and Standby screen and icons pages is a small picture (the canvas node `preview`, `apps/settings/preview.go`) of four panels side by side, each a screen as it looks: a list page (the status bar, the title bar, some rows, the focused one in the focus colour with the accent's bar); the same page under a dialog (dimmed, blurred with blur behind menus on; the dialog with its edge, title, text, Cancel and an accent OK); the standby screen (the wallpaper and clock styles); the main menu (four icons, the focused one in an accent frame). The colours are phone-paint's: each theme's are the tables of §2 (test `TestPreviewColoursAreTheDocs` checks them one by one against the Chinese and English tables), and the accent, focus, dimming, blur and wallpaper are mixed with phone-paint's amounts and arithmetic (§2.1's derivation, `accented`, `FOCUS_TINT`, `DIALOG_SCRIM`, `BLUR_TINT`, `WALL_TINT`, `WALL_GLOW`, `ICON_TINT`). Text is drawn as short bars (a canvas has no text); with large text the bars are thicker and longer. A photo wallpaper is drawn as a stand-in landscape (sky and hills), not one's photo. Springs, parallax and transitions move, so the preview does not draw them, and the Effects page says so.

The line under the preview says what it draws: "This is how it looks now" as a rule; with the focus on a theme not in use it draws that theme and says 「「浅色」的样子：按 OK 使用」 (How “Light” looks: OK uses it); on the Effects page, with the focus on a level not in use, it draws that level (the blur, the animated wallpaper) and says 「「全部特效」的样子：按 OK 使用」 (How “All effects” looks: OK uses it). It only draws: the settings and the frame stay as they are until OK, and once the page is gone back from the preview is back to how it looks now. The Shell tells the app where the focus moves: a page with `view_focus` gets a `view` event with `focus` each time the focus moves (sent once it has stayed 100 ms, so a held arrow key does not send one per row, [22](22-developer-api.md) §5). The accent, large text and the Standby screen and icons page's choices take effect as left or right changes them, the whole UI showing them, and the preview follows. The screen reader reads the preview as "Preview", "picture", and the line under it as usual.

The canvas is 80 by 16 units, scaled to the screen's width: phone-paint draws it 228×46 pixels on the 240×320 T9 screen (bar-t9: ref-t9 and the flip's inner screen), 308×62 on the 320×240 landscape QWERTY (bar-qwerty: ref-qwerty) and 488×98 on the 500×220 communicator; in the text UI (TUI) it is 4 lines of half-block cells as wide as the screen, every other row of units sampled. On the T9 screen a page's body is 262 pixels high, and the preview, the line under it, "Theme" and the six themes just about fit on it (by phone-paint's row heights), the preview staying in sight as the focus goes through the six; they fit in the text UI too. The landscape QWERTY's body is only 182 pixels, with room for two or three rows under the preview: past the fourth theme the list scrolls up and the preview with it; the communicator's body is 162 pixels, the preview taking most of it, and past the second theme most of the preview scrolls away. The Effects page's three levels have two lines each: on the landscape QWERTY the third, 「全部特效」 (All effects), is about at the bottom edge, so with the focus on it the page scrolls up about 20 pixels and the top of the preview goes off (estimated by phone-paint's row heights); on the communicator most of the preview scrolls away past the first level. Pinning the preview at the top, or drawing it smaller on short landscape screens, needs the renderers' support and is in [48](48-app-todo.md). The flip's outer display (a 144×168 monochrome memory LCD) shows the time, the status, incoming calls and alarms alone, never Settings, so it has no preview; with the lid open it is blank.

What the preview cannot draw: high-contrast text, bold text, colour inversion and correction (they work as always on the real UI; the preview draws the theme's own colours). All of this has been drawn on the developer machine only (unit test `TestPreviewDraws`, selftest snapshots), **not tried on a phone**.

## 9. The choice row: picking one of a few values beside a row

The owner's feedback of 2026-12-23 (release 019): 「设置时弹出选项的设计不错，你可以适当推广」 ("the options that pop up in Settings are a good design; use them more where it fits"). Picking one of a few values, the system and apps do this:

- **When**: a setting or a field of at most 8 values (`ui.ChoiceMenuMax`), each said in a few words, in force once chosen with no confirmation (how soon to lock, repeat, a reminder, the address book to save to). Many values, ones to search, or ones that each need explaining or a confirmation once chosen: a page; a choice to read a paragraph about first, or a dangerous one: a dialog.
- **Look**: the row has its name and the value in force (at its end; on a second line where the value is long). OK or a tap opens the list of values by the row: below it, above it where it does not fit below and more fits above; at the row's right end, as wide as its widest entry (at least four tenths of the row, at most all of it); without a title, the page not dimmed, the row still showing (phone-paint's `popover`). Its ground is `sheet` with a thin `line` border, its text and selection those of the Options menu: no new colour or size. The value in force has 「✓ 」 in front and is selected when it opens.
- **Keys and touch**: as in the Options menu: ↑↓ move, OK picks, Back closes, a value's shortcut key picks it where it has one (1, 2, 3 in Contacts' "Save to"), a tap on an entry picks it, a tap outside closes; the menu key opens the whole Options menu (the values, then "This page" and "System").
- **Where it does not fit**: only the entries that fit beside the row are drawn (at least one), following the selected one; where the row is not on the screen it is drawn at the bottom, as the Options menu is. So too on the 9-key screen at Largest text (171×229 logical pixels), an entry too long being cut; how it looks on that screen is **not captured in a snapshot** and **not tried on a phone**.
- **The text UI and phone-gui**: at the bottom, the same keys.
- **The flip's outer display**: never; it shows only the system's pictures (time, calls, notifications).
- **SDKs**: Go's `sdk.Choices` / `sdk.ChoiceRow` / `sdk.ChoicePage`, KarioUI's `Choice` ([22](22-developer-api.md) §9.7); with more than 8 values they give a page instead, the one in force ticked. Where it is used and where not yet: [22](22-developer-api.md) §9.7 and [48](48-app-todo.md).
