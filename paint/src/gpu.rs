//! The GPU path of the live display (PHONE_PAINT_GPU=1; 37-motion.md §5,
//! 42-gpu-rendering.md): the CPU still paints (layers.rs, split), the GPU
//! composes with GLES 2.
//! The layers are textures, of which only what was painted is uploaded;
//! one shader composes the screen from them into a picture of its own
//! with the CPU's integer sums, so it holds exactly `Layers::composed`; a
//! transition is a shader over the screens before and after
//! (motion::Plan), exactly motion.rs's rows; the screen goes to the panel
//! through GBM buffers of our own drawn into through EGLImages (else a GBM
//! surface's) and a page flip (kms.rs), turned or letterboxed
//! and through Settings › Accessibility's colour filters on the way (the
//! magnifier's picture, drawn by the CPU, in place of the screen). The GBM
//! buffers are on the display's device or, where that cannot render, on
//! the GPU's render node (node.rs), whose buffers the display imports.
//! libEGL, libGLESv2 and libgbm are opened when it starts;
//! without them, without highp floats in fragment shaders, on a software
//! rasterizer (but in the test mode, PHONE_PAINT_GPU=soft), or on any
//! failure, the renderer draws on the CPU. Headless (tests, --bench, the
//! pixel selftest's timing) it renders without a surface
//! (EGL_MESA_platform_surfaceless). With layers rastered (L2,
//! PHONE_PAINT_GPU=raster) the CPU paints nothing: raster.rs paints the
//! jobs into the layers' textures, which are framebuffers for it.
//! Both passes draw only where the screen changed: the composition where
//! the screen picture composed into lags the layers, the present pass
//! where the panel's buffer (its age: counted for buffers of our own,
//! EGL_EXT_buffer_age for a surface's) lags the frame.
//! On a panel of no device (kms::Display::paced, flipping) the panel's
//! buffers are textures, aged as Mesa ages a GBM surface's and picked as
//! buffers of our own are (or as a surface's, PHONE_PAINT_GPU_POOL=0).

use std::collections::VecDeque;
use std::ffi::c_void;
use std::time::{Duration, Instant};

use glow::HasContext;
use khronos_egl as egl;
use tiny_skia::Pixmap;

use crate::canvas::IRect;
use crate::gbm::{self, Bo, Gbm};
use crate::kms;
use crate::layers::{Layers, Onto};
use crate::look::{self, Look};
use crate::motion::{self, Kind, Plan};
use crate::node::Node;
use crate::raster::Raster;

const EGL_LIB: &str = "libEGL.so.1";
const GLES_LIB: &str = "libGLESv2.so.2";
/// EGL_PLATFORM_SURFACELESS_MESA, EGL_PLATFORM_GBM_KHR.
const PLATFORM_SURFACELESS: egl::Enum = 0x31DD;
const PLATFORM_GBM: egl::Enum = 0x31D7;
/// The integer sums need floats exact to 2^17 and divisions by 256: a
/// fragment shader's highp of at least this many bits (fp32 has 23).
const HIGHP_BITS: i32 = 20;
/// How far a screen the GPU path composes may be from the CPU path's, in
/// levels of a channel: the top layer and what is drawn over the body are
/// painted over transparent pixels and laid over (canvas.rs's `over`)
/// instead of painted over the page, so where they are not opaque (edges,
/// a dialog's scrim) tiny-skia's rounding and ours may differ by one, by
/// two where two of them overlap (the antialiased corner of a dialog on
/// its scrim).
pub const LEVELS: u8 = 2;
/// EGL_BUFFER_AGE_EXT.
const BUFFER_AGE: egl::Int = 0x313D;
/// The frames whose damage the panel's buffers are brought up to date
/// with: a buffer older than this is drawn whole. A buffer of our own may
/// sit out many frames while flips complete in time (`pool_back` takes
/// the one drawn last).
const AGES: usize = 16;
/// A GBM surface's buffers in Mesa (platform_drm's color_buffers), which
/// a panel of no device has as many of.
const SIM_BUFFERS: usize = 4;
/// Buffers of our own (`Bufs::Pool`): one on the screen, one going to it,
/// one to draw into.
const POOL_BUFFERS: usize = 3;
/// EGL_NATIVE_PIXMAP_KHR: an EGLImage of a GBM buffer (EGL_KHR_image_pixmap
/// on Mesa's GBM platform).
const NATIVE_PIXMAP: egl::Enum = 0x30B0;
/// More rectangles than this to draw are drawn as their bounding box.
const SCISSORS: usize = 16;

type Egl = egl::DynamicInstance<egl::EGL1_5>;

/// Where a picture differs from one before it: rectangles (rows from the
/// top), or anywhere (None).
type Dirt = Option<Vec<IRect>>;

/// Where either of two pictures differs.
fn both(a: &Dirt, b: &Dirt) -> Dirt {
    match (a, b) {
        (Some(a), Some(b)) => Some(a.iter().chain(b).copied().collect()),
        _ => None,
    }
}

/// The damage of the frames given the panel, the latest last: a buffer of
/// age n (it holds the frame given n frames ago, 0: none) is brought to
/// the frame given last by drawing where the last n differ.
#[derive(Debug, Default)]
struct History(VecDeque<Dirt>);

impl History {
    /// A frame given, differing from the one before it in d.
    fn push(&mut self, d: Dirt) {
        if self.0.len() == AGES {
            self.0.pop_front();
        }
        self.0.push_back(d);
    }

    /// Where a buffer of this age lags the frame given last.
    fn since(&self, age: u32) -> Dirt {
        let n = age as usize;
        if n == 0 || n > self.0.len() {
            return None;
        }
        self.0.iter().rev().take(n).try_fold(Vec::new(), |mut all, d| {
            all.extend(d.as_ref()?);
            Some(all)
        })
    }
}

/// The rectangles of region inside bounds to draw (None: all of bounds),
/// each once: where they cover most of bounds, all of it; where they are
/// many, their bounding box.
fn scissors(region: &Dirt, bounds: IRect) -> Vec<IRect> {
    let Some(rs) = region else { return vec![bounds] };
    let mut out: Vec<IRect> = Vec::new();
    for r in rs.iter().map(|r| r.intersect(&bounds)).filter(|r| !r.is_empty()) {
        if !out.iter().any(|o| o.intersect(&r) == r) {
            out.retain(|o| o.intersect(&r) != *o);
            out.push(r);
        }
    }
    if out.iter().map(IRect::area).sum::<usize>() * 10 >= bounds.area() * 6 {
        return vec![bounds];
    }
    if out.len() > SCISSORS {
        return vec![out.iter().fold(out[0], |a, r| a.union(r))];
    }
    out
}

/// Where the present pass draws for region (screen rectangles; None: the
/// whole panel, its black margins too): each rectangle where it lands on
/// a panel of `size` (kms.rs's mapping: turned a quarter clockwise, or at
/// origin), in GL's window coordinates (rows up when `up`).
fn panel_clip(region: &Dirt, screen: (u32, u32), size: (u32, u32), turned: bool, origin: (usize, usize), up: bool) -> Vec<IRect> {
    let panel = IRect::new(0, 0, size.0 as i32, size.1 as i32);
    let Some(rs) = region else { return vec![panel] };
    let whole = IRect::new(0, 0, screen.0 as i32, screen.1 as i32);
    let (h, ph, (ox, oy)) = (screen.1 as i32, size.1 as i32, (origin.0 as i32, origin.1 as i32));
    let placed = rs.iter().map(|r| r.intersect(&whole)).filter(|r| !r.is_empty()).map(|r| {
        let p = if turned { IRect::new(h - r.y1, r.x0, h - r.y0, r.x1) } else { IRect::new(r.x0 + ox, r.y0 + oy, r.x1 + ox, r.y1 + oy) };
        if up {
            IRect::new(p.x0, ph - p.y1, p.x1, ph - p.y0)
        } else {
            p
        }
    });
    scissors(&Some(placed.collect()), panel)
}

/// What the two passes drew, as shares of what they would draw whole
/// (the screen picture's pixels, the panel's): their sums and counts; of
/// the presents, the transition steps drawn straight into the panel's
/// buffer (no step picture between).
#[derive(Clone, Copy, Debug, Default, PartialEq)]
pub struct Drew {
    pub composes: u64,
    pub composed: f64,
    pub presents: u64,
    pub presented: f64,
    pub straight: u64,
}

impl Drew {
    /// Their means, percent, for the stats (perf.rs).
    pub fn json(&self) -> serde_json::Value {
        let mean = |sum: f64, n: u64| if n == 0 { 0.0 } else { (sum * 1000.0 / n as f64).round() / 10.0 };
        serde_json::json!({"composes": self.composes, "compose_pct": mean(self.composed, self.composes), "presents": self.presents, "present_pct": mean(self.presented, self.presents), "straight": self.straight})
    }
}

fn share(rects: &[IRect], of: usize) -> f64 {
    rects.iter().map(IRect::area).sum::<usize>() as f64 / of.max(1) as f64
}

/// The layers for the GPU path asked for.
pub fn layers(ask: Ask, width: u32, height: u32, fonts: &'static crate::canvas::Fonts) -> Layers {
    if ask == Ask::Raster {
        Layers::raster(width, height, fonts)
    } else {
        Layers::split(width, height, fonts)
    }
}

const VERTEX: &str = "attribute vec2 pos; void main() { gl_Position = vec4(pos, 0.0, 1.0); }";

/// Shared by the fragment shaders: pixels as integers 0..255 (rows from the
/// top, as the pictures), canvas.rs's `over` and the scrim's integer dim;
/// the screen's pixel a pixel drawn shows (`seen`, kms.rs's mapping onto a
/// panel of panel.xy: turned a quarter clockwise where panel.z, else at
/// origin; rows up in a window where panel.w; all zero: the target is a
/// picture of the screen's size), black off the screen (`framed`).
const COMMON: &str = "
precision highp float;
precision highp sampler2D;
uniform vec4 panel;
uniform vec2 origin;
vec4 px(sampler2D t, vec2 p, vec2 size) { return floor(texture2D(t, (p + 0.5) / size) * 255.0 + 0.5); }
vec4 over(vec4 s, vec4 d) {
    vec4 t = d * (255.0 - s.a) + 128.0;
    return min(s + floor((t + floor(t / 256.0)) / 256.0), 255.0);
}
vec4 dim(vec4 c, float k) { return vec4(floor(c.rgb * k / 256.0), c.a); }
float inside(vec4 r, vec2 p) { return step(r.x, p.x) * step(r.y, p.y) * step(p.x, r.z - 1.0) * step(p.y, r.w - 1.0); }
vec4 put(vec4 c) { return (c + 0.25) / 255.0; }
vec2 seen(vec2 q, vec2 size) {
    q.y = mix(q.y, panel.y - 1.0 - q.y, panel.w);
    return mix(q - origin, vec2(q.y, size.y - 1.0 - q.x), panel.z);
}
vec4 framed(vec4 c, vec2 p, vec2 size) { return mix(vec4(0.0, 0.0, 0.0, 255.0), c, inside(vec4(0.0, 0.0, size), p)); }
";

/// The screen from the layers: the body's bands (the one shown first, k0,
/// and the next) in the body's rows over the videos in their holes (vn of
/// them: frames scaled into their boxes vat by the texture's filter, in
/// rectangles vrect), the page layer over them, the top layer, the slides.
const COMPOSE: &str = "
uniform sampler2D page, top, band0, band1, slide0, slide1, video0, video1;
uniform vec2 size;
uniform vec4 body;
uniform vec3 bands;
uniform vec4 rect0, rect1, at0, at1, vrect0, vrect1, vat0, vat1;
uniform float vn;
vec4 film(sampler2D t, vec4 at, vec2 p) { return vec4(floor(texture2D(t, (p + 0.5 - at.xy) / at.zw).rgb * 255.0 + 0.5), 255.0); }
void main() {
    vec2 p = floor(gl_FragCoord.xy);
    vec2 bsize = vec2(size.x, body.w);
    float by = p.y + body.z;
    float rows = step(body.x, p.y) * step(p.y, body.y - 1.0);
    float next = step(bands.x + 0.5, floor(by / body.w));
    vec4 v = vec4(0.0);
    if (vn > 0.5) {
        v = mix(v, film(video0, vat0, p), inside(vrect0, p));
        v = mix(v, film(video1, vat1, p), inside(vrect1, p) * step(1.5, vn));
    }
    vec4 c = vec4(0.0);
    c = mix(c, over(px(band0, vec2(p.x, by - bands.x * body.w), bsize), v), rows * bands.y * (1.0 - next));
    c = mix(c, over(px(band1, vec2(p.x, by - (bands.x + 1.0) * body.w), bsize), v), rows * bands.z * next);
    c = over(px(page, p, size), c);
    c = over(px(top, p, size), c);
    c = mix(c, over(px(slide0, p - at0.xy, at0.zw), c), inside(rect0, p));
    c = mix(c, over(px(slide1, p - at1.xy, at1.zw), c), inside(rect1, p));
    gl_FragColor = put(c);
}
";

/// A page transition (motion::slide): rows top..bottom are the new page
/// with the page under at offset `under` and the page over at `over`, in
/// x, or in y within those rows (opts.z: a page that comes from the top);
/// pop (and lift): the old page over the new one, dimmed by k (256: not
/// dimmed). The other rows are the new page's, or the old one's (opts.w:
/// a page dragged back, gesture::back_step). Into the step picture, or
/// straight onto the panel (`seen`).
const SLIDE: &str = "
uniform sampler2D old, new;
uniform vec2 size;
uniform vec4 geo;
uniform vec4 opts;
void main() {
    vec2 p = seen(floor(gl_FragCoord.xy), size);
    float pop = opts.x;
    vec2 d = vec2(1.0 - opts.z, opts.z);
    vec2 pu = p - d * geo.z, po = p - d * geo.w;
    vec4 under = mix(dim(px(old, pu, size), opts.y), dim(px(new, pu, size), opts.y), pop);
    vec4 top = mix(px(new, po, size), px(old, po, size), pop);
    float rows = step(geo.x, p.y) * step(p.y, geo.y - 1.0);
    float lo = mix(0.0, geo.x, opts.z), hi = mix(size.x, geo.y, opts.z) - 1.0;
    float u = dot(pu, d), o = dot(po, d);
    vec4 c = mix(px(new, p, size), px(old, p, size), opts.w * (1.0 - rows));
    c = mix(c, under, rows * step(lo, u) * step(u, hi));
    c = mix(c, top, rows * step(lo, o) * step(o, hi));
    gl_FragColor = put(framed(c, p, size));
}
";

/// A page sliding over the standby screen or back off it with parallax
/// (motion::parallax): as SLIDE sideways, the standby screen the page
/// under (old, or new for a pop: opts.x) dimmed; where it shows only its
/// wallpaper (back, the wallpaper alone: the two the same dimmed) the
/// wallpaper is at offset opts.y instead (motion::wall_offset). As SLIDE,
/// into the step picture or onto the panel.
const PARALLAX: &str = "
uniform sampler2D old, new, back;
uniform vec2 size;
uniform vec4 geo;
uniform vec2 opts;
void main() {
    vec2 p = seen(floor(gl_FragCoord.xy), size);
    float pop = opts.x;
    vec2 pu = vec2(p.x - geo.z, p.y), po = vec2(p.x - geo.w, p.y), pb = vec2(p.x - opts.y, p.y);
    vec4 under = dim(mix(px(old, pu, size), px(new, pu, size), pop), 184.0);
    float bare = all(equal(under, dim(px(back, pu, size), 184.0))) ? 1.0 : 0.0;
    under = mix(under, dim(px(back, pb, size), 184.0), bare * step(0.0, pb.x) * step(pb.x, size.x - 1.0));
    vec4 top = mix(px(new, po, size), px(old, po, size), pop);
    float rows = step(geo.x, p.y) * step(p.y, geo.y - 1.0);
    vec4 c = px(new, p, size);
    c = mix(c, under, rows * step(0.0, pu.x) * step(pu.x, size.x - 1.0));
    c = mix(c, top, rows * step(0.0, po.x) * step(po.x, size.x - 1.0));
    gl_FragColor = put(framed(c, p, size));
}
";

/// A page growing out of a tile or shrinking back into it (motion::grow):
/// rows top..bottom (rows.xy) are the page under (the old one, or the new
/// one for a pop: rows.z), dimmed by k (rows.w; 256: not dimmed), with the
/// card (card) of the page over at offset at.xy, its corners at.z round
/// (in half pixels, whole numbers, as corner_cut). As SLIDE, into the step
/// picture or onto the panel.
const GROW: &str = "
uniform sampler2D old, new;
uniform vec2 size;
uniform vec4 rows, card;
uniform vec3 at;
void main() {
    vec2 p = seen(floor(gl_FragCoord.xy), size);
    float pop = rows.z;
    vec2 q = p - at.xy;
    vec4 under = dim(mix(px(old, p, size), px(new, p, size), pop), rows.w);
    vec4 top = mix(px(new, q, size), px(old, q, size), pop);
    vec2 dd = max(2.0 * (card.xy + at.z) - (2.0 * p + 1.0), 0.0) + max((2.0 * p + 1.0) - 2.0 * (card.zw - at.z), 0.0);
    float round_in = step(dot(dd, dd), 4.0 * at.z * at.z);
    float page = step(rows.x, p.y) * step(p.y, rows.y - 1.0);
    vec4 c = px(new, p, size);
    c = mix(c, under, page);
    c = mix(c, top, page * inside(card, p) * round_in);
    gl_FragColor = put(framed(c, p, size));
}
";

/// A panel moving (motion::panel): rise, the new frame's panel over the
/// old frame scrimmed from row scrim.x by k, or (scrim.y) with the page
/// blurred (back, motion::Plan::made_over) over it instead; sink, the old
/// frame's panel over the new frame; lowered by `drop`, shown above row
/// `clip`. As SLIDE, into the step picture or onto the panel.
const PANEL: &str = "
uniform sampler2D old, new, back;
uniform vec2 size;
uniform vec4 pn;
uniform vec4 opts;
uniform vec2 scrim;
void main() {
    vec2 p = seen(floor(gl_FragCoord.xy), size);
    float sink = opts.x;
    vec4 o = px(old, p, size);
    vec4 under = mix(mix(o, dim(o, opts.y), step(scrim.x, p.y)), over(px(back, p, size), o), scrim.y);
    vec4 base = mix(under, px(new, p, size), sink);
    vec2 q = vec2(p.x, p.y - opts.z);
    vec4 src = mix(px(new, q, size), px(old, q, size), sink);
    gl_FragColor = put(framed(mix(base, src, inside(pn, q) * step(p.y, opts.w - 1.0)), p, size));
}
";

/// A cross-fade (motion::fade): rows fade.x..fade.y the old page and the
/// new one mixed, fade.z 256ths of the new one; the others the new
/// frame's. As SLIDE, into the step picture or onto the panel.
const FADE: &str = "
uniform sampler2D old, new;
uniform vec2 size;
uniform vec3 fade;
void main() {
    vec2 p = seen(floor(gl_FragCoord.xy), size);
    vec4 o = px(old, p, size), n = px(new, p, size);
    float rows = step(fade.x, p.y) * step(p.y, fade.y - 1.0);
    gl_FragColor = put(framed(mix(n, floor((o * (256.0 - fade.z) + n * fade.z) / 256.0), rows), p, size));
}
";

/// A page zooming (motion's Plan::Zoom): rows top..bottom (rows.xy) are
/// the page under (the old one, or the new one for a pop: opts.x), dimmed
/// by opts.y, with the page over scaled into the card (card), its corners
/// rows.z round as GROW's, opts.z 256ths of its colour over the page
/// under. As SLIDE, into the step picture or onto the panel.
const ZOOM: &str = "
uniform sampler2D old, new;
uniform vec2 size;
uniform vec4 rows, card, opts;
void main() {
    vec2 p = seen(floor(gl_FragCoord.xy), size);
    float pop = opts.x;
    vec4 under = dim(mix(px(old, p, size), px(new, p, size), pop), opts.y);
    vec2 f = (p + 0.5 - card.xy) / max(card.zw - card.xy, 1.0);
    vec2 q = floor(vec2(f.x * size.x, rows.x + f.y * (rows.y - rows.x)));
    vec4 top = mix(px(new, q, size), px(old, q, size), pop);
    vec2 dd = max(2.0 * (card.xy + rows.z) - (2.0 * p + 1.0), 0.0) + max((2.0 * p + 1.0) - 2.0 * (card.zw - rows.z), 0.0);
    float round_in = step(dot(dd, dd), 4.0 * rows.z * rows.z);
    float page = step(rows.x, p.y) * step(p.y, rows.y - 1.0);
    vec4 c = px(new, p, size);
    c = mix(c, under, page);
    c = mix(c, floor((under * (256.0 - opts.z) + top * opts.z) / 256.0), page * inside(card, p) * round_in);
    gl_FragColor = put(framed(c, p, size));
}
";

/// A page flipping (motion's Plan::Flip) in perspective: rows flip.x..
/// flip.y are the page turned by flip.z about the screen's upright middle
/// seen from flip.w pixels away, the old page facing until it is edge-on,
/// then the new one (turned the rest of the way back to face the eye),
/// shade 256ths of its colour; black where neither is. The other rows
/// are the new frame's. As SLIDE, into the step picture or onto the
/// panel.
const FLIP: &str = "
uniform sampler2D old, new;
uniform vec2 size;
uniform vec4 flip;
uniform float shade;
void main() {
    vec2 p = seen(floor(gl_FragCoord.xy), size);
    float back = step(1.5707964, abs(flip.z));
    float a = flip.z - back * sign(flip.z) * 3.1415927;
    vec2 mid = vec2(size.x * 0.5, (flip.x + flip.y) * 0.5);
    vec2 d = p + 0.5 - mid;
    float den = flip.w * cos(a) - d.x * sin(a);
    float u = d.x * flip.w / den;
    float y = mid.y + d.y * (flip.w + u * sin(a)) / flip.w;
    vec2 q = floor(vec2(mid.x + u, y));
    float on = (den > 0.0 && q.x >= 0.0 && q.x <= size.x - 1.0 && q.y >= flip.x && q.y <= flip.y - 1.0) ? 1.0 : 0.0;
    vec4 face = dim(mix(px(old, q, size), px(new, q, size), back), shade);
    float rows = step(flip.x, p.y) * step(p.y, flip.y - 1.0);
    vec4 c = mix(px(new, p, size), mix(vec4(0.0, 0.0, 0.0, 255.0), face, on), rows);
    gl_FragColor = put(framed(c, p, size));
}
";

/// A screen onto the panel (kms.rs's mapping): turned a quarter clockwise
/// or at an origin, black around it, recoloured as look.rs's Filter
/// recolours (look.x: corrected by fix in linear sRGB, quantized to
/// LIN_STEPS before it is encoded; look.y: inverted), the pointer over it;
/// rows go up in a window.
const PRESENT: &str = "
uniform sampler2D frame, arrow;
uniform vec2 size;
uniform vec4 rect, at;
uniform vec2 look;
uniform mat3 fix;
vec3 linear(vec3 v) {
    v = v / 255.0;
    return mix(v / 12.92, pow((v + 0.055) / 1.055, vec3(2.4)), step(10.5 / 255.0, v));
}
vec3 encode(vec3 v) {
    vec3 i = floor(clamp(v, 0.0, 1.0) * 16384.0 + 0.5);
    vec3 e = i / 16384.0;
    e = mix(e * 12.92, 1.055 * pow(max(e, 1e-10), vec3(1.0 / 2.4)) - 0.055, step(51.5, i));
    return floor(e * 255.0 + 0.5);
}
void main() {
    vec2 p = seen(floor(gl_FragCoord.xy), size);
    vec4 c = px(frame, p, size);
    if (look.x > 0.5) {
        c.rgb = encode(fix * linear(c.rgb));
    }
    if (look.y > 0.5) {
        vec3 v = c.rgb / 255.0;
        float y = 0.299 * v.r + 0.587 * v.g + 0.114 * v.b;
        c.rgb = floor(clamp(v + 1.0 - 2.0 * y, 0.0, 1.0) * 255.0 + 0.5);
    }
    c = mix(c, over(px(arrow, p - at.xy, at.zw), c), inside(rect, p));
    gl_FragColor = put(framed(c, p, size));
}
";

#[derive(Clone, Copy)]
pub struct Tex {
    pub id: glow::Texture,
    pub w: u32,
    pub h: u32,
}

/// A texture with a framebuffer to draw into it.
#[derive(Clone, Copy)]
pub struct Target {
    pub tex: Tex,
    pub fb: glow::Framebuffer,
}

/// Where the pictures go: nowhere (headless), or a panel of `size`, the
/// screen turned onto it or at origin, its buffers in `bufs`.
struct Panel {
    size: (u32, u32),
    turned: bool,
    origin: (usize, usize),
    bufs: Bufs,
}

/// A panel's buffers, with the one on the screen and the one going to
/// it: a GBM surface's, and their framebuffers (split: the surface is on
/// another device than the display's, the GPU's render node, whose
/// buffers the display imports); buffers of our own on such a device
/// (`Own`), whose framebuffers are made as a surface's are, with the
/// context's config and the format a GBM surface taking over is made
/// with (`use_surface`); or for a panel of no device, textures and their
/// ages (frames since each was drawn, 0: never), framebuffer i + 1
/// standing for texture i, picked as buffers of our own are (pool) or as
/// a GBM surface's.
enum Bufs {
    Gbm { gbm: Gbm, surface: egl::Surface, fbs: Vec<(usize, drm::control::framebuffer::Handle)>, split: bool, shown: Option<Bo>, queued: Option<Bo> },
    Pool { gbm: Gbm, bufs: Vec<Own>, fbs: Vec<(usize, drm::control::framebuffer::Handle)>, split: bool, finish: bool, shown: Option<usize>, queued: Option<usize>, cfg: egl::Config, format: u32 },
    Sim { bufs: Vec<(Target, u32)>, shown: Option<usize>, queued: Option<usize>, pool: bool },
}

/// Buffers of our own given up for a GBM surface's, with their
/// framebuffers on the display.
type Retired = (Vec<Own>, Vec<(usize, drm::control::framebuffer::Handle)>);

/// A buffer of our own: a GBM buffer, the EGLImage of it and the
/// renderbuffer and framebuffer the GPU draws into it through, and its age
/// (as `Bufs::Sim`'s).
struct Own {
    bo: Bo,
    image: egl::Image,
    rb: glow::Renderbuffer,
    fb: glow::Framebuffer,
    age: u32,
}

/// Whether the panel's buffers are our own (`Bufs::Pool`), not a GBM
/// surface's: unless PHONE_PAINT_GPU_POOL=0 (to compare).
fn pool_wanted() -> bool {
    std::env::var("PHONE_PAINT_GPU_POOL").map_or(true, |v| v != "0")
}

/// Of a panel's buffers by their ages, the one to draw the next frame
/// into, given the one on the screen and the one going to it.
type Pick = fn(&[u32], Option<usize>, Option<usize>) -> Option<usize>;

/// The buffer of our own to draw the next frame into: of those neither on
/// the screen nor going to it, the one drawn last (the least to bring up
/// to date), else one never drawn (ages as `Bufs::Sim`).
fn pool_back(ages: &[u32], shown: Option<usize>, queued: Option<usize>) -> Option<usize> {
    let free = (0..ages.len()).filter(|&i| Some(i) != shown && Some(i) != queued);
    free.min_by_key(|&i| (ages[i] == 0, ages[i], i))
}

/// The buffers on the screen and going to it once the flip to the one
/// going has completed (`kms::Display::awaits_flip` false): that one is
/// on the screen, and the one before it free.
fn flipped<T>(shown: Option<T>, queued: Option<T>) -> (Option<T>, Option<T>) {
    match queued {
        Some(q) => (Some(q), None),
        None => (shown, None),
    }
}

/// The display's framebuffer for a buffer of the surface, made the first
/// time the surface gives it: from its handle on the display's device, or
/// from the dmabuf it exports to it.
fn framebuffer(gbm: &Gbm, fbs: &mut Vec<(usize, drm::control::framebuffer::Handle)>, split: bool, d: &mut kms::Display, bo: Bo) -> Result<drm::control::framebuffer::Handle, String> {
    if let Some((_, fb)) = fbs.iter().find(|(p, _)| *p == bo.ptr as usize) {
        return Ok(*fb);
    }
    let fb = if split {
        let dmabuf = gbm.export(bo)?;
        d.import_fb(std::os::fd::AsFd::as_fd(&dmabuf), bo.size, bo.pitch, bo.modifier)?
    } else {
        d.add_fb(bo.handle, bo.size, bo.pitch, bo.modifier)?
    };
    fbs.push((bo.ptr as usize, fb));
    Ok(fb)
}

/// glEGLImageTargetRenderbufferStorageOES, glEGLImageTargetTexture2DOES.
type ImageTarget = unsafe extern "system" fn(u32, *const c_void);

/// EGL_LINUX_DMA_BUF_EXT and its attributes (EGL_EXT_image_dma_buf_import).
const LINUX_DMA_BUF: egl::Enum = 0x3270;
const LINUX_DRM_FOURCC: egl::Attrib = 0x3271;
const DMA_BUF_PLANE0_FD: egl::Attrib = 0x3272;
const DMA_BUF_PLANE0_OFFSET: egl::Attrib = 0x3273;
const DMA_BUF_PLANE0_PITCH: egl::Attrib = 0x3274;
/// EGL_EXT_image_dma_buf_import_modifiers' attributes.
const DMA_BUF_PLANE0_MODIFIER_LO: egl::Attrib = 0x3443;
const DMA_BUF_PLANE0_MODIFIER_HI: egl::Attrib = 0x3444;

/// A dmabuf's frame to import: its pixels' DRM format, w × h at offset in
/// rows stride bytes apart, of a DRM modifier (None: linear, said only
/// where the driver takes modifiers).
struct Plane {
    fourcc: u32,
    size: (u32, u32),
    offset: usize,
    stride: usize,
    modifier: Option<u64>,
}

/// A web page's buffer imported (surfaces' buffer `buf`, registered as
/// gen): its EGLImage and a texture of it.
struct Imported {
    buf: u32,
    gen: u64,
    image: egl::Image,
    tex: Tex,
}

/// A video's frames on the GPU (layers.rs's Video): a texture of its size
/// the newest is uploaded into from the shared memory (RGB, or RGBA from a
/// surface laid out for import), or its slots' dmabufs imported, an
/// EGLImage and a texture of each, the newest's shown; a web page's
/// frames handed over in its buffers, each imported once, the frame's
/// shown (Web, bufs[shown]); of the surface registered as gen
/// (surfaces::Info).
enum Film {
    Up { tex: Tex, format: u32, gen: u64 },
    In { slots: [(egl::Image, Tex); 2], shown: usize, gen: u64 },
    Web { bufs: Vec<Imported>, shown: usize, gen: u64 },
}

impl Film {
    fn tex(&self) -> Tex {
        match self {
            Film::Up { tex, .. } => *tex,
            Film::In { slots, shown, .. } => slots[*shown].1,
            Film::Web { bufs, shown, .. } => bufs[*shown].tex,
        }
    }

    fn gen(&self) -> u64 {
        match self {
            Film::Up { gen, .. } | Film::In { gen, .. } | Film::Web { gen, .. } => *gen,
        }
    }

    /// The texture memory it holds: an imported frame is the dmabuf's.
    fn bytes(&self) -> usize {
        match self {
            Film::Up { tex, .. } => tex.bytes(),
            Film::In { .. } | Film::Web { .. } => 0,
        }
    }
}

/// Whether videos' frames are to be imported where they can be: unless
/// PHONE_PAINT_GPU_DMABUF=0 (to compare: then the renderer does not
/// declare "dmabuf", and the frames come and are uploaded as RGB).
fn import_wanted() -> bool {
    std::env::var("PHONE_PAINT_GPU_DMABUF").map_or(true, |v| v != "0")
}

/// A GBM surface on gbm and the EGL surface of it, made current with ctx.
#[allow(clippy::too_many_arguments)]
fn window(egl: &Egl, dpy: egl::Display, cfg: egl::Config, ctx: egl::Context, gbm: &mut Gbm, size: (u32, u32), format: u32, split: bool) -> Result<egl::Surface, String> {
    gbm.add_surface(size.0, size.1, format, split)?;
    // SAFETY: the GBM surface outlives the EGL surface (Drop).
    let surface = unsafe { egl.create_platform_window_surface(dpy, cfg, gbm.surface(), &[egl::ATTRIB_NONE]) }.map_err(es)?;
    if let Err(e) = egl.make_current(dpy, Some(surface), Some(surface), Some(ctx)) {
        let _ = egl.destroy_surface(dpy, surface);
        return Err(es(e));
    }
    Ok(surface)
}

/// A renderbuffer holding image (GL_OES_EGL_image's f) and a framebuffer
/// drawing into it, its rows from the top as a texture's.
unsafe fn image_target(gl: &glow::Context, f: ImageTarget, image: egl::Image, size: (u32, u32)) -> Result<(glow::Renderbuffer, glow::Framebuffer), String> {
    let rb = gl.create_renderbuffer()?;
    gl.bind_renderbuffer(glow::RENDERBUFFER, Some(rb));
    f(glow::RENDERBUFFER, image.as_ptr());
    gl.bind_renderbuffer(glow::RENDERBUFFER, None);
    let fb = match gl.create_framebuffer() {
        Ok(fb) => fb,
        Err(e) => {
            gl.delete_renderbuffer(rb);
            return Err(e);
        }
    };
    gl.bind_framebuffer(glow::FRAMEBUFFER, Some(fb));
    gl.framebuffer_renderbuffer(glow::FRAMEBUFFER, glow::COLOR_ATTACHMENT0, glow::RENDERBUFFER, Some(rb));
    let status = gl.check_framebuffer_status(glow::FRAMEBUFFER);
    gl.bind_framebuffer(glow::FRAMEBUFFER, None);
    if status != glow::FRAMEBUFFER_COMPLETE {
        gl.delete_framebuffer(fb);
        gl.delete_renderbuffer(rb);
        return Err(format!("a framebuffer of a {}x{} EGLImage is incomplete ({status:#x})", size.0, size.1));
    }
    Ok((rb, fb))
}

/// A buffer of our own let go of, uncounted: what GL draws into it
/// through, its EGLImage, then the GBM buffer.
unsafe fn drop_own(egl: &Egl, dpy: egl::Display, gl: &glow::Context, gbm: &Gbm, mem: &mut Mem, o: Own) {
    gl.delete_framebuffer(o.fb);
    gl.delete_renderbuffer(o.rb);
    let _ = egl.destroy_image(dpy, o.image);
    gbm.destroy(o.bo);
    mem.unbuffer(o.bo.ptr as usize, o.bo.pitch as usize * o.bo.size.1 as usize);
}

/// The texture a panel of no device draws its next frame into, as Mesa's
/// GBM surface picks its back buffer: of those neither on the screen nor
/// going to it, the one drawn longest ago (ages as `Bufs::Sim`).
fn sim_back(ages: &[u32], shown: Option<usize>, queued: Option<usize>) -> Option<usize> {
    let free = (0..ages.len()).filter(|&i| Some(i) != shown && Some(i) != queued);
    free.max_by_key(|&i| (ages[i], i))
}

/// The ages once the buffer drawn, back, is swapped, as Mesa ages a GBM
/// surface's buffers: those drawn before a frame older, back 1.
fn swap_ages(ages: &mut [u32], back: usize) {
    for a in ages.iter_mut().filter(|a| **a > 0) {
        *a += 1;
    }
    ages[back] = 1;
}

/// Which screen picture: one of the two composed (`Gpu::front` is the
/// last), the transition's step, the one a transition runs from
/// (`Gpu::keep`), the magnifier's (`Gpu::put_zoomed`), or the page under
/// a page a finger drags back (`Gpu::put_under`).
#[derive(Clone, Copy, Debug, PartialEq)]
pub enum Pic {
    Screen(usize),
    Step,
    Kept,
    Zoom,
    Under,
}

/// The pointer for the panel: its picture (premultiplied, transparent
/// around the arrow) and where its corner is on the screen.
#[derive(Clone, Copy)]
pub struct Arrow<'a> {
    pub pm: &'a Pixmap,
    pub at: (i32, i32),
}

/// What PHONE_PAINT_GPU, or the board without it (`choose`), asks for: the
/// CPU path (anything but these), the GPU path on a GPU ("1": it composes
/// what the CPU paints, L1; "raster": it paints the display list too, L2,
/// see layers), or L1 on a software rasterizer too ("soft"): the test
/// mode, for a device without a GPU driver (QEMU's virtio-gpu with Mesa's
/// kms_swrast), slower than the CPU path.
#[derive(Clone, Copy, Debug, PartialEq)]
pub enum Ask {
    Cpu,
    Compose,
    Raster,
    Soft,
}

impl Ask {
    pub fn parse(v: Option<&str>) -> Ask {
        match v {
            Some("1") => Ask::Compose,
            Some("raster") => Ask::Raster,
            Some("soft") => Ask::Soft,
            _ => Ask::Cpu,
        }
    }

    /// PHONE_PAINT_GPU (env) if it is set, whatever it says; else the
    /// board's policy (sku.json's paint_gpu, frame::Device's gpu).
    pub fn choose(env: Option<&str>, board: &str) -> Ask {
        match (env, board) {
            (Some(_), _) => Ask::parse(env),
            (None, "compose") => Ask::Compose,
            (None, "raster") => Ask::Raster,
            (None, _) => Ask::Cpu,
        }
    }

    pub fn from_env() -> Ask {
        Ask::parse(std::env::var("PHONE_PAINT_GPU").ok().as_deref())
    }
}

/// Whether a GL renderer's name is one of Mesa's rasterizers on the CPU,
/// which it falls back to where no GPU driver takes the device.
fn software(renderer: &str) -> bool {
    let name = renderer.to_lowercase();
    ["llvmpipe", "softpipe", "swrast", "software"].iter().any(|s| name.contains(s))
}

/// PHONE_PAINT_GPU_FAIL=<n>: the GPU path fails on purpose at the n-th
/// frame it puts on the panel, as a swap or a flip can fail (a test of the
/// fallback to the CPU path); PHONE_PAINT_GPU_POOL_FAIL=<n>: at the n-th
/// frame handed over from a buffer of our own, as its flip can fail (a
/// test of the fallback to the GBM surface).
#[derive(Debug, Default)]
struct Fail {
    name: &'static str,
    at: Option<u64>,
    shown: u64,
}

impl Fail {
    fn parse(name: &'static str, v: Option<&str>) -> Fail {
        Fail { name, at: v.and_then(|v| v.parse().ok()).filter(|&n| n > 0), shown: 0 }
    }

    fn from_env(name: &'static str) -> Fail {
        Fail::parse(name, std::env::var(name).ok().as_deref())
    }

    /// One more frame for the panel.
    fn frame(&mut self) -> Result<(), String> {
        self.shown += 1;
        match self.at {
            Some(n) if n == self.shown => Err(format!("failing on purpose at frame {n} ({})", self.name)),
            _ => Ok(()),
        }
    }
}

/// Why a frame did not reach the panel: something of the buffers of our
/// own (making them, picking one, its framebuffer or its flip), after
/// which a GBM surface takes over; or anything else, after which the CPU
/// path does (main.rs).
enum Unshown {
    Own(String),
    Other(String),
}

impl From<String> for Unshown {
    fn from(e: String) -> Unshown {
        Unshown::Other(e)
    }
}

impl From<&str> for Unshown {
    fn from(e: &str) -> Unshown {
        Unshown::Other(e.into())
    }
}

impl From<Unshown> for String {
    fn from(e: Unshown) -> String {
        match e {
            Unshown::Own(e) | Unshown::Other(e) => e,
        }
    }
}

/// The targets of bands gone kept for the next band: at most SPARE of
/// them and SPARE_BYTES, as the CPU's caches keep of what the last frames
/// did not use (canvas.rs's CACHE_SPARE, raster.rs's PICS_SPARE).
const SPARE: usize = 2;
const SPARE_BYTES: usize = 16 << 20;

/// How many of the spare targets of these bytes, the first first, are
/// kept.
fn spare_kept(spare: impl Iterator<Item = usize>) -> usize {
    let mut all = 0;
    spare
        .take(SPARE)
        .take_while(|b| {
            all += b;
            all <= SPARE_BYTES
        })
        .count()
}

/// Bytes a texel of a texture in format (RGBA, LUMINANCE) takes; RGB is
/// counted as RGBA, as GPUs keep it.
fn texel(format: u32) -> usize {
    if format == glow::LUMINANCE {
        1
    } else {
        4
    }
}

impl Tex {
    /// Its bytes as RGBA.
    pub fn bytes(&self) -> usize {
        (self.w * self.h) as usize * 4
    }
}

/// Of one kind of what the GPU path holds: how many and their bytes now,
/// and at most since it started.
#[derive(Clone, Copy, Debug, Default, PartialEq)]
pub struct Held {
    pub n: usize,
    pub bytes: usize,
    pub most: usize,
    pub peak: usize,
}

impl Held {
    fn add(&mut self, bytes: usize) {
        (self.n, self.bytes) = (self.n + 1, self.bytes + bytes);
        (self.most, self.peak) = (self.most.max(self.n), self.peak.max(self.bytes));
    }

    fn sub(&mut self, bytes: usize) {
        (self.n, self.bytes) = (self.n.saturating_sub(1), self.bytes.saturating_sub(bytes));
    }

    fn json(&self) -> serde_json::Value {
        serde_json::json!({"n": self.n, "bytes": self.bytes, "most": self.most, "peak": self.peak})
    }
}

/// What the GPU path holds of the memory, which on a phone is the RAM the
/// apps use (one memory for the GPU and the CPU): its textures, the
/// framebuffers they and the panel's buffers are drawn through and
/// scanned out from (no memory of their own), and the GBM surface's
/// buffers it was given; counted where they are made and let go of.
/// peak: the textures' and buffers' bytes at most; released: how often
/// the panel off let go of memory, and the bytes.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct Mem {
    pub textures: Held,
    pub framebuffers: Held,
    pub gbm: Held,
    pub peak: usize,
    pub released: (u64, usize),
    buffers: Vec<usize>,
    /// Makes no more targets, as a GPU out of memory (tests).
    #[cfg(test)]
    pub refuse: bool,
}

impl Mem {
    /// The bytes held: the textures' and the GBM buffers'.
    pub fn bytes(&self) -> usize {
        self.textures.bytes + self.gbm.bytes
    }

    fn top(&mut self) {
        self.peak = self.peak.max(self.bytes());
    }

    /// A texture of w x h in format, counted (`texture_of`).
    pub unsafe fn texture(&mut self, gl: &glow::Context, w: u32, h: u32, format: u32) -> Result<Tex, String> {
        let t = texture_of(gl, w, h, format)?;
        self.textures.add((t.w * t.h) as usize * texel(format));
        self.top();
        Ok(t)
    }

    /// An RGBA texture with a framebuffer, counted (`target`).
    unsafe fn target(&mut self, gl: &glow::Context, w: u32, h: u32) -> Result<Target, String> {
        #[cfg(test)]
        if self.refuse {
            return Err(format!("no memory for a {w}x{h} target"));
        }
        let t = target(gl, w, h)?;
        self.textures.add(t.tex.bytes());
        self.framebuffers.add(0);
        self.top();
        Ok(t)
    }

    /// An RGBA texture let go of.
    pub unsafe fn delete(&mut self, gl: &glow::Context, t: Tex) {
        self.delete_of(gl, t, glow::RGBA);
    }

    /// A texture in format let go of.
    pub unsafe fn delete_of(&mut self, gl: &glow::Context, t: Tex, format: u32) {
        gl.delete_texture(t.id);
        self.textures.sub((t.w * t.h) as usize * texel(format));
    }

    unsafe fn delete_target(&mut self, gl: &glow::Context, t: Target) {
        gl.delete_framebuffer(t.fb);
        self.framebuffers.sub(0);
        self.delete(gl, t.tex);
    }

    /// A buffer of the panel's (key: which) of these bytes, the display's
    /// framebuffer made for it, the first time it is given.
    fn buffer(&mut self, key: usize, bytes: usize) {
        if !self.buffers.contains(&key) {
            self.buffers.push(key);
            self.gbm.add(bytes);
            self.framebuffers.add(0);
            self.top();
        }
    }

    /// A buffer of the panel's of `buffer` let go of.
    fn unbuffer(&mut self, key: usize, bytes: usize) {
        if let Some(i) = self.buffers.iter().position(|&k| k == key) {
            self.buffers.swap_remove(i);
            self.gbm.sub(bytes);
            self.framebuffers.sub(0);
        }
    }
}

pub struct Gpu {
    egl: Egl,
    dpy: egl::Display,
    ctx: egl::Context,
    panel: Option<Panel>,
    gl: glow::Context,
    compose: glow::Program,
    slide: glow::Program,
    parallax_prog: glow::Program,
    panel_prog: glow::Program,
    grow: glow::Program,
    fade_prog: glow::Program,
    zoom_prog: glow::Program,
    flip_prog: glow::Program,
    present: glow::Program,
    quad: glow::Buffer,
    size: (u32, u32),
    page: Target,
    top: Target,
    bands: Vec<(i32, Target)>,
    slides: Vec<(u64, Tex, IRect)>,
    /// The videos composed (layers.rs's Video): surface, the frame named
    /// when its newest was taken, its frames.
    videos: Vec<(String, u32, Film)>,
    /// glEGLImageTargetTexture2DOES where videos' frames are imported
    /// (`imports`); the surfaces (Film's gen) whose import failed, whose
    /// frames are uploaded.
    import: Option<ImageTarget>,
    unimported: Vec<u64>,
    /// EGL_EXT_image_dma_buf_import_modifiers: a buffer's DRM modifier
    /// goes with its import (web pages' buffers).
    modifiers: bool,
    /// Makes every import fail, as a driver refusing the dmabufs (tests).
    #[cfg(test)]
    pub refuse_import: bool,
    spare: Vec<Target>,
    empty: Tex,
    arrow: Option<Tex>,
    screens: [Target; 2],
    step: Option<Target>,
    /// On a panel, the transition's step not yet drawn into `step`: its
    /// plan, progress and pictures. `show` draws it straight into the
    /// panel's buffer; it is drawn into `step` (made then if it is not
    /// yet) only when that picture is wanted (kept, or shown through the
    /// present pass), or before one of its pictures is drawn over, until
    /// another picture is shown or kept, or the panel goes off.
    step_due: Option<(Plan, f32, Pic, Pic)>,
    kept: Option<Target>,
    under: Option<Target>,
    /// What paints behind a transition's pictures (`put_behind`); while it
    /// is put, its key.
    behind: Option<Tex>,
    behind_key: Option<Option<u64>>,
    front: usize,
    /// The textures get their first upload whole.
    fresh: bool,
    /// UNPACK_ROW_LENGTH (GLES 3, GL_EXT_unpack_subimage): a rectangle is
    /// uploaded from the picture's rows as they are.
    row_length: bool,
    /// Pixels uploaded by the last compose.
    pub uploaded: usize,
    pub mem: Mem,
    /// L2: what paints rastered layers, made when first needed; whether it
    /// is to read the pixel under by framebuffer fetch.
    raster: Option<Raster>,
    fetch: bool,
    fail: Fail,
    own_fail: Fail,
    /// Settings › Accessibility's look: the filters the present pass
    /// applies; the magnifier's picture and the copy of it last uploaded;
    /// whether either changed since the panel was last given a frame.
    look: Look,
    zoom: Option<(Target, Pixmap)>,
    restyled: bool,
    /// What each screen picture lags the screen composed last by (the
    /// screen's damage composed into the other since); what changed on
    /// the screen since the panel was last given a frame, the picture it
    /// was given (Pic's kind) and where the pointer was on it; the
    /// frames given's damage.
    lag: [Dirt; 2],
    pending: Dirt,
    given: Option<u8>,
    pointer: Option<IRect>,
    history: History,
    /// EGL_EXT_buffer_age; EGL_KHR_fence_sync, and the fence after the
    /// last frame given; EGL_ANDROID_native_fence_sync (said, not used).
    ages: bool,
    fences: bool,
    fence: Option<egl::Sync>,
    native_fences: bool,
    /// Why the panel's buffers are a GBM surface's, not our own.
    surface_why: String,
    /// EGL_EXT_image_dma_buf_import and GL_OES_EGL_image_external, for the
    /// log (45-6t-checklist.md §14.50).
    dmabufs: (bool, bool),
    pub drew: Drew,
    _gles: Option<libloading::Library>,
    #[cfg(test)]
    _turn: Option<turn::Turn>,
}

/// Tests' headless contexts take turns: Mesa 23.1's llvmpipe crashes
/// (lp_scene_is_resource_referenced, from glCopyTexSubImage2D) when two
/// contexts of the process copy at once. The renderer has one context.
#[cfg(test)]
mod turn {
    use std::sync::{Condvar, Mutex, PoisonError};
    use std::thread::{self, ThreadId};

    static HELD: Mutex<Option<(ThreadId, usize)>> = Mutex::new(None);
    static FREE: Condvar = Condvar::new();

    pub struct Turn;

    /// Waits for no other thread to hold a context; a thread may hold
    /// several.
    pub fn take() -> Turn {
        let me = thread::current().id();
        let mut held = HELD.lock().unwrap_or_else(PoisonError::into_inner);
        loop {
            match &mut *held {
                None => *held = Some((me, 1)),
                Some((t, n)) if *t == me => *n += 1,
                Some(_) => {
                    held = FREE.wait(held).unwrap_or_else(PoisonError::into_inner);
                    continue;
                }
            }
            return Turn;
        }
    }

    impl Drop for Turn {
        fn drop(&mut self) {
            let mut held = HELD.lock().unwrap_or_else(PoisonError::into_inner);
            if let Some((_, n)) = &mut *held {
                *n -= 1;
                if *n == 0 {
                    *held = None;
                    FREE.notify_all();
                }
            }
        }
    }
}

fn es(e: egl::Error) -> String {
    format!("EGL: {e}")
}

/// A system library, never unloaded: Mesa's libraries register exit
/// handlers that must not outlive their code.
pub fn library(path: &str) -> Result<libloading::Library, String> {
    // SAFETY: a system library; its initialisers run here.
    unsafe { libloading::os::unix::Library::open(Some(path), libc::RTLD_NOW | libc::RTLD_NODELETE) }.map(Into::into).map_err(|e| format!("{path}: {e}"))
}

fn load_egl(path: &str) -> Result<Egl, String> {
    let lib = library(path)?;
    // SAFETY: the EGL 1.5 entry points, read from libEGL with their
    // signatures by khronos-egl.
    unsafe { Egl::load_required_from(lib) }.map_err(|e| format!("{path}: {e}"))
}

/// A GLES 2 context on dpy with a config for surface_type; with visual, the
/// config whose native visual is that format (GBM's).
fn context(egl: &Egl, dpy: egl::Display, surface_type: egl::Int, visual: Option<u32>) -> Result<(egl::Config, egl::Context), String> {
    egl.bind_api(egl::OPENGL_ES_API).map_err(es)?;
    let attrs = [egl::RENDERABLE_TYPE, egl::OPENGL_ES2_BIT, egl::SURFACE_TYPE, surface_type, egl::RED_SIZE, 8, egl::GREEN_SIZE, 8, egl::BLUE_SIZE, 8, egl::NONE];
    let mut configs = Vec::with_capacity(64);
    egl.choose_config(dpy, &attrs, &mut configs).map_err(es)?;
    let configs: Vec<_> = configs.into_iter().map(|c| (c, egl.get_config_attrib(dpy, c, egl::NATIVE_VISUAL_ID).ok())).collect();
    let cfg = pick_config(&configs, visual)?;
    let ctx = egl.create_context(dpy, cfg, None, &[egl::CONTEXT_CLIENT_VERSION, 2, egl::NONE]).map_err(es)?;
    Ok((cfg, ctx))
}

/// Of configs with their native visuals, the first whose visual is want
/// (a driver may have none for a format the display takes: then the CPU
/// draws); without want, the first.
fn pick_config<C: Copy>(configs: &[(C, Option<egl::Int>)], want: Option<u32>) -> Result<C, String> {
    configs.iter().find(|(_, v)| want.is_none_or(|w| *v == Some(w as egl::Int))).map(|&(c, _)| c).ok_or_else(|| match want {
        Some(w) => format!("no EGL config for GLES 2 whose native visual is {}, the display's format", kms::fourcc_name(w)),
        None => "no EGL config for GLES 2 with 8-bit colour".into(),
    })
}

/// The GBM surface's format and its EGL visual: the display's (its primary
/// plane's, kms::pick_format), so that its buffers become framebuffers the
/// plane takes; without a display, XRGB8888.
fn surface_format(display: Option<kms::Format>) -> u32 {
    display.map_or(gbm::XRGB8888, kms::Format::code)
}

impl Gpu {
    /// Without a panel: the screens are only read back.
    pub fn headless(width: u32, height: u32) -> Result<Gpu, String> {
        Self::headless_from(EGL_LIB, width, height)
    }

    fn headless_from(lib: &str, width: u32, height: u32) -> Result<Gpu, String> {
        #[cfg(test)]
        let turn = turn::take();
        let egl = load_egl(lib)?;
        // SAFETY: the default display of the surfaceless platform.
        let dpy = unsafe { egl.get_platform_display(PLATFORM_SURFACELESS, egl::DEFAULT_DISPLAY, &[egl::ATTRIB_NONE]) }.map_err(es)?;
        egl.initialize(dpy).map_err(es)?;
        let (_, ctx) = context(&egl, dpy, 0, None)?;
        egl.make_current(dpy, None, None, Some(ctx)).map_err(es)?;
        #[cfg_attr(not(test), allow(unused_mut))]
        let mut g = Self::setup(egl, dpy, ctx, None, width, height)?;
        #[cfg(test)]
        {
            g._turn = Some(turn);
        }
        Ok(g)
    }

    /// On the panel: buffers of our own (`Bufs::Pool`), else a GBM surface,
    /// of the mode's size in the display's format on the display's device,
    /// or on the GPU's render node (its buffers linear, imported by the
    /// display), the screens drawn width × height and put on it as
    /// the display turns or places them; on a software rasterizer only if
    /// soft.
    pub fn on_panel(d: &mut kms::Display, render: Option<&Node>, width: u32, height: u32, soft: bool) -> Result<Gpu, String> {
        let fd = render.map_or(d.fd(), Node::fd);
        let (size, turned, origin) = ((d.width, d.height), d.rotated, d.origin);
        let mut g = Self::on_device(fd, render.is_some(), Some(d), size, turned, origin, width, height, soft)?;
        (g.fail, g.own_fail) = (Fail::from_env("PHONE_PAINT_GPU_FAIL"), Fail::from_env("PHONE_PAINT_GPU_POOL_FAIL"));
        Ok(g)
    }

    /// split: fd is not the display's device; d: the display, to check the
    /// surface's first buffer becomes a framebuffer on it.
    #[allow(clippy::too_many_arguments)]
    fn on_device(fd: std::os::fd::RawFd, split: bool, mut d: Option<&mut kms::Display>, size: (u32, u32), turned: bool, origin: (usize, usize), width: u32, height: u32, soft: bool) -> Result<Gpu, String> {
        let format = surface_format(d.as_ref().map(|d| d.format));
        let mut gbm = Gbm::device_on(fd)?;
        let egl = load_egl(EGL_LIB)?;
        // SAFETY: the GBM device lives in Panel, longer than the display
        // (Drop terminates it first).
        let dpy = unsafe { egl.get_platform_display(PLATFORM_GBM, gbm.device(), &[egl::ATTRIB_NONE]) }.map_err(es)?;
        egl.initialize(dpy).map_err(es)?;
        let (cfg, ctx) = context(&egl, dpy, egl::WINDOW_BIT, Some(format)).inspect_err(|_| {
            let _ = egl.terminate(dpy);
        })?;
        // Buffers of our own are drawn into through framebuffers, with no
        // EGL surface current.
        let exts = egl.query_string(Some(dpy), egl::EXTENSIONS).map(|s| s.to_string_lossy().into_owned()).unwrap_or_default();
        let missing = ["EGL_KHR_surfaceless_context", "EGL_KHR_image_pixmap"].into_iter().find(|e| !exts.split_whitespace().any(|x| x == *e));
        let own = match missing {
            _ if !pool_wanted() => Err("PHONE_PAINT_GPU_POOL=0".to_string()),
            Some(e) => Err(format!("no {e}")),
            None => egl.make_current(dpy, None, None, Some(ctx)).map_err(es),
        };
        let bufs = match &own {
            Ok(()) => Bufs::Pool { gbm, bufs: Vec::new(), fbs: Vec::new(), split, finish: split, shown: None, queued: None, cfg, format },
            Err(_) => match window(&egl, dpy, cfg, ctx, &mut gbm, size, format, split) {
                Ok(surface) => Bufs::Gbm { gbm, surface, fbs: Vec::new(), split, shown: None, queued: None },
                Err(e) => {
                    let _ = egl.terminate(dpy);
                    return Err(e);
                }
            },
        };
        let mut g = Self::setup(egl, dpy, ctx, Some(Panel { size, turned, origin, bufs }), width, height)?;
        g.surface_why = own.err().unwrap_or_default();
        // Where no GPU driver takes the device, Mesa renders with llvmpipe
        // or softpipe into dumb buffers (kms_swrast): slower than the CPU
        // path, llvmpipe on many threads.
        let name = g.renderer();
        if software(&name) && !soft {
            return Err(format!("{name} is a software rasterizer (PHONE_PAINT_GPU=soft composes on it, for tests)"));
        }
        if let Some(Panel { bufs: Bufs::Pool { finish, .. }, .. }) = g.panel.as_mut() {
            // A software rasterizer's frame is not finished when flushed,
            // and the display does not wait for it.
            *finish |= software(&name);
            if let Err(e) = g.own().and_then(|()| g.probe(d.as_deref_mut())) {
                eprintln!("phone-paint: gpu: buffers of our own: {e}; through a GBM surface");
                // None is shown yet. They go first: where the surface
                // cannot be made either, their framebuffers on the display
                // would outlive the GPU path.
                g.drop_pool(d.as_deref_mut(), None);
                g.use_surface()?;
                g.surface_why = e;
            }
        }
        if let Some(Panel { bufs: Bufs::Gbm { .. }, .. }) = g.panel.as_ref() {
            g.probe(d)?;
        }
        Ok(g)
    }

    /// Makes the buffers of our own (`Bufs::Pool`) there are not, each
    /// drawn into through an EGLImage of it (GL_OES_EGL_image), counted as
    /// a GBM surface's; on a panel of no device, its textures.
    fn own(&mut self) -> Result<(), String> {
        if let Some(Panel { size, bufs: Bufs::Sim { bufs, pool: true, .. }, .. }) = self.panel.as_mut() {
            while bufs.len() < POOL_BUFFERS {
                // SAFETY: GL calls on the current context.
                bufs.push((unsafe { self.mem.target(&self.gl, size.0, size.1) }?, 0));
            }
            return Ok(());
        }
        let Some(Panel { size, bufs: Bufs::Pool { gbm, bufs, split, format, .. }, .. }) = self.panel.as_mut() else { return Ok(()) };
        if bufs.len() >= POOL_BUFFERS {
            return Ok(());
        }
        let f = self.egl.get_proc_address("glEGLImageTargetRenderbufferStorageOES").ok_or("no glEGLImageTargetRenderbufferStorageOES (GL_OES_EGL_image)")?;
        // SAFETY: GL_OES_EGL_image's
        // void glEGLImageTargetRenderbufferStorageOES(GLenum, GLeglImageOES).
        let f: ImageTarget = unsafe { std::mem::transmute::<extern "system" fn(), ImageTarget>(f) };
        while bufs.len() < POOL_BUFFERS {
            let bo = gbm.create(size.0, size.1, *format, *split)?;
            // SAFETY: an EGLImage of a live GBM buffer of this display's
            // device (EGL_KHR_image_pixmap), destroyed before it (drop_own);
            // GL calls on the current context.
            let made = unsafe {
                self.egl
                    .create_image(self.dpy, egl::Context::from_ptr(egl::NO_CONTEXT), NATIVE_PIXMAP, egl::ClientBuffer::from_ptr(bo.ptr), &[egl::ATTRIB_NONE])
                    .map_err(|e| format!("an EGLImage of a GBM buffer: {e}"))
                    .and_then(|image| {
                        image_target(&self.gl, f, image, bo.size).map(|(rb, fb)| (image, rb, fb)).inspect_err(|_| {
                            let _ = self.egl.destroy_image(self.dpy, image);
                        })
                    })
            };
            match made {
                Ok((image, rb, fb)) => {
                    self.mem.buffer(bo.ptr as usize, bo.pitch as usize * bo.size.1 as usize);
                    bufs.push(Own { bo, image, rb, fb, age: 0 });
                }
                Err(e) => {
                    gbm.destroy(bo);
                    return Err(e);
                }
            }
        }
        Ok(())
    }

    /// From buffers of our own that could not be made or shown to a GBM
    /// surface on the same device, made current: they and their
    /// framebuffers are given back, to be let go of (`let_go`) once the
    /// display shows none of them. Where the surface cannot be made they
    /// stay. On a panel of no device: from its textures picked as buffers
    /// of our own to as many as a surface has, picked as its are.
    fn use_surface(&mut self) -> Result<Retired, String> {
        let Some(panel) = self.panel.as_mut() else { return Ok(Retired::default()) };
        let size = panel.size;
        match &mut panel.bufs {
            Bufs::Pool { gbm, split, cfg, format, .. } => {
                let surface = window(&self.egl, self.dpy, *cfg, self.ctx, gbm, size, *format, *split)?;
                let empty = Bufs::Sim { bufs: Vec::new(), shown: None, queued: None, pool: false };
                let Bufs::Pool { gbm, bufs, fbs, split, .. } = std::mem::replace(&mut panel.bufs, empty) else { unreachable!("buffers of our own") };
                panel.bufs = Bufs::Gbm { gbm, surface, fbs: Vec::new(), split, shown: None, queued: None };
                Ok((bufs, fbs))
            }
            Bufs::Sim { bufs, shown, queued, pool } if *pool => {
                let mut made = Vec::with_capacity(SIM_BUFFERS);
                for _ in 0..SIM_BUFFERS {
                    // SAFETY: GL calls on the current context.
                    match unsafe { self.mem.target(&self.gl, size.0, size.1) } {
                        Ok(t) => made.push((t, 0)),
                        Err(e) => {
                            for (t, _) in made {
                                // SAFETY: as above; made here.
                                unsafe { self.mem.delete_target(&self.gl, t) };
                            }
                            return Err(e);
                        }
                    }
                }
                for (t, _) in std::mem::replace(bufs, made) {
                    // SAFETY: GL calls on the current context.
                    unsafe { self.mem.delete_target(&self.gl, t) };
                }
                (*shown, *queued, *pool) = (None, None, false);
                Ok(Retired::default())
            }
            _ => Ok(Retired::default()),
        }
    }

    /// Buffers of our own let go of, and their framebuffers on d (the
    /// display shows none of them), uncounted.
    fn let_go(&mut self, d: Option<&mut kms::Display>, (bufs, fbs): Retired) {
        if let Some(d) = d {
            for (_, fb) in fbs {
                d.remove_fb(fb);
            }
        }
        let Some(Panel { bufs: Bufs::Pool { gbm, .. } | Bufs::Gbm { gbm, .. }, .. }) = self.panel.as_ref() else { return };
        for o in bufs {
            // SAFETY: GL calls on the current context; the buffer is ours.
            unsafe { drop_own(&self.egl, self.dpy, &self.gl, gbm, &mut self.mem, o) };
        }
    }

    /// Of the buffers of our own all but the one at keep (which becomes
    /// the first) go, with their framebuffers on d; on a panel of no
    /// device, of its textures picked as buffers of our own. Without d
    /// they stay where the display has framebuffers of them.
    fn drop_pool(&mut self, d: Option<&mut kms::Display>, keep: Option<usize>) {
        let Some(panel) = self.panel.as_mut() else { return };
        match &mut panel.bufs {
            Bufs::Pool { bufs, fbs, shown, queued, .. } if d.is_some() || fbs.is_empty() => {
                let mut gone = Retired::default();
                for (i, o) in std::mem::take(bufs).into_iter().enumerate() {
                    if Some(i) == keep {
                        bufs.push(o);
                    } else {
                        gone.0.push(o);
                    }
                }
                let ptrs: Vec<usize> = gone.0.iter().map(|o| o.bo.ptr as usize).collect();
                (gone.1, *fbs) = std::mem::take(fbs).into_iter().partition(|(p, _)| ptrs.contains(p));
                (*shown, *queued) = (keep.map(|_| 0), None);
                self.let_go(d, gone);
            }
            Bufs::Sim { bufs, shown, queued, pool: true } => {
                for (i, (t, a)) in std::mem::take(bufs).into_iter().enumerate() {
                    if Some(i) == keep {
                        bufs.push((t, a));
                    } else {
                        // SAFETY: GL calls on the current context.
                        unsafe { self.mem.delete_target(&self.gl, t) };
                    }
                }
                (*shown, *queued) = (keep.map(|_| 0), None);
            }
            _ => {}
        }
    }

    /// The GL renderer's name (the GPU and its driver).
    pub fn renderer(&self) -> String {
        // SAFETY: a GL call on the current context.
        unsafe { self.gl.get_parameter_string(glow::RENDERER) }
    }

    /// A first frame through the GBM surface, not shown: the surface can
    /// give buffers that the display takes as framebuffers. Buffers of our
    /// own are all made framebuffers of the display.
    fn probe(&mut self, d: Option<&mut kms::Display>) -> Result<(), String> {
        if let Some(Panel { bufs: Bufs::Pool { gbm, bufs, fbs, split, .. }, .. }) = self.panel.as_mut() {
            if let Some(d) = d {
                for o in bufs.iter() {
                    framebuffer(gbm, fbs, *split, d, o.bo)?;
                }
            }
            return Ok(());
        }
        let Some(Panel { size, bufs: Bufs::Gbm { surface, .. }, .. }) = self.panel.as_ref() else { return Ok(()) };
        let (size, surface) = (*size, *surface);
        // SAFETY: GL calls on the current context.
        unsafe {
            self.bind(None, size.0, size.1);
            self.gl.clear_color(0.0, 0.0, 0.0, 1.0);
            self.gl.clear(glow::COLOR_BUFFER_BIT);
        }
        self.egl.swap_buffers(self.dpy, surface).map_err(es)?;
        self.history.push(None);
        let Some(Panel { bufs: Bufs::Gbm { gbm, fbs, split, .. }, .. }) = self.panel.as_mut() else { return Ok(()) };
        let bo = gbm.lock_front().ok_or("the GBM surface gave no buffer")?;
        let fb = d.map_or(Ok(()), |d| framebuffer(gbm, fbs, *split, d, bo).map(|_| ()));
        gbm.release(bo);
        self.mem.buffer(bo.ptr as usize, bo.pitch as usize * bo.size.1 as usize);
        fb
    }

    /// For a panel of no device (kms::Display::paced, flipping: a host's
    /// run of the gate): headless, the panel's buffers textures of its
    /// size, as many and picked as buffers of our own are or, with
    /// PHONE_PAINT_GPU_POOL=0, as a GBM surface's; the screens put on it as
    /// it turns or places them; on a software rasterizer only if soft.
    pub fn simulated(d: &kms::Display, width: u32, height: u32, soft: bool) -> Result<Gpu, String> {
        Self::simulated_as(d, width, height, soft, pool_wanted())
    }

    fn simulated_as(d: &kms::Display, width: u32, height: u32, soft: bool, pool: bool) -> Result<Gpu, String> {
        let mut g = Self::headless(width, height)?;
        let name = g.renderer();
        if software(&name) && !soft {
            return Err(format!("{name} is a software rasterizer (PHONE_PAINT_GPU=soft composes on it, for tests)"));
        }
        let size = (d.width, d.height);
        let n = if pool { POOL_BUFFERS } else { SIM_BUFFERS };
        let mut bufs = Vec::with_capacity(n);
        for _ in 0..n {
            // SAFETY: GL calls on the current context.
            bufs.push((unsafe { g.mem.target(&g.gl, size.0, size.1) }?, 0));
        }
        g.panel = Some(Panel { size, turned: d.rotated, origin: d.origin, bufs: Bufs::Sim { bufs, shown: None, queued: None, pool } });
        (g.fail, g.own_fail) = (Fail::from_env("PHONE_PAINT_GPU_FAIL"), Fail::from_env("PHONE_PAINT_GPU_POOL_FAIL"));
        if !pool {
            g.surface_why = "PHONE_PAINT_GPU_POOL=0".into();
        }
        g.ages = true;
        Ok(g)
    }

    /// What the GPU path has for putting frames on the panel and for
    /// taking videos' frames as dmabufs, for the log.
    pub fn present_caps(&self) -> String {
        let yes = |b: bool| if b { "yes" } else { "no" };
        let own = match self.panel.as_ref().map(|p| &p.bufs) {
            Some(Bufs::Pool { .. } | Bufs::Sim { pool: true, .. }) => "yes".to_string(),
            Some(Bufs::Gbm { .. } | Bufs::Sim { pool: false, .. }) => format!("no ({})", self.surface_why),
            None => "no (no panel)".to_string(),
        };
        format!(
            "own buffers {own}, buffer age {}, fences {}, native fence fds {}, dmabuf import {}, external textures {}",
            yes(self.ages),
            yes(self.fences),
            yes(self.native_fences),
            yes(self.dmabufs.0),
            yes(self.dmabufs.1)
        )
    }

    fn setup(egl: Egl, dpy: egl::Display, ctx: egl::Context, panel: Option<Panel>, width: u32, height: u32) -> Result<Gpu, String> {
        // For functions EGL does not hand out.
        let gles = library(GLES_LIB).ok();
        // SAFETY: the context is current on this thread; the functions are
        // looked up by their GLES names.
        let gl = unsafe {
            glow::Context::from_loader_function(|name| {
                if let Some(f) = egl.get_proc_address(name) {
                    return f as *const c_void;
                }
                let sym = format!("{name}\0");
                gles.as_ref().and_then(|l| l.get::<*const c_void>(sym.as_bytes()).ok().map(|f| *f)).unwrap_or(std::ptr::null())
            })
        };
        let fail = |e: String| {
            if panel.is_some() {
                let _ = egl.terminate(dpy);
            }
            Err(e)
        };
        // SAFETY: GL calls on the current context.
        unsafe {
            let bits = gl.get_shader_precision_format(glow::FRAGMENT_SHADER, glow::HIGH_FLOAT).map_or(0, |p| p.precision);
            if bits < HIGHP_BITS {
                return fail(format!("fragment shaders have {bits}-bit highp floats; the composition needs {HIGHP_BITS}"));
            }
            let row_length = gl.version().major >= 3 || gl.supported_extensions().contains("GL_EXT_unpack_subimage");
            let fetch = gl.version().major >= 3 && gl.supported_extensions().contains("GL_EXT_shader_framebuffer_fetch") && std::env::var("PHONE_PAINT_RASTER_FETCH").map_or(true, |v| v != "0");
            let progs = [COMPOSE, SLIDE, PARALLAX, PANEL, GROW, FADE, ZOOM, FLIP, PRESENT].map(|fs| program(&gl, fs));
            let [compose, slide, parallax_prog, panel_prog, grow, fade_prog, zoom_prog, flip_prog, present] = match progs {
                [Ok(a), Ok(b), Ok(c), Ok(d), Ok(e), Ok(f), Ok(g), Ok(h), Ok(i)] => [a, b, c, d, e, f, g, h, i],
                other => return fail(other.into_iter().find_map(Result::err).unwrap_or_default()),
            };
            let quad = match gl.create_buffer() {
                Ok(b) => b,
                Err(e) => return fail(e),
            };
            gl.bind_buffer(glow::ARRAY_BUFFER, Some(quad));
            let corners: Vec<u8> = [-1.0f32, -1.0, 1.0, -1.0, -1.0, 1.0, 1.0, 1.0].iter().flat_map(|f| f.to_ne_bytes()).collect();
            gl.buffer_data_u8_slice(glow::ARRAY_BUFFER, &corners, glow::STATIC_DRAW);
            gl.enable_vertex_attrib_array(0);
            gl.vertex_attrib_pointer_f32(0, 2, glow::FLOAT, false, 8, 0);
            for cap in [glow::DITHER, glow::BLEND, glow::DEPTH_TEST, glow::SCISSOR_TEST, glow::CULL_FACE] {
                gl.disable(cap);
            }
            gl.pixel_store_i32(glow::UNPACK_ALIGNMENT, 4);
            gl.pixel_store_i32(glow::PACK_ALIGNMENT, 4);
            let mut mem = Mem::default();
            let made = (|| -> Result<_, String> {
                Ok((
                    mem.target(&gl, width, height)?,
                    mem.target(&gl, width, height)?,
                    mem.texture(&gl, 1, 1, glow::RGBA)?,
                    [mem.target(&gl, width, height)?, mem.target(&gl, width, height)?],
                ))
            })();
            let (page, top, empty, screens) = match made {
                Ok(m) => m,
                Err(e) => return fail(e),
            };
            gl.bind_texture(glow::TEXTURE_2D, Some(empty.id));
            gl.tex_sub_image_2d(glow::TEXTURE_2D, 0, 0, 0, 1, 1, glow::RGBA, glow::UNSIGNED_BYTE, glow::PixelUnpackData::Slice(Some(&[0, 0, 0, 0])));
            let exts = egl.query_string(Some(dpy), egl::EXTENSIONS).map(|s| s.to_string_lossy().into_owned()).unwrap_or_default();
            let has = |e: &str| exts.split_whitespace().any(|x| x == e);
            let (ages, fences, native_fences) = (has("EGL_EXT_buffer_age"), has("EGL_KHR_fence_sync"), has("EGL_ANDROID_native_fence_sync"));
            let dmabufs = (has("EGL_EXT_image_dma_buf_import"), gl.supported_extensions().contains("GL_OES_EGL_image_external"));
            let import = egl
                .get_proc_address("glEGLImageTargetTexture2DOES")
                .filter(|_| dmabufs.0 && gl.supported_extensions().contains("GL_OES_EGL_image") && import_wanted())
                // SAFETY: GL_OES_EGL_image's
                // void glEGLImageTargetTexture2DOES(GLenum, GLeglImageOES).
                .map(|f| std::mem::transmute::<extern "system" fn(), ImageTarget>(f));
            Ok(Gpu {
                egl,
                dpy,
                ctx,
                panel,
                gl,
                compose,
                slide,
                parallax_prog,
                panel_prog,
                grow,
                fade_prog,
                zoom_prog,
                flip_prog,
                present,
                quad,
                size: (width, height),
                page,
                top,
                bands: Vec::new(),
                slides: Vec::new(),
                videos: Vec::new(),
                import,
                unimported: Vec::new(),
                modifiers: has("EGL_EXT_image_dma_buf_import_modifiers"),
                #[cfg(test)]
                refuse_import: false,
                spare: Vec::new(),
                empty,
                arrow: None,
                screens,
                step: None,
                step_due: None,
                kept: None,
                under: None,
                behind: None,
                behind_key: None,
                front: 0,
                fresh: true,
                row_length,
                uploaded: 0,
                mem,
                raster: None,
                fetch,
                fail: Fail::default(),
                own_fail: Fail::default(),
                look: Look { invert: false, correct: None, zoom: 0.0 },
                zoom: None,
                restyled: false,
                lag: [None, None],
                pending: None,
                given: None,
                pointer: None,
                history: History::default(),
                ages,
                fences,
                fence: None,
                native_fences,
                surface_why: String::new(),
                dmabufs,
                drew: Drew::default(),
                _gles: gles,
                #[cfg(test)]
                _turn: None,
            })
        }
    }

    /// The screen composed last.
    pub fn front(&self) -> usize {
        self.front
    }

    /// Uploads what the split layers painted since the last call and, if
    /// the screen changed, composes it into the other screen picture (the
    /// new front). Returns whether it did.
    pub fn compose(&mut self, layers: &mut Layers) -> Result<bool, String> {
        let (w, h) = layers.size();
        if (w, h) != self.size {
            return Err(format!("layers of {w}x{h} for screens of {}x{}", self.size.0, self.size.1));
        }
        let whole = IRect::new(0, 0, w as i32, h as i32);
        let fresh = std::mem::take(&mut self.fresh);
        self.uploaded = 0;
        // SAFETY: GL calls on the current context; the uploads read inside
        // the pictures (rectangles clipped to them).
        unsafe {
            if layers.rastered() {
                self.paint(layers)?;
            } else {
                let dirty = layers.take_dirty();
                let top = layers.top().ok_or("the layers are not split")?;
                for (pm, tex, rects) in [(layers.page(), self.page.tex, &dirty.page), (top, self.top.tex, &dirty.top)] {
                    let rects: &[IRect] = if fresh { std::slice::from_ref(&whole) } else { rects };
                    for r in rects {
                        self.uploaded += self.upload(tex, pm, *r, (0, 0));
                    }
                }
                let keep: Vec<i32> = layers.bands().iter().map(|(k, _)| *k).collect();
                let (kept, gone): (Vec<_>, Vec<_>) = std::mem::take(&mut self.bands).into_iter().partition(|(k, t)| keep.contains(k) && layers.bands().iter().any(|(j, pm)| j == k && (pm.width(), pm.height()) == (t.tex.w, t.tex.h)));
                self.bands = kept;
                self.spare.extend(gone.into_iter().map(|(_, t)| t));
                for (k, pm) in layers.bands() {
                    let band = IRect::new(0, 0, pm.width() as i32, pm.height() as i32);
                    let new = !self.bands.iter().any(|(j, _)| j == k);
                    if new {
                        let t = self.band_target(pm.width(), pm.height())?;
                        self.bands.push((*k, t));
                    }
                    let t = self.bands.iter().find(|(j, _)| j == k).map(|(_, t)| t.tex).expect("band texture");
                    if new {
                        self.uploaded += self.upload(t, pm, band, (0, 0));
                    } else {
                        for (_, r) in dirty.bands.iter().filter(|(j, _)| j == k) {
                            self.uploaded += self.upload(t, pm, *r, (0, 0));
                        }
                    }
                }
            }
            for t in self.spare.split_off(spare_kept(self.spare.iter().map(|t| t.tex.bytes()))) {
                self.mem.delete_target(&self.gl, t);
            }
            let mut slides = Vec::new();
            for sl in layers.slides() {
                let from = sl.from.intersect(&whole);
                if from.is_empty() {
                    continue;
                }
                let t = match self.slides.iter().position(|(k, _, f)| *k == sl.key && *f == from) {
                    Some(i) => self.slides.swap_remove(i).1,
                    None => {
                        let t = self.mem.texture(&self.gl, (from.x1 - from.x0) as u32, (from.y1 - from.y0) as u32, glow::RGBA)?;
                        self.uploaded += self.upload(t, &sl.src, from, (from.x0, from.y0));
                        t
                    }
                };
                slides.push((sl.key, t, from));
            }
            for (_, t, _) in std::mem::replace(&mut self.slides, slides) {
                self.mem.delete(&self.gl, t);
            }
            let mut videos = Vec::new();
            for v in layers.videos() {
                let info = crate::surfaces::info(&v.id);
                let gen = info.map_or(0, |i| i.gen);
                let web = v.buf != 0 && self.import.is_some() && !self.unimported.contains(&gen);
                let (had, mut f) = match self.videos.iter().position(|(id, _, f)| *id == v.id && (f.tex().w, f.tex().h) == v.src && f.gen() == gen && matches!(f, Film::Web { .. }) == web) {
                    Some(i) => {
                        let (_, seq, f) = self.videos.swap_remove(i);
                        (Some(seq), f)
                    }
                    None => (None, self.new_film(&v.id, v.src, info, if web { v.buf } else { 0 })?),
                };
                if had != Some(v.seq) {
                    self.uploaded += self.film(&mut f, &v.id, v.buf, v.pixelated);
                }
                videos.push((v.id.clone(), v.seq, f));
            }
            for (_, _, f) in std::mem::replace(&mut self.videos, videos) {
                self.drop_film(f);
            }
            if !fresh && layers.last.screen.is_empty() {
                return Ok(false);
            }
            let changed: Dirt = if fresh { None } else { Some(layers.last.screen.clone()) };
            let t = 1 - self.front;
            let clip = scissors(&both(&self.lag[t], &changed), whole);
            self.drew.composes += 1;
            self.drew.composed += share(&clip, whole.area());
            self.lag[self.front] = both(&self.lag[self.front], &changed);
            self.lag[t] = Some(Vec::new());
            self.pending = both(&self.pending, &changed);
            self.before_drawing_over(Pic::Screen(t))?;
            let to = self.screens[t];
            self.bind(Some(to.fb), w, h);
            let p = self.compose;
            self.gl.use_program(Some(p));
            self.uniform2(p, "size", w as f32, h as f32);
            let (mut body, mut flags) = ([0.0, 0.0, 0.0, 1.0], [0.0; 3]);
            let mut band_tex = [self.empty, self.empty];
            if let Some((n, rows, band)) = layers.body().filter(|b| b.2 > 0) {
                let k0 = (rows.0 + n).div_euclid(band);
                body = [rows.0 as f32, rows.1 as f32, n as f32, band as f32];
                flags[0] = k0 as f32;
                for (i, k) in [k0, k0 + 1].into_iter().enumerate() {
                    if let Some((_, t)) = self.bands.iter().find(|(j, _)| *j == k) {
                        band_tex[i] = t.tex;
                        flags[i + 1] = 1.0;
                    }
                }
            }
            self.uniform4(p, "body", body);
            self.gl.uniform_3_f32(self.gl.get_uniform_location(p, "bands").as_ref(), flags[0], flags[1], flags[2]);
            let mut slide_tex = [self.empty, self.empty];
            for (i, tex) in slide_tex.iter_mut().enumerate() {
                let (rect, at) = match (layers.slides().get(i), self.slides.get(i)) {
                    (Some(sl), Some((_, t, from))) => {
                        *tex = *t;
                        let r = sl.shown(whole);
                        ([r.x0, r.y0, r.x1, r.y1].map(|v| v as f32), [from.x0 as f32, (from.y0 + sl.dy) as f32, t.w as f32, t.h as f32])
                    }
                    _ => ([0.0; 4], [0.0, 0.0, 1.0, 1.0]),
                };
                self.uniform4(p, &format!("rect{i}"), rect);
                self.uniform4(p, &format!("at{i}"), at);
            }
            let mut video_tex = [self.empty, self.empty];
            for (i, tex) in video_tex.iter_mut().enumerate() {
                let (rect, at) = match (layers.videos().get(i).filter(|v| !v.rect.intersect(&whole).is_empty() && v.at.2 > 0.0 && v.at.3 > 0.0), self.videos.get(i)) {
                    (Some(v), Some((_, _, f))) => {
                        *tex = f.tex();
                        let r = v.rect.intersect(&whole);
                        ([r.x0, r.y0, r.x1, r.y1].map(|x| x as f32), [v.at.0, v.at.1, v.at.2, v.at.3])
                    }
                    _ => ([0.0; 4], [0.0, 0.0, 1.0, 1.0]),
                };
                self.uniform4(p, &format!("vrect{i}"), rect);
                self.uniform4(p, &format!("vat{i}"), at);
            }
            self.gl.uniform_1_f32(self.gl.get_uniform_location(p, "vn").as_ref(), layers.videos().len().min(2) as f32);
            let units = [
                ("page", self.page.tex),
                ("top", self.top.tex),
                ("band0", band_tex[0]),
                ("band1", band_tex[1]),
                ("slide0", slide_tex[0]),
                ("slide1", slide_tex[1]),
                ("video0", video_tex[0]),
                ("video1", video_tex[1]),
            ];
            self.draw_in(p, &units, Some(&clip), whole);
        }
        self.front = 1 - self.front;
        Ok(true)
    }

    /// A target for a band of the body, a spare one if it fits.
    unsafe fn band_target(&mut self, w: u32, h: u32) -> Result<Target, String> {
        match self.spare.iter().position(|t| (t.tex.w, t.tex.h) == (w, h)) {
            Some(i) => Ok(self.spare.swap_remove(i)),
            None => self.mem.target(&self.gl, w, h),
        }
    }

    /// L2: the bands' targets brought to the layers' bands, and the jobs
    /// painted into the targets.
    unsafe fn paint(&mut self, layers: &mut Layers) -> Result<(), String> {
        let (w, h) = self.size;
        let keep = layers.band_numbers();
        let (kept, gone): (Vec<_>, Vec<_>) = std::mem::take(&mut self.bands).into_iter().partition(|(k, _)| keep.contains(k));
        self.bands = kept;
        self.spare.extend(gone.into_iter().map(|(_, t)| t));
        for k in keep {
            if !self.bands.iter().any(|(j, _)| *j == k) {
                let t = self.band_target(w, h)?;
                self.bands.push((k, t));
            }
        }
        let (jobs, fonts) = layers.take_jobs();
        if self.raster.is_none() {
            let r = match Raster::new(&self.gl, &mut self.mem, w, h, self.fetch, self.row_length) {
                Err(e) if self.fetch => {
                    eprintln!("phone-paint: gpu: framebuffer fetch: {e}; copying the pixels under instead");
                    self.fetch = false;
                    Raster::new(&self.gl, &mut self.mem, w, h, false, self.row_length)
                }
                r => r,
            };
            self.raster = Some(r?);
        }
        let r = self.raster.as_mut().expect("raster");
        r.inexact.retain(|(o, _)| !matches!(o, Onto::Band(k) if !self.bands.iter().any(|(j, _)| j == k)));
        let (page, top, bands) = (self.page, self.top, &self.bands);
        let target = |o: Onto| match o {
            Onto::Page => Some(page),
            Onto::Top => Some(top),
            Onto::Band(k) => bands.iter().find(|(j, _)| *j == k).map(|(_, t)| *t),
        };
        let res = self.raster.as_mut().expect("raster").run(&self.gl, &mut self.mem, &jobs, fonts, &target);
        self.gl.bind_buffer(glow::ARRAY_BUFFER, Some(self.quad));
        self.gl.vertex_attrib_pointer_f32(0, 2, glow::FLOAT, false, 8, 0);
        res
    }

    /// L2's painter (made by the first rastered compose).
    pub fn raster(&mut self) -> Option<&mut Raster> {
        self.raster.as_mut()
    }

    /// L2 without framebuffer fetch (copies of the pixels under instead),
    /// from the next rastered compose on (tests).
    #[cfg(test)]
    pub fn copy_under(&mut self) {
        if let Some(r) = self.raster.take() {
            // SAFETY: GL calls on the current context.
            unsafe { r.delete(&self.gl, &mut self.mem) };
        }
        self.fetch = false;
    }

    /// A layer's texture read back (RGBA rows from the top): the page, the
    /// top layer, or a band of the body.
    pub fn read_layer(&self, o: Onto) -> Option<Vec<u8>> {
        let t = match o {
            Onto::Page => self.page,
            Onto::Top => self.top,
            Onto::Band(k) => self.bands.iter().find(|(j, _)| *j == k)?.1,
        };
        let mut out = vec![0u8; (t.tex.w * t.tex.h * 4) as usize];
        // SAFETY: GL calls on the current context; out holds the rows.
        unsafe {
            self.gl.bind_framebuffer(glow::FRAMEBUFFER, Some(t.fb));
            self.gl.read_pixels(0, 0, t.tex.w as i32, t.tex.h as i32, glow::RGBA, glow::UNSIGNED_BYTE, glow::PixelPackData::Slice(Some(&mut out)));
        }
        Some(out)
    }

    /// A step of the transition plan at eased progress p, from picture old
    /// to picture new: into the step picture (made when first needed) now
    /// where there is no panel, else when wanted (`step_due`).
    pub fn transition(&mut self, plan: &Plan, p: f32, old: Pic, new: Pic) -> Result<(), String> {
        self.step_due = Some((*plan, p, old, new));
        if self.panel.is_none() {
            return self.draw_step();
        }
        Ok(())
    }

    /// The step due drawn into the step picture, made when first needed.
    fn draw_step(&mut self) -> Result<(), String> {
        let Some((plan, p, old, new)) = self.step_due.take() else { return Ok(()) };
        let (w, h) = self.size;
        // SAFETY: GL calls on the current context.
        unsafe {
            let step = match self.step {
                Some(t) => t,
                None => *self.step.insert(self.mem.target(&self.gl, w, h)?),
            };
            self.bind(Some(step.fb), w, h);
            self.draw_transition(&plan, p, old, new, (0, 0), false, (0, 0), false);
        }
        Ok(())
    }

    /// Picture `which` is to be drawn over: the step due, if drawn from
    /// it, is drawn into the step picture first.
    fn before_drawing_over(&mut self, which: Pic) -> Result<(), String> {
        if self.step_due.is_some_and(|(_, _, old, new)| self.pic(old).fb == self.pic(which).fb || self.pic(new).fb == self.pic(which).fb) {
            return self.draw_step();
        }
        Ok(())
    }

    /// A transition's step into what is bound: a picture of the screen's
    /// size (size zero), or a panel of `size` as the present pass maps the
    /// screen onto it.
    #[allow(clippy::too_many_arguments)]
    unsafe fn draw_transition(&self, plan: &Plan, p: f32, old: Pic, new: Pic, size: (u32, u32), turned: bool, origin: (usize, usize), up: bool) {
        let (w, h) = self.size;
        let (o, n) = (self.pic(old).tex, self.pic(new).tex);
        {
            let prog = match *plan {
                Plan::Slide { kind, top, bottom } | Plan::Parallax { kind, top, bottom } => {
                    // Onto the page under a drag p is gesture::back_step's x:
                    // below zero it is dragged from the right edge, mirrored.
                    let (ux, ox) = motion::offsets(kind, p.abs(), motion::span(kind, w as usize, top, bottom));
                    let (ux, ox) = if p < 0.0 { (-ux, -ox) } else { (ux, ox) };
                    let pop = kind.old_over();
                    let k = if pop && p.abs() >= 1.0 { 256.0 } else { 184.0 };
                    let flag = |b: bool| if b { 1.0 } else { 0.0 };
                    let wall = matches!(plan, Plan::Parallax { .. }) && self.behind_key.is_some() && p >= 0.0 && !(pop && p >= 1.0) && !kind.vertical();
                    let prog = if wall { self.parallax_prog } else { self.slide };
                    self.gl.use_program(Some(prog));
                    self.uniform4(prog, "geo", [top as f32, bottom as f32, ux as f32, ox as f32]);
                    if wall {
                        self.uniform2(prog, "opts", flag(pop), motion::wall_offset(ux) as f32);
                    } else {
                        self.uniform4(prog, "opts", [flag(pop), k, flag(kind.vertical()), flag(new == Pic::Under)]);
                    }
                    prog
                }
                Plan::Panel { kind, pn, clip, top, k, .. } => {
                    let prog = self.panel_prog;
                    self.gl.use_program(Some(prog));
                    let x = |v: usize| v.min(w as usize) as f32;
                    self.uniform4(prog, "pn", [x(pn.x0), pn.y0 as f32, x(pn.x1), pn.y1 as f32]);
                    let sink = if kind == Kind::Sink { 1.0 } else { 0.0 };
                    self.uniform4(prog, "opts", [sink, k as f32, plan.drop(p) as f32, clip.min(h as usize) as f32]);
                    let blur = kind == Kind::Rise && self.behind_key.is_some();
                    self.uniform2(prog, "scrim", top as f32, if blur { 1.0 } else { 0.0 });
                    prog
                }
                Plan::Grow { kind, top, bottom, .. } => {
                    let prog = self.grow;
                    self.gl.use_program(Some(prog));
                    let pop = kind == Kind::Pop;
                    let c = plan.card(w as usize, p);
                    let k = if c.is_none() { 256.0 } else { 184.0 };
                    let (card, at) = c.map_or(([0.0; 4], [0.0; 3]), |c| ([c.at.x0 as f32, c.at.y0 as f32, c.at.x1 as f32, c.at.y1 as f32], [c.dx as f32, c.dy as f32, c.r as f32]));
                    self.uniform4(prog, "rows", [top as f32, bottom as f32, if pop { 1.0 } else { 0.0 }, k]);
                    self.uniform4(prog, "card", card);
                    self.gl.uniform_3_f32(self.gl.get_uniform_location(prog, "at").as_ref(), at[0], at[1], at[2]);
                    prog
                }
                Plan::Fade { top, bottom } => {
                    let prog = self.fade_prog;
                    self.gl.use_program(Some(prog));
                    self.gl.uniform_3_f32(self.gl.get_uniform_location(prog, "fade").as_ref(), top as f32, bottom as f32, motion::fade_k(p) as f32);
                    prog
                }
                Plan::Zoom { kind, top, bottom, .. } => {
                    let prog = self.zoom_prog;
                    self.gl.use_program(Some(prog));
                    let c = plan.card(w as usize, p);
                    let k = if c.is_none() { 256.0 } else { 184.0 };
                    let (card, r) = c.map_or(([0.0; 4], 0.0), |c| ([c.at.x0 as f32, c.at.y0 as f32, c.at.x1 as f32, c.at.y1 as f32], c.r as f32));
                    self.uniform4(prog, "rows", [top as f32, bottom as f32, r, 0.0]);
                    self.uniform4(prog, "card", card);
                    self.uniform4(prog, "opts", [if kind == Kind::Pop { 1.0 } else { 0.0 }, k, motion::zoom_k(kind, p) as f32, 0.0]);
                    prog
                }
                Plan::Flip { kind, top, bottom } => {
                    let prog = self.flip_prog;
                    self.gl.use_program(Some(prog));
                    let a = motion::flip_angle(kind, p);
                    self.uniform4(prog, "flip", [top as f32, bottom as f32, a, motion::FLIP_DISTANCE * w as f32]);
                    self.gl.uniform_1_f32(self.gl.get_uniform_location(prog, "shade").as_ref(), motion::flip_k(a) as f32);
                    prog
                }
            };
            self.uniform2(prog, "size", w as f32, h as f32);
            self.uniform4(prog, "panel", [size.0 as f32, size.1 as f32, if turned { 1.0 } else { 0.0 }, if up { 1.0 } else { 0.0 }]);
            self.uniform2(prog, "origin", origin.0 as f32, origin.1 as f32);
            let back = self.behind.filter(|_| self.behind_key.is_some()).unwrap_or(self.empty);
            self.draw(prog, &[("old", o), ("new", n), ("back", back)]);
        }
    }

    /// What paints behind a transition's pictures (main.rs's behind_for),
    /// a picture the screen's size, put for the steps of a page sliding
    /// over the standby screen with parallax (PARALLAX) and of a panel
    /// rising over the page blurred (PANEL) until another is; none (draw
    /// gives none, or a picture not the screen's size): their steps as
    /// without it. Not drawn again while key is the one put (none: drawn
    /// each time). A step due drawn from what it replaces is drawn first.
    pub fn put_behind(&mut self, key: Option<u64>, draw: impl FnOnce() -> Option<Pixmap>) -> Result<(), String> {
        if key.is_some() && self.behind_key == Some(key) {
            return Ok(());
        }
        let pic = draw().filter(|pm| (pm.width(), pm.height()) == self.size);
        if self.step_due.is_some_and(|(plan, ..)| matches!(plan, Plan::Parallax { .. } | Plan::Panel { kind: Kind::Rise, .. })) {
            self.draw_step()?;
        }
        self.behind_key = None;
        let Some(pm) = pic else { return Ok(()) };
        let (w, h) = self.size;
        // SAFETY: GL calls on the current context.
        unsafe {
            let t = match self.behind {
                Some(t) => t,
                None => *self.behind.insert(self.mem.texture(&self.gl, w, h, glow::RGBA)?),
            };
            self.upload(t, &pm, IRect::new(0, 0, w as i32, h as i32), (0, 0));
        }
        self.behind_key = Some(key);
        Ok(())
    }

    fn pic(&self, which: Pic) -> Target {
        match which {
            Pic::Screen(i) => self.screens[i],
            Pic::Step => self.step.unwrap_or(self.screens[self.front]),
            Pic::Kept => self.kept.unwrap_or(self.screens[self.front]),
            Pic::Zoom => self.zoom.as_ref().map_or(self.screens[self.front], |z| z.0),
            Pic::Under => self.under.unwrap_or(self.screens[self.front]),
        }
    }

    /// Copies a picture into the one a transition runs from (Pic::Kept,
    /// made when first needed): the screen pictures are composed into in
    /// turn, and the step drawn into, while it runs. Another picture than
    /// the step kept starts a transition, whose first step comes before
    /// its own step is kept (main.rs): the step due is not wanted then.
    pub fn keep(&mut self, which: Pic) -> Result<(), String> {
        if which == Pic::Step {
            self.draw_step()?;
        } else {
            self.step_due = None;
        }
        let (w, h) = self.size;
        // SAFETY: GL calls on the current context.
        unsafe {
            let kept = match self.kept {
                Some(t) => t,
                None => *self.kept.insert(self.mem.target(&self.gl, w, h)?),
            };
            let src = self.pic(which);
            if src.fb == kept.fb {
                return Ok(());
            }
            self.gl.bind_framebuffer(glow::FRAMEBUFFER, Some(src.fb));
            self.gl.active_texture(glow::TEXTURE0);
            self.gl.bind_texture(glow::TEXTURE_2D, Some(kept.tex.id));
            self.gl.copy_tex_sub_image_2d(glow::TEXTURE_2D, 0, 0, 0, 0, 0, w as i32, h as i32);
        }
        Ok(())
    }

    /// The picture the panel is to show of the screen composed last: the
    /// magnifier's while it is on.
    pub fn shown(&self) -> Pic {
        if self.zoom.is_some() {
            Pic::Zoom
        } else {
            Pic::Screen(self.front)
        }
    }

    /// The colour filters of a frame's look, from the next frame shown on.
    pub fn set_look(&mut self, look: Look) {
        let filters = |l: &Look| (l.invert, l.correct);
        if filters(&look) != filters(&self.look) {
            (self.restyled, self.pending) = (true, None);
        }
        self.look = look;
    }

    /// The magnifier's picture of the frame (main.rs: the frame drawn
    /// again zoomed and cut around the focus, by the CPU as on the CPU
    /// path), shown in place of the composed screen: only what differs
    /// from the picture before is uploaded.
    pub fn put_zoomed(&mut self, pm: &Pixmap) -> Result<(), String> {
        let (w, h) = self.size;
        if (pm.width(), pm.height()) != (w, h) {
            return Err(format!("a magnified picture of {}x{} for screens of {w}x{h}", pm.width(), pm.height()));
        }
        // SAFETY: GL calls on the current context; uploads inside pm.
        unsafe {
            let (t, r) = match self.zoom.take() {
                Some((t, last)) => (t, kms::damage(last.data(), pm.data(), w as usize, h as usize)),
                None => (self.mem.target(&self.gl, w, h)?, Some(kms::Rect { x0: 0, y0: 0, x1: w as usize, y1: h as usize })),
            };
            if let Some(r) = r {
                let r = IRect::new(r.x0 as i32, r.y0 as i32, r.x1 as i32, r.y1 as i32);
                self.uploaded += self.upload(t.tex, pm, r, (0, 0));
                self.restyled = true;
                self.pending = both(&self.pending, &Some(vec![r]));
            }
            self.zoom = Some((t, pm.clone()));
        }
        Ok(())
    }

    /// The page under a page a finger drags back (drag.rs: the frame drawn
    /// by the CPU with the page Back shows), uploaded whole into its own
    /// picture, made when first needed and kept with the transition's.
    /// A drag's steps are transition steps from the composed screen onto
    /// it: `transition(&Plan::Slide { kind: Pop, .. }, x, Pic::Screen(front), Pic::Under)`.
    pub fn put_under(&mut self, pm: &Pixmap) -> Result<(), String> {
        let (w, h) = self.size;
        if (pm.width(), pm.height()) != (w, h) {
            return Err(format!("a page under of {}x{} for screens of {w}x{h}", pm.width(), pm.height()));
        }
        self.before_drawing_over(Pic::Under)?;
        // SAFETY: GL calls on the current context; the upload is inside pm.
        unsafe {
            let t = match self.under {
                Some(t) => t,
                None => *self.under.insert(self.mem.target(&self.gl, w, h)?),
            };
            self.uploaded += self.upload(t.tex, pm, IRect::new(0, 0, w as i32, h as i32), (0, 0));
        }
        Ok(())
    }

    /// The magnifier is off: the composed screen is shown again.
    pub fn drop_zoom(&mut self) {
        if let Some((t, _)) = self.zoom.take() {
            // SAFETY: GL calls on the current context.
            unsafe {
                self.mem.delete_target(&self.gl, t);
            }
            (self.restyled, self.pending) = (true, None);
        }
    }

    /// Whether the look changed since the panel was last given a frame:
    /// the frame is to be shown again even if the screen did not change.
    pub fn restyled(&self) -> bool {
        self.restyled
    }

    /// Puts a screen picture on the panel, with the pointer over it: drawn
    /// into the panel's next buffer where that lags it (whole where its
    /// age is not known), which a page flip shows (the buffer shown before
    /// the last flip goes back to the surface; of buffers of our own, the
    /// one before a flip already completed is free at once, and the one
    /// drawn last of those free is drawn). A transition's step due
    /// is drawn straight into that buffer, where neither the pointer nor
    /// a colour filter is to go over it; another picture shown ends the
    /// transition, whose step is kept only while it runs (main.rs), so the
    /// step due is not wanted any more. The hand-over (kms::HandOver) is
    /// from the wait for the GPU's work on the frame before, which the
    /// swap would wait for (buffers of our own are not swapped: flushed).
    /// Buffers of our own let go of while the panel was off (`release`)
    /// are made again first. Where buffers of our own fail, a GBM surface
    /// takes over and the frame goes through it (on a panel of no device,
    /// textures picked as a surface's); they are let go of once it shows.
    pub fn show(&mut self, d: &mut kms::Display, which: Pic, arrow: Option<Arrow>) -> Result<(), String> {
        self.fail.frame()?;
        let e = match self.put(d, which, arrow) {
            Err(Unshown::Own(e)) => e,
            res => return res.map_err(String::from),
        };
        eprintln!("phone-paint: gpu: buffers of our own: {e}; through a GBM surface from now on");
        let old = self.use_surface()?;
        self.surface_why = e;
        let res = self.put(d, which, arrow).map_err(String::from);
        self.let_go(Some(d), old);
        res
    }

    /// `show` through the panel's buffers as they are.
    fn put(&mut self, d: &mut kms::Display, which: Pic, arrow: Option<Arrow>) -> Result<(), Unshown> {
        self.own().map_err(Unshown::Own)?;
        let Some(panel) = self.panel.as_mut() else { return Ok(()) };
        if let Bufs::Pool { shown, queued, .. } | Bufs::Sim { shown, queued, pool: true, .. } = &mut panel.bufs {
            if queued.is_some() {
                d.poll();
                if !d.awaits_flip() {
                    (*shown, *queued) = flipped(*shown, *queued);
                }
            }
        }
        let (size, turned, origin) = (panel.size, panel.turned, panel.origin);
        let (back, age, finish) = match &panel.bufs {
            Bufs::Gbm { surface, split, .. } => (None, if self.ages { self.egl.query_surface(self.dpy, *surface, BUFFER_AGE).map_or(0, |a| a.max(0) as u32) } else { 0 }, *split),
            Bufs::Pool { bufs, shown, queued, finish, .. } => {
                let ages: Vec<u32> = bufs.iter().map(|b| b.age).collect();
                let i = pool_back(&ages, *shown, *queued).ok_or_else(|| Unshown::Own("no buffer of our own is free".into()))?;
                (Some((i, bufs[i].fb)), ages[i], *finish)
            }
            Bufs::Sim { bufs, shown, queued, pool } => {
                let ages: Vec<u32> = bufs.iter().map(|b| b.1).collect();
                let pick: Pick = if *pool { pool_back } else { sim_back };
                let i = pick(&ages, *shown, *queued).ok_or("no texture of the panel is free")?;
                (Some((i, bufs[i].0.fb)), ages[i], false)
            }
        };
        let (w, h) = self.size;
        let straight = self.step_due.filter(|_| which == Pic::Step && arrow.is_none() && !self.look.invert && self.look.correct.is_none());
        if which != Pic::Step {
            self.step_due = None;
        } else if straight.is_none() {
            self.draw_step()?;
        }
        let src = self.pic(which);
        let at = arrow.as_ref().map(|a| IRect::new(a.at.0, a.at.1, a.at.0 + a.pm.width() as i32, a.at.1 + a.pm.height() as i32).intersect(&IRect::new(0, 0, w as i32, h as i32)));
        let changed = self.changed(which, at);
        self.history.push(changed);
        let up = back.is_none();
        let clip = panel_clip(&self.history.since(age), self.size, size, turned, origin, up);
        self.drew.presents += 1;
        self.drew.presented += share(&clip, (size.0 * size.1) as usize);
        // SAFETY: GL calls on the current context.
        unsafe {
            self.bind(back.map(|b| b.1), size.0, size.1);
            match straight {
                // A step is drawn whole (`changed`), so clip is the panel.
                Some((plan, p, old, new)) => {
                    self.draw_transition(&plan, p, old, new, size, turned, origin, up);
                    self.drew.straight += 1;
                }
                None => self.draw_present(src, arrow, size, turned, origin, up, Some(&clip))?,
            }
        }
        // The frame goes to the GPU before the wait for the one before, as
        // the swap's own wait has it, so the GPU never idles through it.
        if self.fence.is_some() {
            // SAFETY: a GL call on the current context.
            unsafe { self.gl.flush() };
        }
        let from = Instant::now();
        self.wait_fence();
        // The display is another driver, which may not wait for the GPU's
        // fence on a buffer it imported: the frame is finished before it
        // is flipped to.
        if finish {
            // SAFETY: a GL call on the current context.
            unsafe { self.gl.finish() };
        }
        let gpu = from.elapsed();
        let t = Instant::now();
        let back_i = back.map_or(0, |b| b.0);
        match &mut self.panel.as_mut().expect("panel").bufs {
            Bufs::Gbm { surface, .. } => self.egl.swap_buffers(self.dpy, *surface).map_err(es)?,
            Bufs::Pool { bufs, .. } => {
                // SAFETY: a GL call on the current context.
                unsafe { self.gl.flush() };
                let mut ages: Vec<u32> = bufs.iter().map(|b| b.age).collect();
                swap_ages(&mut ages, back_i);
                for (b, a) in bufs.iter_mut().zip(ages) {
                    b.age = a;
                }
            }
            Bufs::Sim { bufs, .. } => {
                // SAFETY: a GL call on the current context.
                unsafe { self.gl.flush() };
                let mut ages: Vec<u32> = bufs.iter().map(|b| b.1).collect();
                swap_ages(&mut ages, back_i);
                for (b, a) in bufs.iter_mut().zip(ages) {
                    b.1 = a;
                }
            }
        }
        let swap = t.elapsed();
        self.make_fence();
        self.restyled = false;
        let t = Instant::now();
        let hand = |buffer: Duration| kms::HandOver { gpu, swap, buffer, ..kms::HandOver::new(from) };
        match &mut self.panel.as_mut().expect("panel").bufs {
            Bufs::Gbm { gbm, fbs, split, shown, queued, .. } => {
                let bo = gbm.lock_front().ok_or("gbm_surface_lock_front_buffer failed")?;
                let fb = framebuffer(gbm, fbs, *split, d, bo).inspect_err(|_| gbm.release(bo))?;
                self.mem.buffer(bo.ptr as usize, bo.pitch as usize * bo.size.1 as usize);
                let first = shown.is_none() && queued.is_none();
                let flipping = d.scan_out(fb, first, hand(t.elapsed())).inspect_err(|_| gbm.release(bo))?;
                let off;
                (*shown, *queued, off) = advance(*shown, *queued, bo, flipping);
                for b in off {
                    gbm.release(b);
                }
            }
            Bufs::Pool { gbm, bufs, fbs, split, shown, queued, .. } => {
                self.own_fail.frame().map_err(Unshown::Own)?;
                let fb = framebuffer(gbm, fbs, *split, d, bufs[back_i].bo).map_err(Unshown::Own)?;
                let first = shown.is_none() && queued.is_none();
                let flipping = d.scan_out(fb, first, hand(t.elapsed())).map_err(Unshown::Own)?;
                (*shown, *queued, _) = advance(*shown, *queued, back_i, flipping);
            }
            Bufs::Sim { shown, queued, pool, .. } => {
                if *pool {
                    self.own_fail.frame().map_err(Unshown::Own)?;
                }
                let fb = drm::control::from_u32(back_i as u32 + 1).ok_or("no framebuffer")?;
                let first = shown.is_none() && queued.is_none();
                let flipping = d.scan_out(fb, first, hand(t.elapsed()))?;
                (*shown, *queued, _) = advance(*shown, *queued, back_i, flipping);
            }
        }
        Ok(())
    }

    /// What changed on the screen picture `which` since the panel was last
    /// given a frame (None: anywhere): what was composed, magnified or
    /// recoloured since, where the pointer was and is (at); anywhere for
    /// another kind of picture than the last, and for a transition's steps.
    fn changed(&mut self, which: Pic, at: Option<IRect>) -> Dirt {
        let kind = match which {
            Pic::Screen(_) => 0,
            Pic::Zoom => 1,
            Pic::Step => 2,
            Pic::Kept => 3,
            Pic::Under => 4,
        };
        let same = self.given.replace(kind) == Some(kind) && kind < 2;
        let pending = self.pending.replace(Vec::new());
        let pointer = self.pointer.into_iter().chain(at).collect();
        self.pointer = at;
        if same {
            both(&pending, &Some(pointer))
        } else {
            None
        }
    }

    /// Waits for the GPU to finish the frame given before (its fence, made
    /// after its swap), as the swap would: this wait is then told apart
    /// from the swap's (kms::HandOver's gpu).
    fn wait_fence(&mut self) {
        if let Some(s) = self.fence.take() {
            // SAFETY: a sync of this display, made after a flush, waited
            // for and destroyed once.
            unsafe {
                let _ = self.egl.client_wait_sync(self.dpy, s, 0, egl::FOREVER);
                let _ = self.egl.destroy_sync(self.dpy, s);
            }
        }
    }

    /// The fence after the frame just swapped (EGL_KHR_fence_sync), where
    /// the display has fences.
    fn make_fence(&mut self) {
        if !self.fences {
            return;
        }
        // SAFETY: a fence on this display's current context.
        match unsafe { self.egl.create_sync(self.dpy, egl::SYNC_FENCE as egl::Enum, &[egl::ATTRIB_NONE]) } {
            Ok(s) => self.fence = Some(s),
            Err(e) => {
                eprintln!("phone-paint: gpu: fence: {e}; the swap waits for the GPU unseen");
                self.fences = false;
            }
        }
    }

    /// Gives the panel back to the dumb buffers (the CPU path) and lets go
    /// of everything.
    pub fn close(mut self, d: &mut kms::Display) {
        d.back_to_dumb();
        if let Some(Panel { bufs: Bufs::Gbm { fbs, .. } | Bufs::Pool { fbs, .. }, .. }) = self.panel.as_mut() {
            for (_, fb) in fbs.drain(..) {
                d.remove_fb(fb);
            }
        }
        self.drop_zoom();
    }

    /// The present pass into what is bound: the screen picture src onto a
    /// panel of `size`, inside clip only (`draw_in`).
    #[allow(clippy::too_many_arguments)]
    unsafe fn draw_present(&mut self, src: Target, arrow: Option<Arrow>, size: (u32, u32), turned: bool, origin: (usize, usize), up: bool, clip: Option<&[IRect]>) -> Result<(), String> {
        let (w, h) = self.size;
        let mut rect = [0.0; 4];
        let mut at = [0.0, 0.0, 1.0, 1.0];
        let mut arrow_tex = self.empty;
        if let Some(a) = arrow {
            let t = match self.arrow.filter(|t| (t.w, t.h) == (a.pm.width(), a.pm.height())) {
                Some(t) => t,
                None => {
                    if let Some(t) = self.arrow.take() {
                        self.mem.delete(&self.gl, t);
                    }
                    self.mem.texture(&self.gl, a.pm.width(), a.pm.height(), glow::RGBA)?
                }
            };
            self.arrow = Some(t);
            self.upload(t, a.pm, IRect::new(0, 0, t.w as i32, t.h as i32), (0, 0));
            let r = IRect::new(a.at.0, a.at.1, a.at.0 + t.w as i32, a.at.1 + t.h as i32).intersect(&IRect::new(0, 0, w as i32, h as i32));
            rect = [r.x0, r.y0, r.x1, r.y1].map(|v| v as f32);
            at = [a.at.0 as f32, a.at.1 as f32, t.w as f32, t.h as f32];
            arrow_tex = t;
        }
        let p = self.present;
        self.gl.use_program(Some(p));
        self.uniform2(p, "size", w as f32, h as f32);
        self.uniform4(p, "panel", [size.0 as f32, size.1 as f32, if turned { 1.0 } else { 0.0 }, if up { 1.0 } else { 0.0 }]);
        self.uniform2(p, "origin", origin.0 as f32, origin.1 as f32);
        self.uniform4(p, "rect", rect);
        self.uniform4(p, "at", at);
        let flag = |on: bool| if on { 1.0 } else { 0.0 };
        self.uniform2(p, "look", flag(self.look.correct.is_some()), flag(self.look.invert));
        if let Some(cvd) = self.look.correct {
            // GLSL takes a matrix by columns; f32 as look.rs's Filter.
            let m = look::correction(cvd);
            let cols: Vec<f32> = (0..9).map(|k| m[k % 3][k / 3] as f32).collect();
            self.gl.uniform_matrix_3_f32_slice(self.gl.get_uniform_location(p, "fix").as_ref(), false, &cols);
        }
        self.draw_in(p, &[("frame", src.tex), ("arrow", arrow_tex)], clip, IRect::new(0, 0, size.0 as i32, size.1 as i32));
        Ok(())
    }

    /// A screen picture read back: RGBA rows from the top.
    pub fn read(&self, which: Pic) -> Vec<u8> {
        let (w, h) = self.size;
        let mut out = vec![0u8; (w * h * 4) as usize];
        // SAFETY: GL calls on the current context; out holds the rows.
        unsafe {
            self.gl.bind_framebuffer(glow::FRAMEBUFFER, Some(self.pic(which).fb));
            self.gl.read_pixels(0, 0, w as i32, h as i32, glow::RGBA, glow::UNSIGNED_BYTE, glow::PixelPackData::Slice(Some(&mut out)));
        }
        out
    }

    /// Waits for the GPU to finish what it was given (timing).
    pub fn finish(&self) {
        // SAFETY: a GL call on the current context.
        unsafe { self.gl.finish() }
    }

    /// Puts a picture (the screens' size) into screen picture i, to run a
    /// transition from (tests).
    #[cfg(test)]
    fn put_screen(&mut self, i: usize, pm: &Pixmap) {
        self.before_drawing_over(Pic::Screen(i)).expect("the step due drawn before");
        let r = IRect::new(0, 0, pm.width() as i32, pm.height() as i32);
        // SAFETY: GL calls on the current context.
        unsafe {
            self.upload(self.screens[i].tex, pm, r, (0, 0));
        }
    }

    /// The present pass into a picture of the panel's size instead of the
    /// panel, read back (tests).
    #[cfg(test)]
    pub fn present_into(&mut self, which: Pic, arrow: Option<Arrow>, size: (u32, u32), turned: bool, origin: (usize, usize), up: bool) -> Vec<u8> {
        let mut out = vec![0u8; (size.0 * size.1 * 4) as usize];
        // SAFETY: GL calls on the current context; out holds the rows.
        unsafe {
            let t = target(&self.gl, size.0, size.1).unwrap();
            self.bind(Some(t.fb), size.0, size.1);
            self.draw_present(self.pic(which), arrow, size, turned, origin, up, None).unwrap();
            self.gl.read_pixels(0, 0, size.0 as i32, size.1 as i32, glow::RGBA, glow::UNSIGNED_BYTE, glow::PixelPackData::Slice(Some(&mut out)));
            self.gl.delete_framebuffer(t.fb);
            self.gl.delete_texture(t.tex.id);
        }
        out
    }

    /// A transition's step drawn as onto a panel into a picture of the
    /// panel's size instead, read back (tests).
    #[cfg(test)]
    #[allow(clippy::too_many_arguments)]
    pub fn transition_into(&mut self, plan: &Plan, p: f32, old: Pic, new: Pic, size: (u32, u32), turned: bool, origin: (usize, usize), up: bool) -> Vec<u8> {
        let mut out = vec![0u8; (size.0 * size.1 * 4) as usize];
        // SAFETY: GL calls on the current context; out holds the rows.
        unsafe {
            let t = target(&self.gl, size.0, size.1).unwrap();
            self.bind(Some(t.fb), size.0, size.1);
            self.draw_transition(plan, p, old, new, size, turned, origin, up);
            self.gl.read_pixels(0, 0, size.0 as i32, size.1 as i32, glow::RGBA, glow::UNSIGNED_BYTE, glow::PixelPackData::Slice(Some(&mut out)));
            self.gl.delete_framebuffer(t.fb);
            self.gl.delete_texture(t.tex.id);
        }
        out
    }

    /// Uploads rectangle r of pm (clipped to it) into t, where (r - at)
    /// lands; returns the pixels uploaded.
    unsafe fn upload(&self, t: Tex, pm: &Pixmap, r: IRect, at: (i32, i32)) -> usize {
        upload(&self.gl, self.row_length, t, pm, r, at)
    }

    /// Whether videos' frames that come as dmabufs are imported
    /// (EGL_EXT_image_dma_buf_import and GL_OES_EGL_image, unless
    /// PHONE_PAINT_GPU_DMABUF=0): the renderer then declares "dmabuf".
    pub fn imports(&self) -> bool {
        self.import.is_some()
    }

    /// The videos whose frames it holds.
    #[cfg(test)]
    pub fn films(&self) -> usize {
        self.videos.len()
    }

    /// The web pages' buffers it holds imported.
    #[cfg(test)]
    pub fn imported(&self) -> usize {
        self.videos.iter().map(|(_, _, f)| if let Film::Web { bufs, .. } = f { bufs.len() } else { 0 }).sum()
    }

    /// The frames of a video of src pixels from surface id: a web page's
    /// buffer buf (0: none) or its slots' dmabufs imported where they came
    /// and can be, else (said once a surface) a texture they are uploaded
    /// into.
    unsafe fn new_film(&mut self, id: &str, src: (u32, u32), info: Option<crate::surfaces::Info>, buf: u32) -> Result<Film, String> {
        let gen = info.map_or(0, |i| i.gen);
        if let Some(f) = self.import.filter(|_| buf != 0) {
            match self.import_buffer(f, id, buf, src) {
                Ok(m) => return Ok(Film::Web { bufs: vec![m], shown: 0, gen }),
                Err(e) => {
                    eprintln!("phone-paint: gpu: web page {id}: buffer {buf}: dmabuf import: {e}; uploading its frames");
                    self.unimported.push(gen);
                }
            }
        }
        if let Some(f) = self.import.filter(|_| info.is_some_and(|i| i.dmabufs) && !self.unimported.contains(&gen)) {
            match crate::surfaces::with_dmabufs(id, |fds, size, stride| if size == src { self.import_slots(f, fds, size, stride) } else { Err(format!("its frames are {}x{}", size.0, size.1)) }) {
                Some(Ok(slots)) => return Ok(Film::In { slots, shown: 0, gen }),
                Some(Err(e)) => {
                    eprintln!("phone-paint: gpu: video {id}: dmabuf import: {e}; uploading its frames");
                    self.unimported.push(gen);
                }
                None => {}
            }
        }
        let format = if info.is_some_and(|i| i.bpp == 4) { glow::RGBA } else { glow::RGB };
        Ok(Film::Up { tex: self.mem.texture(&self.gl, src.0, src.1, format)?, format, gen })
    }

    /// EGLImages of a video's slots' dmabufs (XB24, linear, rows of stride
    /// bytes from offset 0) and textures of them (f:
    /// glEGLImageTargetTexture2DOES), uncounted: the memory is the
    /// dmabufs'.
    unsafe fn import_slots(&self, f: ImageTarget, fds: [std::os::fd::BorrowedFd; 2], (w, h): (u32, u32), stride: usize) -> Result<[(egl::Image, Tex); 2], String> {
        #[cfg(test)]
        if self.refuse_import {
            return Err("refused (a test)".into());
        }
        let mut made: Vec<(egl::Image, Tex)> = Vec::with_capacity(2);
        for fd in fds {
            match self.import_slot(f, fd, (w, h), stride) {
                Ok(m) => made.push(m),
                Err(e) => {
                    for (image, t) in made {
                        self.gl.delete_texture(t.id);
                        let _ = self.egl.destroy_image(self.dpy, image);
                    }
                    return Err(e);
                }
            }
        }
        made.try_into().map_err(|_| "two slots".to_string())
    }

    unsafe fn import_slot(&self, f: ImageTarget, fd: std::os::fd::BorrowedFd, size: (u32, u32), stride: usize) -> Result<(egl::Image, Tex), String> {
        self.import_plane(f, fd, &Plane { fourcc: crate::surfaces::XB24, size, offset: 0, stride, modifier: None })
    }

    /// A web page's buffer buf of surface id imported (XR24, its offset,
    /// stride and modifier), its frame being src pixels.
    unsafe fn import_buffer(&self, f: ImageTarget, id: &str, buf: u32, src: (u32, u32)) -> Result<Imported, String> {
        #[cfg(test)]
        if self.refuse_import {
            return Err("refused (a test)".into());
        }
        crate::surfaces::with_buffer(id, buf, |fd, b| {
            if (b.w, b.h) != src {
                return Err(format!("its frames are {}x{}", b.w, b.h));
            }
            if b.modifier != 0 && !self.modifiers {
                return Err(format!("modifier {:#x}, and the driver takes none", b.modifier));
            }
            let p = Plane { fourcc: crate::surfaces::XR24, size: src, offset: b.offset, stride: b.stride, modifier: self.modifiers.then_some(b.modifier) };
            let (image, tex) = self.import_plane(f, fd, &p)?;
            Ok(Imported { buf, gen: b.gen, image, tex })
        })
        .unwrap_or_else(|| Err("not handed over".into()))
    }

    /// An EGLImage of a dmabuf's frame and a texture of it (f:
    /// glEGLImageTargetTexture2DOES), uncounted: the memory is the dmabuf's.
    unsafe fn import_plane(&self, f: ImageTarget, fd: std::os::fd::BorrowedFd, p: &Plane) -> Result<(egl::Image, Tex), String> {
        use std::os::fd::AsRawFd;
        let (w, h) = p.size;
        let mut attrs = vec![
            egl::WIDTH as egl::Attrib,
            w as egl::Attrib,
            egl::HEIGHT as egl::Attrib,
            h as egl::Attrib,
            LINUX_DRM_FOURCC,
            p.fourcc as egl::Attrib,
            DMA_BUF_PLANE0_FD,
            fd.as_raw_fd() as egl::Attrib,
            DMA_BUF_PLANE0_OFFSET,
            p.offset as egl::Attrib,
            DMA_BUF_PLANE0_PITCH,
            p.stride as egl::Attrib,
        ];
        if let Some(m) = p.modifier {
            attrs.extend([DMA_BUF_PLANE0_MODIFIER_LO, (m & 0xffff_ffff) as egl::Attrib, DMA_BUF_PLANE0_MODIFIER_HI, (m >> 32) as egl::Attrib]);
        }
        attrs.push(egl::ATTRIB_NONE);
        let format = String::from_utf8_lossy(&p.fourcc.to_le_bytes()).into_owned();
        let image = self
            .egl
            .create_image(self.dpy, egl::Context::from_ptr(egl::NO_CONTEXT), LINUX_DMA_BUF, egl::ClientBuffer::from_ptr(std::ptr::null_mut()), &attrs)
            .map_err(|e| format!("an EGLImage of a {w}x{h} {format} dmabuf: {e}"))?;
        let gl = &self.gl;
        let id = gl.create_texture().inspect_err(|_| {
            let _ = self.egl.destroy_image(self.dpy, image);
        })?;
        gl.bind_texture(glow::TEXTURE_2D, Some(id));
        for (p, v) in [(glow::TEXTURE_WRAP_S, glow::CLAMP_TO_EDGE), (glow::TEXTURE_WRAP_T, glow::CLAMP_TO_EDGE), (glow::TEXTURE_MIN_FILTER, glow::LINEAR), (glow::TEXTURE_MAG_FILTER, glow::LINEAR)] {
            gl.tex_parameter_i32(glow::TEXTURE_2D, p, v as i32);
        }
        // Errors of calls before, which GL keeps until asked (one a kind).
        for _ in 0..8 {
            if gl.get_error() == glow::NO_ERROR {
                break;
            }
        }
        f(glow::TEXTURE_2D, image.as_ptr());
        match gl.get_error() {
            glow::NO_ERROR => Ok((image, Tex { id, w, h })),
            e => {
                gl.delete_texture(id);
                let _ = self.egl.destroy_image(self.dpy, image);
                Err(format!("a texture of its EGLImage: GL error {e:#x}"))
            }
        }
    }

    /// Takes the newest frame of surface id into its film, filtered as it
    /// is scaled (nearest where pixelated): uploaded from the shared memory
    /// or from buffer buf (a web page's handed over, 0: none), or,
    /// imported, the slot or buffer holding it shown (a buffer imported
    /// the first time it comes, those the Shell let go of dropped).
    /// Returns the pixels uploaded.
    unsafe fn film(&mut self, f: &mut Film, id: &str, buf: u32, pixelated: bool) -> usize {
        if let Film::In { shown, .. } = f {
            if let Some((slot, _)) = crate::surfaces::latest(id) {
                *shown = slot;
            }
        }
        if let Film::Web { bufs, shown, gen } = f {
            let showing = bufs[*shown].buf;
            let mut i = 0;
            while i < bufs.len() {
                let b = &bufs[i];
                if b.buf != showing && crate::surfaces::buffer_gen(id, b.buf) != Some(b.gen) {
                    let b = bufs.swap_remove(i);
                    self.gl.delete_texture(b.tex.id);
                    let _ = self.egl.destroy_image(self.dpy, b.image);
                } else {
                    i += 1;
                }
            }
            *shown = bufs.iter().position(|b| b.buf == showing).unwrap_or(0);
            let now = crate::surfaces::buffer_gen(id, buf);
            match bufs.iter().position(|b| b.buf == buf && Some(b.gen) == now) {
                Some(i) => *shown = i,
                None => match self.import.ok_or_else(|| "no import".to_string()).and_then(|imp| self.import_buffer(imp, id, buf, (bufs[0].tex.w, bufs[0].tex.h))) {
                    Ok(m) => {
                        bufs.push(m);
                        *shown = bufs.len() - 1;
                    }
                    Err(e) => {
                        eprintln!("phone-paint: gpu: web page {id}: buffer {buf}: dmabuf import: {e}; uploading its frames");
                        self.unimported.push(*gen);
                    }
                },
            }
        }
        let gl = &self.gl;
        let t = f.tex();
        gl.bind_texture(glow::TEXTURE_2D, Some(t.id));
        let filter = if pixelated { glow::NEAREST } else { glow::LINEAR } as i32;
        for p in [glow::TEXTURE_MIN_FILTER, glow::TEXTURE_MAG_FILTER] {
            gl.tex_parameter_i32(glow::TEXTURE_2D, p, filter);
        }
        let Film::Up { format, .. } = *f else { return 0 };
        let bpp = if format == glow::RGBA { 4 } else { 3 };
        gl.pixel_store_i32(glow::UNPACK_ALIGNMENT, 1);
        if buf != 0 {
            let got = crate::surfaces::buffer_rgb(id, buf).filter(|(w, h, _)| (*w, *h, bpp) == (t.w, t.h, 3));
            if let Some((w, h, px)) = &got {
                gl.tex_sub_image_2d(glow::TEXTURE_2D, 0, 0, 0, *w as i32, *h as i32, glow::RGB, glow::UNSIGNED_BYTE, glow::PixelUnpackData::Slice(Some(px)));
            }
            gl.pixel_store_i32(glow::UNPACK_ALIGNMENT, 4);
            return got.map_or(0, |_| (t.w * t.h) as usize);
        }
        let got = crate::surfaces::view(id, |r| {
            if (r.w, r.h, r.bpp) != (t.w, t.h, bpp) {
                return;
            }
            let row = r.w as usize * bpp;
            let put = |px: &[u8]| gl.tex_sub_image_2d(glow::TEXTURE_2D, 0, 0, 0, r.w as i32, r.h as i32, format, glow::UNSIGNED_BYTE, glow::PixelUnpackData::Slice(Some(px)));
            if r.stride == row {
                put(r.px);
            } else if self.row_length {
                gl.pixel_store_i32(glow::UNPACK_ROW_LENGTH, (r.stride / bpp) as i32);
                put(r.px);
                gl.pixel_store_i32(glow::UNPACK_ROW_LENGTH, 0);
            } else {
                put(&r.px.chunks(r.stride).flat_map(|l| &l[..row]).copied().collect::<Vec<u8>>());
            }
        });
        gl.pixel_store_i32(glow::UNPACK_ALIGNMENT, 4);
        got.map_or(0, |_| (t.w * t.h) as usize)
    }

    /// A video's frames let go of.
    unsafe fn drop_film(&mut self, f: Film) {
        match f {
            Film::Up { tex, format, .. } => self.mem.delete_of(&self.gl, tex, format),
            Film::In { slots, .. } => {
                for (image, t) in slots {
                    self.gl.delete_texture(t.id);
                    let _ = self.egl.destroy_image(self.dpy, image);
                }
            }
            Film::Web { bufs, .. } => {
                for b in bufs {
                    self.gl.delete_texture(b.tex.id);
                    let _ = self.egl.destroy_image(self.dpy, b.image);
                }
            }
        }
    }

    unsafe fn bind(&self, fb: Option<glow::Framebuffer>, w: u32, h: u32) {
        self.gl.bind_framebuffer(glow::FRAMEBUFFER, fb);
        self.gl.viewport(0, 0, w as i32, h as i32);
    }

    unsafe fn uniform2(&self, p: glow::Program, name: &str, a: f32, b: f32) {
        self.gl.uniform_2_f32(self.gl.get_uniform_location(p, name).as_ref(), a, b);
    }

    unsafe fn uniform4(&self, p: glow::Program, name: &str, v: [f32; 4]) {
        self.gl.uniform_4_f32(self.gl.get_uniform_location(p, name).as_ref(), v[0], v[1], v[2], v[3]);
    }

    /// The whole target covered once by program p, with textures on the
    /// samplers named.
    unsafe fn draw(&self, p: glow::Program, units: &[(&str, Tex)]) {
        self.draw_in(p, units, None, IRect::default());
    }

    /// As `draw`, inside the rectangles of clip (GL's window coordinates)
    /// only, unless clip is all of the target (bounds) or None.
    unsafe fn draw_in(&self, p: glow::Program, units: &[(&str, Tex)], clip: Option<&[IRect]>, bounds: IRect) {
        for (i, (name, t)) in units.iter().enumerate() {
            self.gl.active_texture(glow::TEXTURE0 + i as u32);
            self.gl.bind_texture(glow::TEXTURE_2D, Some(t.id));
            self.gl.uniform_1_i32(self.gl.get_uniform_location(p, name).as_ref(), i as i32);
        }
        if let Some(clip) = clip.filter(|c| *c != [bounds]) {
            self.gl.enable(glow::SCISSOR_TEST);
            for r in clip {
                self.gl.scissor(r.x0, r.y0, r.x1 - r.x0, r.y1 - r.y0);
                self.gl.draw_arrays(glow::TRIANGLE_STRIP, 0, 4);
            }
            self.gl.disable(glow::SCISSOR_TEST);
        } else {
            self.gl.draw_arrays(glow::TRIANGLE_STRIP, 0, 4);
        }
        self.gl.active_texture(glow::TEXTURE0);
    }
}

impl Drop for Gpu {
    fn drop(&mut self) {
        if let Some(s) = self.fence.take() {
            // SAFETY: a sync of this display, destroyed once.
            let _ = unsafe { self.egl.destroy_sync(self.dpy, s) };
        }
        if let Some(Panel { bufs: Bufs::Pool { gbm, bufs, .. }, .. }) = self.panel.as_mut() {
            for o in bufs.drain(..) {
                // SAFETY: GL calls on the context, still current; the
                // buffer is ours.
                unsafe { drop_own(&self.egl, self.dpy, &self.gl, gbm, &mut self.mem, o) };
            }
        }
        // A headless display outlives the Gpu: imported frames' EGLImages
        // (and the dmabufs they hold) would too.
        for (_, _, f) in std::mem::take(&mut self.videos) {
            // SAFETY: as above.
            unsafe { self.drop_film(f) };
        }
        let _ = self.egl.make_current(self.dpy, None, None, None);
        let _ = self.egl.destroy_context(self.dpy, self.ctx);
        // The EGL display refers to the GBM device: it goes first. A
        // headless display is shared by every Gpu of the process and is
        // left initialised.
        match self.panel.take() {
            Some(Panel { bufs: Bufs::Gbm { gbm, surface, shown, queued, .. }, .. }) => {
                for b in [shown, queued].into_iter().flatten() {
                    gbm.release(b);
                }
                let _ = self.egl.destroy_surface(self.dpy, surface);
                let _ = self.egl.terminate(self.dpy);
                drop(gbm);
            }
            Some(Panel { bufs: Bufs::Pool { gbm, .. }, .. }) => {
                let _ = self.egl.terminate(self.dpy);
                drop(gbm);
            }
            _ => {}
        }
    }
}

/// The buffers once `new` has gone to the screen (scan_out): the one on
/// the screen, the one a flip waits for, and those to give back to the
/// surface. A flip asked for before new's has happened by then (scan_out
/// waits for it), so its buffer is on the screen and the one before it is
/// free; set at once, new is on the screen and both are free.
fn advance<T>(shown: Option<T>, queued: Option<T>, new: T, flipping: bool) -> (Option<T>, Option<T>, Vec<T>) {
    match (flipping, queued) {
        (true, Some(q)) => (Some(q), Some(new), shown.into_iter().collect()),
        (true, None) => (shown, Some(new), Vec::new()),
        (false, q) => (Some(new), None, shown.into_iter().chain(q).collect()),
    }
}

/// Uploads rectangle r of pm (clipped to it) into t, where (r - at) lands;
/// row_length: the GL can read a rectangle out of longer rows. Returns the
/// pixels uploaded.
pub unsafe fn upload(gl: &glow::Context, row_length: bool, t: Tex, pm: &Pixmap, r: IRect, at: (i32, i32)) -> usize {
    let sw = pm.width() as usize;
    let r = r.intersect(&IRect::new(0, 0, pm.width() as i32, pm.height() as i32)).intersect(&IRect::new(at.0, at.1, at.0 + t.w as i32, at.1 + t.h as i32));
    if r.is_empty() {
        return 0;
    }
    let (x, y, w, h) = (r.x0 as usize, r.y0 as usize, (r.x1 - r.x0) as usize, (r.y1 - r.y0) as usize);
    let data = pm.data();
    gl.bind_texture(glow::TEXTURE_2D, Some(t.id));
    let put = |px: &[u8]| gl.tex_sub_image_2d(glow::TEXTURE_2D, 0, r.x0 - at.0, r.y0 - at.1, w as i32, h as i32, glow::RGBA, glow::UNSIGNED_BYTE, glow::PixelUnpackData::Slice(Some(px)));
    if w == sw || row_length {
        if w != sw {
            gl.pixel_store_i32(glow::UNPACK_ROW_LENGTH, sw as i32);
        }
        put(&data[(y * sw + x) * 4..((y + h - 1) * sw + x + w) * 4]);
        if w != sw {
            gl.pixel_store_i32(glow::UNPACK_ROW_LENGTH, 0);
        }
    } else {
        let mut rows = Vec::with_capacity(w * h * 4);
        for yy in y..y + h {
            rows.extend_from_slice(&data[(yy * sw + x) * 4..(yy * sw + x + w) * 4]);
        }
        put(&rows);
    }
    w * h
}

unsafe fn texture(gl: &glow::Context, w: u32, h: u32) -> Result<Tex, String> {
    texture_of(gl, w, h, glow::RGBA)
}

/// A texture of w x h in format (RGBA, LUMINANCE), nearest, left bound.
pub unsafe fn texture_of(gl: &glow::Context, w: u32, h: u32, format: u32) -> Result<Tex, String> {
    let id = gl.create_texture()?;
    gl.bind_texture(glow::TEXTURE_2D, Some(id));
    for p in [glow::TEXTURE_MIN_FILTER, glow::TEXTURE_MAG_FILTER] {
        gl.tex_parameter_i32(glow::TEXTURE_2D, p, glow::NEAREST as i32);
    }
    for p in [glow::TEXTURE_WRAP_S, glow::TEXTURE_WRAP_T] {
        gl.tex_parameter_i32(glow::TEXTURE_2D, p, glow::CLAMP_TO_EDGE as i32);
    }
    gl.tex_image_2d(glow::TEXTURE_2D, 0, format as i32, w.max(1) as i32, h.max(1) as i32, 0, format, glow::UNSIGNED_BYTE, glow::PixelUnpackData::Slice(None));
    Ok(Tex { id, w: w.max(1), h: h.max(1) })
}

unsafe fn target(gl: &glow::Context, w: u32, h: u32) -> Result<Target, String> {
    let tex = texture(gl, w, h)?;
    let fb = gl.create_framebuffer()?;
    gl.bind_framebuffer(glow::FRAMEBUFFER, Some(fb));
    gl.framebuffer_texture_2d(glow::FRAMEBUFFER, glow::COLOR_ATTACHMENT0, glow::TEXTURE_2D, Some(tex.id), 0);
    let status = gl.check_framebuffer_status(glow::FRAMEBUFFER);
    gl.bind_framebuffer(glow::FRAMEBUFFER, None);
    if status != glow::FRAMEBUFFER_COMPLETE {
        return Err(format!("a {w}x{h} RGBA framebuffer is incomplete ({status:#x})"));
    }
    Ok(Target { tex, fb })
}

unsafe fn program(gl: &glow::Context, fragment: &str) -> Result<glow::Program, String> {
    program_from(gl, VERTEX, &format!("{COMMON}{fragment}"), &["pos"])
}

/// A program of the two shaders, its attributes at locations 0, 1, ... in
/// the order named.
pub unsafe fn program_from(gl: &glow::Context, vertex: &str, fragment: &str, attributes: &[&str]) -> Result<glow::Program, String> {
    let p = gl.create_program()?;
    for (kind, src) in [(glow::VERTEX_SHADER, vertex), (glow::FRAGMENT_SHADER, fragment)] {
        let s = gl.create_shader(kind)?;
        gl.shader_source(s, src);
        gl.compile_shader(s);
        if !gl.get_shader_compile_status(s) {
            return Err(format!("shader: {}", gl.get_shader_info_log(s)));
        }
        gl.attach_shader(p, s);
        gl.delete_shader(s);
    }
    for (i, a) in attributes.iter().enumerate() {
        gl.bind_attrib_location(p, i as u32, a);
    }
    gl.link_program(p);
    if !gl.get_program_link_status(p) {
        return Err(format!("program: {}", gl.get_program_info_log(p)));
    }
    Ok(p)
}

impl Gpu {
    /// The bytes the GPU path holds, by who holds them: the page and top
    /// layers, the body's bands and the spare targets, the slides, the
    /// videos' frames, the screen pictures, the transition's (its step,
    /// the picture it runs from, the page under a drag, what is behind
    /// them), the magnifier's, the pointer, L2's
    /// painter, the panel's buffers (the GBM surface's, or a panel of no
    /// device's textures).
    pub fn held(&self) -> [(&'static str, usize); 11] {
        let targets = |ts: &mut dyn Iterator<Item = &Target>| ts.map(|t| t.tex.bytes()).sum::<usize>();
        let sim = match self.panel.as_ref().map(|p| &p.bufs) {
            Some(Bufs::Sim { bufs, .. }) => targets(&mut bufs.iter().map(|(t, _)| t)),
            _ => 0,
        };
        [
            ("layers", targets(&mut [self.page, self.top].iter()) + self.empty.bytes()),
            ("bands", targets(&mut self.bands.iter().map(|(_, t)| t))),
            ("spare", targets(&mut self.spare.iter())),
            ("slides", self.slides.iter().map(|(_, t, _)| t.bytes()).sum()),
            ("videos", self.videos.iter().map(|(_, _, f)| f.bytes()).sum()),
            ("screens", targets(&mut self.screens.iter())),
            ("transition", targets(&mut self.step.iter().chain(&self.kept).chain(&self.under)) + self.behind.as_ref().map_or(0, Tex::bytes)),
            ("zoom", targets(&mut self.zoom.iter().map(|(t, _)| t))),
            ("pointer", self.arrow.as_ref().map_or(0, Tex::bytes)),
            ("raster", self.raster.as_ref().map_or(0, Raster::held)),
            ("panel", self.mem.gbm.bytes + sim),
        ]
    }

    /// What the stats say of the GPU path's memory (perf.rs's gpu_memory).
    pub fn memory(&self) -> serde_json::Value {
        let m = &self.mem;
        serde_json::json!({
            "bytes": m.bytes(),
            "peak": m.peak,
            "textures": m.textures.json(),
            "framebuffers": {"n": m.framebuffers.n, "most": m.framebuffers.most},
            "gbm": m.gbm.json(),
            "held": self.held().into_iter().map(|(who, b)| (who.to_string(), b.into())).collect::<serde_json::Map<_, _>>(),
            "released": {"n": m.released.0, "bytes": m.released.1},
        })
    }

    /// The panel off: what is kept only to make what moves cheap goes (the
    /// transition's pictures, what is behind them and the page under a
    /// drag, the spare targets, the slides, the pointer,
    /// L2's pictures and its picture of the CPU's ops), each made again
    /// when next needed; a step due goes with the pictures it is drawn
    /// from. The layers, the bands, the screen pictures and the
    /// magnifier's stay: the screen is composed from them, and shown again
    /// as it was. The GBM surface keeps its buffers. Of buffers of our own
    /// the one flipped to last stays, which the panel comes back on with
    /// (kms::Display::power); the others go, with their framebuffers on d,
    /// and are made again before the next frame (`show`).
    pub fn release(&mut self, d: Option<&mut kms::Display>) {
        self.step_due = None;
        let before = self.mem.bytes();
        let keep = match self.panel.as_ref().map(|p| &p.bufs) {
            Some(Bufs::Pool { shown, queued, .. } | Bufs::Sim { shown, queued, pool: true, .. }) => queued.or(*shown),
            _ => None,
        };
        self.drop_pool(d, keep);
        // SAFETY: GL calls on the current context.
        unsafe {
            for t in self.spare.drain(..).chain(self.step.take()).chain(self.kept.take()).chain(self.under.take()) {
                self.mem.delete_target(&self.gl, t);
            }
            for (_, t, _) in std::mem::take(&mut self.slides) {
                self.mem.delete(&self.gl, t);
            }
            self.behind_key = None;
            for t in self.arrow.take().into_iter().chain(self.behind.take()) {
                self.mem.delete(&self.gl, t);
            }
            if let Some(r) = self.raster.as_mut() {
                r.release(&self.gl, &mut self.mem);
            }
        }
        let gone = before.saturating_sub(self.mem.bytes());
        if gone > 0 {
            self.mem.released = (self.mem.released.0 + 1, self.mem.released.1 + gone);
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::motion::Panel as Pn;

    fn gpu(w: u32, h: u32) -> Option<Gpu> {
        match Gpu::headless(w, h) {
            Ok(g) => Some(g),
            Err(e) => {
                eprintln!("no GPU ({e}): skipped");
                None
            }
        }
    }

    // The log's line says whether the driver could take videos' frames as
    // dmabufs (45-6t-checklist.md §14.50 reads it on the phone): the EGL
    // extension by its whole name, not EGL_EXT_image_dma_buf_import_modifiers.
    #[test]
    fn the_log_says_whether_dmabufs_import() {
        let Some(g) = gpu(8, 8) else { return };
        let exts = g.egl.query_string(Some(g.dpy), egl::EXTENSIONS).map(|s| s.to_string_lossy().into_owned()).unwrap_or_default();
        let import = exts.split_whitespace().any(|x| x == "EGL_EXT_image_dma_buf_import");
        let external = g.gl.supported_extensions().contains("GL_OES_EGL_image_external");
        let yes = |b: bool| if b { "yes" } else { "no" };
        assert!(
            g.present_caps().ends_with(&format!(", dmabuf import {}, external textures {}", yes(import), yes(external))),
            "{}; EGL: {exts}",
            g.present_caps()
        );
    }

    /// An opaque picture whose every pixel tells where it is from.
    fn pic(w: u32, h: u32, seed: u32) -> Pixmap {
        let mut pm = Pixmap::new(w, h).unwrap();
        for (i, px) in pm.data_mut().as_chunks_mut::<4>().0.iter_mut().enumerate() {
            let v = (i as u32).wrapping_mul(2654435761).wrapping_add(seed.wrapping_mul(40503));
            px.copy_from_slice(&[(v >> 24) as u8, (v >> 16) as u8, (v >> 8) as u8, 255]);
        }
        pm
    }

    // Every step of every kind of transition the GPU composes is exactly
    // the CPU's (motion::Plan::cpu): the slides' offsets and the dimmed
    // page under them, a page coming down from the top and going back up,
    // a menu rising from behind the soft keys over the scrim, a dialog's
    // short way, a panel dropping out of sight, a page growing out of a
    // tile and a row (round corners and all) and shrinking back, a
    // cross-fade, a slide with parallax with nothing behind it (a slide);
    // on a spring (Appearance › Motion › Springy) past the end too.
    #[test]
    fn transitions_are_the_cpu_steps() {
        let (w, h) = (60, 80);
        let Some(mut g) = gpu(w, h) else { return };
        let (old, new) = (pic(w, h, 1), pic(w, h, 2));
        g.put_screen(0, &old);
        g.put_screen(1, &new);
        let pn = Pn { x0: 4, y0: 30, x1: 56, y1: 62 };
        let plans = [
            Plan::Slide { kind: Kind::Push, top: 8, bottom: 70 },
            Plan::Slide { kind: Kind::Pop, top: 8, bottom: 70 },
            Plan::Slide { kind: Kind::Drop, top: 8, bottom: 70 },
            Plan::Slide { kind: Kind::Lift, top: 8, bottom: 70 },
            Plan::Panel { kind: Kind::Rise, pn, clip: 70, menu: true, top: 8, k: motion::scrim_k(0.5) },
            Plan::Panel { kind: Kind::Rise, pn, clip: 80, menu: false, top: 8, k: motion::scrim_k(0.55) },
            Plan::Panel { kind: Kind::Sink, pn, clip: 70, menu: true, top: 8, k: 256 },
            Plan::Panel { kind: Kind::Sink, pn: Pn { x0: 0, y0: 50, x1: 90, y1: 79 }, clip: 80, menu: false, top: 8, k: 256 },
            Plan::Grow { kind: Kind::Push, top: 8, bottom: 70, from: Pn { x0: 4, y0: 12, x1: 22, y1: 30 }, r: 7 },
            Plan::Grow { kind: Kind::Pop, top: 8, bottom: 70, from: Pn { x0: 40, y0: 50, x1: 56, y1: 66 }, r: 7 },
            Plan::Grow { kind: Kind::Push, top: 8, bottom: 70, from: Pn { x0: 0, y0: 40, x1: 60, y1: 52 }, r: 3 },
            Plan::Fade { top: 8, bottom: 70 },
            Plan::Parallax { kind: Kind::Push, top: 8, bottom: 70 },
            Plan::Parallax { kind: Kind::Pop, top: 8, bottom: 70 },
        ];
        let mut want = Pixmap::new(w, h).unwrap();
        for plan in plans {
            let step = plan.cpu(&old, &new);
            let past: &[f32] = if plan.springs() { &[1.03, 1.08] } else { &[] };
            for &p in [0.0, 0.07, 0.25, 0.5, 0.61, 0.9, 0.999, 1.0].iter().chain(past) {
                step(want.data_mut(), p);
                g.transition(&plan, p, Pic::Screen(0), Pic::Screen(1)).unwrap();
                assert!(g.read(Pic::Step) == want.data(), "{plan:?} at {p}: not the CPU's step");
            }
        }
    }

    // What is behind a transition's pictures (put_behind) is composed as
    // the CPU's steps take it (motion::Plan::made_over): under a page
    // sliding over the standby screen and back off it with parallax its
    // wallpaper, at its own offset where the standby screen shows only
    // that; under a menu and a dialog rising, the page blurred in place of
    // the scrim, clear over the status bar and translucent in a row; on a
    // spring past the end too. Drawn once while its key is the same. None
    // put, or a picture not the screen's size: the slide and the scrim
    // again. It is the transition's memory, let go of with the panel off.
    #[test]
    fn what_is_behind_a_transition_is_the_cpus() {
        let (w, h) = (60, 80);
        let Some(mut g) = gpu(w, h) else { return };
        let (wall, page) = (pic(w, h, 3), pic(w, h, 2));
        let mut idle = wall.clone();
        for (i, px) in idle.data_mut().as_chunks_mut::<4>().0.iter_mut().enumerate() {
            if i % 7 == 0 || i / w as usize % 9 == 4 {
                px.copy_from_slice(&[250, 250, 240, 255]);
            }
        }
        let mut blurred = pic(w, h, 4);
        for (i, px) in blurred.data_mut().as_chunks_mut::<4>().0.iter_mut().enumerate().take(9 * w as usize) {
            px.copy_from_slice(if i < 8 * w as usize { &[0; 4] } else { &[20, 30, 40, 128] });
        }
        g.put_screen(0, &idle);
        g.put_screen(1, &page);
        let pics = [&idle, &page];
        let mut want = Pixmap::new(w, h).unwrap();
        let mut steps = |g: &mut Gpu, plan: Plan, from: usize, behind: Option<&Pixmap>, what: &str| {
            let (old, new) = (pics[from], pics[1 - from]);
            let made = plan.made_over(Vec::new(), old.data(), new.data(), behind.map(|b| b.data()), w as usize);
            let past: &[f32] = if plan.springs() { &[1.03, 1.08] } else { &[] };
            for &p in [0.0, 0.07, 0.25, 0.5, 0.61, 0.9, 0.999, 1.0].iter().chain(past) {
                plan.step(want.data_mut(), old.data(), new.data(), &made, w as usize, p);
                g.transition(&plan, p, Pic::Screen(from), Pic::Screen(1 - from)).unwrap();
                assert!(g.read(Pic::Step) == want.data(), "{plan:?} at {p} ({what}): not the CPU's step");
            }
        };
        let (push, pop) = (Plan::Parallax { kind: Kind::Push, top: 8, bottom: 70 }, Plan::Parallax { kind: Kind::Pop, top: 8, bottom: 70 });
        let pn = Pn { x0: 4, y0: 30, x1: 56, y1: 62 };
        let menu = Plan::Panel { kind: Kind::Rise, pn, clip: 70, menu: true, top: 8, k: motion::scrim_k(0.5) };
        let dialog = Plan::Panel { kind: Kind::Rise, pn, clip: 80, menu: false, top: 8, k: motion::scrim_k(0.55) };
        g.put_behind(None, || Some(wall.clone())).unwrap();
        steps(&mut g, push, 0, Some(&wall), "the wallpaper");
        steps(&mut g, pop, 1, Some(&wall), "the wallpaper");
        let drawn = std::cell::Cell::new(0);
        let draw = || {
            drawn.set(drawn.get() + 1);
            Some(blurred.clone())
        };
        g.put_behind(Some(9), draw).unwrap();
        g.put_behind(Some(9), draw).unwrap();
        assert_eq!(drawn.get(), 1, "the same key: not drawn again");
        steps(&mut g, menu, 0, Some(&blurred), "the page blurred");
        steps(&mut g, dialog, 1, Some(&blurred), "the page blurred");
        let held = |g: &Gpu| g.held().into_iter().find(|(who, _)| *who == "transition").map_or(0, |(_, b)| b);
        assert_eq!(held(&g), 2 * (w * h * 4) as usize, "the step and what is behind it");
        g.put_behind(None, || None).unwrap();
        for (plan, from) in [(push, 0), (pop, 1), (menu, 0)] {
            steps(&mut g, plan, from, None, "none");
        }
        g.put_behind(None, || Some(Pixmap::new(w, h - 1).unwrap())).unwrap();
        steps(&mut g, dialog, 0, None, "not the screen's size");
        g.release(None);
        assert_eq!(held(&g), 0, "let go of with the panel off");
    }

    // A page zooming on the GPU, or going home by the swipe up from the
    // bottom edge (into motion::home_to), is scaled into the CPU's card,
    // fading as it does: on pictures of one colour each, where scaling and
    // cutting look alike, every step is the CPU's; on any pictures its
    // ends are.
    #[test]
    fn a_zoom_is_the_cpu_card_scaled() {
        let (w, h) = (60, 80);
        let Some(mut g) = gpu(w, h) else { return };
        let flat = |c: [u8; 4]| {
            let mut pm = Pixmap::new(w, h).unwrap();
            pm.data_mut().as_chunks_mut::<4>().0.iter_mut().for_each(|p| p.copy_from_slice(&c));
            pm
        };
        let (from, home) = (motion::zoom_from(w as usize, 8, 70), motion::home_to(w as usize, 8, 70));
        let plans = [
            Plan::Zoom { kind: Kind::Push, top: 8, bottom: 70, from, r: 7 },
            Plan::Zoom { kind: Kind::Pop, top: 8, bottom: 70, from, r: 7 },
            Plan::Zoom { kind: Kind::Pop, top: 8, bottom: 70, from: home, r: 7 },
        ];
        let mut want = Pixmap::new(w, h).unwrap();
        for (old, new, all) in [(flat([100, 100, 100, 255]), flat([200, 50, 0, 255]), true), (pic(w, h, 1), pic(w, h, 2), false)] {
            g.put_screen(0, &old);
            g.put_screen(1, &new);
            for plan in plans {
                let step = plan.cpu(&old, &new);
                let ps: &[f32] = if all { &[0.0, 0.07, 0.25, 0.5, 0.61, 0.9, 0.999, 1.0] } else { &[0.0, 1.0] };
                for &p in ps {
                    step(want.data_mut(), p);
                    g.transition(&plan, p, Pic::Screen(0), Pic::Screen(1)).unwrap();
                    assert!(g.read(Pic::Step) == want.data(), "{plan:?} at {p} (flat: {all}): not the CPU's step");
                }
            }
        }
    }

    // A page flipping on the GPU turns in perspective: its ends are the
    // pictures and half way it is edge-on, as on the CPU; a quarter of the
    // way the half turned towards the eye is wider and taller than the
    // half turned away.
    #[test]
    fn a_flip_turns_in_perspective() {
        let (w, h) = (60, 80);
        let Some(mut g) = gpu(w, h) else { return };
        let (old, new) = (pic(w, h, 1), pic(w, h, 2));
        g.put_screen(0, &old);
        g.put_screen(1, &new);
        let mut want = Pixmap::new(w, h).unwrap();
        for kind in [Kind::Push, Kind::Pop] {
            let plan = Plan::Flip { kind, top: 8, bottom: 70 };
            let step = plan.cpu(&old, &new);
            for p in [0.0, 0.5, 1.0] {
                step(want.data_mut(), p);
                g.transition(&plan, p, Pic::Screen(0), Pic::Screen(1)).unwrap();
                assert!(g.read(Pic::Step) == want.data(), "{plan:?} at {p}: not the CPU's step");
            }
            g.transition(&plan, 0.25, Pic::Screen(0), Pic::Screen(1)).unwrap();
            let got = g.read(Pic::Step);
            let lit = |x: usize, y: usize| got[(y * w as usize + x) * 4..][..4] != [0, 0, 0, 255];
            let cols: Vec<usize> = (0..w as usize).filter(|&x| lit(x, 39)).collect();
            let (l, r) = (cols[0], *cols.last().unwrap());
            let tall = |x: usize| (8..70).filter(|&y| lit(x, y)).count();
            let (near, far, wide, narrow) = if kind == Kind::Push { (l, r, 30 - l, r + 1 - 30) } else { (r, l, r + 1 - 30, 30 - l) };
            assert!(wide > narrow && tall(near) > tall(far), "{kind:?}: columns {l}..={r}, {} rows at the near edge, {} at the far one", tall(near), tall(far));
        }
    }

    // A transition taken over mid-way (main.rs): the picture it left, kept,
    // stays what it was while the screens are composed again under it, and
    // the step on the panel, kept, is where the next one starts, as on the
    // CPU.
    #[test]
    fn a_kept_picture_outlives_the_screens() {
        let (w, h) = (60, 80);
        let Some(mut g) = gpu(w, h) else { return };
        let (old, new, next) = (pic(w, h, 1), pic(w, h, 2), pic(w, h, 3));
        g.put_screen(0, &old);
        g.put_screen(1, &new);
        g.keep(Pic::Screen(0)).unwrap();
        g.put_screen(0, &next);
        let push = Plan::Slide { kind: Kind::Push, top: 8, bottom: 70 };
        let mut shown = Pixmap::new(w, h).unwrap();
        push.cpu(&old, &new)(shown.data_mut(), 0.4);
        g.transition(&push, 0.4, Pic::Kept, Pic::Screen(1)).unwrap();
        assert!(g.read(Pic::Step) == shown.data(), "not the picture kept");
        g.keep(Pic::Step).unwrap();
        let pop = Plan::Slide { kind: Kind::Pop, top: 8, bottom: 70 };
        let mut want = Pixmap::new(w, h).unwrap();
        pop.cpu(&shown, &next)(want.data_mut(), 0.3);
        g.transition(&pop, 0.3, Pic::Kept, Pic::Screen(0)).unwrap();
        assert!(g.read(Pic::Step) == want.data(), "not from the step kept");
    }

    // The screen onto the panel as kms.rs puts it there: turned a quarter
    // clockwise onto a portrait panel, or in the middle of a bigger one
    // with black around; a window's rows go up; the pointer is laid over.
    #[test]
    fn the_panel_gets_the_screen_turned_or_placed() {
        let (w, h) = (40, 30);
        let Some(mut g) = gpu(w, h) else { return };
        let frame = pic(w, h, 3);
        g.put_screen(0, &frame);
        let at = |d: &[u8], width: usize, x: usize, y: usize| d[(y * width + x) * 4..(y * width + x) * 4 + 4].to_vec();
        let turned = g.present_into(Pic::Screen(0), None, (h, w), true, (0, 0), false);
        let boxed = g.present_into(Pic::Screen(0), None, (60, 50), false, (10, 12), false);
        for y in 0..h as usize {
            for x in 0..w as usize {
                let (px, py) = kms::turned(x, y, h as usize);
                assert_eq!(at(&turned, h as usize, px, py), at(frame.data(), w as usize, x, y), "turned ({x}, {y})");
                assert_eq!(at(&boxed, 60, x + 10, y + 12), at(frame.data(), w as usize, x, y), "placed ({x}, {y})");
            }
        }
        assert_eq!(at(&boxed, 60, 5, 5), [0, 0, 0, 255], "black around");
        assert_eq!(at(&boxed, 60, 55, 45), [0, 0, 0, 255]);
        let up = g.present_into(Pic::Screen(0), None, (60, 50), false, (10, 12), true);
        for y in 0..50 {
            assert_eq!(up[y * 240..(y + 1) * 240], boxed[(49 - y) * 240..(50 - y) * 240], "a window's row {y} is the panel's row {}", 49 - y);
        }
        let mut arrow = Pixmap::new(3, 2).unwrap();
        arrow.data_mut()[..8].copy_from_slice(&[200, 100, 50, 255, 64, 32, 0, 128]);
        let shown = g.present_into(Pic::Screen(0), Some(Arrow { pm: &arrow, at: (5, 7) }), (w, h), false, (0, 0), false);
        assert_eq!(at(&shown, w as usize, 5, 7), [200, 100, 50, 255], "the arrow's opaque pixel");
        let mut under = at(frame.data(), w as usize, 6, 7);
        crate::canvas::over(&mut under, &[64, 32, 0, 128]);
        assert_eq!(at(&shown, w as usize, 6, 7), under, "its translucent pixel laid over the screen");
        assert_eq!(at(&shown, w as usize, 7, 8), at(frame.data(), w as usize, 7, 8), "its transparent pixels show the screen");
    }

    /// Every grey, ramps of the primaries and secondaries, then colours
    /// from pic's hash: opaque.
    fn colours(w: u32, h: u32) -> Pixmap {
        let mut pm = pic(w, h, 9);
        for (i, px) in pm.data_mut().as_chunks_mut::<4>().0.iter_mut().enumerate().take(256 * 8) {
            let v = (i % 256) as u8;
            let rgb = [[v, v, v], [v, 0, 0], [0, v, 0], [0, 0, v], [v, v, 0], [0, v, v], [v, 0, v], [255, v, 255 - v]][i / 256];
            px.copy_from_slice(&[rgb[0], rgb[1], rgb[2], 255]);
        }
        pm
    }

    // Settings › Accessibility's colour filters in the present pass recolour
    // as look.rs's Filter does on the CPU (inversion, each correction, a
    // correction and inversion): within a level, the GPU's pow and the
    // CPU's differing at the edge of a rounding, which few pixels meet.
    // The pointer is laid over the recoloured screen, not recoloured.
    #[test]
    fn the_filters_are_the_cpus() {
        use crate::look::Cvd;
        let (w, h) = (256, 128);
        let Some(mut g) = gpu(w, h) else { return };
        let pm = colours(w, h);
        g.put_screen(0, &pm);
        let plain = Look { invert: false, correct: None, zoom: 0.0 };
        for look in [
            Look { invert: true, ..plain },
            Look { correct: Some(Cvd::Protan), ..plain },
            Look { correct: Some(Cvd::Deutan), ..plain },
            Look { correct: Some(Cvd::Tritan), ..plain },
            Look { invert: true, correct: Some(Cvd::Deutan), ..plain },
        ] {
            g.set_look(look);
            assert!(g.restyled(), "{look:?}: a new look is shown even if the screen did not change");
            let got = g.present_into(Pic::Screen(0), None, (w, h), false, (0, 0), false);
            let mut want = pm.clone();
            look.filter(&mut want);
            let (mut worst, mut off) = (0u8, 0usize);
            for (a, b) in got.chunks(4).zip(want.data().chunks(4)) {
                let d = (0..4).map(|i| a[i].abs_diff(b[i])).max().unwrap();
                worst = worst.max(d);
                off += usize::from(d > 0);
            }
            let n = (w * h) as usize;
            assert!(worst <= 1 && off * 200 <= n, "{look:?}: {off} of {n} pixels differ, by up to {worst}");
        }
        let mut arrow = Pixmap::new(2, 1).unwrap();
        arrow.data_mut().copy_from_slice(&[200, 100, 50, 255, 0, 0, 0, 0]);
        g.set_look(Look { invert: true, ..plain });
        let shown = g.present_into(Pic::Screen(0), Some(Arrow { pm: &arrow, at: (3, 2) }), (w, h), false, (0, 0), false);
        let at = ((2 * w + 3) * 4) as usize;
        assert_eq!(shown[at..at + 4], [200, 100, 50, 255], "the pointer is not inverted");
        g.set_look(plain);
        assert_eq!(g.present_into(Pic::Screen(0), None, (w, h), false, (0, 0), false), pm.data(), "no filter: the screen as it is");
    }

    // The magnifier's picture is shown in place of the composed screen,
    // as the CPU drew it; a picture that changed uploads what changed; off,
    // the screen is shown again.
    #[test]
    fn the_magnifiers_picture_takes_the_screens_place() {
        let (w, h) = (40, 30);
        let Some(mut g) = gpu(w, h) else { return };
        let screen = pic(w, h, 1);
        g.put_screen(0, &screen);
        assert_eq!(g.shown(), Pic::Screen(0));
        let mut zoomed = pic(w, h, 2);
        g.put_zoomed(&zoomed).unwrap();
        assert_eq!((g.shown(), g.uploaded, g.restyled()), (Pic::Zoom, (w * h) as usize, true));
        assert_eq!(g.present_into(g.shown(), None, (w, h), false, (0, 0), false), zoomed.data());
        g.restyled = false;
        g.uploaded = 0;
        g.put_zoomed(&zoomed).unwrap();
        assert_eq!((g.uploaded, g.restyled()), (0, false), "the same picture: nothing to do");
        zoomed.data_mut()[(5 * w as usize + 7) * 4] ^= 0xff;
        g.put_zoomed(&zoomed).unwrap();
        assert_eq!((g.uploaded, g.restyled()), (1, true), "one pixel changed");
        assert_eq!(g.present_into(g.shown(), None, (w, h), false, (0, 0), false), zoomed.data());
        assert!(g.put_zoomed(&pic(w + 1, h, 3)).is_err(), "not the screens' size");
        g.drop_zoom();
        assert_eq!(g.shown(), Pic::Screen(0));
        assert_eq!(g.present_into(g.shown(), None, (w, h), false, (0, 0), false), screen.data());
    }

    // The GBM buffers through a run of frames: the first set at once, then
    // flips, each asked for once the one before has happened; a buffer goes
    // back to the surface only when it is off the screen, never the one on
    // it or the one a flip waits for; a driver that stops flipping sets
    // each frame, and the buffers before are free.
    #[test]
    fn a_buffer_goes_back_only_off_the_screen() {
        let mut st: (Option<u8>, Option<u8>) = (None, None);
        let (mut screen, mut pending) = (None, None);
        let mut freed = Vec::new();
        for (new, flipping) in [(b'A', false), (b'B', true), (b'C', true), (b'D', true), (b'E', false), (b'F', true)] {
            // The panel: the flip asked for before happens, then new is
            // flipped to or set.
            screen = pending.take().or(screen);
            if flipping {
                pending = Some(new);
            } else {
                screen = Some(new);
            }
            let off;
            (st.0, st.1, off) = advance(st.0, st.1, new, flipping);
            for b in &off {
                assert!(Some(*b) != screen && Some(*b) != pending, "{} freed while in use", *b as char);
            }
            assert_eq!(st, (screen, pending), "after {}", new as char);
            freed.extend(off);
        }
        assert_eq!(freed, b"ABCD", "each freed once, in order");
    }

    // A buffer of age n is drawn where the last n frames given differ;
    // one of age 0 or older than the history, all of it. The rectangles
    // drawn are each drawn once, inside the target; most of it is all of
    // it, and many are their bounding box.
    #[test]
    fn a_buffer_is_drawn_where_its_frames_differ() {
        let r = |x0, y0, x1, y1| IRect::new(x0, y0, x1, y1);
        let mut h = History::default();
        h.push(None);
        h.push(Some(vec![r(0, 0, 2, 2)]));
        h.push(Some(vec![r(5, 5, 6, 6)]));
        assert_eq!(h.since(1), Some(vec![r(5, 5, 6, 6)]));
        assert_eq!(h.since(2), Some(vec![r(5, 5, 6, 6), r(0, 0, 2, 2)]));
        assert_eq!([h.since(3), h.since(0), h.since(4)], [None, None, None], "the frame before them anywhere; age 0; older than the history");
        for _ in 0..AGES {
            h.push(Some(Vec::new()));
        }
        assert_eq!((h.since(AGES as u32), h.since(AGES as u32 + 1)), (Some(Vec::new()), None));
        let b = r(0, 0, 100, 100);
        assert_eq!(scissors(&None, b), [b]);
        assert_eq!(scissors(&Some(vec![r(10, 10, 20, 20), r(12, 12, 15, 15), r(10, 10, 20, 20), r(-5, 90, 5, 120)]), b), [r(10, 10, 20, 20), r(0, 90, 5, 100)], "once each, inside");
        assert_eq!(scissors(&Some(vec![r(12, 12, 15, 15), r(10, 10, 20, 20)]), b), [r(10, 10, 20, 20)], "one inside a later one");
        assert_eq!(scissors(&Some(vec![r(0, 0, 100, 61)]), b), [b], "most of it");
        let many: Vec<IRect> = (0..=SCISSORS as i32).map(|i| r(i * 5, i, i * 5 + 2, i + 1)).collect();
        assert_eq!(scissors(&Some(many), b), [r(0, 0, SCISSORS as i32 * 5 + 2, SCISSORS as i32 + 1)]);
        assert!(scissors(&Some(vec![r(200, 0, 300, 10)]), b).is_empty(), "nothing inside");
    }

    // A screen rectangle lands on the panel where the present pass puts
    // its pixels: turned a quarter clockwise (kms::turned), or at the
    // origin; with rows going up in a window.
    #[test]
    fn a_screen_rectangle_lands_where_its_pixels_go() {
        let (w, h) = (40, 30);
        let rect = IRect::new(3, 5, 9, 8);
        let one = |turned, origin, size: (u32, u32), up| panel_clip(&Some(vec![rect]), (w, h), size, turned, origin, up)[0];
        let cases = [(true, (0, 0), (h, w)), (false, (10, 12), (60, 50)), (false, (0, 0), (w, h))];
        for (turned, origin, size) in cases {
            for up in [false, true] {
                let got = one(turned, origin, size, up);
                let mut want = IRect::new(i32::MAX, i32::MAX, i32::MIN, i32::MIN);
                for y in rect.y0..rect.y1 {
                    for x in rect.x0..rect.x1 {
                        let (px, py) = if turned { kms::turned(x as usize, y as usize, h as usize) } else { (x as usize + origin.0, y as usize + origin.1) };
                        let py = if up { size.1 as usize - 1 - py } else { py };
                        want = want.union(&IRect::new(px as i32, py as i32, px as i32 + 1, py as i32 + 1));
                    }
                }
                assert_eq!(got, want, "turned {turned}, origin {origin:?}, up {up}");
            }
        }
        assert_eq!(panel_clip(&None, (w, h), (60, 50), false, (10, 12), true), [IRect::new(0, 0, 60, 50)], "anywhere: the margins too");
    }

    // A panel of no device picks and ages its textures as Mesa's GBM
    // surface its buffers: never the one on the screen or the one going to
    // it; the one drawn longest ago; the one drawn 1, the others drawn
    // before a frame older.
    #[test]
    fn the_textures_age_as_a_gbm_surfaces_buffers() {
        let mut ages = vec![0; SIM_BUFFERS];
        let (mut shown, mut queued) = (None, None);
        let mut seen = Vec::new();
        for flipping in [false, true, true, true, true, true, false, false] {
            let back = sim_back(&ages, shown, queued).unwrap();
            assert!(Some(back) != shown && Some(back) != queued);
            seen.push(ages[back]);
            swap_ages(&mut ages, back);
            assert_eq!(ages[back], 1);
            (shown, queued, _) = advance(shown, queued, back, flipping);
        }
        assert_eq!(seen, [0, 0, 0, 3, 3, 3, 3, 3], "new ones first, then the oldest free: three frames old while two are held");
        assert_eq!(sim_back(&[1, 2, 3], Some(2), Some(1)), Some(0));
        assert_eq!(sim_back(&[1, 2], Some(0), Some(1)), None);
    }

    /// A frame for a_damaged_present_is_the_whole_one: the picture before
    /// with a block of colours from seed at rect.
    fn painted(pm: &mut Pixmap, rect: IRect, seed: u32) {
        let w = pm.width() as i32;
        for y in rect.y0..rect.y1 {
            for x in rect.x0..rect.x1 {
                let i = ((y * w + x) * 4) as usize;
                let v = seed.wrapping_mul(2654435761).wrapping_add((x * 7 + y * 13) as u32);
                pm.data_mut()[i..i + 4].copy_from_slice(&[(v >> 24) as u8, (v >> 16) as u8, (v >> 8) as u8, 255]);
            }
        }
    }

    // Through a panel's aged buffers (a panel of no device, textures aged
    // as a GBM surface's), each frame drawn where its buffer lags it is
    // the frame drawn whole: as the screen changes in places, the pointer
    // moves, the filters change, on a panel turned or bigger than the
    // screen, with buffers too old for the history. Small changes draw a
    // small share of the panel.
    #[test]
    fn a_damaged_present_is_the_whole_one() {
        let (w, h) = (40, 30);
        for (turned, origin, size, old) in [(false, (0, 0), (w, h), false), (true, (0, 0), (h, w), false), (false, (10, 12), (60, 50), false), (false, (0, 0), (w, h), true)] {
            let Some(mut d) = kms::Display::paced(size.0, size.1) else { return };
            (d.rotated, d.origin) = (turned, origin);
            let mut g = match Gpu::simulated(&d, w, h, true) {
                Ok(g) => g,
                Err(e) => return eprintln!("no GPU ({e}): skipped"),
            };
            let mut screen = pic(w, h, 1);
            let mut arrow = Pixmap::new(3, 4).unwrap();
            arrow.data_mut()[..8].copy_from_slice(&[200, 100, 50, 255, 64, 32, 0, 128]);
            let plain = Look { invert: false, correct: None, zoom: 0.0 };
            for n in 0..14u32 {
                let rect = IRect::new((n as i32 * 5) % 33, (n as i32 * 3) % 25, (n as i32 * 5) % 33 + 6, (n as i32 * 3) % 25 + 4);
                painted(&mut screen, rect, n);
                g.put_screen(g.front, &screen);
                g.pending = both(&g.pending, &Some(vec![rect]));
                if n == 9 {
                    g.set_look(Look { invert: true, ..plain });
                }
                let at = (n as i32 * 4 % 38, n as i32 * 2 % 27);
                let pointer = (n % 3 != 0).then_some(Arrow { pm: &arrow, at });
                if let (true, Some(Panel { bufs: Bufs::Sim { bufs: b, .. }, .. })) = (old, g.panel.as_mut()) {
                    b.iter_mut().filter(|(_, a)| *a > 0).for_each(|(_, a)| *a = AGES as u32 + 1);
                }
                let drew = g.drew.presented;
                g.show(&mut d, g.shown(), pointer).unwrap();
                let Some(Panel { bufs: Bufs::Sim { bufs: b, shown: Some(i), .. }, .. }) = g.panel.as_ref() else { panic!("nothing shown") };
                let t = b[*i].0;
                let mut got = vec![0u8; (size.0 * size.1 * 4) as usize];
                // SAFETY: GL calls on the current context; got holds the rows.
                unsafe {
                    g.gl.bind_framebuffer(glow::FRAMEBUFFER, Some(t.fb));
                    g.gl.read_pixels(0, 0, size.0 as i32, size.1 as i32, glow::RGBA, glow::UNSIGNED_BYTE, glow::PixelPackData::Slice(Some(&mut got)));
                }
                let pointer = (n % 3 != 0).then_some(Arrow { pm: &arrow, at });
                let want = g.present_into(g.shown(), pointer, size, turned, origin, false);
                assert!(got == want, "turned {turned}, origin {origin:?}, old {old}, frame {n}: not the frame drawn whole");
                let share = g.drew.presented - drew;
                // Ages are 3 from frame 3 on; frames 9-11 have the new
                // filters' frame 9 in their buffers' three.
                if !old && n >= 3 && !(9..12).contains(&n) {
                    assert!(share < 0.5, "turned {turned}, origin {origin:?}, frame {n}: drew {share:.2} of the panel");
                }
                if old {
                    assert_eq!(share, 1.0, "frame {n}: a buffer older than the history is drawn whole");
                }
            }
        }
    }

    /// A screen-sized picture as kms.rs puts it on a panel of `size`:
    /// turned a quarter clockwise, or at origin with black around.
    fn on_panel(frame: &[u8], (w, h): (usize, usize), size: (u32, u32), turned: bool, origin: (usize, usize)) -> Vec<u8> {
        let pw = size.0 as usize;
        let mut out = [0, 0, 0, 255].repeat(pw * size.1 as usize);
        for y in 0..h {
            for x in 0..w {
                let (px, py) = if turned { kms::turned(x, y, h) } else { (x + origin.0, y + origin.1) };
                out[(py * pw + px) * 4..][..4].copy_from_slice(&frame[(y * w + x) * 4..][..4]);
            }
        }
        out
    }

    /// What a target holds (rows as drawn).
    fn target_pixels(g: &Gpu, t: Target) -> Vec<u8> {
        let mut out = vec![0u8; (t.tex.w * t.tex.h * 4) as usize];
        // SAFETY: GL calls on the current context; out holds the rows.
        unsafe {
            g.gl.bind_framebuffer(glow::FRAMEBUFFER, Some(t.fb));
            g.gl.read_pixels(0, 0, t.tex.w as i32, t.tex.h as i32, glow::RGBA, glow::UNSIGNED_BYTE, glow::PixelPackData::Slice(Some(&mut out)));
        }
        out
    }

    // A transition's step goes into the panel's buffer in one pass, not
    // through the step picture and a present pass: what the panel gets
    // is the CPU's step put on it (turned, placed in a bigger panel), and
    // the step picture is not made (nor counted). Wanted after all (kept,
    // as a transition taken over mid-way), it is made and drawn then, from
    // the pictures as they were, even after one of them was drawn over;
    // after the transition ended (another picture shown) it is not drawn
    // any more. With a colour filter the step goes through the present
    // pass as before. The panel off, a step due goes with the pictures it
    // was drawn from.
    #[test]
    fn a_step_goes_straight_onto_the_panel() {
        let (w, h) = (60, 80);
        let pn = Pn { x0: 4, y0: 30, x1: 56, y1: 62 };
        let plans = [
            Plan::Slide { kind: Kind::Push, top: 8, bottom: 70 },
            Plan::Panel { kind: Kind::Rise, pn, clip: 70, menu: true, top: 8, k: motion::scrim_k(0.5) },
            Plan::Grow { kind: Kind::Push, top: 8, bottom: 70, from: Pn { x0: 4, y0: 12, x1: 22, y1: 30 }, r: 7 },
        ];
        for (turned, origin, size) in [(false, (0, 0), (w, h)), (true, (0, 0), (h, w)), (false, (5, 8), (70, 96))] {
            let Some(mut d) = kms::Display::paced(size.0, size.1) else { return };
            (d.rotated, d.origin) = (turned, origin);
            let mut g = match Gpu::simulated(&d, w, h, true) {
                Ok(g) => g,
                Err(e) => return eprintln!("no GPU ({e}): skipped"),
            };
            let (old, new, next) = (pic(w, h, 1), pic(w, h, 2), pic(w, h, 3));
            g.put_screen(0, &old);
            g.put_screen(1, &new);
            g.keep(Pic::Screen(0)).unwrap();
            let bytes = g.mem.bytes();
            let mut want = Pixmap::new(w, h).unwrap();
            for plan in plans {
                for p in [0.0, 0.3, 0.8] {
                    plan.cpu(&old, &new)(want.data_mut(), p);
                    let straight = g.drew.straight;
                    g.transition(&plan, p, Pic::Kept, Pic::Screen(1)).unwrap();
                    g.show(&mut d, Pic::Step, None).unwrap();
                    let Some(Panel { bufs: Bufs::Sim { bufs: b, shown: Some(i), .. }, .. }) = g.panel.as_ref() else { panic!("nothing shown") };
                    let got = target_pixels(&g, b[*i].0);
                    let at = format!("turned {turned}, origin {origin:?}, {plan:?} at {p}");
                    assert!(got == on_panel(want.data(), (w as usize, h as usize), size, turned, origin), "{at}: not the CPU's step on the panel");
                    assert!(g.step.is_none() && g.mem.bytes() == bytes, "{at}: drawn into the step picture too");
                    assert_eq!(g.drew.straight, straight + 1, "{at}");
                    let row = size.0 as usize * 4;
                    let up = g.transition_into(&plan, p, Pic::Kept, Pic::Screen(1), size, turned, origin, true);
                    assert!(up.chunks(row).rev().flatten().eq(got.iter()), "{at}: a window's rows do not go up");
                }
            }
            g.put_screen(1, &next);
            g.keep(Pic::Step).unwrap();
            assert!(g.read(Pic::Kept) == want.data(), "turned {turned}, origin {origin:?}: the step kept is not the one shown");
            assert_eq!(g.mem.bytes(), bytes + (w * h * 4) as usize, "turned {turned}, origin {origin:?}: the step picture made when kept");
            g.transition(&plans[0], 0.5, Pic::Kept, Pic::Screen(1)).unwrap();
            g.show(&mut d, Pic::Step, None).unwrap();
            g.show(&mut d, Pic::Screen(1), None).unwrap();
            let step = target_pixels(&g, g.step.expect("made when kept"));
            g.put_screen(1, &old);
            assert!(target_pixels(&g, g.step.expect("made when kept")) == step, "turned {turned}, origin {origin:?}: a step drawn after its transition ended");
            g.set_look(Look { invert: true, correct: None, zoom: 0.0 });
            let push = plans[0];
            g.transition(&push, 0.5, Pic::Kept, Pic::Screen(0)).unwrap();
            let straight = g.drew.straight;
            g.show(&mut d, Pic::Step, None).unwrap();
            let Some(Panel { bufs: Bufs::Sim { bufs: b, shown: Some(i), .. }, .. }) = g.panel.as_ref() else { panic!("nothing shown") };
            let got = target_pixels(&g, b[*i].0);
            assert!(got == g.present_into(Pic::Step, None, size, turned, origin, false), "turned {turned}, origin {origin:?}: the filtered step");
            let mut step = Pixmap::new(w, h).unwrap();
            push.cpu(&want, &old)(step.data_mut(), 0.5);
            assert!(g.read(Pic::Step) == step.data() && g.drew.straight == straight, "turned {turned}, origin {origin:?}: a filtered step went straight");
            g.set_look(Look { invert: false, correct: None, zoom: 0.0 });
            g.transition(&push, 0.5, Pic::Kept, Pic::Screen(1)).unwrap();
            g.show(&mut d, Pic::Step, None).unwrap();
            g.release(Some(&mut d));
            let off = g.mem.bytes();
            g.put_screen(1, &next);
            assert!(g.step.is_none() && g.mem.bytes() == off, "turned {turned}, origin {origin:?}: a step due outlived the panel off");
        }
    }

    // A step due whose step picture cannot be made (the GPU out of memory)
    // is an error where it is wanted (kept, shown through the present
    // pass, before one of its pictures is drawn over), which main.rs takes
    // as any GPU error: the CPU path takes the panel back.
    #[test]
    fn a_step_due_without_a_picture_is_an_error() {
        let (w, h) = (40, 30);
        let Some(mut d) = kms::Display::paced(w, h) else { return };
        let mut g = match Gpu::simulated(&d, w, h, true) {
            Ok(g) => g,
            Err(e) => return eprintln!("no GPU ({e}): skipped"),
        };
        g.put_screen(0, &pic(w, h, 1));
        g.put_screen(1, &pic(w, h, 2));
        g.keep(Pic::Screen(0)).unwrap();
        g.mem.refuse = true;
        let push = Plan::Slide { kind: Kind::Push, top: 4, bottom: 26 };
        g.transition(&push, 0.5, Pic::Kept, Pic::Screen(1)).unwrap();
        g.show(&mut d, Pic::Step, None).unwrap();
        assert!(g.step.is_none() && g.drew.straight == 1, "straight onto the panel, no picture needed");
        let refused = |r: Result<(), String>, how: &str| assert!(r.as_ref().is_err_and(|e| e.contains("no memory")), "{how}: {r:?}");
        refused(g.keep(Pic::Step), "kept");
        g.transition(&push, 0.6, Pic::Kept, Pic::Screen(1)).unwrap();
        refused(g.before_drawing_over(Pic::Screen(1)), "drawn over");
        g.transition(&push, 0.7, Pic::Kept, Pic::Screen(1)).unwrap();
        g.set_look(Look { invert: true, correct: None, zoom: 0.0 });
        refused(g.show(&mut d, Pic::Step, None), "filtered");
        assert!(g.step.is_none(), "{:?}", g.held());
    }

    // The shader's division by 255 is the CPU's for every product it meets.
    #[test]
    fn the_shaders_rounding_is_the_cpus() {
        for d in 0..=255u32 {
            for a in 0..=255u32 {
                let x = d * (255 - a);
                let t = x + 128;
                assert_eq!((t + (t >> 8)) >> 8, (x + 127) / 255, "{d} under alpha {a}");
            }
        }
    }

    // Without libEGL, or on a device no GPU driver takes (where Mesa would
    // fall back to llvmpipe into dumb buffers), the GPU path says why and
    // the renderer goes on drawing on the CPU (main.rs).
    #[test]
    fn without_egl_or_a_gpu_device_it_says_why() {
        let e = Gpu::headless_from("/nonexistent/libEGL.so.1", 4, 4).err().expect("no EGL there");
        assert!(e.contains("/nonexistent/libEGL.so.1"), "{e}");
        if library("libgbm.so.1").is_err() {
            eprintln!("no libgbm: the GBM part skipped");
            return;
        }
        let null = std::fs::File::open("/dev/null").unwrap();
        let fd = std::os::fd::AsRawFd::as_raw_fd(&null);
        let e = Gpu::on_device(fd, false, None, (4, 4), false, (0, 0), 4, 4, false).err().expect("/dev/null is no GPU");
        assert!(["gbm_", "EGL", "software rasterizer", "buffer"].iter().any(|w| e.contains(w)), "{e}");
        // In the test mode the rasterizer is let through, and the first
        // frame finds that /dev/null gives no scan-out buffers, linear for
        // another device or not.
        for split in [false, true] {
            let e = Gpu::on_device(fd, split, None, (4, 4), false, (0, 0), 4, 4, true).err().expect("/dev/null has no buffers");
            assert!(!e.contains("software rasterizer"), "{e}");
        }
    }

    // The GBM surface and the EGL config follow the display's format (its
    // primary plane's, kms::pick_format), so a plane without XRGB8888 gets
    // the GPU's frames too; a driver with no config of that visual leaves
    // the frames to the CPU, the log naming why. Mesa's GBM configs list
    // their visuals as below (an ARGB8888 config also for the 8-bit colour
    // asked for, an RGB565 one dropped by the size).
    #[test]
    fn the_gpu_takes_the_displays_format() {
        assert_eq!(surface_format(None), gbm::XRGB8888, "no display: XRGB8888, as before");
        for f in [kms::Format::Xrgb8888, kms::Format::Argb8888, kms::Format::Xbgr8888, kms::Format::Abgr8888] {
            assert_eq!(surface_format(Some(f)), f.code(), "{f:?}");
        }
        let code = |f: kms::Format| f.code() as egl::Int;
        let mesa = [(1, Some(code(kms::Format::Xrgb8888))), (2, Some(code(kms::Format::Argb8888))), (3, None)];
        assert_eq!(pick_config(&mesa, Some(kms::Format::Xrgb8888.code())), Ok(1));
        assert_eq!(pick_config(&mesa, Some(kms::Format::Argb8888.code())), Ok(2));
        assert_eq!(pick_config(&mesa, None), Ok(1), "headless: any config");
        let e = pick_config(&mesa, Some(kms::Format::Xbgr8888.code())).unwrap_err();
        assert_eq!(e, "no EGL config for GLES 2 whose native visual is XB24, the display's format");
        let with_xbgr = [(1, Some(code(kms::Format::Xrgb8888))), (4, Some(code(kms::Format::Xbgr8888)))];
        assert_eq!(pick_config(&with_xbgr, Some(kms::Format::Xbgr8888.code())), Ok(4));
        assert_eq!(pick_config::<i32>(&[], None).unwrap_err(), "no EGL config for GLES 2 with 8-bit colour");
    }

    // PHONE_PAINT_GPU: "1" and "raster" for a GPU, "soft" for Mesa's
    // rasterizers on the CPU too (the test mode); anything else is the CPU
    // path. Set at all, it overrides the board's policy (sku.json's
    // paint_gpu), which is off unless it says compose or raster.
    #[test]
    fn the_test_mode_takes_a_software_rasterizer() {
        assert_eq!(
            [None, Some(""), Some("0"), Some("yes"), Some("1"), Some("raster"), Some("soft")].map(Ask::parse),
            [Ask::Cpu, Ask::Cpu, Ask::Cpu, Ask::Cpu, Ask::Compose, Ask::Raster, Ask::Soft]
        );
        assert_eq!(["", "off", "compose", "raster", "soft", "1"].map(|b| Ask::choose(None, b)), [Ask::Cpu, Ask::Cpu, Ask::Compose, Ask::Raster, Ask::Cpu, Ask::Cpu]);
        assert_eq!(Ask::choose(Some("0"), "raster"), Ask::Cpu, "the environment says the CPU");
        assert_eq!(Ask::choose(Some(""), "compose"), Ask::Cpu);
        assert_eq!(Ask::choose(Some("1"), "raster"), Ask::Compose);
        assert_eq!(Ask::choose(Some("soft"), "off"), Ask::Soft);
        for name in ["llvmpipe (LLVM 19.1.7, 128 bits)", "softpipe", "Software Rasterizer", "virgl (llvmpipe (LLVM 15.0.7, 256 bits))"] {
            assert!(software(name), "{name}");
        }
        for name in ["FD630", "Adreno (TM) 630", "Mali-G52 (Panfrost)", "virgl (Adreno (TM) 630)"] {
            assert!(!software(name), "{name}");
        }
    }

    // PHONE_PAINT_GPU_FAIL=<n>: the n-th frame for the panel fails, once,
    // naming the variable; without a positive number, none does.
    #[test]
    fn a_failure_on_purpose_comes_at_its_frame() {
        let mut f = Fail::parse("PHONE_PAINT_GPU_FAIL", Some("3"));
        let got: Vec<Result<(), String>> = (0..6).map(|_| f.frame()).collect();
        assert_eq!(got.iter().map(Result::is_ok).collect::<Vec<_>>(), [true, true, false, true, true, true]);
        assert_eq!(got[2], Err("failing on purpose at frame 3 (PHONE_PAINT_GPU_FAIL)".to_string()));
        for v in [None, Some(""), Some("0"), Some("x")] {
            let mut f = Fail::parse("PHONE_PAINT_GPU_POOL_FAIL", v);
            assert!((0..100).all(|_| f.frame().is_ok()), "{v:?}");
        }
    }

    // The GPU starts after the renderer's sandbox (main.rs): under its
    // seccomp filter and Landlock (only /usr readable; where the kernel has
    // it), Mesa still composes. In a child: the filter is the process's.
    #[test]
    fn composes_inside_the_sandbox() {
        if std::env::var_os("PAINT_GPU_SANDBOX_CHILD").is_some() {
            // SAFETY: a plain prctl in the test's own child process.
            unsafe { libc::prctl(libc::PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0) };
            let landlock = kms::restrict_files(&kms::Reads::renderer(&[])).expect("landlock");
            crate::seccomp::apply().expect("seccomp");
            let Some(mut g) = gpu(32, 24) else { std::process::exit(0) };
            let (old, new) = (pic(32, 24, 4), pic(32, 24, 5));
            g.put_screen(0, &old);
            g.put_screen(1, &new);
            let plan = Plan::Slide { kind: Kind::Push, top: 2, bottom: 20 };
            let mut want = Pixmap::new(32, 24).unwrap();
            plan.cpu(&old, &new)(want.data_mut(), 0.5);
            g.transition(&plan, 0.5, Pic::Screen(0), Pic::Screen(1)).unwrap();
            eprintln!("sandboxed child: landlock {landlock}");
            std::process::exit(if g.read(Pic::Step) == want.data() { 0 } else { 7 });
        }
        let me = std::env::current_exe().unwrap();
        let st = std::process::Command::new(me)
            .args(["--exact", "gpu::tests::composes_inside_the_sandbox", "--nocapture"])
            .env("PAINT_GPU_SANDBOX_CHILD", "1")
            .status()
            .unwrap();
        assert_eq!(st.code(), Some(0), "the GPU did not compose inside the sandbox");
    }

    // What the GPU path holds is counted where it is made and let go of,
    // as its holders hold it: the layers and the screens from the start,
    // the transition's two pictures when first needed, the magnifier's
    // while it is on. Released (the panel off), the transition's go and
    // the peak stays; the next transition makes them again and steps as
    // the CPU does.
    #[test]
    fn the_memory_is_counted_and_let_go_of() {
        let (w, h) = (60, 80);
        let Some(mut g) = gpu(w, h) else { return };
        let screen = (w * h * 4) as usize;
        let held = |g: &Gpu| g.held().iter().map(|(_, b)| b).sum::<usize>();
        assert_eq!((g.mem.bytes(), g.mem.textures.n, g.mem.framebuffers.n), (4 * screen + 4, 5, 4), "page, top, the two screens, the empty texture");
        assert_eq!(held(&g), g.mem.bytes());
        let (old, new) = (pic(w, h, 1), pic(w, h, 2));
        g.put_screen(0, &old);
        g.put_screen(1, &new);
        g.keep(Pic::Screen(0)).unwrap();
        let push = Plan::Slide { kind: Kind::Push, top: 8, bottom: 70 };
        g.transition(&push, 0.4, Pic::Kept, Pic::Screen(1)).unwrap();
        g.put_zoomed(&pic(w, h, 3)).unwrap();
        assert_eq!(g.mem.bytes(), 7 * screen + 4);
        assert_eq!(held(&g), g.mem.bytes());
        g.release(None);
        assert_eq!((g.mem.bytes(), g.mem.peak, g.mem.released), (5 * screen + 4, 7 * screen + 4, (1, 2 * screen)), "{:?}", g.held());
        assert_eq!(held(&g), g.mem.bytes());
        g.release(None);
        assert_eq!(g.mem.released.0, 1, "nothing more to let go of");
        g.drop_zoom();
        g.keep(Pic::Screen(0)).unwrap();
        let mut want = Pixmap::new(w, h).unwrap();
        push.cpu(&old, &new)(want.data_mut(), 0.4);
        g.transition(&push, 0.4, Pic::Kept, Pic::Screen(1)).unwrap();
        assert!(g.read(Pic::Step) == want.data(), "not the CPU's step after the release");
        assert_eq!((g.mem.bytes(), g.mem.textures.most, g.mem.framebuffers.most), (6 * screen + 4, 8, 7));
        assert_eq!(held(&g), g.mem.bytes());
        let m = g.memory();
        assert_eq!((m["bytes"].as_u64(), m["held"]["transition"].as_u64(), m["released"]["bytes"].as_u64()), (Some(6 * screen as u64 + 4), Some(2 * screen as u64), Some(2 * screen as u64)));
    }

    // The targets of bands gone are kept for the next band within SPARE of
    // them and SPARE_BYTES, as the CPU's caches keep what they do not use:
    // two of a small screen, one of the 6T's (1080x2340, a band of its
    // screen about 10 MB).
    #[test]
    fn spare_targets_keep_within_their_cap() {
        let band = |w: usize, h: usize| w * h * 4;
        assert_eq!(spare_kept([band(480, 640); 3].into_iter()), 2);
        assert_eq!(spare_kept([band(1080, 2340); 3].into_iter()), 1);
        assert_eq!(spare_kept([SPARE_BYTES + 1, 4].into_iter()), 0, "the first too big: none");
        assert_eq!(spare_kept(std::iter::empty()), 0);
    }

    // A panel of no device's buffers are textures made with it, counted as
    // the panel's; shown into with the pointer over, and released (the
    // panel off), they stay as a GBM surface's do, or all but the one
    // shown go as buffers of our own do.
    #[test]
    fn a_panel_of_no_devices_buffers_are_counted() {
        let (w, h) = (40, 30);
        for (pool, n, off) in [(false, SIM_BUFFERS, SIM_BUFFERS), (true, POOL_BUFFERS, 1)] {
            let Some(mut d) = kms::Display::paced(60, 50) else { return };
            let mut g = match Gpu::simulated_as(&d, w, h, true, pool) {
                Ok(g) => g,
                Err(e) => return eprintln!("no GPU ({e}): skipped"),
            };
            let (screen, buffer) = ((w * h * 4) as usize, 60 * 50 * 4);
            let held = |g: &Gpu| g.held().iter().map(|(_, b)| b).sum::<usize>();
            let of = |g: &Gpu, who: &str| g.held().iter().find(|(w, _)| *w == who).map_or(0, |(_, b)| *b);
            assert_eq!((g.mem.bytes(), g.mem.textures.n, g.mem.framebuffers.n), (4 * screen + 4 + n * buffer, 5 + n, 4 + n), "pool {pool}");
            assert_eq!((of(&g, "panel"), held(&g)), (n * buffer, g.mem.bytes()));
            let arrow = Pixmap::new(3, 4).unwrap();
            g.show(&mut d, g.shown(), Some(Arrow { pm: &arrow, at: (5, 6) })).unwrap();
            assert_eq!((of(&g, "pointer"), held(&g)), (3 * 4 * 4, g.mem.bytes()));
            g.release(Some(&mut d));
            assert_eq!((g.mem.bytes(), of(&g, "panel"), g.mem.gbm.n), (4 * screen + 4 + off * buffer, off * buffer, 0), "pool {pool}: {:?}", g.held());
            assert_eq!(held(&g), g.mem.bytes());
        }
    }

    // The panel's GBM buffers are counted once each, and a buffer let go
    // of (buffers of our own given up for a GBM surface) uncounted, the
    // most and the peak kept.
    #[test]
    fn a_buffer_let_go_of_is_uncounted() {
        let mut m = Mem::default();
        m.buffer(1, 100);
        m.buffer(2, 50);
        m.buffer(1, 100);
        assert_eq!((m.gbm.n, m.gbm.bytes, m.framebuffers.n), (2, 150, 2));
        m.unbuffer(1, 100);
        m.unbuffer(1, 100);
        assert_eq!((m.gbm.n, m.gbm.bytes, m.framebuffers.n, m.gbm.most, m.peak), (1, 50, 1, 2, 150));
    }

    // Buffers of our own: never the one on the screen or the one going to
    // it; of the others the one drawn last, so a frame drawn once the flip
    // before has completed (which frees the buffer before it at once) is
    // drawn over two frames' changes, one drawn while that flip is still
    // on its way over three. A GBM surface's are drawn over three either
    // way: the oldest free, the buffer before freed at the next flip only.
    #[test]
    fn buffers_of_our_own_are_drawn_over_fewer_frames() {
        // (flipped, not set at once; the flip before completed when drawn)
        let frames = [(false, false), (true, false), (true, true), (true, true), (true, false), (true, false), (true, true), (false, true), (false, false)];
        let run = |frames: &[(bool, bool)], n: usize, pick: Pick, early: bool| {
            let mut ages = vec![0; n];
            let (mut shown, mut queued) = (None, None);
            let mut seen = Vec::new();
            for &(flipping, done) in frames {
                if early && done {
                    (shown, queued) = flipped(shown, queued);
                }
                let back = pick(&ages, shown, queued).unwrap();
                assert!(Some(back) != shown && Some(back) != queued);
                seen.push(ages[back]);
                swap_ages(&mut ages, back);
                (shown, queued, _) = advance(shown, queued, back, flipping);
            }
            seen
        };
        assert_eq!(run(&frames, POOL_BUFFERS, pool_back, true), [0, 0, 2, 2, 0, 3, 2, 2, 2], "buffers of our own");
        assert_eq!(run(&frames, SIM_BUFFERS, sim_back, false), [0, 0, 0, 3, 3, 3, 3, 3, 3], "a GBM surface's");
        // While flips complete in time two buffers take turns; the third,
        // next drawn when a flip is still on its way, is brought up to
        // date from the history, not drawn whole.
        let mut idle = vec![(false, false), (true, false), (true, false)];
        idle.extend([(true, true); 12]);
        idle.push((true, false));
        let seen = run(&idle, POOL_BUFFERS, pool_back, true);
        assert_eq!(seen[3..15], [2; 12]);
        assert!(seen[15] > 3 && seen[15] as usize <= AGES, "the third buffer sat out {} frames, the history keeps {AGES}", seen[15]);
        assert_eq!(pool_back(&[3, 1, 0, 2], Some(1), None), Some(3), "the one drawn last, not one never drawn");
        assert_eq!(pool_back(&[0, 1, 0], Some(1), None), Some(0));
        assert_eq!(pool_back(&[1, 2], Some(0), Some(1)), None);
        assert_eq!(flipped(Some(1), Some(2)), (Some(2), None));
        assert_eq!(flipped(Some(1), None), (Some(1), None));
    }

    /// Frame n of a run on a simulated panel: a rectangle of the screen
    /// painted anew; every other frame comes once the flip before
    /// completed.
    fn next_frame(g: &mut Gpu, screen: &mut Pixmap, n: u32) {
        if n.is_multiple_of(2) {
            std::thread::sleep(Duration::from_millis(40));
        }
        let (w, h) = (screen.width() as i32, screen.height() as i32);
        let rect = IRect::new((n as i32 * 5) % (w - 7), (n as i32 * 3) % (h - 5), (n as i32 * 5) % (w - 7) + 6, (n as i32 * 3) % (h - 5) + 4);
        painted(screen, rect, n);
        g.put_screen(g.front, screen);
        g.pending = both(&g.pending, &Some(vec![rect]));
    }

    /// What the simulated panel shows (or will at the flip on its way),
    /// checked to be the frame drawn whole.
    fn on_the_panel(g: &mut Gpu, how: &str) -> Vec<u8> {
        let Some(Panel { size, bufs: Bufs::Sim { bufs, shown, queued, .. }, .. }) = g.panel.as_ref() else { panic!("{how}: no panel") };
        let (size, t) = (*size, bufs[queued.or(*shown).expect("drawn")].0);
        let got = target_pixels(g, t);
        assert!(got == g.present_into(g.shown(), None, size, false, (0, 0), false), "{how}: not the frame drawn whole");
        got
    }

    // On a panel whose flips complete at its vertical blanks, a frame
    // drawn into buffers of our own is the frame drawn whole, as one
    // through a GBM surface's buffers is, and a frame drawn after the
    // flip before completed draws less of the panel (two frames' changes,
    // not three); a buffer that sat out frames is not drawn whole. The
    // log says which.
    #[test]
    fn buffers_of_our_own_draw_less_of_the_panel() {
        let (w, h) = (40, 30);
        let mut shares = Vec::new();
        for pool in [false, true] {
            let Some(mut d) = kms::Display::flipping(w, h) else { return };
            let mut g = match Gpu::simulated_as(&d, w, h, true, pool) {
                Ok(g) => g,
                Err(e) => return eprintln!("no GPU ({e}): skipped"),
            };
            let says = if pool { "own buffers yes, " } else { "own buffers no (PHONE_PAINT_GPU_POOL=0), " };
            assert!(g.present_caps().starts_with(says), "{}", g.present_caps());
            let mut screen = pic(w, h, 1);
            let mut drew = Vec::new();
            for n in 0..12u32 {
                next_frame(&mut g, &mut screen, n);
                let before = g.drew.presented;
                g.show(&mut d, g.shown(), None).unwrap();
                drew.push(g.drew.presented - before);
                on_the_panel(&mut g, &format!("pool {pool}, frame {n}"));
            }
            shares.push(drew);
        }
        let (surface, own) = (&shares[0], &shares[1]);
        for n in (4..12).step_by(2) {
            assert!(own[n] < surface[n], "frame {n} after the flip before: drew {:.3} of the panel, a GBM surface {:.3}", own[n], surface[n]);
        }
        // Whole: the first two and the third buffer's first; whether an
        // odd frame finds the flip before still on its way is the
        // machine's timing.
        assert!(own.iter().filter(|&&s| s == 1.0).count() <= 3, "{own:?} against {surface:?}");
        assert!(gpu(8, 8).is_none_or(|g| g.present_caps().starts_with("own buffers no (no panel), ")));
    }

    // The panel off, buffers of our own but the one it comes back on with
    // (the one flipped to last, here while its flip is on its way) go and
    // are uncounted; the first frame back on makes them again, drawn
    // whole. The panel shows the frames drawn whole, those of a run whose
    // panel stayed on, byte for byte.
    #[test]
    fn buffers_of_our_own_go_while_the_panel_is_off() {
        let (w, h) = (40, 30);
        let buffer = (w * h * 4) as usize;
        let of = |g: &Gpu, who: &str| g.held().iter().find(|(w, _)| *w == who).map_or(0, |(_, b)| *b);
        let sim = |g: &Gpu| match g.panel.as_ref() {
            Some(Panel { bufs: Bufs::Sim { bufs, shown, queued, .. }, .. }) => (bufs.len(), *shown, *queued),
            _ => panic!("no simulated panel"),
        };
        let mut runs = Vec::new();
        for off in [false, true] {
            let Some(mut d) = kms::Display::flipping(w, h) else { return };
            let mut g = match Gpu::simulated_as(&d, w, h, true, true) {
                Ok(g) => g,
                Err(e) => return eprintln!("no GPU ({e}): skipped"),
            };
            let mut screen = pic(w, h, 1);
            let mut frames = Vec::new();
            let mut lit = (0, 0);
            for n in 0..10u32 {
                if off && n == 5 {
                    lit = (g.mem.bytes(), g.mem.textures.n);
                    let (_, _, queued) = sim(&g);
                    assert!(queued.is_some(), "the flip to the last frame is on its way");
                    let last = frames.last().cloned().expect("a frame shown");
                    d.power(false).unwrap();
                    g.release(Some(&mut d));
                    assert_eq!((g.mem.bytes(), g.mem.textures.n, of(&g, "panel")), (lit.0 - 2 * buffer, lit.1 - 2, buffer), "the panel off: {:?}", g.held());
                    assert_eq!(g.mem.released, (1, 2 * buffer));
                    assert_eq!(sim(&g), (1, Some(0), None));
                    assert!(on_the_panel(&mut g, "kept") == last, "the buffer kept is not the one flipped to last");
                    d.power(true).unwrap();
                }
                next_frame(&mut g, &mut screen, n);
                let before = g.drew.presented;
                g.show(&mut d, g.shown(), None).unwrap();
                frames.push(on_the_panel(&mut g, &format!("off {off}, frame {n}")));
                if off && n == 5 {
                    assert_eq!((g.mem.bytes(), g.mem.textures.n, of(&g, "panel"), sim(&g).0), (lit.0, lit.1, 3 * buffer, POOL_BUFFERS), "back on: {:?}", g.held());
                    assert_eq!(g.drew.presented - before, 1.0, "the first frame back on, into a buffer made again");
                }
            }
            runs.push(frames);
        }
        assert!(runs[0] == runs[1], "the frames differ from those of a panel that stayed on");
    }

    // A buffer of our own failing after start (its flip refused, here on
    // purpose: PHONE_PAINT_GPU_POOL_FAIL) hands the panel to a GBM
    // surface, as one failing at start does: the frame goes through it,
    // every frame is the frame drawn whole, the buffers of our own are let
    // go of and the log's line says why. An error then (here
    // PHONE_PAINT_GPU_FAIL) goes up, to the CPU path (main.rs).
    #[test]
    fn a_failing_buffer_of_our_own_hands_the_panel_to_a_surface() {
        let (w, h) = (40, 30);
        let buffer = (w * h * 4) as usize;
        let Some(mut d) = kms::Display::flipping(w, h) else { return };
        let mut g = match Gpu::simulated_as(&d, w, h, true, true) {
            Ok(g) => g,
            Err(e) => return eprintln!("no GPU ({e}): skipped"),
        };
        (g.own_fail, g.fail) = (Fail::parse("PHONE_PAINT_GPU_POOL_FAIL", Some("4")), Fail::parse("PHONE_PAINT_GPU_FAIL", Some("9")));
        let start = (g.mem.bytes(), g.mem.textures.n);
        let mut screen = pic(w, h, 1);
        for n in 0..8u32 {
            next_frame(&mut g, &mut screen, n);
            g.show(&mut d, g.shown(), None).unwrap_or_else(|e| panic!("frame {n}: {e}"));
            on_the_panel(&mut g, &format!("frame {n}"));
            let Some(Panel { bufs: Bufs::Sim { bufs, pool, .. }, .. }) = g.panel.as_ref() else { panic!("no panel") };
            assert_eq!((*pool, bufs.len()), if n < 3 { (true, POOL_BUFFERS) } else { (false, SIM_BUFFERS) }, "frame {n}");
        }
        assert!(g.present_caps().starts_with("own buffers no (failing on purpose at frame 4 (PHONE_PAINT_GPU_POOL_FAIL)), "), "{}", g.present_caps());
        assert_eq!((g.mem.bytes(), g.mem.textures.n), (start.0 + buffer, start.1 + 1), "{:?}", g.held());
        assert_eq!(g.show(&mut d, g.shown(), None), Err("failing on purpose at frame 9 (PHONE_PAINT_GPU_FAIL)".to_string()));
    }

    // A framebuffer drawing into an EGLImage, as into a GBM buffer of our
    // own, holds what is drawn as a texture does: the present pass into it
    // is the one into a texture (rows from the top, `up` false). The image
    // here is of a texture (EGL_KHR_gl_texture_2D_image): this machine's
    // GPU makes no GBM buffers.
    #[test]
    fn an_eglimage_framebuffer_is_drawn_as_a_texture() {
        let (w, h) = (40, 30);
        let Some(mut g) = gpu(w, h) else { return };
        let exts = g.egl.query_string(Some(g.dpy), egl::EXTENSIONS).map(|s| s.to_string_lossy().into_owned()).unwrap_or_default();
        let f = g.egl.get_proc_address("glEGLImageTargetRenderbufferStorageOES");
        let (true, Some(f)) = (exts.split_whitespace().any(|x| x == "EGL_KHR_gl_texture_2D_image"), f) else {
            return eprintln!("no EGLImages of textures: skipped");
        };
        // SAFETY: GL_OES_EGL_image's signature.
        let f: ImageTarget = unsafe { std::mem::transmute::<extern "system" fn(), ImageTarget>(f) };
        g.put_screen(0, &pic(w, h, 1));
        for (turned, origin, size) in [(false, (5, 8), (50, 40)), (true, (0, 0), (h, w))] {
            // SAFETY: GL calls on the current context; the image is of a
            // complete texture of it (EGL_GL_TEXTURE_2D_KHR), let go of here.
            unsafe {
                let t = target(&g.gl, size.0, size.1).unwrap();
                let buffer = egl::ClientBuffer::from_ptr(t.tex.id.0.get() as usize as *mut c_void);
                let image = g.egl.create_image(g.dpy, g.ctx, 0x30B1, buffer, &[egl::ATTRIB_NONE]).unwrap();
                let (rb, fb) = image_target(&g.gl, f, image, size).unwrap();
                g.bind(Some(fb), size.0, size.1);
                g.draw_present(g.pic(Pic::Screen(0)), None, size, turned, origin, false, None).unwrap();
                g.gl.finish();
                let got = target_pixels(&g, t);
                assert!(got == g.present_into(Pic::Screen(0), None, size, turned, origin, false), "turned {turned}, origin {origin:?}");
                g.gl.delete_framebuffer(fb);
                g.gl.delete_renderbuffer(rb);
                g.egl.destroy_image(g.dpy, image).unwrap();
                g.gl.delete_framebuffer(t.fb);
                g.gl.delete_texture(t.tex.id);
            }
        }
    }
}
