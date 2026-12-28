//! Rows of a list moving to their new places (37-motion.md §2.11). The
//! body's rows are told apart from frame to frame by their node's id;
//! where one was inserted, removed or moved, or one changed its height,
//! each row goes from where it shows to its new place in MOVE_MS, eased
//! out: an inserted row's slot opens, a removed one's closes, a row
//! without an id keeps to the row before it. Rows that only open and close
//! stay stacked all the way (each a share of the way between two stacks).
//! A new frame mid-way starts again from where each row shows.

use std::rc::Rc;
use std::time::Instant;

use crate::frame::Node;

/// A move takes MOVE_MS, eased out.
pub const MOVE_MS: f32 = 180.0;

/// More rows than this coming and going at once (a page filled, a search
/// narrowed): the list changes at once.
pub const MAX_CHANGED: usize = 8;

/// How a row takes part in a move.
#[derive(Clone, Copy, PartialEq, Debug)]
pub enum Way {
    /// In both frames (or without an id): it moves.
    Stays,
    /// Only in the new frame: its slot opens.
    Came,
    /// Only in the old: its slot closes.
    Gone,
}

/// A row in the body as it moves: its top and height (body units) where
/// it started and where it ends. A slot shut is -gap high: the gap after
/// it shut too.
#[derive(Clone)]
pub struct Slot {
    /// The node's id; empty for a row without one.
    pub id: String,
    /// Its index in the frame's body; None for a row gone.
    pub at: Option<usize>,
    pub way: Way,
    pub from: (f32, f32),
    pub to: (f32, f32),
    /// What it shows, kept for the frame after (it may be gone then);
    /// None where it would not be drawn going.
    pub node: Option<Rc<Node>>,
    /// Drawn cut to its slot as it opens or closes (else it may only move).
    pub clips: bool,
}

impl std::fmt::Debug for Slot {
    fn fmt(&self, f: &mut std::fmt::Formatter) -> std::fmt::Result {
        write!(f, "{:?} {:?} {:?} {:?} -> {:?}", self.id, self.at, self.way, self.from, self.to)
    }
}

impl Slot {
    /// Its top and height at eased share e of the way.
    pub fn at_e(&self, e: f32) -> (f32, f32) {
        (self.from.0 + (self.to.0 - self.from.0) * e, self.from.1 + (self.to.1 - self.from.1) * e)
    }

    pub fn moves(&self) -> bool {
        (self.from.0 - self.to.0).abs() > 0.01 || (self.from.1 - self.to.1).abs() > 0.01
    }

    fn rest(&mut self) {
        self.from = self.to;
        self.way = Way::Stays;
    }
}

/// A row of the frame being laid out.
pub struct Row<'a> {
    pub id: &'a str,
    pub y: f32,
    pub h: f32,
    pub node: Option<Rc<Node>>,
    pub clips: bool,
}

/// The rows as last laid out and, while they move, since when.
#[derive(Default)]
pub struct Reflow {
    pub slots: Vec<Slot>,
    pub since: Option<Instant>,
}

impl Reflow {
    /// The eased share of the way gone at now: 1 at rest and without now
    /// (snapshots).
    pub fn progress(&self, now: Option<Instant>) -> f32 {
        match (self.since, now) {
            (Some(s), Some(n)) => {
                let t = (n.saturating_duration_since(s).as_secs_f32() * 1000.0 / MOVE_MS).min(1.0);
                1.0 - (1.0 - t).powi(3)
            }
            _ => 1.0,
        }
    }

    pub fn running(&self, now: Option<Instant>) -> bool {
        self.progress(now) < 1.0
    }

    /// Forgets the rows (another screen).
    pub fn clear(&mut self) {
        *self = Reflow::default();
    }

    /// The frame's rows, as laid out. Where they are where the last frame
    /// put them, a move under way goes on; else, live (`live`: a live
    /// display and standard motion), each row starts from where it shows
    /// now; not live, or where too many come and go, ids repeat or a row
    /// that cannot be cut would have to, they are at their places at once.
    pub fn lay(&mut self, rows: Vec<Row>, now: Option<Instant>, live: bool, gap: f32) {
        let running = self.running(now);
        let present = self.slots.iter().filter(|s| s.at.is_some());
        if present.clone().count() == rows.len() && present.zip(&rows).all(|(s, r)| s.id == r.id && s.to == (r.y, r.h)) {
            let mut rows = rows.into_iter();
            for s in &mut self.slots {
                if s.at.is_some() {
                    let r = rows.next().expect("as many rows as slots");
                    (s.node, s.clips) = (r.node, r.clips);
                }
            }
            if !running && now.is_some() {
                self.settle();
            }
            return;
        }
        let e = self.progress(now);
        let old = std::mem::take(&mut self.slots);
        let rest = |rows: Vec<Row>| -> Vec<Slot> {
            rows.into_iter()
                .enumerate()
                .map(|(i, r)| Slot { id: r.id.to_string(), at: Some(i), way: Way::Stays, from: (r.y, r.h), to: (r.y, r.h), node: r.node, clips: r.clips })
                .collect()
        };
        self.since = None;
        if !live || now.is_none() || old.is_empty() || !unique(old.iter().map(|s| s.id.as_str())) || !unique(rows.iter().map(|r| r.id)) {
            self.slots = rest(rows);
            return;
        }
        let kept = |id: &str| !id.is_empty() && rows.iter().any(|r| r.id == id);
        let shown = |id: &str| old.iter().find(|s| !id.is_empty() && s.id == id && (s.at.is_some() || e < 1.0));
        let came = rows.iter().filter(|r| !r.id.is_empty() && shown(r.id).is_none()).count();
        // Each row going is put after the last row before it that stays.
        let mut gone: Vec<(Option<&str>, Slot)> = Vec::new();
        let mut anchor = None;
        for s in &old {
            if kept(&s.id) {
                anchor = Some(s.id.as_str());
            } else if !s.id.is_empty() && (s.at.is_some() || e < 1.0) {
                let (y, h) = s.at_e(e);
                gone.push((anchor, Slot { at: None, way: Way::Gone, from: (y, h), to: (y, -gap), ..s.clone() }));
            }
        }
        if came + gone.len() > MAX_CHANGED {
            self.slots = rest(rows);
            return;
        }
        let mut out: Vec<Slot> = Vec::with_capacity(rows.len() + gone.len());
        let take_gone = |out: &mut Vec<Slot>, gone: &mut Vec<(Option<&str>, Slot)>, after: Option<&str>| {
            let mut i = 0;
            while i < gone.len() {
                if gone[i].0 == after {
                    out.push(gone.remove(i).1);
                } else {
                    i += 1;
                }
            }
        };
        take_gone(&mut out, &mut gone, None);
        let first_y = rows.first().map(|r| r.y);
        for (i, r) in rows.into_iter().enumerate() {
            let prev = out.last().map(|p| p.from.0 + p.from.1 + gap);
            let (way, from) = match shown(r.id) {
                Some(s) => (Way::Stays, s.at_e(e)),
                None if !r.id.is_empty() => (Way::Came, (prev.unwrap_or(r.y), -gap)),
                None => (Way::Stays, (prev.unwrap_or(r.y), r.h)),
            };
            let id = r.id.to_string();
            out.push(Slot { id, at: Some(i), way, from, to: (r.y, r.h), node: r.node, clips: r.clips });
            if !r.id.is_empty() {
                take_gone(&mut out, &mut gone, Some(r.id));
            }
        }
        // Where each gone row's slot closes: after the row before it.
        for i in 0..out.len() {
            if out[i].way == Way::Gone {
                let y = if i == 0 { first_y.unwrap_or(out[i].from.0) } else { out[i - 1].to.0 + out[i - 1].to.1 + gap };
                out[i].to = (y, -gap);
            }
        }
        // Rows without an id before the first with one move as it does
        // (all the rows moved: the content anchored lower or centred).
        if let Some(d) = out.iter().find(|s| !s.id.is_empty()).filter(|s| s.way == Way::Stays).map(|s| s.from.0 - s.to.0) {
            for s in out.iter_mut().take_while(|s| s.id.is_empty()) {
                s.from.0 = s.to.0 + d;
            }
        }
        if out.iter().any(|s| !s.clips && s.moves() && (s.way != Way::Stays || (s.from.1 - s.to.1).abs() > 0.01)) || !out.iter().any(Slot::moves) {
            out.retain(|s| s.at.is_some());
            out.iter_mut().for_each(Slot::rest);
            self.slots = out;
            return;
        }
        self.slots = out;
        self.since = now;
    }

    /// At rest: gone rows dropped, each row where it ends.
    fn settle(&mut self) {
        if self.since.is_some() || self.slots.iter().any(|s| s.at.is_none() || s.moves()) {
            self.slots.retain(|s| s.at.is_some());
            self.slots.iter_mut().for_each(Slot::rest);
            self.since = None;
        }
    }
}

fn unique<'a>(ids: impl Iterator<Item = &'a str>) -> bool {
    let mut seen: Vec<&str> = ids.filter(|id| !id.is_empty()).collect();
    let n = seen.len();
    seen.sort_unstable();
    seen.dedup();
    seen.len() == n
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::time::Duration;

    const GAP: f32 = 3.0;

    /// Rows of the given ids, each h high, stacked from y 0.
    fn rows(ids: &[&'static str], h: f32) -> Vec<Row<'static>> {
        ids.iter().enumerate().map(|(i, id)| Row { id, y: i as f32 * (h + GAP), h, node: None, clips: true }).collect()
    }

    /// Each slot's id and its top and height at share e.
    fn at(r: &Reflow, e: f32) -> Vec<(String, f32, f32)> {
        r.slots.iter().map(|s| (s.id.clone(), s.at_e(e).0, s.at_e(e).1)).collect()
    }

    fn stacked(r: &Reflow, e: f32) -> bool {
        r.slots.windows(2).all(|w| (w[0].at_e(e).0 + w[0].at_e(e).1 + GAP - w[1].at_e(e).0).abs() < 0.01)
    }

    // A row removed: its slot closes where it was while the rows after it
    // move up, stacked all the way; a row inserted opens; after MOVE_MS
    // all at rest and the gone row forgotten.
    #[test]
    fn rows_open_and_close_stacked() {
        let t0 = Instant::now();
        let ms = |n: u64| Some(t0 + Duration::from_millis(n));
        let mut r = Reflow::default();
        r.lay(rows(&["a", "b", "c"], 20.0), ms(0), true, GAP);
        assert!(!r.running(ms(0)), "the first frame is at rest");
        r.lay(rows(&["a", "c"], 20.0), ms(1000), true, GAP);
        assert!(r.running(ms(1000)));
        assert_eq!(at(&r, 0.0), [("a".into(), 0.0, 20.0), ("b".into(), 23.0, 20.0), ("c".into(), 46.0, 20.0)]);
        assert_eq!(at(&r, 1.0), [("a".into(), 0.0, 20.0), ("b".into(), 23.0, -GAP), ("c".into(), 23.0, 20.0)]);
        assert!(r.slots[1].way == Way::Gone && [0.0, 0.3, 0.7, 1.0].iter().all(|&e| stacked(&r, e)));
        r.lay(rows(&["a", "c"], 20.0), ms(1180), true, GAP);
        assert!(!r.running(ms(1180)) && r.slots.len() == 2 && r.slots.iter().all(|s| !s.moves()), "at rest, the gone row forgotten");

        r.lay(rows(&["a", "n", "c"], 20.0), ms(2000), true, GAP);
        assert_eq!(r.slots[1].way, Way::Came);
        assert_eq!(at(&r, 0.0), [("a".into(), 0.0, 20.0), ("n".into(), 23.0, -GAP), ("c".into(), 23.0, 20.0)]);
        assert!([0.0, 0.5, 1.0].iter().all(|&e| stacked(&r, e)));

        // Two going at the head, one after the other.
        let mut r = Reflow::default();
        r.lay(rows(&["a", "b", "c"], 20.0), ms(0), true, GAP);
        r.lay(rows(&["c"], 20.0), ms(1000), true, GAP);
        assert_eq!(at(&r, 1.0), [("a".into(), 0.0, -GAP), ("b".into(), 0.0, -GAP), ("c".into(), 0.0, 20.0)]);
        assert!([0.0, 0.5, 1.0].iter().all(|&e| stacked(&r, e)));
    }

    // Moved rows cross over; a frame the same as the last mid-way goes on;
    // another mid-way starts from where each row shows (nothing jumps), a
    // row still closing closing on from where it is.
    #[test]
    fn a_move_goes_on_and_turns_from_where_it_shows() {
        let t0 = Instant::now();
        let ms = |n: u64| Some(t0 + Duration::from_millis(n));
        let mut r = Reflow::default();
        r.lay(rows(&["a", "b", "c"], 20.0), ms(0), true, GAP);
        r.lay(rows(&["c", "a", "b"], 20.0), ms(1000), true, GAP);
        assert_eq!(at(&r, 0.0), [("c".into(), 46.0, 20.0), ("a".into(), 0.0, 20.0), ("b".into(), 23.0, 20.0)]);
        r.lay(rows(&["c", "a", "b"], 20.0), ms(1050), true, GAP);
        assert_eq!(r.since, ms(1000), "the same rows: it goes on");
        let before = at(&r, r.progress(ms(1090)));
        r.lay(rows(&["a", "b"], 20.0), ms(1090), true, GAP);
        assert_eq!(r.since, ms(1090));
        let now = at(&r, 0.0);
        for (id, y, h) in &before {
            assert!(now.iter().any(|(i, ny, nh)| i == id && (ny - y).abs() < 0.01 && (nh - h).abs() < 0.01), "{id} jumped: {before:?} -> {now:?}");
        }
        r.lay(rows(&["a"], 20.0), ms(1120), true, GAP);
        let b = r.slots.iter().find(|s| s.id == "b").unwrap();
        assert!(b.way == Way::Gone && b.from.1 == 20.0, "b, going since the frame before, goes from where it shows");
        let c = r.slots.iter().find(|s| s.id == "c").unwrap();
        assert!(c.way == Way::Gone && c.from.1 > 0.0 && c.from.1 < 20.0, "c, closing, closes on from where it is: {c:?}");
    }

    // Not live (reduced motion, motion off, a snapshot), another screen,
    // too many rows coming, repeated ids, a row that cannot be cut opening:
    // at once. Rows without an id keep to the row before them.
    #[test]
    fn at_once_where_it_cannot_move() {
        let t0 = Instant::now();
        let ms = |n: u64| Some(t0 + Duration::from_millis(n));
        let base = || {
            let mut r = Reflow::default();
            r.lay(rows(&["a", "b"], 20.0), ms(0), true, GAP);
            r
        };
        let mut r = base();
        r.lay(rows(&["b"], 20.0), ms(1000), false, GAP);
        assert!(!r.running(ms(1000)) && r.slots.len() == 1, "not live");
        let mut r = base();
        r.lay(rows(&["b"], 20.0), None, true, GAP);
        assert!(!r.running(ms(1000)), "a snapshot");
        let mut r = base();
        r.clear();
        r.lay(rows(&["b"], 20.0), ms(1000), true, GAP);
        assert!(!r.running(ms(1000)), "another screen");
        let many: Vec<&'static str> = vec!["a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k"];
        let mut r = base();
        r.lay(rows(&many, 20.0), ms(1000), true, GAP);
        assert!(!r.running(ms(1000)), "nine rows coming");
        let mut r = base();
        r.lay(rows(&many[..10], 20.0), ms(1000), true, GAP);
        assert!(r.running(ms(1000)), "eight rows coming");
        let mut r = base();
        r.lay(rows(&["a", "a", "b"], 20.0), ms(1000), true, GAP);
        assert!(!r.running(ms(1000)), "an id twice");
        let mut r = base();
        let mut uncut = rows(&["a", "n", "b"], 20.0);
        uncut[1].clips = false;
        r.lay(uncut, ms(1000), true, GAP);
        assert!(!r.running(ms(1000)), "a row that cannot be cut opening");
        let mut r = base();
        let mut uncut = rows(&["n", "a", "b"], 20.0);
        uncut[1].clips = false;
        r.lay(uncut, ms(1000), true, GAP);
        assert!(r.running(ms(1000)), "one that cannot be cut only moving");

        let mut r = Reflow::default();
        r.lay(rows(&["a", "", "b", ""], 20.0), ms(0), true, GAP);
        r.lay(rows(&["", "b", ""], 20.0), ms(1000), true, GAP);
        let ids: Vec<(String, f32)> = r.slots.iter().map(|s| (s.id.clone(), s.from.0)).collect();
        assert_eq!(ids, [("a".into(), 0.0), ("".into(), 23.0), ("b".into(), 46.0), ("".into(), 69.0)], "the section after a keeps to it as it goes");
    }
}
