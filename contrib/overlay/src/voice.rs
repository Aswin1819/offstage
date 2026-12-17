//! The Copilot key as a push-to-talk key for Wispr Flow. The overlay reads
//! the key from the keyboards without a grab, and holds Right Ctrl down on a
//! virtual keyboard that Wispr watches. Disable that keyboard in Hyprland
//! (device offstage-ptt-keyboard), so that the held Right Ctrl never
//! reaches an app.
//!
//! Hold the key to talk; let go to send. Double-tap for auto mode: the
//! overlay keeps listening, and each pause ends a sentence that goes to the
//! agent as a task. Tap again to leave auto mode. A lone short tap asks
//! the agent to look at the screen and suggest what to do; during a task it
//! stops the task. Enter in an empty box asks for suggestions too. A click on the resting orb
//! opens the box for a typed task.
//!
//! The human always wins: during a task, any other key, button, touch or
//! pointer move on a real device stops the task.
//!
//! Wispr types a sentence into the focused text field. The overlay's text
//! box takes the keyboard only while Wispr types, and never while the agent
//! acts: the agent takes a lock around each action (acquire, release).

use std::collections::VecDeque;
use std::io;
use std::time::{Duration, Instant};

use evdev::uinput::VirtualDevice;
use evdev::{AttributeSet, BusType, EventType, InputEvent, InputId, KeyCode};

/// The Copilot key sends Meta+Shift+F23.
pub const KEY: KeyCode = KeyCode::KEY_F23;
/// A press at least this long is a hold.
pub const HOLD: Duration = Duration::from_millis(350);
/// The second tap of a double-tap comes within this time.
pub const DOUBLE: Duration = Duration::from_millis(350);
/// In auto mode, this much quiet after speech ends a sentence.
pub const PAUSE: Duration = Duration::from_millis(900);
/// Text that stays this long without a change is what Wispr typed.
pub const SETTLE: Duration = Duration::from_millis(300);
/// How long to wait for Wispr to type a sentence.
pub const TRANSCRIBE: Duration = Duration::from_secs(8);
/// After a cancelled sentence, the box keeps the keyboard this long, so
/// that Wispr's text does not land in an app.
pub const DISCARD: Duration = Duration::from_millis(2500);

#[derive(Debug, Clone, Copy, PartialEq)]
pub enum Gesture {
    Idle,
    Holding(Instant),
    TapWait(Instant),
    Auto,
}

#[derive(Debug, PartialEq)]
pub enum Action {
    None,
    /// Start listening.
    Start,
    /// Stop listening and send the sentence.
    Send,
    /// Stop listening and send nothing.
    Cancel,
    AutoOn,
    AutoOff,
}

impl Gesture {
    /// key moves the gesture on a key press (down) or release.
    pub fn key(self, down: bool, now: Instant) -> (Gesture, Action) {
        use Gesture::*;
        match (self, down) {
            (Idle, true) => (Holding(now), Action::Start),
            (Holding(t), false) if now.duration_since(t) >= HOLD => (Idle, Action::Send),
            (Holding(_), false) => (TapWait(now), Action::None),
            (TapWait(_), true) => (Auto, Action::AutoOn),
            (Auto, true) => (Idle, Action::AutoOff),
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

#[derive(Debug, Clone, Copy, PartialEq, Default)]
pub enum Phase {
    #[default]
    Off,
    /// Right Ctrl is down: Wispr records.
    Listening,
    /// The sentence is over; waiting for the agent to finish its action.
    Ending { discard: bool },
    /// The box has the keyboard; waiting for Wispr's text.
    Typing { since: Instant, discard: bool },
    /// The human types a task in the box: Enter sends it, Esc closes it.
    Writing,
}

/// Effect is what the overlay must do after a step of Voice.
#[derive(Debug, PartialEq)]
pub enum Effect {
    Latch(bool),    // hold or let go of Right Ctrl
    Keyboard(bool), // the box takes or gives back the keyboard (taking clears it)
    Show(bool),     // show or hide the box
    Hint(&'static str),
    Mic(bool), // measure the microphone level for pauses
    Send(String),
    Grant(usize), // the client may act now
    Say(&'static str),
    Stop,    // a lone tap during a task stops it
    Suggest, // a lone tap with no task: the agent suggests what to do
}

/// Voice is the state of talking to the agent.
#[derive(Debug)]
pub struct Voice {
    pub gesture: Gesture,
    pub auto: bool,
    pub phase: Phase,
    pub acting: Option<usize>, // the client that holds the action lock
    pending: VecDeque<usize>,
    heard: bool,
    last_voice: Option<Instant>,
    floor: Option<f32>,
    pub levels: VecDeque<f32>, // recent microphone levels, 0..1, newest last
    pub busy: bool,            // a task runs: a lone tap stops it
}

impl Default for Voice {
    fn default() -> Self {
        Voice { gesture: Gesture::Idle, auto: false, phase: Phase::Off, acting: None, pending: VecDeque::new(),
            heard: false, last_voice: None, floor: None, levels: VecDeque::new(), busy: false }
    }
}

const HINT_HOLD: &str = "Listening\u{2026} let go of the key to send";
const HINT_AUTO: &str = "Auto: listening. Pause to send; tap the key to stop";
const HINT_WAIT: &str = "Waiting for the agent to finish its step\u{2026}";
const HINT_TYPING: &str = "Typing\u{2026}";
const HINT_WRITE: &str = "Type a task. Enter sends it; Esc closes";

impl Voice {
    pub fn key(&mut self, down: bool, now: Instant) -> Vec<Effect> {
        let (g, a) = self.gesture.key(down, now);
        self.gesture = g;
        self.act(a)
    }

    fn act(&mut self, a: Action) -> Vec<Effect> {
        match a {
            Action::Start if self.phase == Phase::Off => {
                self.phase = Phase::Listening;
                self.heard = false;
                vec![Effect::Latch(true), Effect::Show(true), Effect::Hint(HINT_HOLD)]
            }
            Action::Start => {
                self.gesture = Gesture::Idle; // still typing the last sentence
                vec![]
            }
            Action::Send => self.end(false),
            Action::Cancel => self.end(true),
            Action::AutoOn => {
                self.auto = true;
                self.heard = false;
                vec![Effect::Mic(true), Effect::Hint(HINT_AUTO)]
            }
            Action::AutoOff => {
                self.auto = false;
                let heard = self.heard;
                let mut fx = vec![Effect::Mic(false)];
                fx.extend(self.end(!heard));
                fx
            }
            Action::None => vec![],
        }
    }

    /// write opens the box for a typed task (a click on the orb).
    pub fn write(&mut self) -> Vec<Effect> {
        if self.phase != Phase::Off || self.auto {
            return vec![];
        }
        self.phase = Phase::Writing;
        vec![Effect::Keyboard(true), Effect::Show(true), Effect::Hint(HINT_WRITE)]
    }

    /// end ends the sentence that Wispr records.
    fn end(&mut self, discard: bool) -> Vec<Effect> {
        if self.phase != Phase::Listening {
            return vec![];
        }
        self.phase = Phase::Ending { discard };
        if self.acting.is_some() { vec![Effect::Hint(HINT_WAIT)] } else { vec![] }
    }

    /// level takes the microphone level (RMS, 0..1) in auto mode.
    pub fn level(&mut self, rms: f32, now: Instant) {
        // the noise floor follows a quiet room at once and a loud one slowly
        let floor = self.floor.map_or(rms, |f| if rms < f { rms } else { f + (rms - f) * 0.002 });
        self.floor = Some(floor);
        if self.phase == Phase::Listening && rms > (floor * 3.0).max(0.015) {
            self.heard = true;
            self.last_voice = Some(now);
        }
        self.levels.push_back((rms * 8.0).min(1.0));
        while self.levels.len() > 40 {
            self.levels.pop_front();
        }
    }

    /// tick moves the voice on with time. text is the box's text and
    /// changed the time it last changed; enter and esc are key presses in
    /// the box.
    pub fn tick(&mut self, now: Instant, text: &str, changed: Option<Instant>, enter: bool, esc: bool) -> Vec<Effect> {
        let (g, a) = self.gesture.tick(now);
        self.gesture = g;
        let stop = a == Action::Cancel && self.busy;
        let suggest = a == Action::Cancel && !self.busy && !self.auto;
        let mut fx = self.act(a);
        if stop {
            fx.push(Effect::Stop);
        } else if suggest {
            fx.push(Effect::Suggest);
        }
        if self.auto && self.phase == Phase::Listening && self.heard && self.last_voice.is_some_and(|t| now.duration_since(t) >= PAUSE) {
            fx.extend(self.end(false));
        }
        match self.phase {
            Phase::Ending { discard } if self.acting.is_none() => {
                self.phase = Phase::Typing { since: now, discard };
                fx.extend([Effect::Latch(false), Effect::Keyboard(true), Effect::Hint(HINT_TYPING)]);
            }
            Phase::Typing { since, discard } => {
                let age = now.duration_since(since);
                let text = text.trim();
                if esc {
                    self.auto = false;
                    fx.push(Effect::Mic(false));
                    fx.extend(self.typed(None));
                } else if discard {
                    if age >= DISCARD {
                        fx.extend(self.typed(None));
                    }
                } else if !text.is_empty() && (enter || changed.is_some_and(|c| now.duration_since(c) >= SETTLE)) {
                    fx.extend(self.typed(Some(text.to_string())));
                } else if age >= TRANSCRIBE {
                    fx.push(Effect::Say("I didn't catch that."));
                    fx.extend(self.typed(None));
                }
            }
            Phase::Writing if esc => fx.extend(self.typed(None)),
            Phase::Writing if enter && !text.trim().is_empty() => fx.extend(self.typed(Some(text.trim().to_string()))),
            Phase::Writing if enter && !self.busy => {
                fx.extend(self.typed(None));
                fx.push(Effect::Suggest);
            }
            _ => {}
        }
        fx
    }

    /// typed ends Typing: it sends the sentence, then listens again in auto
    /// mode, and lets a waiting client act.
    fn typed(&mut self, text: Option<String>) -> Vec<Effect> {
        let mut fx = vec![Effect::Keyboard(false)];
        if let Some(t) = text {
            fx.push(Effect::Send(t));
        }
        if self.auto {
            self.phase = Phase::Listening;
            self.heard = false;
            fx.extend([Effect::Latch(true), Effect::Hint(HINT_AUTO)]);
        } else {
            self.phase = Phase::Off;
            self.gesture = Gesture::Idle;
            fx.push(Effect::Show(false));
        }
        if let Some(id) = self.pending.pop_front() {
            self.acting = Some(id);
            fx.push(Effect::Grant(id));
        }
        fx
    }

    /// acquire asks for the action lock for client id.
    pub fn acquire(&mut self, id: usize) -> Vec<Effect> {
        if matches!(self.phase, Phase::Typing { .. } | Phase::Writing) {
            self.pending.push_back(id);
            return vec![];
        }
        self.acting = Some(id);
        vec![Effect::Grant(id)]
    }

    /// release gives the action lock back. A client that goes away
    /// releases it too.
    pub fn release(&mut self, id: usize) {
        if self.acting == Some(id) {
            self.acting = None;
        }
        self.pending.retain(|&p| p != id);
    }

    /// active is true while the box shows.
    pub fn active(&self) -> bool {
        self.phase != Phase::Off || self.auto
    }

    /// listening is true while the human talks or Wispr's text comes: the
    /// box is then hidden, and the orb in the corner shows it.
    pub fn listening(&self) -> bool {
        self.active() && self.phase != Phase::Writing
    }
}

/// Input is what the human does on a real keyboard or pointer.
#[derive(Debug, PartialEq)]
pub enum Input {
    /// The Copilot key goes down (true) or up.
    Copilot(bool),
    /// Any other key, a button, a touch or a mouse move: the human takes
    /// over.
    Other,
}

/// MODIFIERS alone are no input: the Copilot key sends Meta and Shift.
const MODIFIERS: [KeyCode; 8] = [
    KeyCode::KEY_LEFTMETA, KeyCode::KEY_RIGHTMETA, KeyCode::KEY_LEFTSHIFT, KeyCode::KEY_RIGHTSHIFT,
    KeyCode::KEY_LEFTCTRL, KeyCode::KEY_RIGHTCTRL, KeyCode::KEY_LEFTALT, KeyCode::KEY_RIGHTALT,
];

/// MOVE is how far a pointer moves, in device units, before it counts.
const MOVE: i32 = 30;

/// real reports whether a device is hardware: virtual keyboards (Wispr's,
/// ours, offstage-hotkey) have no physical path or a uinput one.
fn real(name: &str, phys: &str) -> bool {
    let n = name.to_lowercase();
    !phys.is_empty() && !phys.contains("uinput") && !n.contains("wispr") && !n.contains("ptt") && !n.contains("offstage")
}

/// input turns one event into Input. moved sums pointer motion until it
/// counts.
fn input(ev: &InputEvent, moved: &mut i32) -> Option<Input> {
    match ev.event_type() {
        // value 2 is autorepeat
        EventType::KEY if ev.code() == KEY.code() && ev.value() != 2 => Some(Input::Copilot(ev.value() == 1)),
        EventType::KEY if ev.value() == 1 && !MODIFIERS.iter().any(|m| m.code() == ev.code()) => Some(Input::Other),
        EventType::RELATIVE => {
            *moved += ev.value().abs();
            (*moved > MOVE).then(|| {
                *moved = 0;
                Input::Other
            })
        }
        _ => None,
    }
}

/// watch reads the human's real keyboards and pointers without a grab, and
/// calls on with each Input. It returns how many keyboards have KEY.
pub fn watch(on: impl Fn(Input) + Send + Clone + 'static) -> usize {
    let mut n = 0;
    for (_, mut dev) in evdev::enumerate() {
        let (name, phys) = (dev.name().unwrap_or_default().to_string(), dev.physical_path().unwrap_or_default().to_string());
        if !real(&name, &phys) || (dev.supported_keys().is_none() && dev.supported_relative_axes().is_none()) {
            continue;
        }
        n += dev.supported_keys().is_some_and(|k| k.contains(KEY)) as usize;
        let on = on.clone();
        std::thread::spawn(move || {
            let mut moved = 0;
            while let Ok(events) = dev.fetch_events() {
                for ev in events {
                    if let Some(i) = input(&ev, &mut moved) {
                        on(i);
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

/// Ptt is the virtual keyboard that holds Right Ctrl for Wispr.
pub struct Ptt {
    dev: VirtualDevice,
    down: bool,
}

impl Ptt {
    pub fn new() -> io::Result<Ptt> {
        // udev tags a device as a keyboard only when it looks like one, and
        // Wispr only watches keyboards
        let keys: AttributeSet<KeyCode> = (1..250).map(KeyCode::new).collect();
        let dev = VirtualDevice::builder()?
            .name("Offstage PTT Keyboard")
            .input_id(InputId::new(BusType::BUS_USB, 0x1d6b, 0x0104, 1))
            .with_keys(&keys)?
            .build()?;
        Ok(Ptt { dev, down: false })
    }

    pub fn set(&mut self, down: bool) {
        if down != self.down {
            self.down = down;
            let key = |k: KeyCode, v: i32| InputEvent::new(EventType::KEY.0, k.code(), v);
            let mods = [KeyCode::KEY_LEFTMETA, KeyCode::KEY_LEFTSHIFT, KeyCode::KEY_F23];
            // The Copilot key holds Win+Shift+F23, and Wispr ignores Right Ctrl
            // while other keys are down. A press and release here clears them
            // for Wispr; Hyprland ignores this device.
            let mut batches = vec![vec![key(KeyCode::KEY_RIGHTCTRL, down as i32)]];
            if down {
                batches.insert(0, mods.iter().map(|&k| key(k, 1)).collect());
                batches.insert(1, mods.iter().map(|&k| key(k, 0)).collect());
            }
            for b in batches {
                if let Err(e) = self.dev.emit(&b) {
                    eprintln!("offstage-overlay: push-to-talk key: {e}");
                }
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn ms(t0: Instant, n: u64) -> Instant {
        t0 + Duration::from_millis(n)
    }

    #[test]
    fn hold_sends_on_release() {
        let t0 = Instant::now();
        let mut v = Voice::default();
        assert_eq!(v.key(true, t0), [Effect::Latch(true), Effect::Show(true), Effect::Hint(HINT_HOLD)]);
        assert!(v.listening(), "holding the key: the box hides and the orb shows it");
        assert!(v.key(false, ms(t0, 900)).is_empty());
        let fx = v.tick(ms(t0, 916), "", None, false, false);
        assert!(fx.contains(&Effect::Latch(false)) && fx.contains(&Effect::Keyboard(true)), "{fx:?}");
        let fx = v.tick(ms(t0, 3000), "open files", Some(ms(t0, 2000)), false, false);
        assert!(fx.contains(&Effect::Send("open files".into())) && fx.contains(&Effect::Show(false)), "{fx:?}");
        assert_eq!(v.phase, Phase::Off);
    }

    #[test]
    fn voice_tap_during_task_stops_it() {
        let t0 = Instant::now();
        let mut v = Voice { busy: true, ..Voice::default() };
        v.key(true, t0);
        v.key(false, ms(t0, 80));
        assert!(v.tick(ms(t0, 500), "", None, false, false).contains(&Effect::Stop));
        let mut idle = Voice::default();
        idle.key(true, t0);
        idle.key(false, ms(t0, 80));
        let fx = idle.tick(ms(t0, 500), "", None, false, false);
        assert!(!fx.contains(&Effect::Stop) && fx.contains(&Effect::Suggest), "an idle tap asks for suggestions: {fx:?}");
    }

    #[test]
    fn voice_real_input_only_from_hardware() {
        assert!(real("AT Translated Set 2 keyboard", "isa0060/serio0/input0"));
        assert!(real("TPPS/2 Synaptics TrackPoint", "isa0060/serio1/input0"));
        for (name, phys) in [("Wispr PTT Keyboard", "py-evdev-uinput"), ("Wispr Flow Linux Helper", ""), ("Offstage PTT Keyboard", ""), ("offstage-hotkey", "")] {
            assert!(!real(name, phys), "{name}");
        }
        let key = |code: KeyCode, v| InputEvent::new(EventType::KEY.0, code.code(), v);
        let mut moved = 0;
        assert_eq!(input(&key(KEY, 1), &mut moved), Some(Input::Copilot(true)));
        assert_eq!(input(&key(KeyCode::KEY_LEFTMETA, 1), &mut moved), None);
        assert_eq!(input(&key(KeyCode::KEY_ESC, 1), &mut moved), Some(Input::Other));
        assert_eq!(input(&key(KeyCode::KEY_A, 2), &mut moved), None);
        let rel = |v| InputEvent::new(EventType::RELATIVE.0, 0, v);
        assert_eq!(input(&rel(20), &mut moved), None); // a small nudge is no take-over
        assert_eq!(input(&rel(-15), &mut moved), Some(Input::Other));
    }

    #[test]
    fn lone_tap_discards() {
        let t0 = Instant::now();
        let mut v = Voice::default();
        v.key(true, t0);
        v.key(false, ms(t0, 80));
        v.tick(ms(t0, 500), "", None, false, false);
        assert!(matches!(v.phase, Phase::Typing { discard: true, .. }));
        let fx = v.tick(ms(t0, 3100), "junk", Some(ms(t0, 1000)), false, false);
        assert!(!fx.iter().any(|f| matches!(f, Effect::Send(_))), "{fx:?}");
        assert_eq!(v.phase, Phase::Off);
    }

    #[test]
    fn auto_mode_sends_each_sentence_and_listens_again() {
        let t0 = Instant::now();
        let mut v = Voice::default();
        v.key(true, t0);
        v.key(false, ms(t0, 80));
        assert_eq!(v.key(true, ms(t0, 200)), [Effect::Mic(true), Effect::Hint(HINT_AUTO)]);
        v.key(false, ms(t0, 260));
        for i in 0..20 {
            v.level(0.001, ms(t0, 300 + i * 50)); // quiet room
        }
        v.level(0.2, ms(t0, 1400)); // speech
        assert!(v.tick(ms(t0, 2000), "", None, false, false).is_empty(), "a short gap is not a pause");
        let fx = v.tick(ms(t0, 2700), "", None, false, false);
        assert!(fx.contains(&Effect::Keyboard(true)), "{fx:?}");
        let fx = v.tick(ms(t0, 4500), "open files", Some(ms(t0, 3600)), false, false);
        assert!(fx.contains(&Effect::Send("open files".into())) && fx.contains(&Effect::Latch(true)), "{fx:?}");
        assert_eq!(v.phase, Phase::Listening);
        // tap: leave auto mode with nothing said
        v.key(true, ms(t0, 5000));
        assert!(!v.auto);
    }

    #[test]
    fn voice_orb_click_opens_typing_box() {
        let t0 = Instant::now();
        let mut v = Voice::default();
        assert_eq!(v.write(), [Effect::Keyboard(true), Effect::Show(true), Effect::Hint(HINT_WRITE)]);
        assert!(v.active() && !v.listening(), "a typed task shows the box");
        assert!(v.active());
        assert!(v.acquire(3).is_empty(), "the agent must wait while the human types");
        assert!(v.tick(ms(t0, 60_000), "open fi", Some(t0), false, false).is_empty(), "no timeout, no send on a pause");
        let fx = v.tick(ms(t0, 60_100), "open files", Some(t0), true, false);
        assert!(fx.contains(&Effect::Send("open files".into())) && fx.contains(&Effect::Grant(3)), "{fx:?}");
        assert_eq!(v.phase, Phase::Off);
        v.write();
        let fx = v.tick(ms(t0, 61_000), "never mind", Some(t0), false, true);
        assert!(!fx.iter().any(|f| matches!(f, Effect::Send(_))) && fx.contains(&Effect::Show(false)), "{fx:?}");
    }

    #[test]
    fn agent_action_and_typing_never_overlap() {
        let t0 = Instant::now();
        let mut v = Voice::default();
        assert_eq!(v.acquire(7), [Effect::Grant(7)]);
        v.key(true, t0);
        v.key(false, ms(t0, 900));
        let fx = v.tick(ms(t0, 916), "", None, false, false);
        assert!(!fx.contains(&Effect::Keyboard(true)), "the box must wait for the agent: {fx:?}");
        v.release(7);
        let fx = v.tick(ms(t0, 932), "", None, false, false);
        assert!(fx.contains(&Effect::Keyboard(true)), "{fx:?}");
        assert!(v.acquire(7).is_empty(), "the agent must wait for Wispr's text");
        let fx = v.tick(ms(t0, 3000), "hi", Some(ms(t0, 2000)), false, false);
        assert!(fx.contains(&Effect::Grant(7)), "{fx:?}");
    }
}
