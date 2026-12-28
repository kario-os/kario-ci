//! The device mode: frames go into a DRM/KMS dumb buffer on the panel, and
//! keys come straight from evdev (no libinput, no xkb: a phone keypad and a
//! US layout for USB keyboards are all a phone needs).

use std::collections::{HashMap, VecDeque};
use std::fs::OpenOptions;
use std::os::fd::{AsFd, AsRawFd, BorrowedFd};
use std::sync::mpsc::Sender;
use std::time::{Duration, Instant};

use drm::buffer::{Buffer, DrmFourcc, DrmModifier, PlanarBuffer};
use drm::control::{connector, crtc, framebuffer, ClipRect, Device as ControlDevice, FbCmd2Flags, Mode, ModeFlags, ResourceHandle};
use drm::{ClientCapability, Device as _, DriverCapability};
use evdev::{EventSummary, KeyCode, RelativeAxisCode};

use crate::input::Event;
use crate::keygate::{Gate, KeyTiming, Timing};

struct Card(std::fs::File);

impl AsFd for Card {
    fn as_fd(&self) -> BorrowedFd<'_> {
        self.0.as_fd()
    }
}
impl drm::Device for Card {}
impl ControlDevice for Card {}

pub struct Display {
    /// None: a panel of no device (`paced`).
    card: Option<Card>,
    /// The scan-out buffers' format: the primary plane's (`pick_format`).
    pub format: Format,
    /// Two scan-out buffers in turn: a frame goes into the one not on
    /// screen and a page flip shows it at the next vertical blank, so
    /// nothing tears. Drivers that cannot flip get the first buffer only,
    /// written in place. `held` knows what each holds.
    bufs: Vec<Scanout>,
    held: Held,
    /// The framebuffer on the panel: a dumb buffer, or the GPU's (gpu.rs).
    shown: framebuffer::Handle,
    flips: bool,
    /// The flips asked for whose completion events have not come yet.
    flip: Flips,
    /// Page flips refused in a row, and whether the first refusal's
    /// report went to the log.
    refused: Refused,
    reported: bool,
    /// The framebuffers this program made (the dumb buffers', the GPU's).
    ours: Vec<framebuffer::Handle>,
    path: &'static str,
    /// Page flips the driver took, and their completion events read
    /// (PHONE_PAINT_TRACE).
    pub flips_asked: u64,
    pub flips_done: u64,
    /// The flips asked for that completed (their number in flips_asked)
    /// and when, the latest last (perf.rs takes them); the event's time
    /// where the driver stamps it on CLOCK_MONOTONIC, else when read.
    pub flipped: VecDeque<(u64, Duration, crate::perf::FlipTimes)>,
    monotonic: bool,
    /// The flip on its way: when its ioctl returned and what it took.
    asked: Option<(Duration, Duration)>,
    /// Frames put on the panel, flipped to or drawn in place, and the
    /// flip that shows the last one (None: drawn in place, or set).
    pub puts: u64,
    pub put_flip: Option<u64>,
    /// The last frame's hand-over, in its parts (perf.rs).
    pub hand: HandOver,
    /// Whether flips complete at vertical blanks: their events count them.
    /// A driver without (virtio-gpu) completes a flip at once and its
    /// events all say frame 0; frames are then paced by a timer
    /// (`wait_frame`).
    vblank: bool,
    last_seq: Option<u32>,
    /// When the last frame was handed over, and the time spent waiting for
    /// flips or the timer since `waited` was last asked.
    shown_at: Option<Instant>,
    wait: Duration,
    pub width: u32,
    pub height: u32,
    /// The panel is the device turned sideways (a portrait panel in a
    /// landscape phone): frames are drawn landscape and turned a quarter
    /// clockwise onto it.
    pub rotated: bool,
    /// Where the frame's top left corner sits on the panel: the middle of a
    /// screen bigger than the device's (`letterbox`), (0, 0) otherwise.
    pub origin: (usize, usize),
    crtc: crtc::Handle,
    con: connector::Handle,
    /// None: a panel of no device, at rate hz.
    mode: Option<Mode>,
    hz: u32,
    /// A panel of no device whose flips complete at its vertical blanks
    /// (`flipping`): when its first blank was, and when the flip on its
    /// way completes.
    blanks: Option<Instant>,
    blank_due: Option<Instant>,
    /// The connector's modes: those of other rates at mode's size are
    /// what set_rate switches between.
    modes: Vec<Mode>,
    /// The panel is lit (the shell turns it off to save power).
    pub on: bool,
    /// What the buffer handed over holds after each frame (only what the
    /// frame's damage says changed is copied there), when, and when the
    /// frame came to `show` (just drawn: a step is where its motion was
    /// then, also when the wait for the panel runs over), where a test
    /// keeps them.
    #[cfg(test)]
    pub log: Option<Vec<(Instant, Vec<u8>, Instant)>>,
}

/// A frame's hand-over (`show`, `scan_out`): from when (for the GPU, from
/// its wait for its work on the frame before), what it waited for the flip
/// before or the timer, what its page-flip ioctl took; for the GPU, its
/// wait for that work, its buffer swap, taking the buffer swapped and
/// making it a framebuffer.
#[derive(Clone, Copy, Debug)]
pub struct HandOver {
    pub from: Instant,
    pub wait: Duration,
    pub submit: Duration,
    pub gpu: Duration,
    pub swap: Duration,
    pub buffer: Duration,
}

impl HandOver {
    pub fn new(from: Instant) -> HandOver {
        HandOver { from, wait: Duration::ZERO, submit: Duration::ZERO, gpu: Duration::ZERO, swap: Duration::ZERO, buffer: Duration::ZERO }
    }
}

/// A scan-out buffer, mapped for as long as the program runs: mapped a
/// frame at a time, every frame faults its pages in again.
struct Scanout {
    map: drm::control::dumbbuffer::DumbMapping<'static>,
    fb: framebuffer::Handle,
    pitch: usize,
}

fn s(e: impl std::fmt::Display) -> String {
    e.to_string()
}

/// How long a power change or a flip the driver says is still on its way
/// waits for the flips before it.
const SETTLE: Duration = Duration::from_millis(500);

/// How long a frame waits for the flip before it.
const FLIP_WAIT: Duration = Duration::from_millis(100);

/// The completed flips kept for perf.rs, which takes them after each frame.
const FLIPPED: usize = 64;

/// The page flips on their way: the last one asked for whose completion
/// event has not come (pending), and those given up on whose events may
/// still come (owed). The events come in the order of the flips, so a late
/// one pays for a flip given up on: taken for the next flip's, it had the
/// renderer draw into the buffer still on the panel (a torn, garbled
/// frame) and the next flip fail with EBUSY, after which it drew in place
/// for good.
#[derive(Default, Debug, PartialEq)]
struct Flips {
    pending: bool,
    owed: u32,
}

impl Flips {
    fn asked(&mut self) {
        self.pending = true;
    }

    /// The wait for the last flip ran out: its event is owed.
    fn gave_up(&mut self) {
        if self.pending {
            self.pending = false;
            self.owed += 1;
        }
    }

    /// A completion event: whether it was the last flip's.
    fn event(&mut self) -> bool {
        if self.owed > 0 {
            self.owed -= 1;
            return false;
        }
        std::mem::take(&mut self.pending)
    }

    fn busy(&self) -> bool {
        self.pending || self.owed > 0
    }
}

/// Where the panel's device may be: the display controller is not always
/// the first DRM device (a GPU or a second controller may come first).
pub const CARDS: [&str; 8] = ["/dev/dri/card0", "/dev/dri/card1", "/dev/dri/card2", "/dev/dri/card3", "/dev/dri/card4", "/dev/dri/card5", "/dev/dri/card6", "/dev/dri/card7"];

/// The first of `paths` that drives a panel: `open` says None where there
/// is no such device, else what setting it up gave. Failing, what each
/// device there was said.
fn first_panel<T>(paths: &[&'static str], mut open: impl FnMut(&'static str) -> Option<Result<T, String>>) -> Result<T, String> {
    let mut said = Vec::new();
    for &path in paths {
        match open(path) {
            Some(Ok(d)) => return Ok(d),
            Some(Err(e)) => said.push(format!("{path}: {e}")),
            None => {}
        }
    }
    if said.is_empty() {
        return Err("no /dev/dri/card*".into());
    }
    Err(said.join("; "))
}

/// The formats the dumb buffers may have, in the order they are taken: the
/// CPU writes each one's byte order, so a frame looks the same in any.
#[derive(Clone, Copy, Debug, PartialEq)]
pub enum Format {
    Xrgb8888,
    Argb8888,
    Xbgr8888,
    Abgr8888,
}

impl Format {
    const ALL: [Format; 4] = [Format::Xrgb8888, Format::Argb8888, Format::Xbgr8888, Format::Abgr8888];

    fn fourcc(self) -> DrmFourcc {
        match self {
            Format::Xrgb8888 => DrmFourcc::Xrgb8888,
            Format::Argb8888 => DrmFourcc::Argb8888,
            Format::Xbgr8888 => DrmFourcc::Xbgr8888,
            Format::Abgr8888 => DrmFourcc::Abgr8888,
        }
    }

    /// The format's code, DRM's and GBM's alike (gbm.h's formats are DRM's
    /// fourccs): the GPU path's surface and EGL visual (gpu.rs).
    pub fn code(self) -> u32 {
        self.fourcc() as u32
    }

    /// Red first in memory (R, G, B, X), as the frame's RGBA; the others
    /// keep blue first (B, G, R, X).
    fn red_first(self) -> bool {
        matches!(self, Format::Xbgr8888 | Format::Abgr8888)
    }
}

/// A DRM format code as the kernel names it (XR24), or in hex.
pub fn fourcc_name(code: u32) -> String {
    let b = code.to_le_bytes();
    if b.iter().all(|c| c.is_ascii_graphic() || *c == b' ') {
        return String::from_utf8_lossy(&b).trim_end().to_string();
    }
    format!("{code:#010x}")
}

/// The dumb buffers' format for a primary plane that takes `formats`;
/// None: the driver shows no primary plane (no universal planes), whose
/// legacy calls take XRGB8888.
pub fn pick_format(formats: Option<&[u32]>) -> Result<Format, String> {
    let Some(formats) = formats else { return Ok(Format::Xrgb8888) };
    Format::ALL.into_iter().find(|f| formats.contains(&(f.fourcc() as u32))).ok_or_else(|| {
        let names: Vec<String> = formats.iter().map(|&c| fourcc_name(c)).collect();
        format!("the display's plane takes none of XR24, AR24, XB24, AB24, only {}", names.join(" "))
    })
}

/// The formats of the primary plane that can drive crtc, if the driver
/// lists its planes (DRM_CLIENT_CAP_UNIVERSAL_PLANES).
fn primary_formats(card: &Card, res: &drm::control::ResourceHandles, crtc: crtc::Handle) -> Option<Vec<u32>> {
    card.set_client_capability(ClientCapability::UniversalPlanes, true).ok()?;
    let primary = |h: drm::control::plane::Handle| {
        let props = card.get_properties(h).ok()?;
        let (ids, vals) = props.as_props_and_values();
        let i = ids.iter().position(|&p| card.get_property(p).is_ok_and(|info| info.name().to_bytes() == b"type"))?;
        Some(vals[i] == PLANE_TYPE_PRIMARY)
    };
    card.plane_handles().ok()?.into_iter().find_map(|h| {
        let info = card.get_plane(h).ok()?;
        (res.filter_crtcs(info.possible_crtcs()).contains(&crtc) && primary(h)?).then(|| info.formats().to_vec())
    })
}

/// DRM_PLANE_TYPE_PRIMARY, a plane's "type" property.
const PLANE_TYPE_PRIMARY: u64 = 1;

impl Display {
    /// The first card that drives a panel, but `outer`: a flip's outer
    /// display's (outer.rs), which may come first.
    pub fn open(outer: Option<&str>) -> Result<Display, String> {
        first_panel(&CARDS, |path| {
            if outer == Some(path) {
                return None;
            }
            let f = OpenOptions::new().read(true).write(true).open(path).ok()?;
            Some(Self::setup(Card(f), path))
        })
    }

    fn setup(card: Card, path: &'static str) -> Result<Display, String> {
        let res = card.resource_handles().map_err(s)?;
        let con = res
            .connectors()
            .iter()
            .filter_map(|&h| card.get_connector(h, false).ok())
            .find(|c| c.state() == connector::State::Connected)
            .ok_or("no connected display")?;
        let mode = *con.modes().first().ok_or("the display has no mode")?;
        let (w, h) = mode.size();
        let current = con.current_encoder().and_then(|e| card.get_encoder(e).ok()).and_then(|e| e.crtc());
        let possible: Vec<Vec<crtc::Handle>> = con.encoders().iter().filter_map(|&e| card.get_encoder(e).ok()).map(|e| res.filter_crtcs(e.possible_crtcs())).collect();
        let crtc = crtc_for(current, &possible, res.crtcs()).ok_or("no CRTC drives the display")?;
        let format = pick_format(primary_formats(&card, &res, crtc).as_deref())?;
        if format != Format::Xrgb8888 {
            eprintln!("phone-paint: {path}: the display's plane takes no XRGB8888; frames in {}", fourcc_name(format.fourcc() as u32));
        }
        let mut bufs = Vec::new();
        for _ in 0..2 {
            let db = card.create_dumb_buffer((w as u32, h as u32), format.fourcc(), 32).map_err(s)?;
            let fb = match format {
                Format::Xrgb8888 => card.add_framebuffer(&db, 24, 32),
                // The legacy call has a depth for XRGB8888 alone.
                _ => card.add_planar_framebuffer(&FbBuffer::dumb(&db), FbCmd2Flags::empty()),
            }
            .map_err(s)?;
            let pitch = db.pitch() as usize;
            let map = card.map_dumb_buffer(Box::leak(Box::new(db))).map_err(s)?;
            bufs.push(Scanout { map, fb, pitch });
        }
        card.set_crtc(crtc, Some(bufs[0].fb), (0, 0), &[con.handle()], Some(mode)).map_err(s)?;
        let monotonic = card.get_driver_capability(DriverCapability::MonotonicTimestamp).is_ok_and(|v| v == 1);
        Ok(Display {
            card: Some(card),
            format,
            shown: bufs[0].fb,
            ours: bufs.iter().map(|b| b.fb).collect(),
            bufs,
            held: Held::default(),
            flips: true,
            flip: Flips::default(),
            refused: Refused::default(),
            reported: false,
            path,
            flips_asked: 0,
            flips_done: 0,
            flipped: VecDeque::new(),
            monotonic,
            asked: None,
            puts: 0,
            put_flip: None,
            hand: HandOver::new(Instant::now()),
            vblank: true,
            last_seq: None,
            shown_at: None,
            wait: Duration::ZERO,
            width: w as u32,
            height: h as u32,
            rotated: false,
            origin: (0, 0),
            crtc,
            con: con.handle(),
            mode: Some(mode),
            hz: 0,
            blanks: None,
            blank_due: None,
            modes: con.modes().to_vec(),
            on: true,
            #[cfg(test)]
            log: None,
        })
    }

    /// A panel of no device (PHONE_PAINT_HEADLESS=paced: the gate's run on a
    /// machine without one, on the live display's loop): frames are handed
    /// over a period of its rate apart, as where flips do not wait for a
    /// vertical blank, and shown nowhere.
    pub fn paced(width: u32, height: u32) -> Option<Display> {
        use drm::control::from_u32;
        Some(Display {
            card: None,
            format: Format::Xrgb8888,
            bufs: Vec::new(),
            held: Held::default(),
            shown: from_u32(1)?,
            flips: false,
            flip: Flips::default(),
            refused: Refused::default(),
            reported: false,
            ours: Vec::new(),
            path: "paced",
            flips_asked: 0,
            flips_done: 0,
            flipped: VecDeque::new(),
            monotonic: true,
            asked: None,
            puts: 0,
            put_flip: None,
            hand: HandOver::new(Instant::now()),
            vblank: false,
            last_seq: None,
            shown_at: None,
            wait: Duration::ZERO,
            width,
            height,
            rotated: false,
            origin: (0, 0),
            crtc: from_u32(1)?,
            con: from_u32(1)?,
            mode: None,
            hz: crate::pace::DEFAULT_HZ,
            blanks: None,
            blank_due: None,
            modes: Vec::new(),
            on: true,
            #[cfg(test)]
            log: None,
        })
    }

    /// A panel of no device whose page flips complete at its next vertical
    /// blank, one at a time, the blanks a period of its one rate (60 Hz,
    /// the 6T's) apart (PHONE_PAINT_HEADLESS=vblank): the frames wait for
    /// the flip before as on a phone's panel, and their flips' times are
    /// the blanks'.
    pub fn flipping(width: u32, height: u32) -> Option<Display> {
        let mut d = Display::paced(width, height)?;
        (d.flips, d.vblank, d.blanks, d.path) = (true, true, Some(Instant::now()), "vblank");
        Some(d)
    }

    /// The vertical blank of a `flipping` panel a flip asked for at t
    /// completes at: the first after t.
    fn next_blank(&self, t: Instant) -> Option<Instant> {
        let (start, period) = (self.blanks?, self.period());
        let n = t.saturating_duration_since(start).as_nanos() / period.as_nanos().max(1) + 1;
        Some(start + period * u32::try_from(n).ok()?)
    }

    /// Whether the panel's flips complete at vertical blanks (their events
    /// count them), as far as their events said.
    pub fn counts_blanks(&self) -> bool {
        self.vblank
    }

    /// The rate of the mode the panel runs at.
    pub fn rate(&self) -> u32 {
        self.mode.as_ref().map_or(self.hz, rate_of)
    }

    /// One frame of the panel at the rate it runs at: what a timer waits
    /// where flips do not wait for a vertical blank.
    pub fn period(&self) -> Duration {
        crate::pace::period(match self.rate() {
            0 => crate::pace::DEFAULT_HZ,
            r => r,
        })
    }

    /// Switches the panel to its mode of hz at the size it runs at (the
    /// rate phone-displayd chose): the rate it runs at then, or why not.
    /// Off, the mode is the one it comes back on in. The framebuffer on the
    /// panel stays, a dumb buffer or the GPU's: a mode of the same size
    /// scans out the same buffers, so the GPU path's stay valid.
    pub fn set_rate(&mut self, hz: u32) -> Result<u32, String> {
        if hz == self.rate() {
            return Ok(hz);
        }
        let Some(current) = self.mode else {
            if self.blanks.is_some() {
                return Err(format!("the panel has no {hz} Hz mode"));
            }
            self.hz = hz;
            return Ok(hz);
        };
        let list: Vec<(u32, (u16, u16), bool)> = self.modes.iter().map(|m| (rate_of(m), m.size(), m.flags().contains(ModeFlags::INTERLACE))).collect();
        let Some(i) = pick_rate(&list, current.size(), hz) else {
            let (w, h) = current.size();
            return Err(format!("the panel has no {hz} Hz mode at {w}x{h}"));
        };
        let mode = self.modes[i];
        if self.on {
            self.mode_set(Some(self.shown), Some(mode)).0?;
        }
        self.mode = Some(mode);
        Ok(self.rate())
    }

    /// Turns the panel off (the CRTC disabled: the display controller stops
    /// scanning out and the panel driver powers the panel and its backlight
    /// down) or on again with the frame it last showed. A flip still on its
    /// way is waited for first. Turned on, a flip to the frame it shows
    /// must complete: Ok(Some) says what was wrong when it did not (the
    /// panel may well be dark: a command-mode DSI panel that did not come
    /// up completes no flips), or when the flip before was still on its way.
    pub fn power(&mut self, on: bool) -> Result<Option<String>, String> {
        if on == self.on {
            return Ok(None);
        }
        let (res, settled) = if on { self.mode_set(Some(self.shown), self.mode) } else { self.mode_set(None, None) };
        res?;
        self.on = on;
        let mut warn = (!settled).then(|| format!("a page flip was still on its way after {} ms", SETTLE.as_millis()));
        if on && self.flips {
            match self.flip_to(self.shown) {
                Ok(()) if !self.settle_flips(SETTLE) => warn = Some(format!("no page flip completed in {} ms after the panel came on", SETTLE.as_millis())),
                Ok(()) => {}
                Err(e) => warn = Some(format!("page flip after the panel came on: {e}")),
            }
        }
        Ok(warn)
    }

    /// Sets the CRTC (set_crtc: off without a framebuffer) once the flips on
    /// their way have completed, waiting at most SETTLE; whether they had.
    /// It completes those still on the way: their events, read after it,
    /// pay for nothing later.
    fn mode_set(&mut self, fb: Option<framebuffer::Handle>, mode: Option<Mode>) -> (Result<(), String>, bool) {
        if self.card.is_none() {
            return (Ok(()), true);
        }
        let settled = self.settle_flips(SETTLE);
        let con = [self.con];
        let conns: &[connector::Handle] = if fb.is_some() { &con } else { &[] };
        let res = self.card.as_ref().map_or(Ok(()), |c| c.set_crtc(self.crtc, fb, (0, 0), conns, mode).map_err(s));
        while self.take_events(Duration::ZERO) {}
        (self.flip, self.asked) = (Flips::default(), None);
        (res, settled)
    }

    /// The bytes of the copies of what the scan-out buffers hold.
    pub fn held_bytes(&self) -> usize {
        self.held.bytes()
    }

    /// The copies go (the panel is off): the buffers keep what they show,
    /// and the next frame is copied into its buffer whole.
    pub fn release(&mut self) {
        self.held.release();
    }

    /// Whether page flips pace the frames (a frame waits for the vertical
    /// blank of the one before); otherwise `show` waits a frame's time.
    fn flips(&self) -> bool {
        self.flips && self.on && self.vblank
    }

    /// Before a frame is handed over where flips do not wait for a
    /// vertical blank: what is left of a period of the mode the panel runs
    /// at since the last one, as a vertical blank would wait.
    fn wait_frame(&mut self) {
        let period = self.period();
        if let Some(left) = self.shown_at.map(|t| crate::pace::wait(period, t.elapsed())).filter(|d| !d.is_zero()) {
            std::thread::sleep(left);
            self.wait += left;
        }
    }

    /// The time spent waiting for flips or the timer since the last call.
    pub fn waited(&mut self) -> Duration {
        std::mem::take(&mut self.wait)
    }

    /// Waits for the flip asked for last (at most FLIP_WAIT: a driver
    /// that never answers three is taken as unable to flip). One that
    /// answers late is owed its event, not taken for the next flip's.
    fn wait_flip(&mut self) {
        if !self.flip.pending {
            return;
        }
        let start = Instant::now();
        while self.flip.pending && self.take_events(FLIP_WAIT.saturating_sub(start.elapsed())) {}
        self.wait += start.elapsed();
        self.missed_flip();
    }

    /// The flip asked for last, still pending once waited for: its event
    /// is owed.
    fn missed_flip(&mut self) {
        if self.flip.pending {
            self.flip.gave_up();
            if self.flip.owed >= 3 {
                eprintln!("phone-paint: no page-flip events; drawing in place");
                self.flips = false;
            }
        }
    }

    /// Whether a flip asked for is still to complete on the lit panel:
    /// what the loop may wake up to read. Off, nothing is waited for.
    pub fn awaits_flip(&self) -> bool {
        self.on && self.flip.pending
    }

    /// Waits for every flip asked for, the late ones too, at most limit:
    /// before a mode set, and when the driver says one is still on its way
    /// (EBUSY). Whether they all completed.
    fn settle_flips(&mut self, limit: Duration) -> bool {
        let start = Instant::now();
        while self.flip.busy() && self.take_events(limit.saturating_sub(start.elapsed())) {}
        self.wait += start.elapsed();
        !self.flip.busy()
    }

    /// Reads the driver's completion events, waiting up to timeout for
    /// them; false when none came.
    fn take_events(&mut self, timeout: Duration) -> bool {
        let Some(card) = &self.card else { return self.blank_event(timeout) };
        let since = crate::perf::mono();
        if !readable(card.0.as_raw_fd(), timeout) {
            return false;
        }
        let Ok(evs) = card.receive_events() else { return false };
        let read = crate::perf::mono();
        for ev in evs {
            if let drm::control::Event::PageFlip(f) = ev {
                let kernel = self.monotonic && !f.duration.is_zero();
                let woke = (kernel && !timeout.is_zero() && f.duration >= since).then_some(read);
                self.flip_done(Some(f.frame), if kernel { f.duration } else { read }, woke, kernel);
            }
        }
        true
    }

    /// A flip's completion event, the flip at (the kernel's time, else when
    /// read), read at read where it was waited for (perf::FlipTimes); seq:
    /// the vertical blank it counts (None: a `flipping` panel's).
    fn flip_done(&mut self, seq: Option<u32>, at: Duration, read: Option<Duration>, kernel: bool) {
        self.flips_done += 1;
        if !self.flip.event() {
            return;
        }
        if let Some(seq) = seq {
            self.vblank = counts_blanks(&mut self.last_seq, seq, self.vblank);
        }
        let (asked, submit) = self.asked.take().unwrap_or((at, Duration::ZERO));
        if self.flipped.len() == FLIPPED {
            self.flipped.pop_front();
        }
        self.flipped.push_back((self.flips_asked, at, crate::perf::FlipTimes { asked, submit, read, kernel }));
    }

    /// A `flipping` panel's event: the flip on its way completes at its
    /// blank, waited for up to timeout; false when none came.
    fn blank_event(&mut self, timeout: Duration) -> bool {
        let Some(due) = self.blank_due else { return false };
        let now = Instant::now();
        if due > now + timeout {
            std::thread::sleep(timeout);
            return false;
        }
        std::thread::sleep(due.saturating_duration_since(now));
        self.blank_due = None;
        let read = crate::perf::mono();
        self.flip_done(None, read.saturating_sub(due.elapsed()), (due > now).then_some(read), true);
        true
    }

    /// Reads the completion events that came, without waiting; a flip
    /// asked FLIP_WAIT ago or more whose event has not come is given up on,
    /// as a frame waiting for it would (an idle loop would otherwise wake
    /// for it every period).
    pub fn poll(&mut self) {
        while self.take_events(Duration::ZERO) {}
        if self.asked.is_some_and(|(at, _)| crate::perf::mono().saturating_sub(at) >= FLIP_WAIT) {
            self.missed_flip();
        }
    }

    /// The flips on their way never complete (the driver's events lost).
    #[cfg(test)]
    pub fn stall_flips(&mut self) {
        self.blanks = Some(Instant::now() + Duration::from_secs(3600));
    }

    /// When frames were compared whole with a buffer's, since last asked.
    #[cfg(test)]
    pub fn compared(&mut self) -> Vec<Instant> {
        std::mem::take(&mut self.held.compared)
    }

    /// Flips to fb at the next vertical blank, waiting once (at most
    /// SETTLE) when the driver still has a flip on its way.
    fn flip_to(&mut self, fb: framebuffer::Handle) -> std::io::Result<()> {
        let flip = |d: &mut Display| {
            let t = Instant::now();
            let res = match &d.card {
                Some(c) => c.page_flip(d.crtc, fb, drm::control::PageFlipFlags::EVENT, None),
                None if d.blanks.is_some() => {
                    d.blank_due = d.next_blank(t);
                    Ok(())
                }
                None => Err(std::io::Error::from_raw_os_error(libc::ENODEV)),
            };
            d.hand.submit += t.elapsed();
            res
        };
        let (submitted, waited) = (self.hand.submit, self.wait);
        let mut res = flip(self);
        if res.as_ref().is_err_and(|e| e.raw_os_error() == Some(libc::EBUSY)) && self.settle_flips(SETTLE) {
            res = flip(self);
        }
        self.hand.wait += self.wait.saturating_sub(waited);
        if res.is_ok() {
            self.flip.asked();
            self.flips_asked += 1;
            self.asked = Some((crate::perf::mono(), self.hand.submit.saturating_sub(submitted)));
            self.refused.flipped();
        }
        res
    }

    /// Puts a drawn frame (premultiplied RGBA, opaque) on the panel
    /// (in `format`): into the buffer not on screen and flipped to at the next
    /// vertical blank, or in place where the driver cannot flip. Only what
    /// changed against the buffer's own last frame is copied: `changed`,
    /// where the frame differs from the one shown before (the live
    /// display's damage), or else what a comparison finds. A frame the
    /// screen shows already costs nothing more.
    pub fn show(&mut self, pm: &tiny_skia::Pixmap, changed: Option<&[Rect]>) {
        let from = Instant::now();
        let (src, sw, sh) = (pm.data(), pm.width() as usize, pm.height() as usize);
        let (ox, oy) = self.origin;
        let (w, h) = if self.rotated {
            (sw, sh)
        } else {
            ((self.width as usize - ox).min(sw), (self.height as usize - oy).min(sh))
        };
        if self.held.unchanged(src, sw, h, changed) {
            return;
        }
        self.puts += 1;
        self.put_flip = None;
        let waited = self.wait;
        if self.flips && self.on {
            self.wait_flip();
        }
        if !self.flips() {
            self.wait_frame();
        }
        self.hand = HandOver { wait: self.wait.saturating_sub(waited), ..HandOver::new(from) };
        self.shown_at = Some(Instant::now());
        let target = if self.flips && self.on { 1 - self.held.front } else { self.held.front };
        let (rects, flip) = self.held.put(target, src, sw, (w, h));
        #[cfg(test)]
        if let Some(log) = &mut self.log {
            log.push((Instant::now(), self.held.frames[target].clone(), from));
        }
        let rotated = self.rotated;
        let red_first = self.format.red_first();
        let (first, third) = if red_first { (0, 2) } else { (2, 0) };
        if let Some(buf) = self.bufs.get_mut(target).filter(|_| !rects.is_empty()) {
            let pitch = buf.pitch;
            let dst = buf.map.as_mut();
            for r in &rects {
                for y in r.y0..r.y1 {
                    if rotated {
                        for x in r.x0..r.x1 {
                            let (px, py) = turned(x, y, sh);
                            let (si, di) = ((y * sw + x) * 4, py * pitch + px * 4);
                            dst[di] = src[si + first];
                            dst[di + 1] = src[si + 1];
                            dst[di + 2] = src[si + third];
                            dst[di + 3] = 0xff;
                        }
                    } else {
                        let s = &src[(y * sw + r.x0) * 4..(y * sw + r.x1) * 4];
                        let d0 = (y + oy) * pitch + (r.x0 + ox) * 4;
                        if red_first {
                            xbgr(&mut dst[d0..d0 + s.len()], s);
                        } else {
                            xrgb(&mut dst[d0..d0 + s.len()], s);
                        }
                    }
                }
            }
        }
        if flip {
            let fb = self.bufs.get(target).map_or(self.shown, |b| b.fb);
            self.held.front = target;
            self.shown = fb;
            let res = self.flip_to(fb);
            if res.is_ok() {
                self.put_flip = Some(self.flips_asked);
            }
            if let Err(e) = res {
                // The frame is in the other buffer: show it the plain way;
                // refused twice in a row, draw in place from now on.
                self.refuse(fb, &e, "drawing in place");
                let _ = self.mode_set(Some(fb), self.mode);
            }
            return;
        }
        // Drivers that scan out on demand (virtio-gpu, USB displays) only
        // show what they are told changed; others reject the call, harmlessly.
        let clips: Vec<ClipRect> = rects
            .iter()
            .map(|r| if self.rotated { turned_rect(r, sh) } else { Rect { x0: r.x0 + ox, y0: r.y0 + oy, x1: r.x1 + ox, y1: r.y1 + oy } })
            .map(|c| ClipRect::new(c.x0 as u16, c.y0 as u16, c.x1 as u16, c.y1 as u16))
            .collect();
        if let (Some(card), false) = (&self.card, clips.is_empty()) {
            let _ = card.dirty_framebuffer(self.bufs[self.held.front].fb, &clips);
        }
    }
}

/// Opaque RGBA pixels as the panel's XRGB8888 (B, G, R, X in memory), a
/// word at a time: a load and a store a pixel, not seven (on an emulated
/// CPU each is a lookup).
fn xrgb(d: &mut [u8], s: &[u8]) {
    for (d, s) in d.as_chunks_mut::<4>().0.iter_mut().zip(s.as_chunks::<4>().0) {
        let v = u32::from_le_bytes([s[0], s[1], s[2], s[3]]);
        let o = 0xff00_0000 | (v & 0x0000_ff00) | ((v & 0xff) << 16) | ((v >> 16) & 0xff);
        d.copy_from_slice(&o.to_le_bytes());
    }
}

/// Opaque RGBA pixels as XBGR8888 (R, G, B, X in memory): the frame's own
/// order, the alpha byte set as `xrgb` sets it.
fn xbgr(d: &mut [u8], s: &[u8]) {
    for (d, s) in d.as_chunks_mut::<4>().0.iter_mut().zip(s.as_chunks::<4>().0) {
        let v = u32::from_le_bytes([s[0], s[1], s[2], s[3]]);
        d.copy_from_slice(&(0xff00_0000 | v).to_le_bytes());
    }
}

/// Whether flip events count vertical blanks, after one saying frame seq:
/// a sequence moving on does; the same one twice (a driver without them
/// says 0 every time) does not.
fn counts_blanks(last: &mut Option<u32>, seq: u32, was: bool) -> bool {
    let counts = match *last {
        Some(l) => l != seq,
        None => was,
    };
    *last = Some(seq);
    counts
}

/// Past this many rectangles a buffer's pending damage is their box: a
/// buffer not drawn into for long (a panel drawing in place never flips
/// to the other) gathers every frame's, and `once` is cubic in their
/// number. Two frames' damage (layers' MAX_RECTS each) stays below it.
const HELD_RECTS: usize = 32;

/// What the two scan-out buffers hold: a copy of each one's frame, and
/// where it may differ from the frame shown last (frame pixels; None: not
/// known, compared). The front one is on screen.
#[derive(Default)]
pub struct Held {
    frames: [Vec<u8>; 2],
    since: [Option<Vec<Rect>>; 2],
    pub front: usize,
    /// When a frame was compared whole with one held.
    #[cfg(test)]
    pub compared: Vec<Instant>,
}

impl Held {
    /// A new frame, `width` pixels a row, changed against the last one
    /// where `changed` says (None: not known): whether the screen shows it
    /// already, comparing only the first `height` rows (the panel's).
    pub fn unchanged(&mut self, src: &[u8], width: usize, height: usize, changed: Option<&[Rect]>) -> bool {
        for s in &mut self.since {
            *s = match (s.take(), changed) {
                (Some(mut v), Some(c)) => {
                    v.extend_from_slice(c);
                    if v.len() > HELD_RECTS {
                        v = bounds(&v).into_iter().collect();
                    }
                    Some(v)
                }
                _ => None,
            };
        }
        match &self.since[self.front] {
            Some(v) if self.frames[self.front].len() == src.len() => v.is_empty(),
            _ => {
                #[cfg(test)]
                if self.frames[self.front].len() == src.len() {
                    self.compared.push(Instant::now());
                }
                damage(&self.frames[self.front], src, width, height).is_none()
            }
        }
    }

    /// The frame goes into target: the rectangles of the panel's part
    /// (w × h) to copy there, and whether to flip to it. Target may hold
    /// the frame already while the screen does not (a frame back as it was
    /// two frames ago): then nothing is copied, and it is flipped to.
    pub fn put(&mut self, target: usize, src: &[u8], width: usize, (w, h): (usize, usize)) -> (Vec<Rect>, bool) {
        let held = &mut self.frames[target];
        let rects: Vec<Rect> = match self.since[target].take() {
            Some(v) if held.len() == src.len() => once(v),
            _ => {
                #[cfg(test)]
                if held.len() == src.len() {
                    self.compared.push(Instant::now());
                }
                damage(held, src, width, h).into_iter().collect()
            }
        };
        if held.len() == src.len() {
            for r in &rects {
                for y in r.y0..r.y1.min(src.len() / 4 / width) {
                    let (a, b) = ((y * width + r.x0.min(width)) * 4, (y * width + r.x1.min(width)) * 4);
                    held[a..b].copy_from_slice(&src[a..b]);
                }
            }
        } else {
            held.clear();
            held.extend_from_slice(src);
        }
        self.since[target] = Some(Vec::new());
        let rects = rects
            .into_iter()
            .map(|r| Rect { x0: r.x0.min(w), y0: r.y0.min(h), x1: r.x1.min(w), y1: r.y1.min(h) })
            .filter(|r| r.x0 < r.x1 && r.y0 < r.y1)
            .collect();
        (rects, target != self.front)
    }

    /// What target holds is not known any more.
    pub fn forget(&mut self, target: usize) {
        self.frames[target].clear();
        self.since[target] = None;
    }

    /// The bytes of the copies held.
    pub fn bytes(&self) -> usize {
        self.frames.iter().map(Vec::capacity).sum()
    }

    /// The copies go: the next frame is copied whole into its buffer.
    pub fn release(&mut self) {
        self.frames = Default::default();
        self.since = Default::default();
    }
}

/// Where a buffer differs from the frame going into it, each pixel in one
/// rectangle: a buffer two frames behind has the last frame's damage and
/// this one's, the same rows on each step of a scroll or a transition.
/// Two rectangles whose box is no bigger than both are the box: what the
/// box adds is the same in the buffer and the frame (the rectangles hold
/// every difference), so copying it changes nothing. For the same reason
/// more than HELD_RECTS are their box: the joining is cubic in their number.
fn once(rects: Vec<Rect>) -> Vec<Rect> {
    let area = |r: &Rect| (r.x1 - r.x0) * (r.y1 - r.y0);
    let mut out: Vec<Rect> = rects.into_iter().filter(|r| r.x0 < r.x1 && r.y0 < r.y1).collect();
    if out.len() > HELD_RECTS {
        return bounds(&out).into_iter().collect();
    }
    let mut i = 0;
    while i < out.len() {
        let joined = (i + 1..out.len()).find_map(|j| {
            let (a, b) = (out[i], out[j]);
            let bx = Rect { x0: a.x0.min(b.x0), y0: a.y0.min(b.y0), x1: a.x1.max(b.x1), y1: a.y1.max(b.y1) };
            (area(&bx) <= area(&a) + area(&b)).then_some((j, bx))
        });
        match joined {
            Some((j, bx)) => {
                out.swap_remove(j);
                out[i] = bx;
                i = 0;
            }
            None => i += 1,
        }
    }
    out
}

/// The box around the rectangles that are not empty.
fn bounds(rects: &[Rect]) -> Option<Rect> {
    rects.iter().filter(|r| r.x0 < r.x1 && r.y0 < r.y1).copied().reduce(|a, b| Rect { x0: a.x0.min(b.x0), y0: a.y0.min(b.y0), x1: a.x1.max(b.x1), y1: a.y1.max(b.y1) })
}

/// A mode's refresh rate in Hz, rounded as the kernel's drm_mode_vrefresh
/// rounds it (phone-displayd reads the same modes the same way).
pub fn mode_rate(clock_khz: u32, htotal: u16, vtotal: u16, vscan: u16, interlace: bool, dblscan: bool) -> u32 {
    if htotal == 0 || vtotal == 0 {
        return 0;
    }
    let (mut num, mut den) = (u64::from(clock_khz) * 1000, u64::from(htotal) * u64::from(vtotal));
    if interlace {
        num *= 2;
    }
    if dblscan {
        den *= 2;
    }
    if vscan > 1 {
        den *= u64::from(vscan);
    }
    ((num + den / 2) / den) as u32
}

fn rate_of(m: &Mode) -> u32 {
    let f = m.flags();
    mode_rate(m.clock(), m.hsync().2, m.vsync().2, m.vscan(), f.contains(ModeFlags::INTERLACE), f.contains(ModeFlags::DBLSCAN))
}

/// Which of `modes` (rate, size, interlaced) is the one of `hz` at `size`;
/// progressive modes only.
pub fn pick_rate(modes: &[(u32, (u16, u16), bool)], size: (u16, u16), hz: u32) -> Option<usize> {
    modes.iter().position(|&(rate, sz, interlaced)| rate == hz && sz == size && !interlaced)
}

/// Where pixel (x, y) of a frame `height` rows tall lands on the panel
/// when the frame is turned a quarter clockwise.
pub fn turned(x: usize, y: usize, height: usize) -> (usize, usize) {
    (height - 1 - y, x)
}

/// The panel's rectangle for a frame rectangle, turned as `turned`.
pub fn turned_rect(r: &Rect, height: usize) -> Rect {
    Rect { x0: height - r.y1, y0: r.x0, x1: height - r.y0, y1: r.x1 }
}

/// Where a device screen of `form` sits on a bigger screen of `mode` (an
/// HDMI monitor on a development board): its middle, at its own size, so
/// what is on it is what the phone shows. None when the mode is not bigger
/// both ways; the frame then takes the mode's size.
pub fn letterbox(mode: (u32, u32), form: (u32, u32)) -> Option<(usize, usize)> {
    let ((mw, mh), (fw, fh)) = (mode, form);
    if fw == 0 || fh == 0 || mw < fw || mh < fh || (mw, mh) == (fw, fh) {
        return None;
    }
    Some((((mw - fw) / 2) as usize, ((mh - fh) / 2) as usize))
}

impl Display {
    /// Whether this panel is the device's screen turned sideways.
    pub fn sideways(&self, width: u32, height: u32) -> bool {
        width != height && (self.width, self.height) == (height, width)
    }
}

/// A buffer as DRM takes it for a framebuffer: one the GPU rendered into
/// (gpu.rs, in the display's format), or a dumb buffer of a format the
/// legacy call cannot name.
struct FbBuffer {
    handle: drm::buffer::Handle,
    size: (u32, u32),
    pitch: u32,
    modifier: u64,
    format: DrmFourcc,
}

impl FbBuffer {
    fn dumb(db: &drm::control::dumbbuffer::DumbBuffer) -> FbBuffer {
        FbBuffer { handle: db.handle(), size: db.size(), pitch: db.pitch(), modifier: crate::gbm::MOD_INVALID, format: db.format() }
    }
}

impl Buffer for FbBuffer {
    fn size(&self) -> (u32, u32) {
        self.size
    }
    fn format(&self) -> DrmFourcc {
        self.format
    }
    fn pitch(&self) -> u32 {
        self.pitch
    }
    fn handle(&self) -> drm::buffer::Handle {
        self.handle
    }
}

impl PlanarBuffer for FbBuffer {
    fn size(&self) -> (u32, u32) {
        self.size
    }
    fn format(&self) -> DrmFourcc {
        self.format
    }
    fn modifier(&self) -> Option<DrmModifier> {
        Some(DrmModifier::from(self.modifier))
    }
    fn pitches(&self) -> [u32; 4] {
        [self.pitch, 0, 0, 0]
    }
    fn handles(&self) -> [Option<drm::buffer::Handle>; 4] {
        [Some(self.handle), None, None, None]
    }
    fn offsets(&self) -> [u32; 4] {
        [0; 4]
    }
}

/// Whether a buffer of this layout (a GBM modifier) is what a framebuffer
/// without one means: linear, or the driver's own (no modifier said). Any
/// other (tiled, compressed) must be named to the display (ADDFB2).
pub fn plain_layout(modifier: u64) -> bool {
    modifier == 0 || modifier == crate::gbm::MOD_INVALID
}

/// How a framebuffer is asked for: the legacy call (XRGB8888 in a plain
/// layout), ADDFB2 naming the format, or ADDFB2 naming the format and the
/// layout's modifier.
#[derive(Clone, Copy, Debug, PartialEq)]
pub enum FbCall {
    Legacy,
    Format,
    Modifier,
}

/// The call for a GPU buffer in format, laid out as modifier says (GBM's).
pub fn fb_call(format: Format, modifier: u64) -> FbCall {
    match (plain_layout(modifier), format) {
        (false, _) => FbCall::Modifier,
        (true, Format::Xrgb8888) => FbCall::Legacy,
        // The legacy call has a depth for XRGB8888 alone.
        (true, _) => FbCall::Format,
    }
}

/// The GPU path's side (gpu.rs): it renders into buffers of its own on
/// this device, or on the GPU's render node (node.rs), and shows them
/// here, paced by the same page flips.
impl Display {
    /// The device's descriptor, for GBM.
    pub fn fd(&self) -> std::os::fd::RawFd {
        self.card.as_ref().map_or(-1, |c| c.0.as_raw_fd())
    }

    /// What the display's device is (node.rs: whether it renders too).
    pub fn node(&self) -> Option<crate::node::Info> {
        self.card.as_ref().map(|c| crate::node::info(self.path, c.as_fd()))
    }

    fn card(&self) -> Result<&Card, String> {
        self.card.as_ref().ok_or_else(|| format!("{}: no device", self.path))
    }

    /// A framebuffer for a GPU buffer (in `format`, the GBM surface's) by
    /// its GEM handle on this device, laid out as modifier says.
    pub fn add_fb(&mut self, handle: u32, size: (u32, u32), pitch: u32, modifier: u64) -> Result<framebuffer::Handle, String> {
        let handle = drm::control::from_u32(handle).ok_or("no buffer handle")?;
        self.add_buffer(handle, size, pitch, modifier)
    }

    fn add_buffer(&mut self, handle: drm::buffer::Handle, size: (u32, u32), pitch: u32, modifier: u64) -> Result<framebuffer::Handle, String> {
        let b = FbBuffer { handle, size, pitch, modifier, format: self.format.fourcc() };
        let card = self.card()?;
        let fb = match fb_call(self.format, modifier) {
            FbCall::Legacy => card.add_framebuffer(&b, 24, 32).map_err(s)?,
            FbCall::Format => card.add_planar_framebuffer(&b, FbCmd2Flags::empty()).map_err(|e| format!("a framebuffer in {}: {e}", fourcc_name(self.format.code())))?,
            FbCall::Modifier => {
                if card.get_driver_capability(DriverCapability::AddFB2Modifiers).unwrap_or(0) == 0 {
                    return Err(format!("the GPU's buffers are laid out by modifier {modifier:#x} and the display takes none"));
                }
                card.add_planar_framebuffer(&b, FbCmd2Flags::MODIFIERS).map_err(|e| format!("a framebuffer of modifier {modifier:#x}: {e}"))?
            }
        };
        self.ours.push(fb);
        Ok(fb)
    }

    /// A framebuffer for a buffer of another device (the GPU's render
    /// node), exported as a dmabuf: imported through PRIME; the import's
    /// handle is closed again, the framebuffer holding the buffer.
    pub fn import_fb(&mut self, dmabuf: BorrowedFd, size: (u32, u32), pitch: u32, modifier: u64) -> Result<framebuffer::Handle, String> {
        let handle = self.card()?.prime_fd_to_buffer(dmabuf).map_err(|e| format!("PRIME import into {}: {e}", self.path))?;
        let fb = self.add_buffer(handle, size, pitch, modifier);
        let _ = self.card()?.close_buffer(handle);
        fb.map_err(|e| format!("{e} (a buffer imported into {})", self.path))
    }

    pub fn remove_fb(&mut self, fb: framebuffer::Handle) {
        self.ours.retain(|&f| f != fb);
        if let Ok(c) = self.card() {
            let _ = c.destroy_framebuffer(fb);
        }
    }

    /// Shows a framebuffer the GPU rendered: flipped to at the next
    /// vertical blank once the flip before has happened, or set at once
    /// (the first, which may change the buffer's layout, and where the
    /// driver cannot flip), paced as `show` paces. Returns whether it waits
    /// for a flip; either way, the frame shown before the last call is off
    /// the screen. The hand-over is `hand`, the GPU's part of it, on.
    pub fn scan_out(&mut self, fb: framebuffer::Handle, first: bool, hand: HandOver) -> Result<bool, String> {
        self.shown = fb;
        if !self.on {
            return Ok(false);
        }
        self.puts += 1;
        self.put_flip = None;
        let waited = self.wait;
        self.wait_flip();
        if !self.flips() {
            self.wait_frame();
        }
        self.hand = HandOver { wait: self.wait.saturating_sub(waited), submit: Duration::ZERO, ..hand };
        self.shown_at = Some(Instant::now());
        if self.flips && !first {
            match self.flip_to(fb) {
                Ok(()) => {
                    self.put_flip = Some(self.flips_asked);
                    return Ok(true);
                }
                Err(e) => self.refuse(fb, &e, "setting each frame"),
            }
        }
        self.mode_set(Some(fb), self.mode).0?;
        Ok(false)
    }

    /// A flip to fb refused with e: the first time, what the kernel shows
    /// goes to the log; refused twice in a row, flips stop (then: what is
    /// done instead). The caller sets the CRTC to fb either way.
    fn refuse(&mut self, fb: framebuffer::Handle, e: &std::io::Error, then: &str) {
        if !std::mem::replace(&mut self.reported, true) {
            for line in describe(&self.flip_facts(fb, e)) {
                eprintln!("phone-paint: page flip: {line}");
            }
        }
        if self.refused.refused() {
            eprintln!("phone-paint: page flip: {e}; set at once, flips again from the next frame");
        } else {
            eprintln!("phone-paint: page flip: {e}, again after the CRTC was set; {then}");
            self.flips = false;
        }
    }

    /// What the kernel shows of the CRTC, its planes and connector and the
    /// framebuffers when a flip to fb fails with e (`describe`). The
    /// client capabilities that show the primary plane and the atomic
    /// properties are set for this and cleared again.
    fn flip_facts(&self, fb: framebuffer::Handle, e: &std::io::Error) -> FlipFacts {
        let Ok(c) = self.card() else { return FlipFacts { error: e.to_string(), ..FlipFacts::default() } };
        let atomic = c.set_client_capability(ClientCapability::Atomic, true).is_ok();
        let _ = c.set_client_capability(ClientCapability::UniversalPlanes, true);
        let driver = c.get_driver().map(|d| format!("{} ({})", d.name().to_string_lossy(), d.date().to_string_lossy())).unwrap_or_default();
        let cap = |k| c.get_driver_capability(k).map_or("?".to_string(), |v| v.to_string());
        let caps = format!(
            "async flips {}, CRTC in vblank events {}, monotonic timestamps {}, ADDFB2 modifiers {}",
            cap(DriverCapability::ASyncPageFlip),
            cap(DriverCapability::CRTCInVBlankEvent),
            cap(DriverCapability::MonotonicTimestamp),
            cap(DriverCapability::AddFB2Modifiers)
        );
        let info = c.get_crtc(self.crtc).ok();
        let fb_of = |h: framebuffer::Handle| -> Option<FbFacts> {
            let id = u32::from(h);
            match c.get_planar_framebuffer(h) {
                Ok(p) => Some(FbFacts { id, size: p.size(), format: p.pixel_format().to_string(), modifier: p.modifier().map(u64::from), pitch: p.pitches()[0] }),
                Err(_) => c.get_framebuffer(h).ok().map(|f| FbFacts { id, size: f.size(), format: format!("depth {} bpp {}", f.depth(), f.bpp()), modifier: None, pitch: f.pitch() }),
            }
        };
        let crtc_fb = info.as_ref().and_then(|i| i.framebuffer());
        let con = c.get_connector(self.con, false).ok();
        let planes = c
            .plane_handles()
            .unwrap_or_default()
            .into_iter()
            .filter_map(|p| c.get_plane(p).ok())
            .filter_map(|p| {
                let on = p.crtc() == Some(self.crtc);
                let can = c.resource_handles().is_ok_and(|r| r.filter_crtcs(p.possible_crtcs()).contains(&self.crtc));
                let kind = self.prop(p.handle(), "type").map(|(_, n)| n).unwrap_or_default();
                (on || (can && kind == "Primary")).then(|| PlaneFacts {
                    id: u32::from(p.handle()),
                    kind,
                    crtc: p.crtc().map_or(0, u32::from),
                    fb: p.framebuffer().map_or(0, u32::from),
                    rotation: self.prop(p.handle(), "rotation").map(|(v, _)| v),
                    takes: p.formats().contains(&self.format.code()),
                })
            })
            .collect();
        let facts = FlipFacts {
            error: e.to_string(),
            errno: e.raw_os_error().unwrap_or(0),
            driver,
            caps,
            crtc: u32::from(self.crtc),
            format: fourcc_name(self.format.code()),
            mode: self.mode.as_ref().map(mode_facts).unwrap_or_default(),
            crtc_mode: info.as_ref().and_then(|i| i.mode()).map(|m| mode_facts(&m)),
            crtc_fb: crtc_fb.map_or(0, u32::from),
            active: self.prop(self.crtc, "ACTIVE").map(|(v, _)| v != 0),
            connector: con.as_ref().map(|k| format!("{}-{} {:?}", k.interface().as_str(), k.interface_id(), k.state())).unwrap_or_default(),
            dpms: self.prop(self.con, "DPMS").map(|(_, n)| n),
            orientation: self.prop(self.con, "panel orientation").map(|(_, n)| n),
            on: crtc_fb.and_then(fb_of),
            new: fb_of(fb),
            ours: self.ours.iter().map(|&f| u32::from(f)).collect(),
            planes,
            pending: self.flip.pending,
            asked: self.flips_asked,
            done: self.flips_done,
            owed: self.flip.owed,
        };
        if atomic {
            let _ = c.set_client_capability(ClientCapability::Atomic, false);
        }
        let _ = c.set_client_capability(ClientCapability::UniversalPlanes, false);
        facts
    }

    /// A property of a CRTC, plane or connector: its raw value and, for
    /// an enum, the value's name.
    fn prop<H: ResourceHandle>(&self, h: H, name: &str) -> Option<(u64, String)> {
        let card = self.card().ok()?;
        let set = card.get_properties(h).ok()?;
        let found = set.iter().find_map(|(&p, &v)| {
            let info = card.get_property(p).ok()?;
            (info.name().to_bytes() == name.as_bytes()).then(|| {
                let shown = match info.value_type().convert_value(v) {
                    drm::control::property::Value::Enum(Some(e)) => e.name().to_string_lossy().into_owned(),
                    _ => v.to_string(),
                };
                (v, shown)
            })
        });
        found
    }

    /// The frames go to the dumb buffers again (the GPU path gave up):
    /// what they hold is forgotten, so the next frame is copied whole.
    pub fn back_to_dumb(&mut self) {
        self.held.forget(0);
        self.held.forget(1);
        let Some(b) = self.bufs.get(self.held.front) else { return };
        self.shown = b.fb;
        if self.on {
            let _ = self.mode_set(Some(self.shown), self.mode);
        }
    }
}

/// The CRTC to drive the connector with: the one its encoder drives now,
/// else the first of the device's CRTCs (all) that one of its encoders
/// can drive (possible: each encoder's). A connector the client before
/// turned off has no encoder now, and the device's first CRTC may be
/// wired to another connector's encoders only.
pub(crate) fn crtc_for(current: Option<crtc::Handle>, possible: &[Vec<crtc::Handle>], all: &[crtc::Handle]) -> Option<crtc::Handle> {
    current.or_else(|| all.iter().find(|c| possible.iter().any(|p| p.contains(c))).copied())
}

/// Page flips refused in a row: after the first, the CRTC is set to the
/// frame and the next frame flips again (the CRTC another client left
/// may hold state a set rewrites); a second refusal in a row stops them.
#[derive(Debug, Default)]
struct Refused {
    row: u32,
}

impl Refused {
    /// A refusal: whether to go on flipping.
    fn refused(&mut self) -> bool {
        self.row += 1;
        self.row < 2
    }

    fn flipped(&mut self) {
        self.row = 0;
    }
}

/// A framebuffer as the kernel describes it.
#[derive(Clone, Debug, Default, PartialEq)]
struct FbFacts {
    id: u32,
    size: (u32, u32),
    format: String,
    modifier: Option<u64>,
    pitch: u32,
}

/// A plane on the CRTC, or its primary plane.
#[derive(Clone, Debug, Default)]
struct PlaneFacts {
    id: u32,
    kind: String,
    crtc: u32,
    fb: u32,
    rotation: Option<u64>,
    /// Whether it takes the display's format.
    takes: bool,
}

/// What the kernel shows when a page flip fails (Display::flip_facts).
#[derive(Debug, Default)]
struct FlipFacts {
    error: String,
    errno: i32,
    driver: String,
    caps: String,
    crtc: u32,
    /// The format of phone-paint's framebuffers (XR24 unless the plane has none).
    format: String,
    /// The mode phone-paint set, and the CRTC's now (width, height, Hz).
    mode: (u16, u16, u32),
    crtc_mode: Option<(u16, u16, u32)>,
    crtc_fb: u32,
    /// The CRTC's ACTIVE property (atomic drivers).
    active: Option<bool>,
    connector: String,
    dpms: Option<String>,
    orientation: Option<String>,
    /// The framebuffer on the CRTC and the one to flip to.
    on: Option<FbFacts>,
    new: Option<FbFacts>,
    ours: Vec<u32>,
    planes: Vec<PlaneFacts>,
    pending: bool,
    asked: u64,
    done: u64,
    owed: u32,
}

fn mode_facts(m: &Mode) -> (u16, u16, u32) {
    let (w, h) = m.size();
    (w, h, rate_of(m))
}

/// DRM_MODE_ROTATE_90 and _270.
const QUARTER_TURNS: u64 = 0x2 | 0x8;

/// The log's lines for a refused page flip: what the kernel shows, then
/// what in it breaks a rule of a legacy flip (the framebuffer's size and
/// format those of the CRTC's mode and framebuffer, the CRTC on, one flip
/// pending at a time, the primary plane not turned a quarter), or that
/// nothing visible does: then a driver's own check refused it, which the
/// kernel's drm debug log names.
fn describe(f: &FlipFacts) -> Vec<String> {
    let mode = |m: (u16, u16, u32)| format!("{}x{}@{}", m.0, m.1, m.2);
    let fb = |b: &Option<FbFacts>| match b {
        Some(b) => format!("{} {}x{} {} modifier {} pitch {}", b.id, b.size.0, b.size.1, b.format, b.modifier.map_or("none".into(), |m| format!("{m:#x}")), b.pitch),
        None => "none".into(),
    };
    let opt = |v: &Option<String>| v.clone().unwrap_or_else(|| "-".into());
    let mut out = vec![
        format!("{} flipping CRTC {} to framebuffer {}; the kernel shows:", f.error, f.crtc, f.new.as_ref().map_or(0, |b| b.id)),
        format!("driver {}; {}", f.driver, f.caps),
        format!(
            "CRTC {}: mode {} (phone-paint set {}), framebuffer {}, ACTIVE {}",
            f.crtc,
            f.crtc_mode.map_or("none".into(), mode),
            mode(f.mode),
            f.crtc_fb,
            f.active.map_or("-".into(), |a| a.to_string())
        ),
        format!("connector {}, DPMS {}, panel orientation {}", f.connector, opt(&f.dpms), opt(&f.orientation)),
        format!("framebuffer on the CRTC: {}", fb(&f.on)),
        format!("framebuffer to flip to: {}", fb(&f.new)),
    ];
    for p in &f.planes {
        out.push(format!(
            "plane {} {}: CRTC {}, framebuffer {}, rotation {}, {} {}",
            p.id,
            if p.kind.is_empty() { "?" } else { &p.kind },
            p.crtc,
            p.fb,
            p.rotation.map_or("-".into(), |r| format!("{r:#x}")),
            f.format,
            if p.takes { "yes" } else { "no" }
        ));
    }
    out.push(format!("flips: {} asked, {} completed, {} given up on and owed their events, one pending: {}", f.asked, f.done, f.owed, if f.pending { "yes" } else { "no" }));
    let mut why = Vec::new();
    if f.errno == libc::EBUSY {
        why.push(format!("a flip was still pending: the kernel takes one at a time, and its event came later than {} ms", SETTLE.as_millis()));
    }
    if f.active == Some(false) || f.crtc_mode.is_none() {
        why.push("the CRTC is off: the kernel refuses a flip with an event on a CRTC that is off".into());
    }
    if let Some(m) = f.crtc_mode.filter(|&m| m != f.mode) {
        why.push(format!("the CRTC runs {}, not the {} phone-paint set: another client changed it", mode(m), mode(f.mode)));
    }
    if let (Some(b), Some(m)) = (&f.new, f.crtc_mode) {
        if b.size != (u32::from(m.0), u32::from(m.1)) {
            why.push(format!("the framebuffer is {}x{}, the mode {}x{}: a flip keeps the mode's size", b.size.0, b.size.1, m.0, m.1));
        }
    }
    if let (Some(a), Some(b)) = (&f.on, &f.new) {
        if a.format != b.format {
            why.push(format!("the CRTC shows {} and the framebuffer is {}: a flip cannot change the format", a.format, b.format));
        }
    }
    if f.crtc_fb != 0 && !f.ours.contains(&f.crtc_fb) {
        why.push(format!("the CRTC shows framebuffer {}, none of phone-paint's: another client set it", f.crtc_fb));
    }
    for p in f.planes.iter().filter(|p| p.kind == "Primary") {
        if p.rotation.is_some_and(|r| r & QUARTER_TURNS != 0) {
            why.push(format!("primary plane {} is turned a quarter (rotation {:#x}, left by the client before): the kernel checks the framebuffer against the mode turned", p.id, p.rotation.unwrap_or(0)));
        }
        if p.crtc != 0 && p.crtc != f.crtc {
            why.push(format!("primary plane {} is on CRTC {}: a flip may not move it", p.id, p.crtc));
        }
        if !p.takes {
            why.push(format!("primary plane {} does not take {}, the format of phone-paint's framebuffers", p.id, f.format));
        }
    }
    if f.dpms.as_deref() == Some("Off") {
        why.push("the connector's DPMS is Off".into());
    }
    if why.is_empty() {
        why.push("nothing here breaks a rule of a legacy flip: a check of the driver's own refused it; drm.debug=0x14 makes the kernel log which (47-6t-checklist-part1.md §14.4)".into());
    }
    out.extend(why.into_iter().map(|w| format!("likely: {w}")));
    for p in f.planes.iter().filter(|p| p.kind != "Primary" && p.crtc == f.crtc && p.fb != 0) {
        out.push(format!("also: plane {} ({}) is on over the frames, left by the client before", p.id, if p.kind.is_empty() { "?" } else { &p.kind }));
    }
    out
}

/// The part of the screen a frame changed: columns x0..x1, rows y0..y1.
#[derive(Debug, PartialEq, Clone, Copy)]
pub struct Rect {
    pub x0: usize,
    pub y0: usize,
    pub x1: usize,
    pub y1: usize,
}

/// The bounding box of the pixels that differ between two frames of the
/// same size (4 bytes a pixel, `width` pixels a row); all of `cur` when
/// there is no previous frame, None when nothing changed.
pub fn damage(prev: &[u8], cur: &[u8], width: usize, height: usize) -> Option<Rect> {
    if width == 0 || height == 0 {
        return None;
    }
    if prev.len() != cur.len() {
        return Some(Rect { x0: 0, y0: 0, x1: width, y1: height });
    }
    let row = width * 4;
    let mut r: Option<Rect> = None;
    for y in 0..height {
        let (a, b) = (&prev[y * row..(y + 1) * row], &cur[y * row..(y + 1) * row]);
        if a == b {
            continue;
        }
        let first = first_unlike(a, b).map_or(0, |i| i / 4);
        let last = last_unlike(a, b).map_or(width - 1, |i| i / 4);
        r = Some(match r {
            None => Rect { x0: first, y0: y, x1: last + 1, y1: y + 1 },
            Some(r) => Rect { x0: r.x0.min(first), y0: r.y0, x1: r.x1.max(last + 1), y1: y + 1 },
        });
    }
    r
}

/// Bytes compared at once, as one slice, before the byte that differs is
/// looked for.
const RUN: usize = 64;

/// The first byte where two slices of a length differ.
fn first_unlike(a: &[u8], b: &[u8]) -> Option<usize> {
    let mut i = 0;
    while i + RUN <= a.len() && a[i..i + RUN] == b[i..i + RUN] {
        i += RUN;
    }
    (i..a.len()).find(|&j| a[j] != b[j])
}

/// The last byte where two slices of a length differ.
fn last_unlike(a: &[u8], b: &[u8]) -> Option<usize> {
    let mut i = a.len();
    while i >= RUN && a[i - RUN..i] == b[i - RUN..i] {
        i -= RUN;
    }
    (0..i).rev().find(|&j| a[j] != b[j])
}

fn named(k: KeyCode) -> Option<&'static str> {
    Some(match k {
        KeyCode::KEY_UP => "up",
        KeyCode::KEY_DOWN => "down",
        KeyCode::KEY_LEFT => "left",
        KeyCode::KEY_RIGHT => "right",
        KeyCode::KEY_ENTER | KeyCode::KEY_KPENTER => "enter",
        KeyCode::KEY_ESC => "esc",
        KeyCode::KEY_TAB | KeyCode::KEY_F1 => "tab",
        KeyCode::KEY_BACKSPACE => "backspace",
        KeyCode::KEY_F2 => "f2",
        KeyCode::KEY_F3 => "f3",
        KeyCode::KEY_F4 => "f4",
        KeyCode::KEY_F5 => "call",
        KeyCode::KEY_F6 => "ime",
        KeyCode::KEY_F7 => "sym",
        KeyCode::KEY_VOLUMEDOWN | KeyCode::KEY_F8 => "voldown",
        KeyCode::KEY_VOLUMEUP | KeyCode::KEY_F9 => "volup",
        KeyCode::KEY_PLAYPAUSE | KeyCode::KEY_PLAYCD | KeyCode::KEY_PAUSECD | KeyCode::KEY_F10 => "playpause",
        KeyCode::KEY_PREVIOUSSONG | KeyCode::KEY_F11 => "previous",
        KeyCode::KEY_NEXTSONG | KeyCode::KEY_F12 => "next",
        // A PC keyboard's editing keys (a phone's are Fn + arrows, Shift +
        // Backspace).
        KeyCode::KEY_HOME => "first",
        KeyCode::KEY_END => "last",
        KeyCode::KEY_PAGEUP => "pageup",
        KeyCode::KEY_PAGEDOWN => "pagedown",
        KeyCode::KEY_DELETE => "delete",
        _ => return None,
    })
}

/// The key a step of PHONE_PAINT_PLAY names (play.rs): a named key (as
/// `named` names it) or one character, a 9-key pad's digits, * and # its
/// own codes, the rest a US layout's.
pub fn play_code(name: &str) -> Option<KeyCode> {
    use KeyCode as K;
    const NAMED: &[KeyCode] = &[
        K::KEY_UP, K::KEY_DOWN, K::KEY_LEFT, K::KEY_RIGHT, K::KEY_ENTER, K::KEY_ESC, K::KEY_TAB, K::KEY_BACKSPACE,
        K::KEY_F2, K::KEY_F3, K::KEY_F4, K::KEY_F5, K::KEY_F6, K::KEY_F7, K::KEY_HOME, K::KEY_END, K::KEY_PAGEUP, K::KEY_PAGEDOWN, K::KEY_DELETE,
    ];
    if let Some(&k) = NAMED.iter().find(|&&k| named(k) == Some(name)) {
        return Some(k);
    }
    let mut cs = name.chars();
    let (Some(c), None) = (cs.next(), cs.next()) else { return None };
    const PAD: [KeyCode; 10] = [K::KEY_NUMERIC_0, K::KEY_NUMERIC_1, K::KEY_NUMERIC_2, K::KEY_NUMERIC_3, K::KEY_NUMERIC_4, K::KEY_NUMERIC_5, K::KEY_NUMERIC_6, K::KEY_NUMERIC_7, K::KEY_NUMERIC_8, K::KEY_NUMERIC_9];
    match c {
        '0'..='9' => Some(PAD[c as usize - '0' as usize]),
        '*' => Some(K::KEY_NUMERIC_STAR),
        '#' => Some(K::KEY_NUMERIC_POUND),
        _ => (0..0x100).map(KeyCode::new).find(|&k| text(k, false) == Some(c)),
    }
}

/// The power key's message once it was down for held: a long press from
/// long (the shell's power_long) on, with how long it was down. A short
/// press goes on release, not on the press: the shell turns the screen off
/// on a press, which a hold must not do.
fn power_key(held: Duration, long: Duration) -> serde_json::Value {
    let ms = held.as_millis() as u64;
    if held >= long {
        serde_json::json!({"t": "key", "key": "power", "text": "", "long": true, "ms": ms})
    } else {
        serde_json::json!({"t": "key", "key": "power", "text": "", "ms": ms})
    }
}

/// The power key gone down, ago before it was read (the keys message's
/// power_down).
fn power_down(ago: Duration) -> serde_json::Value {
    serde_json::json!({"t": "key", "key": "power", "text": "", "down": true, "ms": ago.as_millis() as u64})
}

/// m with when the event it goes on was (`at`, CLOCK_MONOTONIC in
/// microseconds), on every key message: the kernel's stamp of the key's
/// event where it gave one (perf::event_time), or when this renderer's
/// timer made it. The shell times the key by it, not by when the message
/// reached its loop: the power key's bursts (the SOS, the double press),
/// the end key's double press where it is the power key.
pub fn dated(mut m: serde_json::Value, at: Duration) -> serde_json::Value {
    m["at"] = serde_json::json!(at.as_micros() as u64);
    m
}

/// The moment an event's stamp names, on Instant's clock (CLOCK_MONOTONIC
/// both); now for a stamp taken at the read.
fn stamped(stamp: crate::perf::Stamp, now: Instant) -> Instant {
    now.checked_sub(crate::perf::mono().saturating_sub(stamp.at)).unwrap_or(now)
}

/// The power key while it is down. Most boards' power key (gpio-keys)
/// does not autorepeat, so the long press is due from the renderer's own
/// timer (`due`, the key loop's poll timeout) as much as from a repeat,
/// whichever comes first; a short press still goes on release. The long
/// press goes only while the kernel has the key down too: a release this
/// renderer did not see (a device opened again, its buffer overrun) makes
/// it the short press it was, not the power menu. A press after a lost
/// release starts over, so the key is never held for good.
#[derive(Default)]
struct PowerKey {
    since: Option<Instant>,
    sent: bool,
}

impl PowerKey {
    fn press(&mut self, now: Instant) {
        self.since = Some(now);
        self.sent = false;
    }

    /// A repeat, or the timer running out: the long press, once, while
    /// down (the kernel's word, None where it cannot say) has the key down.
    fn held(&mut self, now: Instant, long: Duration, down: impl FnOnce() -> Option<bool>) -> Option<serde_json::Value> {
        let since = self.since?;
        if self.sent || now.duration_since(since) < long {
            return None;
        }
        if down() == Some(false) {
            self.since = None;
            return Some(serde_json::json!({"t": "key", "key": "power", "text": ""}));
        }
        self.sent = true;
        Some(power_key(now.duration_since(since), long))
    }

    fn release(&mut self, now: Instant, long: Duration) -> Option<serde_json::Value> {
        let since = self.since.take()?;
        (!self.sent).then(|| power_key(now.duration_since(since), long))
    }

    /// How long until the long press is due, while the key is down and it
    /// has not gone.
    fn due(&self, now: Instant, long: Duration) -> Option<Duration> {
        let since = self.since.filter(|_| !self.sent)?;
        Some(long.saturating_sub(now.duration_since(since)))
    }

    /// An event of the key (evdev's value) the kernel stamped at, read
    /// now: what goes to the shell. With power_down the press goes too,
    /// and the hold counts from the kernel's times: the press that woke
    /// the phone is read after the thaw, by when it was down for much of
    /// the hold.
    fn event(&mut self, value: i32, at: Instant, now: Instant, t: &Timing) -> Option<serde_json::Value> {
        let late = now.duration_since(at);
        let at = if t.power_down { at } else { now };
        match value {
            1 => {
                self.press(at);
                match late.as_millis() {
                    ms if ms >= 50 => log_line(&mut std::io::stderr(), &format!("phone-paint: power key down ({ms} ms before it was read)")),
                    _ => power_log("down", None),
                }
                t.power_down.then(|| power_down(now.duration_since(at)))
            }
            2 => {
                let m = self.held(at, t.power_long, || Some(true));
                if let Some(m) = &m {
                    power_log("repeating", Some(m));
                }
                m
            }
            _ => {
                let m = self.release(at, t.power_long);
                power_log("up", m.as_ref());
                m
            }
        }
    }
}

/// A line on the renderer's log for what the power key did: down, up and
/// what went to the shell (the journal keeps the sequence, docs/47 §14.10).
fn power_log(event: &str, sent: Option<&serde_json::Value>) {
    log_line(&mut std::io::stderr(), &power_line(event, sent));
}

fn power_line(event: &str, sent: Option<&serde_json::Value>) -> String {
    match sent {
        Some(m) if m["long"] == serde_json::json!(true) => format!("phone-paint: power key {event}: long press ({} ms)", m["ms"]),
        Some(m) if m["ms"].is_null() => format!("phone-paint: power key {event}: short press (the kernel has it up: its release was lost)"),
        Some(m) => format!("phone-paint: power key {event}: short press ({} ms)", m["ms"]),
        None => format!("phone-paint: power key {event}"),
    }
}

/// A line and its newline in one write. phone-charger's log shares the
/// renderer's stderr stream, and eprintln! writes its pieces one by one:
/// a line of the charger's could land between them (r172's QEMU charger
/// test, "phone-paint: power key phone-charger: power key: down ...").
fn log_line(w: &mut impl std::io::Write, line: &str) {
    let _ = w.write_all(format!("{line}\n").as_bytes());
}

/// Waits for the device to have events, at most timeout; false when the
/// time ran out first.
fn readable(fd: std::os::fd::RawFd, timeout: Duration) -> bool {
    let mut p = libc::pollfd { fd, events: libc::POLLIN, revents: 0 };
    let ms = timeout.as_micros().div_ceil(1000).min(i32::MAX as u128) as i32;
    // SAFETY: one pollfd on the stack, valid for the call.
    unsafe { libc::poll(&mut p, 1, ms) > 0 }
}

/// The character of a key on a US layout.
fn text(k: KeyCode, shift: bool) -> Option<char> {
    const LETTERS: &[(KeyCode, char)] = &[
        (KeyCode::KEY_A, 'a'), (KeyCode::KEY_B, 'b'), (KeyCode::KEY_C, 'c'), (KeyCode::KEY_D, 'd'),
        (KeyCode::KEY_E, 'e'), (KeyCode::KEY_F, 'f'), (KeyCode::KEY_G, 'g'), (KeyCode::KEY_H, 'h'),
        (KeyCode::KEY_I, 'i'), (KeyCode::KEY_J, 'j'), (KeyCode::KEY_K, 'k'), (KeyCode::KEY_L, 'l'),
        (KeyCode::KEY_M, 'm'), (KeyCode::KEY_N, 'n'), (KeyCode::KEY_O, 'o'), (KeyCode::KEY_P, 'p'),
        (KeyCode::KEY_Q, 'q'), (KeyCode::KEY_R, 'r'), (KeyCode::KEY_S, 's'), (KeyCode::KEY_T, 't'),
        (KeyCode::KEY_U, 'u'), (KeyCode::KEY_V, 'v'), (KeyCode::KEY_W, 'w'), (KeyCode::KEY_X, 'x'),
        (KeyCode::KEY_Y, 'y'), (KeyCode::KEY_Z, 'z'),
    ];
    const ROW: &[(KeyCode, char, char)] = &[
        (KeyCode::KEY_1, '1', '!'), (KeyCode::KEY_2, '2', '@'), (KeyCode::KEY_3, '3', '#'), (KeyCode::KEY_4, '4', '$'),
        (KeyCode::KEY_5, '5', '%'), (KeyCode::KEY_6, '6', '^'), (KeyCode::KEY_7, '7', '&'), (KeyCode::KEY_8, '8', '*'),
        (KeyCode::KEY_9, '9', '('), (KeyCode::KEY_0, '0', ')'), (KeyCode::KEY_MINUS, '-', '_'),
        (KeyCode::KEY_EQUAL, '=', '+'), (KeyCode::KEY_COMMA, ',', '<'), (KeyCode::KEY_DOT, '.', '>'),
        (KeyCode::KEY_SLASH, '/', '?'), (KeyCode::KEY_SEMICOLON, ';', ':'), (KeyCode::KEY_APOSTROPHE, '\'', '"'),
        (KeyCode::KEY_LEFTBRACE, '[', '{'), (KeyCode::KEY_RIGHTBRACE, ']', '}'), (KeyCode::KEY_BACKSLASH, '\\', '|'),
        (KeyCode::KEY_GRAVE, '`', '~'), (KeyCode::KEY_SPACE, ' ', ' '),
        (KeyCode::KEY_KP0, '0', '0'), (KeyCode::KEY_KP1, '1', '1'), (KeyCode::KEY_KP2, '2', '2'),
        (KeyCode::KEY_KP3, '3', '3'), (KeyCode::KEY_KP4, '4', '4'), (KeyCode::KEY_KP5, '5', '5'),
        (KeyCode::KEY_KP6, '6', '6'), (KeyCode::KEY_KP7, '7', '7'), (KeyCode::KEY_KP8, '8', '8'),
        (KeyCode::KEY_KP9, '9', '9'), (KeyCode::KEY_KPASTERISK, '*', '*'), (KeyCode::KEY_KPDOT, '.', '.'),
        (KeyCode::KEY_KPPLUS, '+', '+'), (KeyCode::KEY_KPMINUS, '-', '-'), (KeyCode::KEY_KPSLASH, '/', '/'),
        // A phone keypad's own codes (a 9-key pad scanned by TCA8418, 24-sku-framework.md).
        (KeyCode::KEY_NUMERIC_0, '0', '0'), (KeyCode::KEY_NUMERIC_1, '1', '1'), (KeyCode::KEY_NUMERIC_2, '2', '2'),
        (KeyCode::KEY_NUMERIC_3, '3', '3'), (KeyCode::KEY_NUMERIC_4, '4', '4'), (KeyCode::KEY_NUMERIC_5, '5', '5'),
        (KeyCode::KEY_NUMERIC_6, '6', '6'), (KeyCode::KEY_NUMERIC_7, '7', '7'), (KeyCode::KEY_NUMERIC_8, '8', '8'),
        (KeyCode::KEY_NUMERIC_9, '9', '9'), (KeyCode::KEY_NUMERIC_STAR, '*', '*'), (KeyCode::KEY_NUMERIC_POUND, '#', '#'),
    ];
    if let Some(&(_, c)) = LETTERS.iter().find(|(kc, _)| *kc == k) {
        return Some(if shift { c.to_ascii_uppercase() } else { c });
    }
    ROW.iter().find(|(kc, _, _)| *kc == k).map(|&(_, a, b)| if shift { b } else { a })
}

/// A key with a second legend on a phone's keyboard: it types its letter at
/// the press and does not repeat; held for the long press, it asks the
/// shell to replace the letter with the second legend (the shell knows the
/// field).
#[derive(Default)]
struct LetterHold {
    held: Option<(KeyCode, char, Instant, bool)>,
}

impl LetterHold {
    /// A press (1), repeat (2) or release (0) of `code`, which types `ch`:
    /// the message to send, if any.
    fn event(&mut self, code: KeyCode, ch: char, value: i32, now: Instant, long: Duration) -> Option<serde_json::Value> {
        match value {
            1 => {
                self.held = Some((code, ch, now, false));
                Some(serde_json::json!({"t": "key", "key": "", "text": ch.to_string()}))
            }
            2 if self.held.is_some_and(|h| h.0 == code) => self.tick(now, long),
            2 => None,
            _ => {
                self.held = None;
                None
            }
        }
    }

    /// The key still down: its long press, once it is due.
    fn tick(&mut self, now: Instant, long: Duration) -> Option<serde_json::Value> {
        let (_, ch, since, sent) = self.held.as_mut()?;
        if *sent || now.duration_since(*since) < long {
            return None;
        }
        *sent = true;
        Some(serde_json::json!({"t": "key", "key": "", "text": ch.to_string(), "long": true, "retype": true}))
    }
}

/// Reads the keyboards, mice and touchscreens the input opener delivers,
/// as they come (input.rs), and reports their keys to the shell through
/// send, and each device arriving and leaving, with whether it can press
/// OK (a touchscreen can: its taps choose); a touchscreen's finger goes to
/// the main loop, placed on the frame by touch (touch.rs). The sound
/// switch and the lid are no input devices to the shell: their positions
/// go to it (sound_switch.rs, lid.rs). A keyboard types as the 9-key pad
/// by nine_key_pad; its keys say whether it is a full keyboard beside the
/// pad by full_keyboard.
#[allow(clippy::too_many_arguments)]
pub fn read_inputs(sock: std::os::fd::OwnedFd, nine_key: bool, own_keypad: bool, layer: HashMap<String, String>, ctrl: String, keymap: HashMap<u16, u16>, touch: Option<crate::touch::Place>, send: fn(&serde_json::Value), events: Sender<Event>, timing: &'static KeyTiming) {
    let chord = ctrl_chord(&ctrl);
    std::thread::spawn(move || {
        // Each device's number, which its keys carry ("dev").
        let mut n = 0u32;
        while let Some((dev, kind)) = crate::input::recv(&sock) {
            match kind {
                crate::input::Kind::SoundSwitch => {
                    std::thread::spawn(move || crate::sound_switch::switch_loop(dev, send));
                    continue;
                }
                crate::input::Kind::Lid => {
                    std::thread::spawn(move || crate::lid::lid_loop(dev, send));
                    continue;
                }
                _ => {}
            }
            let place = match (kind, touch) {
                (crate::input::Kind::Touchscreen, None) => continue,
                (_, place) => place,
            };
            let name = dev.name().unwrap_or("").to_string();
            let ok = kind == crate::input::Kind::Touchscreen || dev.supported_keys().is_some_and(|k| crate::input::presses_ok(|c| k.contains(c), &keymap));
            n += 1;
            let (id, bus) = (n, crate::input::bus(dev.input_id().bus_type()));
            send(&serde_json::json!({"t": "input", "name": name, "kind": kind.name(), "added": true, "ok": ok, "id": id, "bus": bus}));
            let layer = layer.clone();
            let keymap = keymap.clone();
            let events = events.clone();
            let chord = chord.clone();
            let (pad, full) = (nine_key_pad(nine_key, own_keypad, bus), full_keyboard(nine_key, own_keypad, bus));
            std::thread::spawn(move || {
                match (kind, place) {
                    (crate::input::Kind::Touchscreen, Some(place)) => crate::touch::touch_loop(dev, id, place, &events),
                    _ => key_loop(Evdev::new(dev), id, pad, full, &layer, &keymap, chord.as_deref(), send, &events, timing),
                }
                send(&serde_json::json!({"t": "input", "name": name, "kind": kind.name(), "added": false, "ok": ok, "id": id, "bus": bus}));
            });
        }
    });
}

/// Whether a keyboard on bus (input::bus) types as the 9-key pad on a
/// 9-key phone (nine_key): the phone's own keys do. A USB or Bluetooth
/// keyboard does where it stands in for the pad, on a phone without a
/// keypad of its own (own_keypad false: the emulator's keyboard, a whole
/// phone's); beside the phone's own keypad it is a keyboard, as on a
/// keyboard phone: Shift with the arrows selects, its Backspace, Sym and
/// Fn are a keyboard's, its digits go as they go down.
fn nine_key_pad(nine_key: bool, own_keypad: bool, bus: &str) -> bool {
    nine_key && (bus.is_empty() || !own_keypad)
}

/// Whether a keyboard on bus is a full keyboard beside the 9-key pad of a
/// 9-key phone, which every key it sends says ("full"): the Shell's input
/// method takes its keys as a keyboard phone's, the pad's as the pad's.
fn full_keyboard(nine_key: bool, own_keypad: bool, bus: &str) -> bool {
    nine_key && !nine_key_pad(nine_key, own_keypad, bus)
}

/// The key that, pressed with Fn, is Ctrl for the next key on a keyboard
/// without a Ctrl key: the keyboard configuration's ctrl, "fn+<key>" (the
/// E71's Fn + Chr is "fn+sym").
fn ctrl_chord(ctrl: &str) -> Option<String> {
    ctrl.strip_prefix("fn+").filter(|k| !k.is_empty()).map(str::to_string)
}

/// What a key does with Ctrl: the editing shortcuts, and Ctrl+Space the
/// input mode (Chinese / English).
fn ctrl_key(ch: char) -> Option<&'static str> {
    Some(match ch.to_ascii_lowercase() {
        'c' => "copy",
        'x' => "cut",
        'v' => "paste",
        'a' => "selectall",
        'z' => "undo",
        ' ' => "ime",
        _ => return None,
    })
}

/// An arrow with Fn: Home, End, Page Up and Page Down (the shell's first,
/// last, pageup, pagedown).
fn fn_arrow(name: &str) -> &str {
    match name {
        "left" => "first",
        "right" => "last",
        "up" => "pageup",
        "down" => "pagedown",
        other => other,
    }
}

/// Chr (the Sym key) as on the E71: tapped alone, the symbol table (sent
/// when it is let go); held with a key, that key's variants, which the
/// shell has: each press says how many times in a row this key was
/// pressed (é, then è in its place, ...).
#[derive(Default)]
struct ChrKey {
    down: bool,
    used: bool,
    last: Option<KeyCode>,
    count: u32,
}

impl ChrKey {
    fn press(&mut self) {
        *self = ChrKey { down: true, ..ChrKey::default() };
    }

    /// Let go: the symbol table, when no key went with it.
    fn release(&mut self) -> Option<serde_json::Value> {
        let tap = self.down && !self.used;
        self.down = false;
        tap.then(|| serde_json::json!({"t": "key", "key": "sym", "text": ""}))
    }

    /// A character key pressed while Chr is down.
    fn typed(&mut self, code: KeyCode, ch: char) -> serde_json::Value {
        self.used = true;
        self.count = if self.last == Some(code) { self.count + 1 } else { 1 };
        self.last = Some(code);
        serde_json::json!({"t": "key", "key": "", "text": ch.to_string(), "chr": self.count})
    }
}

/// Backspace held, off the 9-key pad: from the long press on its repeats
/// are long presses, which delete a word each (the 9-key pad's C key keeps
/// its repeats).
#[derive(Default)]
struct Backspace {
    since: Option<Instant>,
}

impl Backspace {
    fn event(&mut self, value: i32, now: Instant, long: Duration) -> Option<serde_json::Value> {
        match value {
            1 => self.since = Some(now),
            2 => {
                if self.since.is_some_and(|s| now.duration_since(s) >= long) {
                    return Some(serde_json::json!({"t": "key", "key": "backspace", "text": "", "long": true}));
                }
            }
            _ => {
                self.since = None;
                return None;
            }
        }
        Some(serde_json::json!({"t": "key", "key": "backspace", "text": ""}))
    }
}

/// The character a key types with Fn held: its second legend, if it has one.
fn fn_char(layer: &HashMap<String, String>, ch: char) -> Option<char> {
    layer.get(&ch.to_ascii_lowercase().to_string()).and_then(|s| s.chars().next())
}

/// Two taps of Fn this close lock it (Nokia's "press the function key twice
/// quickly").
const DOUBLE_TAP: Duration = Duration::from_millis(500);

#[derive(Clone, Copy, Debug, Default, PartialEq)]
enum FnMode {
    #[default]
    Off,
    Once,
    Lock,
}

impl FnMode {
    /// The key name the shell knows the mode of the modifier `name` (fn,
    /// shift) by: its status bar shows it.
    fn message(self, name: &str) -> serde_json::Value {
        let mode = match self {
            FnMode::Off => "off",
            FnMode::Once => "once",
            FnMode::Lock => "lock",
        };
        serde_json::json!({"t": "key", "key": format!("{name}-{mode}"), "text": ""})
    }
}

/// The Fn key as on Nokia's QWERTY phones: held, the keys type their second
/// legend; tapped alone, the next key does; tapped twice quickly, every key
/// does until it is tapped again. Shift works the same way on those
/// phones: a capital for the next letter, or caps lock.
#[derive(Default)]
struct FnKey {
    held: bool,
    used: bool,
    mode: FnMode,
    tapped: Option<Instant>,
}

impl FnKey {
    /// Fn went down or up: the new mode, when a tap changed it.
    fn key(&mut self, down: bool, now: Instant) -> Option<FnMode> {
        if down {
            self.held = true;
            self.used = false;
            return None;
        }
        self.held = false;
        if self.used {
            return None;
        }
        let quick = self.tapped.is_some_and(|t| now.duration_since(t) <= DOUBLE_TAP);
        self.mode = match self.mode {
            FnMode::Off => FnMode::Once,
            FnMode::Once if quick => FnMode::Lock,
            FnMode::Once | FnMode::Lock => FnMode::Off,
        };
        self.tapped = Some(now);
        Some(self.mode)
    }

    /// Another key went down while this one is held: letting go is no tap.
    fn typed_if_held(&mut self) {
        if self.held {
            self.used = true;
        }
    }

    /// A character key went down: whether it types its second legend, and
    /// the new mode when the tap was for this key only.
    fn typed(&mut self) -> (bool, Option<FnMode>) {
        if self.held {
            self.used = true;
            return (true, None);
        }
        match self.mode {
            FnMode::Once => {
                self.mode = FnMode::Off;
                (true, Some(FnMode::Off))
            }
            FnMode::Lock => (true, None),
            FnMode::Off => (false, None),
        }
    }
}

/// The renderer sees every screen, payment codes included, and decodes
/// images from app packages, so after opening the panel and the keyboards it
/// gives up everything else: no network (an empty network namespace), no
/// root (user nobody, no groups), no way back (no_new_privs), and with
/// Landlock no files but fonts and icons. Must run while the process is
/// single-threaded. Returns the sandbox features in force (none when not
/// started as root). The signal the shell asked for at its own end
/// (Pdeathsig) holds after it: becoming nobody clears it.
pub fn drop_privileges(reads: &Reads) -> Result<Vec<&'static str>, String> {
    const NOBODY: libc::uid_t = 65534;
    let err = |what: &str| format!("{what}: {}", std::io::Error::last_os_error());
    // SAFETY: plain system calls on the calling (only) thread.
    unsafe {
        if libc::geteuid() != 0 {
            return Ok(Vec::new());
        }
        let parent = libc::getppid();
        let mut death: libc::c_int = 0;
        libc::prctl(libc::PR_GET_PDEATHSIG, &mut death as *mut libc::c_int);
        if libc::unshare(libc::CLONE_NEWNET) != 0 {
            return Err(err("unshare(CLONE_NEWNET)"));
        }
        if libc::setgroups(0, std::ptr::null()) != 0 {
            return Err(err("setgroups"));
        }
        if libc::setgid(NOBODY) != 0 || libc::setuid(NOBODY) != 0 {
            return Err(err("setuid nobody"));
        }
        if libc::prctl(libc::PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0) != 0 {
            return Err(err("no_new_privs"));
        }
        if libc::setuid(0) == 0 {
            return Err("could become root again".into());
        }
        if death != 0 && !crate::input::die_with(death, parent) {
            return Err("the shell that started it is gone".into());
        }
    }
    let mut got = vec!["sandboxed"];
    if restrict_files(reads)? {
        got.push("landlock");
    }
    // Check from the outside view: no secrets, no network, and with Landlock
    // not even world-readable files outside the allowed trees.
    if std::fs::File::open("/etc/shadow").is_ok() {
        return Err("can still read /etc/shadow".into());
    }
    if got.contains(&"landlock") && std::fs::File::open("/etc/passwd").is_ok() {
        return Err("Landlock does not hold: /etc/passwd is readable".into());
    }
    if std::net::TcpStream::connect_timeout(&"127.0.0.1:22".parse().unwrap(), Duration::from_millis(300)).is_ok() {
        return Err("can still reach the network".into());
    }
    crate::seccomp::apply()?;
    got.push("seccomp");
    Ok(got)
}

/// What Landlock leaves the renderer: trees it may read (files and
/// directories under them) and directories it may only list.
#[derive(Debug, Default, PartialEq)]
pub struct Reads {
    pub trees: Vec<String>,
    pub lists: Vec<String>,
}

impl Reads {
    /// The fonts and system icons (/usr), installed apps' icons and
    /// PHONE_RENDERER_READ's; `gpu`: the DRM nodes the GPU path renders on.
    pub fn renderer(gpu: &[&crate::node::Info]) -> Reads {
        Reads::with(std::env::var("PHONE_RENDERER_READ").ok().as_deref(), gpu)
    }

    /// With `gpu`, also what libdrm's drmGetDevice2 reads to find the
    /// nodes' device: EGL takes no GPU without it (42-gpu-rendering.md §4).
    /// It lists /dev/dri and reads the device's uevent through
    /// /sys/dev/char, which resolves to the device's directory.
    fn with(extra: Option<&str>, gpu: &[&crate::node::Info]) -> Reads {
        let mut trees = vec!["/usr".to_string(), "/var/lib/phone/packages".to_string()];
        trees.extend(extra.unwrap_or("").split(':').filter(|p| !p.is_empty()).map(String::from));
        let mut lists = Vec::new();
        if !gpu.is_empty() {
            lists.push("/dev/dri".to_string());
        }
        for n in gpu {
            if !n.device.is_empty() && !trees.contains(&n.device) {
                trees.push(n.device.clone());
            }
        }
        Reads { trees, lists }
    }
}

/// Read-only access to `reads`; nothing else, and no writes. The display
/// and keyboards are already open. Returns false on kernels without
/// Landlock.
pub fn restrict_files(reads: &Reads) -> Result<bool, String> {
    use landlock::{path_beneath_rules, Access, AccessFs, Ruleset, RulesetAttr, RulesetCreatedAttr, RulesetStatus, ABI};
    let abi = ABI::V3;
    let status = Ruleset::default()
        .handle_access(AccessFs::from_all(abi))
        .map_err(s)?
        .create()
        .map_err(s)?
        .add_rules(path_beneath_rules(&reads.trees, AccessFs::from_read(abi)))
        .map_err(s)?
        .add_rules(path_beneath_rules(&reads.lists, AccessFs::ReadDir))
        .map_err(s)?
        .restrict_self()
        .map_err(s)?;
    Ok(status.ruleset != RulesetStatus::NotEnforced)
}

/// A keyboard's keys as the shell gets them (the power key and the mouse
/// aside): Fn and Shift held, tapped or locked, the second legends, Chr,
/// Ctrl or the chord that stands in for it, the editing combinations, the
/// 9-key pad's long presses.
pub struct Keyboard<'a> {
    nine_key: bool,
    layer: &'a HashMap<String, String>,
    // The key that is Ctrl for the next one with Fn (the configuration's).
    chord: Option<&'a str>,
    ctrl: bool,
    ctrl_next: bool,
    chr: ChrKey,
    backspace: Backspace,
    // The key whose press Ctrl or Chr took: its repeats and release too.
    taken: Option<KeyCode>,
    fn_key: FnKey,
    // Plain held Shift where the keyboard is not a phone's (no Fn layer).
    shift_key: FnKey,
    shift_held: bool,
    // Whether the character key down types its second legend (its repeats
    // too), and a capital (sticky Shift).
    second: bool,
    capital: bool,
    letter_held: LetterHold,
    // The end key since it went down, and whether its long press went.
    end_held: Option<(Instant, bool)>,
    // A 9-key digit, * or # being held: sent on release, or as a long press.
    held: Option<(char, Instant, bool)>,
    // OK held while a long OK means something (Timing::ok_long): sent on
    // release, or as a long press; and whether that went.
    ok_held: Option<(Instant, bool)>,
    // Ctrl and Alt held, whether a key went with them (sticky keys: a tap
    // is for the next key), and Alt tapped for the next one: Alt + a key
    // is that key held (as in a terminal).
    ctrl_used: bool,
    alt: bool,
    alt_used: bool,
    alt_next: bool,
    // The volume keys down, one pressed alone whose press waits for the
    // other (VOLUME_CHORD), and both pressed together.
    vol: [bool; 2],
    vol_wait: Option<(KeyCode, Instant)>,
    both: Option<Pair>,
    // The long press and sticky keys (Settings › Accessibility).
    timing: Timing,
}

/// Which volume key a key is, if one (F8 and F9 on a PC keyboard).
fn volume(code: KeyCode) -> Option<usize> {
    match code {
        KeyCode::KEY_VOLUMEDOWN | KeyCode::KEY_F8 => Some(0),
        KeyCode::KEY_VOLUMEUP | KeyCode::KEY_F9 => Some(1),
        _ => None,
    }
}

/// How long a volume key pressed alone waits for the other before it steps
/// the volume: two pressed within it are a pair (Android's chord window,
/// KeyCombinationManager's COMBINE_KEY_DELAY_MILLIS).
const VOLUME_CHORD: Duration = Duration::from_millis(150);

/// How long both volume keys are held for the accessibility shortcut
/// (Android's ViewConfiguration A11Y_SHORTCUT_KEY_TIMEOUT): a squeeze across
/// the rocker presses both for a moment.
const A11Y_HOLD: Duration = Duration::from_secs(3);

/// Both volume keys pressed together: since when, and whether the screen
/// reader's long press and the shortcut went (both once let go of one).
#[derive(Clone, Copy)]
struct Pair {
    since: Instant,
    long: bool,
    shortcut: bool,
}

impl<'a> Keyboard<'a> {
    pub fn new(nine_key: bool, layer: &'a HashMap<String, String>, chord: Option<&'a str>) -> Keyboard<'a> {
        Keyboard {
            nine_key,
            layer,
            chord,
            ctrl: false,
            ctrl_next: false,
            chr: ChrKey::default(),
            backspace: Backspace::default(),
            taken: None,
            fn_key: FnKey::default(),
            shift_key: FnKey::default(),
            shift_held: false,
            second: false,
            capital: false,
            letter_held: LetterHold::default(),
            end_held: None,
            held: None,
            ok_held: None,
            ctrl_used: false,
            alt: false,
            alt_used: false,
            alt_next: false,
            vol: [false; 2],
            vol_wait: None,
            both: None,
            timing: Timing::default(),
        }
    }

    pub fn set_timing(&mut self, t: Timing) {
        self.timing = t;
    }

    /// Shift latches (a tap for the next letter, two for caps lock): on a
    /// phone's keyboard always, on another with sticky keys.
    fn shift_latches(&self) -> bool {
        !self.layer.is_empty() || self.timing.sticky
    }

    /// A press (1), repeat (2) or release (0) of code, or its long press
    /// due (TICK): what goes to the shell.
    pub fn key(&mut self, code: KeyCode, value: i32, now: Instant) -> Vec<serde_json::Value> {
        let mut out = Vec::new();
        self.event(code, value, now, &mut out);
        out
    }

    /// The key held: the long presses that are due.
    fn tick(&mut self, now: Instant, out: &mut Vec<serde_json::Value>) {
        out.extend(self.letter_held.tick(now, self.timing.long));
        self.digit_long(now, out);
        self.end_long(now, out);
        self.ok_long(now, out);
        self.volume_due(now, out);
    }

    /// When the volume keys have something due (a lone key's press, the
    /// pair's long press or shortcut), if anything: the key loop wakes for
    /// it and calls fire.
    pub fn due(&self) -> Option<Instant> {
        let wait = self.vol_wait.map(|w| w.1 + VOLUME_CHORD);
        let pair = self.both.iter().flat_map(|p| [(!p.long).then_some(p.since + self.timing.long), (!p.shortcut).then_some(p.since + A11Y_HOLD)]).flatten();
        wait.into_iter().chain(pair).min()
    }

    /// What the volume keys have due by now.
    pub fn fire(&mut self, now: Instant) -> Vec<serde_json::Value> {
        let mut out = Vec::new();
        self.volume_due(now, &mut out);
        out
    }

    fn volume_due(&mut self, now: Instant, out: &mut Vec<serde_json::Value>) {
        if self.vol_wait.is_some_and(|w| now.duration_since(w.1) >= VOLUME_CHORD) {
            self.volume_pass(now, out);
        }
        let held = self.vol == [true, true];
        let long = self.timing.long;
        if let Some(p) = self.both.as_mut().filter(|_| held) {
            let since = now.duration_since(p.since);
            if !p.long && since >= long {
                out.push(serde_json::json!({"t": "key", "key": "a11y", "text": "", "long": true}));
                p.long = true;
            }
            if !p.shortcut && since >= A11Y_HOLD {
                out.push(serde_json::json!({"t": "key", "key": "a11y", "text": ""}));
                p.shortcut = true;
            }
        }
    }

    /// The waiting volume key's press goes on as any key's.
    fn volume_pass(&mut self, now: Instant, out: &mut Vec<serde_json::Value>) {
        if let Some((code, _)) = self.vol_wait.take() {
            self.pass(code, 1, now, out);
        }
    }

    /// A 9-key digit, * or # held: its long press once due.
    fn digit_long(&mut self, now: Instant, out: &mut Vec<serde_json::Value>) {
        if let Some((c, since, sent)) = self.held.as_mut() {
            if !*sent && now.duration_since(*since) >= self.timing.long {
                out.push(serde_json::json!({"t": "key", "key": "", "text": c.to_string(), "long": true}));
                *sent = true;
            }
        }
    }

    /// The end key held: its long press once due.
    fn end_long(&mut self, now: Instant, out: &mut Vec<serde_json::Value>) {
        if let Some((since, sent)) = self.end_held.as_mut() {
            if !*sent && now.duration_since(*since) >= self.timing.long {
                out.push(serde_json::json!({"t": "key", "key": "f4", "text": "", "long": true}));
                *sent = true;
            }
        }
    }

    /// OK held back (Timing::ok_long): its long press once due.
    fn ok_long(&mut self, now: Instant, out: &mut Vec<serde_json::Value>) {
        if let Some((since, sent)) = self.ok_held.as_mut() {
            if !*sent && now.duration_since(*since) >= self.timing.long {
                out.push(serde_json::json!({"t": "key", "key": "enter", "text": "", "long": true}));
                *sent = true;
            }
        }
    }

    /// OK is down and held back: the Shell has not been told of its press
    /// yet, or had its long press.
    pub fn ok_down(&self) -> bool {
        self.ok_held.is_some()
    }

    /// The volume keys. One alone is as ever, only its press waits up to
    /// VOLUME_CHORD for the other (or goes as it is let go). Both pressed
    /// within it are a pair, Android's: they step nothing, their repeats
    /// neither, until both are let go; held to the long press they are
    /// `a11y` `long` (the screen reader reads the focus), held A11Y_HOLD
    /// the accessibility shortcut `a11y`, each once, and let go of one
    /// before, nothing more. A key pressed after the window is a volume
    /// key, the other having stepped already. true: handled.
    fn volume_key(&mut self, i: usize, code: KeyCode, value: i32, now: Instant, out: &mut Vec<serde_json::Value>) -> bool {
        match value {
            1 => {
                self.vol[i] = true;
                if self.both.is_some() {
                    return true;
                }
                if let Some((waits, since)) = self.vol_wait {
                    if waits == code {
                        // Pressed again with no release read (lost events): the same press.
                        return true;
                    }
                    if now.duration_since(since) <= VOLUME_CHORD {
                        self.vol_wait = None;
                        self.both = Some(Pair { since: now, long: false, shortcut: false });
                        return true;
                    }
                    self.volume_pass(now, out);
                }
                if self.vol[1 - i] {
                    return false;
                }
                self.vol_wait = Some((code, now));
                true
            }
            0 => {
                self.vol[i] = false;
                if let Some(p) = self.both.as_mut() {
                    (p.long, p.shortcut) = (true, true);
                    if !self.vol[1 - i] {
                        self.both = None;
                    }
                    return true;
                }
                if self.vol_wait.is_some_and(|w| w.0 == code) {
                    self.volume_pass(now, out);
                }
                false
            }
            _ => {
                if self.vol_wait.is_some_and(|w| w.0 == code) {
                    self.volume_pass(now, out);
                }
                self.both.is_some()
            }
        }
    }

    fn event(&mut self, code: KeyCode, value: i32, now: Instant, out: &mut Vec<serde_json::Value>) {
        if value == crate::keygate::TICK {
            self.tick(now, out);
            return;
        }
        if self.taken == Some(code) {
            if value == 0 {
                self.taken = None;
            }
            return;
        }
        if let Some(i) = volume(code) {
            if self.volume_key(i, code, value, now, out) {
                return;
            }
        }
        self.pass(code, value, now, out);
    }

    /// A key's event past the volume keys' pairing.
    fn pass(&mut self, code: KeyCode, value: i32, now: Instant, out: &mut Vec<serde_json::Value>) {
        let name = named(code);
        // ← → with Ctrl (held, the chord's or tapped with sticky keys) go
        // a word at a time; on a 9-key phone too, from a keyboard plugged in.
        let word = (self.ctrl || self.ctrl_next) && matches!(name, Some("left" | "right"));
        let key = |name: &str| {
            let mut m = serde_json::json!({"t": "key", "key": name, "text": ""});
            if word && matches!(name, "left" | "right") {
                m["ctrl"] = serde_json::json!(true);
            }
            m
        };
        let fn_on = self.fn_key.held || self.fn_key.mode == FnMode::Once;
        // A key pressed while Fn or Shift is held makes letting go of it no
        // tap; the chord's Ctrl is for the next character key only.
        if value == 1 && !matches!(code, KeyCode::KEY_FN | KeyCode::KEY_LEFTSHIFT | KeyCode::KEY_RIGHTSHIFT) {
            self.fn_key.typed_if_held();
            self.shift_key.typed_if_held();
            if text(code, false).is_none() {
                self.ctrl_next = false;
            }
        }
        let modifier = matches!(
            code,
            KeyCode::KEY_FN | KeyCode::KEY_LEFTSHIFT | KeyCode::KEY_RIGHTSHIFT | KeyCode::KEY_LEFTCTRL | KeyCode::KEY_RIGHTCTRL | KeyCode::KEY_LEFTALT | KeyCode::KEY_RIGHTALT
        );
        let alt_on = self.alt || self.alt_next;
        if value == 1 && !modifier {
            self.alt_next = false;
            self.alt_used |= self.alt;
            self.ctrl_used |= self.ctrl;
        }
        if value == 1 && !self.nine_key && name.is_some() && name == self.chord && fn_on {
            // Fn + Chr (the configured chord): Ctrl for the next key.
            if let (_, Some(m)) = self.fn_key.typed() {
                out.push(m.message("fn"));
            }
            self.ctrl_next = true;
            self.taken = Some(code);
            return;
        }
        if value == 1 && !self.nine_key && code == KeyCode::KEY_SPACE && fn_on {
            // Fn + Space: the writing language (the E71's input options).
            if let (_, Some(m)) = self.fn_key.typed() {
                out.push(m.message("fn"));
            }
            out.push(key("lang"));
            self.taken = Some(code);
            return;
        }
        if name == Some("sym") && !self.nine_key {
            match value {
                1 if self.shift_held || self.shift_key.mode != FnMode::Off => {
                    // Shift + Chr: the writing language (E90).
                    if let (_, Some(m)) = self.shift_key.typed() {
                        out.push(m.message("shift"));
                    }
                    out.push(key("lang"));
                    self.taken = Some(code);
                }
                1 => self.chr.press(),
                0 => out.extend(self.chr.release()),
                _ => {}
            }
            return;
        }
        if let Some(n) = name.filter(|_| !self.nine_key && value != 0) {
            let arrow = matches!(n, "left" | "right" | "up" | "down");
            if n == "backspace" && value == 1 && (self.shift_held || self.fn_key.held) {
                // Shift or Fn + Backspace deletes forward (no Delete key).
                out.push(key("delete"));
                self.taken = Some(code);
                return;
            }
            if arrow || matches!(n, "first" | "last") {
                let mut n = n;
                if arrow && fn_on {
                    if let (_, Some(m)) = self.fn_key.typed() {
                        out.push(m.message("fn"));
                    }
                    n = fn_arrow(n);
                }
                // Held Shift selects (the E71's "hold shift and scroll"),
                // and with sticky keys Shift tapped.
                let mut m = key(n);
                let latched = self.timing.sticky && !self.shift_held && self.shift_key.mode != FnMode::Off;
                if (self.shift_held || latched) && matches!(n, "left" | "right" | "up" | "down" | "first" | "last") {
                    m["shift"] = serde_json::json!(true);
                    out.push(m);
                    if latched && value == 1 {
                        if let (_, Some(md)) = self.shift_key.typed() {
                            out.push(md.message("shift"));
                        }
                    }
                    return;
                }
                out.push(m);
                return;
            }
        }
        if name == Some("backspace") && !self.nine_key {
            if value == 1 && alt_on {
                // Alt + Backspace: Backspace held, a word at a time.
                out.push(serde_json::json!({"t": "key", "key": "backspace", "text": "", "long": true}));
                self.taken = Some(code);
                return;
            }
            out.extend(self.backspace.event(value, now, self.timing.long));
            return;
        }
        match code {
            KeyCode::KEY_LEFTSHIFT | KeyCode::KEY_RIGHTSHIFT => {
                self.shift_held = value != 0;
                if value != 2 && self.shift_latches() {
                    if let Some(m) = self.shift_key.key(value == 1, now) {
                        out.push(m.message("shift"));
                    }
                }
            }
            KeyCode::KEY_LEFTCTRL | KeyCode::KEY_RIGHTCTRL => {
                self.ctrl = value != 0;
                match value {
                    1 => self.ctrl_used = false,
                    0 if self.timing.sticky && !self.ctrl_used => self.ctrl_next = true,
                    _ => {}
                }
            }
            KeyCode::KEY_LEFTALT | KeyCode::KEY_RIGHTALT => {
                self.alt = value != 0;
                match value {
                    1 => self.alt_used = false,
                    0 if self.timing.sticky && !self.alt_used => self.alt_next = true,
                    _ => {}
                }
            }
            KeyCode::KEY_FN => {
                if value != 2 {
                    if let Some(m) = self.fn_key.key(value == 1, now) {
                        out.push(m.message("fn"));
                    }
                }
            }
            _ if (self.ctrl || self.ctrl_next) && value == 1 && text(code, false).is_some() => {
                self.ctrl_next = false;
                if let Some(k) = text(code, false).and_then(ctrl_key) {
                    out.push(key(k));
                }
                self.taken = Some(code);
            }
            _ => {
                if let Some(name) = name {
                    // The end key is the power key too where the board has
                    // none: held, it says so once (as the 9-key digits do,
                    // from the key's own repeats); its press goes at once.
                    if name == "f4" {
                        match value {
                            1 => {
                                self.end_held = Some((now, false));
                                out.push(key(name));
                            }
                            2 => self.end_long(now, out),
                            _ => self.end_held = None,
                        }
                        return;
                    }
                    // OK where a long OK runs an action (Timing::ok_long):
                    // its press goes as it comes up, or held to the long
                    // press as that alone, as a 9-key digit's; its repeats
                    // press nothing.
                    if name == "enter" && (self.timing.ok_long || self.ok_held.is_some()) {
                        match value {
                            1 => self.ok_held = Some((now, false)),
                            2 => self.ok_long(now, out),
                            _ => {
                                if self.ok_held.take().is_some_and(|(_, sent)| !sent) {
                                    out.push(key(name));
                                }
                            }
                        }
                        return;
                    }
                    // Play / pause toggles once however long it is held: a
                    // headset's (bluetoothd's AVRCP device) repeats after
                    // 300 ms.
                    if value == 1 || (value == 2 && name != "playpause") {
                        out.push(key(name));
                    }
                    return;
                }
                if value == 1 && self.shift_latches() && text(code, false).is_some() {
                    let (on, changed) = self.shift_key.typed();
                    self.capital = on;
                    if let Some(m) = changed {
                        out.push(m.message("shift"));
                    }
                }
                let shift = if self.shift_latches() { self.capital } else { self.shift_held };
                let Some(ch) = text(code, shift) else { return };
                if self.chr.down && value == 1 {
                    out.push(self.chr.typed(code, ch));
                    self.taken = Some(code);
                    return;
                }
                if value == 1 && !self.layer.is_empty() {
                    let (on, changed) = self.fn_key.typed();
                    self.second = on;
                    if let Some(m) = changed {
                        out.push(m.message("fn"));
                    }
                }
                let ch = if self.second { fn_char(self.layer, ch).unwrap_or(ch) } else { ch };
                if value == 1 && alt_on {
                    // Alt + a key: the key held (its long press), as in a
                    // terminal; with sticky keys Alt tapped first.
                    out.push(serde_json::json!({"t": "key", "key": "", "text": ch.to_string(), "long": true}));
                    self.taken = Some(code);
                    return;
                }
                if self.nine_key && (ch.is_ascii_digit() || ch == '*' || ch == '#') {
                    match value {
                        1 => self.held = Some((ch, now, false)),
                        2 => self.digit_long(now, out),
                        _ => {
                            if let Some((c, _, sent)) = self.held.take() {
                                if !sent {
                                    out.push(serde_json::json!({"t": "key", "key": "", "text": c.to_string()}));
                                }
                            }
                        }
                    }
                } else if !self.second && fn_char(self.layer, ch).is_some() {
                    // Held, a key with a second legend types that instead,
                    // as the E71's keys did: no repeats, and at the long
                    // press the shell replaces the letter typed.
                    out.extend(self.letter_held.event(code, ch, value, now, self.timing.long));
                } else if value != 0 {
                    out.push(serde_json::json!({"t": "key", "key": "", "text": ch.to_string()}));
                }
            }
        }
    }
}

/// The code a key of a whole phone's own keypad is read as (its board's
/// keymap); any other code as it is.
fn remap(keymap: &HashMap<u16, u16>, code: KeyCode) -> KeyCode {
    keymap.get(&code.code()).map_or(code, |&c| KeyCode::new(c))
}

/// Whether the kernel has key down on dev now (EVIOCGKEY), None where it
/// cannot say.
fn key_down(dev: &evdev::Device, key: KeyCode) -> Option<bool> {
    dev.get_key_state().ok().map(|keys| keys.contains(key))
}

/// A key line naming device id, the one it came from ("dev"), and saying
/// when it is a full keyboard beside the 9-key pad (full_keyboard).
fn from_device(m: &serde_json::Value, id: u32, full: bool) -> serde_json::Value {
    let mut m = m.clone();
    m["dev"] = id.into();
    if full {
        m["full"] = true.into();
    }
    m
}

/// Where a keyboard's events come from: its evdev device, or a test's.
trait KeySource {
    /// The next batch of events (a report) with each one's time, waiting
    /// at most until until (None: until there are some); None when the
    /// time ran out first, Err once the device is gone.
    fn read(&mut self, until: Option<Instant>) -> std::io::Result<Option<Vec<(EventSummary, crate::perf::Stamp)>>>;
    /// Whether the kernel has key down now, None where it cannot say.
    fn down(&self, key: KeyCode) -> Option<bool>;
}

/// A keyboard's evdev device; monotonic: its events carry the kernel's
/// time on the clock of the page flips (perf.rs).
struct Evdev {
    dev: evdev::Device,
    monotonic: bool,
}

impl Evdev {
    fn new(dev: evdev::Device) -> Evdev {
        let monotonic = crate::perf::monotonic_events(dev.as_raw_fd());
        Evdev { dev, monotonic }
    }
}

impl KeySource for Evdev {
    fn read(&mut self, until: Option<Instant>) -> std::io::Result<Option<Vec<(EventSummary, crate::perf::Stamp)>>> {
        if let Some(at) = until {
            if !readable(self.dev.as_raw_fd(), at.saturating_duration_since(Instant::now())) {
                return Ok(None);
            }
        }
        let monotonic = self.monotonic;
        Ok(Some(self.dev.fetch_events()?.map(|ev| (ev.destructure(), crate::perf::event_time(ev.timestamp(), monotonic))).collect()))
    }

    fn down(&self, key: KeyCode) -> Option<bool> {
        key_down(&self.dev, key)
    }
}

#[allow(clippy::too_many_arguments)]
fn key_loop(mut src: impl KeySource, id: u32, nine_key: bool, full: bool, layer: &HashMap<String, String>, keymap: &HashMap<u16, u16>, chord: Option<&str>, out: fn(&serde_json::Value), pointer: &Sender<Event>, timing: &KeyTiming) {
    let send = |m: &serde_json::Value| out(&from_device(m, id, full));
    let mut keyboard = Keyboard::new(nine_key, layer, chord);
    let mut power = PowerKey::default();
    let mut gate = Gate::default();
    let mut ok: Option<KeyCode> = None;
    let inputs = &crate::perf::INPUTS;
    loop {
        let t = timing.now();
        let now = Instant::now();
        let due = [power.due(now, t.power_long).map(|d| now + d), gate.due(&t), keyboard.due()].into_iter().flatten().min();
        let Ok(read) = src.read(due) else {
            if ok.is_some() {
                let _ = pointer.send(Event::Ok(false));
            }
            return;
        };
        // The shell's keys message may have come during the wait (the
        // charger's, just after the renderer started): what was read and
        // what came due go by the timing now.
        let t = timing.now();
        keyboard.timing = t;
        let Some(events) = read else {
            let now = Instant::now();
            if let Some(m) = power.held(now, t.power_long, || src.down(KeyCode::KEY_POWER)) {
                power_log("held", Some(&m));
                send(&dated(m, crate::perf::mono()));
            }
            let stamp = crate::perf::Stamp::now(crate::perf::Source::Read);
            for (code, value) in gate.fire(now, &t) {
                let out = keyboard.key(code, value, now);
                if let Some(ev) = ok_event(&mut ok, code, value, &out, keyboard.ok_down()) {
                    let _ = pointer.send(ev);
                }
                for mut m in out {
                    inputs.stamp(&mut m, crate::perf::Kind::Repeat, stamp);
                    send(&dated(m, stamp.at));
                }
            }
            for mut m in keyboard.fire(now) {
                inputs.stamp(&mut m, crate::perf::Kind::Key, stamp);
                send(&dated(m, stamp.at));
            }
            continue;
        };
        crate::warm::poke();
        // One move per batch of events (a report), however many axes it has.
        let (mut dx, mut dy) = (0, 0);
        for (ev, stamp) in events {
            let (code, value) = match ev {
                EventSummary::Key(_, code, value) => (remap(keymap, code), value),
                EventSummary::RelativeAxis(_, RelativeAxisCode::REL_X, value) => {
                    dx += value;
                    continue;
                }
                EventSummary::RelativeAxis(_, RelativeAxisCode::REL_Y, value) => {
                    dy += value;
                    continue;
                }
                EventSummary::RelativeAxis(_, axis, value) => {
                    if let Some((key, steps)) = crate::input::wheel(axis, value) {
                        for _ in 0..steps {
                            let mut m = serde_json::json!({"t": "key", "key": key, "text": ""});
                            inputs.stamp(&mut m, crate::perf::Kind::Key, stamp);
                            send(&dated(m, stamp.at));
                        }
                    }
                    continue;
                }
                _ => continue,
            };
            if code == KeyCode::BTN_LEFT {
                if value == 1 {
                    let _ = pointer.send(Event::Click(id, stamp.at));
                }
                continue;
            }
            if let Some(key) = crate::input::button(code) {
                if value == 1 {
                    let mut m = serde_json::json!({"t": "key", "key": key, "text": ""});
                    inputs.stamp(&mut m, crate::perf::Kind::Key, stamp);
                    send(&dated(m, stamp.at));
                }
                continue;
            }
            if value == 1 {
                let _ = pointer.send(Event::Typed);
            }
            if code == KeyCode::KEY_POWER {
                let now = Instant::now();
                if let Some(m) = power.event(value, stamped(stamp, now), now, &t) {
                    send(&dated(m, stamp.at));
                }
                continue;
            }
            let now = Instant::now();
            // A repeat is the keyboard's own (autorepeat), not a press.
            let kind = if value == 2 { crate::perf::Kind::Repeat } else { crate::perf::Kind::Key };
            for (code, value) in gate.event(code, value, now, &t) {
                let out = keyboard.key(code, value, now);
                if let Some(ev) = ok_event(&mut ok, code, value, &out, keyboard.ok_down()) {
                    let _ = pointer.send(ev);
                }
                for mut m in out {
                    inputs.stamp(&mut m, kind, stamp);
                    send(&dated(m, stamp.at));
                }
            }
        }
        if dx != 0 || dy != 0 {
            let _ = pointer.send(Event::Move(dx, dy));
        }
    }
}

/// OK for the renderer's loop (Event::Ok, paint's press): a key whose press
/// the Shell is told is "enter" (counted, as the key gate lets it), or that
/// the keyboard holds back to tell later (held: Keyboard::ok_down), is down
/// from then (ok: which) until it goes up. Sent before the key, so what it
/// confirms is the frame's the Shell had then.
fn ok_event(ok: &mut Option<KeyCode>, code: KeyCode, value: i32, out: &[serde_json::Value], held: bool) -> Option<Event> {
    match value {
        1 if (held && named(code) == Some("enter")) || out.iter().any(|m| m["key"] == "enter") => {
            *ok = Some(code);
            Some(Event::Ok(true))
        }
        0 if *ok == Some(code) => {
            *ok = None;
            Some(Event::Ok(false))
        }
        _ => None,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    // Every key line says which device it came from, so the shell can hold
    // back a keyboard plugged in while the phone is locked; the rest of
    // the line is as the keyboard made it.
    #[test]
    fn a_key_names_its_device() {
        let m = from_device(&serde_json::json!({"t": "key", "key": "call", "text": "", "in": 7}), 3, false);
        assert_eq!(m, serde_json::json!({"t": "key", "key": "call", "text": "", "in": 7, "dev": 3}));
    }

    // The shell starts the renderer with a parent-death signal (Pdeathsig);
    // becoming nobody cleared it, so on the phone a renderer outlived a
    // killed shell. Root only (the sandbox is not applied otherwise): the
    // phone, QEMU, or podman unshare cargo test --release; in a child, as
    // the sandbox is for good.
    #[test]
    fn the_sandbox_keeps_the_parent_death_signal() {
        // SAFETY: geteuid has no preconditions.
        if unsafe { libc::geteuid() } != 0 {
            eprintln!("not root: skipped");
            return;
        }
        if std::env::var_os("PAINT_PDEATH_CHILD").is_some() {
            let mut sig: libc::c_int = 0;
            // SAFETY: plain prctl calls in the test's own child process.
            unsafe { libc::prctl(libc::PR_SET_PDEATHSIG, libc::SIGTERM) };
            drop_privileges(&Reads::renderer(&[])).expect("sandbox");
            unsafe { libc::prctl(libc::PR_GET_PDEATHSIG, &mut sig as *mut libc::c_int) };
            std::process::exit(if sig == libc::SIGTERM { 0 } else { 7 });
        }
        let st = std::process::Command::new(std::env::current_exe().unwrap())
            .args(["--exact", "kms::tests::the_sandbox_keeps_the_parent_death_signal", "--nocapture", "--test-threads=1"])
            .env("PAINT_PDEATH_CHILD", "1")
            .status()
            .unwrap();
        assert_eq!(st.code(), Some(0), "the parent-death signal is gone after the sandbox");
    }

    // Mesa's EGL takes a GPU only once libdrm has found its device
    // (drmGetDevice2): it lists /dev/dri and reads the node's device in
    // sysfs. Landlock refused both, and the OnePlus 6T's GPU path drew on
    // the CPU with "EGL is not initialized"; the software rasterizer, which
    // needs no device, still worked.
    #[test]
    fn the_sandbox_lets_mesa_find_the_gpus_device() {
        let under = |roots: &[String], p: &str| roots.iter().any(|t| p == t || p.starts_with(&format!("{t}/")));
        let soc = "/sys/devices/platform/soc@0";
        let dpu = format!("{soc}/ae00000.display-subsystem");
        let gpu = format!("{soc}/5000000.gpu");
        let card = crate::node::Info { path: "/dev/dri/card0".into(), driver: "msm".into(), device: dpu.clone() };
        let r = Reads::with(None, &[&card]);
        assert!(under(&r.lists, "/dev/dri"), "libdrm lists /dev/dri: {r:?}");
        assert!(under(&r.trees, &format!("{dpu}/uevent")), "libdrm reads the device's uevent: {r:?}");
        assert!(!under(&r.trees, "/dev/dri/card0"), "the nodes are open already: {r:?}");
        assert!(!under(&r.trees, &format!("{soc}/a600000.usb/uevent")), "no other device: {r:?}");
        // The display's device and the GPU's render node on another (PRIME).
        let render = crate::node::Info { path: "/dev/dri/renderD128".into(), driver: "msm".into(), device: gpu.clone() };
        let r = Reads::with(Some("/opt/x"), &[&card, &render, &card]);
        assert!(under(&r.trees, &format!("{gpu}/uevent")) && under(&r.trees, &format!("{dpu}/uevent")), "{r:?}");
        assert_eq!(r.trees.iter().filter(|t| **t == dpu).count(), 1, "{r:?}");
        assert!(under(&r.trees, "/opt/x/icon.png"), "{r:?}");
        // The CPU path: neither.
        let r = Reads::with(None, &[]);
        assert!(r.lists.is_empty() && !r.trees.iter().any(|t| t.starts_with("/sys")), "{r:?}");
    }

    #[test]
    fn fn_tapped_held_and_locked() {
        let t0 = Instant::now();
        let ms = |n| t0 + Duration::from_millis(n);
        // Held with a key: that key, and no mode.
        let mut f = FnKey::default();
        assert_eq!(f.key(true, ms(0)), None);
        assert_eq!(f.typed(), (true, None));
        assert_eq!(f.key(false, ms(100)), None);
        assert_eq!(f.typed(), (false, None));
        // Tapped: the next key only.
        assert_eq!(f.key(true, ms(1000)), None);
        assert_eq!(f.key(false, ms(1050)), Some(FnMode::Once));
        assert_eq!(f.typed(), (true, Some(FnMode::Off)));
        assert_eq!(f.typed(), (false, None));
        // Tapped twice quickly: locked until tapped again.
        f.key(true, ms(3000));
        assert_eq!(f.key(false, ms(3050)), Some(FnMode::Once));
        f.key(true, ms(3200));
        assert_eq!(f.key(false, ms(3250)), Some(FnMode::Lock));
        assert_eq!(f.typed(), (true, None));
        assert_eq!(f.typed(), (true, None));
        f.key(true, ms(5000));
        assert_eq!(f.key(false, ms(5050)), Some(FnMode::Off));
        assert_eq!(f.typed(), (false, None));
        // A second tap too late takes the tap back.
        f.key(true, ms(8000));
        assert_eq!(f.key(false, ms(8050)), Some(FnMode::Once));
        f.key(true, ms(9000));
        assert_eq!(f.key(false, ms(9050)), Some(FnMode::Off));
    }

    #[test]
    fn modifier_messages() {
        assert_eq!(FnMode::Once.message("fn")["key"], "fn-once");
        assert_eq!(FnMode::Lock.message("shift")["key"], "shift-lock");
        assert_eq!(FnMode::Off.message("shift")["key"], "shift-off");
    }

    #[test]
    fn held_letter_asks_for_its_second_legend() {
        let t0 = Instant::now();
        let ms = |n| t0 + Duration::from_millis(n);
        let mut h = LetterHold::default();
        let long = Timing::default().long;
        assert_eq!(h.event(KeyCode::KEY_W, 'w', 1, ms(0), long).unwrap()["text"], "w");
        assert_eq!(h.event(KeyCode::KEY_W, 'w', 2, ms(300), long), None);
        let m = h.event(KeyCode::KEY_W, 'w', 2, ms(long.as_millis() as u64), long).unwrap();
        assert_eq!((m["text"].as_str(), m["long"].as_bool(), m["retype"].as_bool()), (Some("w"), Some(true), Some(true)));
        assert_eq!(h.event(KeyCode::KEY_W, 'w', 2, ms(900), long), None);
        assert_eq!(h.event(KeyCode::KEY_W, 'w', 0, ms(950), long), None);
        // A quick tap: the letter only. Another key's repeat is not this one's.
        h.event(KeyCode::KEY_E, 'e', 1, ms(2000), long);
        assert_eq!(h.event(KeyCode::KEY_R, 'r', 2, ms(2700), long), None);
        assert_eq!(h.event(KeyCode::KEY_E, 'e', 0, ms(2100), long), None);
    }

    /// What a keyboard sends for presses (1), repeats (2) and releases (0)
    /// at the given milliseconds: each message's key, or its text.
    fn sends(kb: &mut Keyboard, seq: &[(KeyCode, i32, u64)]) -> Vec<String> {
        let t0 = Instant::now();
        let mut out = Vec::new();
        for &(code, value, ms) in seq {
            for m in kb.key(code, value, t0 + Duration::from_millis(ms)) {
                let mut s = m["key"].as_str().unwrap_or_default().to_string();
                if s.is_empty() {
                    s = m["text"].as_str().unwrap_or_default().to_string();
                }
                for flag in ["shift", "ctrl", "long", "retype"] {
                    if m[flag] == serde_json::json!(true) {
                        s += &format!("+{flag}");
                    }
                }
                if let Some(n) = m["chr"].as_u64() {
                    s += &format!("+chr{n}");
                }
                out.push(s);
            }
        }
        out
    }

    fn phone_layer() -> HashMap<String, String> {
        [("w", "1"), ("e", "2"), (".", "0")].iter().map(|(k, v)| (k.to_string(), v.to_string())).collect()
    }

    use KeyCode as K;

    #[test]
    fn fn_with_arrows_goes_to_the_ends_and_pages() {
        let layer = phone_layer();
        let mut kb = Keyboard::new(false, &layer, Some("sym"));
        let got = sends(&mut kb, &[(K::KEY_FN, 1, 0), (K::KEY_LEFT, 1, 10), (K::KEY_RIGHT, 1, 20), (K::KEY_UP, 1, 30), (K::KEY_DOWN, 1, 40), (K::KEY_FN, 0, 50)]);
        assert_eq!(got, ["first", "last", "pageup", "pagedown"]);
        // Tapped, Fn takes the next arrow only.
        let got = sends(&mut kb, &[(K::KEY_FN, 1, 2000), (K::KEY_FN, 0, 2050), (K::KEY_RIGHT, 1, 2100), (K::KEY_RIGHT, 1, 2200)]);
        assert_eq!(got, ["fn-once", "fn-off", "last", "right"]);
        // A PC keyboard's own keys.
        assert_eq!(sends(&mut kb, &[(K::KEY_HOME, 1, 0), (K::KEY_END, 1, 0), (K::KEY_PAGEDOWN, 1, 0), (K::KEY_DELETE, 1, 0)]), ["first", "last", "pagedown", "delete"]);
    }

    #[test]
    fn held_shift_selects_and_is_no_tap() {
        let layer = phone_layer();
        let mut kb = Keyboard::new(false, &layer, Some("sym"));
        let got = sends(&mut kb, &[(K::KEY_LEFTSHIFT, 1, 0), (K::KEY_LEFT, 1, 10), (K::KEY_LEFT, 2, 300), (K::KEY_LEFTSHIFT, 0, 400), (K::KEY_LEFT, 1, 500)]);
        assert_eq!(got, ["left+shift", "left+shift", "left"]);
        let got = sends(&mut kb, &[(K::KEY_LEFTSHIFT, 1, 0), (K::KEY_FN, 1, 5), (K::KEY_RIGHT, 1, 10), (K::KEY_FN, 0, 20), (K::KEY_LEFTSHIFT, 0, 30)]);
        assert_eq!(got, ["last+shift"]);
        // Shift (or Fn) with Backspace deletes forward.
        let got = sends(&mut kb, &[(K::KEY_LEFTSHIFT, 1, 0), (K::KEY_BACKSPACE, 1, 10), (K::KEY_BACKSPACE, 0, 20), (K::KEY_LEFTSHIFT, 0, 30)]);
        assert_eq!(got, ["delete"]);
    }

    #[test]
    fn fn_then_chr_is_ctrl_for_the_next_key() {
        let layer = phone_layer();
        let mut kb = Keyboard::new(false, &layer, Some("sym"));
        let got = sends(&mut kb, &[(K::KEY_FN, 1, 0), (K::KEY_F7, 1, 10), (K::KEY_F7, 0, 20), (K::KEY_FN, 0, 30), (K::KEY_C, 1, 40), (K::KEY_C, 2, 700), (K::KEY_C, 0, 800), (K::KEY_C, 1, 900)]);
        assert_eq!(got, ["copy", "c"]);
        // Fn tapped, then Chr: the same.
        let got = sends(&mut kb, &[(K::KEY_FN, 1, 2000), (K::KEY_FN, 0, 2050), (K::KEY_F7, 1, 2100), (K::KEY_F7, 0, 2150), (K::KEY_V, 1, 2200)]);
        assert_eq!(got, ["fn-once", "fn-off", "paste"]);
        // Another key first: the chord is spent.
        let got = sends(&mut kb, &[(K::KEY_FN, 1, 3000), (K::KEY_F7, 1, 3010), (K::KEY_F7, 0, 3020), (K::KEY_FN, 0, 3030), (K::KEY_ENTER, 1, 3040), (K::KEY_C, 1, 3050)]);
        assert_eq!(got, ["enter", "c"]);
        // Without the chord in the configuration, Fn + Chr is Chr.
        let mut kb = Keyboard::new(false, &layer, None);
        assert_eq!(sends(&mut kb, &[(K::KEY_FN, 1, 0), (K::KEY_F7, 1, 10), (K::KEY_F7, 0, 20), (K::KEY_FN, 0, 30)]), ["sym"]);
        // A Ctrl key: the shortcuts, Ctrl+Space the input mode; other
        // letters type nothing.
        let empty = HashMap::new();
        let mut kb = Keyboard::new(false, &empty, None);
        let got = sends(&mut kb, &[(K::KEY_LEFTCTRL, 1, 0), (K::KEY_A, 1, 1), (K::KEY_X, 1, 2), (K::KEY_Z, 1, 3), (K::KEY_SPACE, 1, 4), (K::KEY_Q, 1, 5), (K::KEY_Q, 0, 6), (K::KEY_LEFTCTRL, 0, 7), (K::KEY_Q, 1, 8)]);
        assert_eq!(got, ["selectall", "cut", "undo", "ime", "q"]);
    }

    // Ctrl + ← → go a word at a time (ctrl), Shift with them selecting: a
    // Ctrl key held (its repeats too), Fn then Chr where the keyboard has
    // none, Ctrl tapped with sticky keys, and the Ctrl of a keyboard that
    // is a 9-key phone's pad (the emulator's). ↑ ↓ and Fn's Home and End
    // are as they were. Regression: Ctrl was dropped and ← → went a
    // character.
    #[test]
    fn ctrl_with_left_and_right_goes_a_word_at_a_time() {
        let empty = HashMap::new();
        let mut pc = Keyboard::new(false, &empty, None);
        let got = sends(&mut pc, &[(K::KEY_LEFTCTRL, 1, 0), (K::KEY_LEFT, 1, 10), (K::KEY_LEFT, 2, 300), (K::KEY_LEFT, 0, 310), (K::KEY_LEFTSHIFT, 1, 400), (K::KEY_RIGHT, 1, 410), (K::KEY_RIGHT, 0, 420), (K::KEY_LEFTSHIFT, 0, 430), (K::KEY_UP, 1, 440), (K::KEY_UP, 0, 450), (K::KEY_LEFTCTRL, 0, 460), (K::KEY_LEFT, 1, 500)]);
        assert_eq!(got, ["left+ctrl", "left+ctrl", "right+shift+ctrl", "up", "left"]);
        pc.timing.sticky = true;
        let got = sends(&mut pc, &[(K::KEY_LEFTCTRL, 1, 0), (K::KEY_LEFTCTRL, 0, 50), (K::KEY_RIGHT, 1, 100), (K::KEY_RIGHT, 0, 120), (K::KEY_RIGHT, 1, 200)]);
        assert_eq!(got, ["right+ctrl", "right"]);
        let layer = phone_layer();
        let mut kb = Keyboard::new(false, &layer, Some("sym"));
        let got = sends(&mut kb, &[(K::KEY_FN, 1, 0), (K::KEY_F7, 1, 10), (K::KEY_F7, 0, 20), (K::KEY_FN, 0, 30), (K::KEY_LEFT, 1, 40), (K::KEY_LEFT, 0, 50), (K::KEY_LEFT, 1, 60)]);
        assert_eq!(got, ["left+ctrl", "left"]);
        let got = sends(&mut kb, &[(K::KEY_FN, 1, 1000), (K::KEY_F7, 1, 1010), (K::KEY_F7, 0, 1020), (K::KEY_RIGHT, 1, 1030), (K::KEY_RIGHT, 0, 1040), (K::KEY_FN, 0, 1050)]);
        assert_eq!(got, ["last"]);
        let mut t9 = Keyboard::new(true, &empty, None);
        let got = sends(&mut t9, &[(K::KEY_LEFTCTRL, 1, 0), (K::KEY_RIGHT, 1, 10), (K::KEY_RIGHT, 0, 20), (K::KEY_LEFTCTRL, 0, 30), (K::KEY_RIGHT, 1, 40)]);
        assert_eq!(got, ["right+ctrl", "right"]);
    }

    // The 9-key rules are the phone's own keypad's (ref-t9, ref-flip): a
    // USB or Bluetooth keyboard beside it is a keyboard, Shift + → selects
    // and Ctrl + Shift + → a word, Shift + Backspace deletes forward, a
    // digit goes as it goes down and repeats, Chr waits for its release.
    // The keypad itself is as it was: no selection, a digit as it comes up
    // or held to its long press. Where a USB or Bluetooth keyboard is the
    // pad (the emulator's, the 6T's) it stays the pad; on a keyboard phone
    // nothing is the pad. Before, every keyboard on a 9-key phone was the
    // pad, so a keyboard's Shift + → only moved.
    #[test]
    fn a_keyboard_beside_the_9_key_pad_is_a_keyboard() {
        const TICK: i32 = crate::keygate::TICK;
        let empty = HashMap::new();
        let select = [(K::KEY_LEFTSHIFT, 1, 0), (K::KEY_RIGHT, 1, 10), (K::KEY_RIGHT, 0, 20), (K::KEY_LEFTCTRL, 1, 30), (K::KEY_RIGHT, 1, 40), (K::KEY_RIGHT, 0, 50), (K::KEY_LEFTCTRL, 0, 60), (K::KEY_LEFTSHIFT, 0, 70)];
        let delete = [(K::KEY_LEFTSHIFT, 1, 0), (K::KEY_BACKSPACE, 1, 10), (K::KEY_BACKSPACE, 0, 20), (K::KEY_LEFTSHIFT, 0, 30)];
        let held = |digit: KeyCode| [(digit, 1, 0), (digit, 2, 500), (digit, TICK, 600), (digit, 0, 700)];
        let pad = |bus: &str, own: bool| Keyboard::new(nine_key_pad(true, own, bus), &empty, None);

        for (what, bus, own) in [("ref-t9's keypad", "", true), ("the emulator's keyboard", "usb", false), ("the 6T's Bluetooth keyboard", "bluetooth", false)] {
            let mut kb = pad(bus, own);
            assert_eq!(sends(&mut kb, &select), ["right", "right+ctrl"], "{what}: Shift + → only moves");
            assert_eq!(sends(&mut kb, &delete), ["backspace"], "{what}");
            assert_eq!(sends(&mut kb, &held(K::KEY_NUMERIC_5)), ["5+long"], "{what}: a digit held");
            assert_eq!(sends(&mut kb, &[(K::KEY_5, 1, 0)]), Vec::<String>::new(), "{what}: a digit waits for its release");
            assert_eq!(sends(&mut kb, &[(K::KEY_5, 0, 50)]), ["5"], "{what}");
            assert_eq!(sends(&mut kb, &[(K::KEY_F7, 1, 0)]), ["sym"], "{what}: Sym as it goes down");
        }
        for (what, bus) in [("a Bluetooth keyboard on ref-t9", "bluetooth"), ("a USB keyboard on ref-flip", "usb")] {
            let mut kb = pad(bus, true);
            assert_eq!(sends(&mut kb, &select), ["right+shift", "right+shift+ctrl"], "{what}: Shift + → selects, with Ctrl a word");
            assert_eq!(sends(&mut kb, &delete), ["delete"], "{what}");
            assert_eq!(sends(&mut kb, &held(K::KEY_5)), ["5", "5"], "{what}: a digit as it goes down, and its repeat");
            assert_eq!(sends(&mut kb, &[(K::KEY_F7, 1, 0)]), Vec::<String>::new(), "{what}: Chr waits for its release");
            assert_eq!(sends(&mut kb, &[(K::KEY_F7, 0, 50)]), ["sym"], "{what}");
        }
        for (bus, own) in [("", true), ("bluetooth", true), ("usb", false), ("", false)] {
            assert!(!nine_key_pad(false, own, bus), "a keyboard phone's {bus:?}");
        }
    }

    #[test]
    fn a_headsets_keys() {
        // bluetoothd's AVRCP device: play and pause are the CD player's,
        // and a key held repeats.
        let empty = HashMap::new();
        let mut kb = Keyboard::new(false, &empty, None);
        let held = [(K::KEY_PLAYCD, 1, 0), (K::KEY_PLAYCD, 2, 300), (K::KEY_PLAYCD, 2, 333), (K::KEY_PLAYCD, 0, 400), (K::KEY_PAUSECD, 1, 500), (K::KEY_PAUSECD, 0, 550)];
        assert_eq!(sends(&mut kb, &held), ["playpause", "playpause"]);
        assert_eq!(sends(&mut kb, &[(K::KEY_PLAYPAUSE, 1, 0), (K::KEY_PLAYPAUSE, 2, 300), (K::KEY_PLAYPAUSE, 0, 400)]), ["playpause"]);
        let tap = [(K::KEY_NEXTSONG, 1, 0), (K::KEY_NEXTSONG, 0, 50), (K::KEY_PREVIOUSSONG, 1, 100), (K::KEY_PREVIOUSSONG, 0, 150)];
        assert_eq!(sends(&mut kb, &tap), ["next", "previous"]);
    }

    #[test]
    fn chr_tapped_held_and_with_shift() {
        let layer = phone_layer();
        let mut kb = Keyboard::new(false, &layer, Some("sym"));
        // Tapped alone: the symbol table, when it is let go.
        assert_eq!(sends(&mut kb, &[(K::KEY_F7, 1, 0), (K::KEY_F7, 2, 700)]), Vec::<String>::new());
        assert_eq!(sends(&mut kb, &[(K::KEY_F7, 0, 800)]), ["sym"]);
        // Held with a letter: its presses counted, no symbol table; a key
        // with a second legend types no digit when held.
        let got = sends(&mut kb, &[(K::KEY_F7, 1, 0), (K::KEY_E, 1, 10), (K::KEY_E, 2, 700), (K::KEY_E, 0, 750), (K::KEY_E, 1, 800), (K::KEY_A, 1, 900), (K::KEY_F7, 0, 1000)]);
        assert_eq!(got, ["e+chr1", "e+chr2", "a+chr1"]);
        // With Shift: the writing language; Shift tapped is used up. Fn +
        // Space too (the E71's), not with Fn locked.
        let got = sends(&mut kb, &[(K::KEY_LEFTSHIFT, 1, 2000), (K::KEY_LEFTSHIFT, 0, 2050), (K::KEY_F7, 1, 2100), (K::KEY_F7, 0, 2200)]);
        assert_eq!(got, ["shift-once", "shift-off", "lang"]);
        let got = sends(&mut kb, &[(K::KEY_FN, 1, 3000), (K::KEY_SPACE, 1, 3010), (K::KEY_SPACE, 0, 3020), (K::KEY_FN, 0, 3030)]);
        assert_eq!(got, ["lang"]);
        let got = sends(&mut kb, &[(K::KEY_FN, 1, 4000), (K::KEY_FN, 0, 4010), (K::KEY_FN, 1, 4100), (K::KEY_FN, 0, 4110), (K::KEY_SPACE, 1, 4200)]);
        assert_eq!(got, ["fn-once", "fn-lock", " "]);
        // The 9-key pad keeps its keys as they were.
        let mut t9 = Keyboard::new(true, &layer, Some("sym"));
        assert_eq!(sends(&mut t9, &[(K::KEY_F7, 1, 0), (K::KEY_F7, 0, 10)]), ["sym"]);
    }

    #[test]
    fn a_boards_keymap_reads_its_keys_as_ours() {
        // A KaiOS phone's keypad: KEY_MENU and KEY_BACK are the soft keys,
        // KEY_1 the 9-key 1 (held: its long press), KEY_POWER the red key.
        let keymap: HashMap<u16, u16> = [(K::KEY_MENU, K::KEY_F1), (K::KEY_BACK, K::KEY_F2), (K::KEY_1, K::KEY_NUMERIC_1), (K::KEY_POWER, K::KEY_F4)]
            .iter()
            .map(|(a, b)| (a.code(), b.code()))
            .collect();
        assert_eq!(remap(&keymap, K::KEY_MENU), K::KEY_F1);
        assert_eq!(remap(&keymap, K::KEY_POWER), K::KEY_F4);
        assert_eq!(remap(&keymap, K::KEY_UP), K::KEY_UP);
        assert_eq!(remap(&HashMap::new(), K::KEY_MENU), K::KEY_MENU);
        let empty = HashMap::new();
        let mut t9 = Keyboard::new(true, &empty, None);
        let seq: Vec<(KeyCode, i32, u64)> = [(K::KEY_MENU, 1, 0), (K::KEY_MENU, 0, 50), (K::KEY_BACK, 1, 100), (K::KEY_BACK, 0, 150), (K::KEY_1, 1, 200), (K::KEY_1, 2, 900), (K::KEY_1, 0, 950), (K::KEY_1, 1, 1000), (K::KEY_1, 0, 1050), (K::KEY_POWER, 1, 1100)]
            .iter()
            .map(|&(c, v, ms)| (remap(&keymap, c), v, ms))
            .collect();
        assert_eq!(sends(&mut t9, &seq), ["tab", "f2", "1+long", "1", "f4"]);
    }

    // PHONE_PAINT_PLAY's key names are the ones the keyboards send, a
    // character the key that types it: a 9-key pad's digits on a t9 phone,
    // a letter's key on a keyboard.
    #[test]
    fn a_played_key_is_the_key_that_sends_its_name() {
        for name in ["up", "down", "enter", "esc", "tab", "backspace", "f2", "f4", "call", "first", "last", "pageup", "delete"] {
            assert_eq!(play_code(name).and_then(named), Some(name));
        }
        for bad in ["power", "voldown", "ab", ""] {
            assert_eq!(play_code(bad), None, "{bad}");
        }
        let empty = HashMap::new();
        let mut t9 = Keyboard::new(true, &empty, None);
        let taps: Vec<(KeyCode, i32, u64)> = "5*#0".chars().flat_map(|c| [(play_code(&c.to_string()).unwrap(), 1, 0), (play_code(&c.to_string()).unwrap(), 0, 50)]).collect();
        assert_eq!(sends(&mut t9, &taps), ["5", "*", "#", "0"]);
        let layer = phone_layer();
        let mut kb = Keyboard::new(false, &layer, None);
        assert_eq!(play_code("w"), Some(K::KEY_W));
        assert_eq!(sends(&mut kb, &[(K::KEY_W, 1, 0), (K::KEY_W, 0, 50)]), ["w"]);
    }

    // Both volume keys pressed together (the second within 150 ms) step
    // nothing, their repeats neither: held to the long press they are
    // `a11y` `long`, held 3 s the accessibility shortcut, each once; a
    // squeeze let go sooner is nothing at all (017's magnifier came from
    // 15 ms of both down). One alone steps as ever, 150 ms late or as it
    // is let go; a second pressed after the window steps too, no pair.
    #[test]
    fn both_volume_keys_held_are_the_accessibility_shortcut() {
        const TICK: i32 = crate::keygate::TICK;
        let (down, up) = (K::KEY_VOLUMEDOWN, K::KEY_VOLUMEUP);
        let empty = HashMap::new();
        let mut t9 = Keyboard::new(true, &empty, None);
        let squeeze = [(down, 1, 0), (up, 1, 20), (down, 0, 35), (up, 2, 270), (up, 0, 300)];
        assert_eq!(sends(&mut t9, &squeeze), Vec::<String>::new());
        let squeeze = [(down, 1, 0), (up, 1, 40), (up, 2, 300), (up, TICK, 640), (down, 0, 1320), (up, 0, 1330), (up, 1, 2000), (up, 0, 2050)];
        assert_eq!(sends(&mut t9, &squeeze), ["a11y+long", "volup"]);
        let held = [(up, 1, 0), (down, 1, 10), (down, TICK, 610), (down, 2, 700), (down, TICK, 3009), (down, TICK, 3010), (down, 2, 3100), (down, TICK, 3500), (down, 0, 3600), (up, 2, 3700), (up, 0, 3800)];
        assert_eq!(sends(&mut t9, &held), ["a11y+long", "a11y"]);
        // Let go of one and pressed again: the pair is spent.
        let again = [(up, 1, 0), (down, 1, 10), (down, 0, 100), (down, 1, 200), (down, TICK, 3500), (down, 0, 3600), (up, 0, 3700)];
        assert_eq!(sends(&mut t9, &again), Vec::<String>::new());
        let late = [(down, 1, 0), (down, TICK, 150), (up, 1, 400), (up, TICK, 3500), (up, 0, 3600), (down, 0, 3700)];
        assert_eq!(sends(&mut t9, &late), ["voldown", "volup"]);
        let tap = [(down, 1, 0), (down, 0, 60), (up, 1, 500), (up, 2, 760), (up, 0, 800)];
        assert_eq!(sends(&mut t9, &tap), ["voldown", "volup", "volup"], "the first repeat after its press");
        let lost = [(down, 1, 0), (down, 1, 50), (down, 0, 100)];
        assert_eq!(sends(&mut t9, &lost), ["voldown"], "a press read twice is no pair");
        assert_eq!(t9.due(), None);
        // The key loop's wake: the lone key's press at 150 ms, the pair's
        // long press and shortcut at their times.
        let t0 = Instant::now();
        let ms = |n: u64| t0 + Duration::from_millis(n);
        assert!(t9.key(down, 1, ms(0)).is_empty());
        assert_eq!(t9.due(), Some(ms(150)));
        assert!(t9.fire(ms(149)).is_empty());
        assert_eq!(t9.fire(ms(150)), [serde_json::json!({"t": "key", "key": "voldown", "text": ""})]);
        t9.key(down, 0, ms(200));
        t9.key(up, 1, ms(1000));
        assert!(t9.key(down, 1, ms(1100)).is_empty());
        assert_eq!(t9.due(), Some(ms(1700)));
        assert_eq!(t9.fire(ms(1700)), [serde_json::json!({"t": "key", "key": "a11y", "text": "", "long": true})]);
        assert_eq!(t9.due(), Some(ms(4100)));
        assert_eq!(t9.fire(ms(4100)), [serde_json::json!({"t": "key", "key": "a11y", "text": ""})]);
        assert_eq!(t9.due(), None);
    }

    // The OnePlus 6T's keys are two devices, each read on its own: the power
    // key (pm8941_pwrkey) and both volume keys (gpio-keys "Volume keys").
    // The power key held with one volume key, either first, for 0.1 to 3 s,
    // is the power key's press and that key's steps, never the
    // accessibility shortcut: only the two volume keys make it, and only
    // held 3 s, not the moment a squeeze across the volume rocker presses
    // both.
    #[test]
    fn the_power_key_with_a_volume_key_is_no_shortcut() {
        let t = Timing::default();
        let volume = |events: &[(KeyCode, i32, u64)], until: u64| -> Vec<String> {
            let empty = HashMap::new();
            let mut kb = Keyboard::new(false, &empty, None);
            let mut gate = Gate::default();
            let t0 = Instant::now();
            let (mut out, mut i) = (Vec::new(), 0);
            for now in 0..=until {
                let at = t0 + Duration::from_millis(now);
                let mut due = Vec::new();
                while i < events.len() && events[i].2 <= now {
                    due.extend(gate.event(events[i].0, events[i].1, at, &t));
                    i += 1;
                }
                if gate.due(&t).is_some_and(|d| d <= at) {
                    due.extend(gate.fire(at, &t));
                }
                let mut sent = Vec::new();
                for (code, value) in due {
                    sent.extend(kb.key(code, value, at));
                }
                if kb.due().is_some_and(|d| d <= at) {
                    sent.extend(kb.fire(at));
                }
                out.extend(sent.iter().map(|m| m["key"].as_str().unwrap_or_default().to_string()));
            }
            out
        };
        let power = |down: u64, up: u64| -> Vec<serde_json::Value> {
            let t0 = Instant::now();
            let mut k = PowerKey::default();
            k.press(t0 + Duration::from_millis(down));
            let mut out: Vec<_> = (down..up).filter_map(|ms| k.held(t0 + Duration::from_millis(ms), t.power_long, DOWN)).collect();
            out.extend(k.release(t0 + Duration::from_millis(up), t.power_long));
            out
        };
        for hold in [100, 300, 600, 1000, 3000] {
            for (p, v) in [(0, 50), (50, 0)] {
                for key in [K::KEY_VOLUMEDOWN, K::KEY_VOLUMEUP] {
                    let got = volume(&[(key, 1, v), (key, 0, v + hold)], v + hold + 100);
                    let name = named(key).unwrap();
                    assert!(!got.is_empty() && got.iter().all(|k| k == name), "power at {p} ms, {name} at {v} ms, held {hold} ms: {got:?}");
                    let pressed = power(p, p + hold);
                    assert_eq!(pressed.len(), 1, "held {hold} ms: {pressed:?}");
                    assert_eq!(pressed[0]["long"] == serde_json::json!(true), hold >= 600, "held {hold} ms: {pressed:?}");
                }
            }
        }
        let squeezed = volume(&[(K::KEY_VOLUMEDOWN, 1, 0), (K::KEY_VOLUMEUP, 1, 20), (K::KEY_VOLUMEDOWN, 0, 35), (K::KEY_VOLUMEUP, 0, 300)], 400);
        assert!(squeezed.is_empty(), "15 ms of both down: {squeezed:?}");
        let held = volume(&[(K::KEY_VOLUMEDOWN, 1, 0), (K::KEY_VOLUMEUP, 1, 20), (K::KEY_VOLUMEDOWN, 0, 3100), (K::KEY_VOLUMEUP, 0, 3110)], 3200);
        assert_eq!(held, ["a11y", "a11y"], "the long press at 620 ms, the shortcut at 3020 ms");
    }

    // The long press is the shell's: due at its time whether the key
    // repeats or not (TICK), once.
    #[test]
    fn the_long_press_takes_its_time() {
        let empty = HashMap::new();
        let mut t9 = Keyboard::new(true, &empty, None);
        t9.timing.long = Duration::from_millis(1500);
        let got = sends(&mut t9, &[(K::KEY_NUMERIC_5, 1, 0), (K::KEY_NUMERIC_5, 2, 700), (K::KEY_NUMERIC_5, crate::keygate::TICK, 1500), (K::KEY_NUMERIC_5, 2, 1600), (K::KEY_NUMERIC_5, 0, 1700)]);
        assert_eq!(got, ["5+long"]);
        let got = sends(&mut t9, &[(K::KEY_NUMERIC_5, 1, 0), (K::KEY_NUMERIC_5, 2, 700), (K::KEY_NUMERIC_5, 0, 800)]);
        assert_eq!(got, ["5"], "let go before 1.5 s: a press");
        let layer = phone_layer();
        let mut kb = Keyboard::new(false, &layer, None);
        kb.timing.long = Duration::from_millis(400);
        let got = sends(&mut kb, &[(K::KEY_W, 1, 0), (K::KEY_W, crate::keygate::TICK, 400), (K::KEY_W, 0, 500), (K::KEY_F4, 1, 1000), (K::KEY_F4, crate::keygate::TICK, 1400)]);
        assert_eq!(got, ["w", "w+long+retype", "f4", "f4+long"]);
    }

    // OK where a long OK runs an action on the focus (the shell's keys
    // message's ok_long): its press goes as it comes up, held to the long
    // press that alone, its repeats nothing, on the 9-key pad and a full
    // keyboard alike; a press begun before the shell said otherwise ends
    // as it began. Elsewhere OK goes as it goes down and repeats, as ever.
    // Before, OK never went long.
    #[test]
    fn ok_held_where_a_long_ok_means_something() {
        let (empty, layer) = (HashMap::new(), phone_layer());
        for (what, mut kb) in [("9-key", Keyboard::new(true, &empty, None)), ("full", Keyboard::new(false, &layer, Some("sym")))] {
            kb.timing.long = Duration::from_millis(600);
            let held = [(K::KEY_ENTER, 1, 0), (K::KEY_ENTER, 2, 300), (K::KEY_ENTER, 0, 400)];
            assert_eq!(sends(&mut kb, &held), ["enter", "enter"], "{what}: as ever, its press and its repeat");
            kb.timing.ok_long = true;
            assert_eq!(sends(&mut kb, &held), ["enter"], "{what}: let go before the long press, one press as it comes up");
            let long = [(K::KEY_ENTER, 1, 0), (K::KEY_ENTER, 2, 300), (K::KEY_ENTER, crate::keygate::TICK, 600), (K::KEY_ENTER, 2, 700), (K::KEY_ENTER, 0, 900)];
            assert_eq!(sends(&mut kb, &long), ["enter+long"], "{what}: held");
            assert!(sends(&mut kb, &[(K::KEY_ENTER, 1, 0)]).is_empty(), "{what}");
            kb.timing.ok_long = false;
            assert_eq!(sends(&mut kb, &[(K::KEY_ENTER, 0, 100)]), ["enter"], "{what}: told otherwise while it was down");
            assert_eq!(sends(&mut kb, &[(K::KEY_ENTER, 1, 0), (K::KEY_ENTER, 0, 100)]), ["enter"], "{what}: then as ever");
        }
    }

    // Alt + a key is the key held (as Alt does in a terminal); with sticky
    // keys Alt, Ctrl and Shift need not be held: tapped, they are for the
    // next key, and Shift latches on any keyboard.
    #[test]
    fn alt_and_sticky_keys() {
        let empty = HashMap::new();
        let mut pc = Keyboard::new(false, &empty, None);
        let got = sends(&mut pc, &[(K::KEY_LEFTALT, 1, 0), (K::KEY_W, 1, 10), (K::KEY_W, 2, 300), (K::KEY_W, 0, 400), (K::KEY_BACKSPACE, 1, 500), (K::KEY_LEFTALT, 0, 600), (K::KEY_W, 1, 700)]);
        assert_eq!(got, ["w+long", "backspace+long", "w"]);
        // Without sticky keys a tap of Shift, Ctrl or Alt alone does nothing.
        let got = sends(&mut pc, &[(K::KEY_LEFTSHIFT, 1, 0), (K::KEY_LEFTSHIFT, 0, 50), (K::KEY_A, 1, 100), (K::KEY_LEFTCTRL, 1, 200), (K::KEY_LEFTCTRL, 0, 250), (K::KEY_C, 1, 300), (K::KEY_LEFTALT, 1, 400), (K::KEY_LEFTALT, 0, 450), (K::KEY_E, 1, 500)]);
        assert_eq!(got, ["a", "c", "e"]);
        pc.timing.sticky = true;
        let got = sends(&mut pc, &[(K::KEY_LEFTSHIFT, 1, 0), (K::KEY_LEFTSHIFT, 0, 50), (K::KEY_A, 1, 100), (K::KEY_A, 0, 120), (K::KEY_B, 1, 200)]);
        assert_eq!(got, ["shift-once", "shift-off", "A", "b"]);
        let got = sends(&mut pc, &[(K::KEY_LEFTCTRL, 1, 0), (K::KEY_LEFTCTRL, 0, 50), (K::KEY_C, 1, 100), (K::KEY_C, 0, 120), (K::KEY_C, 1, 200)]);
        assert_eq!(got, ["copy", "c"]);
        let got = sends(&mut pc, &[(K::KEY_LEFTALT, 1, 0), (K::KEY_LEFTALT, 0, 50), (K::KEY_E, 1, 100), (K::KEY_E, 0, 120), (K::KEY_E, 1, 200)]);
        assert_eq!(got, ["e+long", "e"]);
        // Shift tapped then an arrow: one step selected.
        let got = sends(&mut pc, &[(K::KEY_LEFTSHIFT, 1, 0), (K::KEY_LEFTSHIFT, 0, 50), (K::KEY_RIGHT, 1, 100), (K::KEY_RIGHT, 1, 200)]);
        assert_eq!(got, ["shift-once", "right+shift", "shift-off", "right"]);
        // Held with a key, a modifier is not latched by letting it go.
        let got = sends(&mut pc, &[(K::KEY_LEFTCTRL, 1, 0), (K::KEY_A, 1, 10), (K::KEY_A, 0, 20), (K::KEY_LEFTCTRL, 0, 50), (K::KEY_A, 1, 100)]);
        assert_eq!(got, ["selectall", "a"]);
    }

    #[test]
    fn held_backspace_deletes_words() {
        let layer = phone_layer();
        let mut kb = Keyboard::new(false, &layer, Some("sym"));
        let got = sends(&mut kb, &[(K::KEY_BACKSPACE, 1, 0), (K::KEY_BACKSPACE, 2, 300), (K::KEY_BACKSPACE, 2, 650), (K::KEY_BACKSPACE, 0, 700), (K::KEY_BACKSPACE, 1, 800)]);
        assert_eq!(got, ["backspace", "backspace", "backspace+long", "backspace"]);
        let mut t9 = Keyboard::new(true, &layer, None);
        let got = sends(&mut t9, &[(K::KEY_BACKSPACE, 1, 0), (K::KEY_BACKSPACE, 2, 650)]);
        assert_eq!(got, ["backspace", "backspace"]);
    }

    #[test]
    fn fn_types_the_second_legend() {
        let layer: HashMap<String, String> = [("w", "1"), (".", "0")].iter().map(|(k, v)| (k.to_string(), v.to_string())).collect();
        assert_eq!(fn_char(&layer, 'w'), Some('1'));
        assert_eq!(fn_char(&layer, 'W'), Some('1'));
        assert_eq!(fn_char(&layer, '.'), Some('0'));
        assert_eq!(fn_char(&layer, 'q'), None);
    }

    #[test]
    fn a_bigger_screen_shows_the_device_in_its_middle() {
        assert_eq!(letterbox((1920, 1080), (480, 640)), Some((720, 220)));
        assert_eq!(letterbox((480, 640), (480, 640)), None);
        assert_eq!(letterbox((640, 480), (480, 640)), None);
        assert_eq!(letterbox((320, 240), (480, 640)), None);
        assert_eq!(letterbox((1920, 1080), (0, 0)), None);
        // A whole phone's frame, its panel less the inset rows (sku.json):
        // the notch and the rounded corners stay dark.
        assert_eq!(letterbox((1080, 2340), (1080, 2180)), Some((0, 80)));
    }

    const LONG: Duration = Duration::from_millis(600);
    const DOWN: fn() -> Option<bool> = || Some(true);

    #[test]
    fn the_power_key_is_short_or_held() {
        assert_eq!(power_key(Duration::from_millis(120), LONG), serde_json::json!({"t": "key", "key": "power", "text": "", "ms": 120}));
        assert_eq!(power_key(LONG, LONG)["long"], serde_json::json!(true));
        assert_eq!(power_key(Duration::from_millis(550), Duration::from_millis(500))["long"], serde_json::json!(true), "the shell's power_long");
    }

    #[test]
    fn a_power_key_without_repeats_is_long_while_still_held() {
        let t0 = Instant::now();
        let mut k = PowerKey::default();
        assert_eq!(k.due(t0, LONG), None);
        k.press(t0);
        assert_eq!(k.due(t0, LONG), Some(LONG));
        assert_eq!(k.due(t0 + Duration::from_millis(200), LONG), Some(LONG - Duration::from_millis(200)));
        assert_eq!(k.held(t0 + Duration::from_millis(599), LONG, DOWN), None);
        assert_eq!(k.held(t0 + LONG, LONG, DOWN).unwrap()["long"], serde_json::json!(true));
        assert_eq!(k.due(t0 + LONG, LONG), None);
        assert_eq!(k.held(t0 + Duration::from_millis(900), LONG, DOWN), None);
        assert_eq!(k.release(t0 + Duration::from_secs(2), LONG), None);
        assert_eq!(k.due(t0 + Duration::from_secs(2), LONG), None);
        // Where the kernel cannot say, the events decide.
        k.press(t0 + Duration::from_secs(3));
        assert_eq!(k.held(t0 + Duration::from_millis(3600), LONG, || None).unwrap()["long"], serde_json::json!(true));
    }

    #[test]
    fn a_short_power_press_goes_on_release() {
        let t0 = Instant::now();
        let mut k = PowerKey::default();
        k.press(t0);
        let m = k.release(t0 + Duration::from_millis(150), LONG).unwrap();
        assert_eq!(m, serde_json::json!({"t": "key", "key": "power", "text": "", "ms": 150}));
        assert_eq!(k.release(t0 + Duration::from_millis(160), LONG), None);
        k.press(t0 + Duration::from_secs(1));
        assert_eq!(k.release(t0 + Duration::from_millis(1700), LONG).unwrap()["long"], serde_json::json!(true));
    }

    #[test]
    fn a_repeating_power_key_is_long_once() {
        let t0 = Instant::now();
        let mut k = PowerKey::default();
        k.press(t0);
        assert_eq!(k.held(t0 + Duration::from_millis(250), LONG, DOWN), None);
        assert!(k.held(t0 + Duration::from_millis(650), LONG, DOWN).is_some());
        assert_eq!(k.held(t0 + Duration::from_millis(700), LONG, DOWN), None);
        assert_eq!(k.release(t0 + Duration::from_millis(800), LONG), None);
    }

    // The release never reached the renderer, but the kernel has the key
    // up when the long press comes due: it was a short press (the screen
    // goes off), not the power menu; the release arriving after all says
    // nothing more, and the next press starts over. Before, the timer sent
    // the long press for a tap whose release was lost.
    #[test]
    fn a_lost_release_is_a_short_press() {
        let t0 = Instant::now();
        let mut k = PowerKey::default();
        k.press(t0);
        let m = k.held(t0 + LONG, LONG, || Some(false)).unwrap();
        assert_eq!(m, serde_json::json!({"t": "key", "key": "power", "text": ""}));
        assert_eq!(k.due(t0 + LONG, LONG), None, "not held any more");
        assert_eq!(k.release(t0 + Duration::from_millis(700), LONG), None);
        k.press(t0 + Duration::from_secs(1));
        assert_eq!(k.release(t0 + Duration::from_millis(1100), LONG).unwrap()["ms"], serde_json::json!(100));
    }

    // Pressed ten times 150 ms apart: ten short presses, no long one,
    // whatever the timer says between them.
    #[test]
    fn rapid_power_presses_are_each_short() {
        let t0 = Instant::now();
        let mut k = PowerKey::default();
        let mut sent = Vec::new();
        for i in 0..10u64 {
            let at = t0 + Duration::from_millis(150 * i);
            k.press(at);
            sent.extend(k.held(at + Duration::from_millis(30), LONG, DOWN));
            sent.extend(k.release(at + Duration::from_millis(70), LONG));
        }
        assert_eq!(sent.len(), 10);
        assert!(sent.iter().all(|m| m["long"].is_null() && m["ms"] == serde_json::json!(70)), "{sent:?}");
    }

    // The charger's keys (power_down): the press goes as it goes down,
    // with how long before the read the kernel had it down, and the hold
    // counts from the kernel's key-down. The press that woke the phone,
    // read 700 ms late, is long 2 s after it went down, not 2 s after the
    // read; a tap read late with its release is still the tap it was.
    // Before, the hold counted from the read, and the first hold after a
    // suspend fell short (report 009). The Shell's keys as before.
    #[test]
    fn a_press_read_late_is_held_from_the_kernels_key_down() {
        let t0 = Instant::now();
        let ms = Duration::from_millis;
        let t = Timing { power_long: ms(2000), power_down: true, ..Timing::default() };
        let mut k = PowerKey::default();
        assert_eq!(k.event(1, t0, t0 + ms(700), &t), Some(serde_json::json!({"t": "key", "key": "power", "text": "", "down": true, "ms": 700})));
        assert_eq!(k.due(t0 + ms(700), t.power_long), Some(ms(1300)));
        assert_eq!(k.held(t0 + ms(1999), t.power_long, DOWN), None);
        assert_eq!(k.held(t0 + ms(2000), t.power_long, DOWN), Some(power_key(ms(2000), t.power_long)));
        assert_eq!(k.event(0, t0 + ms(2500), t0 + ms(2500), &t), None);
        let t1 = t0 + ms(5000);
        assert_eq!(k.event(1, t1, t1 + ms(800), &t).unwrap()["ms"], serde_json::json!(800));
        assert_eq!(k.event(0, t1 + ms(150), t1 + ms(800), &t), Some(power_key(ms(150), t.power_long)));

        let shell = Timing { power_long: ms(600), ..Timing::default() };
        let t2 = t0 + ms(10_000);
        assert_eq!(k.event(1, t2, t2 + ms(700), &shell), None);
        assert_eq!(k.due(t2 + ms(700), shell.power_long), Some(ms(600)));
        assert_eq!(k.event(0, t2 + ms(800), t2 + ms(900), &shell), Some(power_key(ms(200), shell.power_long)));
    }

    // Each power key line reaches the shared stderr stream in one write,
    // its newline included. eprintln!'s way (the old power_log) wrote
    // "phone-paint: power key ", "down" and "\n" apart, and r172's QEMU
    // charger test found phone-charger's line between the first two.
    #[test]
    fn a_power_key_line_is_one_write() {
        use std::io::Write;
        #[derive(Default)]
        struct Writes(Vec<Vec<u8>>);
        impl Write for Writes {
            fn write(&mut self, b: &[u8]) -> std::io::Result<usize> {
                self.0.push(b.to_vec());
                Ok(b.len())
            }
            fn flush(&mut self) -> std::io::Result<()> {
                Ok(())
            }
        }
        let lines = [
            (power_line("down", None), "phone-paint: power key down\n"),
            (power_line("up", Some(&serde_json::json!({"ms": 185}))), "phone-paint: power key up: short press (185 ms)\n"),
            (power_line("held", Some(&serde_json::json!({"long": true, "ms": 2000}))), "phone-paint: power key held: long press (2000 ms)\n"),
            (power_line("up", Some(&serde_json::json!({}))), "phone-paint: power key up: short press (the kernel has it up: its release was lost)\n"),
        ];
        for (line, want) in lines {
            let mut w = Writes::default();
            log_line(&mut w, &line);
            assert_eq!(w.0, vec![want.as_bytes().to_vec()]);
        }
        let mut old = Writes::default();
        let event = String::from("down");
        writeln!(old, "phone-paint: power key {event}").unwrap();
        assert_eq!(old.0.len(), 3, "{:?}", old.0);
    }

    type Read = Option<Vec<(EventSummary, crate::perf::Stamp)>>;

    /// A key device whose reads are a test's steps: each is given until
    /// when the loop waits and says what was read (None: the time ran
    /// out); the device goes once they run out. The kernel has every key
    /// down.
    #[derive(Default)]
    struct Script<'a>(VecDeque<Box<dyn FnMut(Option<Instant>) -> Read + 'a>>);

    impl<'a> Script<'a> {
        fn then(mut self, step: impl FnMut(Option<Instant>) -> Read + 'a) -> Script<'a> {
            self.0.push_back(Box::new(step));
            self
        }
    }

    impl KeySource for Script<'_> {
        fn read(&mut self, until: Option<Instant>) -> std::io::Result<Read> {
            let mut step = self.0.pop_front().ok_or(std::io::ErrorKind::NotConnected)?;
            Ok(step(until))
        }

        fn down(&self, _: KeyCode) -> Option<bool> {
            Some(true)
        }
    }

    thread_local! {
        static SENT: std::cell::RefCell<Vec<serde_json::Value>> = const { std::cell::RefCell::new(Vec::new()) };
    }

    fn record(m: &serde_json::Value) {
        SENT.with(|s| s.borrow_mut().push(m.clone()));
    }

    /// What key_loop sent for the steps, the timing as it starts.
    fn run_keys(timing: &KeyTiming, steps: Script) -> Vec<serde_json::Value> {
        let (pointer, _moves) = std::sync::mpsc::channel();
        SENT.with(|s| s.borrow_mut().clear());
        key_loop(steps, 1, false, false, &HashMap::new(), &HashMap::new(), None, record, &pointer, timing);
        SENT.with(|s| s.take())
    }

    fn ev(code: KeyCode, value: i32, ago: Duration) -> (EventSummary, crate::perf::Stamp) {
        let stamp = crate::perf::Stamp { at: crate::perf::mono().saturating_sub(ago), src: crate::perf::Source::Kernel };
        (evdev::KeyEvent::new(code, value).into(), stamp)
    }

    // phone-charger's keys message (power_down) came while the loop waited
    // for the first press: the press goes by it, as it goes down, and the
    // hold counts from the kernel's key-down; a key read after slow keys
    // came is held back. Before, what was read went by the timing of when
    // the wait began: the first press after the charger started sent no
    // down (its screen stayed dark until the hold's end), and its hold
    // counted from the read (report 009).
    #[test]
    fn what_is_read_goes_by_the_timing_when_it_is_read() {
        let ms = Duration::from_millis;
        let timing = KeyTiming::default();
        let pressed = std::cell::Cell::new(Duration::ZERO);
        let steps = Script::default()
            .then(|until| {
                assert_eq!(until, None, "nothing due: the loop waits for a key");
                timing.set(&serde_json::json!({"t": "keys", "power_long": 2000, "power_down": true}));
                pressed.set(crate::perf::mono());
                Some(vec![ev(KeyCode::KEY_POWER, 1, ms(700))])
            })
            .then(|until| {
                let left = until.expect("the long press is due").saturating_duration_since(Instant::now());
                // Off by what the loop took since the press, no more: the
                // hold once, the time due once more (stamped's and the
                // loop's readings of the clock).
                let took = crate::perf::mono() - pressed.get();
                let sent = SENT.with(|s| s.borrow().clone());
                assert!(sent.len() == 1 && sent[0]["key"] == "power" && sent[0]["down"] == true && sent[0]["dev"] == 1, "the press goes as it goes down: {sent:?}");
                assert!(sent[0]["ms"].as_u64().is_some_and(|n| n >= 700 && u128::from(n) <= (ms(700) + took).as_millis()), "{sent:?}, {took:?}");
                assert!(left <= ms(1300) && left + took * 2 >= ms(1300), "2 s from the kernel's key-down: {left:?}, {took:?}");
                Some(vec![ev(KeyCode::KEY_POWER, 0, ms(0))])
            })
            .then(|_| {
                timing.set(&serde_json::json!({"t": "keys", "slow": 500}));
                Some(vec![ev(KeyCode::KEY_A, 1, ms(0))])
            });
        let sent = run_keys(&timing, steps);
        assert_eq!(sent.len(), 2, "{sent:?}");
        assert!(sent[1]["down"].is_null() && sent[1]["long"].is_null(), "the short press, and no a: {sent:?}");
    }

    // On a 9-key phone with a keypad of its own, every key of a USB or
    // Bluetooth keyboard beside the pad says it is a full keyboard's
    // ("full"), for the Shell's input method to take its letters as pinyin
    // and its digits as digits; the pad's keys, a keyboard that stands in
    // for the pad (the emulator's) and a keyboard phone's keyboards say
    // nothing. Before, no key said which keyboard it came from.
    #[test]
    fn a_full_keyboard_beside_the_9_key_pad_says_so() {
        let ms = Duration::from_millis;
        let timing = KeyTiming::default();
        let yes = serde_json::Value::Bool(true);
        for (what, nine_key, bus, own, full) in [
            ("ref-t9's keypad", true, "", true, false),
            ("a Bluetooth keyboard on ref-t9", true, "bluetooth", true, true),
            ("a USB keyboard on ref-flip", true, "usb", true, true),
            ("the emulator's keyboard on qemu-t9", true, "usb", false, false),
            ("a USB keyboard on ref-qwerty", false, "usb", true, false),
        ] {
            let steps = Script::default().then(|_| Some(vec![ev(KeyCode::KEY_DOWN, 1, ms(0)), ev(KeyCode::KEY_DOWN, 0, ms(0)), ev(KeyCode::KEY_5, 1, ms(0)), ev(KeyCode::KEY_5, 0, ms(0))]));
            let (pointer, _moves) = std::sync::mpsc::channel();
            SENT.with(|s| s.borrow_mut().clear());
            key_loop(steps, 2, nine_key_pad(nine_key, own, bus), full_keyboard(nine_key, own, bus), &HashMap::new(), &HashMap::new(), None, record, &pointer, &timing);
            let sent = SENT.with(|s| s.take());
            let keys: Vec<_> = sent.iter().map(|m| (m["key"].as_str().unwrap_or_default(), m["text"].as_str().unwrap_or_default())).collect();
            assert_eq!(keys, [("down", ""), ("", "5")], "{what}: {sent:?}");
            for m in &sent {
                assert_eq!(m.get("full"), full.then_some(&yes), "{what}: {m}");
                assert_eq!(m["dev"], 2, "{what}: {m}");
            }
        }
    }

    // The power key's long press came due while the shell lengthened it:
    // the timer goes by the new length. Before, the old one sent the long
    // press.
    #[test]
    fn the_timer_goes_by_the_timing_when_it_runs_out() {
        let ms = Duration::from_millis;
        let timing = KeyTiming::default();
        timing.set(&serde_json::json!({"t": "keys", "power_long": 200}));
        let steps = Script::default()
            .then(|_| Some(vec![ev(KeyCode::KEY_POWER, 1, ms(0))]))
            .then(|until| {
                timing.set(&serde_json::json!({"t": "keys", "power_long": 2000}));
                std::thread::sleep(until.expect("the long press is due").saturating_duration_since(Instant::now()));
                None
            })
            .then(|_| Some(vec![ev(KeyCode::KEY_POWER, 0, ms(0))]));
        let sent = run_keys(&timing, steps);
        assert_eq!(sent.len(), 1, "{sent:?}");
        assert!(sent[0]["long"].is_null() && sent[0]["ms"].as_u64().is_some_and(|n| n >= 200), "the short press: {sent:?}");
    }

    // Each power key message says when the event it goes on was (`at`,
    // CLOCK_MONOTONIC microseconds): a short press the kernel's stamp of
    // its release, however late it is read; a long press without repeats
    // the moment the timer made it. The shell counts the SOS's and the
    // double press's presses by it. Before, no message said it, the shell
    // timed a press by when its loop took it, and a loop held up between
    // two presses split the burst.
    #[test]
    fn power_messages_say_when_their_event_was() {
        let ms = Duration::from_millis;
        let timing = KeyTiming::default();
        timing.set(&serde_json::json!({"t": "keys", "power_long": 200}));
        let released = std::cell::Cell::new(Duration::ZERO);
        let due = std::cell::Cell::new(Duration::ZERO);
        let steps = Script::default()
            .then(|_| {
                let up = ev(KeyCode::KEY_POWER, 0, ms(800));
                released.set(up.1.at);
                Some(vec![ev(KeyCode::KEY_POWER, 1, ms(900)), up])
            })
            .then(|_| Some(vec![ev(KeyCode::KEY_POWER, 1, ms(0))]))
            .then(|until| {
                std::thread::sleep(until.expect("the long press is due").saturating_duration_since(Instant::now()));
                due.set(crate::perf::mono());
                None
            })
            .then(|_| Some(vec![ev(KeyCode::KEY_POWER, 0, ms(0))]));
        let sent = run_keys(&timing, steps);
        assert_eq!(sent.len(), 2, "{sent:?}");
        let at = |m: &serde_json::Value| u128::from(m["at"].as_u64().unwrap_or(0));
        assert!(sent[0]["long"].is_null() && at(&sent[0]) == released.get().as_micros(), "the short press at its release: {sent:?}, {released:?}");
        assert!(sent[1]["long"] == true && at(&sent[1]) >= due.get().as_micros() && at(&sent[1]) <= crate::perf::mono().as_micros(), "the long press when the timer made it: {sent:?}, {due:?}");
    }

    // Every key message says when the event it goes on was, not only the
    // power key's: the end key's press the kernel's stamp of its key-down
    // however late it is read (where the board has no power key the shell
    // counts the end key's double press by it), a letter its press's, a
    // volume key whose press waited for the other the moment the timer let
    // it go. Before, only the power key's said it, and the shell timed the
    // end key's double press by when it read the line.
    #[test]
    fn every_key_says_when_its_event_was() {
        let ms = Duration::from_millis;
        let timing = KeyTiming::default();
        let (end, letter, due) = (std::cell::Cell::new(Duration::ZERO), std::cell::Cell::new(Duration::ZERO), std::cell::Cell::new(Duration::ZERO));
        let steps = Script::default()
            .then(|_| {
                let down = ev(KeyCode::KEY_F4, 1, ms(700));
                end.set(down.1.at);
                Some(vec![down, ev(KeyCode::KEY_F4, 0, ms(650))])
            })
            .then(|_| {
                let down = ev(KeyCode::KEY_A, 1, ms(5));
                letter.set(down.1.at);
                Some(vec![down, ev(KeyCode::KEY_A, 0, ms(0))])
            })
            .then(|_| Some(vec![ev(KeyCode::KEY_VOLUMEUP, 1, ms(0))]))
            .then(|until| {
                std::thread::sleep(until.expect("the volume key's press is due").saturating_duration_since(Instant::now()));
                due.set(crate::perf::mono());
                None
            })
            .then(|_| Some(vec![ev(KeyCode::KEY_VOLUMEUP, 0, ms(0))]));
        let sent = run_keys(&timing, steps);
        let at = |m: &serde_json::Value| u128::from(m["at"].as_u64().unwrap_or(0));
        let of = |name: &str| sent.iter().find(|m| m["key"] == name || m["text"] == name).unwrap_or_else(|| panic!("no {name}: {sent:?}"));
        assert_eq!(sent.len(), 3, "{sent:?}");
        assert_eq!(at(of("f4")), end.get().as_micros(), "the end key at its key-down: {sent:?}");
        assert_eq!(at(of("a")), letter.get().as_micros(), "the letter at its press: {sent:?}");
        let vol = at(of("volup"));
        assert!(vol >= due.get().as_micros() && vol <= crate::perf::mono().as_micros(), "the volume key when its wait ended: {sent:?}, {due:?}");
    }

    // OK (a key the Shell is told is "enter") tells the renderer's loop as
    // it goes down, before the Shell's key goes, and as it goes up
    // (paint's press): not its repeats, not other keys; with slow keys
    // once its press counts, and not at all let go before; the device
    // gone with OK down lets it go. Before, the loop heard nothing.
    #[test]
    fn ok_down_and_up_tell_the_loop() {
        let ms = Duration::from_millis;
        let timing = KeyTiming::default();
        let (pointer, events) = std::sync::mpsc::channel();
        let oks = || events.try_iter().filter_map(|e| if let Event::Ok(d) = e { Some(d) } else { None }).collect::<Vec<_>>();
        let sent_keys = || SENT.with(|s| s.borrow().iter().map(|m| m["key"].as_str().unwrap_or("").to_string()).collect::<Vec<_>>());
        let steps = Script::default()
            .then(|_| Some(vec![ev(KeyCode::KEY_DOWN, 1, ms(0)), ev(KeyCode::KEY_DOWN, 0, ms(0))]))
            .then(|_| {
                assert_eq!(oks(), Vec::<bool>::new(), "another key: nothing");
                Some(vec![ev(KeyCode::KEY_ENTER, 1, ms(0))])
            })
            .then(|_| {
                assert_eq!(oks(), [true], "down");
                assert_eq!(sent_keys().last().map(String::as_str), Some("enter"), "the Shell's key too");
                Some(vec![ev(KeyCode::KEY_ENTER, 2, ms(0)), ev(KeyCode::KEY_ENTER, 0, ms(0))])
            })
            .then(|_| {
                assert_eq!(oks(), [false], "up, its repeat nothing");
                timing.set(&serde_json::json!({"t": "keys", "slow": 200}));
                Some(vec![ev(KeyCode::KEY_ENTER, 1, ms(0)), ev(KeyCode::KEY_ENTER, 0, ms(0))])
            })
            .then(|_| Some(vec![ev(KeyCode::KEY_ENTER, 1, ms(0))]))
            .then(|until| {
                assert_eq!(oks(), Vec::<bool>::new(), "slow keys: let go before it counted, nothing; not counted yet, nothing");
                std::thread::sleep(until.expect("the slow key is due").saturating_duration_since(Instant::now()));
                None
            })
            .then(|_| {
                assert_eq!(oks(), [true], "slow keys: down once it counts");
                Some(vec![ev(KeyCode::KEY_ENTER, 0, ms(0))])
            })
            .then(|_| {
                assert_eq!(oks(), [false]);
                timing.set(&serde_json::json!({"t": "keys", "slow": 0}));
                Some(vec![ev(KeyCode::KEY_KPENTER, 1, ms(0))])
            });
        SENT.with(|s| s.borrow_mut().clear());
        key_loop(steps, 1, false, false, &HashMap::new(), &HashMap::new(), None, record, &pointer, &timing);
        assert_eq!(oks(), [true, false], "the keypad's Enter too; gone while down, up");
    }

    // OK held back where a long OK runs an action (ok_long) is down for the
    // renderer's loop from its press all the same, though the Shell hears
    // of it only as it comes up.
    #[test]
    fn ok_held_back_is_down_for_the_loop() {
        let ms = Duration::from_millis;
        let timing = KeyTiming::default();
        timing.set(&serde_json::json!({"t": "keys", "ok_long": true}));
        let (pointer, events) = std::sync::mpsc::channel();
        let oks = || events.try_iter().filter_map(|e| if let Event::Ok(d) = e { Some(d) } else { None }).collect::<Vec<_>>();
        let sent_keys = || SENT.with(|s| s.borrow().iter().map(|m| m["key"].as_str().unwrap_or("").to_string()).collect::<Vec<_>>());
        let steps = Script::default()
            .then(|_| Some(vec![ev(KeyCode::KEY_ENTER, 1, ms(0))]))
            .then(|_| {
                assert_eq!(oks(), [true], "down");
                assert_eq!(sent_keys(), Vec::<String>::new(), "the Shell's key not yet");
                Some(vec![ev(KeyCode::KEY_ENTER, 0, ms(0))])
            })
            .then(|_| {
                assert_eq!(oks(), [false], "up");
                assert_eq!(sent_keys(), ["enter"], "the Shell's key as it came up");
                Some(vec![ev(KeyCode::KEY_DOWN, 1, ms(0)), ev(KeyCode::KEY_DOWN, 0, ms(0))])
            });
        SENT.with(|s| s.borrow_mut().clear());
        key_loop(steps, 1, false, false, &HashMap::new(), &HashMap::new(), None, record, &pointer, &timing);
        assert_eq!(oks(), Vec::<bool>::new(), "another key: nothing");
    }

    // Off by no more than the time between the test's readings of the clock.
    #[test]
    fn a_kernel_stamp_is_on_instants_clock() {
        use crate::perf::{mono, Source, Stamp};
        let ago = Duration::from_millis(700);
        let (now, from) = (Instant::now(), mono());
        let late = now.duration_since(stamped(Stamp { at: from.saturating_sub(ago), src: Source::Kernel }, now));
        let took = mono() - from;
        assert!(late >= ago && late <= ago + took, "{late:?}, {took:?}");
        let from = mono();
        let read = now.duration_since(stamped(Stamp::now(Source::Read), now));
        let took = mono() - from;
        assert!(read <= took, "{read:?}, {took:?}");
    }

    // A flip whose event comes late is owed it: the late event pays for
    // that flip, and the next flip is still waited for. Before, the late
    // event was taken for the next flip's, so the next frame went into the
    // buffer still on the panel.
    #[test]
    fn a_late_flip_event_pays_for_its_own_flip() {
        let mut f = Flips::default();
        f.asked();
        f.gave_up();
        assert_eq!(f, Flips { pending: false, owed: 1 });
        f.asked();
        assert!(!f.event(), "the late event is the first flip's");
        assert!(f.busy(), "the second flip is still on its way");
        assert!(f.event(), "the second flip's own event");
        assert!(!f.busy());
        assert!(!f.event(), "an event for no flip changes nothing");
        assert_eq!(f, Flips::default());
    }

    #[test]
    fn rgba_becomes_xrgb() {
        let src = [10u8, 20, 30, 255, 1, 2, 3, 128];
        let mut dst = [0u8; 8];
        xrgb(&mut dst, &src);
        assert_eq!(dst, [30, 20, 10, 255, 3, 2, 1, 255]);
    }

    #[test]
    fn rgba_becomes_xbgr() {
        let src = [10u8, 20, 30, 255, 1, 2, 3, 128];
        let mut dst = [0u8; 8];
        xbgr(&mut dst, &src);
        assert_eq!(dst, [10, 20, 30, 255, 1, 2, 3, 255]);
    }

    // Primary planes of real drivers (their tables in Linux 6.18): XRGB8888
    // wherever it is offered, else the first of the other three; a plane of
    // none of them is refused, naming what it takes.
    #[test]
    fn the_buffers_take_a_format_the_plane_offers() {
        use DrmFourcc::*;
        let code = |f: DrmFourcc| f as u32;
        // virtio-gpu (QEMU): virtio_gpu_formats.
        assert_eq!(pick_format(Some(&[code(Xrgb8888)])), Ok(Format::Xrgb8888));
        // msm's DPU (the 6T's sdm845): plane_formats' first eight.
        let dpu = [Argb8888, Abgr8888, Rgba8888, Bgra8888, Xrgb8888, Rgbx8888, Bgrx8888, Xbgr8888].map(code);
        assert_eq!(pick_format(Some(&dpu)), Ok(Format::Xrgb8888), "XRGB8888 though ARGB8888 comes first");
        // tilcdc wired straight (TI AM335x): tilcdc_straight_formats.
        assert_eq!(pick_format(Some(&[Rgb565, Bgr888, Xbgr8888].map(code))), Ok(Format::Xbgr8888));
        assert_eq!(pick_format(Some(&[Abgr8888, Argb8888].map(code))), Ok(Format::Argb8888), "in the order of the four, not the plane's");
        assert_eq!(pick_format(Some(&[code(Abgr8888)])), Ok(Format::Abgr8888));
        // tilcdc's first revision: tilcdc_rev1_formats.
        let err = pick_format(Some(&[code(Rgb565)])).unwrap_err();
        assert!(err.ends_with("only RG16"), "{err}");
        assert_eq!(pick_format(None), Ok(Format::Xrgb8888), "no primary plane listed: the legacy calls' format");
        assert_eq!(fourcc_name(0x1234_5678), "0x12345678");
    }

    // The GPU path's buffers are in the display's format (gpu.rs): one
    // other than XRGB8888 is named through ADDFB2, which the legacy call
    // (a depth and bits per pixel) cannot do; a tiled layout needs its
    // modifier named in any format.
    #[test]
    fn gpu_buffers_name_their_format() {
        let names: Vec<String> = Format::ALL.iter().map(|f| fourcc_name(f.code())).collect();
        assert_eq!(names, ["XR24", "AR24", "XB24", "AB24"], "the codes GBM and EGL take are DRM's");
        let tiled = 0x0500_0000_0000_0001; // Qualcomm's compressed layout (DRM_FORMAT_MOD_QCOM_COMPRESSED)
        for modifier in [0, crate::gbm::MOD_INVALID] {
            assert_eq!(fb_call(Format::Xrgb8888, modifier), FbCall::Legacy, "XRGB8888, plain layout {modifier:#x}");
            for f in [Format::Argb8888, Format::Xbgr8888, Format::Abgr8888] {
                assert_eq!(fb_call(f, modifier), FbCall::Format, "{f:?}, plain layout {modifier:#x}");
            }
        }
        for f in Format::ALL {
            assert_eq!(fb_call(f, tiled), FbCall::Modifier, "{f:?} tiled");
        }
    }

    // The panel's controller need not be the first DRM device: card0 may be
    // a device that drives no panel, card1 may not be there at all.
    #[test]
    fn the_panel_is_looked_for_on_every_card() {
        let open = |path: &'static str| match path {
            "/dev/dri/card0" => Some(Err("no connected display".to_string())),
            "/dev/dri/card2" => Some(Ok(path)),
            _ => None,
        };
        assert_eq!(first_panel(&CARDS, open), Ok("/dev/dri/card2"));
        assert_eq!(first_panel(&CARDS, |_| None::<Result<(), String>>), Err("no /dev/dri/card*".to_string()));
        let none = |p: &'static str| (p != "/dev/dri/card1").then(|| Err::<(), String>("no connected display".to_string()));
        let said = first_panel(&CARDS, none).unwrap_err();
        assert!(said.starts_with("/dev/dri/card0: no connected display; /dev/dri/card2: no connected display; "), "{said}");
        assert!(said.ends_with("/dev/dri/card7: no connected display"), "{said}");
    }

    // Flip events that count vertical blanks pace the frames; a driver
    // whose events all say frame 0 (virtio-gpu) completes flips at once,
    // and frames are then paced by a timer.
    #[test]
    fn flips_count_blanks_or_not() {
        let feed = |seqs: &[u32]| {
            let (mut last, mut v) = (None, true);
            for &s in seqs {
                v = counts_blanks(&mut last, s, v);
            }
            v
        };
        assert!(feed(&[]), "taken to count them until told otherwise");
        assert!(feed(&[0]));
        assert!(feed(&[812, 813, 815]), "a real panel's vertical blanks");
        assert!(!feed(&[0, 0]), "virtio-gpu");
        assert!(!feed(&[0, 0, 0, 0]));
        assert!(feed(&[0, 0, 9]), "counting again");
    }

    // Which blank each flip completes at is judged by the panel's own
    // clock against when it was asked, not by the test's: a busy machine
    // wakes the waiting frame late or holds the test up for a blank or
    // more, which moves the flips to later blanks but keeps their order.
    #[test]
    fn a_flipping_panel_completes_each_flip_at_its_next_blank_one_at_a_time() {
        use crate::perf::mono;
        let frame = |v: u8| {
            let mut pm = tiny_skia::Pixmap::new(8, 4).unwrap();
            pm.fill(tiny_skia::Color::from_rgba8(v, v, v, 255));
            pm
        };
        // Some where the second frame came before the first flip's blank
        // and so waited for it, which a machine holding the test up that
        // long takes from it.
        let waited = || {
            let mut d = Display::flipping(8, 4).unwrap();
            // near: two readings of the clock apart (mono_of).
            let (period, near) = (d.period(), Duration::from_micros(200));
            let first = crate::perf::mono_of(d.blanks.unwrap());
            let blank = |at: Duration| {
                let n = ((at + near).saturating_sub(first).as_nanos() / period.as_nanos()) as u32;
                assert!(n > 0 && at.abs_diff(first + period * n) < near, "{at:?}: no blank of the panel's");
                n
            };
            let shown = mono();
            d.show(&frame(10), None);
            assert_eq!((d.put_flip, d.hand.wait), (Some(1), Duration::ZERO));
            // The next frame waits for the flip before, then is flipped to
            // at the blank after.
            let from = mono();
            d.show(&frame(20), None);
            let to = mono();
            assert_eq!(d.put_flip, Some(2));
            let wait = d.hand.wait;
            assert!(wait <= to - from, "{wait:?} of the frame's {:?}", to - from);
            d.show(&frame(20), None);
            assert_eq!(d.puts, 2, "the screen shows it already");
            std::thread::sleep(period + near);
            d.poll();
            let got: Vec<(u64, Duration, crate::perf::FlipTimes)> = d.flipped.drain(..).collect();
            assert_eq!(got.iter().map(|f| f.0).collect::<Vec<_>>(), [1, 2]);
            let [(_, at1, f1), (_, at2, f2)] = got[..] else { unreachable!() };
            let (n1, n2) = (blank(at1), blank(at2));
            // Each at the first blank after it was asked: the blank before
            // had come by then.
            for (n, f) in [(n1, f1), (n2, f2)] {
                assert!(f.kernel && first + period * (n - 1) <= f.asked + near, "blank {n}: {f:?}");
            }
            assert!(at1 + near > shown, "blank {n1} before the frame came");
            assert!(f2.asked >= at1 && n2 > n1, "the second asked once the first completed: blanks {n1}, {n2}: {f2:?}");
            assert!(d.counts_blanks());
            assert!(d.set_rate(120).is_err() && d.set_rate(60) == Ok(60), "one rate");
            // The first was read as the second frame waited for it, once
            // its blank came; the second at a poll after, holding nothing up.
            assert_eq!(f2.read, None, "{f2:?}");
            let r = f1.read?;
            assert!(r >= at1 && r <= to && wait > Duration::ZERO, "{f1:?}, waited {wait:?}");
            Some(())
        };
        assert!((0..3).any(|_| waited().is_some()), "the second frame came after the first blank three times");
    }

    #[test]
    fn the_poll_waits_out_its_time() {
        use std::io::Write;
        let (a, mut b) = std::os::unix::net::UnixStream::pair().unwrap();
        let t0 = Instant::now();
        assert!(!readable(a.as_raw_fd(), Duration::from_millis(30)));
        assert!(t0.elapsed() >= Duration::from_millis(30));
        b.write_all(b"x").unwrap();
        assert!(readable(a.as_raw_fd(), Duration::from_secs(1)));
    }

    // The rates as phone-displayd reads them (its TestPanelRates), and a
    // panel's mode of another rate found at its own size only.
    #[test]
    fn modes_by_rate() {
        assert_eq!(mode_rate(65000, 1344, 806, 0, false, false), 60);
        assert_eq!(mode_rate(297000, 2200, 1125, 0, false, false), 120);
        assert_eq!(mode_rate(74250, 2200, 1125, 0, true, false), 60);
        assert_eq!(mode_rate(12588, 800, 263, 0, false, true), 30);
        assert_eq!(mode_rate(328000, 1180, 2316, 0, false, false), 120);
        assert_eq!(mode_rate(1, 0, 0, 0, false, false), 0);
        let panel = (1080, 2340);
        let modes = [(120, panel, false), (60, (720, 1560), false), (60, panel, true), (60, panel, false), (90, panel, false)];
        assert_eq!(pick_rate(&modes, panel, 60), Some(3), "not the interlaced one, nor another size");
        assert_eq!(pick_rate(&modes, panel, 120), Some(0));
        assert_eq!(pick_rate(&modes, panel, 90), Some(4));
        assert_eq!(pick_rate(&modes, panel, 144), None);
        assert_eq!(pick_rate(&modes, (720, 1560), 120), None);
    }

    #[test]
    fn damage_is_the_changed_box() {
        let (w, h) = (8, 6);
        let a = vec![0u8; w * h * 4];
        assert_eq!(damage(&[], &a, w, h), Some(Rect { x0: 0, y0: 0, x1: w, y1: h }));
        assert_eq!(damage(&a, &a, w, h), None);
        let mut b = a.clone();
        b[(w + 2) * 4] = 9;
        b[(4 * w + 6) * 4 + 3] = 9;
        assert_eq!(damage(&a, &b, w, h), Some(Rect { x0: 2, y0: 1, x1: 7, y1: 5 }));
    }

    // Rows wider than the bytes compared at once: any byte of any pixel
    // changed, alone or with another, gives the box pixel by pixel does.
    #[test]
    fn damage_in_wide_rows_is_the_changed_box() {
        let (w, h) = (37, 3);
        let a: Vec<u8> = (0..w * h * 4).map(|i| (i * 7 % 251) as u8).collect();
        let by_pixel = |b: &[u8]| -> Option<Rect> {
            let px = |x: usize, y: usize| a[(y * w + x) * 4..(y * w + x) * 4 + 4] != b[(y * w + x) * 4..(y * w + x) * 4 + 4];
            let hit: Vec<(usize, usize)> = (0..h).flat_map(|y| (0..w).map(move |x| (x, y))).filter(|&(x, y)| px(x, y)).collect();
            let (xs, ys) = (hit.iter().map(|p| p.0), hit.iter().map(|p| p.1));
            Some(Rect { x0: xs.clone().min()?, y0: ys.clone().min()?, x1: xs.max()? + 1, y1: ys.max()? + 1 })
        };
        for i in 0..w * h * 4 {
            for j in [i, i / 3, w * h * 4 - 1 - i / 2] {
                let mut b = a.clone();
                b[i] ^= 0x10;
                b[j] ^= 0x01;
                assert_eq!(damage(&a, &b, w, h), by_pixel(&b), "bytes {i} and {j}");
            }
        }
    }

    /// Shows frames through two flipping buffers as Display::show does:
    /// for each, what is copied and whether it is flipped to (None: the
    /// screen has it already).
    fn shown(held: &mut Held, frames: &[(&[u8], Option<&[Rect]>)], w: usize) -> Vec<Option<(Vec<Rect>, bool)>> {
        let mut out = Vec::new();
        for &(f, changed) in frames {
            let h = f.len() / 4 / w;
            if held.unchanged(f, w, h, changed) {
                out.push(None);
                continue;
            }
            let target = 1 - held.front;
            let (rects, flip) = held.put(target, f, w, (w, h));
            if flip {
                held.front = target;
            }
            out.push(Some((rects, flip)));
        }
        out
    }

    // A frame back as it was two frames ago (a toast come and gone with
    // the animations off) is in the buffer not on screen already: it must
    // still be flipped to. The screen went on showing the toast before.
    #[test]
    fn a_frame_as_it_was_two_frames_ago_is_flipped_to() {
        let (w, h) = (4, 3);
        let a = vec![0u8; w * h * 4];
        let mut b = a.clone();
        b[(w + 1) * 4] = 9;
        let mut held = Held::default();
        let got = shown(&mut held, &[(&a, None), (&b, None), (&a, None), (&a, None)], w);
        let all = Rect { x0: 0, y0: 0, x1: w, y1: h };
        assert_eq!(got[0], Some((vec![all], true)));
        assert_eq!(got[1], Some((vec![all], true)), "the other buffer was empty");
        assert_eq!(got[2], Some((vec![], true)), "nothing to copy, but flipped to");
        assert_eq!(got[3], None, "on screen now");
        assert_eq!(held.front, 1);
    }

    // With the live display's damage, only that is copied, into each
    // buffer what changed since it was last written; without, a comparison.
    #[test]
    fn the_damage_is_what_each_buffer_gets() {
        let w = 8;
        let frame = |marks: &[(usize, usize)]| {
            let mut f = vec![0u8; w * 6 * 4];
            for &(x, y) in marks {
                f[(y * w + x) * 4] = 200;
            }
            f
        };
        let r = |x0, y0, x1, y1| Rect { x0, y0, x1, y1 };
        let (a, b, c) = (frame(&[]), frame(&[(1, 1)]), frame(&[(1, 1), (6, 4)]));
        let (r11, r64) = (r(1, 1, 2, 2), r(6, 4, 7, 5));
        let mut held = Held::default();
        let got = shown(&mut held, &[(&a, None), (&b, Some(&[r11])), (&c, Some(&[r64])), (&c, Some(&[])), (&b, Some(&[r64]))], w);
        assert_eq!(got[0], Some((vec![r(0, 0, 8, 6)], true)));
        assert_eq!(got[1], Some((vec![r(0, 0, 8, 6)], true)), "the other buffer's first frame: all of it");
        assert_eq!(got[2], Some((vec![r11, r64], true)), "the buffer that had a: the damage of b and of c");
        assert_eq!(got[3], None, "no damage: on screen already");
        assert_eq!(got[4], Some((vec![r64], true)), "the buffer that had b: the damage of c and back, once");
        assert_eq!((&held.frames[0], &held.frames[1]), (&b, &c));
        // Damage not known (the pointer, a transition step): compared.
        let got = shown(&mut held, &[(&a, None)], w);
        assert_eq!(got[0], Some((vec![r(1, 1, 7, 5)], true)), "the buffer that had c, compared with a");
    }

    // A scroll's or a transition's steps through two flipping buffers: the
    // same rows change on each, and the buffer two frames behind gets them
    // copied once (they were copied twice, and on a phone turned into the
    // panel's format twice: 37-motion.md §2.16's hand-over). Damage of all
    // kinds, overlapping and apart, leaves each buffer as the frame put in
    // it, a pixel copied at most once where its rectangles did not overlap.
    #[test]
    fn a_buffer_gets_each_changed_pixel_once() {
        let (w, h) = (16, 12);
        let area = |rs: &[Rect]| rs.iter().map(|r| (r.x1 - r.x0) * (r.y1 - r.y0)).sum::<usize>();
        let rows = Rect { x0: 0, y0: 2, x1: w, y1: 10 };
        let step = |k: u8| {
            let mut f = vec![0u8; w * h * 4];
            for y in rows.y0..rows.y1 {
                for x in 0..w {
                    f[(y * w + x) * 4] = k.wrapping_add(y as u8);
                }
            }
            f
        };
        let frames: Vec<Vec<u8>> = (0..6).map(step).collect();
        let mut held = Held::default();
        let feed: Vec<(&[u8], Option<&[Rect]>)> = frames.iter().enumerate().map(|(i, f)| (f.as_slice(), (i > 0).then_some(std::slice::from_ref(&rows)))).collect();
        let got = shown(&mut held, &feed, w);
        for (i, g) in got.iter().enumerate().skip(2) {
            let (rects, _) = g.as_ref().expect("a step changes the screen");
            assert_eq!(area(rects), area(&[rows]), "step {i}: {rects:?}");
        }
        // Random damage: every buffer is the frame it was given.
        let mut seed = 7u64;
        let mut next = |n: usize| {
            seed = seed.wrapping_mul(6364136223846793005).wrapping_add(1442695040888963407);
            (seed >> 33) as usize % n
        };
        let mut held = Held::default();
        let mut f = vec![0u8; w * h * 4];
        held.unchanged(&f, w, h, None);
        let target = 1 - held.front;
        held.put(target, &f, w, (w, h));
        held.front = target;
        for i in 0..400 {
            let mut changed = Vec::new();
            for _ in 0..1 + next(3) {
                let (x0, y0) = (next(w), next(h));
                let r = Rect { x0, y0, x1: x0 + 1 + next(w - x0), y1: y0 + 1 + next(h - y0) };
                for y in r.y0..r.y1 {
                    for x in r.x0..r.x1 {
                        f[(y * w + x) * 4 + next(3)] = next(256) as u8;
                    }
                }
                changed.push(r);
            }
            if held.unchanged(&f, w, h, Some(&changed)) {
                continue;
            }
            let target = 1 - held.front;
            let (rects, _) = held.put(target, &f, w, (w, h));
            held.front = target;
            assert_eq!(held.frames[target], f, "frame {i}: {changed:?} copied as {rects:?}");
            for (a, b) in rects.iter().enumerate().flat_map(|(i, a)| rects[i + 1..].iter().map(move |b| (a, b))) {
                let inside = |p: &Rect, q: &Rect| p.x0 >= q.x0 && p.y0 >= q.y0 && p.x1 <= q.x1 && p.y1 <= q.y1;
                assert!(!inside(a, b) && !inside(b, a), "frame {i}: {a:?} and {b:?}: one inside the other");
            }
        }
    }

    // A panel that stopped flipping (refused twice: Display::show draws in
    // place) puts every frame into the buffer on screen, and the other
    // one's pending damage grew by each frame's rectangles, for as long as
    // the panel ran. It stays a few rectangles, and once flips are back
    // that buffer still gets the frame.
    #[test]
    fn a_buffer_not_drawn_into_keeps_its_damage_short() {
        let (w, h) = (16, 12);
        let mut seed = 11u64;
        let mut next = |n: usize| {
            seed = seed.wrapping_mul(6364136223846793005).wrapping_add(1442695040888963407);
            (seed >> 33) as usize % n
        };
        let mut f = vec![0u8; w * h * 4];
        let mut held = Held::default();
        let mut change = |f: &mut Vec<u8>| {
            let mut changed = Vec::new();
            for _ in 0..1 + next(3) {
                let (x0, y0) = (next(w), next(h));
                let r = Rect { x0, y0, x1: x0 + 1 + next(w - x0), y1: y0 + 1 + next(h - y0) };
                f[(r.y0 * w + r.x0) * 4] = f[(r.y0 * w + r.x0) * 4].wrapping_add(1);
                changed.push(r);
            }
            changed
        };
        shown(&mut held, &[(&f, None)], w);
        let changed = change(&mut f);
        shown(&mut held, &[(&f, Some(&changed))], w);
        assert!(held.since[1 - held.front].is_some(), "the live display's damage is known");
        for i in 0..2000 {
            let changed = change(&mut f);
            if held.unchanged(&f, w, h, Some(&changed)) {
                continue;
            }
            let (_, flip) = held.put(held.front, &f, w, (w, h));
            assert!(!flip, "frame {i}: drawn in place");
            assert_eq!(held.frames[held.front], f, "frame {i}");
            let pending = held.since[1 - held.front].as_ref().map_or(0, Vec::len);
            assert!(pending <= HELD_RECTS, "frame {i}: {pending} rectangles pending for the buffer not drawn into");
        }
        let changed = change(&mut f);
        let got = shown(&mut held, &[(&f, Some(&changed))], w);
        let (rects, flip) = got[0].clone().expect("the frame changed");
        assert!(flip && rects.len() <= HELD_RECTS, "{rects:?}");
        assert_eq!(held.frames[held.front], f, "flips back: the other buffer has the frame");
    }

    // Damage merged once for any list it is given: thousands of rectangles
    // (none joining another, the most passes) take well under a frame.
    #[test]
    fn a_long_damage_list_merges_at_once() {
        let rects: Vec<Rect> = (0..4000).map(|i| Rect { x0: (i % 100) * 3, y0: (i / 100) * 3, x1: (i % 100) * 3 + 1, y1: (i / 100) * 3 + 1 }).collect();
        let t = Instant::now();
        let got = once(rects);
        let took = t.elapsed();
        assert_eq!(got, [Rect { x0: 0, y0: 0, x1: 298, y1: 118 }]);
        assert!(took < Duration::from_millis(4), "{took:?}");
    }

    // A connector the client before turned off has no encoder: its CRTC is
    // the first of the device's that one of its encoders can drive, not the
    // device's first (another connector's), which set_crtc refuses.
    #[test]
    fn the_crtc_is_one_the_connector_can_use() {
        let c = |n: u32| drm::control::from_u32::<crtc::Handle>(n).unwrap();
        let all = [c(40), c(41), c(42)];
        assert_eq!(crtc_for(None, &[vec![c(41), c(42)]], &all), Some(c(41)));
        assert_eq!(crtc_for(None, &[vec![c(42)], vec![c(41)]], &all), Some(c(41)), "the device's order");
        assert_eq!(crtc_for(Some(c(42)), &[vec![c(41), c(42)]], &all), Some(c(42)), "the one it drives now");
        assert_eq!(crtc_for(None, &[], &all), None);
    }

    // A refused flip is set at once and the next frame flips again; refused
    // again in a row, flips stop; one that goes through starts the count
    // again.
    #[test]
    fn a_refused_flip_is_tried_once_more() {
        let mut r = Refused::default();
        assert!(r.refused(), "the first: flip again");
        assert!(!r.refused(), "the second in a row: stop");
        let mut r = Refused::default();
        assert!(r.refused());
        r.flipped();
        assert!(r.refused(), "a flip went through in between");
    }

    fn facts() -> FlipFacts {
        let fb = |id| FbFacts { id, size: (1080, 2340), format: "XR24".into(), modifier: Some(0), pitch: 4352 };
        FlipFacts {
            error: "Invalid argument (os error 22)".into(),
            errno: libc::EINVAL,
            driver: "msm (20130625)".into(),
            crtc: 92,
            format: "XR24".into(),
            mode: (1080, 2340, 60),
            crtc_mode: Some((1080, 2340, 60)),
            crtc_fb: 120,
            active: Some(true),
            connector: "DSI-1 Connected".into(),
            dpms: Some("On".into()),
            on: Some(fb(120)),
            new: Some(fb(121)),
            ours: vec![120, 121],
            planes: vec![PlaneFacts { id: 40, kind: "Primary".into(), crtc: 92, fb: 120, rotation: Some(1), takes: true }],
            asked: 0,
            ..FlipFacts::default()
        }
    }

    // The report of a refused flip says what the kernel shows and which
    // rule of a legacy flip it breaks; with none broken, that the driver's
    // own check refused it and how to make the kernel say which.
    #[test]
    fn a_refused_flip_says_why() {
        let lines = describe(&facts());
        let all = lines.join("\n");
        for want in ["Invalid argument", "CRTC 92: mode 1080x2340@60", "framebuffer to flip to: 121 1080x2340 XR24 modifier 0x0 pitch 4352", "plane 40 Primary: CRTC 92, framebuffer 120, rotation 0x1, XR24 yes", "DPMS On"] {
            assert!(all.contains(want), "{want:?} not in\n{all}");
        }
        let likely: Vec<&String> = lines.iter().filter(|l| l.starts_with("likely: ")).collect();
        assert_eq!(likely.len(), 1, "{all}");
        assert!(likely[0].contains("drm.debug=0x14"), "{all}");
        let why = |f: FlipFacts| describe(&f).into_iter().filter(|l| l.starts_with("likely: ")).collect::<Vec<_>>().join("\n");
        let mut f = facts();
        f.planes[0].rotation = Some(0x2);
        assert!(why(f).contains("turned a quarter"));
        let mut f = facts();
        f.active = Some(false);
        assert!(why(f).contains("the CRTC is off"));
        let mut f = facts();
        f.new.as_mut().unwrap().size = (1080, 2400);
        assert!(why(f).contains("the framebuffer is 1080x2400, the mode 1080x2340"));
        let mut f = facts();
        f.new.as_mut().unwrap().format = "AR24".into();
        assert!(why(f).contains("cannot change the format"));
        // A plane without XRGB8888: the framebuffers are in the format the
        // display took (pick_format), and only a plane refusing that one is
        // a reason.
        let mut f = facts();
        f.format = "XB24".into();
        assert!(describe(&f).iter().any(|l| l == "plane 40 Primary: CRTC 92, framebuffer 120, rotation 0x1, XB24 yes"));
        assert!(!describe(&f).iter().any(|l| l.starts_with("likely: ") && l.contains("does not take")), "{:?}", describe(&f));
        f.planes[0].takes = false;
        assert!(why(f).contains("primary plane 40 does not take XB24, the format of phone-paint's framebuffers"));
        let mut f = facts();
        f.crtc_fb = 77;
        assert!(why(f).contains("framebuffer 77, none of phone-paint's"));
        let mut f = facts();
        (f.errno, f.pending) = (libc::EBUSY, true);
        assert!(why(f).contains("still pending"));
        let mut f = facts();
        f.planes.push(PlaneFacts { id: 46, kind: "Cursor".into(), crtc: 92, fb: 130, rotation: None, takes: false });
        assert!(describe(&f).iter().any(|l| l.starts_with("also: plane 46 (Cursor)")));
    }

    // A GPU buffer laid out linearly or by the driver's own choice is a
    // plain framebuffer; a tiled or compressed one needs its modifier.
    #[test]
    fn a_tiled_buffer_needs_its_modifier() {
        assert!(plain_layout(0) && plain_layout(crate::gbm::MOD_INVALID));
        // Qualcomm's UBWC, Arm's AFBC (16x16, sparse).
        assert!(!plain_layout(0x0500_0000_0000_0001) && !plain_layout(0x0800_0000_0000_0041));
    }

    // A 640x480 frame on a 480x640 panel: the frame's top left corner is the
    // panel's top right, its bottom left the panel's top left.
    #[test]
    fn turning_a_quarter_clockwise() {
        let h = 480;
        assert_eq!(turned(0, 0, h), (479, 0));
        assert_eq!(turned(0, 479, h), (0, 0));
        assert_eq!(turned(639, 479, h), (0, 639));
        let r = turned_rect(&Rect { x0: 10, y0: 20, x1: 30, y1: 40 }, h);
        assert_eq!(r, Rect { x0: 440, y0: 10, x1: 460, y1: 30 });
        for (x, y) in [(10, 20), (29, 39)] {
            let (px, py) = turned(x, y, h);
            assert!(px >= r.x0 && px < r.x1 && py >= r.y0 && py < r.y1);
        }
    }
}
