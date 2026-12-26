//! Media surfaces (feature "shm"): the shell hands over shared memory, one
//! memfd per media stream, on the side channel (a socket it passes as a
//! file descriptor at start). mediad writes the frames there; a frame names
//! the surface and the pixels never travel through the shell.
//!
//! A frame that stops naming a surface is followed by {"t":"drop","id"}
//! (no descriptor): the mapping goes, so photo thumbnails scrolled away
//! cost nothing.
//!
//! Layout as media/surface.go writes it: a 32-byte header ("PHSURF1\0",
//! width, height, latest slot, the two slots' frame numbers, little
//! endian), then two slots of width × height × 3 bytes of RGB. Laid out
//! for a GPU to import (feature "dmabuf", media/dmabuf.go,
//! 23-renderer-protocol.md §4.3): a 44-byte header ("PHSURF2\0", the same
//! words, then the rows' stride, the two slots' offsets and the format
//! XB24), two slots of height rows of stride bytes, 4 bytes a pixel (R,
//! G, B, unused), handed over with a dmabuf of each slot.
//!
//! A web page's frames may come in the buffers its web process drew them
//! into (feature "handover", 23-renderer-protocol.md §4.4): each a dmabuf
//! handed over once, {"t":"buffer","id","buf",...} naming its surface and
//! its number, the frame naming the buffer it is in; {"t":"drop","id",
//! "buf"} lets one go, and a surface dropped takes its buffers with it.

use std::collections::HashMap;
use std::os::fd::{AsFd, AsRawFd, BorrowedFd, FromRawFd, OwnedFd};
use std::sync::atomic::{AtomicI32, AtomicU32, AtomicU64, Ordering};
use std::sync::{Mutex, OnceLock};
use std::time::{Duration, Instant};

use serde::Deserialize;

const MAGIC: &[u8; 8] = b"PHSURF1\0";
const MAGIC_X: &[u8; 8] = b"PHSURF2\0";
const HEADER: usize = 32;
const HEADER_X: usize = 44;
// MAX_SIDE bounds a side as media/surface.go's surfaceSide does, so the
// size computed from it cannot overflow.
const MAX_SIDE: u32 = 1 << 15;
/// DRM_FORMAT_XBGR8888: its code in a PHSURF2 header, its name in the
/// side channel's message.
pub const XB24: u32 = u32::from_le_bytes(*b"XB24");
const FORMAT_X: &str = "XB24";
/// The longest row a PHSURF2 header may give (media/surface.go's layoutOf).
const STRIDE_MAX: u64 = 4 * MAX_SIDE as u64 + 256;
/// DRM_FORMAT_XRGB8888: a web page's buffer's pixels (B, G, R, unused in
/// memory), its name in the side channel's message.
pub const XR24: u32 = u32::from_le_bytes(*b"XR24");
const FORMAT_WEB: &str = "XR24";
/// The most buffers a surface holds (the Shell keeps at most 8 a view).
const BUFFERS_MAX: usize = 8;

/// Where a surface's two slots are: w × h pixels of bpp bytes (3: RGB,
/// 4: XB24) in rows stride bytes apart, from off.
#[derive(Clone, Copy, Debug, PartialEq)]
struct Layout {
    w: u32,
    h: u32,
    bpp: usize,
    stride: usize,
    off: [usize; 2],
}

impl Layout {
    fn slot(&self) -> usize {
        self.stride * self.h as usize
    }

    fn end(&self) -> usize {
        self.off[1] + self.slot()
    }
}

/// The layout a surface's header (head: its first bytes) gives in a file
/// of size bytes, checked as media/surface.go's layoutOf checks it: the
/// slots after the header, apart and inside the file, a PHSURF2's rows at
/// least 4 bytes a pixel in whole words, its format XB24.
fn layout_of(head: &[u8], size: u64) -> Option<Layout> {
    if head.len() < 16 {
        return None;
    }
    let word = |at: usize| u64::from(u32::from_le_bytes(head[at..at + 4].try_into().unwrap()));
    let (w, h) = (word(8), word(12));
    if w > u64::from(MAX_SIDE) || h > u64::from(MAX_SIDE) {
        return None;
    }
    let (w32, h32) = (w as u32, h as u32);
    if head[..8] == *MAGIC {
        let slot = w * h * 3;
        return (HEADER as u64 + 2 * slot <= size).then_some(Layout { w: w32, h: h32, bpp: 3, stride: (w * 3) as usize, off: [HEADER, HEADER + slot as usize] });
    }
    if head[..8] != *MAGIC_X || head.len() < HEADER_X {
        return None;
    }
    let (stride, off0, off1) = (word(28), word(32), word(36));
    let ok = word(40) == u64::from(XB24) && stride >= 4 * w && stride % 4 == 0 && stride <= STRIDE_MAX && off0 >= HEADER_X as u64 && off1 >= off0 + stride * h && off1 + stride * h <= size;
    ok.then_some(Layout { w: w32, h: h32, bpp: 4, stride: stride as usize, off: [off0 as usize, off1 as usize] })
}

struct Surface {
    base: usize, // the mapping's address (read-only, shared), layout.end() bytes
    layout: Layout,
    /// The slots' dmabufs, for the GPU to import.
    dmabufs: Option<[OwnedFd; 2]>,
    /// Which surface registered this is (`Info`).
    gen: u64,
}

impl std::ops::Drop for Surface {
    fn drop(&mut self) {
        // SAFETY: mapped in register, unmapped once.
        unsafe { libc::munmap(self.base as *mut _, self.layout.end()) };
    }
}

fn table() -> &'static Mutex<HashMap<String, Surface>> {
    static T: OnceLock<Mutex<HashMap<String, Surface>>> = OnceLock::new();
    T.get_or_init(Default::default)
}

static GEN: AtomicU64 = AtomicU64::new(1);

#[derive(Deserialize)]
struct Hello {
    t: String,
    id: String,
    w: u32,
    h: u32,
    /// XB24 for a surface laid out for import; none for RGB; XR24 for a
    /// web page's buffer.
    #[serde(default)]
    format: String,
    /// A web page's buffer: its number, and where its frame is in it.
    #[serde(default)]
    buf: u32,
    #[serde(default)]
    stride: u64,
    #[serde(default)]
    offset: u64,
    #[serde(default)]
    size: u64,
    #[serde(default)]
    modifier: u64,
}

/// A web page's buffer (feature "handover"): a dmabuf whose first w × h
/// pixels, in rows stride bytes apart from offset, are the frame drawn
/// into it; of a DRM modifier (the GPU imports it so; the CPU reads only
/// a linear one); which one registered this is (gen, as Surface's); its
/// mapping (the CPU's, read-only, made at its first read; 0: none yet)
/// and that mapping's bytes; whether why the CPU could not read it was
/// said.
struct Buffer {
    fd: OwnedFd,
    w: u32,
    h: u32,
    offset: usize,
    stride: usize,
    modifier: u64,
    gen: u64,
    base: usize,
    len: usize,
    said: bool,
}

impl std::ops::Drop for Buffer {
    fn drop(&mut self) {
        if self.base != 0 {
            // SAFETY: mapped in read_buffer, unmapped once.
            unsafe { libc::munmap(self.base as *mut _, self.len) };
        }
    }
}

/// The web pages' buffers by surface and number.
fn buffers() -> &'static Mutex<HashMap<(String, u32), Buffer>> {
    static T: OnceLock<Mutex<HashMap<(String, u32), Buffer>>> = OnceLock::new();
    T.get_or_init(Default::default)
}

/// Of a web page whose handed-over frames the CPU copied (read_buffer):
/// how many, their time all told and the longest; said now and then.
#[derive(Default)]
struct Copies {
    n: u64,
    all: Duration,
    most: Duration,
}

fn copies() -> &'static Mutex<HashMap<String, Copies>> {
    static C: OnceLock<Mutex<HashMap<String, Copies>>> = OnceLock::new();
    C.get_or_init(Default::default)
}

static SIDE: AtomicI32 = AtomicI32::new(-1);

// Held while messages are taken off the side channel and registered, so a
// pump finds each one either still queued or registered.
fn reading() -> &'static Mutex<()> {
    static R: OnceLock<Mutex<()>> = OnceLock::new();
    R.get_or_init(Default::default)
}

/// Receives surfaces on fd until the shell closes the channel.
pub fn listen(fd: i32) {
    SIDE.store(fd, Ordering::Release);
    std::thread::spawn(move || loop {
        let mut p = libc::pollfd { fd, events: libc::POLLIN, revents: 0 };
        // SAFETY: one pollfd, alive for the call.
        if unsafe { libc::poll(&mut p, 1, -1) } < 0 {
            if std::io::Error::last_os_error().kind() == std::io::ErrorKind::Interrupted {
                continue;
            }
            return;
        }
        if !drain(fd) {
            return;
        }
    });
}

/// Registers what the side channel holds now: a frame names a surface
/// that is not registered yet. The shell sends a surface before the first
/// frame that names it, so it is queued there or being registered; without
/// this the frame (or a snapshot right after it) shows the tile without it,
/// and nothing draws it again.
fn pump() {
    let fd = SIDE.load(Ordering::Acquire);
    if fd >= 0 {
        drain(fd);
    }
}

// drain takes every message queued on fd; false once the shell closed it.
fn drain(fd: i32) -> bool {
    let _g = reading().lock().unwrap();
    loop {
        match recv(fd) {
            Recv::Msg(msg, fds) if fds.is_empty() => drop_surface(&msg),
            // SAFETY: the descriptors the message carried, this process's now.
            Recv::Msg(msg, fds) => register(&msg, fds.into_iter().map(|f| unsafe { OwnedFd::from_raw_fd(f) }).collect()),
            Recv::Empty => return true,
            Recv::Closed => return false,
        }
    }
}

enum Recv {
    // Every descriptor the message carried, to keep or close.
    Msg(Vec<u8>, Vec<i32>),
    Empty,
    Closed,
}

fn recv(fd: i32) -> Recv {
    let mut buf = [0u8; 512];
    let mut ctl = [0u64; 8];
    let mut iov = libc::iovec { iov_base: buf.as_mut_ptr().cast(), iov_len: buf.len() };
    // SAFETY: msghdr points at the buffers above, alive for the call.
    unsafe {
        let mut m: libc::msghdr = std::mem::zeroed();
        m.msg_iov = &mut iov;
        m.msg_iovlen = 1;
        m.msg_control = ctl.as_mut_ptr().cast();
        m.msg_controllen = std::mem::size_of_val(&ctl) as _;
        let n = loop {
            let n = libc::recvmsg(fd, &mut m, libc::MSG_CMSG_CLOEXEC | libc::MSG_DONTWAIT);
            if n >= 0 {
                break n;
            }
            match std::io::Error::last_os_error().kind() {
                std::io::ErrorKind::Interrupted => continue,
                std::io::ErrorKind::WouldBlock => return Recv::Empty,
                _ => return Recv::Closed,
            }
        };
        if n == 0 {
            return Recv::Closed;
        }
        let mut got = Vec::new();
        let mut c = libc::CMSG_FIRSTHDR(&m);
        while !c.is_null() {
            if (*c).cmsg_level == libc::SOL_SOCKET && (*c).cmsg_type == libc::SCM_RIGHTS {
                let n = ((*c).cmsg_len as usize - libc::CMSG_LEN(0) as usize) / std::mem::size_of::<i32>();
                for i in 0..n {
                    got.push(std::ptr::read_unaligned((libc::CMSG_DATA(c) as *const i32).add(i)));
                }
            }
            c = libc::CMSG_NXTHDR(&m, c);
        }
        Recv::Msg(buf[..n as usize].to_vec(), got)
    }
}

/// Registers the surface a message hands over: its shared memory, and for
/// one laid out for import the two slots' dmabufs after it. Every
/// descriptor not kept is closed.
fn register(msg: &[u8], mut fds: Vec<OwnedFd>) {
    let Ok(h) = serde_json::from_slice::<Hello>(msg) else { return };
    if h.t == "buffer" {
        if let Err(e) = register_buffer(&h, fds) {
            eprintln!("phone-paint: {}: buffer {} refused: {e}", h.id, h.buf);
        }
        return;
    }
    let x = h.format == FORMAT_X;
    if h.t != "surface" || h.w > MAX_SIDE || h.h > MAX_SIDE || !(h.format.is_empty() || x) || !(fds.len() == 1 || x && fds.len() == 3) {
        return;
    }
    let dmabufs = fds.split_off(1);
    let Some((base, layout)) = map(&h, fds[0].as_fd()) else { return };
    drop(fds);
    let dmabufs = <[OwnedFd; 2]>::try_from(dmabufs).ok().and_then(|d| match d.iter().try_for_each(|f| dmabuf_of(f.as_fd(), layout.slot(), "a slot's")) {
        Ok(()) => Some(d),
        Err(e) => {
            eprintln!("phone-paint: surface {}: {e}; its frames are uploaded", h.id);
            None
        }
    });
    let s = Surface { base, layout, dmabufs, gen: GEN.fetch_add(1, Ordering::Relaxed) };
    table().lock().unwrap().insert(h.id, s);
}

/// Registers the web page's buffer a message hands over, checked as the
/// Shell checks one (media/dmabuf.go's CheckBuffer): one descriptor, a
/// dmabuf of at least the size said, XR24, the frame's rows inside it.
fn register_buffer(h: &Hello, mut fds: Vec<OwnedFd>) -> Result<(), String> {
    if fds.len() != 1 {
        return Err(format!("{} descriptors", fds.len()));
    }
    if h.format != FORMAT_WEB {
        return Err(format!("format {:?}", h.format));
    }
    let need = buffer_bytes(h).ok_or_else(|| format!("{}x{} in rows of {} bytes from {} is not inside its {} bytes", h.w, h.h, h.stride, h.offset, h.size))?;
    let fd = fds.pop().unwrap();
    dmabuf_of(fd.as_fd(), h.size as usize, "its")?;
    keep_buffer(h, fd, need)
}

/// The bytes from a buffer's start to its frame's last pixel's end, where
/// the frame (w × h, 4 bytes a pixel, rows stride bytes apart from
/// offset) is inside its size; buffer 0 is none.
fn buffer_bytes(h: &Hello) -> Option<usize> {
    let (w, ht) = (u64::from(h.w), u64::from(h.h));
    if h.buf == 0 || h.w == 0 || h.h == 0 || h.w > MAX_SIDE || h.h > MAX_SIDE || h.stride < 4 * w || h.stride > STRIDE_MAX || h.size > isize::MAX as u64 {
        return None;
    }
    let end = h.offset.checked_add(h.stride * (ht - 1) + 4 * w)?;
    (end <= h.size).then_some(end as usize)
}

/// Keeps buffer h.buf of surface h.id in fd, need bytes of it read for a
/// frame, in place of any it had under that number.
fn keep_buffer(h: &Hello, fd: OwnedFd, need: usize) -> Result<(), String> {
    let mut t = buffers().lock().unwrap();
    let key = (h.id.clone(), h.buf);
    if !t.contains_key(&key) && t.keys().filter(|(id, _)| *id == h.id).count() >= BUFFERS_MAX {
        return Err(format!("the surface holds {BUFFERS_MAX}"));
    }
    let b = Buffer { fd, w: h.w, h: h.h, offset: h.offset as usize, stride: h.stride as usize, modifier: h.modifier, gen: GEN.fetch_add(1, Ordering::Relaxed), base: 0, len: need, said: false };
    t.insert(key, b);
    Ok(())
}

/// Maps the surface fd holds, read-only, once it is checked as the shell
/// checks one (23-renderer-protocol.md §4.2): its size sealed, its header
/// the hello's size and kind, its slots inside it. The size is sealed, so
/// the mapping stays valid after the fd is closed.
fn map(h: &Hello, fd: BorrowedFd) -> Option<(usize, Layout)> {
    let fd = fd.as_raw_fd();
    // SAFETY: fstat, fcntl and pread into buffers alive for the calls; a
    // fresh shared mapping, only read.
    unsafe {
        let mut st: libc::stat = std::mem::zeroed();
        if libc::fstat(fd, &mut st) != 0 {
            return None;
        }
        // Its maker could shrink an unsealed one under the mapping: SIGBUS.
        let seals = libc::fcntl(fd, libc::F_GET_SEALS);
        if seals < 0 || seals & libc::F_SEAL_SHRINK == 0 {
            eprintln!("phone-paint: surface {}: its size is not sealed, not shown", h.id);
            return None;
        }
        let mut head = [0u8; HEADER_X];
        let n = libc::pread(fd, head.as_mut_ptr().cast(), HEADER_X, 0);
        let l = layout_of(&head[..n.max(0) as usize], st.st_size as u64)?;
        if (l.w, l.h) != (h.w, h.h) || (l.bpp == 4) != (h.format == FORMAT_X) {
            return None;
        }
        let p = libc::mmap(std::ptr::null_mut(), l.end(), libc::PROT_READ, libc::MAP_SHARED, fd, 0);
        (p != libc::MAP_FAILED).then_some((p as usize, l))
    }
}

/// Whether fd is a dmabuf (its file system's DMA_BUF_MAGIC) of at least
/// slot bytes: what the GPU may import as a slot (whose: "a slot's") or
/// a web page's buffer ("its").
fn dmabuf_of(fd: BorrowedFd, slot: usize, whose: &str) -> Result<(), String> {
    // SAFETY: fstatfs into a struct alive for the call; lseek only moves
    // the offset of a descriptor nothing reads from.
    unsafe {
        let mut fs: libc::statfs = std::mem::zeroed();
        if libc::fstatfs(fd.as_raw_fd(), &mut fs) != 0 {
            return Err(format!("fstatfs: {}", std::io::Error::last_os_error()));
        }
        // DMA_BUF_MAGIC (linux/magic.h).
        if fs.f_type != 0x444d_4142 {
            return Err(format!("{whose} descriptor is not a dmabuf"));
        }
        let size = libc::lseek(fd.as_raw_fd(), 0, libc::SEEK_END);
        if size < slot as libc::off_t {
            return Err(format!("{whose} dmabuf has {size} bytes, not {slot}"));
        }
    }
    Ok(())
}

#[derive(Deserialize)]
struct Drop {
    t: String,
    id: String,
    /// A web page's buffer only.
    #[serde(default)]
    buf: u32,
}

fn drop_surface(msg: &[u8]) {
    let Ok(d) = serde_json::from_slice::<Drop>(msg) else { return };
    if d.t != "drop" {
        return;
    }
    if d.buf != 0 {
        buffers().lock().unwrap().remove(&(d.id, d.buf));
        return;
    }
    table().lock().unwrap().remove(&d.id);
    buffers().lock().unwrap().retain(|(id, _), _| *id != d.id);
    copies().lock().unwrap().remove(&d.id);
}

/// The newest complete frame of the surface a frame names, registering
/// what the side channel holds first if it is not registered yet.
pub fn get(id: &str) -> Option<(u32, u32, Vec<u8>)> {
    rgb(id).or_else(|| {
        pump();
        rgb(id)
    })
}

/// The newest complete frame of a surface: width, height, RGB.
pub fn rgb(id: &str) -> Option<(u32, u32, Vec<u8>)> {
    let mut out = None;
    view(id, |r| out = Some((r.w, r.h, r.rgb())))?;
    out
}

/// A surface's size, registering what the side channel holds first if it
/// is not registered yet.
pub fn size(id: &str) -> Option<(u32, u32)> {
    let of = || table().lock().unwrap().get(id).map(|s| (s.layout.w, s.layout.h));
    of().or_else(|| {
        pump();
        of()
    })
}

/// A frame where it is: w × h pixels of bpp bytes (3: RGB; 4: R, G, B and
/// one unused) in rows stride bytes apart, h of them in px.
pub struct Rows<'a> {
    pub w: u32,
    pub h: u32,
    pub bpp: usize,
    pub stride: usize,
    pub px: &'a [u8],
}

impl Rows<'_> {
    /// Its pixels as RGB, w × h × 3 bytes.
    pub fn rgb(&self) -> Vec<u8> {
        let row = self.w as usize * self.bpp;
        if self.bpp == 3 && self.stride == row || row == 0 {
            return self.px[..row * self.h as usize].to_vec();
        }
        let mut out = Vec::with_capacity(self.w as usize * self.h as usize * 3);
        for r in self.px.chunks(self.stride) {
            r[..row].chunks_exact(self.bpp).for_each(|p| out.extend_from_slice(&p[..3]));
        }
        out
    }
}

/// Calls f with the newest frame of a surface where it is (to read, not
/// keep) until f read one whole, the writer not having written its slot
/// meanwhile; returns its frame number, None without the surface or a
/// whole frame in three tries.
pub fn view(id: &str, mut f: impl FnMut(&Rows)) -> Option<u32> {
    let t = table().lock().unwrap();
    let s = t.get(id)?;
    let l = s.layout;
    // SAFETY: the header's words are inside the mapping.
    let word = |at: usize| unsafe { &*((s.base + at) as *const AtomicU32) };
    for _ in 0..3 {
        let slot = (word(16).load(Ordering::Acquire) & 1) as usize;
        let seq = word(20 + 4 * slot).load(Ordering::Acquire);
        // SAFETY: the slot is inside the mapping, whose size was checked.
        let px = unsafe { std::slice::from_raw_parts((s.base + l.off[slot]) as *const u8, l.slot()) };
        f(&Rows { w: l.w, h: l.h, bpp: l.bpp, stride: l.stride, px });
        if word(20 + 4 * slot).load(Ordering::Acquire) == seq {
            return Some(seq);
        }
    }
    None
}

/// Of a registered surface: which one it is (each registered gets a
/// number of its own, so what the GPU made of one replaced under the same
/// name is made again), its pixels' bytes (3 or 4) and whether its slots'
/// dmabufs came with it.
#[derive(Clone, Copy, Debug, PartialEq)]
pub struct Info {
    pub gen: u64,
    pub bpp: usize,
    pub dmabufs: bool,
}

pub fn info(id: &str) -> Option<Info> {
    table().lock().unwrap().get(id).map(|s| Info { gen: s.gen, bpp: s.layout.bpp, dmabufs: s.dmabufs.is_some() })
}

/// Which registration of a surface is the newest (`Info`'s gen), what the
/// shell sent before the frame now drawn registered first: a surface handed
/// over again under its name (the browser's next view, a web process
/// started anew) counts its frames from 1 again.
pub fn gen(id: &str) -> Option<u64> {
    pump();
    info(id).map(|i| i.gen)
}

/// Calls f with a surface's slots' dmabufs (to import, not keep), its
/// size and rows' stride, while it stays registered.
pub fn with_dmabufs<T>(id: &str, f: impl FnOnce([BorrowedFd; 2], (u32, u32), usize) -> T) -> Option<T> {
    let t = table().lock().unwrap();
    let s = t.get(id)?;
    let [a, b] = s.dmabufs.as_ref()?;
    Some(f([a.as_fd(), b.as_fd()], (s.layout.w, s.layout.h), s.layout.stride))
}

/// The slot holding a surface's newest frame, and its number. The writer
/// writes the other slot (and, laid out for import, syncs the slot's
/// dmabuf around its writes, which waits for the GPU's reads of it), so
/// this one stays whole until a second frame after it.
pub fn latest(id: &str) -> Option<(usize, u32)> {
    let t = table().lock().unwrap();
    let s = t.get(id)?;
    // SAFETY: the header's words are inside the mapping.
    let word = |at: usize| unsafe { &*((s.base + at) as *const AtomicU32) };
    let slot = (word(16).load(Ordering::Acquire) & 1) as usize;
    Some((slot, word(20 + 4 * slot).load(Ordering::Acquire)))
}

/// Of a web page's buffer: its frame's size, where the frame is in it
/// (offset, rows' stride), its DRM modifier, and which one registered
/// this is (gen: one replaced under its number is imported anew).
#[derive(Clone, Copy, Debug, PartialEq)]
pub struct BufInfo {
    pub w: u32,
    pub h: u32,
    pub offset: usize,
    pub stride: usize,
    pub modifier: u64,
    pub gen: u64,
}

/// Whether surface id's buffer buf is registered, after registering what
/// the side channel holds if it is not yet (the Shell sends a buffer
/// before the first frame naming it).
fn buffer_there(key: &(String, u32)) -> bool {
    if buffers().lock().unwrap().contains_key(key) {
        return true;
    }
    pump();
    buffers().lock().unwrap().contains_key(key)
}

/// Calls f with a web page's buffer buf of surface id (to import, not
/// keep) and what it holds.
pub fn with_buffer<T>(id: &str, buf: u32, f: impl FnOnce(BorrowedFd, BufInfo) -> T) -> Option<T> {
    let key = (id.to_string(), buf);
    if !buffer_there(&key) {
        return None;
    }
    let t = buffers().lock().unwrap();
    let b = t.get(&key)?;
    Some(f(b.fd.as_fd(), BufInfo { w: b.w, h: b.h, offset: b.offset, stride: b.stride, modifier: b.modifier, gen: b.gen }))
}

/// Which registration a web page's buffer is (BufInfo's gen); None once
/// the Shell let go of it.
pub fn buffer_gen(id: &str, buf: u32) -> Option<u64> {
    buffers().lock().unwrap().get(&(id.to_string(), buf)).map(|b| b.gen)
}

/// The frame in a web page's buffer buf of surface id: width, height and
/// RGB, copied out of it on the CPU (read_buffer); None where it is not
/// registered or cannot be read (said once a buffer). The copies' time
/// is said at the 1st, 10th, 100th and every 1000th of a surface.
pub fn buffer_rgb(id: &str, buf: u32) -> Option<(u32, u32, Vec<u8>)> {
    let key = (id.to_string(), buf);
    if !buffer_there(&key) {
        return None;
    }
    let mut t = buffers().lock().unwrap();
    let b = t.get_mut(&key)?;
    let (w, h) = (b.w, b.h);
    let (px, took) = match read_buffer(b) {
        Ok(got) => got,
        Err(e) => {
            if !std::mem::replace(&mut b.said, true) {
                eprintln!("phone-paint: {id}: buffer {buf}: {e}; its frames not shown");
            }
            return None;
        }
    };
    drop(t);
    let mut seen = copies().lock().unwrap();
    let c = seen.entry(id.to_string()).or_default();
    (c.n, c.all, c.most) = (c.n + 1, c.all + took, c.most.max(took));
    if matches!(c.n, 1 | 10 | 100) || c.n.is_multiple_of(1000) {
        let ms = |d: Duration| d.as_secs_f64() * 1000.0;
        eprintln!("phone-paint: {id}: {} handed-over frames copied, {:.2} ms a frame, at most {:.2} ({w}x{h}, read between DMA_BUF_IOCTL_SYNC's start and end)", c.n, ms(c.all) / c.n as f64, ms(c.most));
    }
    Some((w, h, px))
}

/// DMA_BUF_IOCTL_SYNC (_IOW('b', 0, struct dma_buf_sync)) and its flags.
const DMA_BUF_IOCTL_SYNC: libc::c_ulong = 0x4008_6200;
const SYNC_READ: u64 = 1;
const SYNC_START: u64 = 0;
const SYNC_END: u64 = 4;

fn dma_sync(fd: BorrowedFd, flags: u64) -> Result<(), String> {
    loop {
        // SAFETY: the ioctl reads struct dma_buf_sync {u64 flags}, alive for the call.
        if unsafe { libc::ioctl(fd.as_raw_fd(), DMA_BUF_IOCTL_SYNC as _, &flags) } == 0 {
            return Ok(());
        }
        let e = std::io::Error::last_os_error();
        if !matches!(e.raw_os_error(), Some(libc::EINTR | libc::EAGAIN)) {
            return Err(format!("DMA_BUF_IOCTL_SYNC: {e}"));
        }
    }
}

/// A linear buffer's frame as RGB (its pixels B, G, R, unused), read
/// between DMA_BUF_IOCTL_SYNC's start, which waits for the GPU's writes
/// to it, and end; mapped the first time. The time from the start to the
/// end with it.
fn read_buffer(b: &mut Buffer) -> Result<(Vec<u8>, Duration), String> {
    if b.modifier != 0 {
        return Err(format!("modifier {:#x}, not linear: the CPU reads none", b.modifier));
    }
    if b.base == 0 {
        // SAFETY: a fresh shared mapping of len bytes of the dmabuf, only
        // read; register_buffer checked it has as many.
        let p = unsafe { libc::mmap(std::ptr::null_mut(), b.len, libc::PROT_READ, libc::MAP_SHARED, b.fd.as_raw_fd(), 0) };
        if p == libc::MAP_FAILED {
            return Err(format!("mmap: {}", std::io::Error::last_os_error()));
        }
        b.base = p as usize;
    }
    let start = Instant::now();
    dma_sync(b.fd.as_fd(), SYNC_START | SYNC_READ)?;
    let (w, row) = (b.w as usize, b.w as usize * 4);
    let mut out = vec![0u8; w * b.h as usize * 3];
    for (y, to) in out.chunks_exact_mut(w * 3).enumerate() {
        // SAFETY: the frame's rows are inside the mapping (buffer_bytes).
        let px = unsafe { std::slice::from_raw_parts((b.base + b.offset + y * b.stride) as *const u8, row) };
        for (d, s) in to.as_chunks_mut::<3>().0.iter_mut().zip(px.as_chunks::<4>().0) {
            d.copy_from_slice(&[s[2], s[1], s[0]]);
        }
    }
    dma_sync(b.fd.as_fd(), SYNC_END | SYNC_READ)?;
    Ok((out, start.elapsed()))
}

/// A surface registered as the shell hands one over, written as mediad
/// writes one (media/surface.go's Publish): for other modules' tests.
#[cfg(test)]
pub struct Fake {
    mem: *mut u8,
    len: usize,
    layout: Layout,
}

/// What a fake surface is handed over with: its shared memory only, as
/// RGB (PHSURF1) or laid out for import (PHSURF2); or that with its
/// slots' dmabufs, made by the kernel's udmabuf, or memfds posing as them.
#[cfg(test)]
#[derive(Clone, Copy, PartialEq)]
pub enum Kind {
    Rgb,
    Xbgr,
    Udmabufs,
    Posing,
}

/// A dmabuf of size bytes of memfd from off, through /dev/udmabuf
/// (media/dmabuf.go's Udmabuf).
#[cfg(test)]
pub fn udmabuf(memfd: BorrowedFd, off: usize, size: usize) -> Result<OwnedFd, String> {
    // _IOW('u', 0x42, struct udmabuf_create).
    const UDMABUF_CREATE: libc::c_ulong = 0x4018_7542;
    let dev = std::fs::OpenOptions::new().read(true).write(true).open("/dev/udmabuf").map_err(|e| format!("/dev/udmabuf: {e}"))?;
    // struct udmabuf_create {u32 memfd; u32 flags; u64 offset; u64 size},
    // little endian; flags UDMABUF_FLAGS_CLOEXEC.
    let req: [u64; 3] = [u64::from(memfd.as_raw_fd() as u32) | (1 << 32), off as u64, size as u64];
    // SAFETY: the ioctl reads the request; the descriptor it returns is new.
    let fd = unsafe { libc::ioctl(dev.as_raw_fd(), UDMABUF_CREATE as _, &req) };
    if fd < 0 {
        return Err(format!("UDMABUF_CREATE: {}", std::io::Error::last_os_error()));
    }
    // SAFETY: as above.
    Ok(unsafe { OwnedFd::from_raw_fd(fd) })
}

#[cfg(test)]
impl Fake {
    pub fn new(id: &str, w: u32, h: u32) -> Fake {
        Fake::of(id, w, h, Kind::Rgb).unwrap()
    }

    /// A surface of kind registered as the shell hands one over (PHSURF2
    /// as media/dmabuf.go lays one out: the header on a page of its own,
    /// rows 256-byte aligned, each slot on pages of its own); None where
    /// udmabufs are asked for and the kernel makes none.
    pub fn of(id: &str, w: u32, h: u32, kind: Kind) -> Option<Fake> {
        // SAFETY: sysconf only reads.
        let page = unsafe { libc::sysconf(libc::_SC_PAGESIZE) } as usize;
        let layout = if kind == Kind::Rgb {
            let size = (w * h * 3) as usize;
            Layout { w, h, bpp: 3, stride: w as usize * 3, off: [HEADER, HEADER + size] }
        } else {
            let stride = (w as usize * 4).div_ceil(256) * 256;
            let slot = (stride * h as usize).div_ceil(page).max(1) * page;
            Layout { w, h, bpp: 4, stride, off: [page, page + slot] }
        };
        let len = layout.end().next_multiple_of(page);
        // SAFETY: a fresh memfd of len bytes, its size sealed (not its
        // writes, as udmabuf wants), mapped once for writing.
        let (fd, mem) = unsafe {
            let name = std::ffi::CString::new(format!("surface-{id}")).unwrap();
            let fd = libc::memfd_create(name.as_ptr(), libc::MFD_CLOEXEC | libc::MFD_ALLOW_SEALING);
            assert!(fd >= 0 && libc::ftruncate(fd, len as i64) == 0);
            assert_eq!(libc::fcntl(fd, libc::F_ADD_SEALS, libc::F_SEAL_SHRINK | libc::F_SEAL_GROW), 0);
            let mem = libc::mmap(std::ptr::null_mut(), len, libc::PROT_READ | libc::PROT_WRITE, libc::MAP_SHARED, fd, 0);
            assert_ne!(mem, libc::MAP_FAILED);
            (OwnedFd::from_raw_fd(fd), mem as *mut u8)
        };
        let fake = Fake { mem, len, layout };
        // SAFETY: the header is inside the mapping.
        let head = unsafe { std::slice::from_raw_parts_mut(mem, HEADER_X) };
        head[8..12].copy_from_slice(&w.to_le_bytes());
        head[12..16].copy_from_slice(&h.to_le_bytes());
        let mut fds = vec![fd];
        let msg = if kind == Kind::Rgb {
            head[..8].copy_from_slice(MAGIC);
            format!(r#"{{"t":"surface","id":"{id}","w":{w},"h":{h}}}"#)
        } else {
            head[..8].copy_from_slice(MAGIC_X);
            for (at, v) in [(28, layout.stride as u32), (32, layout.off[0] as u32), (36, layout.off[1] as u32), (40, XB24)] {
                head[at..at + 4].copy_from_slice(&v.to_le_bytes());
            }
            for off in layout.off {
                match kind {
                    Kind::Udmabufs => fds.push(udmabuf(fds[0].as_fd(), off, layout.off[1] - layout.off[0]).ok()?),
                    Kind::Posing => fds.push(fds[0].try_clone().unwrap()),
                    _ => {}
                }
            }
            format!(r#"{{"t":"surface","id":"{id}","w":{w},"h":{h},"format":"XB24","stride":{}}}"#, layout.stride)
        };
        register(msg.as_bytes(), fds);
        Some(fake)
    }

    /// Frame seq (w × h × 3 bytes of RGB) into the slot not shown, made the
    /// newest.
    pub fn publish(&self, seq: u32, rgb: &[u8]) {
        let l = self.layout;
        // SAFETY: the header's words and the slots are inside the mapping.
        unsafe {
            let word = |at: usize| &*(self.mem.add(at) as *const AtomicU32);
            let next = 1 - (word(16).load(Ordering::Acquire) & 1) as usize;
            let slot = std::slice::from_raw_parts_mut(self.mem.add(l.off[next]), l.slot());
            if l.bpp == 3 {
                let n = slot.len().min(rgb.len());
                slot[..n].copy_from_slice(&rgb[..n]);
            } else {
                for (row, src) in slot.chunks_mut(l.stride).zip(rgb.chunks(l.w as usize * 3)) {
                    for (p, s) in row.as_chunks_mut::<4>().0.iter_mut().zip(src.as_chunks::<3>().0) {
                        p.copy_from_slice(&[s[0], s[1], s[2], 0xff]);
                    }
                }
            }
            word(20 + 4 * next).store(seq, Ordering::Release);
            word(16).store(next as u32, Ordering::Release);
        }
    }
}

#[cfg(test)]
impl std::ops::Drop for Fake {
    fn drop(&mut self) {
        // SAFETY: mapped in of, unmapped once.
        unsafe { libc::munmap(self.mem.cast(), self.len) };
    }
}

/// A web page's buffer registered as the Shell hands one over (feature
/// "handover"): the kernel's udmabuf over a memfd, the frame w × h XR24
/// pixels at offset 256 in rows padded past 4 bytes a pixel, two rows
/// more than the frame (a WebKit pool's buffers are the view's size or
/// more): for other modules' tests.
#[cfg(test)]
pub struct FakeBuffer {
    mem: *mut u8,
    len: usize,
    w: u32,
    offset: usize,
    stride: usize,
}

/// What the Shell sends when a frame stops naming surface id (buf 0) or
/// lets go of its buffer buf.
#[cfg(test)]
pub fn let_go(id: &str, buf: u32) {
    drop_surface(format!(r#"{{"t":"drop","id":"{id}","buf":{buf}}}"#).as_bytes());
}

#[cfg(test)]
impl FakeBuffer {
    /// None where the kernel makes no udmabuf.
    pub fn of(id: &str, buf: u32, w: u32, h: u32) -> Option<FakeBuffer> {
        FakeBuffer::with(id, buf, w, h, 0)
    }

    /// One said to be of DRM modifier m.
    pub fn with(id: &str, buf: u32, w: u32, h: u32, m: u64) -> Option<FakeBuffer> {
        // SAFETY: sysconf only reads.
        let page = unsafe { libc::sysconf(libc::_SC_PAGESIZE) } as usize;
        let (offset, stride) = (256, (w as usize * 4 + 64).next_multiple_of(64));
        let len = (offset + stride * (h as usize + 2)).next_multiple_of(page);
        // SAFETY: a fresh memfd of len bytes, its size sealed (as udmabuf
        // wants), mapped once for writing.
        let (fd, mem) = unsafe {
            let fd = libc::memfd_create(c"web-buffer".as_ptr(), libc::MFD_CLOEXEC | libc::MFD_ALLOW_SEALING);
            assert!(fd >= 0 && libc::ftruncate(fd, len as i64) == 0);
            assert_eq!(libc::fcntl(fd, libc::F_ADD_SEALS, libc::F_SEAL_SHRINK | libc::F_SEAL_GROW), 0);
            let mem = libc::mmap(std::ptr::null_mut(), len, libc::PROT_READ | libc::PROT_WRITE, libc::MAP_SHARED, fd, 0);
            assert_ne!(mem, libc::MAP_FAILED);
            (OwnedFd::from_raw_fd(fd), mem as *mut u8)
        };
        let fake = FakeBuffer { mem, len, w, offset, stride };
        let dmabuf = udmabuf(fd.as_fd(), 0, len).ok()?;
        let msg = format!(r#"{{"t":"buffer","id":"{id}","buf":{buf},"w":{w},"h":{h},"format":"XR24","modifier":{m},"stride":{stride},"offset":{offset},"size":{len}}}"#);
        register(msg.as_bytes(), vec![dmabuf]);
        Some(fake)
    }

    /// Draws a frame of RGB (w × h × 3 bytes) into it as the GPU draws
    /// XR24: B, G, R, unused, in memory.
    pub fn draw(&self, rgb: &[u8]) {
        // SAFETY: the frame's rows are inside the mapping.
        let mem = unsafe { std::slice::from_raw_parts_mut(self.mem, self.len) };
        for (y, src) in rgb.chunks(self.w as usize * 3).enumerate() {
            let row = &mut mem[self.offset + y * self.stride..][..self.w as usize * 4];
            for (p, s) in row.as_chunks_mut::<4>().0.iter_mut().zip(src.as_chunks::<3>().0) {
                p.copy_from_slice(&[s[2], s[1], s[0], 0x5a]);
            }
        }
    }
}

#[cfg(test)]
impl std::ops::Drop for FakeBuffer {
    fn drop(&mut self) {
        // SAFETY: mapped in of, unmapped once.
        unsafe { libc::munmap(self.mem.cast(), self.len) };
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn pair() -> (i32, i32) {
        let mut fds = [0i32; 2];
        // SAFETY: fds has room for the two descriptors.
        assert_eq!(unsafe { libc::socketpair(libc::AF_UNIX, libc::SOCK_SEQPACKET | libc::SOCK_CLOEXEC, 0, fds.as_mut_ptr()) }, 0);
        (fds[0], fds[1])
    }

    // memfd is a surface as media/surface.go lays one out: len bytes, the
    // header saying w × h, its size sealed or not.
    fn memfd(name: &std::ffi::CStr, w: u32, h: u32, len: usize, seal: bool) -> i32 {
        let mut head = [0u8; 16];
        head[..8].copy_from_slice(MAGIC);
        head[8..12].copy_from_slice(&w.to_le_bytes());
        head[12..16].copy_from_slice(&h.to_le_bytes());
        // SAFETY: a fresh memfd, written through its descriptor; head outlives the call.
        unsafe {
            let fd = libc::memfd_create(name.as_ptr(), libc::MFD_CLOEXEC | libc::MFD_ALLOW_SEALING);
            assert!(fd >= 0 && libc::ftruncate(fd, len as i64) == 0);
            assert_eq!(libc::pwrite(fd, head.as_ptr().cast(), head.len(), 0), head.len() as isize);
            if seal {
                assert_eq!(libc::fcntl(fd, libc::F_ADD_SEALS, libc::F_SEAL_SHRINK | libc::F_SEAL_GROW), 0);
            }
            fd
        }
    }

    // send_fds sends msg with fds on the side channel and closes them.
    fn send_fds(sock: i32, msg: &[u8], fds: &[i32]) {
        let n = std::mem::size_of_val(fds) as u32;
        // SAFETY: the buffers outlive the calls; the control buffer has room for the fds.
        unsafe {
            let mut iov = libc::iovec { iov_base: msg.as_ptr() as *mut _, iov_len: msg.len() };
            let space = libc::CMSG_SPACE(n) as usize;
            let mut ctl = vec![0u8; space];
            let mut m: libc::msghdr = std::mem::zeroed();
            m.msg_iov = &mut iov;
            m.msg_iovlen = 1;
            m.msg_control = ctl.as_mut_ptr().cast();
            m.msg_controllen = space as _;
            let c = libc::CMSG_FIRSTHDR(&m);
            (*c).cmsg_level = libc::SOL_SOCKET;
            (*c).cmsg_type = libc::SCM_RIGHTS;
            (*c).cmsg_len = libc::CMSG_LEN(n) as _;
            std::ptr::copy_nonoverlapping(fds.as_ptr(), libc::CMSG_DATA(c).cast::<i32>(), fds.len());
            assert!(libc::sendmsg(sock, &m, libc::MSG_NOSIGNAL) > 0);
            fds.iter().for_each(|&fd| {
                libc::close(fd);
            });
        }
    }

    fn hello(id: &str, w: u32, h: u32) -> Vec<u8> {
        format!(r#"{{"t":"surface","id":"{id}","w":{w},"h":{h}}}"#).into_bytes()
    }

    // send is the shell's side: a sealed surface, slot 0 filled with v, and its hello.
    fn send(sock: i32, id: &str, w: u32, h: u32, v: u8) {
        let size = (w * h * 3) as usize;
        let fd = memfd(c"surface-test", w, h, HEADER + 2 * size, true);
        let slot = vec![v; size];
        // SAFETY: slot outlives the call; the slot is inside the memfd's size.
        assert_eq!(unsafe { libc::pwrite(fd, slot.as_ptr().cast(), size, HEADER as i64) }, size as isize);
        send_fds(sock, &hello(id, w, h), &[fd]);
    }

    // fds_named counts this process's descriptors on memfds called name.
    fn fds_named(name: &str) -> usize {
        let prefix = format!("/memfd:{name} ");
        std::fs::read_dir("/proc/self/fd")
            .unwrap()
            .filter_map(|e| std::fs::read_link(e.ok()?.path()).ok())
            .filter(|l| l.to_string_lossy().starts_with(&prefix))
            .count()
    }

    // The renderer maps only a surface its maker can no longer shrink (a
    // mapping of one shrunk afterwards faults) and whose size fits in a
    // word, and closes every descriptor it does not keep: it relied on the
    // shell for the first two and kept the first descriptor of a message
    // with more, leaving the others open.
    #[test]
    fn only_a_sealed_surface_is_mapped() {
        let (shell, side) = pair();
        let len = HEADER + 2 * 4 * 2 * 3;
        let sealed = || memfd(c"surface-seal", 4, 2, len, true);
        send_fds(shell, &hello("s-unsealed", 4, 2), &[memfd(c"surface-seal", 4, 2, len, false)]);
        // 2 × w × h × 3 wraps to 196608 in 64 bits.
        let (w, h) = ((1 << 31) + (1 << 15), u32::MAX - 65534);
        send_fds(shell, &hello("s-wraps", w, h), &[memfd(c"surface-seal", w, h, HEADER + 196608, true)]);
        send_fds(shell, &hello("s-two", 4, 2), &[sealed(), sealed()]);
        send_fds(shell, &hello("s-sealed", 4, 2), &[sealed()]);
        assert!(drain(side));
        let mapped = |id: &str| table().lock().unwrap().contains_key(id);
        for id in ["s-unsealed", "s-wraps", "s-two"] {
            assert!(!mapped(id), "{id} mapped");
        }
        assert!(mapped("s-sealed"), "a sealed surface of its size is mapped");
        assert_eq!(fds_named("surface-seal"), 0, "descriptors sent to the renderer still open");
        // SAFETY: both ends, not used after.
        unsafe {
            libc::close(shell);
            libc::close(side);
        }
    }

    // A frame drawn right after the shell sent the surface it names finds
    // it, whether or not the listener got to it yet (the snapshot of a
    // picker row whose thumbnail had just been made showed its icon).
    #[test]
    fn a_surface_sent_before_the_frame_is_there_for_it() {
        let (shell, side) = pair();
        SIDE.store(side, Ordering::Release);
        send(shell, "t-before", 4, 2, 7);
        let (w, h, px) = get("t-before").expect("the surface the shell sent first");
        assert_eq!((w, h, px.len(), px[0]), (4, 2, 24, 7));

        let (shell, side) = pair();
        listen(side);
        for i in 0..200 {
            let id = format!("t-{i}");
            send(shell, &id, 2, 2, i as u8);
            assert_eq!(get(&id).map(|(_, _, px)| px[0]), Some(i as u8), "surface {id} right after it was sent");
        }
        let drop = br#"{"t":"drop","id":"t-0"}"#;
        // SAFETY: the buffer outlives the call.
        assert!(unsafe { libc::send(shell, drop.as_ptr().cast(), drop.len(), libc::MSG_NOSIGNAL) } > 0);
        pump();
        assert!(rgb("t-0").is_none(), "a dropped surface is gone");
        // SAFETY: the shell's ends, not used after.
        unsafe { libc::close(shell) };
    }

    // A header laid out for import: 4 × 2 pixels, rows of 256 bytes, the
    // slots at 4096 and 8192, but for the words given.
    fn head_x(words: &[(usize, u32)]) -> [u8; HEADER_X] {
        let mut h = [0u8; HEADER_X];
        h[..8].copy_from_slice(MAGIC_X);
        for &(at, v) in [(8, 4), (12, 2), (28, 256), (32, 4096), (36, 8192), (40, XB24)].iter().chain(words) {
            h[at..at + 4].copy_from_slice(&v.to_le_bytes());
        }
        h
    }

    // A PHSURF2 header is checked as media/surface.go's layoutOf checks it
    // (TestDmabufSurfaceHeaderRefused): each of these is no surface.
    #[test]
    fn a_bad_layout_for_import_is_no_surface() {
        let size = 8192 + 2 * 256;
        assert_eq!(layout_of(&head_x(&[]), size), Some(Layout { w: 4, h: 2, bpp: 4, stride: 256, off: [4096, 8192] }));
        let long = (STRIDE_MAX + 4) as u32;
        for (why, words, size) in [
            ("the file too small", vec![], size - 1),
            ("rows shorter than 4 bytes a pixel", vec![(28, 12)], size),
            ("rows not whole words", vec![(28, 258)], size),
            ("rows too long", vec![(28, long), (36, 4096 + 2 * long)], u64::MAX),
            ("slot 0 in the header", vec![(32, 40)], size),
            ("the slots overlapping", vec![(36, 4096 + 256)], size),
            ("another format", vec![(40, u32::from_le_bytes(*b"AB24"))], size),
            ("too wide", vec![(8, MAX_SIDE + 1), (28, 4 * (MAX_SIDE + 1))], u64::MAX),
        ] {
            assert_eq!(layout_of(&head_x(&words), size), None, "{why}");
        }
        assert_eq!(layout_of(&head_x(&[])[..HEADER_X - 1], size), None, "a header cut short");
    }

    // A surface laid out for import (4 bytes a pixel, rows 256-byte
    // aligned) reads as the RGB published, at every width whose rows' end
    // differs (1 to 9 pixels); the newest slot is the one written last.
    #[test]
    fn a_surface_laid_out_for_import_reads_as_its_rgb() {
        for w in 1..=9u32 {
            let id = format!("x-rgb-{w}");
            let fake = Fake::of(&id, w, 3, Kind::Xbgr).unwrap();
            let px: Vec<u8> = (0..w * 3 * 3).map(|i| (i * 7 + w) as u8).collect();
            fake.publish(5, &px);
            assert_eq!(rgb(&id), Some((w, 3, px.clone())), "{w} pixels wide");
            let mut rows = (0, 0, 0);
            assert_eq!(view(&id, |r| rows = (r.bpp, r.stride, r.px.len())), Some(5));
            assert_eq!(rows, (4, 256, 3 * 256), "{w} pixels wide: the rows as laid out");
            assert_eq!(info(&id).map(|i| (i.bpp, i.dmabufs)), Some((4, false)), "{w} pixels wide");
            assert!(with_dmabufs(&id, |_, _, _| ()).is_none(), "{w} pixels wide: dmabufs of none");
            assert_eq!(latest(&id), Some((1, 5)));
            fake.publish(6, &px.iter().map(|v| v ^ 0xff).collect::<Vec<_>>());
            assert_eq!(latest(&id), Some((0, 6)));
            drop_surface(format!(r#"{{"t":"drop","id":"{id}"}}"#).as_bytes());
        }
    }

    // A memfd laid out as head_x says, sealed.
    fn memfd_x(name: &std::ffi::CStr) -> i32 {
        let head = head_x(&[]);
        // SAFETY: a fresh memfd, written through its descriptor; head outlives the call.
        unsafe {
            let fd = libc::memfd_create(name.as_ptr(), libc::MFD_CLOEXEC | libc::MFD_ALLOW_SEALING);
            assert!(fd >= 0 && libc::ftruncate(fd, 3 * 4096) == 0);
            assert_eq!(libc::pwrite(fd, head.as_ptr().cast(), head.len(), 0), head.len() as isize);
            assert_eq!(libc::fcntl(fd, libc::F_ADD_SEALS, libc::F_SEAL_SHRINK | libc::F_SEAL_GROW), 0);
            fd
        }
    }

    // The renderer keeps a slot's descriptor for the GPU only where it is a
    // dmabuf of at least the slot's bytes (the kernel's udmabuf; a memfd
    // posing as one is closed, the frames read from the shared memory);
    // the hello's kind is the memory's, and a surface laid out for import
    // comes with both dmabufs or none: anything else is no surface, and
    // every descriptor of it is closed.
    #[test]
    fn only_dmabufs_are_kept_for_import() {
        let posing = Fake::of("x-posing", 8, 4, Kind::Posing).unwrap();
        posing.publish(1, &[9; 8 * 4 * 3]);
        assert_eq!(info("x-posing").map(|i| (i.bpp, i.dmabufs)), Some((4, false)), "memfds posing as dmabufs kept");
        assert_eq!(rgb("x-posing").map(|(_, _, px)| px), Some(vec![9; 8 * 4 * 3]));
        assert_eq!(fds_named("surface-x-posing"), 0, "descriptors posing as dmabufs still open");

        let (shell, side) = pair();
        let x = |id: &str, format: &str| format!(r#"{{"t":"surface","id":"{id}","w":4,"h":2,"format":"{format}","stride":256}}"#).into_bytes();
        send_fds(shell, &x("r-two", "XB24"), &[memfd_x(c"surface-refused"), memfd_x(c"surface-refused")]);
        send_fds(shell, &x("r-rgb-memory", "XB24"), &[memfd(c"surface-refused", 4, 2, HEADER + 48, true)]);
        send_fds(shell, &hello("r-x-memory", 4, 2), &[memfd_x(c"surface-refused")]);
        send_fds(shell, &x("r-ab24", "AB24"), &[memfd_x(c"surface-refused")]);
        send_fds(shell, &hello("r-rgb-three", 4, 2), &[memfd_x(c"surface-refused"), memfd_x(c"surface-refused"), memfd_x(c"surface-refused")]);
        send_fds(shell, &x("r-one", "XB24"), &[memfd_x(c"surface-refused")]);
        assert!(drain(side));
        for id in ["r-two", "r-rgb-memory", "r-x-memory", "r-ab24", "r-rgb-three"] {
            assert!(info(id).is_none(), "{id} registered");
        }
        assert_eq!(info("r-one").map(|i| (i.bpp, i.dmabufs)), Some((4, false)), "the shared memory alone (a snapshot's renderer)");
        assert_eq!(fds_named("surface-refused"), 0, "descriptors sent to the renderer still open");
        // SAFETY: both ends, not used after.
        unsafe {
            libc::close(shell);
            libc::close(side);
        }

        let Some(_kept) = Fake::of("x-udmabufs", 8, 4, Kind::Udmabufs) else {
            eprintln!("no /dev/udmabuf to open: the kernel's dmabufs skipped");
            return;
        };
        assert_eq!(info("x-udmabufs").map(|i| i.dmabufs), Some(true), "the kernel's dmabufs not kept");
        let checked = with_dmabufs("x-udmabufs", |fds, size, stride| (fds.map(|f| dmabuf_of(f, stride * 4, "a slot's")), size, stride));
        assert_eq!(checked, Some(([Ok(()), Ok(())], (8, 4), 256)));
    }

    // A web page's buffer hello: 4 × 2 pixels in rows of 64 bytes from
    // offset 0 of 4096 bytes, but for the fields given.
    fn buffer_hello(id: &str, buf: u32, more: &str) -> Vec<u8> {
        let mut v: serde_json::Value = serde_json::json!({"t": "buffer", "id": id, "buf": buf, "w": 4, "h": 2, "format": "XR24", "modifier": 0, "stride": 64, "offset": 0, "size": 4096});
        if !more.is_empty() {
            let more: serde_json::Value = serde_json::from_str(more).unwrap();
            for (k, x) in more.as_object().unwrap() {
                v[k] = x.clone();
            }
        }
        v.to_string().into_bytes()
    }

    // The renderer keeps a web page's buffer as the Shell checks one
    // (media/dmabuf.go's CheckBuffer): one descriptor, a dmabuf of at least
    // the size said, XR24, the frame's rows inside it, a number other than
    // 0; anything else is refused and its descriptors closed. A surface
    // holds at most BUFFERS_MAX.
    #[test]
    fn only_a_dmabuf_holding_its_frame_is_a_buffer() {
        let (shell, side) = pair();
        let posing = || memfd(c"web-buf-refused", 4, 2, 4096, true);
        send_fds(shell, &buffer_hello("b-memfd", 1, ""), &[posing()]);
        send_fds(shell, &buffer_hello("b-xb24", 1, r#"{"format":"XB24"}"#), &[posing()]);
        send_fds(shell, &buffer_hello("b-none", 0, ""), &[posing()]);
        send_fds(shell, &buffer_hello("b-short-rows", 1, r#"{"stride":12}"#), &[posing()]);
        send_fds(shell, &buffer_hello("b-outside", 1, r#"{"offset":4000}"#), &[posing()]);
        send_fds(shell, &buffer_hello("b-empty", 1, r#"{"h":0}"#), &[posing()]);
        send_fds(shell, &buffer_hello("b-two", 1, ""), &[posing(), posing()]);
        assert!(drain(side));
        for id in ["b-memfd", "b-xb24", "b-none", "b-short-rows", "b-outside", "b-empty", "b-two"] {
            assert!(buffers().lock().unwrap().keys().all(|(k, _)| k != id), "{id} kept");
        }
        assert_eq!(fds_named("web-buf-refused"), 0, "descriptors sent to the renderer still open");
        // SAFETY: both ends, not used after.
        unsafe {
            libc::close(shell);
            libc::close(side);
        }

        let Some(_b) = FakeBuffer::of("b-udmabuf", 1, 4, 2) else {
            eprintln!("no /dev/udmabuf to open: the kernel's dmabufs skipped");
            return;
        };
        let first = buffer_gen("b-udmabuf", 1).expect("a udmabuf holding its frame not kept");
        let _again = FakeBuffer::of("b-udmabuf", 1, 4, 2).unwrap();
        assert!(buffer_gen("b-udmabuf", 1).is_some_and(|g| g != first), "a buffer handed over again under its number is not new");
        let mut held = Vec::new();
        for n in 2..=BUFFERS_MAX as u32 + 1 {
            held.push(FakeBuffer::of("b-udmabuf", n, 4, 2).unwrap());
        }
        assert!(buffer_gen("b-udmabuf", BUFFERS_MAX as u32).is_some() && buffer_gen("b-udmabuf", BUFFERS_MAX as u32 + 1).is_none(), "more than {BUFFERS_MAX} buffers kept");
        let mem = memfd(c"web-buf-small", 4, 2, 4096, true);
        // SAFETY: the memfd is this process's, closed once its udmabuf is made.
        let (small, _) = unsafe { (udmabuf(BorrowedFd::borrow_raw(mem), 0, 4096).unwrap(), libc::close(mem)) };
        let too_big = buffer_hello("b-small", 1, r#"{"size":8192,"offset":4096}"#);
        assert_eq!(register_buffer(&serde_json::from_slice::<Hello>(&too_big).unwrap(), vec![small]), Err("its dmabuf has 4096 bytes, not 8192".into()));
        let_go("b-udmabuf", 0);
    }

    // A frame handed over reads as the RGB drawn into it (B, G, R, unused
    // in memory; rows padded, from an offset, in a buffer taller than the
    // frame) between DMA_BUF_IOCTL_SYNC's start and end, and is counted
    // for the copies' line; one of a modifier other than linear is not
    // read; a buffer let go of, or its surface dropped, reads as nothing.
    #[test]
    fn a_handed_over_frame_reads_as_its_rgb() {
        let id = "web:read";
        let Some(b) = FakeBuffer::of(id, 3, 5, 3) else {
            eprintln!("no /dev/udmabuf to open: skipped");
            return;
        };
        let px: Vec<u8> = (0..5 * 3 * 3).map(|i| (i * 11 + 3) as u8).collect();
        b.draw(&px);
        assert_eq!(buffer_rgb(id, 3), Some((5, 3, px.clone())));
        let again: Vec<u8> = px.iter().map(|v| v ^ 0xff).collect();
        b.draw(&again);
        assert_eq!(buffer_rgb(id, 3), Some((5, 3, again)), "the buffer's next frame");
        assert_eq!(copies().lock().unwrap().get(id).map(|c| c.n), Some(2), "the copies counted");
        let _tiled = FakeBuffer::with(id, 4, 5, 3, 0x0100_0000_0000_0001).unwrap();
        assert_eq!(buffer_rgb(id, 4), None, "a frame of a tiled buffer read");
        assert_eq!(buffer_rgb(id, 5), None, "a buffer never handed over read");
        let_go(id, 3);
        assert_eq!(buffer_rgb(id, 3), None, "a buffer let go of read");
        assert!(buffer_gen(id, 4).is_some(), "letting go of one let go of another");
        let_go(id, 0);
        assert!(buffer_gen(id, 4).is_none() && !copies().lock().unwrap().contains_key(id), "a dropped surface's buffers kept");
    }

    // 200 page loads, each handing over three buffers of new numbers (as
    // phone-webview numbers them) and letting go of one before the page's
    // surface goes: the renderer holds a descriptor for each buffer it
    // keeps, and none once the surface is gone.
    #[test]
    fn buffers_go_with_their_surface() {
        for i in 0..200u32 {
            let id = format!("web:load-{}", i % 3);
            let _s = Fake::new(&id, 4, 2);
            for n in 1..=3 {
                let h: Hello = serde_json::from_slice(&buffer_hello(&id, i * 3 + n, "")).unwrap();
                // SAFETY: a fresh memfd, this process's.
                let fd = unsafe { OwnedFd::from_raw_fd(memfd(c"web-buf-load", 4, 2, 4096, true)) };
                keep_buffer(&h, fd, buffer_bytes(&h).unwrap()).unwrap();
            }
            assert_eq!(fds_named("web-buf-load"), 3, "load {i}: the page's buffers");
            let_go(&id, i * 3 + 1);
            assert_eq!(fds_named("web-buf-load"), 2, "load {i}: a buffer let go of still open");
            let_go(&id, 0);
            assert_eq!(fds_named("web-buf-load"), 0, "load {i}: the buffers of a dropped surface still open");
        }
    }
}
