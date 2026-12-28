// phone-paint is our own renderer for the renderer slot (phone.frame/1,
// 23-renderer-protocol.md), written without Slint: tiny-skia for shapes and
// images, ab_glyph for text. Headless (--headless) it draws on request and
// writes PNG snapshots; otherwise it drives the panel through DRM/KMS and
// reads the keyboards through evdev.

mod bench;
mod canvas;
mod design;
mod drag;
mod effects;
mod frame;
mod gbm;
mod gesture;
mod gpu;
mod i18n;
mod input;
mod keygate;
mod kms;
mod layers;
mod lid;
mod look;
mod morph;
mod motion;
mod node;
mod outer;
mod pace;
mod paint;
mod perf;
mod play;
mod raster;
mod reflow;
mod scan;
mod seccomp;
mod skin;
mod sound_switch;
mod surfaces;
mod timing;
mod touch;
mod warm;

use std::collections::VecDeque;
use std::io::{BufRead, Write};
use std::sync::mpsc;
use std::time::{Duration, Instant};

use serde::Deserialize;

use input::Event;

const PROTO: &str = "phone.frame/1";

#[derive(Deserialize)]
struct Msg {
    t: String,
    #[serde(default)]
    name: String,
    #[serde(default)]
    proto: String,
    #[serde(default)]
    device: Option<frame::Device>,
    #[serde(default)]
    echo: bool,
    /// The side channel's file descriptor (hello): media surfaces.
    #[serde(default)]
    side_fd: Option<i32>,
    /// power: the panel on or off.
    #[serde(default)]
    on: Option<bool>,
    /// hello: say what each frame took ("drawn"), for the performance
    /// timeline; headless only.
    #[serde(default)]
    timing: bool,
    /// rate: the refresh rate phone-displayd chose.
    #[serde(default)]
    hz: u32,
    /// memory: the Shell's memory level, "fine", "tight" or "low".
    #[serde(default)]
    level: String,
    /// fps: the most frames a second the shell allows, 0 none.
    #[serde(default)]
    max: u32,
    /// hello: the file the numbers of perf.rs go to, when asked ("stats")
    /// and at the end.
    #[serde(default)]
    stats: String,
    /// hello: the Shell answers the renderer's own "stats" with one
    /// carrying its GPU's time (`gpu`).
    #[serde(default)]
    gpu_time: bool,
    /// stats: what the kernel counts of this renderer's GPU use, as the
    /// Shell read it (perf::gpu_time).
    #[serde(default)]
    gpu: Option<serde_json::Value>,
    /// touch (headless): a finger's phase and where it is (logical pixels),
    /// and when: ms into its gesture from the down, as the finger made it
    /// (none: when it is taken).
    #[serde(default)]
    phase: String,
    #[serde(default)]
    x: f32,
    #[serde(default)]
    y: f32,
    #[serde(default)]
    ms: Option<f64>,
    /// alive: the ask's number, answered back.
    #[serde(default)]
    n: u64,
}

/// A touch on the frame for the Shell (23-renderer-protocol.md §3): the
/// finger's phase and where it is, in logical pixels of the frame (a tenth
/// of one is enough), at its coming down what is under it, the
/// touchscreen's number in "input" (dev; 0, none: played, not a device's),
/// and the report's time after the finger's down (ms, whole milliseconds:
/// an older Shell reads `ms` as a whole number and drops a line with
/// another).
fn touch_msg(dev: u32, phase: &str, x: f32, y: f32, hit: Option<&paint::Hit>, ms: Option<u64>) -> serde_json::Value {
    let tenth = |v: f32| (v * 10.0).round() / 10.0;
    let mut m = serde_json::json!({"t": "touch", "phase": phase, "x": tenth(x), "y": tenth(y)});
    if let Some(h) = hit {
        m["hit"] = h.json();
    }
    if dev != 0 {
        m["dev"] = dev.into();
    }
    if let Some(ms) = ms {
        m["ms"] = ms.into();
    }
    m
}

/// A down's `hit` said on the inset rows (Renderer::on_frame).
fn on_inset(m: &mut serde_json::Value) {
    if let Some(h) = m.get_mut("hit").and_then(|h| h.as_object_mut()) {
        h.insert("inset".into(), true.into());
    }
}

/// A time in whole milliseconds, rounded.
fn whole_ms(d: Duration) -> u64 {
    u64::try_from(d.as_micros().saturating_add(500) / 1000).unwrap_or(u64::MAX)
}

/// A finger's down as it goes to the Shell says its age (whole
/// milliseconds): how long before now it was reported, `at` on the
/// monotonic clock of perf::Stamp. The Shell dates the down by it, not by
/// when this loop got round to the report: a late down delays no long
/// press, and a dialog that rose since takes no answer from the finger.
fn aged(m: &mut serde_json::Value, at: Duration) {
    if m["phase"] == "down" {
        m["age"] = whole_ms(perf::mono().saturating_sub(at)).into();
    }
}

/// The finger the Shell was told of on each touchscreen (its number), where
/// it was last said to be (logical pixels), and when its down was reported
/// (the monotonic clock of perf::Stamp), which each report's `ms` counts
/// from. Each is followed on its own: the Shell drops the touches of one
/// plugged in while the phone is locked, and its finger must not end or
/// hide the phone's own.
type Touching = std::collections::BTreeMap<u32, (f32, f32, Duration)>;

/// What the Shell is told of touchscreen dev's report at (x, y), logical
/// pixels of the frame as drawn (Large text's too), made at `at` (the
/// kernel's time where it gave one, perf::event_time), said as the time
/// after the down's: the Shell times a tap or a long press by the finger,
/// not by when this loop got round to each report. Coming down, the finger
/// is on what state was last drawn with: in a scroll or a glide, the step
/// the panel shows. A dark panel takes no touch (the Shell lights the
/// screen for keys only), nor one under the magnifier, where what is under
/// the finger is not where the frame has it (takes).
#[allow(clippy::too_many_arguments)]
fn touched(dev: u32, phase: touch::Phase, x: f32, y: f32, at: Duration, takes: bool, state: &paint::State, touching: &mut Touching) -> Option<serde_json::Value> {
    let since = |down: Duration| Some(whole_ms(at.saturating_sub(down)));
    match phase {
        touch::Phase::Down if takes => {
            touching.insert(dev, (x, y, at));
            Some(touch_msg(dev, phase.name(), x, y, Some(&paint::hit(state, x, y)), Some(0)))
        }
        // At most one a logical pixel the finger moves.
        touch::Phase::Move => {
            let f = touching.get_mut(&dev).filter(|f| (x - f.0).abs() >= 1.0 || (y - f.1).abs() >= 1.0)?;
            (f.0, f.1) = (x, y);
            Some(touch_msg(dev, phase.name(), x, y, None, since(f.2)))
        }
        touch::Phase::Up | touch::Phase::Cancel => touching.remove(&dev).map(|(_, _, down)| touch_msg(dev, phase.name(), x, y, None, since(down))),
        _ => None,
    }
}

/// Whether a finger coming down is taken (`touched`'s takes): the panel lit,
/// showing the frame, and the frame not magnified.
fn takes_touch(lit: bool, shown: bool, f: &frame::Frame) -> bool {
    lit && shown && look::Look::of(f).zoom <= 0.0
}

fn proto_major(p: &str) -> Option<u32> {
    p.strip_prefix("phone.frame/")?.split('.').next()?.parse().ok()
}

fn send(v: &serde_json::Value) {
    let mut out = std::io::stdout().lock();
    let _ = writeln!(out, "{v}");
    let _ = out.flush();
}

/// The frame's scale: Settings › Large text draws everything bigger on the same panel.
fn zoomed(scale: f32, f: &frame::Frame) -> f32 {
    if f.zoom > 0.0 { scale * f.zoom } else { scale }
}

/// The mouse pointer, in panel pixels: shown from the first move until a
/// key is typed. While shown, the frame under it is kept so that moving it
/// redraws only the arrow, at most once a period of the panel.
struct Pointer {
    x: f32,
    y: f32,
    shown: bool,
    under: Option<tiny_skia::Pixmap>,
    drawn: Instant,
    due: bool,
}

/// How much sooner than steps took lately the next is drawn: the loop wakes
/// a little late, and a step can take longer than the last.
const STEP_LEAD: Duration = Duration::from_millis(2);

/// A transition on the panel (37-motion.md §3), stepped from the loop a
/// period at a time while messages keep coming in; a frame drawn meanwhile
/// becomes its new picture, or takes over from it (`Renderer::show_frame`).
struct Run {
    plan: motion::Plan,
    progress: motion::Progress,
    /// The screen it leaves (Back to that turns it round), the panel of
    /// the frame before it (a menu sinking), and where the page grows out
    /// of or shrinks back into (a launcher's tile).
    from: String,
    before: Option<(motion::Panel, f32, bool)>,
    grow: Option<motion::Panel>,
    /// The page under the one sliding is the standby screen (its wallpaper
    /// may lag, motion::Plan::Parallax); the page goes home by the swipe up
    /// from the bottom edge (motion::home_to).
    idle: bool,
    home: bool,
    /// On the CPU path the old picture, what the steps take of the two
    /// pictures unchanged (`motion::Plan::made_over`), and the step last drawn;
    /// on the GPU the old picture is `gpu::Pic::Kept`.
    old: Option<tiny_skia::Pixmap>,
    made: Vec<u8>,
    out: Option<tiny_skia::Pixmap>,
    /// On the GPU what is behind its pictures is there for its plan
    /// (behind_on_gpu): put before its first step and when `made` would be
    /// made again.
    behind: bool,
    /// What the next step hands over: the rows its steps change, then what
    /// a frame it carried changed beside them; whether none of it is on the
    /// panel yet, and whether the next is compared whole (the first, or one
    /// after a frame that changed the plan).
    damage: Vec<kms::Rect>,
    first: bool,
    whole: bool,
}

/// The pictures a transition kept: what a CPU one holds at once, so all
/// the next takes (the old picture, the step drawn, and `made`: a dimmed
/// page or a scrim, kept empty for a panel dropping). Let go of with the
/// panel off (`Renderer::release`).
const SPARE: usize = 3;

/// Memory for a picture of len bytes, a transition's left where one is
/// that size; what it had in it is still there.
fn spare(spare: &mut Vec<Vec<u8>>, len: usize) -> Vec<u8> {
    spare.retain(|b| b.capacity() >= len);
    spare.pop().unwrap_or_else(|| Vec::with_capacity(len))
}

/// A picture the size of `like`, in spare memory: a copy of it if `copy`,
/// else whatever was there (a step writes every pixel).
fn spare_pixmap(sp: &mut Vec<Vec<u8>>, like: &tiny_skia::Pixmap, copy: bool) -> tiny_skia::Pixmap {
    let mut b = spare(sp, like.data().len());
    if copy || b.len() != like.data().len() {
        b.clear();
        b.extend_from_slice(like.data());
    }
    tiny_skia::IntSize::from_wh(like.width(), like.height()).and_then(|size| tiny_skia::Pixmap::from_vec(b, size)).unwrap_or_else(|| like.clone())
}

/// What paint draws under what a transition moves apart from its two
/// pictures, w x h (motion::Plan::made_over): under a page sliding over
/// the standby screen with parallax its wallpaper alone; under a panel
/// rising over a page the frame blurred, that on a clear picture.
fn behind_for(plan: &motion::Plan, st: &paint::State, (w, h): (u32, u32), s: f32, fonts: &'static canvas::Fonts) -> Option<tiny_skia::Pixmap> {
    match plan {
        motion::Plan::Parallax { .. } => paint::idle_backdrop(st, w, h, s, fonts),
        motion::Plan::Panel { kind: motion::Kind::Rise, .. } => paint::backdrop_layer(st, w, h, s, fonts),
        _ => None,
    }
}

/// What a CPU transition's steps take of its two pictures and what is
/// behind them (motion::Plan::made_over), into `into`.
#[allow(clippy::too_many_arguments)]
fn made_for(plan: &motion::Plan, into: Vec<u8>, old: &tiny_skia::Pixmap, new: &tiny_skia::Pixmap, st: &paint::State, s: f32, fonts: &'static canvas::Fonts) -> Vec<u8> {
    let behind = behind_for(plan, st, (new.width(), new.height()), s, fonts);
    plan.made_over(into, old.data(), new.data(), behind.as_ref().map(|b| b.data()), new.width() as usize)
}

/// Puts on the GPU what is behind a transition it composes (behind_for),
/// drawn only where it is not there yet: the page blurred is the same
/// picture while its key is.
fn behind_on_gpu(g: &mut gpu::Gpu, plan: &motion::Plan, st: &paint::State, size: (u32, u32), s: f32, fonts: &'static canvas::Fonts) -> Result<(), String> {
    let key = match plan {
        motion::Plan::Panel { kind: motion::Kind::Rise, .. } => paint::backdrop_key(st),
        _ => None,
    };
    g.put_behind(key, || behind_for(plan, st, size, s, fonts))
}

/// Hands the heap's free pages back to the kernel: glibc keeps what was
/// freed for the next allocation. Elsewhere (musl) nothing.
fn trim() {
    #[cfg(all(target_os = "linux", target_env = "gnu"))]
    // SAFETY: malloc_trim takes the allocator's own locks and only gives
    // back pages no allocation uses.
    unsafe {
        libc::malloc_trim(0);
    }
}

/// A clear picture of width × height (as `Canvas::new` starts one), in
/// spare memory.
fn spare_clear(sp: &mut Vec<Vec<u8>>, width: u32, height: u32) -> Option<tiny_skia::Pixmap> {
    let len = width as usize * height as usize * 4;
    let mut b = spare(sp, len);
    b.clear();
    b.resize(len, 0);
    tiny_skia::IntSize::from_wh(width, height).and_then(|size| tiny_skia::Pixmap::from_vec(b, size))
}

/// A picture's memory, done with, for the next.
fn give_back(sp: &mut Vec<Vec<u8>>, b: Vec<u8>) {
    if sp.len() < SPARE && b.capacity() > 0 {
        sp.push(b);
    }
}

impl Run {
    /// The bytes of its pictures.
    fn bytes(&self) -> usize {
        [&self.old, &self.out].into_iter().flatten().map(|p| p.data().len()).sum::<usize>() + self.made.capacity()
    }

    /// Its pictures' memory, for the next (`Renderer::spare`).
    fn leave(self, sp: &mut Vec<Vec<u8>>) {
        let pics = [self.old, self.out].into_iter().flatten().map(|p| p.take());
        for b in pics.chain([self.made]) {
            give_back(sp, b);
        }
    }
}

/// Puts the frame just drawn on the panel, with the pointer over it when
/// shown; `changed`: where it differs from the picture on the panel, if
/// known; `moved`: a transition's steps were on the panel (its frame,
/// composed already, goes back on). With the GPU the layers are composed
/// first; if that fails, the CPU path takes the panel back for good and
/// true says the frame must be drawn again.
#[allow(clippy::too_many_arguments)]
fn present(d: &mut kms::Display, gpu: &mut Option<gpu::Gpu>, layers: &mut layers::Layers, changed: Option<&[kms::Rect]>, s: f32, fonts: &'static canvas::Fonts, p: &mut Pointer, moved: bool) -> bool {
    p.under = None;
    if let Some(g) = gpu.as_mut() {
        let res = (|| -> Result<(), String> {
            let fresh = g.compose(layers)?;
            if fresh || moved || p.shown || g.restyled() {
                show_gpu(d, g, g.shown(), s, fonts, p)?;
            }
            Ok(())
        })();
        return res.is_err_and(|e| give_up(d, gpu, layers, fonts, e));
    }
    show_cpu(d, layers.screen(), changed, s, fonts, p);
    false
}

/// A picture onto the panel through the dumb buffers, with the pointer
/// over it when shown (the picture kept under it for `repoint`).
fn show_cpu(d: &mut kms::Display, pm: &tiny_skia::Pixmap, changed: Option<&[kms::Rect]>, s: f32, fonts: &'static canvas::Fonts, p: &mut Pointer) {
    p.under = None;
    if !p.shown {
        d.show(pm, changed);
        return;
    }
    p.under = Some(pm.clone());
    let mut cv = canvas::Canvas::over(pm.clone(), s, fonts);
    paint::pointer(&mut cv, p.x / s, p.y / s);
    (p.drawn, p.due) = (Instant::now(), false);
    d.show(&cv.pm, None);
}

/// The pointer on a picture of its own, its tip PAD pixels in, for the GPU
/// to lay over the screen; and where that picture's corner goes.
fn arrow(p: &Pointer, s: f32, fonts: &'static canvas::Fonts) -> Option<(tiny_skia::Pixmap, (i32, i32))> {
    const PAD: f32 = 4.0;
    let pm = tiny_skia::Pixmap::new((13.0 * s + 2.0 * PAD).ceil() as u32, (20.0 * s + 2.0 * PAD).ceil() as u32)?;
    let mut cv = canvas::Canvas::over(pm, s, fonts);
    paint::pointer(&mut cv, PAD / s, PAD / s);
    Some((cv.pm, ((p.x - PAD).round() as i32, (p.y - PAD).round() as i32)))
}

/// A GPU screen picture onto the panel, with the pointer when shown.
fn show_gpu(d: &mut kms::Display, g: &mut gpu::Gpu, which: gpu::Pic, s: f32, fonts: &'static canvas::Fonts, p: &mut Pointer) -> Result<(), String> {
    let pointer = if p.shown { arrow(p, s, fonts) } else { None };
    if p.shown {
        (p.drawn, p.due) = (Instant::now(), false);
    }
    g.show(d, which, pointer.as_ref().map(|(pm, at)| gpu::Arrow { pm, at: *at }))
}

/// The GPU failed on the way: the panel goes back to the dumb buffers and
/// the CPU path, the layers start again (the next frame is drawn whole).
fn give_up(d: &mut kms::Display, gpu: &mut Option<gpu::Gpu>, layers: &mut layers::Layers, fonts: &'static canvas::Fonts, e: String) -> bool {
    eprintln!("phone-paint: gpu: {e}; drawing on the CPU from now on");
    if let Some(g) = gpu.take() {
        g.close(d);
    }
    let (w, h) = layers.size();
    *layers = layers::Layers::new(w, h, fonts);
    true
}

/// The magnifier's picture of a frame (Settings › Accessibility), None
/// while it is off: the frame drawn again zoomed (its text sharp at the
/// zoomed scale, not a picture scaled up) and cut around the focus. live:
/// for the panel (secure pictures shown), else a snapshot.
#[allow(clippy::too_many_arguments)]
fn magnified(width: u32, height: u32, s: f32, fonts: &'static canvas::Fonts, f: &frame::Frame, st: &mut paint::State, live: bool) -> Option<tiny_skia::Pixmap> {
    let z = look::Look::of(f).zoom;
    if z <= 0.0 {
        return None;
    }
    let mut cv = canvas::Canvas::new((width as f32 * z).round() as u32, (height as f32 * z).round() as u32, s * z, fonts);
    cv.mask_secure = !live;
    paint::draw(&mut cv, f, st);
    Some(look::crop(&cv.pm, look::window((width, height), s, z, cv.focus_box), width, height))
}

/// What the panel shows of a frame drawn as pm: pm itself (None), or with
/// Settings › Accessibility's magnifier or colour filters on, the
/// magnifier's picture (`magnified`), recoloured.
#[allow(clippy::too_many_arguments)]
fn looked(pm: &tiny_skia::Pixmap, width: u32, height: u32, s: f32, fonts: &'static canvas::Fonts, f: &frame::Frame, st: &mut paint::State, live: bool) -> Option<tiny_skia::Pixmap> {
    let look = look::Look::of(f);
    if look.plain() {
        return None;
    }
    let mut out = magnified(width, height, s, fonts, f, st, live).unwrap_or_else(|| pm.clone());
    look.filter(&mut out);
    Some(out)
}

/// The look of the frame just drawn for the panel: on the CPU path the
/// picture to show instead of the layers' screen (`looked`); on the GPU
/// path none, the GPU being given the colour filters (its present pass
/// applies them) and the magnifier's picture (shown in place of the
/// composed screen).
#[allow(clippy::too_many_arguments)]
fn looks(gpu: &mut Option<gpu::Gpu>, layers: &layers::Layers, width: u32, height: u32, s: f32, fonts: &'static canvas::Fonts, f: &frame::Frame, st: &mut paint::State) -> Result<Option<tiny_skia::Pixmap>, String> {
    let Some(g) = gpu.as_mut() else { return Ok(looked(layers.screen(), width, height, s, fonts, f, st, true)) };
    g.set_look(look::Look::of(f));
    match magnified(width, height, s, fonts, f, st, true) {
        Some(pm) => g.put_zoomed(&pm)?,
        None => g.drop_zoom(),
    }
    Ok(None)
}

/// Puts the frame just drawn (`redraw`, `changed`) on the panel as
/// `present` does, through Settings › Accessibility's look when one is on;
/// `moved` as `present` (the frame differs from the step on the panel, not
/// from the frame before); true as `present`.
#[allow(clippy::too_many_arguments)]
fn show(d: &mut kms::Display, gpu: &mut Option<gpu::Gpu>, layers: &mut layers::Layers, changed: &[kms::Rect], moved: bool, width: u32, height: u32, s: f32, fonts: &'static canvas::Fonts, f: &frame::Frame, st: &mut paint::State, p: &mut Pointer) -> bool {
    match looks(gpu, layers, width, height, s, fonts, f, st) {
        Ok(Some(out)) => {
            show_cpu(d, &out, None, s, fonts, p);
            false
        }
        Ok(None) => present(d, gpu, layers, (!moved).then_some(changed), s, fonts, p, moved),
        Err(e) => give_up(d, gpu, layers, fonts, e),
    }
}

/// Whether the GPU path composes videos itself (42-gpu-rendering.md §4.7);
/// PHONE_PAINT_GPU_VIDEO=0 paints them into the body's bands on the CPU,
/// as before, to compare.
fn video_layers() -> bool {
    static ON: std::sync::OnceLock<bool> = std::sync::OnceLock::new();
    *ON.get_or_init(|| std::env::var("PHONE_PAINT_GPU_VIDEO").map_or(true, |v| v != "0"))
}

/// Draws the current frame on the live display: recorded, then painted
/// where it differs from the one before (layers.rs). Returns where the
/// screen changed.
fn redraw(layers: &mut layers::Layers, width: u32, height: u32, s: f32, fonts: &'static canvas::Fonts, f: &frame::Frame, st: &mut paint::State) -> Vec<kms::Rect> {
    let mut cv = canvas::Canvas::recording(width, height, s, fonts);
    cv.refill(layers.reuse());
    cv.mask_secure = false;
    cv.videos = layers.lifts_videos() && video_layers();
    paint::draw(&mut cv, f, st);
    let px = |v: i32| v.max(0) as usize;
    layers.update(cv.take(), s).screen.iter().map(|r| kms::Rect { x0: px(r.x0), y0: px(r.y0), x1: px(r.x1), y1: px(r.y1) }).collect()
}

/// What the shell sent and the keyboards reported, in order: the events
/// put aside while frames or "power"s were gathered come first.
struct Inbox {
    rx: mpsc::Receiver<Event>,
    held: VecDeque<Event>,
}

impl Inbox {
    /// The next event waiting, if one is.
    fn queued(&mut self) -> Option<Event> {
        self.held.pop_front().or_else(|| self.rx.try_recv().ok())
    }

    /// The "power" messages waiting behind one just taken (to turn the
    /// panel to `on`): the panel goes the way the last of them says, now,
    /// and is not turned back and forth (the Shell asks for one change at a
    /// time, but a renderer gets no say in who drives it). The rest keeps
    /// its order. The panel's state and how many it took.
    fn powers(&mut self, mut on: bool) -> (bool, usize) {
        while let Ok(ev) = self.rx.try_recv() {
            self.held.push_back(ev);
        }
        let mut n = 0;
        let mut rest = VecDeque::with_capacity(self.held.len());
        for ev in self.held.drain(..) {
            match &ev {
                Event::Line(l) if l.contains("\"power\"") => match serde_json::from_str::<Msg>(l) {
                    Ok(m) if m.t == "power" => {
                        on = m.on.unwrap_or(true);
                        n += 1;
                    }
                    _ => rest.push_back(ev),
                },
                _ => rest.push_back(ev),
            }
        }
        self.held = rest;
        (on, n)
    }

    /// The frames and patches waiting right behind one just taken, merged
    /// into doc: drawn as one, since the panel would not show them all.
    /// Stops at anything else, which stays first. How many it merged.
    fn frames(&mut self, doc: &mut serde_json::Value, mut dump: Option<&mut std::fs::File>, marks: &mut Marks) -> u64 {
        let mut n = 0;
        while let Some(next) = self.queued() {
            let frame = match &next {
                Event::Line(l) => serde_json::from_str::<serde_json::Value>(l).ok().filter(|v| matches!(v["t"].as_str(), Some("frame" | "patch"))),
                _ => None,
            };
            let Some(v) = frame else {
                self.held.push_front(next);
                return n;
            };
            let t = v["t"].as_str().unwrap_or_default().to_string();
            take_frame(doc, &t, v, dump.as_deref_mut(), marks);
            n += 1;
        }
        n
    }
}

/// The shell's "rate": the panel goes to the mode of hz where it has one,
/// and motion follows; the answer is the rate the panel runs at.
fn set_rate(display: Option<&mut kms::Display>, pace: &mut pace::Pace, timing: Option<&mut timing::Timing>, hz: u32, out: fn(&serde_json::Value)) {
    if !pace.set(hz) {
        return;
    }
    if let Some(t) = timing {
        t.set_rate(hz);
    }
    let (got, err) = match display {
        Some(d) => match d.set_rate(hz) {
            Ok(r) => (r, String::new()),
            Err(e) => (d.rate(), e),
        },
        None => (hz, String::new()),
    };
    if got != hz {
        pace.set(got);
    }
    out(&serde_json::json!({"t": "rate", "hz": got, "err": err}));
}

/// Step times, in ms: the draws (recording and painting the damage) and
/// the share of the screen they painted, the transition steps (composing),
/// the hand-overs to the panel (copying into the scan-out buffer, asking
/// for the flip), the waits before them (for the flip before, or a period
/// of the panel), the gaps between frames shown, and how many of those
/// were later than a period and a half of the rate the panel ran at.
#[derive(Default)]
struct Times {
    draws: Vec<f32>,
    painted: Vec<f32>,
    steps: Vec<f32>,
    shown: Vec<f32>,
    waits: Vec<f32>,
    gaps: Vec<f32>,
    late: usize,
}

impl Times {
    fn add(&mut self, o: &Times) {
        for (a, b) in [(&mut self.draws, &o.draws), (&mut self.painted, &o.painted), (&mut self.steps, &o.steps), (&mut self.shown, &o.shown), (&mut self.waits, &o.waits), (&mut self.gaps, &o.gaps)] {
            a.extend_from_slice(b);
        }
        self.late += o.late;
    }

    fn summary(&self) -> String {
        let q = quantile;
        format!(
            "{} draws (p50 {:.1} ms, p95 {:.1} ms, max {:.1} ms, p50 {:.0}% of the screen painted), {} transition steps (p50 {:.1} ms, p95 {:.1} ms), {} frames handed over (p50 {:.1} ms, p95 {:.1} ms; waiting before them p50 {:.1} ms, p95 {:.1} ms), a frame every p50 {:.1} ms, p95 {:.1} ms, {} later than a frame and a half",
            self.draws.len(),
            q(&self.draws, 0.5),
            q(&self.draws, 0.95),
            q(&self.draws, 1.0),
            q(&self.painted, 0.5),
            self.steps.len(),
            q(&self.steps, 0.5),
            q(&self.steps, 0.95),
            self.shown.len(),
            q(&self.shown, 0.5),
            q(&self.shown, 0.95),
            q(&self.waits, 0.5),
            q(&self.waits, 0.95),
            q(&self.gaps, 0.5),
            q(&self.gaps, 0.95),
            self.late,
        )
    }
}

fn quantile(v: &[f32], p: f32) -> f32 {
    let mut s = v.to_vec();
    s.sort_by(|a, b| a.total_cmp(b));
    s.get(((s.len() as f32 - 1.0) * p).round() as usize).copied().unwrap_or(0.0)
}

/// Whether a frame shown `gap` after the one before came a frame late on
/// a panel whose frames last `period` (60 Hz: later than 25 ms).
fn late(gap: Duration, period: Duration) -> bool {
    gap > period * 3 / 2
}

/// What the live display's motion costs (37-motion.md §5): with
/// PHONE_PAINT_TRACE set, a line on stderr after each burst of motion
/// (the frames until it settles), with the sums of every frame so far, and
/// of the frames due to a timer alone (the cursor, a spinner, the charging
/// battery, an overlay's phase); with PHONE_PAINT_STEPS=<file>, each frame
/// a line there as the headless renderer writes them (timing.rs), with the
/// hand-overs and the gaps.
struct Trace {
    on: bool,
    out: Option<std::fs::File>,
    burst: Times,
    all: Times,
    ticks: Times,
    last: Option<Instant>,
    /// When the frame (or an animation's step) to hand over next was drawn.
    drawn_at: Option<Instant>,
    /// The panel's page flips so far: asked for, completed.
    flips: (u64, u64),
    /// Always on: the gate's numbers (perf.rs); the panel's frames put
    /// when last looked at.
    perf: perf::Perf,
    puts: u64,
}

fn ms(d: Duration) -> f32 {
    d.as_secs_f32() * 1000.0
}

/// A burst's PHONE_PAINT_STEPS line on a panel, with its page flips so far
/// (asked for, completed).
fn steps_line(b: &Times, flips: (u64, u64)) -> serde_json::Value {
    serde_json::json!({"draw": b.draws, "transition": b.steps, "present": b.shown, "gap": b.gaps, "flips": [flips.0, flips.1]})
}

impl Trace {
    /// Opened before the sandbox: the file is not reachable after it.
    fn new(live: bool) -> Trace {
        let out = std::env::var_os("PHONE_PAINT_STEPS").filter(|_| live).and_then(|p| std::fs::OpenOptions::new().create(true).append(true).open(p).ok());
        let mut perf = perf::Perf::new(&perf::INPUTS);
        if let Some(f) = std::env::var_os("PHONE_PAINT_INPUTS").and_then(|p| std::fs::OpenOptions::new().create(true).append(true).open(p).ok()) {
            perf.log_to(f);
        }
        Trace { on: std::env::var_os("PHONE_PAINT_TRACE").is_some(), out, burst: Times::default(), all: Times::default(), ticks: Times::default(), last: None, drawn_at: None, flips: (0, 0), perf, puts: 0 }
    }

    fn drawn(&mut self, t0: Instant, share: f32) {
        self.burst.draws.push(ms(t0.elapsed()));
        self.burst.painted.push(share * 100.0);
        self.perf.drew(t0.elapsed());
        self.drawn_at = Some(Instant::now());
    }

    fn step(&mut self, t0: Instant) {
        self.burst.steps.push(ms(t0.elapsed()));
        self.perf.drew(t0.elapsed());
    }

    /// A transition started (on) or ended.
    fn moving(&mut self, on: bool) {
        self.perf.moving(on, perf::mono());
    }

    /// A frame handed to the panel from t0 on; how long that waited (for
    /// the flip before, or a period).
    fn shown(&mut self, t0: Instant, d: &mut kms::Display) -> Duration {
        let now = Instant::now();
        let wait = d.waited();
        let h = d.hand;
        let from = h.from.max(t0);
        self.perf.hand(perf::Hand { drawn: perf::mono_of(self.drawn_at.take().unwrap_or(from)), from: perf::mono_of(from), wait: h.wait, submit: h.submit, until: perf::mono_of(now) });
        // A frame the panel showed already hands nothing over: d.hand is
        // an earlier frame's.
        if h.from >= t0 {
            let busy = now.duration_since(h.from).saturating_sub(h.wait);
            let copy = busy.saturating_sub(h.gpu + h.swap + h.buffer + h.submit);
            if let Some(line) = self.perf.hand_over(perf::mono_of(h.from), [h.wait, h.gpu, h.swap, h.buffer, copy, h.submit].map(ms)) {
                eprintln!("phone-paint: {line}");
            }
        }
        self.flips = (d.flips_asked, d.flips_done);
        self.burst.shown.push(ms(now.duration_since(t0).saturating_sub(wait)));
        self.burst.waits.push(ms(wait));
        // A transition's steps were handed over inside the frame's
        // present: its own hand-over is from the last of them.
        let from = self.last.map_or(t0, |l| l.max(t0));
        self.handed(now.duration_since(from).saturating_sub(wait), self.last.is_some(), d);
        if let Some(l) = self.last {
            let gap = now.duration_since(l);
            self.burst.gaps.push(ms(gap));
            self.burst.late += usize::from(late(gap, d.period()));
        }
        self.last = Some(now);
        wait
    }

    /// The burst is over.
    fn end(&mut self) {
        let b = std::mem::take(&mut self.burst);
        self.last = None;
        if b.draws.is_empty() {
            return;
        }
        if let Some(f) = self.out.as_mut() {
            let _ = writeln!(f, "{}", steps_line(&b, self.flips));
        }
        if !self.on {
            return;
        }
        self.all.add(&b);
        // A frame that set nothing moving goes into the sums only.
        if b.draws.len() > 1 || !b.steps.is_empty() {
            self.report(&format!("motion: {}", b.summary()));
        }
    }

    fn report(&self, what: &str) {
        let t = &self.ticks;
        eprintln!(
            "phone-paint: {what}; so far: {}; timer frames: {} draws (p50 {:.1} ms, p95 {:.1} ms), handed over p50 {:.1} ms, p95 {:.1} ms; {} page flips, {} completed",
            self.all.summary(),
            t.draws.len(),
            quantile(&t.draws, 0.5),
            quantile(&t.draws, 0.95),
            quantile(&t.shown, 0.5),
            quantile(&t.shown, 0.95),
            self.flips.0,
            self.flips.1,
        );
    }

    /// To perf.rs: the frame drawn last handed over in took, and, when
    /// it put one on the panel, where the inputs a frame named are now.
    fn handed(&mut self, took: Duration, cont: bool, d: &kms::Display) {
        let put = std::mem::replace(&mut self.puts, d.puts) != d.puts;
        let flip = d.put_flip.filter(|_| put);
        self.perf.handed(took, cont, flip);
        if put {
            self.perf.photon(flip.map_or(perf::Photon::At(perf::mono()), perf::Photon::Flip));
        }
    }

    /// A frame due to a timer alone, drawn from t0 and shown from t1; the
    /// sums every TICKS_REPORTED of them.
    fn tick(&mut self, t0: Instant, t1: Instant, d: &mut kms::Display) {
        let wait = d.waited();
        self.perf.drew(t1.duration_since(t0));
        self.handed(t1.elapsed().saturating_sub(wait), false, d);
        if !self.on {
            return;
        }
        self.flips = (d.flips_asked, d.flips_done);
        self.ticks.draws.push(ms(t1.duration_since(t0)));
        self.ticks.shown.push(ms(t1.elapsed().saturating_sub(wait)));
        if self.ticks.draws.len().is_multiple_of(TICKS_REPORTED) {
            self.report("timer frames");
        }
    }
}

/// About every two seconds of an overlay's phase running.
const TICKS_REPORTED: usize = 120;

/// How long the numbers due at PHONE_PAINT_PLAY's end wait for the
/// Shell's answer with the GPU's time (Renderer::stats_due).
const STATS_WAIT: Duration = Duration::from_secs(2);

/// Moves the arrow over the frame kept under it (with the GPU, over its
/// screen picture); true as `present`.
fn repoint(d: &mut kms::Display, gpu: &mut Option<gpu::Gpu>, layers: &mut layers::Layers, p: &mut Pointer, scale: f32, fonts: &'static canvas::Fonts) -> bool {
    if let Some(g) = gpu.as_mut() {
        let res = show_gpu(d, g, g.shown(), scale, fonts, p);
        (p.drawn, p.due) = (Instant::now(), false);
        return res.is_err_and(|e| give_up(d, gpu, layers, fonts, e));
    }
    let Some(under) = &p.under else { return false };
    let mut cv = canvas::Canvas::over(under.clone(), scale, fonts);
    if p.shown {
        paint::pointer(&mut cv, p.x / scale, p.y / scale);
    }
    d.show(&cv.pm, None);
    (p.drawn, p.due) = (Instant::now(), false);
    false
}

fn main() {
    let args: Vec<String> = std::env::args().collect();
    if let Some(i) = args.iter().position(|a| a == "--bench") {
        let size = args.iter().position(|a| a == "--size").and_then(|i| args.get(i + 1)).map_or("480x640@2", |s| s.as_str());
        if let Err(e) = bench::run(args.get(i + 1).map_or("", |s| s.as_str()), size) {
            eprintln!("phone-paint: bench: {e}");
            std::process::exit(2);
        }
        return;
    }
    // --stats [FILE...]: the summaries perf.rs wrote as a table, against
    // the gate (the device's own by default).
    if let Some(i) = args.iter().position(|a| a == "--stats") {
        let files = if args.len() > i + 1 { args[i + 1..].to_vec() } else { vec!["/run/phone/paint-stats.json".to_string()] };
        match perf::table(&files, &mut std::io::stdout()) {
            Ok(true) => return,
            Ok(false) => std::process::exit(1),
            Err(e) => {
                eprintln!("phone-paint: stats: {e}");
                std::process::exit(2);
            }
        }
    }
    let snap_dir = args.iter().position(|a| a == "--snap-dir").and_then(|i| args.get(i + 1).cloned()).unwrap_or_else(|| ".".into());
    // PHONE_PAINT_HEADLESS=1: the device mode's renderer without a panel, for
    // the gate's run on a machine with none (tools/perf/host.sh); paced and
    // vblank: the same through the live display's loop (below).
    let headless_env = std::env::var("PHONE_PAINT_HEADLESS").unwrap_or_default();
    let headless = args.iter().any(|a| a == "--headless") || matches!(headless_env.as_str(), "1" | "paced" | "vblank");
    // --skin: every snapshot also as <name>.skin.png inside a phone body.
    let skin = args.iter().any(|a| a == "--skin");
    let mut first = String::new();
    let hello: Option<Msg> = std::io::stdin().lock().read_line(&mut first).ok().and_then(|_| serde_json::from_str(&first).ok());
    let shell_proto = hello.as_ref().map(|m| m.proto.clone()).unwrap_or_default();
    if proto_major(&shell_proto) != proto_major(PROTO) {
        eprintln!("phone-paint: the shell speaks {shell_proto:?}, this renderer {PROTO}");
        std::process::exit(3);
    }
    let side_fd = hello.as_ref().and_then(|m| m.side_fd);
    let stats_path = hello.as_ref().map(|m| m.stats.clone()).unwrap_or_default();
    let shell_gpu = hello.as_ref().is_some_and(|m| m.gpu_time);
    // PHONE_PAINT_HEADLESS=paced: the renderer the Shell gives a stats file
    // (the gate's) shows its frames on a panel of no device, a period of
    // its rate apart, through the live display's loop (kms::Display::paced),
    // drawn on the CPU or as PHONE_PAINT_GPU asks (gpu::Gpu::simulated); the
    // Shell's snapshot renderers stay headless.
    // vblank: the same, page flips completing at the panel's next vertical
    // blank (kms::Display::flipping).
    let paced = matches!(headless_env.as_str(), "paced" | "vblank") && !args.iter().any(|a| a == "--headless") && !stats_path.is_empty();
    let report = headless && !paced && hello.as_ref().is_some_and(|m| m.timing);
    let dev = hello.and_then(|m| m.device).unwrap_or_default();
    let (mut width, mut height, mut scale) = if dev.width > 0 { (dev.width, dev.height, dev.scale) } else { (480, 640, 2.0) };
    // PHONE_PAINT_TARGET=480x640[@2]: a product's screen drawn at its own
    // size in the middle of a bigger panel (the 6T's), the frames costing
    // what they would there (39-oneplus-6t.md §8.1).
    let target = std::env::var("PHONE_PAINT_TARGET").ok().and_then(|v| target_size(&v));
    if let Some(t) = target.filter(|_| headless) {
        (width, height, scale) = t;
    }
    // Before any thread and before the panel: the input opener is forked
    // from this process (input::start).
    let mut inputs = None;
    if !headless {
        let named = input::Named { sound_switch: dev.sound_switch.clone(), lid: dev.lid.clone() };
        match input::start(dev.keymap.keys().copied().collect(), dev.touch, named) {
            Ok(sock) => inputs = Some(sock),
            Err(e) => eprintln!("phone-paint: input: {e}"),
        }
    }
    // A flip's outer display (outer.rs): its own card, found first so the
    // inner display is not looked for there.
    let outer_spec = dev.outer.clone().filter(|o| o.width > 0 && o.height > 0);
    let outer_panel = outer_spec.as_ref().filter(|_| !headless).map(outer::Panel::open);
    match (&outer_spec, &outer_panel) {
        (Some(o), Some(Ok(p))) => eprintln!("phone-paint: outer display: {} {}x{} on {}", o.display, o.width, o.height, p.path),
        (_, Some(Err(e))) => eprintln!("phone-paint: outer display: {e}"),
        _ => {}
    }
    // On the device the panel's mode decides the size, not the profile.
    let mut display = None;
    if !headless {
        match kms::Display::open(outer_panel.as_ref().and_then(|p| p.as_ref().ok()).map(|p| p.path)) {
            Ok(mut d) => {
                let fits = target.filter(|&(w, h, _)| w <= d.width && h <= d.height);
                if target.is_some() && fits.is_none() {
                    eprintln!("phone-paint: PHONE_PAINT_TARGET is bigger than the {}x{} panel; left out", d.width, d.height);
                }
                if let Some((w, h, s)) = fits {
                    (width, height, scale) = (w, h, s);
                    d.origin = kms::letterbox((d.width, d.height), (w, h)).unwrap_or((0, 0));
                } else if dev.width > 0 && d.sideways(dev.width, dev.height) {
                    // A portrait panel in a landscape phone (24-sku-framework.md):
                    // drawn at the device's size, turned onto the panel.
                    d.rotated = true;
                } else if let Some(o) = kms::letterbox((d.width, d.height), (dev.width, dev.height)) {
                    // A monitor bigger than the device's screen: the device's
                    // screen in its middle (24-sku-framework.md §4).
                    d.origin = o;
                } else {
                    (width, height) = (d.width, d.height);
                }
                display = Some(d);
            }
            Err(e) => {
                eprintln!("phone-paint: display: {e}");
                std::process::exit(5);
            }
        }
    }
    let fonts: &'static canvas::Fonts = match canvas::Fonts::load() {
        Ok(f) => Box::leak(Box::new(f)),
        Err(e) => {
            eprintln!("phone-paint: {e}");
            std::process::exit(4);
        }
    };
    let mut features = if headless { vec!["snap", "images", "patch", "layout", "power", "timing", "phase", "rate", "fps", "touch", "drag", "pattern", "scrolled"] } else { vec!["kms", "keys", "images", "patch", "anim", "layout", "power", "mouse", "pointer", "phase", "rate", "fps", "pattern", "scrolled"] };
    // The Shell's watchdog asks "alive"; Renderer::handle answers, on the
    // frame loop only.
    features.push("alive");
    // The outer display's frames are drawn (on its panel, else kept for
    // snapshots) and answered, or answered with why not.
    let outer = outer_spec.map(|o| outer::Outer::open(&o, fonts, outer_panel));
    if outer.is_some() {
        features.push("outer");
    }
    if paced {
        display = if headless_env == "vblank" { kms::Display::flipping(width, height) } else { kms::Display::paced(width, height) };
        features.retain(|&f| f != "timing");
    }
    // Where the frame is on the panel, for a touchscreen's readings.
    let touch_place = display.as_ref().filter(|_| dev.touch && inputs.is_some()).map(|d| touch::Place { panel: (d.width, d.height), origin: d.origin, rotated: d.rotated, frame: (width, height) });
    if touch_place.is_some() {
        features.extend(["touch", "drag"]);
    }
    // The lid is reported (lid.rs): without this the shell counts it open.
    if inputs.is_some() && !dev.lid.is_empty() {
        features.push("lid");
    }
    // Inputs carry ids and frames name those they show (perf.rs), and a
    // live field's key again with the app's page answering it.
    features.extend(["latency", "answer"]);
    // The web pages' frames a frame names are said to be on the panel
    // once they are (perf.rs): their WebKit draws the next then.
    features.push("presented");
    // An overlay's code to type elsewhere is drawn large (paint.rs).
    features.push("digits");
    // A network row's Wi-Fi signal is the status bar's fan (paint.rs).
    features.push("wifi");
    // A switch row's state is a switch, sliding when it flips (paint.rs).
    features.push("switch");
    // The Shell's memory level: short of memory, the caches let go (warm.rs).
    features.push("memory");
    // Charger mode's own screen, the phone off (paint.rs).
    features.push("charger");
    // A web page full screen drawn alone on the whole panel (paint.rs).
    features.push("fullscreen");
    if let Some(fd) = side_fd {
        surfaces::listen(fd);
        features.push("shm");
        // Web pages' frames may come in the buffers drawn (surfaces.rs),
        // imported by the GPU path where it can, else copied out.
        features.push("handover");
    }
    // PHONE_PAINT_DUMP: every frame as merged, a line each, for --bench.
    let dump = std::env::var_os("PHONE_PAINT_DUMP").and_then(|p| std::fs::OpenOptions::new().create(true).append(true).open(p).ok());
    // PHONE_PAINT_STEPS or the hello's timing (headless): the live display's
    // steps timed (timing.rs).
    let steps_file = std::env::var_os("PHONE_PAINT_STEPS").filter(|_| display.is_none());
    // PHONE_PAINT_PLAY: the gate's run (play.rs); headless, its frames are
    // drawn as the panel would. Only the renderer the Shell gives a stats
    // file plays it: the Shell's snapshot renderers inherit its environment.
    let mut play_state = serde_json::Value::Null;
    let play = match std::env::var_os("PHONE_PAINT_PLAY").filter(|_| !stats_path.is_empty()).map(|p| play::Play::load(&p)) {
        Some(Ok(p)) => Some(p),
        Some(Err(e)) => {
            eprintln!("phone-paint: play: {e}");
            play_state = serde_json::json!({"state": "failed", "line": 0, "error": e});
            None
        }
        None => None,
    };
    let timing = if display.is_none() && (steps_file.is_some() || report || play.is_some()) { timing::Timing::open(steps_file.as_deref(), width, height, scale, fonts) } else { None };
    // On a panel: what its motion costs (PHONE_PAINT_TRACE, PHONE_PAINT_STEPS);
    // the gate's numbers, to hello's file (opened before the sandbox).
    let trace = Trace::new(display.is_some());
    let stats_out = perf::Out::open(Some(&stats_path));
    let panel = display.as_ref().map(|d| (if !paced { "kms" } else if headless_env == "vblank" { "vblank" } else { "paced" }, (d.width, d.height)));
    // The GPU path asked for (PHONE_PAINT_GPU, else the board's) and, where
    // the display's device cannot render, the GPU's render node (node.rs),
    // found and opened like the card before the sandbox.
    let ask = gpu::Ask::choose(std::env::var("PHONE_PAINT_GPU").ok().as_deref(), &dev.gpu);
    let card = display.as_ref().filter(|_| ask != gpu::Ask::Cpu && !paced).and_then(|d| d.node());
    let render = card.as_ref().map_or(Ok(None), |c| node::open(c, &dev.gpu_render));
    // Where the glyph warm-up keeps the spots it learned (warm.rs), opened
    // before the sandbox: PHONE_PAINT_SPOTS (empty: none), else for the
    // panel's renderer started as root a file in the Shell's directory of
    // the state directory (shell/, the device class, which the Shell's unit
    // waits for: docs/43 §11.3), the one kept at its top before removed.
    let warms = display.is_some() && std::env::var("PHONE_PAINT_WARM").as_deref() != Ok("0");
    let spots: Option<(std::path::PathBuf, Option<&std::path::Path>)> = match std::env::var_os("PHONE_PAINT_SPOTS") {
        Some(p) => Some((p.into(), None)),
        // SAFETY: geteuid only reads the process's ids.
        None => (!paced && unsafe { libc::geteuid() } == 0).then(|| ("/var/lib/phone/shell/paint-spots".into(), Some(std::path::Path::new("/var/lib/phone/paint-spots")))),
    };
    if let Some((p, was)) = spots.filter(|(p, _)| warms && !p.as_os_str().is_empty()) {
        warm::open_spots(&p, was, fonts, width, height, scale);
    }
    if display.is_some() && !paced {
        let nodes: Vec<&node::Info> = card.iter().chain(render.iter().flatten().map(|n| &n.info)).collect();
        match kms::drop_privileges(&kms::Reads::renderer(&nodes)) {
            Ok(got) => features.extend(got),
            Err(e) => {
                eprintln!("phone-paint: sandbox: {e}");
                std::process::exit(6);
            }
        }
    }
    // Compose: the GPU composes (gpu.rs); raster: it paints the display
    // list too (raster.rs); soft: it composes on a software rasterizer too,
    // for tests. It starts inside the sandbox, which must be set up while
    // there is one thread, so Mesa's threads are confined like the rest;
    // the card and the render node were opened before it (the kernel
    // driver loads the GPU's firmware then), Mesa's libraries are under
    // /usr, and it may list /dev/dri and read those nodes' devices in sysfs
    // (kms::Reads). A shader cache on disk it does without; if it cannot
    // start, the CPU draws as always.
    // On a panel of no device (paced, vblank) the GPU composes headless
    // and its panel's buffers are textures (gpu::Gpu::simulated).
    let mut gpu = None;
    if let Some(d) = display.as_mut().filter(|_| ask != gpu::Ask::Cpu) {
        let soft = ask == gpu::Ask::Soft;
        let made = if paced { gpu::Gpu::simulated(d, width, height, soft) } else { render.as_ref().map_err(String::clone).and_then(|r| gpu::Gpu::on_panel(d, r.as_ref(), width, height, soft)) };
        match made {
            Ok(g) => {
                let on = match (&render, &card) {
                    (Ok(Some(n)), Some(c)) => format!(" on {} ({}), shown on {} ({}) through PRIME", n.info.path, n.info.driver, c.path, c.driver),
                    _ => String::new(),
                };
                eprintln!("phone-paint: gpu: composing with {}{on}; {}", g.renderer(), g.present_caps());
                features.push("gpu");
                // Videos' frames as dmabufs (23-renderer-protocol.md §4.3):
                // only where the GPU composes the videos (L1, the video layer
                // on) and imports them; elsewhere mediad would lay them out
                // 4 bytes a pixel for nothing.
                if g.imports() && ask != gpu::Ask::Raster && video_layers() && features.contains(&"shm") {
                    features.push("dmabuf");
                }
                gpu = Some(g);
            }
            Err(e) => eprintln!("phone-paint: gpu: {e}; drawing on the CPU"),
        }
    }
    send(&serde_json::json!({
        "t": "ready",
        "proto": PROTO,
        "renderer": {
            "name": env!("CARGO_PKG_NAME"),
            "version": env!("CARGO_PKG_VERSION"),
            "license": env!("CARGO_PKG_LICENSE"),
            "toolkit": "tiny-skia + ab_glyph",
        },
        "features": features,
        "display": {"width": width, "height": height, "scale": scale},
    }));
    // PHONE_PAINT_PLAY with no input devices read (headless, paced) on a
    // board with a touchscreen: the touchscreen it plays is reported as the
    // phone reports its own, so the Shell lays the screen out as there (a
    // phone of no keyboard: the on-screen keypad under a field).
    if play.is_some() && inputs.is_none() && dev.touch {
        send(&serde_json::json!({"t": "input", "name": "played", "kind": "touchscreen", "added": true, "ok": false}));
    }
    let (events, rx) = mpsc::channel();
    let mut r = Renderer::new((width, height, scale), fonts, display, gpu, ask, rx, send);
    r.state.every_frame = features.contains(&"touch");
    (r.trace, r.stats_out, r.timing, r.report, r.dump) = (trace, stats_out, timing, report, dump);
    (r.panel, r.target, r.snap_dir, r.skin, r.keypad) = (panel, target.is_some(), snap_dir, skin, dev.keypad.clone());
    r.outer = outer;
    (r.play_state, r.shell_gpu) = (play_state, shell_gpu);
    // PHONE_PAINT_PLAY's keys go through a keyboard's state machine too.
    if let Some(p) = play {
        let layer: &'static std::collections::HashMap<String, String> = Box::leak(Box::new(dev.fn_layer.clone()));
        let typist = kms::Keyboard::new(dev.keypad == "t9", layer, None);
        r.play = Some(play_on(p, typist, r.keytime, (width, height, scale), events.clone(), send));
    }
    if let Some(sock) = inputs {
        kms::read_inputs(sock, dev.keypad == "t9", dev.own_keypad, dev.fn_layer.clone(), dev.ctrl.clone(), dev.keymap.clone(), touch_place, send, events.clone(), r.keytime);
    }
    // The glyph warm-up, for the panel's renderer (PHONE_PAINT_WARM=0: none).
    if warms {
        r.warm_forms();
        r.warms = warm::start(fonts).is_some();
    }
    std::thread::spawn(move || {
        for line in std::io::stdin().lines() {
            let Ok(line) = line else { break };
            warm::poke();
            if events.send(Event::Line(line)).is_err() {
                return;
            }
        }
        let _ = events.send(Event::Eof);
    });
    canvas::size_coverage(width, height);
    r.run();
}

/// PHONE_PAINT_PLAY on a thread of its own, as a keyboard's: its keys go
/// to the Shell when due, whatever the renderer is drawing; its fingers
/// come to the renderer as a touchscreen's would. It is given each frame
/// the renderer takes (what its waits wait for).
struct Played {
    frames: mpsc::Sender<serde_json::Value>,
    state: std::sync::Arc<std::sync::Mutex<serde_json::Value>>,
}

fn play_on(mut p: play::Play, mut kb: kms::Keyboard<'static>, keytime: &'static keygate::KeyTiming, (width, height, scale): (u32, u32, f32), events: mpsc::Sender<Event>, out: fn(&serde_json::Value)) -> Played {
    let (frames, rx) = mpsc::channel::<serde_json::Value>();
    let state = std::sync::Arc::new(std::sync::Mutex::new(p.state()));
    let shared = state.clone();
    std::thread::spawn(move || {
        let mut current = frame::Frame::default();
        while let Some(due) = p.due() {
            let mut doc = match rx.recv_timeout(due.saturating_duration_since(Instant::now())) {
                Ok(doc) => Some(doc),
                Err(mpsc::RecvTimeoutError::Timeout) => None,
                Err(mpsc::RecvTimeoutError::Disconnected) => return,
            };
            while let Ok(next) = rx.try_recv() {
                doc = Some(next);
            }
            if let Some(f) = doc.and_then(|d| serde_json::from_value(d).ok()) {
                current = f;
            }
            let s = zoomed(scale, &current);
            kb.set_timing(keytime.now());
            for act in p.step(Instant::now(), &current, (width as f32 / s, height as f32 / s), &perf::INPUTS, &mut kb) {
                warm::poke();
                match act {
                    play::Act::Key(m) => out(&m),
                    play::Act::Touch(phase, x, y, at) => {
                        let _ = events.send(Event::Played(phase, x, y, at));
                    }
                    play::Act::Scene(s) => {
                        let _ = events.send(Event::Scene(s));
                    }
                }
            }
            if let Ok(mut st) = shared.lock() {
                *st = p.state();
            }
        }
        let _ = events.send(Event::PlayEnd(p.state()));
    });
    Played { frames, state }
}

/// The renderer between messages: the panel it drives (none headless) and
/// what it shows, the frame and what is drawn of it, and where its
/// messages go (stdout; a test's list).
struct Renderer {
    width: u32,
    height: u32,
    scale: f32,
    fonts: &'static canvas::Fonts,
    out: fn(&serde_json::Value),
    inbox: Inbox,
    display: Option<kms::Display>,
    gpu: Option<gpu::Gpu>,
    ask: gpu::Ask,
    /// The live display's pictures (split for the GPU); whether their
    /// screen is what the panel shows (a transition starts from it), and
    /// its scale; the transition last run; whether the frame is to be
    /// drawn again (the GPU gave up).
    layers: layers::Layers,
    on_panel: bool,
    last_s: f32,
    last_tn: u64,
    redo: bool,
    ptr: Pointer,
    /// The transition running; whether a step of it is what the panel
    /// shows; when the next step of what moves is due (a transition's, or
    /// the frame drawn again for a scroll, a glide, a banner); the screen
    /// of the frame last taken (where a transition starting now leaves).
    run: Option<Run>,
    stepped: bool,
    due_at: Option<Instant>,
    screen: String,
    /// On the CPU path the memory of the pictures the last transition
    /// left, for the next: at a whole panel's size a fresh one costs a few
    /// ms of its pages before a pixel is drawn.
    spare: Vec<Vec<u8>>,
    /// What a step took lately to draw and hand over, at most (fading): the
    /// next is drawn that long before the panel takes it.
    cost: Duration,
    /// The rate the panel runs at, until the shell's "rate" changes it.
    pace: pace::Pace,
    /// How long the frame on the panel has moved, by `clock` (a test's
    /// runs ahead): one that never settles is said in the log.
    settle: pace::Settle,
    clock: fn() -> Instant,
    /// On a panel: what its motion costs (PHONE_PAINT_TRACE,
    /// PHONE_PAINT_STEPS); the gate's numbers, to hello's file.
    trace: Trace,
    stats_out: perf::Out,
    /// Headless: the steps timed (timing.rs), and whether each frame's
    /// times are told ("drawn").
    timing: Option<timing::Timing>,
    report: bool,
    /// What the summaries say of the panel (its kind and size; none
    /// headless), and whether PHONE_PAINT_TARGET set the size.
    panel: Option<(&'static str, (u32, u32))>,
    target: bool,
    dump: Option<std::fs::File>,
    snap_dir: String,
    skin: bool,
    keypad: String,
    /// The keys' timing, as the shell sends it ("keys"); the keyboards'
    /// threads read it.
    keytime: &'static keygate::KeyTiming,
    play: Option<Played>,
    play_state: serde_json::Value,
    current: frame::Frame,
    doc: serde_json::Value,
    state: paint::State,
    /// Frames received ("frame" and "patch"), numbered as the Shell sends
    /// them.
    received: u64,
    /// Off, frames only update the document; the one current when the
    /// panel comes back is drawn then.
    lit: bool,
    stale: bool,
    /// The glyph warm-up runs for this renderer (warm.rs): it is told the
    /// panel's state, the frames' Han forms and the Shell's memory level.
    warms: bool,
    touching: Touching,
    /// A finger came down on the lit panel and was taken nowhere (said in
    /// the log once, until one is taken again).
    deaf: bool,
    /// Headless: when the Shell's played finger came down (its gesture's
    /// time 0).
    played_from: Duration,
    /// The loop's wake-ups with no message (a step, a blink, a flip's
    /// event), and when, where a test keeps them.
    wakes: u64,
    #[cfg(test)]
    woke: Vec<Instant>,
    /// When the loop took each event (the frames merged into one with
    /// it), where a test keeps them.
    #[cfg(test)]
    taken: Vec<Instant>,
    /// The lines it logged of motion that never settled, where a test
    /// keeps them.
    #[cfg(test)]
    logged: Vec<String>,
    /// How much longer each frame takes to draw, where a test makes it
    /// slower than a transition lasts.
    #[cfg(test)]
    slow_draw: Duration,
    /// The CPU it has used since it started, the summary's cpu_time.
    cpu: perf::Cpu,
    /// The Shell answers its "stats" with the GPU's time (hello's
    /// gpu_time): the numbers due at PHONE_PAINT_PLAY's end wait for the
    /// answer, until stats_due at most.
    shell_gpu: bool,
    stats_due: Option<Instant>,
    /// A finger the renderer may follow itself, the page it drags, the
    /// body it scrolls (feature "drag", drag.rs), its drags so far, and
    /// the picture a drag cut short by a frame left on the panel.
    finger: Option<drag::Finger>,
    pull: Option<drag::Pull>,
    scroll: Option<drag::Scroll>,
    drags: u64,
    cut: Option<tiny_skia::Pixmap>,
    /// A flip's outer display (feature "outer", outer.rs).
    outer: Option<outer::Outer>,
}

impl Renderer {
    #[allow(clippy::too_many_arguments)]
    fn new((width, height, scale): (u32, u32, f32), fonts: &'static canvas::Fonts, display: Option<kms::Display>, gpu: Option<gpu::Gpu>, ask: gpu::Ask, rx: mpsc::Receiver<Event>, out: fn(&serde_json::Value)) -> Renderer {
        let layers = if gpu.is_some() { gpu::layers(ask, width, height, fonts) } else { layers::Layers::new(width, height, fonts) };
        let mut pace = pace::Pace::default();
        if let Some(d) = display.as_ref() {
            pace.set(d.rate());
        }
        let period = pace.period();
        Renderer {
            width,
            height,
            scale,
            fonts,
            out,
            inbox: Inbox { rx, held: VecDeque::new() },
            display,
            gpu,
            ask,
            layers,
            on_panel: false,
            last_s: scale,
            last_tn: 0,
            redo: false,
            ptr: Pointer { x: width as f32 / 2.0, y: height as f32 / 2.0, shown: false, under: None, drawn: Instant::now(), due: false },
            run: None,
            stepped: false,
            due_at: None,
            screen: String::new(),
            spare: Vec::new(),
            cost: Duration::ZERO,
            pace,
            settle: pace::Settle::default(),
            clock: Instant::now,
            trace: Trace::new(false),
            stats_out: perf::Out::open(None),
            timing: None,
            report: false,
            panel: None,
            target: false,
            dump: None,
            snap_dir: ".".into(),
            skin: false,
            keypad: String::new(),
            keytime: Box::leak(Box::default()),
            play: None,
            play_state: serde_json::Value::Null,
            current: frame::Frame::default(),
            doc: serde_json::Value::Null,
            state: paint::State::paced(period),
            received: 0,
            lit: true,
            stale: false,
            warms: false,
            touching: Touching::new(),
            deaf: false,
            played_from: Duration::ZERO,
            wakes: 0,
            #[cfg(test)]
            woke: Vec::new(),
            #[cfg(test)]
            taken: Vec::new(),
            #[cfg(test)]
            logged: Vec::new(),
            #[cfg(test)]
            slow_draw: Duration::ZERO,
            cpu: perf::Cpu::now(),
            shell_gpu: false,
            stats_due: None,
            finger: None,
            pull: None,
            scroll: None,
            drags: 0,
            cut: None,
            outer: None,
        }
    }

    /// Until the Shell is gone or says quit; then the numbers, to hello's
    /// file.
    fn run(&mut self) {
        while let Some(ev) = self.next() {
            #[cfg(test)]
            self.taken.push(Instant::now());
            if !self.handle(ev) {
                break;
            }
        }
        let sum = self.summary(&self.play_now());
        self.stats_out.write(&sum);
        eprintln!("phone-paint: at the end: {}", perf::line(&sum));
    }

    fn play_now(&self) -> serde_json::Value {
        self.play.as_ref().map_or_else(|| self.play_state.clone(), |p| p.state.lock().map(|s| s.clone()).unwrap_or_default())
    }

    fn summary(&self, play: &serde_json::Value) -> serde_json::Value {
        let mut about = about(gl_of(&self.gpu, &self.timing), self.ask, (self.width, self.height, self.scale), self.panel, self.target, &self.pace, play);
        if let Some(g) = self.gpu.as_ref().filter(|g| g.drew.presents > 0) {
            about["gpu_drawn"] = g.drew.json();
        }
        let mut sum = self.trace.perf.summary(about);
        sum["wakes"] = self.wakes.into();
        sum["cpu_time"] = self.cpu.since();
        sum["pictures"] = self.pictures().into_iter().map(|(who, b)| (who.to_string(), b.into())).collect::<serde_json::Map<_, _>>().into();
        let mut touch = self.drag_report();
        touch["lit"] = self.lit.into();
        touch["shown"] = self.on_panel.into();
        touch["takes"] = takes_touch(self.lit, self.on_panel || self.display.is_none(), &self.current).into();
        touch["deaf"] = self.deaf.into();
        sum["touch"] = touch;
        sum["memory"] = memory();
        if let Some(g) = self.gpu.as_ref() {
            sum["gpu_memory"] = g.memory();
        }
        sum
    }

    /// The numbers to hello's file, with the GPU's time where the Shell
    /// read it (its "stats"); those PHONE_PAINT_PLAY's end waited for also
    /// to the log.
    fn write_stats(&mut self, gpu: Option<&serde_json::Value>) {
        let mut sum = self.summary(&self.play_now());
        if let Some(k) = gpu {
            sum["gpu_time"] = perf::gpu_time(k, sum["cpu_time"]["wall_s"].as_f64().unwrap_or(0.0));
        }
        if self.stats_due.take().is_some() {
            eprintln!("phone-paint: {}", perf::line(&sum));
        }
        self.stats_out.write(&sum);
    }

    /// The bytes of the pictures held on the CPU, by who holds them: the
    /// live display's layers, its body's bands and the spare one, the
    /// memory kept for the next transition, the transition running, the
    /// banner's and the toast's to slide (and a list's rows moving), the
    /// copies of the panel's buffers, the picture under the pointer.
    fn pictures(&self) -> [(&'static str, usize); 8] {
        let (layers, bands, band) = self.layers.held();
        [
            ("layers", layers),
            ("bands", bands),
            ("spare_band", band),
            ("spare", self.spare.iter().map(Vec::capacity).sum()),
            ("transition", self.run.as_ref().map_or(0, Run::bytes)),
            ("banner", paint::sliding_bytes(&self.state)),
            ("panel", self.display.as_ref().map_or(0, kms::Display::held_bytes)),
            ("pointer", self.ptr.under.as_ref().map_or(0, |p| p.data().len())),
        ]
    }

    /// The Shell's memory level ("memory"): short of it, the glyphs the
    /// warm-up made go (and it waits until memory is fine again), with what
    /// the caches redraw cheaply, and the heap's free pages go back.
    fn memory(&mut self, level: &str) {
        let tight = matches!(level, "tight" | "low");
        if self.warms {
            warm::GATE.memory(tight);
        }
        if tight {
            canvas::release();
            trim();
        }
    }

    /// The warm-up in the Han forms of the inner display's frame taken
    /// last, drawn or not (a panel draws none while dark: a flip's renderer
    /// started with the lid shut, until it opens), PHONE_LANG's before the
    /// first.
    fn warm_forms(&self) {
        warm::GATE.forms(paint::han(&self.current));
    }

    /// The panel off: the memory kept only to make what moves cheap (for
    /// the next transition, the spare band, the copies of the panel's
    /// buffers, the GPU path's (gpu::Gpu::release)) and what the caches
    /// redraw cheaply goes, and the heap's free pages back to the kernel.
    /// The picture under the pointer stays: moved, the pointer is drawn
    /// over it.
    fn release(&mut self) {
        self.spare = Vec::new();
        self.layers.release();
        paint::release(&mut self.state);
        if let Some(d) = self.display.as_mut() {
            d.release();
        }
        if let Some(g) = self.gpu.as_mut() {
            g.release(self.display.as_mut());
        }
        canvas::release();
        trim();
    }

    /// The next event (those put aside first), drawing what is due
    /// meanwhile; None once the Shell is gone. An event waiting goes before
    /// a step due: steps that take a period never hold up input.
    fn next(&mut self) -> Option<Event> {
        loop {
            if self.stats_due.is_some_and(|at| Instant::now() >= at) {
                eprintln!("phone-paint: stats: the Shell did not answer with the GPU's time in {} s; written without it", STATS_WAIT.as_secs());
                self.write_stats(None);
            }
            if self.due_at.is_some_and(|at| Instant::now() >= at) {
                match self.inbox.queued() {
                    Some(ev) => return Some(ev),
                    None => {
                        self.step();
                        continue;
                    }
                }
            }
            if let Some(d) = self.display.as_mut().filter(|d| !d.flipped.is_empty()) {
                flips_to_perf(d, &mut self.trace.perf, self.out);
            }
            // While something moves its steps draw the frame again anyway;
            // under a page dragged the frame does not show.
            let tick = self.display.as_ref().filter(|_| self.lit && self.on_panel && self.due_at.is_none() && self.pull.is_none() && self.current.motion != "off").and_then(|_| paint::next_tick(&self.state, Instant::now()));
            let tick = if self.redo && self.lit { Some(Instant::now()) } else { tick };
            // A page flip that shows what a frame named, read when it came;
            // one the panel will not complete (off, given up) wakes nothing.
            let flip = self.display.as_ref().filter(|d| self.trace.perf.awaiting() && d.awaits_flip()).map(|_| Instant::now() + self.pace.period());
            let ptr = self.ptr.due.then(|| self.ptr.drawn + self.pace.step()).filter(|_| self.run.is_none() && self.pull.is_none() && self.lit);
            let hold = self.drag_deadline().filter(|_| self.lit);
            let wake = [ptr, tick, flip, self.due_at, hold, self.stats_due].into_iter().flatten().min();
            if let Some(ev) = self.inbox.held.pop_front() {
                return Some(ev);
            }
            match wake {
                None => return self.inbox.rx.recv().ok(),
                Some(at) => match self.inbox.rx.recv_timeout(at.saturating_duration_since(Instant::now())) {
                    Ok(ev) => return Some(ev),
                    Err(mpsc::RecvTimeoutError::Timeout) => {
                        self.wakes += 1;
                        #[cfg(test)]
                        self.woke.push(Instant::now());
                        self.drag_expire();
                        self.due(tick);
                    }
                    Err(mpsc::RecvTimeoutError::Disconnected) => return None,
                },
            }
        }
    }

    /// Due without a message: the pointer moved meanwhile, or the text
    /// cursor or a spinner changes (only that is painted again).
    fn due(&mut self, tick: Option<Instant>) {
        let Some(d) = self.display.as_mut() else { return };
        let s = zoomed(self.scale, &self.current);
        // Under a transition's steps, or a page dragged, the pointer waits for its end.
        if self.run.is_none() && self.pull.is_none() && self.ptr.due && self.ptr.drawn.elapsed() >= self.pace.step() {
            self.redo |= repoint(d, &mut self.gpu, &mut self.layers, &mut self.ptr, s, self.fonts);
        }
        if tick.is_some_and(|t| Instant::now() >= t) {
            let t0 = Instant::now();
            self.state.now = if self.current.motion == "off" { None } else { Some(t0) };
            self.redo = false;
            self.trace.puts = d.puts;
            let changed = redraw(&mut self.layers, self.width, self.height, s, self.fonts, &self.current, &mut self.state);
            let t1 = Instant::now();
            self.redo |= show(d, &mut self.gpu, &mut self.layers, &changed, std::mem::take(&mut self.stepped), self.width, self.height, s, self.fonts, &self.current, &mut self.state, &mut self.ptr);
            self.on_panel = !self.redo;
            self.trace.tick(t0, t1, d);
        }
        d.poll();
        flips_to_perf(d, &mut self.trace.perf, self.out);
    }

    /// One event; false: the Shell said quit or is gone.
    fn handle(&mut self, ev: Event) -> bool {
        let (width, height, scale, fonts) = (self.width, self.height, self.scale, self.fonts);
        let line = match ev {
            Event::Line(line) => line,
            Event::Eof => return false,
            Event::Move(dx, dy) => {
                let Some(d) = self.display.as_mut().filter(|_| self.lit) else { return true };
                let ptr = &mut self.ptr;
                ptr.x = (ptr.x + dx as f32).clamp(0.0, width as f32 - 1.0);
                ptr.y = (ptr.y + dy as f32).clamp(0.0, height as f32 - 1.0);
                if self.run.is_some() {
                    // Drawn with the transition's frame at its end.
                    ptr.shown = true;
                } else if !ptr.shown {
                    ptr.shown = true;
                    self.state.now = None;
                    let s = zoomed(scale, &self.current);
                    let changed = redraw(&mut self.layers, width, height, s, fonts, &self.current, &mut self.state);
                    self.redo |= show(d, &mut self.gpu, &mut self.layers, &changed, std::mem::take(&mut self.stepped), width, height, s, fonts, &self.current, &mut self.state, ptr);
                } else if ptr.drawn.elapsed() >= self.pace.step() {
                    self.redo |= repoint(d, &mut self.gpu, &mut self.layers, ptr, zoomed(scale, &self.current), fonts);
                } else {
                    ptr.due = true;
                }
                return true;
            }
            Event::Click(dev, at) => {
                let s = zoomed(scale, &self.current);
                let hit = if self.ptr.shown && self.lit { paint::click(&self.state, self.ptr.x / s, self.ptr.y / s) } else { paint::Click::Key("enter") };
                match hit {
                    paint::Click::Node(screen, node, tile) => (self.out)(&serde_json::json!({"t": "tap", "screen": screen, "node": node, "tile": tile})),
                    paint::Click::Key(key) => (self.out)(&kms::dated(serde_json::json!({"t": "key", "key": key, "text": "", "dev": dev}), at)),
                    paint::Click::Nothing => {}
                }
                return true;
            }
            Event::Typed => {
                if self.ptr.shown {
                    self.ptr.shown = false;
                    if let Some(d) = self.display.as_mut().filter(|_| self.run.is_none()) {
                        self.redo |= repoint(d, &mut self.gpu, &mut self.layers, &mut self.ptr, zoomed(scale, &self.current), fonts);
                    }
                    self.ptr.under = None;
                }
                return true;
            }
            Event::Ok(down) => {
                // Drawn pressed from now (moving already, from its next step).
                if self.display.is_some() && paint::press(&mut self.state, &self.current, down) && self.lit && self.due_at.is_none() {
                    self.state.now = Some(Instant::now());
                    self.step();
                }
                return true;
            }
            Event::Touch(dev, phase, fx, fy, at) => {
                let s = zoomed(scale, &self.current);
                self.finger(dev, phase, fx / s, fy / s, at);
                return true;
            }
            Event::Played(phase, x, y, at) => {
                if self.display.is_none() && phase == touch::Phase::Down {
                    // Headless, what is under the finger is known once drawn.
                    let live = self.state.now.take();
                    let mut cv = canvas::Canvas::new(width, height, zoomed(scale, &self.current), fonts);
                    paint::draw(&mut cv, &self.current, &mut self.state);
                    self.state.now = live;
                }
                self.finger(0, phase, x, y, at);
                return true;
            }
            Event::Scene(s) => {
                self.trace.perf.scene(&s);
                return true;
            }
            Event::PlayEnd(st) => {
                self.trace.perf.scene("");
                eprintln!("phone-paint: play: {}", if st["error"] == "" { "done".to_string() } else { st["error"].to_string() });
                (self.play, self.play_state) = (None, st);
                self.stats_due = Some(Instant::now() + STATS_WAIT);
                if self.shell_gpu {
                    (self.out)(&serde_json::json!({"t": "stats"}));
                } else {
                    self.write_stats(None);
                }
                return true;
            }
        };
        let Ok(m) = serde_json::from_str::<Msg>(&line) else { return true };
        match m.t.as_str() {
            "frame" | "patch" => {
                self.frame(&m.t, &line);
                if self.warms {
                    self.warm_forms();
                }
            }
            "snap" => self.snap(&m),
            "power" => self.power(&m),
            "memory" => self.memory(&m.level),
            "rate" | "fps" => {
                if m.t == "rate" {
                    set_rate(self.display.as_mut(), &mut self.pace, self.timing.as_mut(), m.hz, self.out);
                } else {
                    self.pace.cap(m.max);
                }
                if let Some(t) = self.timing.as_mut() {
                    t.set_period(self.pace.step());
                }
                self.state.period = self.pace.step();
            }
            "stats" => {
                if let Some(d) = self.display.as_mut() {
                    d.poll();
                    flips_to_perf(d, &mut self.trace.perf, self.out);
                }
                self.write_stats(m.gpu.as_ref());
            }
            // Headless, the Shell's touches are taken as from a touchscreen
            // of the frame's size (the selftest's touch steps) and answered
            // as the panel's renderer answers its own; on a panel only the
            // touchscreen touches.
            "touch" if self.display.is_none() && matches!(m.phase.as_str(), "down" | "move" | "up" | "cancel") => {
                let at = self.played_at(&m.phase, m.ms);
                let ms = m.ms.filter(|ms| ms.is_finite() && *ms >= 0.0).map(|ms| ms.round() as u64);
                self.played_touch(&m.phase, m.x, m.y, at, ms)
            }
            "keys" => {
                if let Ok(v) = serde_json::from_str::<serde_json::Value>(&line) {
                    self.keytime.set(&v);
                }
            }
            "alive" => (self.out)(&serde_json::json!({"t": "alive", "n": m.n})),
            "outer" => {
                if let Some(o) = self.outer.as_mut() {
                    (self.out)(&o.take(&line, &self.current.lang));
                }
            }
            "quit" => return false,
            _ => {}
        }
        true
    }

    /// A touchscreen's report (or PHONE_PAINT_PLAY's) at (x, y), logical
    /// pixels, made at `at`: the renderer's to follow (drag.rs), else the
    /// Shell's, with its id.
    fn finger(&mut self, dev: u32, phase: touch::Phase, x: f32, y: f32, at: perf::Stamp) {
        if phase == touch::Phase::Down {
            self.finger_ends_run();
        }
        let (x, y, inset) = self.on_frame(x, y);
        let takes = takes_touch(self.lit, self.on_panel || self.display.is_none(), &self.current);
        if phase == touch::Phase::Down && self.lit && takes == self.deaf {
            self.deaf = !takes;
            if self.deaf {
                eprintln!("phone-paint: a finger dropped: {}", if look::Look::of(&self.current).zoom > 0.0 { "the frame is magnified" } else { "the panel shows no frame yet" });
            }
        }
        let hit = (phase == touch::Phase::Down && takes).then(|| paint::hit(&self.state, x, y));
        let whose = self.dragged(dev, phase, x, y, at.at, takes, hit.as_ref());
        if matches!(whose, drag::Touch::Mine) {
            return;
        }
        if let Some(mut m) = touched(dev, phase, x, y, at.at, takes, &self.state, &mut self.touching) {
            if matches!(whose, drag::Touch::Caught) {
                m["caught"] = true.into();
            }
            if inset {
                on_inset(&mut m);
            }
            perf::INPUTS.stamp(&mut m, perf::Kind::Touch, at);
            aged(&mut m, at.at);
            (self.out)(&m);
        }
    }

    /// When a phase the Shell played was, on the monotonic clock: `ms` into
    /// its gesture from the down, as a touchscreen's report has the
    /// kernel's time, or with none when it is taken. A fling's speed is
    /// the finger's, not when a busy machine got round to each report (a
    /// frame drawn between the last move and the lift made a flick look
    /// held still).
    fn played_at(&mut self, phase: &str, ms: Option<f64>) -> Duration {
        let now = perf::mono();
        let ms = ms.filter(|ms| ms.is_finite() && *ms >= 0.0).map(|ms| Duration::from_secs_f64(ms / 1000.0));
        if phase == "down" {
            self.played_from = now.saturating_sub(ms.unwrap_or_default());
        }
        ms.map_or(now, |ms| self.played_from + ms)
    }

    /// A frame or a patch: merged with those waiting right behind it (on a
    /// panel), drawn, and put on the panel, or headless timed.
    /// A touch the Shell played on a renderer of no panel at `at` (a
    /// monotonic clock): what it came down on is found on the frame drawn
    /// settled. Its answer says the time it was played with (ms), as one
    /// from a touchscreen says its report's, and its down how long ago it
    /// was played (age).
    fn played_touch(&mut self, phase: &str, x: f32, y: f32, at: Duration, ms: Option<u64>) {
        let ph = match phase {
            "down" => touch::Phase::Down,
            "move" => touch::Phase::Move,
            "up" => touch::Phase::Up,
            _ => touch::Phase::Cancel,
        };
        let (x, y, inset) = self.on_frame(x, y);
        let hit = (ph == touch::Phase::Down).then(|| {
            let live = self.state.now.take();
            let mut cv = canvas::Canvas::new(self.width, self.height, zoomed(self.scale, &self.current), self.fonts);
            paint::draw(&mut cv, &self.current, &mut self.state);
            self.state.now = live;
            paint::hit(&self.state, x, y)
        });
        let whose = self.dragged(0, ph, x, y, at, self.lit, hit.as_ref());
        if !matches!(whose, drag::Touch::Mine) {
            let mut t = touch_msg(0, phase, x, y, hit.as_ref(), ms);
            if matches!(whose, drag::Touch::Caught) {
                t["caught"] = true.into();
            }
            if inset {
                on_inset(&mut t);
            }
            aged(&mut t, at);
            (self.out)(&t);
        }
    }

    /// A finger at (x, y), logical pixels, put on the frame, and whether it
    /// is on the inset rows: one above or below the frame is on a whole
    /// phone's dark rows there (touch.rs; on a renderer of no panel, the
    /// Shell's touch step's), and is on the frame's edge, as one moving
    /// out of it stays. Its down says what is drawn on that edge, and that
    /// it is the inset's (`inset` in its `hit`): the Shell takes a swipe
    /// from there as from the edge, and no tap.
    fn on_frame(&self, x: f32, y: f32) -> (f32, f32, bool) {
        let s = zoomed(self.scale, &self.current);
        let (w, h) = (self.width as f32 / s, self.height as f32 / s);
        (x.clamp(0.0, w - 0.01), y.clamp(0.0, h - 0.01), !(0.0..h).contains(&y))
    }

    fn frame(&mut self, t: &str, line: &str) {
        self.received += 1;
        let t_in = Instant::now();
        let Ok(v) = serde_json::from_str::<serde_json::Value>(line) else { return };
        let mut marks = Marks::default();
        take_frame(&mut self.doc, t, v, self.dump.as_mut(), &mut marks);
        // On the panel, frames waiting already go into this one: no more
        // are drawn than it shows.
        if self.display.is_some() && self.lit {
            let merged = self.inbox.frames(&mut self.doc, self.dump.as_mut(), &mut marks);
            #[cfg(test)]
            self.taken.extend(std::iter::repeat_n(t_in, merged as usize));
            self.received += merged;
        }
        self.state.frame = self.received;
        let now = perf::mono();
        self.trace.perf.named(&marks.ids, &marks.stamps, marks.start, now);
        self.trace.perf.answered(&marks.answers, &marks.answer_stamps, now);
        self.trace.perf.present(marks.present);
        if let Some(p) = &self.play {
            let _ = p.frames.send(self.doc.clone());
        }
        if let Some(d) = self.display.as_ref() {
            self.trace.puts = d.puts;
        }
        match serde_json::from_value::<frame::Frame>(self.doc.clone()) {
            Ok(f) => {
                self.current = f;
                let fresh = self.current.transition.as_ref().filter(|t| t.n != self.last_tn).map(|t| t.kind.clone());
                if let Some(t) = &self.current.transition {
                    self.last_tn = t.n;
                }
                let under = self.drag_frame(fresh.is_some());
                if self.display.is_none() {
                    self.timed(t_in);
                }
                if !self.lit {
                    self.stale = true;
                } else if self.display.is_some() {
                    self.show_frame(fresh, under);
                }
                self.drag_anchored();
                self.screen.clone_from(&self.current.screen);
            }
            Err(e) => eprintln!("phone-paint: bad frame: {e}"),
        }
        // What it named reached nothing new on the panel (off, the same
        // picture, the frame unreadable).
        if self.trace.perf.naming() {
            self.trace.perf.photon(perf::Photon::Unchanged);
        }
        if let Some(d) = self.display.as_mut() {
            flips_to_perf(d, &mut self.trace.perf, self.out);
        } else {
            tell_shown(&mut self.trace.perf, self.out);
        }
        if let Some(m) = paint::layout_msg(&mut self.state) {
            (self.out)(&m);
        }
    }

    /// Headless: the frame laid out, and its steps timed as the panel would
    /// draw them (timing.rs).
    fn timed(&mut self, t_in: Instant) {
        let parsed = timing::ms(t_in);
        let t_layout = Instant::now();
        let mut cv = canvas::Canvas::new(self.width, self.height, zoomed(self.scale, &self.current), self.fonts);
        paint::layout(&mut cv, &self.current, &mut self.state);
        let laid_out = timing::ms(t_layout);
        let mut shown = None;
        if let Some(steps) = self.timing.as_mut().map(|t| t.frame(&self.current)) {
            shown = steps.shown;
            // Headless, drawn is on the panel.
            for (i, ms) in steps.draw.iter().chain(&steps.transition).enumerate() {
                self.trace.perf.drew(Duration::from_secs_f64(ms / 1000.0));
                self.trace.perf.handed(Duration::ZERO, i > 0, None);
            }
            if self.report {
                (self.out)(&serde_json::json!({"t": "drawn", "n": self.received, "parse_ms": parsed, "layout_ms": laid_out,
                    "draw_ms": steps.draw, "transition_ms": steps.transition}));
            }
        }
        self.trace.perf.photon(perf::Photon::At(shown.unwrap_or_else(perf::mono)));
    }

    /// The frame just taken, on the panel: drawn, then the first step of
    /// the transition it starts or of the one running, else the frame
    /// itself; what moves goes on from the loop (`step`), messages and
    /// input taken between its steps. A frame starting a transition while
    /// one runs turns that one round where it is if it goes Back to where
    /// that came from, else starts from the screen as shown
    /// (`motion::turn`): nothing jumps to its end, nothing waits for it.
    /// A page a finger drags goes on over a frame of its own page; the
    /// frame of the page it went through to shows with no transition
    /// (`drag::Under`).
    fn show_frame(&mut self, fresh: Option<String>, under: drag::Under) {
        let (width, height, scale, fonts) = (self.width, self.height, self.scale, self.fonts);
        let fresh = match under {
            drag::Under::Kept => return self.draw_under(),
            drag::Under::Landed => {
                self.stepped = true;
                None
            }
            drag::Under::Cut(pic) => {
                (self.stepped, self.cut) = (true, pic);
                fresh
            }
            drag::Under::None => fresh,
        };
        let t0 = Instant::now();
        let still = self.current.motion == "off";
        // Not through the magnifier or a colour filter: a transition moves
        // the pictures as drawn.
        let plain = self.current.motion.is_empty() && look::Look::of(&self.current).plain();
        let kind = fresh.and_then(|k| motion::Kind::parse(&k)).filter(|_| plain && self.on_panel);
        let before = paint::overlay_panel(&self.state, self.last_s);
        let origin = self.current.transition.as_ref().and_then(|t| t.origin.clone());
        let mut home = self.current.transition.as_ref().is_some_and(|t| t.home);
        // A page opening grows out of what the frame before showed.
        let mut grow = origin.as_ref().filter(|_| kind == Some(motion::Kind::Push)).and_then(|o| paint::origin_rect(&self.state, self.last_s, o));
        // Turned round, a page goes back the way it came, growing or sliding.
        let mut turned = None;
        let running = self.run.take().filter(|_| plain);
        // What a transition starting now leaves, kept before the frame is
        // drawn over it.
        let (start, carried) = match (kind, running) {
            (Some(k), Some(r)) => match motion::turn(r.progress.kind, &r.from, k, &self.current.screen) {
                motion::Turn::Back => {
                    let progress = r.progress.back(k, t0);
                    turned = Some(r.grow);
                    home |= r.home;
                    r.leave(&mut self.spare);
                    (Some((self.kept(None), progress)), None)
                }
                motion::Turn::Over => {
                    let progress = r.progress.after(k, t0);
                    (Some((self.kept(Some(r)), progress)), None)
                }
            },
            (Some(k), None) => (Some((self.kept(None), motion::Progress::new(k, t0))), None),
            (None, r) => (None, r),
        };
        if let Some(c) = self.cut.take() {
            give_back(&mut self.spare, c.take());
        }
        let s = zoomed(scale, &self.current);
        self.state.now = if still { None } else { Some(t0) };
        self.state.moving = start.is_some() || carried.is_some();
        let was_idle = paint::idle_shown(&self.state);
        let changed = redraw(&mut self.layers, width, height, s, fonts, &self.current, &mut self.state);
        #[cfg(test)]
        std::thread::sleep(self.slow_draw);
        let idle = if kind == Some(motion::Kind::Pop) { paint::idle_shown(&self.state) } else { was_idle };
        let painted: usize = changed.iter().map(|r| (r.x1 - r.x0) * (r.y1 - r.y0)).sum();
        self.trace.drawn(t0, painted as f32 / (width * height) as f32);
        let look = looks(&mut self.gpu, &self.layers, width, height, s, fonts, &self.current, &mut self.state);
        self.last_s = s;
        // Back to the launcher the page shrinks back into what it shows.
        if kind == Some(motion::Kind::Pop) {
            grow = origin.as_ref().and_then(|o| paint::origin_rect(&self.state, s, o));
        }
        let grow = turned.unwrap_or(grow);
        let mut run = match (start, carried) {
            (Some((old, progress)), _) => self.begin(old, progress, before, grow, s, idle, home),
            (None, Some(r)) => Some(self.renew(r, s, &changed)),
            _ => None,
        };
        if !still && (run.is_some() || paint::animating(&self.state)) {
            self.motion(true);
        }
        let Some(d) = self.display.as_mut() else { return };
        let t1 = Instant::now();
        let moved = self.stepped;
        let gave_up = match look {
            Ok(Some(o)) => {
                run = None;
                show_cpu(d, &o, None, s, fonts, &mut self.ptr);
                false
            }
            Ok(None) if run.is_some() => match self.gpu.as_mut().map(|g| g.compose(&mut self.layers)) {
                Some(Err(e)) => give_up(d, &mut self.gpu, &mut self.layers, fonts, e),
                _ => false,
            },
            Ok(None) => present(d, &mut self.gpu, &mut self.layers, (!moved).then_some(&changed), s, fonts, &mut self.ptr, moved),
            Err(e) => give_up(d, &mut self.gpu, &mut self.layers, fonts, e),
        };
        self.on_panel = !gave_up;
        if gave_up {
            (self.redo, self.stepped) = (true, false);
            self.schedule(false);
            return;
        }
        if run.is_some() {
            self.run = run;
            self.trace.moving(true);
            self.step();
            return;
        }
        if moved || !changed.is_empty() {
            self.trace.shown(t1, d);
        }
        self.stepped = false;
        self.schedule(true);
    }

    /// The picture a transition starting now leaves: the step on the panel
    /// of the one running (shown, which it takes over from), or of a drag
    /// the frame cut short, else the frame on the panel; on the GPU kept as
    /// `gpu::Pic::Kept`, none returned.
    fn kept(&mut self, shown: Option<Run>) -> Option<tiny_skia::Pixmap> {
        let Some(g) = self.gpu.as_mut() else {
            return match shown {
                Some(mut r) => {
                    let pic = r.out.take().or(r.old.take());
                    r.leave(&mut self.spare);
                    pic
                }
                None => Some(self.cut.take().unwrap_or_else(|| spare_pixmap(&mut self.spare, self.layers.screen(), true))),
            };
        };
        let which = match shown {
            // No step of it shown: the picture it kept is on the panel.
            Some(r) if r.first => return None,
            Some(_) => gpu::Pic::Step,
            None => gpu::Pic::Screen(g.front()),
        };
        if let (Err(e), Some(d)) = (g.keep(which), self.display.as_mut()) {
            give_up(d, &mut self.gpu, &mut self.layers, self.fonts, e);
        }
        None
    }

    /// A transition from old (on the GPU, kept already) to the frame just
    /// drawn, at progress (on a spring where Appearance asks for one and
    /// the plan can go past its end); none where the two make none.
    #[allow(clippy::too_many_arguments)]
    fn begin(&mut self, old: Option<tiny_skia::Pixmap>, progress: motion::Progress, before: Option<(motion::Panel, f32, bool)>, grow: Option<motion::Panel>, s: f32, idle: bool, home: bool) -> Option<Run> {
        if self.gpu.is_none() && old.is_none() {
            return None;
        }
        let (w, h) = self.layers.size();
        let plan = motion::Plan::new(progress.kind, &self.state, before, grow, s, (w as usize, h as usize), idle, home)?;
        let progress = progress.sprung(self.current.appearance.spring && plan.springs());
        let grow = matches!(plan, motion::Plan::Grow { .. }).then_some(grow).flatten();
        let new = self.layers.screen();
        let made = old.as_ref().map_or_else(Vec::new, |o| made_for(&plan, spare(&mut self.spare, new.data().len()), o, new, &self.state, s, self.fonts));
        let (top, bottom) = motion::moving_rows(progress.kind, &self.state, s, h as usize);
        let damage = vec![kms::Rect { x0: 0, y0: top, x1: w as usize, y1: bottom }];
        Some(Run { plan, progress, from: self.screen.clone(), before, grow, idle, home, old, made, out: None, behind: false, damage, first: true, whole: true })
    }

    /// The transition running, on to the frame just drawn (one starting
    /// none), which changed `changed`: that frame its new picture, its rows
    /// as that frame has them.
    fn renew(&self, mut r: Run, s: f32, changed: &[kms::Rect]) -> Run {
        let (w, h) = self.layers.size();
        let (w, h) = (w as usize, h as usize);
        let plan = motion::Plan::new(r.progress.kind, &self.state, r.before, r.grow, s, (w, h), r.idle, r.home).unwrap_or(r.plan);
        let (top, bottom) = motion::moving_rows(r.progress.kind, &self.state, s, h);
        let moving = kms::Rect { x0: 0, y0: top, x1: w, y1: bottom };
        let new = self.layers.screen().data();
        if plan != r.plan || moving != r.damage[0] {
            if let Some(old) = &r.old {
                r.made = made_for(&plan, std::mem::take(&mut r.made), old, self.layers.screen(), &self.state, s, self.fonts);
            }
            (r.plan, r.damage, r.whole, r.behind) = (plan, vec![moving], true, false);
            return r;
        }
        for c in changed {
            if !r.made.is_empty() {
                plan.remade(&mut r.made, new, w, c.x0, c.y0, c.x1, c.y1);
            }
            for (y0, y1) in [(c.y0, c.y1.min(top)), (c.y0.max(bottom), c.y1)] {
                if y0 < y1 {
                    r.damage.push(kms::Rect { x0: c.x0, y0, x1: c.x1, y1 });
                }
            }
        }
        r
    }

    /// Before a transition's step at t0: what its frame set moving (a
    /// toast, a banner, a glide, a scroll) moves on in its new picture, as
    /// a frame carried mid-way would (`renew`), so it is not held at its
    /// start and shown at its end. Only what changed is painted. True: the
    /// GPU failed, the transition is given up (as a step failing).
    fn carry_motion(&mut self, t0: Instant, s: f32) -> bool {
        if self.run.as_ref().is_none_or(|r| r.progress.done(t0)) || self.state.now.is_none() || !paint::animating(&self.state) {
            return false;
        }
        self.state.now = Some(t0);
        let changed = redraw(&mut self.layers, self.width, self.height, s, self.fonts, &self.current, &mut self.state);
        if changed.is_empty() {
            return false;
        }
        if let Some(Err(e)) = self.gpu.as_mut().map(|g| g.compose(&mut self.layers)) {
            if let Some(d) = self.display.as_mut() {
                give_up(d, &mut self.gpu, &mut self.layers, self.fonts, e);
            }
            if let Some(r) = self.run.take() {
                r.leave(&mut self.spare);
            }
            (self.redo, self.on_panel, self.stepped) = (true, false, false);
            return true;
        }
        if let Some(r) = self.run.take() {
            self.run = Some(self.renew(r, s, &changed));
        }
        false
    }

    /// What moves, a step on: the transition's at its progress now, its
    /// frame at its end; what a finger drags (drag.rs); an animation's (a
    /// scroll, a glide, a banner) the frame drawn again. Then when the
    /// next is due.
    fn step(&mut self) {
        if self.run.is_none() {
            if self.drag_step() {
                return;
            }
            // Under a page dragged or gone through nothing else shows.
            if self.pull.is_some() {
                return self.schedule(false);
            }
        }
        let (width, height, scale, fonts) = (self.width, self.height, self.scale, self.fonts);
        if self.display.is_none() {
            return;
        }
        let s = zoomed(scale, &self.current);
        let t0 = Instant::now();
        if self.carry_motion(t0, s) {
            return self.schedule(true);
        }
        let Some(d) = self.display.as_mut() else { return };
        self.trace.puts = d.puts;
        if let Some(run) = self.run.as_mut().filter(|r| !r.progress.done(t0)) {
            let p = run.progress.at(t0);
            let res = match self.gpu.as_mut() {
                Some(g) => {
                    let new = gpu::Pic::Screen(g.front());
                    let behind = if run.behind { Ok(()) } else { behind_on_gpu(g, &run.plan, &self.state, self.layers.size(), s, fonts) };
                    run.behind = true;
                    behind.and_then(|()| g.transition(&run.plan, p, gpu::Pic::Kept, new)).and_then(|()| {
                        self.trace.step(t0);
                        let t1 = Instant::now();
                        g.show(d, gpu::Pic::Step, None).map(|()| t1)
                    })
                }
                None => {
                    let new = self.layers.screen();
                    let out = run.out.get_or_insert_with(|| spare_pixmap(&mut self.spare, new, false));
                    if let Some(old) = &run.old {
                        run.plan.step(out.data_mut(), old.data(), new.data(), &run.made, new.width() as usize, p);
                    }
                    self.trace.step(t0);
                    let t1 = Instant::now();
                    // After the first step only the rows that move change:
                    // the panel need not compare whole pictures to find them.
                    d.show(out, (!run.first && !run.whole).then_some(&run.damage[..]));
                    run.damage.truncate(1);
                    Ok(t1)
                }
            };
            match res {
                Ok(t1) => {
                    let wait = self.trace.shown(t1, d);
                    self.cost = t0.elapsed().saturating_sub(wait).max(self.cost * 7 / 8);
                    (run.first, run.whole) = (false, false);
                    self.stepped = true;
                }
                Err(e) => {
                    give_up(d, &mut self.gpu, &mut self.layers, fonts, e);
                    self.run = None;
                    (self.redo, self.on_panel, self.stepped) = (true, false, false);
                }
            }
            self.schedule(true);
            return;
        }
        // The transition ended, its frame back on the panel; or an
        // animation steps on.
        let mut moved = std::mem::take(&mut self.stepped);
        if let Some(r) = self.run.take() {
            // Over by its first step (its frame took longer to draw than
            // it lasts): none of it reached the panel, its frame neither.
            moved |= r.first;
            r.leave(&mut self.spare);
        }
        self.state.moving = false;
        let mut changed = Vec::new();
        if self.state.now.is_some() && paint::animating(&self.state) {
            self.state.now = Some(t0);
            changed = redraw(&mut self.layers, width, height, s, fonts, &self.current, &mut self.state);
            let painted: usize = changed.iter().map(|r| (r.x1 - r.x0) * (r.y1 - r.y0)).sum();
            self.trace.drawn(t0, painted as f32 / (width * height) as f32);
        }
        let t1 = Instant::now();
        if show(d, &mut self.gpu, &mut self.layers, &changed, moved, width, height, s, fonts, &self.current, &mut self.state, &mut self.ptr) {
            (self.redo, self.on_panel) = (true, false);
        }
        let shown = moved || !changed.is_empty();
        if shown {
            let wait = self.trace.shown(t1, d);
            self.cost = t0.elapsed().saturating_sub(wait).max(self.cost * 7 / 8);
        }
        self.schedule(shown);
    }

    /// After a step or a frame: while something moves the next step is due
    /// what steps take, and STEP_LEAD, before the panel takes the next
    /// picture, a period after this one (a period after one that showed
    /// nothing); the Shell is told when motion starts and stops (pace.rs),
    /// the steps' times are written at its end.
    fn schedule(&mut self, shown: bool) {
        let animates = self.state.now.is_some() && paint::animating(&self.state) && self.pull.is_none();
        let moves = self.lit && self.display.is_some() && (self.run.is_some() || animates || self.drag_moving());
        self.trace.moving(self.run.is_some());
        self.motion(moves);
        self.unsettled(moves && animates);
        if !moves {
            self.due_at = None;
            self.trace.end();
            return;
        }
        let period = self.pace.step();
        self.due_at = Some(Instant::now() + if shown { period.saturating_sub(self.cost + STEP_LEAD) } else { period });
    }

    /// Motion began or settled: the Shell is told (pace.rs); the warm-up
    /// waits while something moves.
    fn motion(&mut self, on: bool) {
        if let Some(m) = self.pace.motion(on) {
            if self.warms {
                warm::GATE.moving(on);
            }
            (self.out)(&m);
        }
    }

    /// The frame on the panel moving pace::UNSETTLED without a pause never
    /// settles: the log says so once, naming what moves; it is drawn on as
    /// ever.
    fn unsettled(&mut self, animates: bool) {
        if !self.settle.unsettled(self.received, animates.then(self.clock)) {
            return;
        }
        let hz = (1.0 / self.pace.step().as_secs_f64()).round();
        let line = format!(
            "{}: still moving {} ms into its motion on the panel, never settling: {}; drawn on at {hz} Hz",
            self.current.screen,
            pace::UNSETTLED.as_millis(),
            paint::moving(&self.state).join(", ")
        );
        eprintln!("phone-paint: {line}");
        #[cfg(test)]
        self.logged.push(line);
    }

    /// A snapshot: the settled picture, as the protocol asks.
    fn snap(&mut self, m: &Msg) {
        let live = self.state.now.take();
        let s = zoomed(self.scale, &self.current);
        let mut cv = canvas::Canvas::new(self.width, self.height, s, self.fonts);
        paint::draw(&mut cv, &self.current, &mut self.state);
        if let Some(out) = looked(&cv.pm, self.width, self.height, s, self.fonts, &self.current, &mut self.state, false) {
            cv.pm = out;
        }
        self.state.now = live;
        let path = std::path::Path::new(&self.snap_dir).join(format!("{}.png", m.name));
        let res = cv.png().and_then(|png| {
            std::fs::create_dir_all(&self.snap_dir).map_err(|e| e.to_string())?;
            std::fs::write(&path, png).map_err(|e| e.to_string())?;
            if self.skin {
                let body = skin::skinned(&cv.pm, &self.keypad, cv.s, self.fonts);
                std::fs::write(path.with_extension("skin.png"), body.png()?).map_err(|e| e.to_string())?;
            }
            // A flip's outer display as its panel holds it, 1-bit.
            if let Some(o) = &self.outer {
                std::fs::write(path.with_extension("outer.pbm"), o.picture().pbm()).map_err(|e| e.to_string())?;
            }
            Ok(())
        });
        let mut reply = serde_json::json!({"t": "snapped", "name": m.name, "err": res.err().unwrap_or_default()});
        if m.echo {
            reply["frame"] = self.doc.clone();
        }
        (self.out)(&reply);
    }

    /// The panel on or off, as the last "power" waiting says; each answered.
    fn power(&mut self, m: &Msg) {
        let (on, more) = self.inbox.powers(m.on.unwrap_or(true));
        let (was, t0) = (self.lit, Instant::now());
        let res = self.display.as_mut().map_or(Ok(None), |d| d.power(on));
        let ms = t0.elapsed().as_millis() as u64;
        let warn = res.as_ref().ok().cloned().flatten();
        if self.display.is_some() && (on != was || res.is_err()) {
            match (&res, &warn) {
                (Err(e), _) => eprintln!("phone-paint: panel {}: {e} ({ms} ms)", if on { "on" } else { "off" }),
                (Ok(_), Some(w)) => eprintln!("phone-paint: panel {} in {ms} ms, but {w}", if on { "on" } else { "off" }),
                (Ok(_), None) => eprintln!("phone-paint: panel {} in {ms} ms", if on { "on" } else { "off" }),
            }
        }
        if res.is_ok() {
            self.lit = on;
        }
        if self.warms {
            warm::GATE.lit(self.lit);
        }
        if !self.lit {
            (self.on_panel, self.run, self.stepped) = (false, None, false);
            if let Some(d) = self.display.as_mut() {
                flips_to_perf(d, &mut self.trace.perf, self.out);
            }
            self.trace.perf.unseen();
            tell_shown(&mut self.trace.perf, self.out);
            self.ptr.due = false;
            self.drag_reset();
            self.schedule(false);
            for (dev, (x, y, down)) in std::mem::take(&mut self.touching) {
                (self.out)(&touch_msg(dev, touch::Phase::Cancel.name(), x, y, None, Some(whole_ms(perf::mono().saturating_sub(down)))));
            }
        }
        // Lit again it puts the current frame on the panel whole (a step the
        // panel going off cut short may be there) and takes touches on it,
        // whether or not a frame came meanwhile: the Shell sends none where
        // nothing changed, and its next one may be minutes away.
        if self.lit && !was {
            self.stale = false;
            if let Some(d) = self.display.as_mut() {
                self.state.now = None;
                let s = zoomed(self.scale, &self.current);
                let changed = redraw(&mut self.layers, self.width, self.height, s, self.fonts, &self.current, &mut self.state);
                self.stepped = false;
                self.redo |= show(d, &mut self.gpu, &mut self.layers, &changed, true, self.width, self.height, s, self.fonts, &self.current, &mut self.state, &mut self.ptr);
                self.on_panel = !self.redo;
            }
        }
        let mut reply = serde_json::json!({"t": "power", "on": self.lit, "err": res.err().unwrap_or_default(), "ms": ms});
        if let Some(w) = warn {
            reply["warn"] = w.into();
        }
        // Each "power" is answered, those taken with it too.
        for _ in 0..=more {
            (self.out)(&reply);
        }
        if was && !self.lit {
            self.release();
        }
    }
}

/// The page flips completed since last asked, to perf.rs, and the app
/// starts and surfaces' frames they showed to the Shell.
fn flips_to_perf(d: &mut kms::Display, p: &mut perf::Perf, out: fn(&serde_json::Value)) {
    let (period, blanks) = (d.period(), d.counts_blanks());
    for (n, t, f) in d.flipped.drain(..) {
        p.flipped(n, t, period);
        p.flip_times(t, f, blanks);
    }
    tell_shown(p, out);
}

/// An app's first page reached the panel this long after its start, in
/// whole ms (23-renderer-protocol.md §3 `shown`); a surface's frame a
/// frame named reached it (`presented`).
fn tell_shown(p: &mut perf::Perf, out: fn(&serde_json::Value)) {
    for (app, ms) in p.take_shown() {
        out(&serde_json::json!({"t": "shown", "app": app, "ms": ms.round() as u64}));
    }
    for (surface, seq) in p.take_presented() {
        out(&serde_json::json!({"t": "presented", "surface": surface, "seq": seq}));
    }
}

/// The GL renderer drawing, on the panel or (headless) timing the steps;
/// None on the CPU path.
fn gl_of(gpu: &Option<gpu::Gpu>, timing: &Option<timing::Timing>) -> Option<String> {
    gpu.as_ref().map(gpu::Gpu::renderer).or_else(|| timing.as_ref().and_then(timing::Timing::gl))
}

/// What a summary of perf.rs says of the renderer: drawn on a panel or
/// headless (or paced, or vblank), the GPU path and its GL renderer, the frame's size
/// and scale, the panel's, whether PHONE_PAINT_TARGET set the size, the
/// rate, PHONE_PAINT_PLAY's state.
#[allow(clippy::too_many_arguments)]
fn about(gl: Option<String>, ask: gpu::Ask, (w, h, s): (u32, u32, f32), panel: Option<(&str, (u32, u32))>, target: bool, pace: &pace::Pace, play: &serde_json::Value) -> serde_json::Value {
    let path = match (gl.is_some(), ask) {
        (false, _) | (_, gpu::Ask::Cpu) => "cpu",
        (true, gpu::Ask::Compose) => "compose",
        (true, gpu::Ask::Raster) => "raster",
        (true, gpu::Ask::Soft) => "soft",
    };
    let mut v = serde_json::json!({
        "renderer": format!("{} {}", env!("CARGO_PKG_NAME"), env!("CARGO_PKG_VERSION")),
        "panel": panel.map_or("headless", |(kind, _)| kind),
        "gpu": path,
        "size": [w, h],
        "scale": s,
        "screen": panel.map_or([w, h], |(_, (pw, ph))| [pw, ph]),
        "target": target,
        "hz": (1.0 / pace.period().as_secs_f64()).round(),
    });
    if let Some(gl) = gl {
        v["gl"] = gl.into();
    }
    if !play.is_null() {
        v["play"] = play.clone();
    }
    v
}

/// The summary's "memory", bytes: what the caches of this (the drawing)
/// thread hold, what malloc holds in use and free, the resident memory
/// split into the process's own (anon) and the mapped files' pages (file:
/// the fonts, the binary), and what is locked in memory (the fonts where
/// allowed, canvas::font_file), from /proc/self/status.
fn memory() -> serde_json::Value {
    let (images, patches, icons, outlines, icon_count) = canvas::cached();
    let mut v = serde_json::json!({
        "images": images, "patches": patches, "icons": icons, "icon_count": icon_count,
        "outlines": outlines, "coverage": canvas::coverage_bytes(), "warm": warm::GATE.bytes(),
    });
    // mallinfo, not mallinfo2 (glibc 2.33): build machines have older
    // glibc; its int counters wrap only past 2 GB.
    #[cfg(target_env = "gnu")]
    {
        // SAFETY: mallinfo only reads the allocator's counters.
        let m = unsafe { libc::mallinfo() };
        let b = |n: libc::c_int| n as u32 as u64;
        v["malloc"] = serde_json::json!({"in_use": b(m.uordblks) + b(m.hblkhd), "free": b(m.fordblks), "mapped": b(m.hblkhd), "arena": b(m.arena)});
    }
    let status = std::fs::read_to_string("/proc/self/status").unwrap_or_default();
    for (field, key) in [("RssAnon:", "rss_anon"), ("RssFile:", "rss_file"), ("RssShmem:", "rss_shmem"), ("VmLck:", "locked")] {
        if let Some(kb) = status.lines().find_map(|l| l.strip_prefix(field)?.trim().strip_suffix(" kB")?.parse::<u64>().ok()) {
            v[key] = (kb * 1024).into();
        }
    }
    v
}

/// PHONE_PAINT_TARGET's size: "480x640", or with the scale, "480x640@2"
/// (2 unless given).
fn target_size(v: &str) -> Option<(u32, u32, f32)> {
    let (size, s) = v.split_once('@').map_or((v, Some(2.0)), |(a, b)| (a, b.parse::<f32>().ok()));
    let (w, h) = size.split_once('x')?;
    let (w, h, s) = (w.parse::<u32>().ok()?, h.parse::<u32>().ok()?, s?);
    (w > 0 && h > 0 && s > 0.0).then_some((w, h, s))
}

/// What frames name for perf.rs (23-renderer-protocol.md §3, features
/// "latency", "answer" and "presented"): the inputs whose effect they first
/// show (`in`) and the Shell's stamps of each (`in_t`), the inputs typed
/// into a live field whose app's page they show (`ans`, `ans_t`), an app's
/// first page and when its process started (`start`, CLOCK_MONOTONIC µs),
/// the surfaces' frames whose writers wait for them to be on the panel
/// (`present`).
#[derive(Default, Debug, PartialEq)]
struct Marks {
    ids: Vec<u64>,
    stamps: Vec<(u64, perf::ShellStamps)>,
    answers: Vec<u64>,
    answer_stamps: Vec<(u64, perf::ShellStamps)>,
    start: Option<(String, Duration)>,
    present: Vec<(String, u32)>,
}

/// The ids of a frame's `in` or `ans` into ids, with their stamps (its
/// `in_t` or `ans_t`, by place) into stamps.
fn take_ids(ids_v: Option<serde_json::Value>, stamps_v: Option<serde_json::Value>, ids: &mut Vec<u64>, stamps: &mut Vec<(u64, perf::ShellStamps)>) {
    let Some(v) = ids_v else { return };
    for (i, id) in v.as_array().into_iter().flatten().filter_map(|i| i.as_u64()).enumerate() {
        ids.push(id);
        let st = stamps_v.as_ref().and_then(|s| s.get(i)).and_then(|s| s.as_array()).filter(|s| s.len() == 4);
        if let Some(st) = st {
            let at = |k: usize| st[k].as_u64().unwrap_or(0);
            stamps.push((id, [at(0), at(1), at(2), at(3)]));
        }
    }
}

impl Marks {
    /// The marks of a frame message, taken out of it: the frame held is
    /// the screen alone (a snapshot's echo is compared with the Shell's).
    fn take(&mut self, v: &mut serde_json::Value) {
        let Some(o) = v.as_object_mut() else { return };
        take_ids(o.remove("in"), o.remove("in_t"), &mut self.ids, &mut self.stamps);
        take_ids(o.remove("ans"), o.remove("ans_t"), &mut self.answers, &mut self.answer_stamps);
        if let Some(st) = o.remove("start") {
            if let (Some(app), Some(at)) = (st["app"].as_str(), st["at"].as_u64()) {
                self.start = Some((app.to_string(), Duration::from_micros(at)));
            }
        }
        if let Some(p) = o.remove("present") {
            for f in p.as_array().into_iter().flatten() {
                if let (Some(s), Some(seq)) = (f["surface"].as_str(), f["seq"].as_u64().and_then(|n| u32::try_from(n).ok())) {
                    self.present.push((s.to_string(), seq));
                }
            }
        }
    }
}

/// A frame or a patch of one into doc (its marks into marks), the frame as
/// merged into the dump.
fn take_frame(doc: &mut serde_json::Value, t: &str, mut v: serde_json::Value, dump: Option<&mut std::fs::File>, marks: &mut Marks) {
    marks.take(&mut v);
    if t == "frame" {
        *doc = v;
    } else if let Some(p) = v.get("patch") {
        frame::merge(doc, p);
    }
    if let Some(f) = dump {
        let _ = writeln!(f, "{doc}");
    }
}

#[cfg(test)]
#[global_allocator]
static COUNTED: tests::Counted = tests::Counted;

#[cfg(test)]
mod tests {
    use super::*;

    /// The test allocator: the system's, counting each thread's
    /// allocations (tests run side by side on threads of their own).
    pub struct Counted;

    thread_local! {
        static ALLOCS: std::cell::Cell<(u64, u64)> = const { std::cell::Cell::new((0, 0)) };
    }

    fn counted(bytes: usize) {
        let _ = ALLOCS.try_with(|c| {
            let (n, b) = c.get();
            c.set((n + 1, b + bytes as u64));
        });
    }

    // SAFETY: the system allocator's, as asked.
    unsafe impl std::alloc::GlobalAlloc for Counted {
        unsafe fn alloc(&self, l: std::alloc::Layout) -> *mut u8 {
            counted(l.size());
            std::alloc::System.alloc(l)
        }
        unsafe fn alloc_zeroed(&self, l: std::alloc::Layout) -> *mut u8 {
            counted(l.size());
            std::alloc::System.alloc_zeroed(l)
        }
        unsafe fn realloc(&self, p: *mut u8, l: std::alloc::Layout, size: usize) -> *mut u8 {
            counted(size);
            std::alloc::System.realloc(p, l, size)
        }
        unsafe fn dealloc(&self, p: *mut u8, l: std::alloc::Layout) {
            std::alloc::System.dealloc(p, l)
        }
    }

    /// What f returns, and the allocations it made on this thread and
    /// their bytes.
    pub fn allocs<T>(f: impl FnOnce() -> T) -> (T, u64, u64) {
        let (n0, b0) = ALLOCS.with(|c| c.get());
        let out = f();
        let (n1, b1) = ALLOCS.with(|c| c.get());
        (out, n1 - n0, b1 - b0)
    }

    fn inbox(lines: &[&str]) -> (Inbox, mpsc::Sender<Event>) {
        let (tx, rx) = mpsc::channel();
        for l in lines {
            tx.send(Event::Line(l.to_string())).unwrap();
        }
        (Inbox { rx, held: VecDeque::new() }, tx)
    }

    fn rest(inbox: &mut Inbox) -> Vec<String> {
        let mut out = Vec::new();
        while let Some(ev) = inbox.queued() {
            out.push(match ev {
                Event::Line(l) => l,
                _ => "?".into(),
            });
        }
        out
    }

    // An arrow key held: the frames queued behind the one taken are drawn
    // as one, and counted each (the layout's number is the Shell's); a
    // snapshot asked for in between stays where it was, before the frames
    // after it.
    #[test]
    fn queued_frames_are_drawn_as_one() {
        let (mut ib, _tx) = inbox(&[
            r#"{"t":"patch","patch":{"focus":2}}"#,
            r#"{"t":"patch","patch":{"focus":3,"title":"B"}}"#,
            r#"{"t":"snap","name":"x"}"#,
            r#"{"t":"patch","patch":{"focus":4}}"#,
        ]);
        let mut doc = serde_json::json!({"t": "frame", "title": "A", "focus": 1});
        assert_eq!(ib.frames(&mut doc, None, &mut Marks::default()), 2);
        assert_eq!((doc["focus"].as_i64(), doc["title"].as_str()), (Some(3), Some("B")));
        assert_eq!(rest(&mut ib), [r#"{"t":"snap","name":"x"}"#, r#"{"t":"patch","patch":{"focus":4}}"#]);
    }

    // The inputs frames name (feature "latency"), those they name as
    // answered (feature "answer") and the surfaces' frames (feature
    // "presented") are not part of the frame held (a snapshot's echo is
    // compared with the Shell's); frames drawn as one name the inputs,
    // answers and surfaces' frames of each, and the last start.
    #[test]
    fn the_inputs_frames_name_are_taken_out_and_gathered() {
        let (mut ib, _tx) = inbox(&[
            r#"{"t":"patch","patch":{"focus":2},"in":[7],"ans":[4],"present":[{"surface":"web:b","seq":4}]}"#,
            r#"{"t":"patch","patch":{"focus":3},"in":[8,9],"in_t":[[10,20,0,30],[11,21,25,31]],"ans":[6,5],"ans_t":[[1,2,3,4]],"start":{"app":"com.phone.contacts","at":2500000}}"#,
            r#"{"t":"snap","name":"x"}"#,
        ]);
        let mut doc = serde_json::Value::Null;
        let mut marks = Marks::default();
        let first = serde_json::json!({"t": "frame", "focus": 1, "in": [5, 6], "present": [{"surface": "web:a", "seq": 7}, {"surface": "web:c"}, {"surface": "web:d", "seq": 1u64 << 33}]});
        take_frame(&mut doc, "frame", first, None, &mut marks);
        assert_eq!(doc, serde_json::json!({"t": "frame", "focus": 1}));
        ib.frames(&mut doc, None, &mut marks);
        assert_eq!(doc, serde_json::json!({"t": "frame", "focus": 3}));
        let stamps = vec![(8, [10, 20, 0, 30]), (9, [11, 21, 25, 31])];
        let present = vec![("web:a".to_string(), 7), ("web:b".to_string(), 4)];
        let want = Marks {
            ids: vec![5, 6, 7, 8, 9],
            stamps,
            answers: vec![4, 6, 5],
            answer_stamps: vec![(6, [1, 2, 3, 4])],
            start: Some(("com.phone.contacts".into(), Duration::from_millis(2500))),
            present,
        };
        assert_eq!(marks, want);
    }

    #[test]
    fn a_target_size_is_wxh_and_a_scale() {
        assert_eq!(target_size("480x640"), Some((480, 640, 2.0)));
        assert_eq!(target_size("640x480@1.5"), Some((640, 480, 1.5)));
        assert_eq!(target_size("480"), None);
        assert_eq!(target_size("0x640"), None);
        assert_eq!(target_size("480x640@x"), None);
    }

    // The panel turned off, on, off by a renderer behind on its messages:
    // it goes off once, not on and off again; the frame between keeps its
    // place, and every "power" is answered.
    #[test]
    fn queued_powers_go_as_the_last() {
        let (mut ib, tx) = inbox(&[r#"{"t":"power","on":true}"#, r#"{"t":"patch","patch":{"focus":2}}"#]);
        tx.send(Event::Line(r#"{"on":false,"t":"power"}"#.into())).unwrap();
        assert_eq!(ib.powers(false), (false, 2));
        assert_eq!(rest(&mut ib), [r#"{"t":"patch","patch":{"focus":2}}"#]);
        let (mut ib, _tx) = inbox(&[r#"{"t":"snap","name":"x"}"#]);
        assert_eq!(ib.powers(true), (true, 0));
        assert_eq!(rest(&mut ib), [r#"{"t":"snap","name":"x"}"#]);
    }


    // Each touch names its touchscreen, so that the Shell can drop those of
    // one plugged in while the phone is locked, and each touchscreen's
    // finger is followed on its own: one coming down and lifting on
    // another meanwhile leaves the first's moves and lifting to be told. A
    // played finger names none, as touches did before.
    #[test]
    fn each_touchscreens_finger_is_its_own() {
        let st = paint::State::default();
        let mut touching = Touching::new();
        let mut t = |dev, phase, x, y| touched(dev, phase, x, y, Duration::ZERO, true, &st, &mut touching);
        assert_eq!(t(1, touch::Phase::Down, 10.0, 10.0).map(|m| m["dev"].clone()), Some(1.into()));
        assert_eq!(t(2, touch::Phase::Down, 50.0, 50.0).map(|m| m["dev"].clone()), Some(2.into()));
        assert_eq!(t(2, touch::Phase::Up, 50.0, 50.0), Some(touch_msg(2, "up", 50.0, 50.0, None, Some(0))));
        assert_eq!(t(1, touch::Phase::Move, 10.5, 10.0), None, "less than a pixel from where the first one was");
        assert_eq!(t(1, touch::Phase::Move, 20.0, 10.0), Some(touch_msg(1, "move", 20.0, 10.0, None, Some(0))));
        assert_eq!(t(1, touch::Phase::Up, 20.0, 10.0), Some(touch_msg(1, "up", 20.0, 10.0, None, Some(0))));
        assert_eq!(t(1, touch::Phase::Up, 20.0, 10.0), None);
        let played = t(0, touch::Phase::Down, 5.0, 5.0).unwrap();
        assert!(played.get("dev").is_none(), "{played}");
        assert_eq!(touch_msg(3, "cancel", 1.0, 2.0, None, None), serde_json::json!({"t": "touch", "phase": "cancel", "x": 1.0, "y": 2.0, "dev": 3}));
    }

    // Each touch tells the Shell its report's time after the finger's down
    // (`ms`, whole milliseconds), by the stamps the touchscreen's reports
    // carry, not by when the frame loop got round to them: reports taken
    // all at once, a second after the finger came down, say 0, 40 and 101.
    // One the Shell played says the time it was played with; one played
    // with none says none.
    #[test]
    fn a_touch_says_its_reports_time() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let mut r = headless(fonts);
        r.handle(page("t/a", "light", "", 0));
        let m0 = perf::mono().saturating_sub(Duration::from_secs(1));
        let report = |us: u64, phase, y| Event::Touch(1, phase, 120.0, y, perf::Stamp { at: m0 + Duration::from_micros(us), src: perf::Source::Kernel });
        let line = |phase: &str, ms: Option<f64>| {
            let mut v = serde_json::json!({"t": "touch", "phase": phase, "x": 120.0, "y": 60.0});
            if let Some(ms) = ms {
                v["ms"] = ms.into();
            }
            Event::Line(v.to_string())
        };
        SENT.with(|s| s.borrow_mut().clear());
        for ev in [report(0, touch::Phase::Down, 60.0), report(40_400, touch::Phase::Move, 80.0), report(100_600, touch::Phase::Up, 80.0)] {
            r.handle(ev);
        }
        for ev in [line("down", Some(0.0)), line("up", Some(37.5)), line("down", None), line("up", None)] {
            r.handle(ev);
        }
        let msgs: Vec<serde_json::Value> = SENT.with(|s| s.take()).into_iter().map(|(_, m)| m).filter(|m| m["t"] == "touch").collect();
        let got: Vec<(String, Option<u64>)> = msgs.iter().map(|m| (format!("{} {}", m["phase"].as_str().unwrap_or(""), m["dev"]), m.get("ms").map(|v| v.as_u64().unwrap_or(u64::MAX)))).collect();
        let want = [("down 1", Some(0)), ("move 1", Some(40)), ("up 1", Some(101)), ("down null", Some(0)), ("up null", Some(38)), ("down null", None), ("up null", None)];
        assert_eq!(got, want.map(|(p, ms)| (p.to_string(), ms)), "{msgs:?}");
    }

    // A finger's down tells the Shell how long before it was sent the
    // finger came down (`age`, whole milliseconds), from the stamp its
    // report carries: a report made a second before the frame loop got
    // round to it says a second, however long the loop took since. Only
    // the down says it; one the Shell played says how long ago it was
    // played.
    #[test]
    fn a_down_says_its_age() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let mut r = headless(fonts);
        r.handle(page("t/a", "light", "", 0));
        let m0 = perf::mono().saturating_sub(Duration::from_secs(1));
        let report = |us: u64, phase, y| Event::Touch(1, phase, 120.0, y, perf::Stamp { at: m0 + Duration::from_micros(us), src: perf::Source::Kernel });
        SENT.with(|s| s.borrow_mut().clear());
        for ev in [report(0, touch::Phase::Down, 60.0), report(40_000, touch::Phase::Move, 80.0), report(100_000, touch::Phase::Up, 80.0)] {
            r.handle(ev);
        }
        let played = perf::mono();
        for line in [r#"{"t":"touch","phase":"down","x":120,"y":60,"ms":0}"#, r#"{"t":"touch","phase":"up","x":120,"y":60,"ms":50}"#] {
            r.handle(Event::Line(line.into()));
        }
        let end = perf::mono();
        let msgs: Vec<serde_json::Value> = SENT.with(|s| s.take()).into_iter().map(|(_, m)| m).filter(|m| m["t"] == "touch").collect();
        let ages: Vec<Option<u64>> = msgs.iter().map(|m| m.get("age").map(|v| v.as_u64().unwrap_or(u64::MAX))).collect();
        let &[Some(kernel), None, None, Some(play), None] = ages.as_slice() else {
            panic!("an age on each down and on nothing else: {msgs:?}");
        };
        assert!((1000..=whole_ms(end.saturating_sub(m0))).contains(&kernel), "a report a second old said age {kernel}: {msgs:?}");
        assert!(play <= whole_ms(end.saturating_sub(played)), "a down played just now said age {play}: {msgs:?}");
    }

    // A finger coming down on a whole phone's dark rows (touch.rs: below
    // or above the frame) is on the frame's edge: its down says what is
    // drawn there and `inset`, and its moves out there stay on the edge.
    // On the 6T's frame (1080x2180 at 4.5: 240 by 484.4 logical pixels) a
    // thumb from the bottom of the glass is on the soft keys' bar, where
    // the Shell takes a swipe up home; one from the top is on the status
    // bar; one on the frame says no inset. The Shell's touch step below
    // the frame is taken so, and PHONE_PAINT_PLAY's finger too.
    #[test]
    fn a_finger_from_the_dark_rows_is_on_the_frames_edge() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let (_tx, rx) = mpsc::channel();
        let mut r = Renderer::new((1080, 2180, 4.5), fonts, None, None, gpu::Ask::Cpu, rx, kept);
        r.handle(page("t/a", "light", "", 0));
        let down = |msgs: &[serde_json::Value]| msgs.iter().find(|m| m["phase"] == "down").cloned().unwrap_or_default();
        let tenths = |msgs: &[serde_json::Value]| -> Vec<f64> { msgs.iter().filter_map(|m| m["y"].as_f64()).map(|y| (y * 10.0).round() / 10.0).collect() };
        let swipe = played(&mut r, &[(0, 120.0, 500.0), (10, 121.0, 490.0), (20, 122.0, 470.0), (30, 124.0, 400.0)], 40);
        assert_eq!(down(&swipe)["hit"], serde_json::json!({"area": "soft", "soft": 1, "inset": true}), "{swipe:?}");
        assert_eq!(tenths(&swipe), [484.4, 484.4, 470.0, 400.0, 400.0], "{swipe:?}");
        assert!(swipe.iter().filter(|m| m["phase"] != "down").all(|m| m.get("hit").is_none()), "{swipe:?}");
        let top = played(&mut r, &[(0, 60.0, -8.0), (10, 60.0, 30.0)], 20);
        assert_eq!(down(&top)["hit"], serde_json::json!({"area": "status", "inset": true}), "{top:?}");
        assert_eq!(tenths(&top)[0], 0.0, "{top:?}");
        let on = played(&mut r, &[(0, 120.0, 480.0)], 10);
        assert_eq!(down(&on)["hit"], serde_json::json!({"area": "soft", "soft": 1}), "{on:?}");
        SENT.with(|s| s.borrow_mut().clear());
        let now = perf::Stamp { at: perf::mono(), src: perf::Source::Play };
        r.handle(Event::Played(touch::Phase::Down, 120.0, 500.0, now));
        r.handle(Event::Played(touch::Phase::Up, 120.0, 400.0, now));
        let play: Vec<serde_json::Value> = SENT.with(|s| s.take()).into_iter().map(|(_, m)| m).filter(|m| m["t"] == "touch").collect();
        assert_eq!(down(&play)["hit"], serde_json::json!({"area": "soft", "soft": 1, "inset": true}), "{play:?}");
        assert_eq!(tenths(&play)[0], 484.4, "{play:?}");
    }

    // A finger is taken on a lit panel showing a frame that is not
    // magnified: the power menu as the Shell sends it over the magnifier
    // (no magnify) takes a tap, the page under the magnifier takes none.
    #[test]
    fn no_touch_under_the_magnifier() {
        let menu = serde_json::json!({"screen": "a/list", "title": "Settings", "overlay": {"kind": "menu", "title": "Power", "items": [{"label": "Cancel"}, {"label": "Power off", "key": "1"}]}});
        let zoomed: frame::Frame = serde_json::from_value(serde_json::json!({"screen": "a/list", "title": "Settings", "magnify": 2})).unwrap();
        let menu: frame::Frame = serde_json::from_value(menu).unwrap();
        assert!(takes_touch(true, true, &menu));
        assert!(!takes_touch(true, true, &zoomed));
        assert!(!takes_touch(false, true, &menu), "the panel dark");
        assert!(!takes_touch(true, false, &menu), "the frame not on the panel yet");
    }

    // Settings › Accessibility's look stays on the GPU path: the filters
    // in its present pass recolour the composed screen as the CPU path's
    // filter does (within a level), the magnifier's picture is the CPU
    // path's byte for byte, and with every look off the composed screen
    // goes to the panel as it is.
    #[test]
    fn the_gpu_shows_a_look_as_the_cpu_path() {
        let Ok(fonts) = canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static canvas::Fonts = Box::leak(Box::new(fonts));
        let (w, h, s) = (240, 320, 1.0);
        let Ok(g) = gpu::Gpu::headless(w, h) else {
            eprintln!("no GPU: skipped");
            return;
        };
        let mut gpu = Some(g);
        let frame = |extra: serde_json::Value| -> frame::Frame {
            let mut v = serde_json::json!({"screen": "a/list", "title": "Settings", "focus": 5, "body": (0..8).map(|i| serde_json::json!({"kind": "item", "title": format!("Row {i}"), "focused": i == 5})).collect::<Vec<_>>()});
            frame::merge(&mut v, &extra);
            serde_json::from_value(v).unwrap()
        };
        let mut st = paint::State::default();
        let mut layers = gpu::layers(gpu::Ask::Compose, w, h, fonts);
        let plain = frame(serde_json::json!({}));
        redraw(&mut layers, w, h, s, fonts, &plain, &mut st);
        let g = gpu.as_mut().unwrap();
        g.compose(&mut layers).unwrap();
        let screen = g.read(gpu::Pic::Screen(g.front()));
        let shown = |gpu: &mut Option<gpu::Gpu>, layers: &layers::Layers, f: &frame::Frame, st: &mut paint::State| {
            assert!(looks(gpu, layers, w, h, s, fonts, f, st).unwrap().is_none(), "nothing for the CPU to show");
            let g = gpu.as_mut().unwrap();
            g.present_into(g.shown(), None, (w, h), false, (0, 0), false)
        };
        let near = |a: &[u8], b: &[u8]| a.iter().zip(b).map(|(x, y)| x.abs_diff(*y)).max().unwrap_or(0);
        assert_eq!(shown(&mut gpu, &layers, &plain, &mut st), screen, "no look: the composed screen");
        for extra in [serde_json::json!({"invert": true}), serde_json::json!({"daltonize": "protanomaly"}), serde_json::json!({"invert": true, "daltonize": "tritanomaly"})] {
            let f = frame(extra.clone());
            let mut want = tiny_skia::Pixmap::from_vec(screen.clone(), tiny_skia::IntSize::from_wh(w, h).unwrap()).unwrap();
            look::Look::of(&f).filter(&mut want);
            assert!(near(&shown(&mut gpu, &layers, &f, &mut st), want.data()) <= 1, "{extra}");
        }
        let zoomed = frame(serde_json::json!({"magnify": 2}));
        let want = looked(layers.screen(), w, h, s, fonts, &zoomed, &mut st, true).expect("magnified");
        assert_eq!(shown(&mut gpu, &layers, &zoomed, &mut st), want.data(), "the CPU path's magnified picture");
        let both = frame(serde_json::json!({"magnify": 2, "invert": true}));
        let want = looked(layers.screen(), w, h, s, fonts, &both, &mut st, true).expect("magnified and inverted");
        assert!(near(&shown(&mut gpu, &layers, &both, &mut st), want.data()) <= 1);
        assert_eq!(shown(&mut gpu, &layers, &plain, &mut st), screen, "all off again");
    }

    // The battery saver's mark composed on the GPU, the OnePlus 6T's path
    // (report 016): the battery in the warning colour is the CPU path's
    // picture byte for byte, on external power too, and the saver turned
    // on or off repaints only in the status bar.
    #[test]
    fn the_gpu_composes_the_battery_saver_as_the_cpu_path() {
        let Ok(fonts) = canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static canvas::Fonts = Box::leak(Box::new(fonts));
        let (w, h, s) = (480, 640, 2.0);
        let Ok(mut g) = gpu::Gpu::headless(w, h) else {
            eprintln!("no GPU: skipped");
            return;
        };
        let frame = |saver: bool, charging: bool| -> frame::Frame {
            let status = serde_json::json!({"time": "10:00", "net": "4G", "signal": 3, "battery": 50, "percent": true, "charging": charging, "saver": saver});
            serde_json::from_value(serde_json::json!({"screen": "a/battery", "title": "Battery", "status": status, "body": [{"kind": "item", "title": "Battery saver", "focused": true}]})).unwrap()
        };
        let mut st = paint::State::default();
        let mut layers = gpu::layers(gpu::Ask::Compose, w, h, fonts);
        let mut last: Option<(bool, bool, Vec<u8>)> = None;
        for (saver, charging) in [(false, false), (true, false), (false, false), (true, true), (false, true)] {
            let f = frame(saver, charging);
            let damaged = redraw(&mut layers, w, h, s, fonts, &f, &mut st);
            g.compose(&mut layers).unwrap();
            let screen = g.read(gpu::Pic::Screen(g.front()));
            let mut cv = canvas::Canvas::new(w, h, s, fonts);
            paint::draw(&mut cv, &f, &mut paint::State::default());
            assert!(screen[..] == cv.pm.data()[..], "saver {saver}, charging {charging}: not the CPU path's picture");
            if let Some((was, plugged, before)) = &last {
                if *plugged == charging {
                    assert!(*was != saver && screen != *before, "saver {saver}, charging {charging}: the battery did not change");
                    let bar = (design::STATUS_H * s).ceil() as usize;
                    assert!(!damaged.is_empty() && damaged.iter().all(|r| r.y1 <= bar), "saver {saver}, charging {charging}: damaged {damaged:?}");
                }
            }
            last = Some((saver, charging, screen));
        }
    }

    // A burst's line on a panel says how many page flips it asked for and
    // saw complete so far, also when the burst was a single frame and
    // PHONE_PAINT_TRACE reports none of it (yocto/qemu-gui-drive.py).
    #[test]
    fn a_steps_line_counts_the_page_flips() {
        let b = Times { draws: vec![1.5], shown: vec![30.0], ..Times::default() };
        let line = steps_line(&b, (7, 6));
        assert_eq!(line["flips"], serde_json::json!([7, 6]));
        assert_eq!(line["draw"], serde_json::json!([1.5]));
        assert_eq!(line["present"], serde_json::json!([30.0]));
    }

    // With Settings › Accessibility's look off a frame's picture is the
    // frame as drawn (snapshots stay byte for byte); the magnifier draws
    // it again twice the size around the focus; the filters recolour.
    #[test]
    fn the_look_of_a_frame() {
        let Ok(fonts) = canvas::Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static canvas::Fonts = Box::leak(Box::new(fonts));
        let frame = |extra: serde_json::Value| -> frame::Frame {
            let mut v = serde_json::json!({"screen": "a/list", "title": "Settings", "focus": 5, "body": (0..8).map(|i| serde_json::json!({"kind": "item", "title": format!("Row {i}"), "focused": i == 5})).collect::<Vec<_>>()});
            frame::merge(&mut v, &extra);
            serde_json::from_value(v).unwrap()
        };
        let (w, h, s) = (240, 320, 1.0);
        let mut st = paint::State::default();
        let mut cv = canvas::Canvas::new(w, h, s, fonts);
        let plain = frame(serde_json::json!({}));
        paint::draw(&mut cv, &plain, &mut st);
        assert!(looked(&cv.pm, w, h, s, fonts, &plain, &mut st, false).is_none(), "nothing to do: the drawn picture goes out");
        let zoomed = frame(serde_json::json!({"magnify": 2}));
        let out = looked(&cv.pm, w, h, s, fonts, &zoomed, &mut st, false).expect("magnified");
        let mut big = canvas::Canvas::new(2 * w, 2 * h, 2.0 * s, fonts);
        paint::draw(&mut big, &plain, &mut st);
        let at = look::window((w, h), s, 2.0, big.focus_box);
        assert!(at.1 > 0, "the focused row is low on the screen: the window moved down");
        assert_eq!(out.data(), look::crop(&big.pm, at, w, h).data());
        let inverted = looked(&cv.pm, w, h, s, fonts, &frame(serde_json::json!({"invert": true})), &mut st, false).expect("inverted");
        let (a, b) = (cv.pm.pixel(2, h - 2).unwrap(), inverted.pixel(2, h - 2).unwrap());
        assert!(a.red() < 40 && b.red() > 215, "the dark soft key bar turned light: {} → {}", a.red(), b.red());
    }

    thread_local! {
        static SENT: std::cell::RefCell<Vec<(Instant, serde_json::Value)>> = const { std::cell::RefCell::new(Vec::new()) };
    }

    fn kept(v: &serde_json::Value) {
        SENT.with(|s| s.borrow_mut().push((Instant::now(), v.clone())));
    }

    const LIVE: (u32, u32, f32) = (240, 320, 1.0);

    /// A page in a theme (its background tells it apart), as a frame
    /// message following the one before by a transition of kind numbered n
    /// ("": none).
    fn page(screen: &str, theme: &str, kind: &str, n: u64) -> Event {
        let mut v = serde_json::json!({"t": "frame", "screen": screen, "title": screen, "theme": theme, "body": [{"kind": "item", "title": "One"}]});
        if !kind.is_empty() {
            v["transition"] = serde_json::json!({"kind": kind, "n": n});
        }
        Event::Line(v.to_string())
    }

    /// What a renderer on a panel of no device at 60 Hz did with events fed
    /// to it, each so many ms after the start: each picture handed over and
    /// when, and when it was drawn (`drawn[i]` for `shown[i]`), the
    /// messages it sent and when, when each event went in and when its
    /// loop took it, and its gate's numbers (perf.rs).
    struct Seen {
        shown: Vec<(Instant, Vec<u8>)>,
        drawn: Vec<Instant>,
        sent: Vec<(Instant, serde_json::Value)>,
        fed: Vec<Instant>,
        taken: Vec<Instant>,
        perf: serde_json::Value,
        spare: Vec<Vec<u8>>,
        woke: Vec<Instant>,
        compared: Vec<Instant>,
    }

    impl Seen {
        /// When the loop took fed event i (on a crowded machine well after
        /// it came), and when the first picture drawn after reached the
        /// panel: a motion the event turns round turns there. Until the
        /// loop took it one picture at most reached the panel, counted, not
        /// timed: the step on its way when it came, or the one drawn for
        /// the event before, taken meanwhile (an event waiting goes before
        /// a step due).
        fn took(&self, i: usize) -> (Instant, Instant) {
            let at = self.taken[i];
            let from = i.checked_sub(1).map_or(self.fed[i], |j| self.fed[i].max(self.taken[j]));
            let behind = self.shown.iter().filter(|(t, _)| *t > from && *t < at).count();
            assert!(behind <= 1, "event {i} waited behind {behind} pictures");
            (at, self.shown.iter().map(|(t, _)| *t).find(|t| *t > at).unwrap_or(at))
        }

        /// The first message to the Shell `is` picks once the loop took fed
        /// event i, and when: sent as it was taken (`took`), before the
        /// next picture and within two periods.
        fn answer(&self, i: usize, is: impl Fn(&serde_json::Value) -> bool) -> (Instant, &serde_json::Value) {
            let (taken, _) = self.took(i);
            let (at, m) = self.sent.iter().find(|(t, m)| *t >= taken && is(m)).unwrap_or_else(|| panic!("event {i} was not answered: {:?}", self.sent));
            let between = self.shown.iter().filter(|(t, _)| *t > taken && t < at).count();
            let late = at.duration_since(taken).as_secs_f32() * 1000.0;
            assert!(between == 0 && late <= (2 * PERIOD_MS) as f32, "event {i} was answered {late:.1} ms after it was taken, {between} pictures later: {m}");
            (*at, m)
        }
    }

    fn live(fonts: &'static canvas::Fonts, feed: Vec<(u64, Event)>, snaps: &str, prep: fn(&mut Renderer)) -> Seen {
        live_on(kms::Display::paced(LIVE.0, LIVE.1).unwrap(), fonts, feed, snaps, prep)
    }

    fn live_on(d: kms::Display, fonts: &'static canvas::Fonts, feed: Vec<(u64, Event)>, snaps: &str, prep: fn(&mut Renderer)) -> Seen {
        live_at(LIVE, true, d, fonts, feed, snaps, prep)
    }

    /// `live_on` at a size; logged: each picture handed over kept (a copy
    /// of the screen each, which costs what a step does).
    fn live_at(size: (u32, u32, f32), logged: bool, mut d: kms::Display, fonts: &'static canvas::Fonts, feed: Vec<(u64, Event)>, snaps: &str, prep: fn(&mut Renderer)) -> Seen {
        if logged {
            d.log = Some(Vec::new());
        }
        let (tx, rx) = mpsc::channel();
        SENT.with(|s| s.borrow_mut().clear());
        let mut r = Renderer::new(size, fonts, Some(d), None, gpu::Ask::Cpu, rx, kept);
        r.snap_dir = snaps.into();
        prep(&mut r);
        let t0 = Instant::now();
        let end = feed.last().map_or(0, |(ms, _)| *ms) + 500;
        let feeder = std::thread::spawn(move || {
            let mut fed = Vec::new();
            for (ms, ev) in feed.into_iter().chain([(end, Event::Eof)]) {
                std::thread::sleep((t0 + Duration::from_millis(ms)).saturating_duration_since(Instant::now()));
                fed.push(Instant::now());
                let _ = tx.send(ev);
            }
            fed
        });
        r.run();
        let fed = feeder.join().unwrap();
        let (shown, drawn) = r.display.as_mut().and_then(|d| d.log.take()).unwrap_or_default().into_iter().map(|(t, p, d)| ((t, p), d)).unzip();
        let compared = r.display.as_mut().map(kms::Display::compared).unwrap_or_default();
        Seen { shown, drawn, sent: SENT.with(|s| s.take()), fed, taken: std::mem::take(&mut r.taken), perf: r.summary(&r.play_now()), spare: std::mem::take(&mut r.spare), woke: std::mem::take(&mut r.woke), compared }
    }

    /// A page with a field being typed in (its cursor blinks), and more.
    fn typing(extra: serde_json::Value) -> Event {
        let mut v = serde_json::json!({"t": "frame", "screen": "t/note", "title": "Note", "status": {"time": "10:00", "battery": 50},
            "focus": 0, "body": [{"kind": "input", "label": "Text", "value": "abc", "focused": true}]});
        frame::merge(&mut v, &extra);
        Event::Line(v.to_string())
    }

    fn incoming() -> serde_json::Value {
        serde_json::json!({"overlay": {"kind": "incoming", "title": "Zhang San", "lines": ["Mobile"], "choices": ["Answer", "Decline"], "phase": 0.0, "period": 1500}})
    }

    /// A frame of v's JSON.
    fn framed(v: serde_json::Value) -> frame::Frame {
        serde_json::from_value(v).unwrap()
    }

    // What each kind of step allocates on the heap, at the product's
    // screen and the 6T's (37-motion.md §2.7): a transition's step and its
    // handing over next to nothing; an idle tick (the cursor, a spinner,
    // the pulse) its display list's recording, the same at either size,
    // never a picture of the screen; a scroll step at most the body band
    // it first reaches.
    #[test]
    fn what_a_step_allocates() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let list = |focus: i32| framed(serde_json::json!({"screen": "t/list", "title": "Settings", "status": {"time": "10:00", "battery": 50}, "focus": focus,
            "body": (0..40).map(|i| serde_json::json!({"kind": "item", "title": format!("Row {i}"), "subtitle": "Subtitle", "focused": i == focus})).collect::<Vec<_>>()}));
        let note = |extra: serde_json::Value| {
            let Event::Line(l) = typing(extra) else { unreachable!() };
            framed(serde_json::from_str(&l).unwrap())
        };
        for (w, h, s) in [(480, 640, 2.0), (1080, 2340, 4.5)] {
            let t0 = Instant::now();
            let at = |ms: u64| Some(t0 + Duration::from_millis(ms));
            let step = |a: &frame::Frame, b: &frame::Frame, ms: u64| {
                let mut layers = layers::Layers::new(w, h, fonts);
                let mut st = paint::State::default();
                st.now = at(0);
                redraw(&mut layers, w, h, s, fonts, a, &mut st);
                st.now = at(0);
                redraw(&mut layers, w, h, s, fonts, b, &mut st);
                st.now = at(ms);
                let (changed, n, bytes) = allocs(|| redraw(&mut layers, w, h, s, fonts, b, &mut st));
                (n, bytes, changed.len())
            };
            let typed = note(serde_json::json!({}));
            let row = |(n, b, c): (u64, u64, usize)| format!("{n} allocations, {:.1} KB, {c} rectangles", b as f64 / 1024.0);
            let idle = |what: &str, (n, b, c): (u64, u64, usize)| {
                eprintln!("{w}x{h}: {what}: {}", row((n, b, c)));
                assert!(n <= 200 && b <= 96 << 10, "{w}x{h}: {what}: {}", row((n, b, c)));
            };
            idle("the cursor blinks", step(&typed, &typed, 500));
            idle("nothing changed", step(&typed, &typed, 0));
            let busy = note(serde_json::json!({"busy": true}));
            idle("a spinner steps", step(&busy, &busy, 125));
            let call = note(incoming());
            idle("the pulse grows", step(&call, &call, 400));
            let band = (w * h * 4) as u64;
            for (what, a, b) in [("a scroll step", list(0), list(20)), ("a focus glide step", list(0), list(1))] {
                let (n, bytes, c) = step(&a, &b, 50);
                eprintln!("{w}x{h}: {what}: {}", row((n, bytes, c)));
                assert!(n <= 1000 && bytes <= band + (512 << 10), "{w}x{h}: {what}: {}", row((n, bytes, c)));
            }
            // A push, a step half-way.
            let mut layers = layers::Layers::new(w, h, fonts);
            let mut st = paint::State::default();
            redraw(&mut layers, w, h, s, fonts, &list(0), &mut st);
            let old = layers.screen().clone();
            redraw(&mut layers, w, h, s, fonts, &typed, &mut st);
            let tile = motion::Panel { x0: w as usize / 8, y0: h as usize / 4, x1: w as usize / 3, y1: h as usize / 3 };
            let new = layers.screen();
            let mut out = new.clone();
            for (what, from) in [("a push", None), ("an app opening", Some(tile))] {
                let plan = motion::Plan::new(motion::Kind::Push, &st, None, from, s, (w as usize, h as usize), false, false).unwrap();
                let made = plan.made(Vec::new(), old.data(), new.data(), w as usize);
                let ((), n, b) = allocs(|| plan.step(out.data_mut(), old.data(), new.data(), &made, w as usize, 0.5));
                eprintln!("{w}x{h}: {what} steps: {}", row((n, b, 0)));
                assert_eq!(n, 0, "{w}x{h}: {what}'s step allocates");
            }
            // Appearance's transitions: a fade, a turn, a zoom, parallax
            // over the standby screen's wallpaper.
            let (top, bottom) = paint::page_rows(&st, s);
            let zoom = motion::Plan::Zoom { kind: motion::Kind::Push, top, bottom, from: motion::zoom_from(w as usize, top, bottom), r: 4 };
            for plan in [motion::Plan::Fade { top, bottom }, motion::Plan::Flip { kind: motion::Kind::Push, top, bottom }, zoom, motion::Plan::Parallax { kind: motion::Kind::Push, top, bottom }] {
                let mut made = plan.made(Vec::new(), old.data(), new.data(), w as usize);
                if matches!(plan, motion::Plan::Parallax { .. }) {
                    made.extend_from_slice(&made.clone());
                }
                let ((), n, b) = allocs(|| plan.step(out.data_mut(), old.data(), new.data(), &made, w as usize, 0.3));
                eprintln!("{w}x{h}: {plan:?} steps: {}", row((n, b, 0)));
                assert_eq!(n, 0, "{w}x{h}: {plan:?}'s step allocates");
            }
            let mut d = kms::Display::paced(w, h).unwrap();
            d.show(&old, None);
            let damage = [kms::Rect { x0: 0, y0: 0, x1: w as usize, y1: h as usize }];
            let ((), n, b) = allocs(|| d.show(&out, Some(&damage)));
            eprintln!("{w}x{h}: a step handed over: {}", row((n, b, 0)));
            assert!(n <= 4 && b <= 1024, "{w}x{h}: a step handed over: {}", row((n, b, 0)));
        }
    }

    /// The typical screens (23-renderer-protocol.md §11) as the Shell's
    /// frames for them come, each so many ms into the scene: the main
    /// menu's grid with the focus moved round it, a list of contacts
    /// scrolled down and up with the keys, pages pushed and popped, a
    /// message typed with the input method's candidates.
    fn typical_screens() -> Vec<(&'static str, Vec<(u64, Event)>)> {
        let status = serde_json::json!({"time": "10:00", "net": "4G", "signal": 3, "battery": 80});
        let soft = serde_json::json!(["Options", "Open", "Back"]);
        let line = |v: serde_json::Value| Event::Line(v.to_string());
        let names = ["\u{8bbe}\u{7f6e}", "Contacts", "\u{4fe1}\u{606f}", "Phone", "\u{76f8}\u{518c}", "Music", "Calendar", "\u{65f6}\u{949f}", "Calculator", "Camera", "Store", "Files"];
        let grid = |sel: usize| {
            let tiles: Vec<_> = names.iter().enumerate().map(|(i, t)| serde_json::json!({"title": t, "icon": t.chars().next().map(String::from), "focused": i == sel})).collect();
            line(serde_json::json!({"t": "frame", "screen": "system/sys.menu", "title": "Menu", "focus": 0, "status": status, "soft": soft,
                "body": [{"kind": "grid", "columns": 3, "sel": sel, "focused": true, "tiles": tiles}]}))
        };
        let home = [0, 1, 2, 5, 8, 11, 10, 9, 6, 3, 0, 1, 2, 5, 8, 11, 10, 9, 6, 3, 0];
        let contacts = |focus: i32| {
            let body: Vec<_> = (0..40).map(|i| serde_json::json!({"kind": "item", "title": format!("\u{5f20}\u{4e09} {i} Zhang"), "subtitle": format!("+86 138 0000 {i:04}"), "focused": i == focus})).collect();
            line(serde_json::json!({"t": "frame", "screen": "com.phone.contacts/list", "title": "\u{8054}\u{7cfb}\u{4eba}", "focus": focus, "status": status, "soft": soft, "body": body}))
        };
        let scroll = (0..=15).chain((0..15).rev()).chain(1..=15).chain((0..15).rev());
        let page = |deep: bool, kind: &str, n: u64| {
            let rows = if deep { 9 } else { 14 };
            let body: Vec<_> = (0..rows).map(|i| serde_json::json!({"kind": "item", "title": format!("Setting {i} \u{663e}\u{793a}"), "subtitle": format!("On, {i} of {rows}"), "focused": i == 0})).collect();
            let mut v = serde_json::json!({"t": "frame", "screen": if deep { "com.phone.settings/g.device" } else { "com.phone.settings/root" }, "title": if deep { "Device" } else { "Settings" },
                "focus": 0, "status": status, "soft": soft, "body": body});
            if !kind.is_empty() {
                v["transition"] = serde_json::json!({"kind": kind, "n": n});
            }
            line(v)
        };
        let typed = "Hello, see you at eight tonight";
        let compose = |k: usize| {
            line(serde_json::json!({"t": "frame", "screen": "com.phone.messages/new", "title": "To Zhang", "focus": 1, "status": status, "soft": ["Options", "Send", "Back"],
                "body": [{"kind": "bubble", "title": "Are you coming to dinner?", "subtitle": "09:58"}, {"kind": "input", "placeholder": "Message", "value": &typed[..k], "focused": true}],
                "ime": [{"items": [&typed[k.saturating_sub(3)..k], "\u{4e2d}\u{56fd}"], "sel": 0, "active": true}, {"items": ["\u{4e2d}", "\u{79cd}", "\u{91cd}"], "sel": 0, "numbered": true}]}))
        };
        vec![
            ("home", home.iter().enumerate().map(|(i, &s)| (i as u64 * 200, grid(s))).collect()),
            ("scroll", scroll.enumerate().map(|(i, f)| (i as u64 * 200, contacts(f))).collect()),
            ("page", std::iter::once((0, page(false, "", 0))).chain((1..=8).map(|i| (i * 600, page(i % 2 == 1, if i % 2 == 1 { "push" } else { "pop" }, i)))).collect()),
            ("type", (1..=typed.len()).map(|k| ((k as u64 - 1) * 200, compose(k))).collect()),
        ]
    }

    // `cargo test --release typical_screens_cost -- --ignored --nocapture --test-threads=1`:
    // the typical screens on the live display's loop at 60 Hz, a panel
    // of no device whose flips complete at its vertical blanks, at the
    // product's screen and the 6T's, each played once before to warm the
    // caches as on a phone in use: the loop's CPU time a scene and its
    // frames' times (23-renderer-protocol.md §11).
    #[test]
    #[ignore]
    fn typical_screens_cost() {
        let Some(fonts) = fonts() else { return };
        let cpu = || {
            // SAFETY: getrusage fills the struct.
            let mut u: libc::rusage = unsafe { std::mem::zeroed() };
            unsafe { libc::getrusage(libc::RUSAGE_THREAD, &mut u) };
            let ms = |t: libc::timeval| t.tv_sec as f64 * 1e3 + t.tv_usec as f64 / 1e3;
            ms(u.ru_utime) + ms(u.ru_stime)
        };
        let only = std::env::var("PAINT_SCREENS").unwrap_or_default();
        for (w, h, s) in [(480, 640, 2.0), (1080, 2340, 4.5)] {
            for (name, feed) in typical_screens().into_iter().filter(|(n, _)| only.is_empty() || only.split(',').any(|o| o == *n)) {
                live_at((w, h, s), false, kms::Display::flipping(w, h).unwrap(), fonts, feed, "", |_| {});
                let feed = typical_screens().into_iter().find(|(n, _)| *n == name).map(|(_, f)| f).unwrap_or_default();
                let secs = (feed.last().map_or(0, |(ms, _)| *ms) + 500) as f64 / 1000.0;
                let c0 = cpu();
                let seen = live_at((w, h, s), false, kms::Display::flipping(w, h).unwrap(), fonts, feed, "", |_| {});
                let used = cpu() - c0;
                let f = &seen.perf["frames"];
                let q = |v: &serde_json::Value| format!("{}/{}/{}", v["p50"], v["p95"], v["max"]);
                println!(
                    "typical_screens_cost: {w}x{h}@{s} {name}: {used:.0} ms of CPU over {secs:.1} s ({:.1}%); {} frames, frame {} ms, draw {} ms, present {} ms (p50/p95/max)",
                    used / secs / 10.0,
                    f["frame_ms"]["n"],
                    q(&f["frame_ms"]),
                    q(&f["draw_ms"]),
                    q(&f["present_ms"])
                );
            }
        }
    }

    /// The settings list (deep: a page under it) with an appearance, as a
    /// frame message: a menu over it at row sel, a transition of kind
    /// numbered n ("": none).
    fn settings(look: &serde_json::Value, menu: Option<usize>, kind: &str, n: u64, deep: bool) -> Event {
        let rows = if deep { 9 } else { 14 };
        let body: Vec<_> = (0..rows).map(|i| serde_json::json!({"kind": "item", "title": format!("Setting {i} \u{663e}\u{793a}"), "subtitle": format!("On, {i} of {rows}"), "focused": i == 0})).collect();
        let mut v = serde_json::json!({"t": "frame", "screen": if deep { "com.phone.settings/g.device" } else { "com.phone.settings/root" }, "title": if deep { "Device" } else { "Settings" },
            "focus": 0, "status": {"time": "10:00", "net": "4G", "signal": 3, "battery": 80}, "soft": ["Options", "Open", "Back"], "body": body, "appearance": look});
        if let Some(sel) = menu {
            let items: Vec<_> = (0..5).map(|i| serde_json::json!({"text": format!("Option {i}"), "sel": i == sel})).collect();
            v["overlay"] = serde_json::json!({"kind": "menu", "title": "Options", "items": items});
        }
        if !kind.is_empty() {
            v["transition"] = serde_json::json!({"kind": kind, "n": n});
        }
        Event::Line(v.to_string())
    }

    /// A menu opened over the list, moved through and closed, four times.
    fn menu_scene(look: &serde_json::Value) -> Vec<(u64, Event)> {
        let mut feed = vec![(0, settings(look, None, "", 0, false))];
        for round in 0..4u64 {
            let t = 400 + round * 2400;
            feed.push((t, settings(look, Some(0), "rise", 2 * round + 1, false)));
            feed.extend((1..=8).map(|k| (t + 200 * k, settings(look, Some(k as usize % 5), "", 0, false))));
            feed.push((t + 2000, settings(look, None, "sink", 2 * round + 2, false)));
        }
        feed
    }

    /// A page pushed and popped four times.
    fn pages_scene(look: &serde_json::Value) -> Vec<(u64, Event)> {
        std::iter::once((0, settings(look, None, "", 0, false))).chain((1..=8).map(|i| (i * 600, settings(look, None, if i % 2 == 1 { "push" } else { "pop" }, i, i % 2 == 1)))).collect()
    }

    /// The list pushed over the standby screen and popped back, four times.
    fn standby_scene(look: &serde_json::Value) -> Vec<(u64, Event)> {
        let idle = |n: u64| {
            let mut v = serde_json::json!({"t": "frame", "screen": "system/sys.idle", "status": {"time": "10:00", "battery": 80}, "soft": ["Menu", "", "Contacts"],
                "idle": {"time": "10:00", "date": "Wed 16 Dec", "operator": "Kario"}, "appearance": look});
            if n > 0 {
                v["transition"] = serde_json::json!({"kind": "pop", "n": n});
            }
            Event::Line(v.to_string())
        };
        std::iter::once((0, idle(0))).chain((1..=8).map(|i| (i * 600, if i % 2 == 1 { settings(look, None, "push", i, false) } else { idle(i) }))).collect()
    }

    /// The standby screen lit for five seconds.
    fn lit_scene(look: &serde_json::Value) -> Vec<(u64, Event)> {
        vec![(0, standby("", look.clone())), (4500, standby("", look.clone()))]
    }

    /// The settings list, its focused first row a switch, on or off.
    fn switched(look: &serde_json::Value, on: bool) -> Event {
        let Event::Line(l) = settings(look, None, "", 0, false) else { unreachable!() };
        let mut v: serde_json::Value = serde_json::from_str(&l).unwrap();
        v["body"][0]["id"] = "wifi".into();
        v["body"][0]["switch"] = on.into();
        Event::Line(v.to_string())
    }

    /// The focused row's switch flipped eight times.
    fn switch_scene(look: &serde_json::Value) -> Vec<(u64, Event)> {
        std::iter::once((0, switched(look, false))).chain((1..=8).map(|i| (i * 600, switched(look, i % 2 == 1)))).collect()
    }

    /// OK held 150 ms on the focused row eight times, the page as it was.
    fn press_scene(look: &serde_json::Value) -> Vec<(u64, Event)> {
        let mut feed = vec![(0, settings(look, None, "", 0, false))];
        for i in 1..=8 {
            feed.extend([(i * 600, Event::Ok(true)), (i * 600 + 150, Event::Ok(false))]);
        }
        feed
    }

    type Scene = fn(&serde_json::Value) -> Vec<(u64, Event)>;

    // `cargo test --release appearance_cost -- --ignored --nocapture --test-threads=1`
    // (PAINT_LOOKS=switch,press: only those scenes): each Appearance
    // effect's cost on the live display's loop, measured as
    // typical_screens_cost (each scene played once before to warm the
    // caches; the CPU path, at the product's screen and the 6T's): the
    // loop's CPU time over the scene with the effect and without, and its
    // frames' times; the numbers behind the warnings (37-motion.md §4).
    #[test]
    #[ignore]
    fn appearance_cost() {
        let Some(fonts) = fonts() else { return };
        let cpu = || {
            // SAFETY: getrusage fills the struct.
            let mut u: libc::rusage = unsafe { std::mem::zeroed() };
            unsafe { libc::getrusage(libc::RUSAGE_THREAD, &mut u) };
            let ms = |t: libc::timeval| t.tv_sec as f64 * 1e3 + t.tv_usec as f64 / 1e3;
            ms(u.ru_utime) + ms(u.ru_stime)
        };
        let scenes: [(&str, serde_json::Value, Scene); 10] = [
            ("menu", serde_json::json!({"blur": true}), menu_scene),
            ("menu", serde_json::json!({"blur": true, "spring": true}), menu_scene),
            ("page", serde_json::json!({"transition": "fade"}), pages_scene),
            ("page", serde_json::json!({"transition": "zoom"}), pages_scene),
            ("page", serde_json::json!({"transition": "flip"}), pages_scene),
            ("page", serde_json::json!({"spring": true}), pages_scene),
            ("standby", serde_json::json!({"parallax": true}), standby_scene),
            ("lit", serde_json::json!({"wallpaper": "animated"}), lit_scene),
            ("switch", serde_json::json!({"spring": true}), switch_scene),
            ("press", serde_json::json!({"spring": true}), press_scene),
        ];
        let only = std::env::var("PAINT_LOOKS").unwrap_or_default();
        let scenes: Vec<_> = scenes.into_iter().filter(|(n, _, _)| only.is_empty() || only.split(',').any(|o| o == *n)).collect();
        for (w, h, s) in [(480, 640, 2.0), (1080, 2340, 4.5)] {
            let play = |feed: &dyn Fn() -> Vec<(u64, Event)>| {
                live_at((w, h, s), false, kms::Display::flipping(w, h).unwrap(), fonts, feed(), "", |_| {});
                let c0 = cpu();
                let seen = live_at((w, h, s), false, kms::Display::flipping(w, h).unwrap(), fonts, feed(), "", |_| {});
                let used = cpu() - c0;
                let f = &seen.perf["frames"]["frame_ms"];
                (used, format!("{} frames, frame {}/{}/{} ms", f["n"], f["p50"], f["p95"], f["max"]))
            };
            let mut plain: std::collections::HashMap<&str, (f64, String)> = std::collections::HashMap::new();
            for (name, look, scene) in &scenes {
                let secs = (scene(look).last().map_or(0, |(ms, _)| *ms) + 500) as f64 / 1000.0;
                let (base, base_frames) = plain.entry(*name).or_insert_with(|| play(&|| scene(&serde_json::json!({})))).clone();
                let (used, frames) = play(&|| scene(look));
                println!(
                    "appearance_cost: {w}x{h}@{s} {name} {look}: {used:.0} ms of CPU over {secs:.1} s against {base:.0} ms without ({:+.0} ms, {:+.2}% of a core); {frames} against {base_frames}",
                    used - base,
                    (used - base) / secs / 10.0
                );
            }
        }
    }

    // The panel off, nothing wakes the renderer but a message: not the
    // text cursor, a spinner, the charging battery or an overlay's phase,
    // nor a page flip the panel never completed (its event lost, or the
    // panel turned off first) of a frame that named an app's start; the
    // frames that come meanwhile wait for the panel to come on.
    #[test]
    fn the_panel_off_wakes_nothing() {
        timed(the_panel_off_wakes_nothing_once)
    }

    fn the_panel_off_wakes_nothing_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let start = serde_json::json!({"start": {"app": "com.phone.notes", "at": perf::mono().as_micros() as u64}, "busy": true, "status": {"charging": true}});
        let off = Event::Line(r#"{"t":"power","on":false}"#.into());
        let feed = vec![(0, typing(start.clone())), (400, off), (600, typing(incoming())), (900, typing(serde_json::json!({"status": {"time": "10:01", "charging": true}})))];
        let run = live_on(kms::Display::flipping(LIVE.0, LIVE.1).unwrap(), fonts, feed, "", |r| r.display.as_mut().unwrap().stall_flips());
        let (answered, _) = run.sent.iter().find(|(_, m)| m["t"] == "power").expect("the power answered");
        assert_eq!(run.sent.iter().find(|(_, m)| m["t"] == "power").unwrap().1["on"], false);
        let lit = run.woke.iter().filter(|t| **t < run.fed[1]).count();
        assert!(lit >= 3, "lit, the cursor, the spinner and the battery woke it: {lit} times");
        let off: Vec<u128> = run.woke.iter().filter(|t| *t > answered).map(|t| t.duration_since(*answered).as_millis()).collect();
        assert!(off.is_empty(), "the panel off, it woke {} times (ms after the power was answered): {off:?}", off.len());
    }

    // A web page's frame a frame names (`present`, feature "presented") is
    // said to be on the panel once the page flip showing it completed, not
    // as the frame came; a frame that changed nothing on the panel says so
    // at once, no picture drawn for it.
    #[test]
    fn a_web_pages_frame_is_said_on_the_panel_at_its_flip() {
        timed(a_web_pages_frame_is_said_on_the_panel_at_its_flip_once)
    }

    fn a_web_pages_frame_is_said_on_the_panel_at_its_flip_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let web = |seq: u32, time: &str| {
            Event::Line(
                serde_json::json!({"t": "frame", "screen": "t/web", "title": "Web", "status": {"time": time}, "body": [{"kind": "item", "title": "One"}],
                    "present": [{"surface": "web:t/web/page", "seq": seq}]})
                .to_string(),
            )
        };
        let feed = vec![(0, web(1, "10:00")), (300, web(2, "10:01")), (600, web(3, "10:01"))];
        let run = live_on(kms::Display::flipping(LIVE.0, LIVE.1).unwrap(), fonts, feed, "", |_| {});
        let said: Vec<(Instant, u64)> = run.sent.iter().filter(|(_, m)| m["t"] == "presented" && m["surface"] == "web:t/web/page").map(|(t, m)| (*t, m["seq"].as_u64().unwrap_or(0))).collect();
        assert_eq!(said.iter().map(|(_, n)| *n).collect::<Vec<_>>(), [1, 2, 3], "{:?}", run.sent);
        for (i, (at, _)) in said.iter().take(2).enumerate() {
            let (taken, shown) = run.took(i);
            assert!(shown > taken, "frame {i} put no picture on the panel");
            assert!(*at > shown, "frame {i}'s page said on the panel {:?} before its picture was handed over", shown.duration_since(*at));
        }
        let (taken, _) = run.took(2);
        let at = said[2].0;
        let late = at.saturating_duration_since(taken).as_secs_f32() * 1000.0;
        assert!(late <= (2 * PERIOD_MS) as f32, "the frame that changed nothing said so {late:.1} ms after it was taken");
        assert!(!run.shown.iter().any(|(t, _)| *t > taken && *t < at), "a picture was handed over for the frame that changed nothing");
        // A flip that never completes holds it until the panel goes off.
        let off = Event::Line(r#"{"t":"power","on":false}"#.into());
        let run = live_on(kms::Display::flipping(LIVE.0, LIVE.1).unwrap(), fonts, vec![(0, web(1, "10:00")), (300, off)], "", |r| r.display.as_mut().unwrap().stall_flips());
        let at = run.sent.iter().find(|(_, m)| m["t"] == "presented").map(|(t, _)| *t).expect("said once the panel went off");
        assert!(at >= run.fed[1], "said on the panel {:?} before the panel went off, its flip never completed", run.fed[1].duration_since(at));
    }

    // Lit and idle, the renderer wakes for the next change the panel
    // shows and for nothing else: the cursor's blink every CARET_MS; the
    // ringing pulse each time it grows a panel pixel, not each phase step.
    #[test]
    fn idle_it_wakes_only_to_show_a_change() {
        timed(idle_it_wakes_only_to_show_a_change_once)
    }

    fn idle_it_wakes_only_to_show_a_change_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let feed = vec![(0, typing(serde_json::json!({}))), (2000, typing(incoming())), (3600, typing(incoming()))];
        let run = live(fonts, feed, "", |_| {});
        let period = Duration::from_millis(2 * PERIOD_MS);
        for w in &run.woke {
            assert!(run.shown.iter().any(|(t, _)| t >= w && *t <= *w + period), "woke at {} ms and showed nothing new", w.duration_since(run.fed[0]).as_millis());
        }
        let within = |from: Instant, ms: u64| run.woke.iter().filter(|t| **t > from && **t <= from + Duration::from_millis(ms)).count();
        let blinks = within(run.fed[0] + Duration::from_millis(250), 1500);
        assert!((2..=4).contains(&blinks), "1.5 s of a blinking cursor: {blinks} wake-ups");
        // At scale 1 the pulse grows 10 panel pixels a cycle (1.5 s).
        let pulse = within(run.fed[1] + Duration::from_millis(50), 1500);
        assert!((8..=14).contains(&pulse), "a cycle of the ringing pulse: {pulse} wake-ups");
    }

    /// The standby screen with an appearance, as a frame message.
    fn standby(motion: &str, look: serde_json::Value) -> Event {
        Event::Line(
            serde_json::json!({"t": "frame", "screen": "system/sys.idle", "motion": motion, "status": {"time": "10:00", "battery": 80},
                "idle": {"time": "10:00", "date": "Wed 16 Dec", "operator": "Kario"}, "appearance": look})
            .to_string(),
        )
    }

    // An animated wallpaper (Appearance › Wallpaper) wakes the renderer a
    // step every WALL_MS while the standby screen shows lit with standard
    // motion, and never with reduced motion or the panel off.
    #[test]
    fn an_animated_wallpaper_wakes_only_lit() {
        timed(an_animated_wallpaper_wakes_only_lit_once)
    }

    fn an_animated_wallpaper_wakes_only_lit_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let look = serde_json::json!({"wallpaper": "animated"});
        let off = Event::Line(r#"{"t":"power","on":false}"#.into());
        let feed = vec![(0, standby("", look.clone())), (1500, standby("reduced", look.clone())), (2500, off), (3500, standby("", look))];
        let run = live(fonts, feed, "", |_| {});
        let within = |from: Instant, ms: u64| run.woke.iter().filter(|t| **t > from && **t <= from + Duration::from_millis(ms)).count();
        let lit = within(run.fed[0] + Duration::from_millis(200), 1000);
        assert!((8..=12).contains(&lit), "a second of it lit: {lit} wake-ups");
        let reduced = within(run.fed[1] + Duration::from_millis(200), 700);
        assert_eq!(reduced, 0, "reduced motion: {reduced} wake-ups");
        let off = within(run.fed[2] + Duration::from_millis(200), 1700);
        assert_eq!(off, 0, "the panel off: {off} wake-ups");
    }

    // OK held and let go (Event::Ok, as the key loop tells it) on a page
    // with Appearance's springs: the loop draws the focused row shrinking
    // from the press, a picture within two periods of it, and springing
    // back from the release, then stops on the page as it was; with the
    // spring off OK shows nothing. Before, the loop heard nothing of OK.
    #[test]
    fn ok_held_is_drawn_live() {
        timed(ok_held_is_drawn_live_once)
    }

    fn ok_held_is_drawn_live_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let (springy, plain) = (serde_json::json!({"spring": true}), serde_json::json!({}));
        let feed = vec![
            (0, settings(&springy, None, "", 0, false)),
            (500, Event::Ok(true)),
            (800, Event::Ok(false)),
            (1500, settings(&plain, None, "", 0, false)),
            (2000, Event::Ok(true)),
            (2300, Event::Ok(false)),
        ];
        let run = live(fonts, feed, "", |_| {});
        let ms = Duration::from_millis;
        let shown = |from: Instant, to: Duration| run.shown.iter().filter(|(t, _)| *t > from && *t <= from + to).map(|(_, p)| p).collect::<Vec<_>>();
        let rest = shown(run.fed[0], ms(450)).last().copied().expect("the page shown");
        assert!(!shown(run.fed[1], ms(2 * PERIOD_MS)).is_empty(), "pressed: a picture at once");
        let pressed = shown(run.fed[1], ms(290));
        assert!(pressed.len() >= 5 && pressed.iter().all(|p| *p != rest), "pressed: the row on its spring, {} pictures", pressed.len());
        assert!(!shown(run.fed[2], ms(2 * PERIOD_MS)).is_empty(), "let go: a picture at once");
        let up = shown(run.fed[2], ms(400));
        assert!(up.len() >= 5 && up.last().is_some_and(|p| *p == rest), "let go: back on its spring to the page as it was, {} pictures", up.len());
        assert!(shown(run.fed[2] + ms(400), ms(600)).is_empty(), "at rest: nothing more");
        assert!(shown(run.fed[4], ms(800)).is_empty(), "the spring off: OK shows nothing");
    }

    /// A row of the moving rows where each theme's page is its background
    /// alone, and those backgrounds.
    fn plain_row(fonts: &'static canvas::Fonts, themes: &[&str]) -> (usize, Vec<[u8; 4]>) {
        // A page's pixels and its moving rows.
        type Drawn = (Vec<[u8; 4]>, (usize, usize));
        let w = LIVE.0 as usize;
        let rows: Vec<Drawn> = themes
            .iter()
            .map(|t| {
                let Event::Line(l) = page("t/x", t, "", 0) else { unreachable!() };
                let f: frame::Frame = serde_json::from_str(&l).unwrap();
                let mut st = paint::State::default();
                let mut cv = canvas::Canvas::new(LIVE.0, LIVE.1, LIVE.2, fonts);
                paint::draw(&mut cv, &f, &mut st);
                (cv.pm.data().as_chunks::<4>().0.to_vec(), paint::page_rows(&st, LIVE.2))
            })
            .collect();
        let (top, bottom) = rows[0].1;
        let y = (top..bottom).rev().find(|&y| rows.iter().all(|(px, _)| px[y * w..(y + 1) * w].iter().all(|p| *p == px[y * w]))).expect("a row of background");
        (y, rows.iter().map(|(px, _)| px[y * w]).collect())
    }

    fn dim(c: [u8; 4]) -> [u8; 4] {
        let d = |v: u8| ((v as u32 * 184) >> 8) as u8;
        [d(c[0]), d(c[1]), d(c[2]), c[3]]
    }

    /// Row y of a picture's pixels.
    fn row_of(pic: &[u8], y: usize) -> Vec<[u8; 4]> {
        let w = LIVE.0 as usize;
        pic[y * w * 4..(y + 1) * w * 4].as_chunks::<4>().0.to_vec()
    }

    /// The first column of row y whose pixel is one of cs.
    fn first(pic: &[u8], y: usize, cs: &[[u8; 4]]) -> Option<usize> {
        row_of(pic, y).iter().position(|p| cs.contains(p))
    }

    fn fonts() -> Option<&'static canvas::Fonts> {
        canvas::Fonts::load().ok().map(|f| &*Box::leak(Box::new(f)))
    }

    const PERIOD_MS: u64 = 17;

    /// Held by each live test alone (`timed`), by the tests that load every
    /// core (`heavy`) together.
    static LIVE_TESTS: std::sync::RwLock<()> = std::sync::RwLock::new(());

    // The live tests run renderers at the panel's pace on real threads: one
    // at a time and never beside a heavy test, and a crowded machine (a
    // chain beside QEMU) gets three tries at their bounds; input held back
    // behind a motion fails every try.
    fn timed(test: fn()) {
        let _one = LIVE_TESTS.write().unwrap_or_else(|e| e.into_inner());
        for _ in 0..2 {
            if std::panic::catch_unwind(test).is_ok() {
                return;
            }
        }
        test();
    }

    /// Held while a test keeps every core busy for seconds (paint's
    /// `every_*_fits` tests: scripts/i18n-check.py, then every text
    /// measured): no live test runs beside it.
    pub fn heavy() -> std::sync::RwLockReadGuard<'static, ()> {
        LIVE_TESTS.read().unwrap_or_else(|e| e.into_inner())
    }

    // A live test waits for the heavy tests running beside it to end.
    #[test]
    fn a_live_test_waits_for_the_heavy_ones() {
        use std::sync::atomic::{AtomicBool, Ordering};
        static RAN: AtomicBool = AtomicBool::new(false);
        let held = heavy();
        let live = std::thread::spawn(|| timed(|| RAN.store(true, Ordering::SeqCst)));
        std::thread::sleep(Duration::from_millis(100));
        assert!(!RAN.load(Ordering::SeqCst), "it ran beside a heavy test");
        drop(held);
        live.join().unwrap();
        assert!(RAN.load(Ordering::SeqCst), "it never ran");
    }

    // The Shell's memory level ("memory"): tight or low, the outlines made
    // ahead (warm.rs) go at once with the glyph caches, and the warm-up
    // waits; fine, it goes on; a message with no level changes nothing.
    #[test]
    fn memory_short_lets_go_of_the_glyphs_made_ahead() {
        let _one = warm::tests::one();
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let mut r = headless(fonts);
        r.warms = true;
        warm::tests::reset(0, usize::MAX);
        warm::tests::warm_now(fonts, "\u{4f60}\u{597d}".chars());
        let mut cv = canvas::Canvas::new(64, 64, 1.0, fonts);
        cv.text(canvas::Face::Sans, 12.0, 0.0, 0.0, "Kario", canvas::Rgb(0, 0, 0));
        let held = warm::GATE.bytes();
        r.handle(Event::Line(r#"{"t":"memory"}"#.into()));
        assert_eq!((warm::GATE.bytes(), warm::tests::tight()), (held, false), "a message with no level");
        for level in ["tight", "low"] {
            warm::tests::warm_now(fonts, "\u{4f60}".chars());
            cv.text(canvas::Face::Sans, 12.0, 0.0, 0.0, "Kario", canvas::Rgb(0, 0, 0));
            r.handle(Event::Line(serde_json::json!({"t": "memory", "level": level}).to_string()));
            assert_eq!((warm::GATE.bytes(), canvas::cached().3, canvas::coverage_bytes()), (0, 0, 0), "memory {level}: the glyphs stay");
            assert!(warm::tests::tight(), "memory {level}: the warm-up goes on");
        }
        r.handle(Event::Line(r#"{"t":"memory","level":"fine"}"#.into()));
        assert!(!warm::tests::tight(), "memory fine: the warm-up still waits");
        warm::tests::defaults();
    }

    // The renderer tells the Shell when it begins and ends animating, and
    // the warm-up with it: it makes nothing while something moves (the
    // Shell boosts the CPU meanwhile, 37-motion.md §2.14); a renderer
    // without the warm-up tells only the Shell.
    #[test]
    fn motion_holds_the_warm_up() {
        let _one = warm::tests::one();
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        warm::tests::defaults();
        let mut r = headless(fonts);
        r.motion(true);
        assert!(!warm::tests::moving(), "no warm-up, but it waits");
        r.motion(false);
        r.warms = true;
        r.motion(true);
        assert!(warm::tests::moving(), "it does not wait while something moves");
        r.motion(false);
        assert!(!warm::tests::moving(), "settled, it still waits");
        warm::tests::defaults();
    }

    // The warm-up makes the Han forms of the inner display's frames as they
    // come, drawn or not, PHONE_LANG's before the first: a flip's renderer
    // started with the lid shut draws none until the lid opens. Before, it
    // made those of the frame last drawn, Simplified before the first: a
    // renderer started in Traditional Chinese with the lid shut made
    // Simplified glyphs.
    #[test]
    fn the_warm_up_makes_the_forms_of_the_frames_taken() {
        let _one = warm::tests::one();
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let inner = |lang: &str| Event::Line(serde_json::json!({"t": "frame", "screen": "t/a", "title": "t/a", "lang": lang, "body": [{"kind": "item", "title": "\u{9aa8}"}]}).to_string());
        for (lang, han) in [("zh-Hant", canvas::Han::Tc), ("zh-Hant-HK", canvas::Han::Hk), ("zh-Hans", canvas::Han::Sc), ("en", canvas::Han::Sc)] {
            warm::tests::defaults();
            let mut r = by_hand(LIVE, fonts);
            r.warm_forms();
            assert_eq!(warm::tests::han_forms(), canvas::Han::of(i18n::lang()), "{lang}: before any frame, PHONE_LANG's");
            r.warms = true;
            r.handle(power(false));
            r.display.as_mut().unwrap().log = Some(Vec::new());
            r.handle(inner(lang));
            assert_eq!(warm::tests::han_forms(), han, "{lang}: the panel dark");
            r.handle(Event::Line(r#"{"t":"patch","patch":{"focus":0}}"#.into()));
            assert_eq!(warm::tests::han_forms(), han, "{lang}: after a patch naming no language");
            assert!(r.display.as_mut().unwrap().log.take().unwrap().is_empty(), "{lang}: drawn on the dark panel");
            r.handle(power(true));
            r.handle(inner(lang));
            assert_eq!(warm::tests::han_forms(), han, "{lang}: the panel lit");
        }
        canvas::set_han(canvas::Han::default());
        warm::tests::defaults();
    }

    // The Shell's watchdog asks "alive" (shell/paintwatch.go): the frame
    // loop answers it, after the page queued ahead of the ask is on the
    // panel; the thread reading the Shell's lines never does.
    #[test]
    fn alive_is_answered_by_the_frame_loop() {
        timed(alive_is_answered_by_the_frame_loop_once)
    }

    fn alive_is_answered_by_the_frame_loop_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let run = live(fonts, vec![(0, page("t/a", "light", "", 0)), (0, Event::Line(r#"{"t":"alive","n":7}"#.into()))], "", |_| {});
        let answers: Vec<_> = run.sent.iter().filter(|(_, m)| m["t"] == "alive").collect();
        assert_eq!(answers.len(), 1, "one answer to one ask: {:?}", run.sent);
        assert_eq!(answers[0].1["n"], 7);
        let shown = run.shown.first().expect("the page reached the panel").0;
        assert!(answers[0].0 >= shown, "answered before the page queued ahead of the ask was on the panel");
    }

    // Back while a page is still sliding in: the page turns round where
    // the panel shows it and slides back out from there, in the share of
    // the time the way back is; it does not first finish coming in.
    #[test]
    fn a_frame_mid_transition_takes_over_from_what_shows() {
        timed(a_frame_mid_transition_takes_over_from_what_shows_once)
    }

    fn a_frame_mid_transition_takes_over_from_what_shows_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let (y, bg) = plain_row(fonts, &["retro", "light"]);
        let run = live(fonts, vec![(0, page("t/a", "retro", "", 0)), (300, page("t/b", "light", "push", 1)), (360, page("t/a", "retro", "pop", 2))], "", |_| {});
        let (back, taken) = run.took(2);
        let edge = |pic: &[u8]| first(pic, y, &[bg[1]]).unwrap_or(LIVE.0 as usize);
        let at_back = run.shown.iter().filter(|(t, _)| *t <= taken).map(|(_, p)| edge(p)).min().unwrap();
        assert!((20..220).contains(&at_back), "the push was half-way when Back came: its page's edge at {at_back}");
        let after: Vec<(u64, usize)> = run.shown.iter().filter(|(t, _)| *t > taken).map(|(t, p)| (t.duration_since(back).as_millis() as u64, edge(p))).collect();
        assert!(after.iter().all(|&(_, e)| e + 1 >= at_back), "the page went on coming in after Back (edge at Back {at_back}): {after:?}");
        assert!(after.windows(2).all(|w| w[1].1 >= w[0].1), "it slides back out without stopping or turning: {after:?}");
        assert!(after.iter().filter(|&&(_, e)| e > at_back && e < LIVE.0 as usize).count() >= 2, "it slides, not jumps: {after:?}");
        let (last_ms, last) = run.shown.last().map(|(t, p)| (t.saturating_duration_since(back).as_millis() as u64, p)).unwrap();
        assert!(row_of(last, y).iter().all(|p| *p == bg[0]), "it ends on the page under it");
        assert!(last_ms <= 150 + 3 * PERIOD_MS, "the way back took {last_ms} ms: {after:?}");
    }

    /// A page of `rows` rows (none: its theme's background alone), coming
    /// in by kind.
    fn rows_page(screen: &str, theme: &str, rows: usize, kind: &str, n: u64) -> Event {
        let body: Vec<_> = (0..rows).map(|i| serde_json::json!({"kind": "item", "title": format!("Row {i}")})).collect();
        let mut v = serde_json::json!({"t": "frame", "screen": screen, "theme": theme, "body": body});
        if !kind.is_empty() {
            v["transition"] = serde_json::json!({"kind": kind, "n": n});
        }
        Event::Line(v.to_string())
    }

    /// A frame's picture drawn at once, and its moving rows.
    fn picture(fonts: &'static canvas::Fonts, ev: Event) -> (Vec<u8>, (usize, usize)) {
        let Event::Line(l) = ev else { unreachable!() };
        let f: frame::Frame = serde_json::from_str(&l).unwrap();
        let mut st = paint::State::default();
        let mut cv = canvas::Canvas::new(LIVE.0, LIVE.1, LIVE.2, fonts);
        paint::draw(&mut cv, &f, &mut st);
        (cv.pm.data().to_vec(), paint::page_rows(&st, LIVE.2))
    }

    // Back while the notification centre still comes down from under the
    // status bar: it turns round where the panel shows it and goes back up
    // from there, in the share of the time the way back is; its bottom
    // edge leads both ways, and the page under it stays put, dimmed (taken
    // over from the screen instead, the page under it would go up with it).
    #[test]
    fn a_page_from_the_top_turns_round_where_it_shows() {
        timed(a_page_from_the_top_turns_round_where_it_shows_once)
    }

    fn a_page_from_the_top_turns_round_where_it_shows_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let (centre, (top, bottom)) = picture(fonts, rows_page("t/n", "light", 0, "", 0));
        let (under, _) = picture(fonts, rows_page("t/a", "retro", 12, "", 0));
        let x = (0..LIVE.0 as usize).rev().find(|&x| (top..bottom).all(|y| row_of(&centre, y)[x] == row_of(&centre, top)[x])).expect("a column of background");
        let bg = row_of(&centre, top)[x];
        let mut dimmed = Vec::new();
        motion::dimmed(&mut dimmed, &under);
        let feed = vec![(0, rows_page("t/a", "retro", 12, "", 0)), (300, rows_page("t/n", "light", 0, "drop", 1)), (360, rows_page("t/a", "retro", 12, "lift", 2))];
        let run = live(fonts, feed, "", |_| {});
        let came = run.fed[1];
        let (back, taken) = run.took(2);
        let rows = |pic: &[u8], ys: std::ops::Range<usize>| ys.map(|y| row_of(pic, y)).collect::<Vec<_>>();
        // How far down the centre shows: its rows, then the page under it.
        let edge = |pic: &[u8]| (top..bottom).find(|&y| row_of(pic, y)[x] != bg).unwrap_or(bottom);
        let moving: Vec<&(Instant, Vec<u8>)> = run.shown.iter().filter(|(t, p)| *t > came && rows(p, top..bottom) != rows(&under, top..bottom)).collect();
        for (t, p) in &moving {
            let e = edge(p);
            assert!(rows(p, e..bottom) == rows(&dimmed, e..bottom), "{} ms in: under the centre's edge at {e}, the page under it, dimmed where it was", t.saturating_duration_since(came).as_millis());
        }
        let down: Vec<usize> = moving.iter().filter(|(t, _)| *t <= taken).map(|(_, p)| edge(p)).collect();
        assert!(down.windows(2).all(|w| w[1] >= w[0]), "it came down: {down:?}");
        let at_back = down.iter().copied().max().unwrap_or(top);
        assert!(at_back > top + 4 && at_back + 4 < bottom, "it was part way down when Back came: {at_back} in {top}..{bottom}: {down:?}");
        let after: Vec<(u64, usize)> = moving.iter().filter(|(t, _)| *t > taken).map(|(t, p)| (t.duration_since(back).as_millis() as u64, edge(p))).collect();
        assert!(after.iter().all(|&(_, e)| e <= at_back + 1), "it went on coming down after Back (edge at Back {at_back}): {after:?}");
        assert!(after.windows(2).all(|w| w[1].1 <= w[0].1), "it goes back up without stopping or turning: {after:?}");
        assert!(after.iter().filter(|&&(_, e)| e > top && e < at_back).count() >= 2, "it slides, not jumps: {after:?}");
        let (last_ms, last) = run.shown.last().map(|(t, p)| (t.saturating_duration_since(back).as_millis() as u64, p)).unwrap();
        assert!(rows(last, top..bottom) == rows(&under, top..bottom), "it ends on the page under it, not dimmed");
        assert!(last_ms <= 150 + 3 * PERIOD_MS, "the way back took {last_ms} ms: {after:?}");
    }

    /// The launcher: a grid of six apps' tiles; coming back by kind, it
    /// names the fifth as what the page shrinks back into.
    fn launcher(kind: &str, n: u64) -> Event {
        let tiles: Vec<_> = (0..6).map(|i| serde_json::json!({"icon": "app", "title": format!("App {i}")})).collect();
        let mut v = serde_json::json!({"t": "frame", "screen": "system/sys.menu", "title": "Menu", "theme": "retro", "body": [{"kind": "grid", "columns": 3, "tiles": tiles}]});
        if !kind.is_empty() {
            v["transition"] = serde_json::json!({"kind": kind, "n": n, "origin": {"node": 0, "tile": 4}});
        }
        Event::Line(v.to_string())
    }

    /// An app's page opened from the launcher's fifth tile (or a node of
    /// its that is not there).
    fn opened(node: usize, n: u64) -> Event {
        let Event::Line(l) = page("a/main", "light", "push", n) else { unreachable!() };
        let mut v: serde_json::Value = serde_json::from_str(&l).unwrap();
        v["transition"]["origin"] = serde_json::json!({"node": node, "tile": 4});
        Event::Line(v.to_string())
    }

    /// The box (x0, y0, x1, y1) of rows top..bottom of a picture whose
    /// pixels are c, and its area.
    fn box_of(pic: &[u8], (top, bottom): (usize, usize), c: [u8; 4]) -> Option<((usize, usize, usize, usize), usize)> {
        let mut b: Option<(usize, usize, usize, usize)> = None;
        for y in top..bottom {
            for (x, p) in row_of(pic, y).iter().enumerate() {
                if *p == c {
                    let (x0, y0, x1, y1) = b.unwrap_or((x, y, x + 1, y + 1));
                    b = Some((x0.min(x), y0.min(y), x1.max(x + 1), y1.max(y + 1)));
                }
            }
        }
        b.map(|b| (b, (b.2 - b.0) * (b.3 - b.1)))
    }

    // An app opened from the launcher's tile grows out of it (37-motion.md
    // §2.11): the first step a card about the tile, the launcher dimmed
    // around it, the card bigger at each step until it is the page; Back
    // to the launcher, it shrinks back into the tile and the launcher
    // shows undimmed. A tile the frame before did not show: it slides.
    #[test]
    fn an_app_grows_out_of_its_tile_and_shrinks_back() {
        timed(an_app_grows_out_of_its_tile_and_shrinks_back_once)
    }

    fn an_app_grows_out_of_its_tile_and_shrinks_back_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let (menu, rows) = picture(fonts, launcher("", 0));
        let (app, _) = picture(fonts, page("a/main", "light", "", 0));
        let mut st = paint::State::default();
        let Event::Line(l) = launcher("", 0) else { unreachable!() };
        paint::draw(&mut canvas::Canvas::new(LIVE.0, LIVE.1, LIVE.2, fonts), &serde_json::from_str(&l).unwrap(), &mut st);
        let tile = paint::origin_rect(&st, LIVE.2, &frame::Origin { node: 0, tile: Some(4) }).expect("the tile shows");
        let (_, bg) = plain_row(fonts, &["retro", "light"]);
        let mut dimmed = Vec::new();
        motion::dimmed(&mut dimmed, &menu);
        let run = live(fonts, vec![(0, launcher("", 0)), (300, opened(0, 1)), (800, launcher("pop", 2))], "", |_| {});
        let (open, back) = (run.fed[1], run.fed[2]);
        let page_area = LIVE.0 as usize * (rows.1 - rows.0);
        let grew: Vec<(usize, usize, usize, usize, usize)> = run
            .shown
            .iter()
            .filter(|(t, p)| *t > open && *t < back && *p != app)
            .filter_map(|(_, p)| box_of(p, rows, bg[1]).map(|(b, a)| (b.0, b.1, b.2, b.3, a)))
            .collect();
        assert!(grew.len() >= 3, "it grew in steps: {grew:?}");
        let (x0, y0, x1, y1, a) = grew[0];
        assert!(a * 3 < page_area, "the first step a card, not the page: {grew:?}");
        let near = |v: usize, at: usize| v.abs_diff(at) * 3 < LIVE.0 as usize;
        assert!(near(x0, tile.x0) && near(y0, tile.y0) && near(x1, tile.x1) && near(y1, tile.y1), "about the tile {tile:?}: {grew:?}");
        assert!(grew.windows(2).all(|w| w[1].4 >= w[0].4), "bigger at each step: {grew:?}");
        let step = run.shown.iter().find(|(t, p)| *t > open && *p != app && box_of(p, rows, bg[1]).is_some()).map(|(_, p)| p).unwrap();
        assert!(y0 > rows.0 && row_of(step, rows.0) == row_of(&dimmed, rows.0), "around the card the launcher, dimmed");
        assert!(run.shown.iter().rfind(|(t, _)| *t < back).is_some_and(|(_, p)| *p == app), "it ends on the app's page");
        let shrank: Vec<usize> = run.shown.iter().filter(|(t, p)| *t > back && *p != menu).filter_map(|(_, p)| box_of(p, rows, bg[1]).map(|(_, a)| a)).collect();
        assert!(shrank.len() >= 3 && shrank.windows(2).all(|w| w[1] <= w[0]), "it shrank back in steps: {shrank:?}");
        assert!(shrank.last().is_some_and(|&a| a * 3 < page_area), "into the tile: {shrank:?}");
        assert!(run.shown.last().is_some_and(|(_, p)| *p == menu), "it ends on the launcher, not dimmed");

        // Back while it grows: it shrinks back from where it is.
        let run = live(fonts, vec![(0, launcher("", 0)), (300, opened(0, 1)), (370, launcher("pop", 2))], "", |_| {});
        let (_, taken) = run.took(2);
        let area = |p: &[u8]| box_of(p, rows, bg[1]).map_or(0, |(_, a)| a);
        let at_back = run.shown.iter().filter(|(t, _)| *t > run.fed[1] && *t <= taken).map(|(_, p)| area(p)).max().unwrap_or(0);
        assert!(at_back > 0 && at_back < page_area, "it was part way out when Back came: {at_back} of {page_area}");
        let after: Vec<usize> = run.shown.iter().filter(|(t, p)| *t > taken && *p != menu).map(|(_, p)| area(p)).collect();
        assert!(after.iter().all(|&a| a <= at_back + LIVE.0 as usize), "it went on growing after Back ({at_back}): {after:?}");
        assert!(after.windows(2).all(|w| w[1] <= w[0]), "it shrinks back without turning again: {after:?}");
        assert!(run.shown.last().is_some_and(|(_, p)| *p == menu));

        // An app not started yet: its outline grows out of the tile, and
        // its first page, come meanwhile, goes on growing from there.
        let skeleton = serde_json::json!({"t": "frame", "screen": "", "title": "a", "theme": "light", "skeleton": true, "loading": "…", "transition": {"kind": "push", "n": 1, "origin": {"node": 0, "tile": 4}}});
        let run = live(fonts, vec![(0, launcher("", 0)), (300, Event::Line(skeleton.to_string())), (340, page("a/main", "light", "", 0))], "", |_| {});
        let areas: Vec<usize> = run.shown.iter().filter(|(t, p)| *t > run.fed[1] && *p != app).map(|(_, p)| area(p)).collect();
        assert!(areas.len() >= 3 && areas[0] * 3 < page_area, "the outline grew out of the tile: {areas:?}");
        assert!(areas.windows(2).all(|w| w[1] >= w[0]), "the first page took over without starting again: {areas:?}");
        assert!(run.shown.last().is_some_and(|(_, p)| *p == app), "it ends on the first page");

        // What it opened from not shown: it slides in from the right edge.
        let run = live(fonts, vec![(0, launcher("", 0)), (300, opened(3, 1))], "", |_| {});
        let y = (rows.0 + rows.1) / 2;
        let edges: Vec<usize> = run.shown.iter().filter(|(t, p)| *t > run.fed[1] && *p != app).filter_map(|(_, p)| first(p, y, &[bg[1]])).collect();
        assert!(edges.len() >= 2 && edges.windows(2).all(|w| w[1] <= w[0]) && edges[0] > LIVE.0 as usize / 3, "it slid in: {edges:?}");
    }

    /// The standby screen, popped back to by a transition numbered n (0:
    /// none); home: by the swipe up from the bottom edge.
    fn home_idle(n: u64, home: bool) -> Event {
        let mut v = serde_json::json!({"t": "frame", "screen": "system/sys.idle", "status": {"time": "10:00", "battery": 80}, "soft": ["Menu", "", "Contacts"],
            "idle": {"time": "10:00", "date": "Wed 16 Dec", "operator": "Kario"}});
        if n > 0 {
            v["transition"] = serde_json::json!({"kind": "pop", "n": n, "home": home});
        }
        Event::Line(v.to_string())
    }

    // An app's page swiped home from the bottom edge (the frame's
    // transition.home, 37-motion.md §3) shrinks at each step towards
    // the bottom middle, staying in the middle across and going down, the
    // standby screen dimmed around it, and ends on the standby screen
    // undimmed. The same pop without home slides the whole page.
    #[test]
    fn a_page_swiped_home_shrinks_into_the_bottom_middle() {
        timed(a_page_swiped_home_shrinks_into_the_bottom_middle_once)
    }

    fn a_page_swiped_home_shrinks_into_the_bottom_middle_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let (idle, rows) = picture(fonts, home_idle(0, false));
        let mut dimmed = Vec::new();
        motion::dimmed(&mut dimmed, &idle);
        let (w, h) = (LIVE.0 as usize, rows.1 - rows.0);
        // The box (x0, y0, x1, y1) of the page's rows where a picture is
        // not the standby screen dimmed: the page going.
        let going = |p: &[u8]| {
            let mut b: Option<(usize, usize, usize, usize)> = None;
            for y in rows.0..rows.1 {
                for (x, (a, d)) in row_of(p, y).iter().zip(row_of(&dimmed, y)).enumerate() {
                    if *a != d {
                        let (x0, y0, x1, y1) = b.unwrap_or((x, y, x + 1, y + 1));
                        b = Some((x0.min(x), y0.min(y), x1.max(x + 1), y1.max(y + 1)));
                    }
                }
            }
            b
        };
        // The steps of the first 100 ms of the 150: later the page has
        // faded too far for its edges to tell.
        let steps = |home: bool| {
            let run = live(fonts, vec![(0, home_idle(0, false)), (300, page("a/main", "light", "push", 1)), (900, home_idle(2, home))], "", |_| {});
            let (taken, _) = run.took(2);
            let steps: Vec<(usize, usize, usize, usize)> =
                run.shown.iter().filter(|(t, p)| *t > taken && *t <= taken + Duration::from_millis(100) && *p != idle).filter_map(|(_, p)| going(p)).collect();
            assert!(run.shown.last().is_some_and(|(_, p)| *p == idle), "home {home}: it ends on the standby screen, not dimmed");
            assert!(steps.len() >= 3, "home {home}: it went in steps: {steps:?}");
            steps
        };
        let area = |b: &(usize, usize, usize, usize)| (b.2 - b.0) * (b.3 - b.1);
        let mid = |b: &(usize, usize, usize, usize)| b.1 + b.3;
        let home = steps(true);
        assert!(home.windows(2).all(|s| area(&s[1]) <= area(&s[0])), "smaller at each step: {home:?}");
        assert!(home.iter().all(|b| (b.0 + b.2).abs_diff(w) <= 2), "in the middle across: {home:?}");
        assert!(home.windows(2).all(|s| mid(&s[1]) + 1 >= mid(&s[0])), "going down: {home:?}");
        let last = home.last().unwrap();
        assert!(area(last) * 2 < w * h && mid(last) > rows.0 + rows.1 + h / 10, "towards the bottom middle: {last:?} in rows {rows:?}");
        let slid = steps(false);
        assert!(slid.iter().all(|b| b.1 <= rows.0 + 1 && b.3 + 1 >= rows.1), "without home it slides, the whole page's height: {slid:?}");
    }

    // Back twice in a row: the second takes over from what the panel shows
    // at the speed it moves, the page in between leaving with the one on
    // top; it never rests on the screen, and the whole is a Back's time
    // after the second, not two Backs' one after the other.
    #[test]
    fn two_backs_in_a_row_are_one_motion_at_the_speed_shown() {
        timed(two_backs_in_a_row_are_one_motion_at_the_speed_shown_once)
    }

    fn two_backs_in_a_row_are_one_motion_at_the_speed_shown_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let (y, bg) = plain_row(fonts, &["", "retro", "light"]);
        let feed = vec![
            (0, page("t/h", "", "", 0)),
            (250, page("t/a", "retro", "push", 1)),
            (600, page("t/b", "light", "push", 2)),
            (950, page("t/a", "retro", "pop", 3)),
            (995, page("t/h", "", "pop", 4)),
        ];
        let run = live(fonts, feed, "", |_| {});
        let (back, again) = (run.took(3).0, run.took(4).0);
        // Speeds by when the steps were drawn, where the clock had their
        // motion: a crowded machine's hand-overs come 0 to 10 ms late each.
        let ms = |t: Instant| t.saturating_duration_since(back).as_secs_f32() * 1000.0;
        let top_edge = |pic: &[u8]| first(pic, y, &[bg[2]]).unwrap_or(LIVE.0 as usize) as f32;
        let mid_edge = |pic: &[u8]| first(pic, y, &[bg[1], dim(bg[1])]).unwrap_or(LIVE.0 as usize) as f32;
        let pictures = || run.shown.iter().zip(&run.drawn).map(|((t, p), d)| (*t, ms(*d), p.as_slice()));
        let before: Vec<(f32, f32)> = pictures().filter(|&(t, ..)| t > back && t <= again).map(|(_, d, p)| (d, top_edge(p))).collect();
        assert!(before.len() >= 2, "the first Back showed steps: {before:?}");
        let [(t0, e0), (t1, e1)] = [before[before.len() - 2], before[before.len() - 1]];
        let shown = (e1 - e0) / (t1 - t0);
        assert!(shown > 0.5, "the page on top slid out at {shown} px/ms: {before:?}");
        // Its speed when the second Back was taken: a pop from rest slows as
        // (1 - t)², t the share of its time gone (its last two steps may be
        // a period or more before, on a crowded machine).
        let pop = motion::Kind::Pop.duration().as_secs_f32() * 1000.0;
        let slows = |ms: f32| (1.0 - ms / pop).max(0.0).powi(2);
        let speed = shown * slows(ms(again)) / slows((t0 + t1) / 2.0);
        let after: Vec<(f32, f32, &[u8])> = pictures().filter(|&(t, ..)| t > again).map(|(_, d, p)| (d - ms(again), mid_edge(p), p)).collect();
        let mids: Vec<(f32, f32)> = after.iter().map(|&(t, e, _)| (t, e)).collect();
        assert!(mids.len() >= 2 && mids.iter().take(3).any(|&(_, e)| e > 0.0), "the page in between did not start leaving at once: {mids:?}");
        // From the step drawn as the second Back was taken (the screen as it
        // was) to the next: past those a motion from rest has caught up.
        let [(a0, m0), (a1, m1)] = [mids[0], mids[1]];
        let moved = (m1 - m0) / (a1 - a0);
        // A fresh pop g ms into the first is 1 / (1 - g / 150)² as fast as
        // the speed shown: 1.56 times at 30 ms, where a loaded machine may
        // take the second Back; 1.3 still catches it from 19 ms on.
        assert!(moved >= 0.5 * speed && moved <= 1.3 * speed, "the page in between left at {moved} px/ms, the one on top had {speed}: {mids:?}");
        assert!(mids.windows(2).all(|w| w[1].1 >= w[0].1), "it leaves without stopping or turning: {mids:?}");
        assert!(after.iter().all(|(_, _, p)| !row_of(p, y).iter().all(|c| *c == bg[1])), "the page in between rested on the screen: {mids:?}");
        let (last_ms, last) = run.shown.last().map(|(t, p)| (t.saturating_duration_since(again).as_millis() as u64, p)).unwrap();
        assert!(row_of(last, y).iter().all(|p| *p == bg[0]), "it ends on the first page");
        assert!(last_ms <= 150 + 3 * PERIOD_MS, "the second Back took {last_ms} ms more: {mids:?}");
    }

    // Capped by the Shell at 30 frames a second ("fps", a hot phone), a
    // page's slide steps a frame of the cap apart, not the panel's (60 Hz:
    // 17 ms); lifted, at the panel's again.
    #[test]
    fn the_shells_cap_spaces_the_steps() {
        timed(the_shells_cap_spaces_the_steps_once)
    }

    fn the_shells_cap_spaces_the_steps_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let dir = std::env::temp_dir().join(format!("paint-fps-{}", std::process::id()));
        let feed = vec![
            (0, page("t/a", "retro", "", 0)),
            (100, Event::Line(r#"{"t":"fps","max":30}"#.into())),
            (300, page("t/b", "light", "push", 1)),
            (800, Event::Line(r#"{"t":"fps","max":0}"#.into())),
            (900, page("t/c", "retro", "push", 2)),
        ];
        let run = live(fonts, feed, &dir.to_string_lossy(), |_| {});
        let gaps = |from: Instant, to: Instant| -> Vec<u64> {
            let at: Vec<Instant> = run.shown.iter().map(|(t, _)| *t).filter(|t| *t >= from && *t < to).collect();
            at.windows(2).map(|w| w[1].duration_since(w[0]).as_millis() as u64).collect()
        };
        let capped = gaps(run.fed[2], run.fed[3]);
        assert!(capped.len() >= 3 && capped.iter().all(|g| *g >= 25), "capped at 30, the slide's steps came {capped:?} ms apart");
        let free = gaps(run.fed[4], run.fed[4] + Duration::from_millis(400));
        assert!(free.iter().any(|g| *g < 25), "the cap lifted, the steps came {free:?} ms apart");
    }

    // A finger on the touchscreen while a page slides in goes to the Shell
    // at once, not after the motion, and so does the answer to a "rate"; a
    // snapshot asked for meanwhile is the page settled.
    #[test]
    fn input_during_a_transition_goes_to_the_shell_at_once() {
        timed(input_during_a_transition_goes_to_the_shell_at_once_once)
    }

    fn input_during_a_transition_goes_to_the_shell_at_once_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let dir = std::env::temp_dir().join(format!("paint-live-{}", std::process::id()));
        let stamp = || perf::Stamp::now(perf::Source::Kernel);
        let feed = vec![
            (0, page("t/a", "retro", "", 0)),
            (300, page("t/b", "light", "push", 1)),
            (330, Event::Touch(1, touch::Phase::Down, 120.0, 200.0, stamp())),
            (345, Event::Touch(1, touch::Phase::Move, 140.0, 200.0, stamp())),
            (360, Event::Touch(1, touch::Phase::Up, 140.0, 200.0, stamp())),
            (370, Event::Line(r#"{"t":"snap","name":"mid"}"#.into())),
            (380, Event::Line(r#"{"t":"rate","hz":120}"#.into())),
        ];
        let run = live(fonts, feed, &dir.to_string_lossy(), |_| {});
        // Each from when the loop took it: until then it waited behind one
        // picture at most (`took`), the rate also behind the snapshot ahead
        // of it (its PNG written on a crowded machine can take 100 ms).
        let (_, rated) = run.answer(6, |m| m["t"] == "rate");
        assert_eq!(rated["hz"], 120, "{rated}");
        let phases: Vec<&str> = run.sent.iter().filter(|(_, m)| m["t"] == "touch").map(|(_, m)| m["phase"].as_str().unwrap_or("")).collect();
        assert_eq!(phases, ["down", "move", "up"]);
        let push_ends = run.took(1).0 + motion::Kind::Push.duration();
        let (down, _) = run.answer(2, |m| m["t"] == "touch" && m["phase"] == "down");
        run.answer(3, |m| m["t"] == "touch" && m["phase"] == "move");
        run.answer(4, |m| m["t"] == "touch" && m["phase"] == "up");
        assert!(down < push_ends, "all after the push");
        let snapped = run.sent.iter().find(|(_, m)| m["t"] == "snapped").map(|(_, m)| m.clone()).unwrap();
        assert_eq!(snapped["err"], "", "{snapped}");
        let png = tiny_skia::Pixmap::load_png(dir.join("mid.png")).unwrap();
        let Event::Line(l) = page("t/b", "light", "", 0) else { unreachable!() };
        let mut cv = canvas::Canvas::new(LIVE.0, LIVE.1, LIVE.2, fonts);
        paint::draw(&mut cv, &serde_json::from_str(&l).unwrap(), &mut paint::State::default());
        assert!(png.data() == cv.pm.data(), "the snapshot is the page settled");
        let _ = std::fs::remove_dir_all(&dir);
    }

    // A finger that comes down while a list scrolls goes to the Shell at
    // once, on the row the panel shows under it then: neither the one under
    // it before the scroll nor the one the scroll ends with.
    #[test]
    fn a_touch_during_a_scroll_is_on_what_shows() {
        timed(a_touch_during_a_scroll_is_on_what_shows_once)
    }

    fn a_touch_during_a_scroll_is_on_what_shows_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let list = |focus: i32| serde_json::json!({"t": "frame", "screen": "a/list", "title": "Settings", "focus": focus, "body": (0..30).map(|i| serde_json::json!({"kind": "item", "title": format!("Row {i}"), "focused": i == focus})).collect::<Vec<_>>()});
        let (x, y) = (120.0, 160.0);
        let drawn_on = |focus, h| {
            let mut st = paint::State::default();
            let mut cv = canvas::Canvas::new(LIVE.0, h, LIVE.2, fonts);
            paint::draw(&mut cv, &serde_json::from_value(list(focus)).unwrap(), &mut st);
            (cv.pm.data().to_vec(), st)
        };
        let settled = |focus| paint::hit(&drawn_on(focus, LIVE.1).1, x, y).json();
        let (_, st) = drawn_on(0, LIVE.1);
        let body: Vec<usize> = (0..LIVE.1 as usize).filter(|&r| paint::hit(&st, x, r as f32).json()["area"] == "body").collect();
        // The whole list drawn unscrolled, on a screen as tall: a picture of
        // the scroll is its body rows dy further down (dy whole rows,
        // paint.rs), but for the sliding highlight and the scroll bar at
        // the right edge.
        let (tall, tall_st) = drawn_on(-1, 3000);
        let scrolled = |pic: &[u8]| {
            let (w, cols) = (LIVE.0 as usize * 4, (LIVE.0 as usize - 8) * 4);
            let same = |dy: usize| body.iter().filter(|&&r| pic[r * w..r * w + cols] == tall[(r + dy) * w..(r + dy) * w + cols]).count();
            let dy = (0..tall.len() / w - LIVE.1 as usize).max_by_key(|&dy| same(dy)).unwrap();
            assert!(same(dy) * 2 > body.len(), "no scroll of the list: {} of {} rows", same(dy), body.len());
            dy
        };
        let stamp = || perf::Stamp::now(perf::Source::Kernel);
        let feed = vec![
            (0, Event::Line(list(0).to_string())),
            (300, Event::Line(list(29).to_string())),
            (345, Event::Touch(1, touch::Phase::Down, x, y, stamp())),
            (360, Event::Touch(1, touch::Phase::Up, x, y, stamp())),
        ];
        let run = live(fonts, feed, ".", |_| {});
        let (_, down) = run.answer(2, |m| m["t"] == "touch" && m["phase"] == "down");
        // What the panel showed when the loop took the finger: the scroll's
        // step then, however late a crowded machine drew it.
        let taken = run.took(2).0;
        let dy = scrolled(&run.shown.iter().rfind(|(t, _)| *t <= taken).unwrap().1);
        let under = paint::hit(&tall_st, x, y + dy as f32).json();
        assert_eq!(down["hit"], under, "not on the row the panel showed under it, {dy} px down the list");
        assert_ne!(under, settled(0), "the scroll had not moved when the finger came ({dy} px)");
        assert_ne!(under, settled(29), "the scroll had ended when the finger came ({dy} px)");
    }

    // Steps that take a period or more (a big screen, a busy CPU: each is
    // due as soon as the one before is handed over) still let what comes
    // in through between two of them.
    #[test]
    fn slow_steps_do_not_hold_up_input() {
        timed(slow_steps_do_not_hold_up_input_once)
    }

    fn slow_steps_do_not_hold_up_input_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let stamp = || perf::Stamp::now(perf::Source::Kernel);
        let feed = vec![
            (0, page("t/a", "retro", "", 0)),
            (300, page("t/b", "light", "push", 1)),
            (340, Event::Touch(1, touch::Phase::Down, 120.0, 200.0, stamp())),
            (360, Event::Touch(1, touch::Phase::Up, 120.0, 200.0, stamp())),
        ];
        let run = live(fonts, feed, ".", |r| r.cost = Duration::from_millis(200));
        let moved = run.shown.iter().filter(|(t, _)| *t > run.fed[1]).count();
        assert!(moved >= 5, "the push did not step: {moved} pictures");
        // Until the loop took it one step at most went first (`took`).
        run.answer(2, |m| m["t"] == "touch");
    }

    // A frame without a transition of its own while a page slides in (the
    // clock moving on) is on the panel at the next step, the status bar
    // beside the moving rows too, and the page slides on.
    #[test]
    fn a_frame_carried_mid_transition_shows_at_the_next_step() {
        timed(a_frame_carried_mid_transition_shows_at_the_next_step_once)
    }

    fn a_frame_carried_mid_transition_shows_at_the_next_step_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let (y, bg) = plain_row(fonts, &["retro", "light"]);
        let Event::Line(l) = page("t/b", "light", "", 0) else { unreachable!() };
        let mut ticked: serde_json::Value = serde_json::from_str(&l).unwrap();
        ticked["status"] = serde_json::json!({"time": "12:34"});
        let run = live(fonts, vec![(0, page("t/a", "retro", "", 0)), (300, page("t/b", "light", "push", 1)), (330, Event::Line(ticked.to_string()))], "", |_| {});
        let mut cv = canvas::Canvas::new(LIVE.0, LIVE.1, LIVE.2, fonts);
        let mut st = paint::State::default();
        paint::draw(&mut cv, &serde_json::from_value(ticked).unwrap(), &mut st);
        let bar = paint::page_rows(&st, LIVE.2).0 * LIVE.0 as usize * 4;
        let has_clock = |p: &[u8]| p[..bar] == cv.pm.data()[..bar];
        let (at, pic) = run.shown.iter().find(|(_, p)| has_clock(p)).expect("the clock never showed");
        // Counted in pictures, not ms: on a crowded machine a step takes longer, the order stays.
        let before = run.shown.iter().filter(|(t, _)| *t > run.fed[2] && t < at).count();
        assert!(before <= 1, "the clock showed {before} pictures after its frame came");
        // Half its time in (it began once its frame came) the page is still
        // far from its place; a machine that held the steps up longer may
        // have ended the push by the next one.
        if *at < run.fed[1] + motion::Kind::Push.duration() / 2 {
            assert!(!row_of(pic, y).iter().all(|p| *p == bg[1]), "the push had ended by then");
        }
        assert!(run.shown.iter().filter(|(t, _)| t > at).all(|(_, p)| has_clock(p)), "the clock went away again");
        assert!(run.shown.last().is_some_and(|(_, p)| p[..] == cv.pm.data()[..]), "it ends on the frame carried");
    }

    // A toast that comes with a page pushed rises while the page slides in,
    // as it would on a page at rest: it is not held behind the soft keys
    // for the push and put in place at its end, and once risen it stays.
    #[test]
    fn what_a_transitions_frame_sets_moving_moves_in_it() {
        timed(what_a_transitions_frame_sets_moving_moves_in_it_once)
    }

    fn what_a_transitions_frame_sets_moving_moves_in_it_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let with_toast = |kind: &str| {
            let Event::Line(l) = page("t/b", "light", kind, 1) else { unreachable!() };
            let mut v: serde_json::Value = serde_json::from_str(&l).unwrap();
            v["toast"] = "Saved".into();
            Event::Line(v.to_string())
        };
        let (settled, _) = picture(fonts, with_toast(""));
        let (bare, (top, bottom)) = picture(fonts, page("t/b", "light", "", 0));
        let (old, _) = picture(fonts, page("t/a", "retro", "", 0));
        let mut dimmed = Vec::new();
        motion::dimmed(&mut dimmed, &old);
        let rows: Vec<usize> = (top..bottom).filter(|&y| row_of(&settled, y) != row_of(&bare, y)).collect();
        assert!(rows.len() > 4, "the toast is in the moving rows: {rows:?}");
        let y = rows[rows.len() / 2];
        // Colours of the toast's alone in that row: none of either page's.
        let others: Vec<[u8; 4]> = [&bare, &old, &dimmed].iter().flat_map(|p| row_of(p, y)).collect();
        let toast: Vec<[u8; 4]> = row_of(&settled, y).into_iter().filter(|c| !others.contains(c)).collect();
        assert!(!toast.is_empty(), "the toast has a colour of its own");
        let shows_toast = |p: &[u8]| row_of(p, y).iter().any(|c| toast.contains(c));
        let run = live(fonts, vec![(0, page("t/a", "retro", "", 0)), (300, with_toast("push"))], "", |_| {});
        let came = run.took(1).0;
        let ms = |t: Instant| t.saturating_duration_since(came).as_millis() as u64;
        let push: Vec<(u64, bool)> = run.shown.iter().filter(|(t, _)| *t > came && ms(*t) < 180).map(|(t, p)| (ms(*t), shows_toast(p))).collect();
        assert!(push.len() >= 5, "the push stepped: {push:?}");
        let first = push.iter().position(|&(_, on)| on).unwrap_or_else(|| panic!("the toast showed no step of the push: {push:?}"));
        assert!(push[first].0 <= 150 + PERIOD_MS, "it rose by its own time, not the push's: {push:?}");
        assert!(push[first..].iter().all(|&(_, on)| on), "once risen it stays: {push:?}");
        assert!(run.shown.last().is_some_and(|(_, p)| p[..] == settled[..]), "it ends on the page with its toast");
    }

    /// Longer than a push lasts.
    const SLOW_DRAW: Duration = Duration::from_millis(200);

    // A frame that takes longer to draw than its transition lasts (the
    // first menu after boot on QEMU's emulated CPU took 240 ms, a push
    // lasts 180) is on the panel when the transition, over by its first
    // step, ends. It was taken for the frame on the panel already, and
    // the page before stayed until something else changed.
    #[test]
    fn a_frame_drawn_slower_than_its_transition_still_shows() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        assert!(SLOW_DRAW > motion::Kind::Push.duration());
        let (want, _) = picture(fonts, page("t/b", "light", "", 0));
        let mut d = kms::Display::paced(LIVE.0, LIVE.1).unwrap();
        d.log = Some(Vec::new());
        let (_tx, rx) = mpsc::channel::<Event>();
        let mut r = Renderer::new(LIVE, fonts, Some(d), None, gpu::Ask::Cpu, rx, kept);
        r.handle(page("t/a", "retro", "", 0));
        settle(&mut r);
        r.slow_draw = SLOW_DRAW;
        r.handle(page("t/b", "light", "push", 1));
        settle(&mut r);
        let shown = r.display.as_mut().and_then(|d| d.log.take()).unwrap_or_default();
        assert!(shown.last().is_some_and(|(_, p, _)| p[..] == want[..]), "the push's page never reached the panel ({} pictures)", shown.len());
    }

    // The same on the GPU path: the frame composed as the transition began
    // is presented at its end.
    #[test]
    fn a_frame_drawn_slower_than_its_transition_still_shows_on_the_gpu() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let d = kms::Display::paced(LIVE.0, LIVE.1).unwrap();
        let g = match gpu::Gpu::simulated(&d, LIVE.0, LIVE.1, true) {
            Ok(g) => g,
            Err(e) => return eprintln!("no GPU ({e}): skipped"),
        };
        let (_tx, rx) = mpsc::channel::<Event>();
        let mut r = Renderer::new(LIVE, fonts, Some(d), Some(g), gpu::Ask::Compose, rx, kept);
        r.handle(page("t/a", "retro", "", 0));
        settle(&mut r);
        let presents = r.gpu.as_ref().map_or(0, |g| g.drew.presents);
        r.slow_draw = SLOW_DRAW;
        r.handle(page("t/b", "light", "push", 1));
        settle(&mut r);
        let g = r.gpu.as_ref().expect("still on the GPU");
        assert!(g.drew.presents > presents, "the push's page never reached the panel");
    }

    // Back pressed while a page slides in reaches the panel a period or two
    // later, not after the push, and the gate (perf.rs) counts it as a key
    // made during a transition.
    #[test]
    fn a_key_during_a_transition_reaches_the_panel_at_once() {
        timed(a_key_during_a_transition_reaches_the_panel_at_once_once)
    }

    fn a_key_during_a_transition_reaches_the_panel_at_once_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let Event::Line(l) = page("t/a", "retro", "pop", 2) else { unreachable!() };
        let mut back: serde_json::Value = serde_json::from_str(&l).unwrap();
        let (now, mono) = (Instant::now(), perf::mono());
        let made = perf::Stamp { at: mono + Duration::from_millis(355), src: perf::Source::Play };
        back["in"] = serde_json::json!([perf::INPUTS.add(perf::Kind::Key, made)]);
        let run = live(fonts, vec![(0, page("t/a", "retro", "", 0)), (300, page("t/b", "light", "push", 1)), (360, Event::Line(back.to_string()))], "", |_| {});
        let k = &run.perf["key_in_transition"];
        assert_eq!(k["n"].as_u64(), Some(1), "{}", run.perf);
        // The summary has the CPU the renderer used for it (perf::Cpu).
        assert!(run.perf["cpu_time"]["s"].as_f64().is_some_and(|s| s > 0.0) && run.perf["cpu_time"]["wall_s"].as_f64().is_some_and(|w| w > 0.3), "{}", run.perf["cpu_time"]);
        // From when the loop took its frame (`took`: it waited behind one
        // picture at most), on the panel with the first picture after.
        let (taken, first) = run.took(2);
        let on_panel = now + (made.at + Duration::from_secs_f64(k["max"].as_f64().unwrap_or(1e3) / 1000.0)).saturating_sub(mono);
        let pictures = run.shown.iter().filter(|(t, _)| *t > taken && *t < on_panel + Duration::from_millis(1)).count();
        let late = on_panel.saturating_duration_since(taken).as_secs_f64() * 1000.0;
        assert!(pictures <= 1 && late <= (2 * PERIOD_MS) as f64, "on the panel {late:.1} ms after its frame was taken, with picture {pictures} after it (the first {:.1} ms after): {}", first.duration_since(taken).as_secs_f64() * 1000.0, run.perf);
    }

    // A transition on the CPU path draws in the memory the last one left
    // (`Renderer::spare`; a fresh picture's pages cost a few ms at a whole
    // panel's size), whatever was in it, and gives it back at its end.
    #[test]
    fn a_transition_draws_in_the_memory_the_last_one_left() {
        timed(a_transition_draws_in_the_memory_the_last_one_left_once)
    }

    const LEFT: [u8; 4] = [1, 2, 3, 4];

    thread_local! {
        static LEFT_AT: std::cell::RefCell<Vec<usize>> = const { std::cell::RefCell::new(Vec::new()) };
    }

    // The summary's memory: a picture drawn is in the caches' bytes, the
    // resident memory is split into the process's own and the files', and
    // what is locked is said (nothing where locking is not allowed).
    #[test]
    fn the_summary_says_what_the_memory_holds() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        use base64::Engine as _;
        let before = memory()["images"].as_u64().unwrap();
        let mut cv = canvas::Canvas::new(64, 64, 1.0, fonts);
        let rgb = base64::engine::general_purpose::STANDARD.encode(vec![7u8; 40 * 30 * 3]);
        cv.image(&frame::Image { w: 40, h: 30, rgb, ..frame::Image::default() }, 0.0, 0.0, 40.0, 30.0);
        let m = memory();
        assert_eq!(m["images"].as_u64().unwrap(), before + 40 * 30 * 4, "{m}");
        assert!(m["rss_anon"].as_u64().unwrap() > 0 && m["rss_file"].as_u64().unwrap() > 0, "{m}");
        assert!(m["locked"].is_u64(), "{m}");
        #[cfg(target_env = "gnu")]
        assert!(m["malloc"]["in_use"].as_u64().unwrap() > 0, "{m}");
    }

    fn a_transition_draws_in_the_memory_the_last_one_left_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let run = live(fonts, vec![(0, page("t/a", "retro", "", 0)), (300, page("t/b", "light", "push", 1))], "", |r| {
            r.spare = (0..SPARE).map(|_| LEFT.repeat((LIVE.0 * LIVE.1) as usize)).collect();
            LEFT_AT.with(|a| *a.borrow_mut() = r.spare.iter().map(|b| b.as_ptr() as usize).collect());
        });
        let left = |b: &[u8]| b.as_chunks::<4>().0.iter().filter(|p| **p == LEFT).count();
        assert!(run.shown.len() > 4, "the push stepped: {} pictures", run.shown.len());
        assert!(run.shown.iter().all(|(_, p)| left(p) == 0), "nothing of what was in the memory shows");
        let mut at: Vec<usize> = run.spare.iter().map(|b| b.as_ptr() as usize).collect();
        let mut want = LEFT_AT.with(|a| a.borrow().clone());
        at.sort();
        want.sort();
        assert_eq!(at, want, "the same memory, given back");
        assert!(run.spare.iter().all(|b| left(b) == 0), "each held a picture of the push");
    }

    /// A renderer on a panel of no device, driven by hand: no loop, no
    /// threads; each step handed over waits for the panel's period.
    fn by_hand(size: (u32, u32, f32), fonts: &'static canvas::Fonts) -> Renderer {
        let (_, rx) = mpsc::channel::<Event>();
        Renderer::new(size, fonts, Some(kms::Display::paced(size.0, size.1).unwrap()), None, gpu::Ask::Cpu, rx, |_| {})
    }

    /// Steps what moves (a transition, a scroll, a banner) to its end.
    fn settle(r: &mut Renderer) {
        for _ in 0..200 {
            if r.due_at.is_none() {
                return;
            }
            r.step();
        }
    }

    fn power(on: bool) -> Event {
        Event::Line(serde_json::json!({"t": "power", "on": on}).to_string())
    }

    fn held(r: &Renderer, who: &str) -> usize {
        r.pictures().iter().find(|(w, _)| *w == who).map_or(0, |(_, b)| *b)
    }

    /// A list of 40 rows, row focus focused, and more.
    fn long_list(screen: &str, focus: i32, extra: serde_json::Value) -> Event {
        let mut v = serde_json::json!({"t": "frame", "screen": screen, "title": "Settings", "status": {"time": "10:00", "battery": 50}, "focus": focus,
            "body": (0..40).map(|i| serde_json::json!({"kind": "item", "title": format!("Row {i}"), "subtitle": "Subtitle", "focused": i == focus})).collect::<Vec<_>>()});
        frame::merge(&mut v, &extra);
        Event::Line(v.to_string())
    }

    // However many transitions run, of each kind, turned round half-way,
    // taken over by another or not, the memory kept for the next and the
    // transition running hold at most what one CPU transition takes at
    // once (SPARE pictures: the old one, the step, the dimmed page), and
    // each takes all of it: after the first none allocates a picture.
    #[test]
    fn the_spare_pictures_stay_within_what_a_transition_takes() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let mut r = by_hand(LIVE, fonts);
        let bound = SPARE * (LIVE.0 * LIVE.1 * 4) as usize;
        let mut most = 0;
        r.handle(page("t/0", "retro", "", 0));
        let kinds = [("push", "pop"), ("pop", "push"), ("drop", "lift"), ("lift", "drop")];
        for n in 1..=24u64 {
            let (kind, back) = kinds[n as usize % kinds.len()];
            let theme = |n: u64| if n.is_multiple_of(2) { "retro" } else { "light" };
            r.handle(page(&format!("t/{n}"), theme(n), kind, n));
            let mut steps = 0;
            while r.run.is_some() {
                let both = held(&r, "spare") + held(&r, "transition");
                most = most.max(both);
                assert!(both <= bound, "transition {n} ({kind}), step {steps}: {:?}", r.pictures());
                if n.is_multiple_of(3) && steps == 2 {
                    r.handle(page(&format!("t/{}", n - 1), theme(n - 1), back, 1000 + n));
                }
                if n % 3 == 1 && steps == 2 {
                    r.handle(page(&format!("t/{n}x"), theme(n + 1), kind, 2000 + n));
                }
                r.step();
                steps += 1;
            }
            assert_eq!(held(&r, "spare"), bound, "after transition {n} ({kind}): {:?}", r.pictures());
        }
        assert_eq!(most, bound, "no transition took all of it");
    }

    // The panel off, the renderer lets go of the memory kept only to make
    // what moves cheap (37-motion.md §2.7): the pictures kept for the next
    // transition, the spare band, the copies of the panel's buffers. Back
    // on, its frame reaches the panel again whole, and a transition shows
    // what it did before, byte for byte, and keeps its pictures again.
    #[test]
    fn the_panel_off_lets_go_of_what_only_motion_needs() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let mut r = by_hand(LIVE, fonts);
        let screen = (LIVE.0 * LIVE.1 * 4) as usize;
        let retro = || serde_json::json!({"theme": "retro"});
        r.handle(long_list("t/a", 0, retro()));
        r.handle(long_list("t/b", 0, serde_json::json!({"transition": {"kind": "push", "n": 1}})));
        settle(&mut r);
        r.handle(long_list("t/b", 30, serde_json::json!({})));
        settle(&mut r);
        assert_eq!(held(&r, "spare"), SPARE * screen, "{:?}", r.pictures());
        assert!(held(&r, "spare_band") > 0 && held(&r, "panel") > 0, "{:?}", r.pictures());
        r.handle(power(false));
        for who in ["spare", "spare_band", "transition", "panel"] {
            assert_eq!(held(&r, who), 0, "the panel off, {who} kept: {:?}", r.pictures());
        }
        r.display.as_mut().unwrap().log = Some(Vec::new());
        r.handle(power(true));
        r.handle(long_list("t/b", 30, serde_json::json!({})));
        r.handle(long_list("t/a", 0, serde_json::json!({"theme": "retro", "transition": {"kind": "pop", "n": 2}})));
        settle(&mut r);
        let shown = r.display.as_mut().unwrap().log.take().unwrap();
        assert!(shown.len() > 4, "the pop stepped: {} pictures", shown.len());
        let settled = |ev: Event| {
            let Event::Line(l) = ev else { unreachable!() };
            let mut cv = canvas::Canvas::new(LIVE.0, LIVE.1, LIVE.2, fonts);
            let mut st = paint::State::default();
            paint::draw(&mut cv, &serde_json::from_str(&l).unwrap(), &mut st);
            cv.pm.take()
        };
        assert!(shown[0].1 == settled(long_list("t/b", 30, serde_json::json!({}))), "back on, the page is on the panel whole");
        assert!(shown.last().unwrap().1 == settled(long_list("t/a", 0, retro())), "the pop ends on its page");
        assert_eq!(held(&r, "spare"), SPARE * screen, "the pop's pictures kept for the next: {:?}", r.pictures());
    }

    // A frame whose motion never settles on the panel (a knock at the end
    // of the list that never ends) is drawn on at the panel's rate as
    // ever; once it has moved pace::UNSETTLED by the renderer's clock the
    // log says so, naming the screen and what moves, once. The next frame
    // starts over.
    #[test]
    fn a_motion_that_never_settles_on_the_panel_is_logged() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let mut r = by_hand(LIVE, fonts);
        let knocked = |r: &mut Renderer, screen: &str| {
            r.handle(long_list(screen, 3, serde_json::json!({})));
            settle(r);
            paint::knock_forever(&mut r.state);
            r.handle(long_list(screen, 3, serde_json::json!({})));
        };
        let steps = |r: &mut Renderer| {
            for _ in 0..5 {
                assert!(r.due_at.is_some(), "drawn on at the panel's rate: {:?}", r.logged);
                r.step();
            }
        };
        let said = |screen: &str| format!("{screen}: still moving 5000 ms into its motion on the panel, never settling: bump; drawn on at 60 Hz");
        knocked(&mut r, "t/a");
        steps(&mut r);
        assert!(r.logged.is_empty(), "moving a few steps: {:?}", r.logged);
        r.clock = || Instant::now() + pace::UNSETTLED;
        steps(&mut r);
        assert_eq!(r.logged, [said("t/a")], "said once");
        knocked(&mut r, "t/b");
        steps(&mut r);
        assert_eq!(r.logged, [said("t/a")], "a new frame starts over");
        r.clock = || Instant::now() + 2 * pace::UNSETTLED;
        steps(&mut r);
        assert_eq!(r.logged, [said("t/a"), said("t/b")]);
        assert!(r.due_at.is_some(), "and drawn on");
    }

    // The timers (a spinner, the charging battery, a marquee) are not
    // motion: on a page with one nothing steps at the panel's rate,
    // however long it shows, and nothing is said; each wakes the renderer
    // for its own change only (`idle_it_wakes_only_to_show_a_change`).
    #[test]
    fn the_timers_are_not_motion() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let mut r = by_hand(LIVE, fonts);
        r.clock = || Instant::now() + 2 * pace::UNSETTLED;
        let long = "A row whose title is far too long for the narrow screen it is on";
        for (name, extra) in [
            ("a spinner", serde_json::json!({"busy": true})),
            ("the charging battery", serde_json::json!({"status": {"charging": true}})),
            ("a marquee", serde_json::json!({"body": [{"kind": "item", "title": long, "focused": true}]})),
        ] {
            r.handle(long_list(&format!("t/{name}"), 0, extra));
            settle(&mut r);
            for _ in 0..3 {
                assert!(paint::next_tick(&r.state, Instant::now()).is_some(), "{name}: its timer runs");
                assert!(r.due_at.is_none() && !paint::animating(&r.state), "{name}: not motion");
                r.due(Some(Instant::now()));
            }
        }
        assert!(r.logged.is_empty(), "{:?}", r.logged);
    }

    // The pictures held at the product's screen and the 6T's (37-motion.md
    // §2.7), by who holds them: still, a list scrolled, a push half-way
    // and after it, a banner shown and gone, the panel off; and what the
    // first step of a transition pays for a picture of fresh memory.
    #[test]
    fn what_holds_pictures_at_each_size() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let list = long_list;
        for size in [(480, 640, 2.0), (1080, 2340, 4.5)] {
            let mut r = by_hand(size, fonts);
            let screen = (size.0 * size.1 * 4) as usize;
            let mut rows = Vec::new();
            let mut note = |r: &Renderer, what: &str| {
                let pics = r.pictures();
                let all: usize = pics.iter().map(|(_, b)| b).sum();
                let each: Vec<String> = pics.iter().filter(|(_, b)| *b > 0).map(|(w, b)| format!("{w} {:.2}", *b as f64 / screen as f64)).collect();
                rows.push(format!("{}x{}: {what}: {:.2} screens, {:.1} MB ({})", size.0, size.1, all as f64 / screen as f64, all as f64 / 1048576.0, each.join(", ")));
                all
            };
            r.handle(list("t/a", 0, serde_json::json!({})));
            note(&r, "still");
            r.handle(list("t/a", 30, serde_json::json!({})));
            settle(&mut r);
            note(&r, "scrolled");
            r.handle(list("t/b", 0, serde_json::json!({"theme": "retro", "transition": {"kind": "push", "n": 1}})));
            for _ in 0..2 {
                r.step();
            }
            let moving = note(&r, "a push half-way");
            settle(&mut r);
            note(&r, "after the push");
            r.handle(list("t/b", 0, serde_json::json!({"theme": "retro", "banner": ["New message", "Hello"]})));
            settle(&mut r);
            note(&r, "a banner shown");
            r.handle(list("t/b", 0, serde_json::json!({"theme": "retro"})));
            settle(&mut r);
            note(&r, "the banner gone");
            let t0 = Instant::now();
            r.handle(power(false));
            let off_ms = t0.elapsed().as_secs_f64() * 1000.0;
            let off = note(&r, &format!("the panel off (in {off_ms:.2} ms, letting go and trimming)"));
            assert!(off + 3 * screen <= moving, "{}", rows.join("\n"));
            let t0 = Instant::now();
            let fresh = spare_pixmap(&mut Vec::new(), r.layers.screen(), true);
            let fresh_ms = t0.elapsed().as_secs_f64() * 1000.0;
            let mut sp = vec![fresh.take()];
            let t0 = Instant::now();
            let kept = spare_pixmap(&mut sp, r.layers.screen(), true);
            let kept_ms = t0.elapsed().as_secs_f64() * 1000.0;
            assert_eq!(kept.data(), r.layers.screen().data());
            rows.push(format!("{}x{}: a picture of the screen in fresh memory {fresh_ms:.2} ms, in kept memory {kept_ms:.2} ms", size.0, size.1));
            eprintln!("{}", rows.join("\n"));
        }
    }

    const RED: [u8; 3] = [200, 30, 30];
    const GREEN: [u8; 3] = [30, 160, 60];
    const BLUE: [u8; 3] = [40, 60, 200];

    fn rgba(c: [u8; 3]) -> [u8; 4] {
        [c[0], c[1], c[2], 255]
    }

    fn solid(c: [u8; 3]) -> serde_json::Value {
        use base64::Engine as _;
        serde_json::json!({"w": 4, "h": 4, "rgb": base64::engine::general_purpose::STANDARD.encode(c.repeat(16)), "pixelated": true})
    }

    /// A photo viewer's frame showing a photo of colour c, the frame
    /// offering the ones before (green) and after (blue) beside it, the
    /// Shell's drag `done` shown.
    fn photo(c: [u8; 3], title: &str, done: u64) -> serde_json::Value {
        serde_json::json!({"t": "frame", "screen": "g/view", "title": title, "body": [{"kind": "image", "image": solid(c)}],
            "drag": {"side": {"node": 0, "prev": solid(GREEN), "next": solid(BLUE)}, "done": done}})
    }

    /// A list of 100 rows the frame lets a finger scroll.
    fn drag_list() -> serde_json::Value {
        serde_json::json!({"t": "frame", "screen": "a/list", "title": "List", "focus": -1,
            "body": (0..100).map(|i| serde_json::json!({"kind": "item", "title": format!("Row {i}")})).collect::<Vec<_>>(), "drag": {"scroll": true}})
    }

    /// A frame drawn settled, as a snapshot is.
    fn drawn(fonts: &'static canvas::Fonts, v: &serde_json::Value) -> Vec<u8> {
        let mut cv = canvas::Canvas::new(LIVE.0, LIVE.1, LIVE.2, fonts);
        paint::draw(&mut cv, &serde_json::from_value(v.clone()).unwrap(), &mut paint::State::default());
        cv.pm.data().to_vec()
    }

    /// The middle row with colour c on a picture, and its first and last
    /// columns of c there.
    fn spot(pic: &[u8], c: [u8; 4]) -> (usize, usize, usize) {
        let rows: Vec<usize> = (0..LIVE.1 as usize).filter(|&y| row_of(pic, y).contains(&c)).collect();
        let y = rows[rows.len() / 2];
        let r = row_of(pic, y);
        (y, r.iter().position(|p| *p == c).unwrap(), r.iter().rposition(|p| *p == c).unwrap())
    }

    /// A renderer of no panel, as the Shell's selftest runs it.
    fn headless(fonts: &'static canvas::Fonts) -> Renderer {
        let (_tx, rx) = mpsc::channel();
        SENT.with(|s| s.borrow_mut().clear());
        Renderer::new(LIVE, fonts, None, None, gpu::Ask::Cpu, rx, kept)
    }

    // A flip's outer display (feature "outer"): each frame answered with
    // its number, and a snapshot writes what it holds, 1-bit, as
    // <name>.outer.pbm beside the PNG; a renderer with none writes none.
    #[test]
    fn the_outer_display_is_answered_and_snapped() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let dir = std::env::temp_dir().join(format!("paint-outer-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        let mut r = headless(fonts);
        r.snap_dir = dir.to_string_lossy().into_owned();
        r.handle(page("t/a", "light", "", 0));
        r.handle(Event::Line(r#"{"t":"snap","name":"bar"}"#.into()));
        assert!(dir.join("bar.png").exists() && !dir.join("bar.outer.pbm").exists());
        let spec = frame::Outer { display: "test".into(), width: 144, height: 168, drm_driver: "virtio_gpu".into() };
        r.outer = Some(outer::Outer::open(&spec, fonts, None));
        let idle = serde_json::json!({"t": "outer", "n": 7, "mode": "idle", "time": "09:41", "date": "Tue, December 15", "net": "Kario", "signal": 3, "battery": 82, "lines": ["Missed calls: 2"]});
        r.handle(Event::Line(idle.to_string()));
        r.handle(Event::Line(r#"{"t":"snap","name":"flip"}"#.into()));
        let sent: Vec<serde_json::Value> = SENT.with(|s| s.borrow().iter().map(|(_, v)| v.clone()).collect());
        assert!(sent.contains(&serde_json::json!({"t": "outer", "n": 7})), "{sent:?}");
        assert!(sent.iter().any(|m| m["t"] == "snapped" && m["name"] == "flip" && m["err"] == ""), "{sent:?}");
        let head = b"P4\n144 168\n";
        let pbm = std::fs::read(dir.join("flip.outer.pbm")).unwrap();
        assert_eq!((&pbm[..head.len()], pbm.len()), (&head[..], head.len() + 18 * 168));
        let ink = |rows: std::ops::Range<usize>| rows.flat_map(|y| &pbm[head.len() + y * 18..head.len() + (y + 1) * 18]).map(|b| b.count_ones()).sum::<u32>();
        assert!(ink(0..15) > 0 && ink(20..60) > 0, "the status row and the time");
        r.handle(Event::Line(r#"{"t":"outer","n":8,"mode":"off"}"#.into()));
        r.handle(Event::Line(r#"{"t":"snap","name":"open"}"#.into()));
        let off = std::fs::read(dir.join("open.outer.pbm")).unwrap();
        assert!(off.len() == pbm.len() && off[head.len()..].iter().all(|&b| b == 0), "off: white");
        let _ = std::fs::remove_dir_all(&dir);
    }

    // The outer display's Han forms are its frame's language's, whatever
    // the inner display drew last: a renderer gets the outer display's
    // first frame before any of the inner display's. Before, they were the
    // inner frame's last drawn, Simplified before the first: a renderer
    // started in Traditional Chinese drew "no service" in Simplified forms.
    // In the vector fonts (no bitmap font here), as on CI's runners.
    #[test]
    fn the_outer_display_is_drawn_in_its_frames_language() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let drawn = |r: &mut Renderer, lang: &str| {
            let mut f = serde_json::json!({"t": "outer", "n": 1, "mode": "idle", "time": "09:41", "date": "12\u{6708}15\u{65e5}", "net": "\u{7121}\u{670d}\u{52d9}", "battery": 15});
            if !lang.is_empty() {
                f["lang"] = lang.into();
            }
            r.handle(Event::Line(f.to_string()));
            r.outer.as_ref().unwrap().picture()
        };
        let inner = |lang: &str| Event::Line(serde_json::json!({"t": "frame", "screen": "t/a", "title": "t/a", "lang": lang, "body": [{"kind": "item", "title": "One"}]}).to_string());
        let mut r = headless(fonts);
        r.outer = Some(outer::Outer::new((144, 168), std::env::temp_dir().join("paint-no-bitmap-font"), Some(fonts), None));
        let hant = drawn(&mut r, "zh-Hant");
        r.handle(inner("zh-Hans"));
        assert_eq!(drawn(&mut r, "zh-Hant"), hant, "after a frame of the inner display in Simplified Chinese");
        assert_ne!(drawn(&mut r, "zh-Hans"), hant, "U+7121 and U+52D9 in Simplified and Traditional forms");
        r.handle(inner("zh-Hant"));
        assert_eq!(drawn(&mut r, ""), hant, "an old Shell's: the inner display's language");
        canvas::set_han(canvas::Han::default());
    }

    /// A finger the Shell plays on a renderer of no panel: down at the
    /// first point (ms after the start, x, y), moving through the rest, up
    /// where it last was `up` ms after the start; the touches and drags
    /// the renderer told the Shell of.
    fn played(r: &mut Renderer, pts: &[(u64, f32, f32)], up: u64) -> Vec<serde_json::Value> {
        let t0 = perf::mono();
        SENT.with(|s| s.borrow_mut().clear());
        for (i, &(ms, x, y)) in pts.iter().enumerate() {
            r.played_touch(if i == 0 { "down" } else { "move" }, x, y, t0 + Duration::from_millis(ms), Some(ms));
        }
        let &(_, x, y) = pts.last().unwrap();
        r.played_touch("up", x, y, t0 + Duration::from_millis(up), Some(up));
        SENT.with(|s| s.take()).into_iter().map(|(_, m)| m).filter(|m| m["t"] == "touch" || m["t"] == "drag").collect()
    }

    /// Those messages in short: "touch down", "side commit 2 dir 1".
    fn said(msgs: &[serde_json::Value]) -> Vec<String> {
        let s = |v: &serde_json::Value| v.as_str().unwrap_or("").to_string();
        msgs.iter()
            .map(|m| match m["t"].as_str() {
                Some("touch") => format!("touch {}{}", s(&m["phase"]), if m["caught"] == true { " caught" } else { "" }),
                _ => format!("{} {} {}{}", s(&m["kind"]), s(&m["phase"]), m["n"], m.get("dir").map_or(String::new(), |d| format!(" dir {d}"))),
            })
            .collect()
    }

    /// From x0 to x1 on row y in ten reports 20 ms apart.
    fn slow(x0: f32, x1: f32, y: f32) -> Vec<(u64, f32, f32)> {
        (0..=10).map(|k| (k * 20, x0 + (x1 - x0) * k as f32 / 10.0, y)).collect()
    }

    // The Shell's finger on a photo the frame offers the ones beside for:
    // past the slop the renderer takes it (the Shell hears that, not the
    // moves); let go, it goes beside the way the finger went once past
    // half the width or flung that way, and back short of that or flung
    // back, however far.
    #[test]
    fn letting_an_image_go_goes_beside_by_distance_or_speed() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let mut r = headless(fonts);
        r.handle(Event::Line(photo(RED, "Photo", 0).to_string()));
        let y = spot(&drawn(fonts, &photo(RED, "Photo", 0)), rgba(RED)).0 as f32;
        assert_eq!(said(&played(&mut r, &slow(200.0, 140.0, y), 400)), ["touch down", "touch move", "side start 1", "side cancel 1"], "60 px, held still");
        assert_eq!(said(&played(&mut r, &slow(200.0, 60.0, y), 400)), ["touch down", "side start 2", "side commit 2 dir 1"], "140 px, held still");
        assert_eq!(said(&played(&mut r, &slow(40.0, 180.0, y), 400)), ["touch down", "side start 3", "side commit 3 dir -1"], "to the right: the one before");
        let flick: Vec<_> = (0..=4).map(|k| (k * 10, 200.0 - 10.0 * k as f32, y)).collect();
        assert_eq!(said(&played(&mut r, &flick, 42)), ["touch down", "side start 4", "side commit 4 dir 1"], "40 px at 1000 px/s");
        let mut back = slow(230.0, 10.0, y);
        back.extend((1..=3).map(|k| (300 + k * 10, 10.0 + 25.0 * k as f32, y)));
        assert_eq!(said(&played(&mut r, &back, 332)), ["touch down", "side start 5", "side cancel 5"], "145 px, flung back");
    }

    // Without a drag in the frame (a keyboard phone's, a Shell that offers
    // none) every report of a finger is the Shell's, as before; with one,
    // what it does not offer too.
    #[test]
    fn what_the_frame_offers_no_drag_for_is_the_shells() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let mut r = headless(fonts);
        let mut plain = photo(RED, "Photo", 0);
        plain.as_object_mut().unwrap().remove("drag");
        r.handle(Event::Line(plain.to_string()));
        let y = spot(&drawn(fonts, &plain), rgba(RED)).0 as f32;
        let shells: Vec<String> = ["touch down"].into_iter().chain(["touch move"; 10]).chain(["touch up"]).map(String::from).collect();
        assert_eq!(said(&played(&mut r, &slow(200.0, 60.0, y), 400)), shells, "no drag");
        assert_eq!(said(&played(&mut r, &slow(4.0, 140.0, y), 400)), shells, "no drag: from the edge");
        r.handle(Event::Line(photo(RED, "Photo", 0).to_string()));
        let down: Vec<_> = (0..=10).map(|k| (k * 20, 120.0, y - 50.0 + 10.0 * k as f32)).collect();
        assert_eq!(said(&played(&mut r, &down, 400)), shells, "up and down a photo, nothing to scroll");
        assert_eq!(said(&played(&mut r, &slow(4.0, 140.0, y), 400))[..2], ["touch down", "side start 1"], "no Back offered: the photo beside");
    }

    // A page Back shows offered: a finger from the left edge dragging right
    // takes it, a short way goes back, past the Shell's swipe it goes
    // through, flung back it stays; one from further in is the Shell's.
    #[test]
    fn a_page_dragged_from_the_edge_goes_back_past_a_swipe() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let mut r = headless(fonts);
        let page = serde_json::json!({"t": "frame", "screen": "t/b", "title": "B", "body": [{"kind": "item", "title": "One"}],
            "drag": {"back": {"screen": "t/a", "title": "A", "body": [{"kind": "item", "title": "Two"}]}}});
        r.handle(Event::Line(page.to_string()));
        let edge = |to: f32| -> Vec<(u64, f32, f32)> { (0..=5).map(|k| (k * 20, 4.0 + (to - 4.0) * k as f32 / 5.0, 100.0)).collect() };
        assert_eq!(said(&played(&mut r, &edge(40.0), 300)), ["touch down", "touch move", "back start 1", "back commit 1"], "36 px");
        assert_eq!(said(&played(&mut r, &edge(20.0), 300)), ["touch down", "touch move", "touch move", "back start 2", "back cancel 2"], "16 px");
        let mut back = edge(100.0);
        back.extend((1..=3).map(|k| (200 + k * 10, 100.0 - 20.0 * k as f32, 100.0)));
        assert_eq!(said(&played(&mut r, &back, 232)), ["touch down", "back start 3", "back cancel 3"], "flung back");
        let inside: Vec<String> = ["touch down"].into_iter().chain(["touch move"; 10]).chain(["touch up"]).map(String::from).collect();
        assert_eq!(said(&played(&mut r, &slow(60.0, 200.0, 100.0), 400)), inside);
    }

    // From the right edge the same, mirrored: a finger dragging left takes
    // the page, a short way goes back, past the Shell's swipe it goes
    // through, flung back towards the edge it stays; one from further in is
    // the Shell's. The edge is the frame's: with Large text's zoom fewer
    // logical pixels wide.
    #[test]
    fn a_page_dragged_from_the_right_edge_goes_back_past_a_swipe() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let mut r = headless(fonts);
        let mut page = serde_json::json!({"t": "frame", "screen": "t/b", "title": "B", "body": [{"kind": "item", "title": "One"}],
            "drag": {"back": {"screen": "t/a", "title": "A", "body": [{"kind": "item", "title": "Two"}]}}});
        r.handle(Event::Line(page.to_string()));
        let w = LIVE.0 as f32;
        let edge = |to: f32| -> Vec<(u64, f32, f32)> { (0..=5).map(|k| (k * 20, w - 4.0 + (to - w + 4.0) * k as f32 / 5.0, 100.0)).collect() };
        assert_eq!(said(&played(&mut r, &edge(w - 40.0), 300)), ["touch down", "touch move", "back start 1", "back commit 1"], "36 px");
        assert_eq!(said(&played(&mut r, &edge(w - 20.0), 300)), ["touch down", "touch move", "touch move", "back start 2", "back cancel 2"], "16 px");
        let mut back = edge(w - 100.0);
        back.extend((1..=3).map(|k| (200 + k * 10, w - 100.0 + 20.0 * k as f32, 100.0)));
        assert_eq!(said(&played(&mut r, &back, 232)), ["touch down", "back start 3", "back cancel 3"], "flung back");
        let inside: Vec<String> = ["touch down"].into_iter().chain(["touch move"; 10]).chain(["touch up"]).map(String::from).collect();
        assert_eq!(said(&played(&mut r, &slow(w - 60.0, w - 200.0, 100.0), 400)), inside, "from further in");
        page["zoom"] = serde_json::json!(1.2);
        r.handle(Event::Line(page.to_string()));
        let lw = w / 1.2;
        assert_eq!(said(&played(&mut r, &slow(lw - 4.0, lw - 60.0, 100.0), 400)), ["touch down", "touch move", "back start 4", "back commit 4"], "Large text");
    }

    // A list flung by the Shell's finger: the renderer scrolls it, telling
    // the Shell where; with no panel it stops at once where the fling would
    // have, and the body stays there until the Shell's frame shows it so.
    #[test]
    fn a_list_flung_scrolls_on_and_the_shell_hears_where() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let mut r = headless(fonts);
        r.handle(Event::Line(drag_list().to_string()));
        let up: Vec<_> = (0..=4).map(|k| (k * 10, 120.0, 250.0 - 20.0 * k as f32)).collect();
        let msgs = played(&mut r, &up, 42);
        let s = said(&msgs);
        assert_eq!(s[..2], ["touch down", "scroll start 1"]);
        assert!(s[2..s.len() - 1].iter().all(|m| m == "scroll move 1") && s.len() > 3, "{s:?}");
        assert_eq!(s.last().map(String::as_str), Some("scroll end 1"));
        let offsets: Vec<f64> = msgs.iter().filter_map(|m| m["offset"].as_f64()).collect();
        assert!(offsets.windows(2).all(|w| w[1] > w[0]), "{offsets:?}");
        // 80 px dragged, then 2000 px/s for FRICTION_MS on.
        let end = *offsets.last().unwrap();
        assert!((end - 730.0).abs() < 1.0, "it stopped at {end}");
        assert_eq!(r.state.held, Some(end as f32), "the body stays where the Shell is told");
        let mut shell = drag_list();
        shell["scroll"] = serde_json::json!({"offset": end});
        SENT.with(|s| s.borrow_mut().clear());
        r.handle(Event::Line(shell.to_string()));
        assert_eq!(r.state.held, None, "the Shell's frame shows it");
        let layout = SENT.with(|s| s.take()).into_iter().find(|(_, m)| m["t"] == "layout").map(|(_, m)| m).unwrap();
        assert!(layout["layout"]["offset"].as_f64().is_some_and(|o| (o - end).abs() < 0.01), "{layout}");
    }

    // The page under a finger dragging its list is updated with 50 rows
    // put above those that show (a chat's earlier messages), the Shell's
    // frame keeping one of them in place (scroll.anchor): the rows stay
    // where they were under the finger, the drag goes on from there, and
    // the Shell hears where it is on the longer list; let go, it stays
    // there.
    #[test]
    fn a_list_dragged_as_rows_come_above_stays_under_the_finger() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let list = |above: usize| -> serde_json::Value {
            let body: Vec<serde_json::Value> =
                (0..above).map(|i| format!("e{i}")).chain((0..60).map(|i| format!("m{i}"))).map(|id| serde_json::json!({"kind": "item", "id": id, "title": id})).collect();
            serde_json::json!({"t": "frame", "screen": "a/chat", "title": "Chat", "focus": -1, "body": body, "drag": {"scroll": true}})
        };
        let laid = || SENT.with(|s| s.take()).into_iter().rev().find(|(_, m)| m["t"] == "layout").map(|(_, m)| m["layout"].clone());
        let mut r = headless(fonts);
        r.handle(Event::Line(list(0).to_string()));
        let t0 = perf::mono();
        r.played_touch("down", 120.0, 250.0, t0, Some(0));
        for k in 1..=5u64 {
            r.played_touch("move", 120.0, 250.0 - 20.0 * k as f32, t0 + Duration::from_millis(20 * k), Some(20 * k));
        }
        let mut update = list(50);
        update["scroll"] = serde_json::json!({"pos": 0, "frac": -1, "offset": 80, "anchor": {"node": 53, "y": 0}});
        SENT.with(|s| s.borrow_mut().clear());
        r.handle(Event::Line(update.to_string()));
        let l = laid().expect("a layout of the update");
        let above = l["nodes"][50]["y"].as_f64().unwrap() as f32;
        assert!((l["offset"].as_f64().unwrap() as f32 - (100.0 + above)).abs() < 0.01, "laid out at {}, not 100 + the {above} px put above", l["offset"]);
        r.played_touch("move", 120.0, 130.0, t0 + Duration::from_millis(200), Some(200));
        r.played_touch("up", 120.0, 130.0, t0 + Duration::from_millis(1200), Some(1200));
        let end = SENT.with(|s| s.take()).into_iter().map(|(_, m)| m).rfind(|m| m["t"] == "drag" && m["phase"] == "end").expect("the drag's end");
        assert!((end["offset"].as_f64().unwrap() as f32 - (120.0 + above)).abs() < 0.1, "20 px more stopped at {}, not {}", end["offset"], 120.0 + above);
    }

    // A flick the Shell plays with each phase's time in its gesture flings
    // as far whenever the renderer gets to each: its lift taken well after
    // the last move (a busy machine drew a frame between) is not a finger
    // held still, nor are phases taken at once a faster one.
    #[test]
    fn a_played_flick_flings_by_its_own_times() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let flick = |late: Duration| -> f64 {
            let mut r = headless(fonts);
            r.handle(Event::Line(drag_list().to_string()));
            SENT.with(|s| s.borrow_mut().clear());
            let line = |phase: &str, y: f32, ms: u64| Event::Line(serde_json::json!({"t": "touch", "phase": phase, "x": 120.0, "y": y, "ms": ms}).to_string());
            for k in 0..=4u64 {
                r.handle(line(if k == 0 { "down" } else { "move" }, 250.0 - 20.0 * k as f32, k * 10));
            }
            std::thread::sleep(late);
            r.handle(line("up", 170.0, 42));
            let ends: Vec<f64> = SENT.with(|s| s.take()).into_iter().filter(|(_, m)| m["t"] == "drag" && m["phase"] == "end").filter_map(|(_, m)| m["offset"].as_f64()).collect();
            ends.last().copied().unwrap_or(0.0)
        };
        let (at_once, late) = (flick(Duration::ZERO), flick(Duration::from_millis(150)));
        // As a_list_flung_scrolls_on_and_the_shell_hears_where's flick.
        assert!((at_once - 730.0).abs() < 1.0, "played at once it stopped at {at_once}");
        assert!((late - 730.0).abs() < 1.0, "its lift played 150 ms late it stopped at {late}");
    }

    // A finger that comes down while a list grows out of the launcher's
    // tile ends the motion there, the list settled on the panel at once,
    // and drags it on as one at rest: the Shell hears the scroll, not the
    // finger's moves. A page offering no drag goes on moving
    // (input_during_a_transition_goes_to_the_shell_at_once).
    #[test]
    fn a_finger_on_a_page_opening_drags_it_as_settled() {
        timed(a_finger_on_a_page_opening_drags_it_as_settled_once)
    }

    fn a_finger_on_a_page_opening_drags_it_as_settled_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let (list, _) = picture(fonts, Event::Line(drag_list().to_string()));
        let mut opening = drag_list();
        opening["transition"] = serde_json::json!({"kind": "push", "n": 1, "origin": {"node": 0, "tile": 4}});
        let m0 = perf::mono();
        let mut feed = vec![(0, launcher("", 0)), (300, Event::Line(opening.to_string())), finger(m0, 330, 1, touch::Phase::Down, 120.0, 250.0)];
        feed.extend((1..=6u64).map(|k| finger(m0, 330 + 10 * k, 1, touch::Phase::Move, 120.0, 250.0 - 15.0 * k as f32)));
        feed.push(finger(m0, 392, 1, touch::Phase::Up, 120.0, 160.0));
        let run = live(fonts, feed, "", |_| {});
        let (open, down) = (run.took(1).0, run.took(2).0);
        assert!(run.shown.iter().any(|(t, p)| *t > open && *t < down && *p != list), "it was growing when the finger came");
        let next = run.shown.iter().find(|(t, _)| *t > down).map(|(t, p)| (t.saturating_duration_since(down).as_millis() as u64, p));
        assert!(next.is_some_and(|(ms, p)| *p == list && ms <= 2 * PERIOD_MS), "the list settled on the panel at the finger: {:?}", next.map(|n| n.0));
        let msgs: Vec<serde_json::Value> = run.sent.iter().map(|(_, m)| m.clone()).filter(|m| m["t"] == "touch" || m["t"] == "drag").collect();
        let s = said(&msgs);
        assert_eq!(s[..2], ["touch down", "scroll start 1"], "{s:?}");
        assert!(!s.iter().any(|m| m.starts_with("touch move") || m.starts_with("touch up")), "{s:?}");
    }

    fn finger(m0: Duration, ms: u64, dev: u32, phase: touch::Phase, x: f32, y: f32) -> (u64, Event) {
        (ms, Event::Touch(dev, phase, x, y, perf::Stamp { at: m0 + Duration::from_millis(ms), src: perf::Source::Kernel }))
    }

    // PHONE_PAINT_PLAY's finger is the touchscreen's: one flicking a list
    // the frame lets the renderer scroll is the renderer's past the slop,
    // and flung on, so the gate times the phone's gesture; the Shell hears
    // the scroll, not the finger's moves.
    #[test]
    fn a_played_finger_flicks_a_list_as_the_touchscreen_does() {
        timed(a_played_finger_flicks_a_list_as_the_touchscreen_does_once)
    }

    fn a_played_finger_flicks_a_list_as_the_touchscreen_does_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let m0 = perf::mono();
        let played = |ms: u64, phase: touch::Phase, y: f32| (ms, Event::Played(phase, 120.0, y, perf::Stamp { at: m0 + Duration::from_millis(ms), src: perf::Source::Play }));
        let mut feed = vec![(0, Event::Line(drag_list().to_string())), played(300, touch::Phase::Down, 250.0)];
        feed.extend((1..=6u64).map(|k| played(300 + 8 * k, touch::Phase::Move, 250.0 - 20.0 * k as f32)));
        feed.push(played(348, touch::Phase::Up, 130.0));
        let run = live(fonts, feed, "", |_| {});
        let msgs: Vec<serde_json::Value> = run.sent.iter().map(|(_, m)| m.clone()).filter(|m| m["t"] == "touch" || m["t"] == "drag").collect();
        let s = said(&msgs);
        assert_eq!(s[..2], ["touch down", "scroll start 1"], "{s:?}");
        assert!(!s.iter().any(|m| m.starts_with("touch move") || m.starts_with("touch up")), "{s:?}");
        let up = run.fed[8];
        let after = run.shown.iter().filter(|(t, _)| *t > up + Duration::from_millis(2 * PERIOD_MS)).count();
        assert!(after >= 3, "flung on after the finger let go: {after} pictures");
    }

    // On a panel a photo dragged sideways moves with the finger at the
    // panel's pace, the one beside next to it, with no frame from the
    // Shell; let go past half the width it slides on through, the Shell
    // hears so once, and its frame of the photo beside then shows as it
    // is, nothing sliding again.
    #[test]
    fn a_photo_dragged_sideways_follows_the_finger() {
        timed(a_photo_dragged_sideways_follows_the_finger_once)
    }

    fn a_photo_dragged_sideways_follows_the_finger_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let (red, blue) = (rgba(RED), rgba(BLUE));
        let (y, a, b) = spot(&drawn(fonts, &photo(RED, "Photo", 0)), red);
        let fy = y as f32;
        let m0 = perf::mono();
        let mut feed = vec![(0, Event::Line(photo(RED, "Photo", 0).to_string())), finger(m0, 300, 1, touch::Phase::Down, 180.0, fy)];
        feed.extend((1..=10u64).map(|k| finger(m0, 300 + 16 * k, 1, touch::Phase::Move, 180.0 - 12.0 * k as f32, fy)));
        feed.push(finger(m0, 560, 1, touch::Phase::Up, 60.0, fy));
        let mut landed = photo(BLUE, "Photo 2", 1);
        landed["transition"] = serde_json::json!({"kind": "push", "n": 1});
        feed.push((900, Event::Line(landed.to_string())));
        let run = live(fonts, feed, "", |_| {});
        let (moved, up, shell) = (run.took(2).0, run.took(12).0, run.took(13).0);
        let red_end = |p: &[u8]| row_of(p, y).iter().rposition(|c| *c == red);
        let during: Vec<usize> = run.shown.iter().filter(|(t, _)| *t > moved && *t <= up).filter_map(|(_, p)| red_end(p)).collect();
        let at_finger: Vec<usize> = (1..=10).map(|k| b - 12 * k).collect();
        assert!(during.iter().all(|e| at_finger.contains(e)), "each picture where a report put it {at_finger:?}: {during:?}");
        assert!(during.windows(2).all(|w| w[1] <= w[0]), "it went one way: {during:?}");
        assert!(during.iter().collect::<std::collections::BTreeSet<_>>().len() >= 6, "a picture every report or so: {during:?}");
        assert_eq!(during.last(), Some(&(b - 120)), "where the finger rests: {during:?}");
        let first = run.shown.iter().find(|(t, p)| *t > moved && red_end(p) != Some(b)).map(|(t, _)| t.duration_since(moved).as_millis() as u64);
        assert!(first.is_some_and(|ms| ms <= 2 * PERIOD_MS + 3), "the photo moved {first:?} ms after the finger");
        let rest = &run.shown.iter().rfind(|(t, _)| *t <= up).unwrap().1;
        assert_eq!(first_of(rest, y, blue), Some(a + 120), "the next photo beside it");
        let settling: Vec<usize> = run.shown.iter().filter(|(t, _)| *t > up && *t < shell).filter_map(|(_, p)| first_of(p, y, blue)).collect();
        assert!(settling.windows(2).all(|w| w[1] <= w[0]) && settling.len() >= 4, "it slides on: {settling:?}");
        assert_eq!(settling.last(), Some(&a), "it ends with the next photo in place: {settling:?}");
        let msgs: Vec<&serde_json::Value> = run.sent.iter().filter(|(_, m)| m["t"] == "drag" || m["t"] == "touch").map(|(_, m)| m).collect();
        let msgs: Vec<serde_json::Value> = msgs.into_iter().cloned().collect();
        assert_eq!(said(&msgs), ["touch down", "side start 1", "side commit 1 dir 1"]);
        let committed = run.sent.iter().find(|(_, m)| m["phase"] == "commit").map(|(t, _)| *t).unwrap();
        assert!(committed > up && committed < shell, "the Shell heard once it had slid");
        let want = drawn(fonts, &photo(BLUE, "Photo 2", 1));
        let after: Vec<&Vec<u8>> = run.shown.iter().filter(|(t, _)| *t > shell).map(|(_, p)| p).collect();
        assert!(!after.is_empty() && after.iter().all(|p| **p == want), "the Shell's frame as it is, {} pictures", after.len());
    }

    fn first_of(pic: &[u8], y: usize, c: [u8; 4]) -> Option<usize> {
        first(pic, y, &[c])
    }

    // A photo let go and sliding through stops where it is when a finger
    // comes down on it, and goes on with that finger; let go near where it
    // started it goes back: one gesture to the Shell, which never hears of
    // the second finger.
    #[test]
    fn a_finger_catches_a_photo_sliding() {
        timed(a_finger_catches_a_photo_sliding_once)
    }

    fn a_finger_catches_a_photo_sliding_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let red = rgba(RED);
        let pic = drawn(fonts, &photo(RED, "Photo", 0));
        let (y, _, b) = spot(&pic, red);
        let fy = y as f32;
        let m0 = perf::mono();
        let mut feed = vec![(0, Event::Line(photo(RED, "Photo", 0).to_string())), finger(m0, 300, 1, touch::Phase::Down, 180.0, fy)];
        feed.extend((1..=5u64).map(|k| finger(m0, 300 + 16 * k, 1, touch::Phase::Move, 180.0 - 12.0 * k as f32, fy)));
        feed.push(finger(m0, 396, 1, touch::Phase::Up, 120.0, fy));
        feed.push(finger(m0, 456, 1, touch::Phase::Down, 100.0, fy));
        feed.extend((1..=10u64).map(|k| finger(m0, 556 + 16 * k, 1, touch::Phase::Move, 100.0 + 12.0 * k as f32, fy)));
        feed.push(finger(m0, 820, 1, touch::Phase::Up, 220.0, fy));
        let run = live(fonts, feed, "", |_| {});
        let (caught, again) = (run.took(8).0, run.took(9).0);
        let red_end = |p: &[u8]| row_of(p, y).iter().rposition(|c| *c == red).unwrap_or(0);
        // Where the slide was when the loop took the finger: the first
        // picture after (none if it showed there already), then no other
        // until the finger moves.
        let (stop, at) = run.shown.iter().find(|(t, _)| *t > caught && *t <= again).or_else(|| run.shown.iter().rfind(|(t, _)| *t <= caught)).unwrap();
        let at_catch = red_end(at);
        assert!(at_catch < b - 60, "it went on sliding after the finger let go: at {at_catch}, let go at {}", b - 60);
        let held: Vec<usize> = run.shown.iter().filter(|(t, _)| t > stop && *t <= again).map(|(_, p)| red_end(p)).collect();
        assert!(held.iter().all(|e| *e == at_catch), "it stopped where the finger caught it ({at_catch}): {held:?}");
        let dragged: Vec<usize> = run.shown.iter().filter(|(t, _)| *t > again && *t <= run.took(19).0).map(|(_, p)| red_end(p)).collect();
        assert!(dragged.windows(2).all(|w| w[1] >= w[0]) && dragged.last() > Some(&at_catch), "the second finger took it back: {dragged:?}");
        let msgs: Vec<serde_json::Value> = run.sent.iter().filter(|(_, m)| m["t"] == "drag" || m["t"] == "touch").map(|(_, m)| m.clone()).collect();
        assert_eq!(said(&msgs), ["touch down", "side start 1", "side cancel 1"]);
        assert!(run.shown.last().is_some_and(|(_, p)| *p == pic), "it ends where it started");
    }

    // A list let go moving scrolls on, slower each step, the Shell hearing
    // where; a finger coming down stops it there, and the Shell hears that
    // finger (caught: not a tap) and where it stopped. The Shell's frame
    // showing it there takes the body back.
    #[test]
    fn a_list_flung_slows_down_and_a_finger_stops_it() {
        timed(a_list_flung_slows_down_and_a_finger_stops_it_once)
    }

    fn a_list_flung_slows_down_and_a_finger_stops_it_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let m0 = perf::mono();
        let mut feed = vec![(0, Event::Line(drag_list().to_string())), finger(m0, 300, 1, touch::Phase::Down, 120.0, 250.0)];
        feed.extend((1..=6u64).map(|k| finger(m0, 300 + 10 * k, 1, touch::Phase::Move, 120.0, 250.0 - 15.0 * k as f32)));
        feed.push(finger(m0, 362, 1, touch::Phase::Up, 120.0, 160.0));
        feed.push(finger(m0, 480, 1, touch::Phase::Down, 120.0, 200.0));
        feed.push(finger(m0, 540, 1, touch::Phase::Up, 120.0, 200.0));
        let run = live(fonts, feed, "", |_| {});
        let (up, caught) = (run.took(8).0, run.took(9).0);
        // Counted in pictures between when the loop took the two fingers: a
        // crowded machine draws fewer steps in that time, but it steps (a
        // jump to where the glide stops would be one move).
        let flung: Vec<&Vec<u8>> = run.shown.iter().filter(|(t, _)| *t > up && *t <= caught).map(|(_, p)| p).collect();
        let steps = flung.windows(2).filter(|w| w[0] != w[1]).count();
        assert!(steps >= 2, "it scrolled on after the finger let go: {steps} moves in {} pictures", flung.len());
        let msgs: Vec<serde_json::Value> = run.sent.iter().filter(|(_, m)| m["t"] == "drag" || m["t"] == "touch").map(|(_, m)| m.clone()).collect();
        let s = said(&msgs);
        assert_eq!(s[..2], ["touch down", "scroll start 1"]);
        let tail: Vec<&str> = s.iter().map(String::as_str).filter(|m| *m != "scroll move 1").collect();
        assert_eq!(tail, ["touch down", "scroll start 1", "scroll end 1", "touch down caught", "touch up"], "{s:?}");
        let moves: Vec<f64> = msgs.iter().filter(|m| m["phase"] == "move" || m["phase"] == "end").filter_map(|m| m["offset"].as_f64()).collect();
        assert!(moves.windows(2).all(|w| w[1] >= w[0]) && moves.len() >= 3, "{moves:?}");
        // 90 px dragged, then at 1500 px/s: 577 px had it gone on.
        let end = *moves.last().unwrap();
        assert!(end > 150.0 && end < 450.0, "stopped at {end}");
        // Where the glide was when the loop took the finger: the first
        // picture after (none if it showed there already), then no other.
        let (stop, at_catch) = run.shown.iter().find(|(t, _)| *t > caught).or_else(|| run.shown.iter().rfind(|(t, _)| *t <= caught)).unwrap();
        assert!(run.shown.iter().filter(|(t, _)| t > stop).all(|(_, p)| p == at_catch), "it stopped when the finger came down");
        let mut shell = drag_list();
        shell["scroll"] = serde_json::json!({"offset": end});
        assert_eq!(*at_catch, drawn(fonts, &shell), "where the Shell is told it stopped");
    }

    // A finger from the left edge drags the page right, the page Back shows
    // under it (darker, from a third of the way left, as under a pop),
    // every period; let go, it slides on off, and the Shell's frame of the
    // page under it shows as it is: no pop after the drag.
    #[test]
    fn a_page_dragged_from_the_edge_shows_where_back_goes() {
        timed(a_page_dragged_from_the_edge_shows_where_back_goes_once)
    }

    fn a_page_dragged_from_the_edge_shows_where_back_goes_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let (red, green) = (rgba(RED), rgba(GREEN));
        let back = serde_json::json!({"screen": "t/a", "title": "A", "body": [{"kind": "image", "image": solid(GREEN)}]});
        let page = serde_json::json!({"t": "frame", "screen": "t/b", "title": "B", "body": [{"kind": "image", "image": solid(RED)}], "drag": {"back": back}});
        let (y, a, _) = spot(&drawn(fonts, &page), red);
        let fy = y as f32;
        let m0 = perf::mono();
        let mut feed = vec![(0, Event::Line(page.to_string())), finger(m0, 300, 1, touch::Phase::Down, 4.0, fy)];
        feed.extend((1..=8u64).map(|k| finger(m0, 300 + 16 * k, 1, touch::Phase::Move, 4.0 + 12.0 * k as f32, fy)));
        feed.push(finger(m0, 530, 1, touch::Phase::Up, 100.0, fy));
        let mut gone = serde_json::json!({"t": "frame", "screen": "t/a", "title": "A", "body": [{"kind": "image", "image": solid(GREEN)}], "drag": {"done": 1}});
        gone["transition"] = serde_json::json!({"kind": "pop", "n": 1});
        feed.push((900, Event::Line(gone.to_string())));
        let run = live(fonts, feed, "", |_| {});
        let (up, shell) = (run.fed[10], run.fed[11]);
        let rest = &run.shown.iter().rfind(|(t, _)| *t <= up).unwrap().1;
        assert_eq!(first_of(rest, y, red), Some(a + 96), "the page where the finger is");
        let under = row_of(rest, y);
        assert!(under[..96].iter().all(|c| *c == dim(green)), "the page under it, darker: {:?}", &under[..96]);
        let slid: Vec<usize> = run.shown.iter().filter(|(t, _)| *t > up && *t < shell).filter_map(|(_, p)| first_of(p, y, red)).collect();
        assert!(slid.windows(2).all(|w| w[1] >= w[0]) && slid.len() >= 3, "it slides on off: {slid:?}");
        let msgs: Vec<serde_json::Value> = run.sent.iter().filter(|(_, m)| m["t"] == "drag" || m["t"] == "touch").map(|(_, m)| m.clone()).collect();
        assert_eq!(said(&msgs), ["touch down", "back start 1", "back commit 1"]);
        // Its last step is that page already: the panel may show nothing new.
        let want = drawn(fonts, &gone);
        assert!(run.shown.iter().filter(|(t, _)| *t > shell).all(|(_, p)| *p == want), "the Shell's frame as it is, no pop");
        assert!(run.shown.last().is_some_and(|(_, p)| *p == want), "it ends on the page Back went to");
    }

    // From the right edge the same, mirrored: the page goes left with the
    // finger, the page Back shows under it coming in from a third of the
    // way right, darker; let go, it slides on off to the left, and the
    // Shell's frame of the page under it shows as it is.
    #[test]
    fn a_page_dragged_from_the_right_edge_shows_where_back_goes() {
        timed(a_page_dragged_from_the_right_edge_shows_where_back_goes_once)
    }

    fn a_page_dragged_from_the_right_edge_shows_where_back_goes_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let (red, green) = (rgba(RED), rgba(GREEN));
        let back = serde_json::json!({"screen": "t/a", "title": "A", "body": [{"kind": "image", "image": solid(GREEN)}]});
        let page = serde_json::json!({"t": "frame", "screen": "t/b", "title": "B", "body": [{"kind": "image", "image": solid(RED)}], "drag": {"back": back}});
        let (y, a, b) = spot(&drawn(fonts, &page), red);
        let (fy, w) = (y as f32, LIVE.0 as usize);
        let x0 = w as f32 - 4.0;
        let m0 = perf::mono();
        let mut feed = vec![(0, Event::Line(page.to_string())), finger(m0, 300, 1, touch::Phase::Down, x0, fy)];
        feed.extend((1..=8u64).map(|k| finger(m0, 300 + 16 * k, 1, touch::Phase::Move, x0 - 12.0 * k as f32, fy)));
        feed.push(finger(m0, 530, 1, touch::Phase::Up, x0 - 96.0, fy));
        let mut gone = serde_json::json!({"t": "frame", "screen": "t/a", "title": "A", "body": [{"kind": "image", "image": solid(GREEN)}], "drag": {"done": 1}});
        gone["transition"] = serde_json::json!({"kind": "pop", "n": 1});
        feed.push((900, Event::Line(gone.to_string())));
        let run = live(fonts, feed, "", |_| {});
        let (up, shell) = (run.fed[10], run.fed[11]);
        let red_end = |p: &[u8]| row_of(p, y).iter().rposition(|c| *c == red);
        let rest = &run.shown.iter().rfind(|(t, _)| *t <= up).unwrap().1;
        assert_eq!((first_of(rest, y, red), red_end(rest)), (Some(a.saturating_sub(96)), Some(b - 96)), "the page where the finger is");
        let under = row_of(rest, y);
        assert!(under[w - 96..].iter().all(|c| *c == dim(green)), "the page under it, darker: {:?}", &under[w - 96..]);
        assert_eq!(under.iter().position(|c| *c == dim(green)), Some(w - 96), "under it from the page's right edge on");
        let slid: Vec<usize> = run.shown.iter().filter(|(t, _)| *t > up && *t < shell).filter_map(|(_, p)| red_end(p)).collect();
        assert!(slid.windows(2).all(|w| w[1] <= w[0]) && slid.len() >= 3, "it slides on off to the left: {slid:?}");
        let msgs: Vec<serde_json::Value> = run.sent.iter().filter(|(_, m)| m["t"] == "drag" || m["t"] == "touch").map(|(_, m)| m.clone()).collect();
        assert_eq!(said(&msgs), ["touch down", "back start 1", "back commit 1"]);
        let want = drawn(fonts, &gone);
        assert!(run.shown.iter().filter(|(t, _)| *t > shell).all(|(_, p)| *p == want), "the Shell's frame as it is, no pop");
        assert!(run.shown.last().is_some_and(|(_, p)| *p == want), "it ends on the page Back went to");
    }

    // A page at rest dragged from the edge: the panel shows that page and
    // each step differs from it only in the rows that move, so no step
    // compares whole pictures (at the 6T's size each costs milliseconds).
    #[test]
    fn a_page_at_rest_dragged_from_the_edge_compares_no_whole_picture() {
        timed(a_page_at_rest_dragged_from_the_edge_compares_no_whole_picture_once)
    }

    fn a_page_at_rest_dragged_from_the_edge_compares_no_whole_picture_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let back = serde_json::json!({"screen": "t/a", "title": "A", "body": [{"kind": "image", "image": solid(GREEN)}]});
        let page = serde_json::json!({"t": "frame", "screen": "t/b", "title": "B", "body": [{"kind": "image", "image": solid(RED)}], "drag": {"back": back}});
        let fy = spot(&drawn(fonts, &page), rgba(RED)).0 as f32;
        let m0 = perf::mono();
        let mut feed = vec![(0, Event::Line(page.to_string())), finger(m0, 300, 1, touch::Phase::Down, 4.0, fy)];
        feed.extend((1..=8u64).map(|k| finger(m0, 300 + 16 * k, 1, touch::Phase::Move, 4.0 + 12.0 * k as f32, fy)));
        feed.push(finger(m0, 530, 1, touch::Phase::Up, 100.0, fy));
        let run = live(fonts, feed, "", |_| {});
        let (down, up) = (run.fed[1], run.fed[10]);
        let steps = run.shown.iter().filter(|(t, _)| *t > down && *t < up).count();
        assert!(steps >= 4, "the page stepped: {steps}");
        let whole = run.compared.iter().filter(|t| **t > down && **t < up).count();
        assert_eq!(whole, 0, "{whole} compared whole in {steps} steps");
    }

    /// The drags and touches the Shell heard in a run, and when the panel
    /// went off (the power answered).
    fn heard_till_dark(run: &Seen) -> (Vec<String>, Instant) {
        let msgs: Vec<serde_json::Value> = run.sent.iter().filter(|(_, m)| m["t"] == "drag" || m["t"] == "touch").map(|(_, m)| m.clone()).collect();
        let (answered, _) = run.sent.iter().find(|(_, m)| m["t"] == "power").expect("the power answered");
        (said(&msgs), *answered)
    }

    // The panel off while a finger drags a photo, or while one let go
    // slides on: the drag goes back to the Shell (cancel, never a commit)
    // and nothing wakes the renderer but a message, not the finger moving
    // on, lifting or coming down again, nor the slide; nothing reaches the
    // panel.
    #[test]
    fn a_drag_when_the_panel_goes_off_wakes_nothing() {
        timed(a_drag_when_the_panel_goes_off_wakes_nothing_once)
    }

    fn a_drag_when_the_panel_goes_off_wakes_nothing_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fy = spot(&drawn(fonts, &photo(RED, "Photo", 0)), rgba(RED)).0 as f32;
        let m0 = perf::mono();
        let off = || Event::Line(r#"{"t":"power","on":false}"#.into());
        let mut held = vec![(0, Event::Line(photo(RED, "Photo", 0).to_string())), finger(m0, 300, 1, touch::Phase::Down, 180.0, fy)];
        held.extend((1..=5u64).map(|k| finger(m0, 300 + 16 * k, 1, touch::Phase::Move, 180.0 - 12.0 * k as f32, fy)));
        held.push((420, off()));
        held.extend((1..=5u64).map(|k| finger(m0, 420 + 16 * k, 1, touch::Phase::Move, 120.0 - 12.0 * k as f32, fy)));
        held.push(finger(m0, 520, 1, touch::Phase::Up, 60.0, fy));
        held.push(finger(m0, 600, 1, touch::Phase::Down, 180.0, fy));
        held.extend((1..=5u64).map(|k| finger(m0, 600 + 16 * k, 1, touch::Phase::Move, 180.0 - 20.0 * k as f32, fy)));
        held.push(finger(m0, 700, 1, touch::Phase::Up, 80.0, fy));
        let run = live_on(kms::Display::flipping(LIVE.0, LIVE.1).unwrap(), fonts, held, "", |_| {});
        let (heard, answered) = heard_till_dark(&run);
        assert_eq!(heard, ["touch down", "side start 1", "side cancel 1"], "held when the panel went off");
        let woke: Vec<u128> = run.woke.iter().filter(|t| **t > answered).map(|t| t.duration_since(answered).as_millis()).collect();
        assert!(woke.is_empty(), "the panel off mid-drag, it woke {} times (ms after the power was answered): {woke:?}", woke.len());
        assert!(run.shown.iter().all(|(t, _)| *t <= answered), "a picture went to the dark panel");
        assert!(run.shown.iter().any(|(t, _)| *t > run.fed[2] && *t < answered), "the photo followed the finger before");

        let mut flung = vec![(0, Event::Line(photo(RED, "Photo", 0).to_string())), finger(m0, 300, 1, touch::Phase::Down, 180.0, fy)];
        flung.extend((1..=3u64).map(|k| finger(m0, 300 + 16 * k, 1, touch::Phase::Move, 180.0 - 12.0 * k as f32, fy)));
        flung.push(finger(m0, 350, 1, touch::Phase::Up, 144.0, fy));
        flung.push((362, off()));
        let run = live_on(kms::Display::flipping(LIVE.0, LIVE.1).unwrap(), fonts, flung, "", |_| {});
        let (heard, answered) = heard_till_dark(&run);
        assert_eq!(heard, ["touch down", "side start 1", "side cancel 1"], "flung through, sliding when the panel went off");
        let woke: Vec<u128> = run.woke.iter().filter(|t| **t > answered).map(|t| t.duration_since(answered).as_millis()).collect();
        assert!(woke.is_empty(), "the panel off mid-slide, it woke {} times (ms after the power was answered): {woke:?}", woke.len());
        assert!(run.shown.iter().all(|(t, _)| *t <= answered), "a picture went to the dark panel");
    }

    // The panel lit again with no frame of the Shell's while it was off
    // (the screen woken before anything on it changed, so the Shell sends
    // none) shows the frame it showed and takes a finger at once: a tap is
    // the Shell's, a drag up the list scrolls it on the panel; with
    // reduced motion (the battery saver's) as with standard.
    #[test]
    fn a_panel_lit_again_with_no_new_frame_takes_a_finger() {
        timed(a_panel_lit_again_with_no_new_frame_takes_a_finger_once)
    }

    fn a_panel_lit_again_with_no_new_frame_takes_a_finger_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        for motion in ["", "reduced"] {
            let mut list = drag_list();
            list["motion"] = motion.into();
            let m0 = perf::mono();
            let mut feed = vec![(0, Event::Line(list.to_string())), (300, power(false)), (500, power(true))];
            feed.extend([finger(m0, 800, 1, touch::Phase::Down, 120.0, 150.0), finger(m0, 860, 1, touch::Phase::Up, 120.0, 150.0)]);
            feed.push(finger(m0, 1000, 1, touch::Phase::Down, 120.0, 250.0));
            feed.extend((1..=6u64).map(|k| finger(m0, 1000 + 16 * k, 1, touch::Phase::Move, 120.0, 250.0 - 20.0 * k as f32)));
            feed.push(finger(m0, 1250, 1, touch::Phase::Up, 120.0, 130.0));
            let run = live_on(kms::Display::flipping(LIVE.0, LIVE.1).unwrap(), fonts, feed, "", |_| {});
            let lit = run.sent.iter().filter(|(_, m)| m["t"] == "power").map(|(t, m)| (*t, m["on"].clone())).collect::<Vec<_>>();
            assert_eq!(lit.iter().map(|(_, on)| on.clone()).collect::<Vec<_>>(), [false, true], "motion {motion:?}: the power answered");
            let since = lit[1].0;
            let msgs: Vec<serde_json::Value> = run.sent.iter().filter(|(t, m)| *t > since && (m["t"] == "touch" || m["t"] == "drag")).map(|(_, m)| m.clone()).collect();
            let s = said(&msgs);
            assert!(s.len() > 4 && s[..4] == ["touch down", "touch up", "touch down", "scroll start 1"], "motion {motion:?}: lit again, the Shell heard {s:?}");
            assert_eq!(s.last().map(String::as_str), Some("scroll end 1"), "motion {motion:?}: {s:?}");
            let drag = run.fed[5];
            assert!(run.shown.iter().any(|(t, _)| *t > drag), "motion {motion:?}: the list did not move on the panel");
        }
    }

    // The stats file (`phone-shell --dump` asks for it) says what a finger
    // meets: the panel lit with the frame on it and a finger taken, whose
    // it is and what it drags, the body held where the Shell's frame does
    // not show yet; the panel off, none taken; under the magnifier, none
    // taken either, and the renderer deaf until one is.
    #[test]
    fn the_stats_say_what_a_finger_meets() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let mut r = by_hand(LIVE, fonts);
        r.handle(Event::Line(drag_list().to_string()));
        settle(&mut r);
        let touch = |r: &Renderer| r.summary(&serde_json::Value::Null)["touch"].clone();
        let none = serde_json::json!({"finger": "none", "pull": null, "scroll": null, "lit": true, "shown": true, "takes": true, "deaf": false});
        assert_eq!(touch(&r), none, "lit, at rest");
        let m0 = perf::mono();
        r.handle(finger(m0, 0, 1, touch::Phase::Down, 120.0, 250.0).1);
        for k in 1..=4u64 {
            r.handle(finger(m0, 16 * k, 1, touch::Phase::Move, 120.0, 250.0 - 15.0 * k as f32).1);
        }
        let t = touch(&r);
        assert_eq!((t["finger"].as_str(), t["scroll"]["ended"].as_bool()), (Some("the renderer's: scroll"), Some(false)), "dragging: {t}");
        r.handle(finger(m0, 300, 1, touch::Phase::Up, 120.0, 190.0).1);
        settle(&mut r);
        let t = touch(&r);
        assert_eq!((t["finger"].as_str(), t["scroll"]["ended"].as_bool()), (Some("none"), Some(true)), "let go: {t}");
        r.handle(power(false));
        let t = touch(&r);
        assert_eq!((t["lit"].as_bool(), t["takes"].as_bool(), t["scroll"].is_null()), (Some(false), Some(false), true), "off: {t}");
        r.handle(power(true));
        assert_eq!(touch(&r), none, "on again");
        let mut zoomed = drag_list();
        zoomed["magnify"] = 2.into();
        r.handle(Event::Line(zoomed.to_string()));
        r.handle(finger(m0, 600, 1, touch::Phase::Down, 120.0, 250.0).1);
        r.handle(finger(m0, 660, 1, touch::Phase::Up, 120.0, 250.0).1);
        let t = touch(&r);
        assert_eq!((t["takes"].as_bool(), t["deaf"].as_bool()), (Some(false), Some(true)), "magnified: {t}");
        r.handle(Event::Line(drag_list().to_string()));
        r.handle(finger(m0, 900, 1, touch::Phase::Down, 120.0, 250.0).1);
        assert_eq!(touch(&r)["deaf"].as_bool(), Some(false), "a finger taken again");
    }

    // At PHONE_PAINT_PLAY's end a renderer whose Shell reads its GPU's
    // time (hello's gpu_time; it cannot itself in its sandbox) asks for it
    // and writes its numbers when the answer comes, with gpu_time, the
    // sequence done only then (what the perf step waits for); unanswered,
    // without it once due (STATS_WAIT). With an older Shell it writes them
    // at once, as before.
    #[test]
    fn the_numbers_at_the_plays_end_wait_for_the_shells_gpu_time() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let dir = std::env::temp_dir().join(format!("paint-gputime-{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();
        let path = dir.join("paint-stats.json");
        let read = || std::fs::read_to_string(&path).ok().and_then(|t| serde_json::from_str::<serde_json::Value>(&t).ok()).unwrap_or_default();
        let done = serde_json::json!({"state": "done", "line": 3, "error": ""});
        let playing = |shell_gpu: bool| {
            let mut r = headless(fonts);
            (r.stats_out, r.shell_gpu) = (perf::Out::open(path.to_str()), shell_gpu);
            assert!(r.handle(Event::PlayEnd(done.clone())));
            let sent: Vec<serde_json::Value> = SENT.with(|s| s.take()).into_iter().map(|(_, m)| m).collect();
            (r, sent)
        };
        let (mut r, sent) = playing(true);
        assert_eq!(sent, [serde_json::json!({"t": "stats"})]);
        assert!(read().is_null(), "written before the Shell answered: {}", read());
        let answer = serde_json::json!({"t": "stats", "gpu": {"drivers": ["msm"], "clients": 1, "engines": {"gpu": 1_500_000_000u64}, "cycles": {"gpu": 600_000_000u64}}});
        assert!(r.handle(Event::Line(answer.to_string())));
        let s = read();
        assert_eq!((s["play"]["state"].as_str(), s["gpu_time"]["engines"]["gpu"].as_f64(), s["gpu_time"]["cycles"]["gpu"].as_u64()), (Some("done"), Some(1.5), Some(600_000_000)), "{s}");
        assert!(r.stats_due.is_none());

        let (mut r, _) = playing(true);
        assert!(read().is_null());
        r.stats_due = Some(Instant::now());
        assert!(r.next().is_none(), "the Shell is gone");
        let s = read();
        assert_eq!((s["play"]["state"].as_str(), s.get("gpu_time")), (Some("done"), None), "unanswered: {s}");

        let (_, sent) = playing(false);
        let s = read();
        std::fs::remove_dir_all(&dir).unwrap();
        assert_eq!((s["play"]["state"].as_str(), sent.len()), (Some("done"), 0), "an older Shell: {s}");
    }

    /// A finger from `from` to `to`, coming down `ms` after the start and
    /// moving in n reports `every` ms apart; it rests `rest` ms before it
    /// lifts (0: flicked).
    fn swipe(m0: Duration, ms: u64, from: (f32, f32), to: (f32, f32), n: u64, every: u64, rest: u64) -> Vec<(u64, Event)> {
        let at = |k: u64| (from.0 + (to.0 - from.0) * k as f32 / n as f32, from.1 + (to.1 - from.1) * k as f32 / n as f32);
        let mut f = vec![finger(m0, ms, 1, touch::Phase::Down, from.0, from.1)];
        f.extend((1..=n).map(|k| finger(m0, ms + every * k, 1, touch::Phase::Move, at(k).0, at(k).1)));
        f.push(finger(m0, ms + every * n + rest.max(2), 1, touch::Phase::Up, to.0, to.1));
        f
    }

    // A watchdog over a session of every kind of swipe, with the battery
    // saver's reduced motion and with standard: taps, slow drags and
    // flicks of a list, a finger catching it flung, frames of the Shell's
    // in the middle of a drag and one that never shows where the renderer
    // stopped it, sideways swipes on a photo, swipes in from either edge
    // (one gone through whose frame never comes), the panel going off in
    // the middle of a drag and on again with no new frame. Each finger
    // coming down on the lit panel reaches the Shell within 2 s, and each
    // new page reaches the panel within 2 s.
    #[test]
    fn no_swipe_is_left_unanswered() {
        timed(no_swipe_is_left_unanswered_once)
    }

    fn no_swipe_is_left_unanswered_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fy = spot(&drawn(fonts, &photo(RED, "Photo", 0)), rgba(RED)).0 as f32;
        let w = LIVE.0 as f32;
        for motion in ["reduced", ""] {
            let with = |mut v: serde_json::Value| {
                v["motion"] = motion.into();
                Event::Line(v.to_string())
            };
            let mut shown_at = drag_list();
            shown_at["scroll"] = serde_json::json!({"offset": 0.0});
            let mut view2 = photo(BLUE, "Photo 2", 0);
            view2["screen"] = "g/view2".into();
            let back = serde_json::json!({"t": "frame", "screen": "t/b", "title": "B", "body": [{"kind": "item", "title": "One"}],
                "drag": {"back": {"screen": "t/a", "title": "A", "body": [{"kind": "item", "title": "Two"}]}}});
            let under = serde_json::json!({"t": "frame", "screen": "t/a", "title": "A", "body": [{"kind": "item", "title": "Two"}]});
            let m0 = perf::mono();
            let mut feed = vec![(0, with(drag_list()))];
            feed.extend(swipe(m0, 300, (120.0, 150.0), (120.0, 150.0), 0, 0, 60));
            feed.extend(swipe(m0, 600, (120.0, 250.0), (120.0, 150.0), 10, 20, 150));
            feed.extend(swipe(m0, 1200, (120.0, 250.0), (120.0, 130.0), 6, 16, 0));
            feed.extend(swipe(m0, 1350, (120.0, 200.0), (120.0, 200.0), 0, 0, 40));
            feed.push((1600, with(shown_at)));
            feed.extend(swipe(m0, 1800, (100.0, 180.0), (100.0, 180.0), 0, 0, 50));
            let mut cut = swipe(m0, 2000, (120.0, 120.0), (120.0, 260.0), 12, 20, 30);
            cut.insert(6, (2100, power(false)));
            feed.extend(cut);
            feed.push((2600, power(true)));
            feed.extend(swipe(m0, 2900, (120.0, 150.0), (120.0, 150.0), 0, 0, 60));
            let mut followed = swipe(m0, 3100, (120.0, 250.0), (120.0, 170.0), 8, 16, 120);
            let mut mid = drag_list();
            mid["scroll"] = serde_json::json!({"offset": 40.0});
            followed.insert(5, (3170, with(mid)));
            feed.extend(followed);
            feed.push((3600, with(photo(RED, "Photo", 0))));
            feed.extend(swipe(m0, 3900, (200.0, fy), (60.0, fy), 10, 20, 100));
            feed.push((4500, with(view2)));
            feed.extend(swipe(m0, 4800, (60.0, fy), (200.0, fy), 5, 16, 0));
            feed.push((5300, with(back.clone())));
            feed.extend(swipe(m0, 5600, (4.0, 100.0), (100.0, 100.0), 6, 16, 0));
            feed.push((6000, with(under.clone())));
            feed.extend(swipe(m0, 6300, (120.0, 150.0), (120.0, 150.0), 0, 0, 60));
            feed.push((6600, with(back.clone())));
            feed.extend(swipe(m0, 6900, (w - 4.0, 100.0), (w - 100.0, 100.0), 6, 16, 0));
            feed.extend(swipe(m0, 8200, (120.0, 150.0), (120.0, 150.0), 0, 0, 60));
            feed.push((8500, with(under.clone())));
            feed.extend([(8800, power(false)), (9000, power(true))]);
            feed.extend(swipe(m0, 9300, (120.0, 150.0), (120.0, 150.0), 0, 0, 60));
            feed.extend(swipe(m0, 9600, (4.0, 100.0), (120.0, 100.0), 6, 16, 0));
            let pages: Vec<usize> = feed.iter().enumerate().filter(|(_, (_, e))| matches!(e, Event::Line(l) if l.contains("\"frame\"") && !l.contains("\"offset\""))).map(|(i, _)| i).collect();
            let downs: Vec<usize> = feed.iter().enumerate().filter(|(_, (_, e))| matches!(e, Event::Touch(_, touch::Phase::Down, ..))).map(|(i, _)| i).collect();
            let run = live_on(kms::Display::flipping(LIVE.0, LIVE.1).unwrap(), fonts, feed, "", |_| {});
            let heard: Vec<Instant> = run.sent.iter().filter(|(_, m)| m["t"] == "touch" && m["phase"] == "down").map(|(t, _)| *t).collect();
            let watch = Duration::from_secs(2);
            for (k, &i) in downs.iter().enumerate() {
                let fed = run.fed[i];
                let answer = heard.iter().find(|t| **t >= fed && **t <= fed + watch);
                assert!(answer.is_some(), "motion {motion:?}: finger {k} (fed {} ms in) reached the Shell in no 2 s: {:?}", fed.duration_since(run.fed[0]).as_millis(),
                    said(&run.sent.iter().filter(|(t, _)| *t >= fed).map(|(_, m)| m.clone()).filter(|m| m["t"] == "touch" || m["t"] == "drag").collect::<Vec<_>>()));
            }
            assert_eq!(heard.len(), downs.len(), "motion {motion:?}: each finger down once");
            for &i in &pages {
                let fed = run.fed[i];
                assert!(run.shown.iter().any(|(t, _)| *t >= fed && *t <= fed + watch), "motion {motion:?}: the page fed {} ms in reached the panel in no 2 s", fed.duration_since(run.fed[0]).as_millis());
            }
        }
    }

    // On the GPU path (the 6T's) too, the panel lit again with no new
    // frame puts that frame on the panel again (in place of a push's step
    // the panel going off cut short, with standard motion) and takes a
    // finger at once, with reduced motion and standard.
    #[test]
    fn a_panel_lit_again_with_no_new_frame_takes_a_finger_on_the_gpu() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        for motion in ["reduced", ""] {
            let d = kms::Display::paced(LIVE.0, LIVE.1).unwrap();
            let g = match gpu::Gpu::simulated(&d, LIVE.0, LIVE.1, true) {
                Ok(g) => g,
                Err(e) => return eprintln!("no GPU ({e}): skipped"),
            };
            let (_tx, rx) = mpsc::channel::<Event>();
            SENT.with(|s| s.borrow_mut().clear());
            let mut r = Renderer::new(LIVE, fonts, Some(d), Some(g), gpu::Ask::Compose, rx, kept);
            let mut list = drag_list();
            list["motion"] = motion.into();
            r.handle(Event::Line(list.to_string()));
            settle(&mut r);
            if motion.is_empty() {
                list["screen"] = "a/more".into();
                list["transition"] = serde_json::json!({"kind": "push", "n": 1});
                r.handle(Event::Line(list.to_string()));
                assert!(r.run.is_some(), "the push runs");
            }
            let presents = r.gpu.as_ref().map_or(0, |g| g.drew.presents);
            r.handle(power(false));
            r.handle(power(true));
            let g = r.gpu.as_ref().unwrap_or_else(|| panic!("motion {motion:?}: still on the GPU"));
            assert!(g.drew.presents > presents, "motion {motion:?}: lit again, the frame was not put on the panel");
            SENT.with(|s| s.borrow_mut().clear());
            let m0 = perf::mono();
            for (_, ev) in swipe(m0, 0, (120.0, 150.0), (120.0, 150.0), 0, 0, 60).into_iter().chain(swipe(m0, 200, (120.0, 250.0), (120.0, 170.0), 8, 16, 120)) {
                r.handle(ev);
                settle(&mut r);
            }
            let s = said(&SENT.with(|s| s.take()).into_iter().map(|(_, m)| m).filter(|m| m["t"] == "touch" || m["t"] == "drag").collect::<Vec<_>>());
            assert!(s.len() > 4 && s[..4] == ["touch down", "touch up", "touch down", "scroll start 1"], "motion {motion:?}: lit again, the Shell heard {s:?}");
            assert_eq!(s.last().map(String::as_str), Some("scroll end 1"), "motion {motion:?}: {s:?}");
        }
    }

    // A drag on the CPU path draws the page under it, the same dimmed and
    // its steps in the memory a transition left (`Renderer::spare`),
    // whatever was in it, and gives it back when it ends: the transition
    // after it draws in the same memory again.
    #[test]
    fn a_drag_draws_in_the_memory_a_transition_left() {
        timed(a_drag_draws_in_the_memory_a_transition_left_once)
    }

    fn a_drag_draws_in_the_memory_a_transition_left_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let back = serde_json::json!({"screen": "t/a", "title": "A", "body": [{"kind": "image", "image": solid(GREEN)}]});
        let over = serde_json::json!({"t": "frame", "screen": "t/b", "title": "B", "body": [{"kind": "image", "image": solid(RED)}], "drag": {"back": back}});
        let fy = spot(&drawn(fonts, &over), rgba(RED)).0 as f32;
        let m0 = perf::mono();
        let mut feed = vec![(0, Event::Line(over.to_string())), finger(m0, 300, 1, touch::Phase::Down, 4.0, fy)];
        feed.extend((1..=8u64).map(|k| finger(m0, 300 + 16 * k, 1, touch::Phase::Move, 4.0 + 12.0 * k as f32, fy)));
        feed.push(finger(m0, 530, 1, touch::Phase::Up, 100.0, fy));
        let gone = serde_json::json!({"t": "frame", "screen": "t/a", "title": "A", "body": [{"kind": "image", "image": solid(GREEN)}], "drag": {"done": 1}, "transition": {"kind": "pop", "n": 1}});
        feed.push((900, Event::Line(gone.to_string())));
        feed.push((1200, page("t/c", "light", "push", 2)));
        let run = live(fonts, feed, "", |r| {
            r.spare = (0..SPARE).map(|_| LEFT.repeat((LIVE.0 * LIVE.1) as usize)).collect();
            LEFT_AT.with(|a| *a.borrow_mut() = r.spare.iter().map(|b| b.as_ptr() as usize).collect());
        });
        let msgs: Vec<serde_json::Value> = run.sent.iter().filter(|(_, m)| m["t"] == "drag" || m["t"] == "touch").map(|(_, m)| m.clone()).collect();
        assert_eq!(said(&msgs), ["touch down", "back start 1", "back commit 1"]);
        let left = |b: &[u8]| b.as_chunks::<4>().0.iter().filter(|p| **p == LEFT).count();
        let (up, push) = (run.fed[10], run.fed[12]);
        assert!(run.shown.iter().filter(|(t, _)| *t < up).count() > 4, "the page followed the finger: {} pictures", run.shown.len());
        assert!(run.shown.iter().filter(|(t, _)| *t > push).count() > 4, "the push stepped");
        assert!(run.shown.iter().all(|(_, p)| left(p) == 0), "nothing of what was in the memory shows");
        let mut at: Vec<usize> = run.spare.iter().map(|b| b.as_ptr() as usize).collect();
        let mut want = LEFT_AT.with(|a| a.borrow().clone());
        at.sort();
        want.sort();
        assert_eq!(at, want, "the same memory, given back by the drag and then by the push");
        assert!(run.spare.iter().all(|b| left(b) == 0), "each held a picture");
    }

    // A step of a page dragged, or settling, allocates next to nothing: the
    // picture it composes is in spare memory, and the photo beside is
    // drawn (in spare memory too) as the finger goes that way, not in a
    // step. A drag after one takes the memory the first gave back.
    #[test]
    fn a_drag_step_allocates_no_picture() {
        timed(a_drag_step_allocates_no_picture_once)
    }

    fn a_drag_step_allocates_no_picture_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let (_tx, rx) = mpsc::channel();
        SENT.with(|s| s.borrow_mut().clear());
        let mut r = Renderer::new(LIVE, fonts, kms::Display::paced(LIVE.0, LIVE.1), None, gpu::Ask::Cpu, rx, kept);
        r.handle(Event::Line(photo(RED, "Photo", 0).to_string()));
        let fy = spot(&drawn(fonts, &photo(RED, "Photo", 0)), rgba(RED)).0 as f32;
        let picture = (LIVE.0 * LIVE.1 * 4) as u64;
        let m0 = perf::mono();
        let mut first = Vec::new();
        for drag in 0..2u64 {
            let t = 1000 * drag;
            let touch = |r: &mut Renderer, phase, ms: u64, x: f32| allocs(|| r.handle(finger(m0, t + ms, 1, phase, x, fy).1)).2;
            let mut fingers = vec![touch(&mut r, touch::Phase::Down, 0, 180.0)];
            let mut steps = Vec::new();
            for k in 1..=5u64 {
                fingers.push(touch(&mut r, touch::Phase::Move, 16 * k, 180.0 - 12.0 * k as f32));
                steps.push(allocs(|| r.step()).2);
            }
            fingers.push(touch(&mut r, touch::Phase::Up, 300, 120.0));
            assert!(r.pull.as_ref().is_some_and(|p| p.settling()), "drag {drag}: let go short of half-way, it settles back");
            while r.pull.is_some() {
                steps.push(allocs(|| r.step()).2);
                assert!(steps.len() < 100, "drag {drag}: it never came to rest");
            }
            eprintln!("drag {drag}: bytes allocated by the finger's reports {fingers:?}, by each step {steps:?}");
            let from = if drag == 0 { 1 } else { 0 };
            assert!(steps[from..].iter().all(|b| *b < picture / 8), "drag {drag}: a step allocated a picture's worth ({picture} bytes): {steps:?}");
            first.push(fingers[1] + steps[0]);
        }
        assert!(first[1] + 2 * picture <= first[0], "the second drag drew in the memory the first gave back: {first:?}");
        assert_eq!(SENT.with(|s| s.take()).iter().filter(|(_, m)| m["t"] == "drag").map(|(_, m)| format!("{} {}", m["phase"], m["n"])).collect::<Vec<_>>(), ["\"start\" 1", "\"cancel\" 1", "\"start\" 2", "\"cancel\" 2"]);
    }

    /// What a long session on the GPU path held (gpu::Gpu::held, ::mem):
    /// at the start, the most in each round, the peak, the bytes lit after
    /// the last round and with the panel off then, by holder lit and off,
    /// and the ledger after the panel came back and a transition ran; the
    /// transition's pictures it made: the one a transition runs from, and
    /// the step picture where a push took over from a step on the panel;
    /// whether the panel's buffers were picked as buffers of our own.
    struct GpuSession {
        start: usize,
        rounds: Vec<usize>,
        peak: usize,
        lit: (usize, Vec<(&'static str, usize)>),
        off: (usize, Vec<(&'static str, usize)>),
        back: Vec<(&'static str, usize)>,
        mem: gpu::Mem,
        transition: usize,
        own: bool,
    }

    /// Rounds of transitions of each kind (one taken over half-way), a long
    /// list scrolled down and back, a banner, the magnifier, on the GPU path
    /// asked for at size, on a panel of no device (its buffers textures, as
    /// the renderer has it paced); then the panel off, back on, and a push.
    /// After every step, what the GPU holds is what it counted.
    fn gpu_session(ask: gpu::Ask, size: (u32, u32, f32), rounds: u64, fonts: &'static canvas::Fonts) -> Option<GpuSession> {
        let d = kms::Display::paced(size.0, size.1).unwrap();
        let g = match gpu::Gpu::simulated(&d, size.0, size.1, true) {
            Ok(g) => g,
            Err(e) => {
                eprintln!("no GPU ({e}): skipped");
                return None;
            }
        };
        let start = g.mem.bytes();
        let (_tx, rx) = mpsc::channel::<Event>();
        let mut r = Renderer::new(size, fonts, Some(d), Some(g), ask, rx, |_| {});
        let held = |r: &Renderer| r.gpu.as_ref().expect("still on the GPU").held().to_vec();
        let check = |r: &Renderer| {
            let g = r.gpu.as_ref().expect("still on the GPU");
            let all: usize = g.held().iter().map(|(_, b)| b).sum();
            assert_eq!(all, g.mem.bytes(), "{ask:?}: held {:?}, counted {:?}", g.held(), g.mem);
            all
        };
        let out = |r: &mut Renderer| {
            let mut most = 0;
            for _ in 0..2000 {
                most = most.max(check(r));
                if r.due_at.is_none() {
                    return most;
                }
                std::thread::sleep(Duration::from_millis(4));
                r.step();
            }
            panic!("{ask:?}: still moving");
        };
        let mut most = Vec::new();
        let mut took_step = false;
        for round in 0..rounds {
            let mut m = 0;
            for (i, kind) in ["push", "pop", "drop", "lift"].into_iter().enumerate() {
                let n = round * 100 + i as u64 * 10;
                r.handle(page(&format!("t/{round}/{i}"), if i % 2 == 0 { "retro" } else { "light" }, kind, n));
                if i == 1 {
                    // Half-way by its steps: on Mesa's rasterizer on one CPU
                    // a step handed over can take longer than the whole pop.
                    if let Some(run) = r.run.as_mut() {
                        run.progress = motion::Progress::new(run.progress.kind, Instant::now());
                    }
                    r.step();
                    took_step |= r.run.as_ref().is_some_and(|run| !run.first);
                    r.handle(page(&format!("t/{round}/{i}x"), "retro", "push", n + 1));
                }
                m = m.max(out(&mut r));
            }
            for (focus, extra) in [(0, serde_json::json!({})), (30, serde_json::json!({})), (0, serde_json::json!({})), (0, serde_json::json!({"banner": ["New message", "Hello"]})), (0, serde_json::json!({})), (0, serde_json::json!({"magnify": 2})), (0, serde_json::json!({}))] {
                r.handle(long_list("t/list", focus, extra));
                m = m.max(out(&mut r));
            }
            most.push(m);
        }
        let lit = (check(&r), held(&r));
        r.handle(power(false));
        let off = (check(&r), held(&r));
        r.handle(power(true));
        r.handle(page("t/back", "light", "", 0));
        out(&mut r);
        r.handle(page("t/back/2", "retro", "push", 9000));
        out(&mut r);
        let g = r.gpu.as_ref().unwrap();
        let transition = (1 + usize::from(took_step)) * (size.0 * size.1 * 4) as usize;
        let own = g.present_caps().starts_with("own buffers yes");
        Some(GpuSession { start, rounds: most, peak: g.mem.peak, lit, off, back: held(&r), mem: g.mem.clone(), transition, own })
    }

    fn of(held: &[(&'static str, usize)], who: &str) -> usize {
        held.iter().find(|(w, _)| *w == who).map_or(0, |(_, b)| *b)
    }

    // A long session on the GPU path, composing (L1) and painting (L2) on
    // Mesa's rasterizer here: what the GPU holds is what it counted
    // (nothing made and lost), the rounds after the first two hold no more
    // than those, and the peak stays within GPU_SCREENS screens, the
    // panel's buffers and the textures of no screen's size (L2's atlas and
    // spans, the 1x1 ones). The panel off lets go of what only motion
    // needs (the transition's pictures, the spare targets, the slides, the
    // pointer, L2's pictures) and of the panel's buffers of our own all
    // but the one shown, made again back on; back on, a transition makes
    // the picture it runs from again, not the step picture: its steps go
    // straight onto the panel (gpu::Gpu::show).
    #[test]
    fn the_gpus_memory_stays_bounded_over_a_long_session() {
        const GPU_SCREENS: usize = 10;
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let screen = (LIVE.0 * LIVE.1 * 4) as usize;
        for ask in [gpu::Ask::Compose, gpu::Ask::Raster] {
            let Some(s) = gpu_session(ask, LIVE, 6, fonts) else { return };
            let screens = |b: usize| format!("{:.2} screens", b as f64 / screen as f64);
            eprintln!("{ask:?}: by round {:?}, peak {}; lit {}, off {}; {:?}", s.rounds, screens(s.peak), screens(s.lit.0), screens(s.off.0), s.off.1);
            assert!(s.rounds[2..].iter().all(|m| *m <= s.rounds[1]), "{ask:?}: grew after the first rounds: {:?}", s.rounds);
            let small = of(&s.off.1, "raster") + of(&s.off.1, "layers") - 2 * screen;
            let panel = of(&s.lit.1, "panel");
            assert!(s.peak <= GPU_SCREENS * screen + panel + small, "{ask:?}: peak {}", screens(s.peak));
            let off = if s.own { screen } else { panel };
            assert_eq!((of(&s.off.1, "panel"), of(&s.back, "panel")), (off, panel), "{ask:?}: the panel's buffers off and back on, {} lit (own {})", screens(panel), s.own);
            assert_eq!(of(&s.lit.1, "transition"), s.transition, "{ask:?}: the transition's pictures kept for the next");
            for who in ["transition", "spare", "slides", "pointer"] {
                assert_eq!(of(&s.off.1, who), 0, "{ask:?}: the panel off, {who} kept: {:?}", s.off.1);
            }
            assert!(s.off.0 + 2 * screen <= s.lit.0 && s.mem.released == (1, s.lit.0 - s.off.0), "{ask:?}: {} lit, {} off: {:?}", s.lit.0, s.off.0, s.mem);
            assert_eq!(of(&s.back, "transition"), screen, "{ask:?}: made again, without a step picture");
        }
    }

    // What the GPU path holds through that long session at the product's
    // screen and the 6T's (42-gpu-rendering.md §4.5): at the start, at
    // most, lit after it and with the panel off, without the panel's
    // buffers (the 6T's are GBM's), and those lit and off. The panel off
    // lets go of at least the transition's pictures the session made.
    #[test]
    fn what_the_gpu_holds_at_each_size() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        for size in [(480, 640, 2.0), (1080, 2340, 4.5)] {
            let screen = (size.0 * size.1 * 4) as usize;
            for ask in [gpu::Ask::Compose, gpu::Ask::Raster] {
                let Some(s) = gpu_session(ask, size, 2, fonts) else { return };
                let (panel, off) = (of(&s.lit.1, "panel"), of(&s.off.1, "panel"));
                let mb = |b: usize, panel: usize| format!("{:.1} MB ({:.2} screens)", (b - panel) as f64 / f64::from(1 << 20), (b - panel) as f64 / screen as f64);
                let each = |h: &[(&str, usize)]| h.iter().filter(|(w, b)| *b > 0 && *w != "panel").map(|(w, b)| format!("{w} {:.2}", *b as f64 / screen as f64)).collect::<Vec<_>>().join(", ");
                let (lit_mb, off_mb) = (panel as f64 / f64::from(1 << 20), off as f64 / f64::from(1 << 20));
                eprintln!("{}x{} {ask:?}: start {}; peak {}; lit {} ({}); off {} ({}); the panel's buffers {lit_mb:.1} MB, off {off_mb:.1} MB", size.0, size.1, mb(s.start, panel), mb(s.peak, panel), mb(s.lit.0, panel), each(&s.lit.1), mb(s.off.0, off), each(&s.off.1));
                assert!(s.off.0 + s.transition <= s.lit.0, "{}x{} {ask:?}: the panel off let go of less than the transition's {:.2} screens", size.0, size.1, s.transition as f64 / screen as f64);
            }
        }
    }

    // A transition taken over mid-way on the GPU, its steps straight onto
    // the panel, whose step picture cannot be made then (the GPU out of
    // memory): the CPU path takes the panel back, as for any GPU error, and
    // the frame goes on the panel from there.
    #[test]
    fn no_memory_for_the_step_kept_gives_the_panel_to_the_cpu() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let d = kms::Display::paced(LIVE.0, LIVE.1).unwrap();
        let g = match gpu::Gpu::simulated(&d, LIVE.0, LIVE.1, true) {
            Ok(g) => g,
            Err(e) => return eprintln!("no GPU ({e}): skipped"),
        };
        let (_tx, rx) = mpsc::channel::<Event>();
        let mut r = Renderer::new(LIVE, fonts, Some(d), Some(g), gpu::Ask::Compose, rx, |_| {});
        r.handle(page("t/a", "retro", "", 0));
        r.handle(page("t/b", "light", "push", 1));
        r.step();
        let g = r.gpu.as_mut().expect("on the GPU");
        assert!(g.drew.straight > 0 && g.held().contains(&("transition", (LIVE.0 * LIVE.1 * 4) as usize)), "no step straight onto the panel: {:?}, {:?}", g.drew, g.held());
        g.mem.refuse = true;
        r.handle(page("t/c", "retro", "push", 2));
        assert!(r.gpu.is_none() && r.on_panel && !r.redo, "gpu {}, on the panel {}, to draw again {}", r.gpu.is_some(), r.on_panel, r.redo);
    }

    // On the GPU path, the OnePlus 6T's (report 017 §4.4: Back went through
    // from both edges, the page never followed), a finger from the left or
    // the right edge drags the page Back shows from under it as on the
    // CPU: dragged a little it springs back, further it goes through once,
    // and each step is the CPU path's (gesture::back_step) composed on the
    // GPU, at the product's screen and the 6T's (both 240 logical pixels
    // wide).
    #[test]
    fn a_page_dragged_back_follows_the_finger_on_the_gpu() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let out = |r: &mut Renderer| {
            for _ in 0..2000 {
                if r.due_at.is_none() {
                    return;
                }
                std::thread::sleep(Duration::from_millis(4));
                r.step();
            }
            panic!("still moving");
        };
        let sent = || -> Vec<String> { said(&SENT.with(|s| s.take()).into_iter().map(|(_, m)| m).filter(|m| m["t"] == "touch" || m["t"] == "drag").collect::<Vec<_>>()) };
        for (w, h, s) in [(480, 640, 2.0), (1080, 2340, 4.5)] {
            let draw = |v: &serde_json::Value| -> Vec<u8> {
                let mut cv = canvas::Canvas::new(w, h, s, fonts);
                paint::draw(&mut cv, &serde_json::from_value(v.clone()).unwrap(), &mut paint::State::default());
                cv.pm.data().to_vec()
            };
            let back = serde_json::json!({"screen": "t/a", "title": "A", "body": [{"kind": "image", "image": solid(GREEN)}]});
            let page = serde_json::json!({"t": "frame", "screen": "t/b", "title": "B", "body": [{"kind": "image", "image": solid(RED)}], "drag": {"back": back}});
            let under = serde_json::json!({"t": "frame", "screen": "t/a", "title": "A", "body": [{"kind": "image", "image": solid(GREEN)}]});
            // A touchscreen's reports are the panel's pixels.
            let (lw, fy) = (w as f32 / s, h as f32 / 2.0);
            for right in [false, true] {
                let at = |x: f32| s * if right { lw - x } else { x };
                let d = kms::Display::paced(w, h).unwrap();
                let g = match gpu::Gpu::simulated(&d, w, h, true) {
                    Ok(g) => g,
                    Err(e) => return eprintln!("no GPU ({e}): skipped"),
                };
                let (_tx, rx) = mpsc::channel::<Event>();
                SENT.with(|s| s.borrow_mut().clear());
                let mut r = Renderer::new((w, h, s), fonts, Some(d), Some(g), gpu::Ask::Compose, rx, kept);
                r.handle(Event::Line(page.to_string()));
                out(&mut r);
                let m0 = perf::mono();
                let what = format!("{w}x{h}, from the {} edge", if right { "right" } else { "left" });
                // 16 px, slowly: back where it was.
                for k in 0..=5u64 {
                    let phase = match k {
                        0 => touch::Phase::Down,
                        5 => touch::Phase::Up,
                        _ => touch::Phase::Move,
                    };
                    r.handle(finger(m0, 300 + k * 20, 1, phase, at(4.0 + 16.0 * k as f32 / 5.0), fy).1);
                    r.step();
                }
                out(&mut r);
                assert_eq!(sent(), ["touch down", "touch move", "touch move", "back start 1", "back cancel 1"], "{what}: a short drag");
                // 96 px in 128 ms: through.
                r.handle(finger(m0, 800, 1, touch::Phase::Down, at(4.0), fy).1);
                for k in 1..=8u64 {
                    r.handle(finger(m0, 800 + 16 * k, 1, touch::Phase::Move, at(4.0 + 12.0 * k as f32), fy).1);
                }
                r.step();
                let g = r.gpu.as_mut().expect("on the GPU");
                assert!(g.drew.straight > 0, "{what}: no step on the panel: {:?}", g.drew);
                g.keep(gpu::Pic::Step).unwrap();
                let step = g.read(gpu::Pic::Kept);
                let (pg, un) = (draw(&page), draw(&under));
                let mut dim = Vec::new();
                motion::dimmed(&mut dim, &un);
                let (top, bottom) = paint::page_rows(&r.state, s);
                let mut want = vec![0u8; pg.len()];
                gesture::back_step(&mut want, &pg, &un, &dim, w as usize, top, bottom, if right { -96.0 } else { 96.0 } / lw);
                let off = step.iter().zip(&want).filter(|(a, b)| a != b).count();
                assert!(off == 0, "{what}: the step is not the CPU's in {off} bytes");
                r.handle(finger(m0, 1030, 1, touch::Phase::Up, at(100.0), fy).1);
                out(&mut r);
                assert_eq!(sent(), ["touch down", "back start 2", "back commit 2"], "{what}: a long drag");
                let mut gone = under.clone();
                gone["drag"] = serde_json::json!({"done": 2});
                gone["transition"] = serde_json::json!({"kind": "pop", "n": 1});
                r.handle(Event::Line(gone.to_string()));
                out(&mut r);
                assert!(r.pull.is_none() && r.run.is_none(), "{what}: the Shell's frame of the page under landed, no pop");
                let g = r.gpu.as_ref().expect("still on the GPU");
                assert!(g.read(gpu::Pic::Screen(g.front())) == un, "{what}: the page Back went to");
            }
        }
    }

    /// A renderer of the product's screen (480x640 at 2) or the 6T's
    /// (1080x2340 at 4.5) composing on a GPU of no device; none without one.
    fn composing(w: u32, h: u32, s: f32, fonts: &'static canvas::Fonts) -> Option<Renderer> {
        let d = kms::Display::paced(w, h).unwrap();
        let g = gpu::Gpu::simulated(&d, w, h, true).map_err(|e| eprintln!("no GPU ({e}): skipped")).ok()?;
        let (_tx, rx) = mpsc::channel::<Event>();
        Some(Renderer::new((w, h, s), fonts, Some(d), Some(g), gpu::Ask::Compose, rx, kept))
    }

    /// Steps r on to the end of what moves.
    fn until_still(r: &mut Renderer) {
        for _ in 0..2000 {
            if r.due_at.is_none() {
                return;
            }
            std::thread::sleep(Duration::from_millis(4));
            r.step();
        }
        panic!("still moving");
    }

    /// The transition r just started, at 30% and 60% of the way: the GPU's
    /// step is the CPU's of the same two pictures (made_for), and unlike
    /// the step without what is behind them (Plan::cpu) where `effect`.
    /// Its plan. A live test's bound (`timed`): a frame drawn slower than
    /// its transition lasts leaves none.
    fn steps_as_on_the_cpu(r: &mut Renderer, what: &str, effect: bool) -> motion::Plan {
        let (w, h, s, fonts) = (r.width, r.height, zoomed(r.scale, &r.current), r.fonts);
        let plan = r.run.as_ref().unwrap_or_else(|| panic!("{w}x{h}: {what}: no transition")).plan;
        let g = r.gpu.as_mut().expect("on the GPU");
        let pic = |b: Vec<u8>| tiny_skia::Pixmap::from_vec(b, tiny_skia::IntSize::from_wh(w, h).unwrap()).unwrap();
        let new = gpu::Pic::Screen(g.front());
        let (old_pm, new_pm) = (pic(g.read(gpu::Pic::Kept)), pic(g.read(new)));
        let made = made_for(&plan, Vec::new(), &old_pm, &new_pm, &r.state, s, fonts);
        let without = plan.cpu(&old_pm, &new_pm);
        let (mut want, mut plain) = (vec![0u8; (w * h * 4) as usize], vec![0u8; (w * h * 4) as usize]);
        for p in [0.3, 0.6] {
            plan.step(&mut want, old_pm.data(), new_pm.data(), &made, w as usize, p);
            without(&mut plain[..], p);
            let got = g.transition_into(&plan, p, gpu::Pic::Kept, new, (w, h), false, (0, 0), false);
            let off = got.iter().zip(&want).filter(|(a, b)| a != b).count();
            assert!(off == 0, "{w}x{h}: {what} at {p}: the GPU's step is not the CPU's in {off} bytes");
            assert_eq!(want != plain, effect, "{w}x{h}: {what} at {p}: unlike the step without it");
        }
        plan
    }

    // Appearance › Parallax on the GPU path: a page pushed over the
    // standby screen's photo and popped back off it steps as on the CPU,
    // the wallpaper put on the GPU by the transition's first step; unlike
    // the whole page sliding.
    #[test]
    fn the_wallpaper_moves_less_on_the_gpu_as_on_the_cpu() {
        timed(the_wallpaper_moves_less_on_the_gpu_as_on_the_cpu_once)
    }

    fn the_wallpaper_moves_less_on_the_gpu_as_on_the_cpu_once() {
        use base64::Engine as _;
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let stripes = [[200u8, 40, 40], [40, 200, 40], [40, 40, 200], [220, 220, 60]].concat();
        let photo = serde_json::json!({"w": 4, "h": 1, "rgb": base64::engine::general_purpose::STANDARD.encode(stripes), "pixelated": true});
        let look = serde_json::json!({"parallax": true});
        let idle = |n: u64| {
            let mut v = serde_json::json!({"t": "frame", "screen": "system/sys.idle", "status": {"time": "10:00", "battery": 80}, "soft": ["Menu", "", "Contacts"],
                "idle": {"time": "10:00", "date": "Wed 16 Dec", "operator": "Kario", "wallpaper": photo}, "appearance": look});
            if n > 0 {
                v["transition"] = serde_json::json!({"kind": "pop", "n": n});
            }
            Event::Line(v.to_string())
        };
        for (w, h, s) in [(480, 640, 2.0), (1080, 2340, 4.5)] {
            let Some(mut r) = composing(w, h, s, fonts) else { return };
            r.handle(idle(0));
            until_still(&mut r);
            r.handle(settings(&look, None, "push", 1, false));
            let plan = steps_as_on_the_cpu(&mut r, "a page pushed over the standby screen", true);
            assert!(matches!(plan, motion::Plan::Parallax { kind: motion::Kind::Push, .. }), "{plan:?}");
            until_still(&mut r);
            r.handle(idle(2));
            let plan = steps_as_on_the_cpu(&mut r, "popped back off it", true);
            assert!(matches!(plan, motion::Plan::Parallax { kind: motion::Kind::Pop, .. }), "{plan:?}");
            until_still(&mut r);
        }
    }

    // Appearance › Blur on the GPU path: a menu rising over the page
    // blurred steps as on the CPU, the page blurred put on the GPU by the
    // transition's first step; unlike the scrim. Blur off again, a menu
    // rises over the scrim.
    #[test]
    fn a_menu_rises_over_the_blur_on_the_gpu_as_on_the_cpu() {
        timed(a_menu_rises_over_the_blur_on_the_gpu_as_on_the_cpu_once)
    }

    fn a_menu_rises_over_the_blur_on_the_gpu_as_on_the_cpu_once() {
        let Some(fonts) = fonts() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let (blur, none) = (serde_json::json!({"blur": true}), serde_json::json!({}));
        for (w, h, s) in [(480, 640, 2.0), (1080, 2340, 4.5)] {
            let Some(mut r) = composing(w, h, s, fonts) else { return };
            r.handle(settings(&blur, None, "", 0, false));
            until_still(&mut r);
            r.handle(settings(&blur, Some(0), "rise", 1, false));
            let plan = steps_as_on_the_cpu(&mut r, "a menu rising over the page blurred", true);
            assert!(matches!(plan, motion::Plan::Panel { kind: motion::Kind::Rise, .. }), "{plan:?}");
            until_still(&mut r);
            r.handle(settings(&none, None, "sink", 2, false));
            until_still(&mut r);
            r.handle(settings(&none, Some(0), "rise", 3, false));
            steps_as_on_the_cpu(&mut r, "a menu rising over the scrim", false);
            until_still(&mut r);
        }
    }
}
