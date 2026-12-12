//! The panel's refresh rate (08-display-adaptive-refresh.md): phone-displayd
//! chooses it and the shell passes it on ("rate"). The live display
//! switches the panel to the mode of that rate (kms.rs) and hands frames
//! over at its vertical blanks where page flips wait for one, else a period
//! of the mode it runs at after the last (`wait`), on the CPU and the GPU
//! path alike: motion never takes steps more often than the panel shows
//! them. The renderer says when it begins and ends animating ("motion"),
//! which asks for the high rate. The shell may cap the frames a second
//! under the panel's rate ("fps", a hot phone: shell/thermal.go): motion
//! then steps a frame of the cap at a time, the panel's mode unchanged.

use std::time::Duration;

/// The rate until the shell says otherwise: the baseline panel's.
pub const DEFAULT_HZ: u32 = 60;

pub struct Pace {
    hz: u32,
    /// The shell's cap ("fps"), 0 none.
    cap: u32,
    moving: bool,
}

impl Default for Pace {
    fn default() -> Pace {
        Pace { hz: DEFAULT_HZ, cap: 0, moving: false }
    }
}

/// One frame of a panel at hz.
pub fn period(hz: u32) -> Duration {
    Duration::from_nanos(1_000_000_000 / u64::from(hz.clamp(1, 1000)))
}

/// How long to wait before showing the next frame, `since` the last one
/// shown, on a panel whose frames last `period`: none once it has passed.
pub fn wait(period: Duration, since: Duration) -> Duration {
    period.saturating_sub(since)
}

impl Pace {
    pub fn period(&self) -> Duration {
        period(self.hz)
    }

    /// How often motion takes a step: a frame of the panel, or of the
    /// shell's cap where that is longer.
    pub fn step(&self) -> Duration {
        match self.cap {
            0 => self.period(),
            cap => self.period().max(period(cap)),
        }
    }

    /// The rate the shell said; false for none a panel has.
    pub fn set(&mut self, hz: u32) -> bool {
        if !(1..=1000).contains(&hz) {
            return false;
        }
        self.hz = hz;
        true
    }

    /// The shell's cap ("fps"): at most fps frames a second, 0 none; false
    /// for one out of range.
    pub fn cap(&mut self, fps: u32) -> bool {
        if fps > 1000 {
            return false;
        }
        self.cap = fps;
        true
    }

    /// An animation began (on) or the motion settled: the message for the
    /// shell when that changes.
    pub fn motion(&mut self, on: bool) -> Option<serde_json::Value> {
        if on == self.moving {
            return None;
        }
        self.moving = on;
        Some(serde_json::json!({"t": "motion", "on": on}))
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn the_period_is_the_panels() {
        assert_eq!(period(60), Duration::from_nanos(16_666_666));
        assert_eq!(period(120), Duration::from_nanos(8_333_333));
        assert_eq!(period(90), Duration::from_nanos(11_111_111));
        assert_eq!(period(0), Duration::from_secs(1), "clamped, never a division by zero");
        let mut p = Pace::default();
        assert_eq!(p.period(), period(60));
        assert!(p.set(120));
        assert_eq!(p.period(), period(120));
        assert!(!p.set(0) && !p.set(5000));
        assert_eq!(p.period(), period(120), "a rate refused leaves the one before");
    }

    // The shell's cap lengthens motion's steps, never the panel's frame;
    // one above the panel's rate changes nothing, 0 lifts it.
    #[test]
    fn a_cap_slows_the_steps_not_the_panel() {
        let mut p = Pace::default();
        assert!(p.set(120) && p.cap(30));
        assert_eq!((p.period(), p.step()), (period(120), period(30)));
        assert!(p.set(60));
        assert_eq!(p.step(), period(30), "the cap outlives a new rate");
        assert!(p.cap(90));
        assert_eq!(p.step(), period(60), "a cap above the panel's rate");
        assert!(p.cap(0));
        assert_eq!(p.step(), period(60));
        assert!(!p.cap(5000));
        assert_eq!(p.step(), period(60), "a cap refused leaves the one before");
    }

    #[test]
    fn motion_is_said_once_each_way() {
        let mut p = Pace::default();
        assert_eq!(p.motion(false), None, "nothing moved");
        assert_eq!(p.motion(true), Some(serde_json::json!({"t": "motion", "on": true})));
        assert_eq!(p.motion(true), None);
        assert_eq!(p.motion(false), Some(serde_json::json!({"t": "motion", "on": false})));
        assert_eq!(p.motion(false), None);
    }

    // Frames closer than a period wait for the rest of it: at 60 Hz no
    // more than 60 a second reach the panel, at 120 no more than 120.
    #[test]
    fn frames_wait_for_the_period() {
        assert_eq!(wait(period(60), Duration::from_millis(4)), period(60) - Duration::from_millis(4));
        assert_eq!(wait(period(60), Duration::from_millis(20)), Duration::ZERO);
        assert_eq!(wait(period(120), Duration::from_millis(4)), period(120) - Duration::from_millis(4));
        assert_eq!(wait(period(120), Duration::from_millis(9)), Duration::ZERO);
        for hz in [60, 120] {
            let (mut t, mut shown) = (Duration::ZERO, 0);
            let mut last = None::<Duration>;
            // Frames offered every 2 ms for a second.
            while t < Duration::from_secs(1) {
                if last.is_none_or(|l| wait(period(hz), t - l).is_zero()) {
                    shown += 1;
                    last = Some(t);
                }
                t += Duration::from_millis(2);
            }
            assert!(shown <= hz as usize && shown > hz as usize / 2, "{shown} frames shown in a second at {hz} Hz");
        }
    }
}
