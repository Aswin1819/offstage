//! The Copilot key as a push-to-talk key for the agent. The overlay reads
//! the key from the keyboards without a grab, and runs offstage-stt while
//! the human talks.
//!
//! Hold the key to talk; let go to send. Double-tap to talk hands-free; tap
//! again to send. A lone short tap sends nothing.

use std::time::{Duration, Instant};

use evdev::{EventType, KeyCode};

/// The Copilot key sends Meta+Shift+F23.
pub const KEY: KeyCode = KeyCode::KEY_F23;
/// A press at least this long is a hold.
pub const HOLD: Duration = Duration::from_millis(350);
/// The second tap of a double-tap comes within this time.
pub const DOUBLE: Duration = Duration::from_millis(350);

#[derive(Debug, Clone, Copy, PartialEq)]
pub enum Gesture {
    Idle,
    Holding(Instant),
    TapWait(Instant),
    HandsFree,
}

#[derive(Debug, PartialEq)]
pub enum Action {
    None,
    /// Start listening: hold Right Ctrl, open the text box.
    Start,
    /// Stop listening and send the text that Wispr types.
    Send,
    /// Stop listening and send nothing.
    Cancel,
}

impl Gesture {
    /// key moves the gesture on a key press (down) or release.
    pub fn key(self, down: bool, now: Instant) -> (Gesture, Action) {
        use Gesture::*;
        match (self, down) {
            (Idle, true) => (Holding(now), Action::Start),
            (Holding(t), false) if now.duration_since(t) >= HOLD => (Idle, Action::Send),
            (Holding(_), false) => (TapWait(now), Action::None),
            (TapWait(_), true) => (HandsFree, Action::None),
            (HandsFree, true) => (Idle, Action::Send),
            (g, _) => (g, Action::None),
        }
    }

    /// tick ends a lone tap when no second tap came.
    pub fn tick(self, now: Instant) -> (Gesture, Action) {
        match self {
            Gesture::TapWait(t) if now.duration_since(t) >= DOUBLE => (Gesture::Idle, Action::Cancel),
            g => (g, Action::None),
        }
    }
}

/// watch reads KEY from every keyboard that has it, and calls on with true
/// on a press and false on a release. It returns how many keyboards it
/// watches.
pub fn watch(on: impl Fn(bool) + Send + Clone + 'static) -> usize {
    let mut n = 0;
    for (_, mut dev) in evdev::enumerate() {
        let name = dev.name().unwrap_or_default().to_string();
        // virtual keyboards advertise every key
        if name.contains("PTT") || name.contains("Wispr") || !dev.supported_keys().is_some_and(|k| k.contains(KEY)) {
            continue;
        }
        n += 1;
        let on = on.clone();
        std::thread::spawn(move || {
            while let Ok(events) = dev.fetch_events() {
                for ev in events {
                    // value 2 is autorepeat
                    if ev.event_type() == EventType::KEY && ev.code() == KEY.code() && ev.value() != 2 {
                        on(ev.value() == 1);
                    }
                }
            }
        });
    }
    n
}

/// LOCKERS are the screen lockers that locked() knows.
pub const LOCKERS: [&str; 4] = ["hyprlock", "swaylock", "gtklock", "waylock"];

/// locked reports whether a screen locker runs.
pub fn locked() -> bool {
    std::fs::read_dir("/proc").into_iter().flatten().flatten().any(|e| {
        std::fs::read_to_string(e.path().join("comm")).is_ok_and(|c| LOCKERS.contains(&c.trim()))
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    fn run(steps: &[(u64, Option<bool>)]) -> Vec<Action> {
        let t0 = Instant::now();
        let mut g = Gesture::Idle;
        let mut out = Vec::new();
        for &(ms, key) in steps {
            let now = t0 + Duration::from_millis(ms);
            let (ng, a) = match key {
                Some(down) => g.key(down, now),
                None => g.tick(now),
            };
            g = ng;
            if a != Action::None {
                out.push(a);
            }
        }
        out
    }

    #[test]
    fn hold_sends_on_release() {
        assert_eq!(run(&[(0, Some(true)), (100, None), (900, Some(false))]), [Action::Start, Action::Send]);
    }

    #[test]
    fn double_tap_is_hands_free_until_the_next_tap() {
        let steps = [(0, Some(true)), (80, Some(false)), (200, Some(true)), (260, Some(false)), (700, None), (5000, None),
            (6000, Some(true)), (6080, Some(false)), (7000, None)];
        assert_eq!(run(&steps), [Action::Start, Action::Send]);
    }

    #[test]
    fn lone_tap_cancels() {
        assert_eq!(run(&[(0, Some(true)), (80, Some(false)), (300, None), (500, None)]), [Action::Start, Action::Cancel]);
    }
}
