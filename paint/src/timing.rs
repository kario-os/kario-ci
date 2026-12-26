//! Headless, each frame received is also drawn the way the live display
//! draws it (recorded, only the damage painted, each step of the motion it
//! starts on a clock advanced a period of the panel's rate at a time, the
//! shell's "rate" or else 60 Hz, a transition's steps composed), with no
//! panel, and the time of each step kept: with PHONE_PAINT_STEPS=<file>
//! (the pixel selftest, 37-motion.md §5) appended to the file, a line a
//! frame, {"draw": [ms, ...], "transition": [ms, ...]}, which the selftest
//! sums up at its end; asked by the Shell's hello ("timing": the
//! performance timeline, 23-renderer-protocol.md) in a "drawn" message. A
//! frame whose motion never settles is drawn for SETTLE of the clock, its
//! line saying what still moved ("unsettled") and on which "screen",
//! which fails the selftest (40-testing.md §6). A
//! step's time is this machine's, not a phone's. With PHONE_PAINT_GPU=1 (or
//! soft) the steps are the GPU path's (gpu.rs; without a GPU, Mesa's
//! llvmpipe on this machine's cores), each until the GPU finished.

use std::io::Write;
use std::time::{Duration, Instant};

use tiny_skia::Pixmap;

use crate::canvas::{Canvas, Fonts};
use crate::frame::Frame;
use crate::gpu::{Ask, Gpu, Pic};
use crate::layers::Layers;
use crate::{motion, pace, paint};

/// The times of one frame's steps, in milliseconds, and when the first
/// step a panel would show was drawn (CLOCK_MONOTONIC): the frame, or the
/// first step of the transition it starts. A panel shows that one first;
/// the rest of the motion follows a period at a time.
pub struct Steps {
    pub draw: Vec<f64>,
    pub transition: Vec<f64>,
    pub shown: Option<Duration>,
}

pub struct Timing {
    out: Option<std::fs::File>,
    st: paint::State,
    layers: Layers,
    gpu: Option<Gpu>,
    size: (u32, u32),
    scale: f32,
    fonts: &'static Fonts,
    clock: Instant,
    last_tn: u64,
    last_s: f32,
    shown: bool,
    period: Duration,
}

/// The motion a frame starts settles well within this on the simulated
/// clock (its longest, a push or rows moving, takes 180 ms); one still
/// moving then never will, and its steps stop there (here and in
/// `--bench`).
pub const SETTLE: Duration = Duration::from_secs(1);

pub fn ms(t0: Instant) -> f64 {
    (t0.elapsed().as_secs_f64() * 1e6).round() / 1e3
}

impl Timing {
    /// A timing that writes each frame's steps to path, or (None) keeps
    /// them for the caller only.
    pub fn open(path: Option<&std::ffi::OsStr>, width: u32, height: u32, scale: f32, fonts: &'static Fonts) -> Option<Timing> {
        let out = match path {
            Some(path) => {
                if let Some(dir) = std::path::Path::new(path).parent() {
                    let _ = std::fs::create_dir_all(dir);
                }
                Some(std::fs::OpenOptions::new().create(true).append(true).open(path).ok()?)
            }
            None => None,
        };
        let gpu = (Ask::from_env() != Ask::Cpu).then(|| Gpu::headless(width, height)).and_then(|g| g.map_err(|e| eprintln!("phone-paint: gpu: {e}; timing the CPU path")).ok());
        Some(Timing {
            out,
            st: paint::State::default(),
            layers: if gpu.is_some() { crate::gpu::layers(Ask::from_env(), width, height, fonts) } else { Layers::new(width, height, fonts) },
            gpu,
            size: (width, height),
            scale,
            fonts,
            clock: Instant::now(),
            last_tn: 0,
            last_s: scale,
            shown: false,
            period: pace::period(pace::DEFAULT_HZ),
        })
    }

    /// The GL renderer timing the GPU path; None on the CPU's.
    pub fn gl(&self) -> Option<String> {
        self.gpu.as_ref().map(Gpu::renderer)
    }

    /// The panel's rate: motion steps a period of it at a time.
    pub fn set_rate(&mut self, hz: u32) {
        self.set_period(pace::period(hz));
    }

    /// Motion steps this far apart: a frame of the panel, or of the
    /// shell's cap ("fps").
    pub fn set_period(&mut self, period: Duration) {
        self.period = period;
    }

    /// Draws f, a second after the frame before (its motion has settled),
    /// and each step of the motion it starts.
    pub fn frame(&mut self, f: &Frame) -> Steps {
        let (w, h) = self.size;
        let s = if f.zoom > 0.0 { self.scale * f.zoom } else { self.scale };
        let fresh = f.transition.as_ref().filter(|t| t.n != self.last_tn).and_then(|t| motion::Kind::parse(&t.kind));
        if let Some(t) = &f.transition {
            self.last_tn = t.n;
        }
        let still = f.motion == "off";
        let mut kind = fresh.filter(|_| f.motion.is_empty());
        let before = paint::overlay_panel(&self.st, self.last_s);
        let origin = f.transition.as_ref().and_then(|t| t.origin.as_ref());
        let pushed_from = origin.filter(|_| kind == Some(motion::Kind::Push)).and_then(|o| paint::origin_rect(&self.st, self.last_s, o));
        self.clock += Duration::from_secs(1);
        let start = self.clock;
        let (mut draws, mut steps, mut shown, mut unsettled) = (Vec::new(), Vec::new(), None, Vec::new());
        loop {
            self.st.now = if still { None } else { Some(self.clock) };
            let old = kind.filter(|_| self.shown).map(|_| match &self.gpu {
                Some(g) => (g.front(), None),
                None => (0, Some(self.layers.screen().clone())),
            });
            let t0 = Instant::now();
            let mut cv = Canvas::recording(w, h, s, self.fonts);
            cv.refill(self.layers.reuse());
            cv.mask_secure = false;
            cv.videos = self.layers.lifts_videos() && crate::video_layers();
            paint::draw(&mut cv, f, &mut self.st);
            self.layers.update(cv.take(), s);
            if let Some(g) = self.gpu.as_mut() {
                if let Err(e) = g.compose(&mut self.layers) {
                    eprintln!("phone-paint: gpu: {e}; timing the CPU path");
                    (self.gpu, self.layers, self.shown) = (None, Layers::new(w, h, self.fonts), false);
                    return Steps { draw: draws, transition: steps, shown };
                }
                g.finish();
            }
            draws.push(ms(t0));
            if let (Some(k), Some((front, old))) = (kind.take(), old) {
                let from = if k == motion::Kind::Pop { origin.and_then(|o| paint::origin_rect(&self.st, s, o)) } else { pushed_from };
                let home = f.transition.as_ref().is_some_and(|t| t.home);
                if let Some(plan) = motion::Plan::new(k, &self.st, before, from, s, (w as usize, h as usize), false, home) {
                    let dur = k.duration().as_secs_f32();
                    let cpu = old.as_ref().map(|o| plan.cpu(o, self.layers.screen()));
                    let mut out = Pixmap::new(w, h);
                    let mut at = 0.0;
                    while at < dur {
                        let t0 = Instant::now();
                        match (&cpu, self.gpu.as_mut(), out.as_mut()) {
                            (Some(step), _, Some(out)) => step(out.data_mut(), k.ease(at / dur)),
                            (None, Some(g), _) => {
                                if let Err(e) = g.transition(&plan, k.ease(at / dur), Pic::Screen(front), Pic::Screen(g.front())) {
                                    eprintln!("phone-paint: gpu: {e}; the transition not timed");
                                    break;
                                }
                                g.finish();
                            }
                            _ => break,
                        }
                        steps.push(ms(t0));
                        shown.get_or_insert_with(crate::perf::mono);
                        at += self.period.as_secs_f32();
                    }
                }
            }
            shown.get_or_insert_with(crate::perf::mono);
            (self.shown, self.last_s) = (true, s);
            if still || !paint::animating(&self.st) {
                break;
            }
            if self.clock - start >= SETTLE {
                unsettled = paint::moving(&self.st);
                eprintln!("phone-paint: {}: still moving {} ms into its motion, never settling: {}", f.screen, SETTLE.as_millis(), unsettled.join(", "));
                break;
            }
            self.clock += self.period;
        }
        if let Some(out) = self.out.as_mut() {
            let mut line = serde_json::json!({"draw": draws, "transition": steps});
            if !unsettled.is_empty() {
                line["unsettled"] = serde_json::json!(unsettled);
                line["screen"] = serde_json::json!(f.screen);
            }
            let _ = writeln!(out, "{line}");
        }
        Steps { draw: draws, transition: steps, shown }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    // A page pushed in with a list that scrolls: a line with each step
    // drawn and each step of the push; the same on the GPU path, composing
    // (L1) and painting (L2).
    #[test]
    fn each_frame_writes_its_steps() {
        let Ok(fonts) = Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static Fonts = Box::leak(Box::new(fonts));
        let path = std::env::temp_dir().join(format!("phone-paint-steps-{}.jsonl", std::process::id()));
        for (gpu, raster) in [(false, false), (true, false), (true, true)] {
            let _ = std::fs::remove_file(&path);
            let mut t = Timing::open(Some(path.as_os_str()), 480, 640, 2.0, fonts).unwrap();
            (t.gpu, t.layers) = (None, Layers::new(480, 640, fonts));
            if gpu {
                match Gpu::headless(480, 640) {
                    Ok(g) => (t.gpu, t.layers) = (Some(g), if raster { Layers::raster(480, 640, fonts) } else { Layers::split(480, 640, fonts) }),
                    Err(e) => {
                        eprintln!("no GPU ({e}): skipped");
                        break;
                    }
                }
            }
            let page = |focus: i32, n: u64| {
                let body: Vec<serde_json::Value> = (0..20).map(|i| serde_json::json!({"kind": "item", "title": format!("Item {i}"), "focused": i == focus})).collect();
                let f = serde_json::json!({"screen": "app/list", "title": "List", "focus": focus, "body": body, "transition": {"kind": "push", "n": n}});
                serde_json::from_value::<Frame>(f).unwrap()
            };
            t.frame(&page(0, 1));
            let pushed = t.frame(&serde_json::from_value(serde_json::json!({"screen": "app/other", "title": "Other", "transition": {"kind": "push", "n": 2}})).unwrap());
            t.frame(&page(19, 3));
            assert_eq!(pushed.transition.len(), 11, "the steps returned are the ones written");
            let menu = |sel: i32| {
                let tiles: Vec<serde_json::Value> = (0..6).map(|i| serde_json::json!({"title": format!("App {i}"), "icon": "A", "focused": i == sel})).collect();
                serde_json::from_value::<Frame>(serde_json::json!({"screen": "system/sys.menu", "title": "Menu", "focus": 0, "body": [{"kind": "grid", "columns": 3, "sel": sel, "tiles": tiles}]})).unwrap()
            };
            t.frame(&menu(0));
            t.frame(&menu(1));
            assert_eq!(t.gpu.is_some(), gpu, "the GPU path gave up");
            let lines: Vec<serde_json::Value> = std::fs::read_to_string(&path).unwrap().lines().map(|l| serde_json::from_str(l).unwrap()).collect();
            let _ = std::fs::remove_file(&path);
            assert_eq!(lines.len(), 5);
            let n = |l: &serde_json::Value, k: &str| l[k].as_array().map_or(0, |a| a.len());
            assert_eq!((n(&lines[0], "draw"), n(&lines[0], "transition")), (1, 0), "the first frame: nothing on a panel to push from");
            assert_eq!(n(&lines[1], "transition"), 11, "a push of 180 ms at 60 Hz");
            assert!(n(&lines[2], "draw") >= 8, "the last frame scrolls to its last row: {}", lines[2]);
            assert!(n(&lines[4], "draw") >= 6, "the menu's highlight glides 100 ms: {}", lines[4]);
        }
    }

    // At 120 Hz the same motion takes twice the steps: one a period of the
    // panel's, not of 60 Hz; on the GPU path too, composing and painting.
    #[test]
    fn steps_follow_the_rate() {
        let Ok(fonts) = Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static Fonts = Box::leak(Box::new(fonts));
        let page = |screen: &str, n: u64| serde_json::from_value::<Frame>(serde_json::json!({"screen": screen, "title": screen, "transition": {"kind": "push", "n": n}})).unwrap();
        for (gpu, raster) in [(false, false), (true, false), (true, true)] {
            let mut t = Timing::open(None, 480, 640, 2.0, fonts).unwrap();
            (t.gpu, t.layers) = (None, Layers::new(480, 640, fonts));
            if gpu {
                match Gpu::headless(480, 640) {
                    Ok(g) => (t.gpu, t.layers) = (Some(g), if raster { Layers::raster(480, 640, fonts) } else { Layers::split(480, 640, fonts) }),
                    Err(e) => {
                        eprintln!("no GPU ({e}): skipped");
                        break;
                    }
                }
            }
            t.frame(&page("a", 1));
            let at60 = t.frame(&page("b", 2)).transition.len();
            t.set_rate(120);
            let at120 = t.frame(&page("c", 3)).transition.len();
            assert_eq!((at60, at120), (11, 22), "a push of 180 ms at 60 Hz, then at 120 Hz (gpu: {gpu}, raster: {raster})");
            assert_eq!(t.gpu.is_some(), gpu, "the GPU path gave up");
        }
    }

    // A frame whose motion never settles (a knock at the end of the list
    // that never ends) is drawn for SETTLE of the clock, no more, and its
    // line says what still moved and on which screen; the frame after it
    // settles as ever, its line as ever.
    #[test]
    fn a_motion_that_never_settles_stops_and_says_so() {
        let Ok(fonts) = Fonts::load() else {
            eprintln!("no fonts: skipped");
            return;
        };
        let fonts: &'static Fonts = Box::leak(Box::new(fonts));
        let path = std::env::temp_dir().join(format!("phone-paint-unsettled-{}.jsonl", std::process::id()));
        let _ = std::fs::remove_file(&path);
        let mut t = Timing::open(Some(path.as_os_str()), 480, 640, 2.0, fonts).unwrap();
        (t.gpu, t.layers) = (None, Layers::new(480, 640, fonts));
        let list = |focus: i32| {
            let body: Vec<serde_json::Value> = (0..20).map(|i| serde_json::json!({"kind": "item", "title": format!("Item {i}"), "focused": i == focus})).collect();
            serde_json::from_value::<Frame>(serde_json::json!({"screen": "app/list", "title": "List", "focus": focus, "body": body})).unwrap()
        };
        t.frame(&list(3));
        paint::knock_forever(&mut t.st);
        let stuck = t.frame(&list(3));
        let next = t.frame(&list(4));
        let lines: Vec<serde_json::Value> = std::fs::read_to_string(&path).unwrap().lines().map(|l| serde_json::from_str(l).unwrap()).collect();
        let _ = std::fs::remove_file(&path);
        let steps = SETTLE.as_nanos().div_ceil(t.period.as_nanos()) as usize + 1;
        assert_eq!(stuck.draw.len(), steps, "drawn a period at a time until a second of the clock had passed");
        assert_eq!(lines.len(), 3);
        assert_eq!((&lines[1]["unsettled"], &lines[1]["screen"]), (&serde_json::json!(["bump"]), &serde_json::json!("app/list")), "{}", lines[1]);
        assert!(lines[0].get("unsettled").is_none() && lines[2].get("unsettled").is_none(), "{} {}", lines[0], lines[2]);
        assert!(next.draw.len() > 1 && next.draw.len() < steps, "the focus moved: its highlight glides 100 ms, {} steps", next.draw.len());
    }
}
