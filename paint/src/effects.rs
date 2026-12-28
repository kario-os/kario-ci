//! The blur behind menus and dialogs (Settings › Display › Appearance ›
//! Blur, 26-design-system.md §8, 37-motion.md §4): the page under one is
//! shrunk and blurred once, on the CPU whatever the path, and drawn scaled
//! back up under a tint in place of the scrim; it is kept while the page
//! stays the same (paint's backdrop), so nothing is blurred again while
//! the menu's focus moves.

use tiny_skia::Pixmap;

/// The page is shrunk this many times each way before it is blurred: the
/// blur is then about BLUR_SHRINK times as wide on the panel for the
/// same work, and the picture kept a sixteenth of the screen's.
pub const BLUR_SHRINK: usize = 4;
/// Box passes of this radius in shrunk pixels, BLUR_PASSES of them each
/// way: near enough a Gaussian of BLUR_RADIUS x 1.4 shrunk pixels (at
/// BLUR_SHRINK 4, about 11 panel pixels).
pub const BLUR_RADIUS: usize = 2;
pub const BLUR_PASSES: usize = 3;
/// The theme's background over the blurred page: lighter than the scrim,
/// enough to set the panel off whatever the page shows.
pub const BLUR_TINT: f32 = 0.35;

/// Rows y0.. of a picture shrunk BLUR_SHRINK times each way (each pixel the
/// mean of the square it stands for, cut at the edges) and blurred; None
/// for no rows.
pub fn blurred(pm: &Pixmap, y0: u32) -> Option<Pixmap> {
    let (w, h) = (pm.width() as usize, pm.height() as usize);
    let y0 = (y0 as usize).min(h);
    let f = BLUR_SHRINK;
    let (sw, sh) = (w.div_ceil(f), (h - y0).div_ceil(f));
    if sw == 0 || sh == 0 {
        return None;
    }
    let src = pm.data();
    let mut px = vec![0u32; sw * sh * 4];
    for sy in 0..sh {
        let (ya, yb) = (y0 + sy * f, (y0 + (sy + 1) * f).min(h));
        for sx in 0..sw {
            let (xa, xb) = (sx * f, ((sx + 1) * f).min(w));
            let mut sum = [0u32; 4];
            for y in ya..yb {
                for p in src[(y * w + xa) * 4..(y * w + xb) * 4].as_chunks::<4>().0 {
                    for c in 0..4 {
                        sum[c] += p[c] as u32;
                    }
                }
            }
            let n = ((yb - ya) * (xb - xa)) as u32;
            for c in 0..4 {
                px[(sy * sw + sx) * 4 + c] = (sum[c] + n / 2) / n;
            }
        }
    }
    let mut tmp = vec![0u32; px.len()];
    for _ in 0..BLUR_PASSES {
        box_pass(&px, &mut tmp, sw, sh, true);
        box_pass(&tmp, &mut px, sw, sh, false);
    }
    let mut out = Pixmap::new(sw as u32, sh as u32)?;
    for (o, v) in out.data_mut().iter_mut().zip(&px) {
        *o = *v as u8;
    }
    Some(out)
}

/// One box pass of BLUR_RADIUS over a w x h picture, across its rows or
/// down its columns, the edge pixels standing in past the edges; whole
/// values, rounded. Premultiplied pixels stay premultiplied: every channel
/// is the same mean.
fn box_pass(src: &[u32], out: &mut [u32], w: usize, h: usize, across: bool) {
    let r = BLUR_RADIUS as isize;
    let n = (2 * r + 1) as u32;
    let (lines, len) = if across { (h, w) } else { (w, h) };
    let at = |line: usize, i: usize| if across { (line * w + i) * 4 } else { (i * w + line) * 4 };
    for line in 0..lines {
        for c in 0..4 {
            let get = |i: isize| src[at(line, i.clamp(0, len as isize - 1) as usize) + c];
            let mut sum: u32 = (-r..=r).map(get).sum();
            for i in 0..len {
                out[at(line, i) + c] = (sum + n / 2) / n;
                sum = sum + get(i as isize + r + 1) - get(i as isize - r);
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn picture(w: u32, h: u32, f: impl Fn(u32, u32) -> [u8; 4]) -> Pixmap {
        let mut pm = Pixmap::new(w, h).unwrap();
        for (i, p) in pm.data_mut().as_chunks_mut::<4>().0.iter_mut().enumerate() {
            p.copy_from_slice(&f(i as u32 % w, i as u32 / w));
        }
        pm
    }

    // One colour stays that colour; the picture is a sixteenth of the
    // rows asked for, rounded up.
    #[test]
    fn a_flat_page_blurs_to_itself() {
        let pm = picture(50, 70, |_, _| [30, 60, 90, 255]);
        let b = blurred(&pm, 6).unwrap();
        assert_eq!((b.width(), b.height()), (13, 16));
        assert!(b.data().as_chunks::<4>().0.iter().all(|p| *p == [30, 60, 90, 255]));
        assert!(blurred(&pm, 70).is_none(), "no rows");
    }

    // A sharp edge comes out soft: the colour changes over several shrunk
    // pixels, never past either side, the same down every column.
    #[test]
    fn an_edge_comes_out_soft() {
        let pm = picture(64, 32, |x, _| if x < 32 { [0, 0, 0, 255] } else { [255, 255, 255, 255] });
        let b = blurred(&pm, 0).unwrap();
        let row: Vec<u8> = (0..b.width() as usize).map(|x| b.data()[x * 4]).collect();
        assert_eq!((row[0], row[15]), (0, 255));
        assert!(row.windows(2).all(|p| p[1] >= p[0]), "no ringing: {row:?}");
        let soft = row.iter().filter(|&&v| v > 0 && v < 255).count();
        assert!((4..=13).contains(&soft), "soft over {soft} pixels: {row:?}");
        for y in 1..b.height() as usize {
            assert_eq!(b.data()[y * b.width() as usize * 4..][..b.width() as usize * 4], b.data()[..b.width() as usize * 4]);
        }
        assert!(b.data().as_chunks::<4>().0.iter().all(|p| p[3] == 255 && p[0] == p[1] && p[1] == p[2]));
    }
}
