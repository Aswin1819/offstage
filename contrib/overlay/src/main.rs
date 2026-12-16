//! offstage-overlay draws what the offstage agent does on the human's
//! screen: an agent cursor, click rings, a speech bubble and an approval
//! card. It is a click-through layer-shell surface on Hyprland. Only the
//! card and the Stop pill take input.
//!
//! Coordinates are global logical pixels, as offstage's desktop tools use.
//! Control: JSON lines on the Unix socket $OFFSTAGE_OVERLAY_SOCK, default
//! $XDG_RUNTIME_DIR/offstage-overlay.sock.
//!   {"cursor":[x,y]}   glide the agent cursor there
//!   {"click":[x,y]}    ring at x,y
//!   {"say":"text"}     bubble next to the agent cursor ("" hides it)
//!   {"ask":"text"}     approval card; the reply line is {"answer":"yes"|"no"}
//!   {"show":{"title":"..","text":"..","image":"/path.png"}}
//!                      a panel with a close button; null closes it
//!   {"quit":true}
//!   {"listen":true}    this client takes tasks: the Copilot key opens a
//!                      text box, Wispr Flow types into it, and the overlay
//!                      sends {"task":"text"} (see voice.rs)
//!   {"busy":bool}      with a listener: a task runs; the agent cursor,
//!                      bubble and Stop pill hide 10 s after it ends
//!   {"acquire":true}   ask to act on the screen; the reply {"granted":true}
//!                      comes when the text box does not hold the keyboard
//!   {"release":true}   the action is done
//! A press on the Stop pill sends {"stop":true} to every client.
//! The overlay exits after 120 s with no message, no open card and no
//! listener.

use std::cell::{Cell, RefCell};
use std::collections::HashSet;
use std::f64::consts::PI;
use std::io::{BufRead, BufReader, Write};
use std::os::unix::fs::PermissionsExt;
use std::os::unix::net::{UnixListener, UnixStream};
use std::rc::Rc;
use std::sync::mpsc;
use std::time::{Duration, Instant};

use gtk4::cairo::{self, Context, FontSlant, FontWeight, RectangleInt, Region};
use gtk4::prelude::*;
use gtk4::{gdk, glib};
use gdk::prelude::GdkCairoContextExt;
use gtk4_layer_shell::{Edge, KeyboardMode, Layer, LayerShell};
use serde_json::Value;
use voice::{Effect, Voice};

mod voice;

const WHITE: (f64, f64, f64) = (1.0, 1.0, 1.0);
const DARK: (f64, f64, f64) = (0.07, 0.08, 0.1);
const AMBER: (f64, f64, f64) = (1.0, 0.75, 0.2);
const RED: (f64, f64, f64) = (0.9, 0.35, 0.35);
const CARD: (f64, f64) = (380.0, 130.0);
const PILL: (f64, f64) = (84.0, 30.0);
const IDLE: Duration = Duration::from_secs(120);
const BOX: (f64, f64) = (560.0, 48.0);
const BOX_BOTTOM: f64 = 200.0;
/// A mark stays on the screen this long.
const MARK: f64 = 6.0;
const TRAIL: f64 = 0.8;
const RING: f64 = 1.0;
const POP: f64 = 0.45; // the agent and the bubble pop in
const FADE: f64 = 0.35; // and fade out
static EPOCH: std::sync::OnceLock<Instant> = std::sync::OnceLock::new();

/// Look is the overlay's colours and cursor speed, from
/// $XDG_CONFIG_HOME/offstage/overlay.json, for example
/// {"colors": ["#2ed4bf", "#9478ff"], "glide": 0.7}.
struct Look {
    a: (f64, f64, f64), // the first colour of the glow, teal by default
    b: (f64, f64, f64), // the second, violet by default
    glide: f64,         // seconds the agent cursor takes to reach a point
}

impl Look {
    fn parse(v: &Value) -> Look {
        let hex = |i: usize, d| {
            let h = v["colors"][i].as_str().unwrap_or("").trim_start_matches('#');
            let c = |k: usize| h.get(k..k + 2).and_then(|x| u8::from_str_radix(x, 16).ok()).map(|n| n as f64 / 255.0);
            match (h.len(), c(0), c(2), c(4)) {
                (6, Some(r), Some(g), Some(b)) => (r, g, b),
                _ => d,
            }
        };
        Look {
            a: hex(0, (0.18, 0.83, 0.75)),
            b: hex(1, (0.58, 0.47, 1.0)),
            glide: v["glide"].as_f64().filter(|g| (0.05..=5.0).contains(g)).unwrap_or(0.7),
        }
    }
    fn css(&self, (r, g, b): (f64, f64, f64)) -> String {
        format!("{},{},{}", (r * 255.0) as u8, (g * 255.0) as u8, (b * 255.0) as u8)
    }
}

fn look() -> &'static Look {
    static LOOK: std::sync::OnceLock<Look> = std::sync::OnceLock::new();
    LOOK.get_or_init(|| {
        let dir = std::env::var("XDG_CONFIG_HOME").unwrap_or_else(|_| format!("{}/.config", std::env::var("HOME").unwrap_or_default()));
        let v = std::fs::read_to_string(format!("{dir}/offstage/overlay.json")).ok().and_then(|t| serde_json::from_str(&t).ok()).unwrap_or(Value::Null);
        Look::parse(&v)
    })
}

enum Event {
    Client(UnixStream),
    Message(Value, usize),
    Gone(usize),
    Key(bool),
    Human, // real input from the human, other than the Copilot key
    Level(f32),
}

/// Spark is a glowing particle: the cursor sheds them as it moves, and a
/// click bursts them.
struct Spark {
    x: f64,
    y: f64,
    vx: f64,
    vy: f64,
    born: Instant,
    life: f64,
    size: f64,
    hue: f64, // 0 teal .. 1 violet
}

#[derive(Default)]
struct State {
    pos: (f64, f64),
    from: (f64, f64),
    to: (f64, f64),
    moved: Option<Instant>,
    trail: Vec<(f64, f64, Instant)>,
    rings: Vec<(f64, f64, Instant, bool)>, // bool: its sparks burst already
    sparks: Vec<Spark>,
    marks: Vec<(f64, f64, bool, String, Instant)>, // x, y, arrow (else circle), label, shown at
    seed: u64,
    bubble_at: Option<(f64, f64)>, // the bubble follows the cursor softly
    shown_at: Option<Instant>,
    hidden_at: Option<Instant>,
    last_frame: Option<Instant>,
    blank: bool, // the last frame drew nothing
    frames: u64,
    bubble: String,
    ask: Option<(String, usize)>,
    ask_until: Option<Instant>, // a countdown card: the action runs at this time
    clients: Vec<Option<UnixStream>>,
    size: (f64, f64),
    origin: Option<(f64, f64)>, // global logical position of the overlay's monitor
    region_size: (f64, f64), // size when the input region was last set
    listeners: HashSet<usize>,
    busy: bool,
    shown_until: Option<Instant>, // with a listener and no task: show the agent until then
    voice: Voice,
    mic: Option<std::process::Child>,
    bubble_since: Option<Instant>,
    shown: bool,
    panel: Option<Panel>,
}

/// Panel is what the agent shows the human: a title, text in a fixed-width
/// font and an optional picture.
struct Panel {
    title: String,
    lines: Vec<String>,
    image: Option<gtk4::gdk_pixbuf::Pixbuf>,
}

const PANEL_W: f64 = 600.0;
const PANEL_LINE: f64 = 19.0;
const PANEL_CHARS: usize = 70; // a 13 px fixed-width font fits this many in the panel

impl Panel {
    fn new(v: &Value) -> Option<Panel> {
        let title = v["title"].as_str()?.chars().take(80).collect();
        let mut lines = vec![];
        for l in v["text"].as_str().unwrap_or("").replace('\t', "    ").lines() {
            // break at the last space that fits, else mid-word
            let mut rest: Vec<char> = l.chars().collect();
            loop {
                if rest.len() <= PANEL_CHARS {
                    lines.push(rest.into_iter().collect());
                    break;
                }
                let cut = rest[..=PANEL_CHARS].iter().rposition(|c| *c == ' ').filter(|&i| i > 0).unwrap_or(PANEL_CHARS);
                lines.push(rest[..cut].iter().collect());
                rest = rest[cut..].iter().skip_while(|c| **c == ' ').copied().collect();
            }
        }
        let image = v["image"].as_str().filter(|p| !p.is_empty()).and_then(|p| {
            gtk4::gdk_pixbuf::Pixbuf::from_file_at_scale(p, (PANEL_W - 32.0) as i32, 340, true).ok()
        });
        Some(Panel { title, lines, image })
    }
}

impl State {
    fn card(&self) -> (f64, f64, f64, f64) {
        ((self.size.0 - CARD.0) / 2.0, self.size.1 - CARD.1 - 60.0, CARD.0, CARD.1)
    }
    /// panel returns where the panel is, and how many text lines fit.
    fn panel(&self) -> Option<((f64, f64, f64, f64), usize)> {
        let p = self.panel.as_ref()?;
        let img = p.image.as_ref().map_or(0.0, |i| i.height() as f64 + 12.0);
        let room = ((self.size.1 - 48.0 - 72.0 - img) / PANEL_LINE).max(0.0) as usize;
        let n = p.lines.len().min(room);
        Some(((24.0, 24.0, PANEL_W, 60.0 + img + n as f64 * PANEL_LINE + 12.0), n))
    }
    /// close is the panel's close button.
    fn close(&self) -> Option<(f64, f64, f64, f64)> {
        self.panel().map(|((x, y, w, _), _)| (x + w - 40.0, y + 10.0, 30.0, 30.0))
    }
    fn pill(&self) -> (f64, f64, f64, f64) {
        (self.size.0 - PILL.0 - 24.0, 24.0, PILL.0, PILL.1)
    }
    fn text_box(&self) -> (f64, f64, f64, f64) {
        ((self.size.0 - BOX.0) / 2.0, self.size.1 - BOX.1 - BOX_BOTTOM, BOX.0, BOX.1)
    }
    /// show_agent is false when a listener waits for the human: the
    /// cursor, bubble and pill then stay off the screen.
    fn show_agent(&self, now: Instant) -> bool {
        self.listeners.is_empty() || self.busy || self.shown_until.is_some_and(|t| now < t)
    }
    /// voice_epoch is a fixed time for animations that loop.
    fn voice_epoch(&self) -> Instant {
        *EPOCH.get_or_init(Instant::now)
    }
    /// rand returns a number in 0..1 (xorshift; looks are all it needs).
    fn rand(&mut self) -> f64 {
        if self.seed == 0 {
            self.seed = 0x9e37_79b9_7f4a_7c15;
        }
        self.seed ^= self.seed << 13;
        self.seed ^= self.seed >> 7;
        self.seed ^= self.seed << 17;
        (self.seed >> 11) as f64 / (1u64 << 53) as f64
    }
    fn spark(&mut self, x: f64, y: f64, speed: f64, life: f64, size: f64) {
        let a = self.rand() * 2.0 * PI;
        let v = speed * (0.4 + 0.6 * self.rand());
        let (life, size, hue) = (life * (0.6 + 0.4 * self.rand()), size * (0.6 + 0.6 * self.rand()), self.rand());
        self.sparks.push(Spark { x, y, vx: v * a.cos(), vy: v * a.sin(), born: Instant::now(), life, size, hue });
    }
    /// visible is how much of the agent shows: 0 hidden, 1 shown, between
    /// while it pops in or fades out.
    fn visible(&self, now: Instant) -> f64 {
        if self.shown {
            self.shown_at.map_or(1.0, |t| (now.duration_since(t).as_secs_f64() / POP).min(1.0))
        } else {
            self.hidden_at.map_or(0.0, |t| (1.0 - now.duration_since(t).as_secs_f64() / FADE).max(0.0))
        }
    }
    /// resting is true while a listener waits for the human: the orb then
    /// hovers in the corner.
    fn resting(&self) -> bool {
        !self.listeners.is_empty() && !self.shown && self.size.0 > 0.0
    }
    fn rest(&self) -> (f64, f64) {
        (self.size.0 - 64.0, self.size.1 - 64.0)
    }
    /// orb is the area of the resting orb: a click there opens the box.
    fn orb(&self) -> (f64, f64, f64, f64) {
        let (x, y) = self.rest();
        (x - 36.0, y - 36.0, 72.0, 72.0)
    }
    /// animating is true while anything on the overlay moves or shows.
    fn animating(&self, now: Instant) -> bool {
        self.visible(now) > 0.0 || self.voice.auto || !self.rings.is_empty() || !self.sparks.is_empty() || !self.trail.is_empty() || !self.marks.is_empty() || self.ask.is_some()
    }
    fn send(&mut self, client: usize, line: &str) {
        if let Some(Some(s)) = self.clients.get_mut(client) {
            if writeln!(s, "{line}").is_err() {
                self.clients[client] = None;
            }
        }
    }
}

fn main() -> glib::ExitCode {
    if std::env::args().nth(1).as_deref() == Some("--write") {
        // the launcher icon: ask the running overlay to open the box
        for _ in 0..50 {
            if let Ok(mut c) = UnixStream::connect(socket_path()) {
                return if writeln!(c, r#"{{"write":true}}"#).is_ok() { glib::ExitCode::SUCCESS } else { glib::ExitCode::FAILURE };
            }
            std::thread::sleep(Duration::from_millis(100));
        }
        eprintln!("offstage-overlay: no overlay at {}: start the agent first (offstage agent -serve)", socket_path());
        return glib::ExitCode::FAILURE;
    }
    let app = gtk4::Application::builder()
        .application_id("dev.offstage.overlay")
        .flags(gtk4::gio::ApplicationFlags::NON_UNIQUE) // a restart must not hand over to a dying copy
        .build();
    app.connect_activate(build);
    app.run_with_args::<&str>(&[])
}

fn socket_path() -> String {
    std::env::var("OFFSTAGE_OVERLAY_SOCK").unwrap_or_else(|_| {
        let dir = std::env::var("XDG_RUNTIME_DIR").unwrap_or_else(|_| "/tmp".into());
        format!("{dir}/offstage-overlay.sock")
    })
}

fn serve(tx: mpsc::Sender<Event>) -> std::io::Result<()> {
    let path = socket_path();
    let _ = std::fs::remove_file(&path);
    let listener = UnixListener::bind(&path)?;
    std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o600))?;
    std::thread::spawn(move || {
        for (id, conn) in listener.incoming().flatten().enumerate() {
            let Ok(reader) = conn.try_clone() else { continue };
            if tx.send(Event::Client(conn)).is_err() {
                return;
            }
            let tx = tx.clone();
            std::thread::spawn(move || {
                for line in BufReader::new(reader).lines().map_while(Result::ok) {
                    if let Ok(v) = serde_json::from_str::<Value>(&line) {
                        if tx.send(Event::Message(v, id)).is_err() {
                            return;
                        }
                    }
                }
                let _ = tx.send(Event::Gone(id));
            });
        }
    });
    Ok(())
}

fn build(app: &gtk4::Application) {
    let win = gtk4::ApplicationWindow::new(app);
    win.init_layer_shell();
    win.set_layer(Layer::Overlay);
    for e in [Edge::Top, Edge::Bottom, Edge::Left, Edge::Right] {
        win.set_anchor(e, true);
    }
    win.set_exclusive_zone(-1);
    win.set_keyboard_mode(KeyboardMode::None);
    win.set_namespace(Some("offstage-overlay"));
    let css = gtk4::CssProvider::new();
    let (a, b) = (look().css(look().a), look().css(look().b));
    css.load_from_string(&format!(
        "window {{ background: transparent; }}
         @keyframes breathe {{
           from {{ border-color: rgb({a}); box-shadow: 0 0 14px 1px rgba({a},0.45); }}
           to {{ border-color: rgb({b}); box-shadow: 0 0 26px 3px rgba({b},0.5); }} }}
         entry.voice {{ background: rgba(18,20,26,0.95); color: white; font-size: 16px;
           border: 2px solid rgb({a}); border-radius: 14px; padding: 0 16px;
           animation: breathe 1.8s ease-in-out infinite alternate; }}",
    ));
    gtk4::style_context_add_provider_for_display(
        &gdk::Display::default().expect("display"),
        &css,
        gtk4::STYLE_PROVIDER_PRIORITY_APPLICATION,
    );

    let state = Rc::new(RefCell::new(State { pos: (-100.0, -100.0), ..Default::default() }));
    let area = gtk4::DrawingArea::new();
    {
        let state = state.clone();
        area.set_draw_func(move |_, cr, w, h| {
            let mut s = state.borrow_mut();
            s.size = (w as f64, h as f64);
            draw(cr, &s);
        });
    }
    {
        // draw in step with the display, and not at all while nothing shows
        let state = state.clone();
        area.add_tick_callback(move |area, _| {
            let mut s = state.borrow_mut();
            let now = Instant::now();
            frame(&mut s, now);
            s.frames += 1;
            // only the orb hovers: 20 frames a second are enough
            let idle = s.resting() && !s.animating(now) && s.frames % 3 != 0;
            if !idle && (s.animating(now) || s.resting() || !s.blank) {
                s.blank = !s.animating(now);
                area.queue_draw();
            }
            glib::ControlFlow::Continue
        });
    }
    let press = gtk4::GestureClick::new();
    let write = Rc::new(Cell::new(false)); // the orb was clicked: open the box
    {
        let (state, win, write) = (state.clone(), win.clone(), write.clone());
        press.connect_pressed(move |_, _, x, y| {
            let mut s = state.borrow_mut();
            if s.resting() && inside(s.orb(), x, y) {
                write.set(true);
            }
            if inside(s.pill(), x, y) {
                stop(&mut s, "Stopped.");
            }
            if s.close().is_some_and(|c| inside(c, x, y)) {
                (s.panel, s.blank) = (None, false); // draw once more to clear it
                drop(s);
                input_region(&win, &state.borrow());
                return;
            }
            if let Some((_, client)) = s.ask.clone() {
                let (cx, cy, _, ch) = s.card();
                let row = cy + ch - 46.0;
                let answer = if inside((cx + 20.0, row, 160.0, 32.0), x, y) {
                    "yes"
                } else if inside((cx + 200.0, row, 160.0, 32.0), x, y) {
                    "no"
                } else {
                    return;
                };
                s.send(client, &format!(r#"{{"answer":"{answer}"}}"#));
                (s.ask, s.ask_until) = (None, None);
                drop(s);
                input_region(&win, &state.borrow());
            }
        });
    }
    area.add_controller(press);
    // the text box that Wispr Flow types the spoken task into
    let entry = gtk4::Entry::builder()
        .width_request(BOX.0 as i32)
        .height_request(BOX.1 as i32)
        .halign(gtk4::Align::Center)
        .valign(gtk4::Align::End)
        .margin_bottom(BOX_BOTTOM as i32)
        .visible(false)
        .css_classes(["voice"])
        .build();
    let changed = Rc::new(Cell::new(None::<Instant>));
    let request = Rc::new(Cell::new(None::<bool>)); // Some(true): send now (Enter); Some(false): close (Esc)
    {
        let changed = changed.clone();
        entry.connect_changed(move |_| changed.set(Some(Instant::now())));
        let enter = request.clone();
        entry.connect_activate(move |_| enter.set(Some(true)));
        let keys = gtk4::EventControllerKey::new();
        let esc = request.clone();
        keys.connect_key_pressed(move |_, key, _, _| {
            if key == gdk::Key::Escape {
                esc.set(Some(false));
                return glib::Propagation::Stop;
            }
            glib::Propagation::Proceed
        });
        entry.add_controller(keys);
    }
    let root = gtk4::Overlay::new();
    root.set_child(Some(&area));
    root.add_overlay(&entry);
    win.set_child(Some(&root));
    {
        let state = state.clone();
        win.connect_map(move |w| input_region(w, &state.borrow()));
    }
    win.present();

    let (tx, rx) = mpsc::channel();
    let key_tx = tx.clone();
    let mut ptt: Option<voice::Ptt> = None;
    if let Err(e) = serve(tx) {
        eprintln!("offstage-overlay: {}: {e}", socket_path());
        app.quit();
        return;
    }
    let mut last = Instant::now();
    let started = Instant::now();
    let app = app.clone();
    glib::timeout_add_local(Duration::from_millis(16), move || {
        let mut s = state.borrow_mut();
        let mut region = false;
        if s.origin.is_none() {
            // the surface knows its monitor only after it enters an output
            let m = win.surface().zip(gdk::Display::default()).and_then(|(surface, d)| d.monitor_at_surface(&surface));
            s.origin = m.map(|m| (m.geometry().x() as f64, m.geometry().y() as f64));
        }
        // points are global: wait up to a second for the monitor before reading them
        while s.origin.is_some() || started.elapsed() > Duration::from_secs(1) {
            let Ok(ev) = rx.try_recv() else { break };
            last = Instant::now();
            match ev {
                Event::Client(c) => s.clients.push(Some(c)),
                Event::Gone(id) => {
                    s.listeners.remove(&id);
                    s.voice.release(id);
                }
                Event::Key(down) => {
                    if s.listeners.is_empty() || (down && !s.voice.active() && voice::locked()) {
                        continue; // never talk to the agent from the lock screen
                    }
                    let fx = s.voice.key(down, Instant::now());
                    apply(&mut s, fx, &entry, &win, ptt.as_mut(), &key_tx);
                    region = true;
                }
                Event::Human => {
                    // the human always wins: their own input ends the task, except
                    // while they talk or type to the agent or answer its question
                    if s.busy && !s.voice.active() && s.ask.is_none() {
                        stop(&mut s, "You took over, so I stopped. Tell me what to do next.");
                    }
                }
                Event::Level(rms) => s.voice.level(rms, Instant::now()),
                Event::Message(m, id) => {
                    region |= m["listen"].as_bool() == Some(true);
                    if m["listen"].as_bool() == Some(true) && s.listeners.insert(id) && ptt.is_none() {
                        match voice::Ptt::new() {
                            Ok(p) => ptt = Some(p),
                            Err(e) => s.bubble = format!("No push-to-talk key: /dev/uinput: {e}"),
                        }
                        let tx = key_tx.clone();
                        if voice::watch(move |i| {
                            let _ = tx.send(match i {
                                voice::Input::Copilot(down) => Event::Key(down),
                                voice::Input::Other => Event::Human,
                            });
                        }) == 0
                        {
                            s.bubble = "No keyboard has the Copilot key.".into();
                        }
                    }
                    if m["write"].as_bool() == Some(true) {
                        write.set(true);
                    }
                    if m["acquire"].as_bool() == Some(true) {
                        let fx = s.voice.acquire(id);
                        apply(&mut s, fx, &entry, &win, ptt.as_mut(), &key_tx);
                    }
                    if m["release"].as_bool() == Some(true) {
                        s.voice.release(id);
                    }
                    if let Some(b) = m["busy"].as_bool() {
                        s.busy = b;
                        s.voice.busy = b;
                        s.shown_until = (!b).then(|| Instant::now() + Duration::from_secs(10));
                    }
                    let o = s.origin.unwrap_or_default();
                    let point = |v: &Value| point(v).map(|(x, y)| (x - o.0, y - o.1));
                    if let Some((x, y)) = point(&m["cursor"]) {
                        s.from = s.pos;
                        s.to = (x, y);
                        s.moved = Some(Instant::now());
                    }
                    if let Some((x, y)) = point(&m["click"]) {
                        // ring when the cursor arrives
                        let at = s.moved.map_or(Instant::now(), |t| t + Duration::from_secs_f64(look().glide)).max(Instant::now());
                        s.rings.push((x, y, at, false));
                    }
                    if let Some((x, y)) = point(&m["mark"]["at"]) {
                        let label = m["mark"]["label"].as_str().unwrap_or("").chars().take(60).collect();
                        s.marks.push((x, y, m["mark"]["shape"] == "arrow", label, Instant::now()));
                    }
                    if let Some(t) = m["say"].as_str() {
                        say(&mut s, t);
                    }
                    if m.get("show").is_some() {
                        (s.panel, s.blank) = (Panel::new(&m["show"]), false);
                        region = true;
                    }
                    if let Some(t) = m["ask"].as_str() {
                        s.ask = Some((t.into(), id));
                        s.ask_until = m["countdown"].as_f64().map(|n| Instant::now() + Duration::from_secs_f64(n.clamp(1.0, 30.0)));
                        region = true;
                    }
                    if m["quit"].as_bool() == Some(true) {
                        app.quit();
                    }
                }
            }
        }
        // voice: pauses, Wispr's text and the action lock
        if write.take() && !s.listeners.is_empty() {
            let fx = s.voice.write();
            apply(&mut s, fx, &entry, &win, ptt.as_mut(), &key_tx);
            region = true;
        }
        let req = request.take();
        let text = entry.text().to_string();
        let fx = s.voice.tick(Instant::now(), &text, changed.get(), req == Some(true), req == Some(false));
        if !fx.is_empty() {
            apply(&mut s, fx, &entry, &win, ptt.as_mut(), &key_tx);
            region = true;
        }
        let shown = s.show_agent(Instant::now());
        if shown != s.shown {
            s.shown = shown;
            if shown {
                s.shown_at = Some(Instant::now());
            } else {
                s.hidden_at = Some(Instant::now());
                if s.resting() {
                    // float back to the corner and wait there
                    (s.from, s.to, s.moved) = (s.pos, s.rest(), Some(Instant::now()));
                }
            }
            region = true;
        }
        if s.size != s.region_size {
            s.region_size = s.size;
            region = true; // the first draw gives the size: place the pill's input
        }
        let now = Instant::now();
        if let (Some(t), Some((_, client))) = (s.ask_until, s.ask.clone()) {
            if now >= t {
                // nobody cancelled: the action runs
                s.send(client, r#"{"answer":"yes"}"#);
                (s.ask, s.ask_until) = (None, None);
                region = true;
            }
        }
        if s.ask.is_none() && s.listeners.is_empty() && now.duration_since(last) > IDLE {
            app.quit();
        }
        drop(s);
        if region {
            input_region(&win, &state.borrow());
        }
        glib::ControlFlow::Continue
    });
}

/// frame moves the animations on to now. It runs once per display frame.
fn frame(s: &mut State, now: Instant) {
    let dt = s.last_frame.map_or(0.0, |t| now.duration_since(t).as_secs_f64()).min(0.1);
    s.last_frame = Some(now);
    let mut moving = false;
    if let Some(t) = s.moved {
        let k = (now.duration_since(t).as_secs_f64() / look().glide).min(1.0);
        moving = k < 1.0;
        // ease in and out, on a gentle curve to the side
        let k = if k < 0.5 { 4.0 * k * k * k } else { 1.0 - (-2.0 * k + 2.0).powi(3) / 2.0 };
        let (a, b) = (s.from, s.to);
        let c = ((a.0 + b.0) / 2.0 - (b.1 - a.1) * 0.2, (a.1 + b.1) / 2.0 + (b.0 - a.0) * 0.2);
        let q = |p0: f64, p1: f64, p2: f64| (1.0 - k) * (1.0 - k) * p0 + 2.0 * (1.0 - k) * k * p1 + k * k * p2;
        s.pos = (q(a.0, c.0, b.0), q(a.1, c.1, b.1));
    }
    if s.resting() && s.moved.is_none() {
        s.pos = s.rest(); // no task yet: start in the corner
    }
    let (x, y) = s.pos;
    let calm = gtk4::Settings::default().is_some_and(|g| !g.is_gtk_enable_animations());
    if moving && s.shown {
        s.trail.push((x, y, now));
        if !calm {
            for _ in 0..2 {
                s.spark(x, y, 40.0, 0.7, 2.6);
            }
        }
    }
    s.trail.retain(|p| now.duration_since(p.2).as_secs_f64() < TRAIL);
    // a click bursts into sparks when the cursor arrives
    let mut bursts = vec![];
    for r in s.rings.iter_mut() {
        if !r.3 && now >= r.2 {
            r.3 = true;
            bursts.push((r.0, r.1));
        }
    }
    for (bx, by) in bursts {
        for _ in 0..if calm { 0 } else { 22 } {
            s.spark(bx, by, 190.0, 0.9, 3.2);
        }
    }
    s.rings.retain(|r| now.saturating_duration_since(r.2).as_secs_f64() < RING + 0.2);
    for p in s.sparks.iter_mut() {
        p.x += p.vx * dt;
        p.y += p.vy * dt;
        let drag = (-3.2 * dt).exp(); // sparks slow down and drift up a little
        p.vx *= drag;
        p.vy = p.vy * drag - 18.0 * dt;
    }
    s.sparks.retain(|p| now.duration_since(p.born).as_secs_f64() < p.life);
    s.marks.retain(|m| now.duration_since(m.4).as_secs_f64() < MARK);
    // the bubble follows the cursor with a soft lag
    let target = (x + 26.0, y + 20.0);
    let k = 1.0 - (-9.0 * dt).exp();
    s.bubble_at = Some(s.bubble_at.map_or(target, |b| (b.0 + (target.0 - b.0) * k, b.1 + (target.1 - b.1) * k)));
}

/// apply carries out the effects of a voice step.
fn apply(s: &mut State, fx: Vec<Effect>, entry: &gtk4::Entry, win: &gtk4::ApplicationWindow, mut ptt: Option<&mut voice::Ptt>, tx: &mpsc::Sender<Event>) {
    for f in fx {
        match f {
            Effect::Latch(down) => {
                if let Some(p) = ptt.as_deref_mut() {
                    p.set(down);
                }
            }
            Effect::Keyboard(take) => {
                if take {
                    entry.set_text("");
                    // Wispr types into the focused text field
                    win.set_keyboard_mode(KeyboardMode::Exclusive);
                    entry.grab_focus();
                } else {
                    win.set_keyboard_mode(KeyboardMode::None);
                    entry.set_text("");
                }
            }
            Effect::Show(show) => entry.set_visible(show),
            Effect::Hint(h) => entry.set_placeholder_text(Some(h)),
            Effect::Mic(on) => {
                if let Some(mut m) = s.mic.take() {
                    let _ = m.kill();
                    std::thread::spawn(move || m.wait());
                }
                if on {
                    match listen_mic(tx.clone()) {
                        Ok(m) => s.mic = Some(m),
                        Err(e) => say(s, &format!("No microphone level for auto mode: pw-record: {e}")),
                    }
                }
                entry.set_visible(s.voice.active());
            }
            Effect::Send(text) => {
                let line = serde_json::json!({ "task": text }).to_string();
                for id in s.listeners.clone() {
                    s.send(id, &line);
                }
                say(s, &format!("\u{201c}{text}\u{201d}"));
                s.shown_until = Some(Instant::now() + Duration::from_secs(10));
            }
            Effect::Grant(id) => s.send(id, r#"{"granted":true}"#),
            Effect::Say(t) => {
                say(s, t);
                s.shown_until = Some(Instant::now() + Duration::from_secs(4));
            }
            Effect::Stop => stop(s, "Stopped."),
        }
    }
}

/// stop tells every client to stop its task.
fn stop(s: &mut State, why: &str) {
    for i in 0..s.clients.len() {
        s.send(i, r#"{"stop":true}"#);
    }
    say(s, why);
}

fn say(s: &mut State, text: &str) {
    if s.bubble != text {
        s.bubble = text.into();
        s.bubble_since = Some(Instant::now());
    }
}

/// listen_mic measures the microphone level every 50 ms, for the pauses of
/// auto mode. Wispr records the same microphone at the same time.
fn listen_mic(tx: mpsc::Sender<Event>) -> std::io::Result<std::process::Child> {
    use std::io::Read;
    use std::process::{Command, Stdio};
    let mut mic = Command::new("pw-record")
        .args(["--raw", "--rate", "16000", "--channels", "1", "--format", "s16", "-"])
        .stdout(Stdio::piped())
        .spawn()?;
    let mut out = mic.stdout.take().expect("piped stdout");
    std::thread::spawn(move || {
        let mut buf = [0u8; 1600];
        while out.read_exact(&mut buf).is_ok() {
            let sum: f64 = buf.chunks_exact(2).map(|b| (i16::from_le_bytes([b[0], b[1]]) as f64 / 32768.0).powi(2)).sum();
            if tx.send(Event::Level((sum / 800.0).sqrt() as f32)).is_err() {
                return;
            }
        }
    });
    Ok(mic)
}

fn point(v: &Value) -> Option<(f64, f64)> {
    Some((v.get(0)?.as_f64()?, v.get(1)?.as_f64()?))
}

fn inside((x, y, w, h): (f64, f64, f64, f64), px: f64, py: f64) -> bool {
    px >= x && px <= x + w && py >= y && py <= y + h
}

/// input_region lets the Stop pill, the resting orb, the box and an open card take input; every other
/// pixel passes clicks through to the windows below.
fn input_region(win: &gtk4::ApplicationWindow, s: &State) {
    let Some(surface) = win.surface() else { return };
    let rect = |(x, y, w, h): (f64, f64, f64, f64)| RectangleInt::new(x as i32, y as i32, w as i32, h as i32);
    let region = Region::create();
    if s.size.0 > 0.0 {
        if s.shown {
            let _ = region.union_rectangle(&rect(s.pill()));
        }
        if s.voice.active() {
            let _ = region.union_rectangle(&rect(s.text_box()));
        } else if s.resting() {
            let _ = region.union_rectangle(&rect(s.orb()));
        }
        if s.ask.is_some() {
            let _ = region.union_rectangle(&rect(s.card()));
        }
        if let Some((p, _)) = s.panel() {
            let _ = region.union_rectangle(&rect(p));
        }
    }
    surface.set_input_region(Some(&region));
}

fn rgba(cr: &Context, (r, g, b): (f64, f64, f64), a: f64) {
    cr.set_source_rgba(r, g, b, a);
}

fn rounded(cr: &Context, x: f64, y: f64, w: f64, h: f64, r: f64) {
    cr.new_sub_path();
    cr.arc(x + w - r, y + r, r, -PI / 2.0, 0.0);
    cr.arc(x + w - r, y + h - r, r, 0.0, PI / 2.0);
    cr.arc(x + r, y + h - r, r, PI / 2.0, PI);
    cr.arc(x + r, y + r, r, PI, 1.5 * PI);
    cr.close_path();
}

fn advance(cr: &Context, s: &str) -> f64 {
    cr.text_extents(s).map(|e| e.x_advance()).unwrap_or(0.0)
}

fn wrap(cr: &Context, text: &str, max: f64) -> Vec<String> {
    let mut lines = Vec::new();
    let mut cur = String::new();
    for word in text.split_whitespace() {
        let trial = if cur.is_empty() { word.to_string() } else { format!("{cur} {word}") };
        if advance(cr, &trial) > max && !cur.is_empty() {
            lines.push(std::mem::replace(&mut cur, word.to_string()));
        } else {
            cur = trial;
        }
    }
    if !cur.is_empty() {
        lines.push(cur);
    }
    lines
}

/// mix blends teal into violet: k 0 is teal, 1 is violet.
fn mix(k: f64) -> (f64, f64, f64) {
    let k = k.clamp(0.0, 1.0);
    let (a, b) = (look().a, look().b);
    (a.0 + (b.0 - a.0) * k, a.1 + (b.1 - a.1) * k, a.2 + (b.2 - a.2) * k)
}

/// back eases out past 1 and settles: a soft pop.
fn back(k: f64) -> f64 {
    let (c1, k) = (1.6, k.clamp(0.0, 1.0) - 1.0);
    1.0 + (c1 + 1.0) * k * k * k + c1 * k * k
}

/// glow fills a soft disc that fades from its centre.
fn glow(cr: &Context, x: f64, y: f64, r: f64, (cr_, cg, cb): (f64, f64, f64), a: f64) {
    let g = cairo::RadialGradient::new(x, y, 0.0, x, y, r);
    g.add_color_stop_rgba(0.0, cr_, cg, cb, a);
    g.add_color_stop_rgba(0.45, cr_, cg, cb, a * 0.35);
    g.add_color_stop_rgba(1.0, cr_, cg, cb, 0.0);
    let _ = cr.set_source(&g);
    cr.arc(x, y, r, 0.0, 2.0 * PI);
    let _ = cr.fill();
}

fn draw(cr: &Context, s: &State) {
    let now = Instant::now();
    let t = now.duration_since(s.voice_epoch()).as_secs_f64();
    cr.set_operator(cairo::Operator::Clear);
    let _ = cr.paint();
    cr.set_operator(cairo::Operator::Over);
    cr.set_line_cap(cairo::LineCap::Round);
    let vis = s.visible(now);
    // the comet tail: soft dots that shrink and fade
    let n = s.trail.len();
    for (i, p) in s.trail.iter().enumerate() {
        let fade = 1.0 - now.duration_since(p.2).as_secs_f64() / TRAIL;
        let k = i as f64 / n.max(1) as f64;
        glow(cr, p.0, p.1, 4.0 + 10.0 * fade, mix(0.3 + 0.7 * (1.0 - k)), 0.22 * fade * vis);
    }
    for p in &s.sparks {
        let a = 1.0 - now.duration_since(p.born).as_secs_f64() / p.life;
        let twinkle = 0.7 + 0.3 * (t * 13.0 + p.hue * 40.0).sin();
        glow(cr, p.x, p.y, p.size * 3.0, mix(p.hue), 0.5 * a * twinkle);
        rgba(cr, WHITE, 0.9 * a * twinkle);
        cr.arc(p.x, p.y, p.size * 0.45 * a + 0.3, 0.0, 2.0 * PI);
        let _ = cr.fill();
    }
    for &(x, y, at, _) in &s.rings {
        // two ripples, the second a little later; the colour drifts to violet
        for (j, delay) in [0.0, 0.16].into_iter().enumerate() {
            let a = (now.saturating_duration_since(at).as_secs_f64() - delay) / RING;
            if !(0.0..1.0).contains(&a) || now < at {
                continue;
            }
            let e = 1.0 - (1.0 - a).powi(3);
            rgba(cr, mix(a + 0.3 * j as f64), 0.85 * (1.0 - a));
            cr.set_line_width(3.5 * (1.0 - a) + 0.8);
            cr.arc(x, y, 6.0 + 44.0 * e, 0.0, 2.0 * PI);
            let _ = cr.stroke();
        }
        let flash = 1.0 - now.saturating_duration_since(at).as_secs_f64() / 0.25;
        if flash > 0.0 && now >= at {
            glow(cr, x, y, 30.0, WHITE, 0.55 * flash);
        }
    }
    for m in &s.marks {
        draw_mark(cr, m, now, t);
    }
    draw_levels(cr, s, t);
    if vis > 0.0 || s.resting() {
        draw_agent(cr, s, now, t, vis);
    }
    draw_card(cr, s);
}

/// draw_agent draws the cursor orb, its bubble and the Stop pill.
fn draw_agent(cr: &Context, s: &State, now: Instant, t: f64, vis: f64) {
    let moving = s.moved.is_some_and(|m| now.duration_since(m).as_secs_f64() < look().glide);
    let since_stop = s.moved.map_or(9.0, |m| now.duration_since(m).as_secs_f64() - look().glide);
    // the orb floats a little while it rests, and pops when it lands
    let bob = if moving { 0.0 } else { 2.0 * (t * 1.6).sin() };
    let land = if (0.0..0.35).contains(&since_stop) { (since_stop / 0.35 * PI).sin() * 0.3 } else { 0.0 };
    let scale = if s.shown { back(s.shown_at.map_or(1.0, |a| now.duration_since(a).as_secs_f64() / POP)) } else { vis.max(if s.resting() { 0.8 } else { 0.0 }) } + land;
    let orb = if s.resting() { vis.max(0.75) } else { vis };
    // at rest it drifts on a slow loop
    let sway = if s.resting() && !moving { 3.0 * (t * 0.9).sin() } else { 0.0 };
    let (x, y) = (s.pos.0 + sway, s.pos.1 + bob);
    let hue = 0.5 + 0.5 * (t * 0.7).sin();
    let breath = (t * 2.0 * PI / 1.8).sin();
    glow(cr, x, y, (30.0 + 5.0 * breath) * scale, mix(hue), 0.45 * orb);
    // the core: a bright sphere with a highlight
    let r = 7.5 * scale;
    let g = cairo::RadialGradient::new(x - r * 0.35, y - r * 0.35, 0.5, x, y, r);
    let (c1, c2) = (mix(hue * 0.5), mix(1.0 - hue * 0.5));
    g.add_color_stop_rgba(0.0, 1.0, 1.0, 1.0, orb);
    g.add_color_stop_rgba(0.35, c1.0, c1.1, c1.2, orb);
    g.add_color_stop_rgba(1.0, c2.0, c2.1, c2.2, orb);
    let _ = cr.set_source(&g);
    cr.arc(x, y, r.max(0.1), 0.0, 2.0 * PI);
    let _ = cr.fill_preserve();
    rgba(cr, WHITE, 0.85 * orb);
    cr.set_line_width(1.5);
    let _ = cr.stroke();
    // orbiting motes: quick while the agent works, slow while it waits
    let (speed, alpha) = if s.busy && !moving { (2.4, 0.95) } else { (0.6, 0.45) };
    for i in 0..3 {
        let base = t * speed + i as f64 * 2.0 * PI / 3.0;
        for tail in 0..6 {
            let a = base - tail as f64 * 0.09;
            let (ox, oy) = (x + 17.0 * scale * a.cos(), y + 17.0 * scale * a.sin() * 0.85);
            let f = 1.0 - tail as f64 / 6.0;
            rgba(cr, mix(i as f64 / 2.0), alpha * f * orb);
            cr.arc(ox, oy, 2.2 * f + 0.4, 0.0, 2.0 * PI);
            let _ = cr.fill();
        }
    }
    draw_bubble(cr, s, now, vis);
    draw_panel(cr, s);
    let (px, py, pw, ph) = s.pill();
    let pulse = if s.busy { 0.5 + 0.5 * (t * 3.0).sin() } else { 0.0 };
    glow(cr, px + pw / 2.0, py + ph / 2.0, pw * 0.75, RED, 0.25 * pulse * vis);
    rgba(cr, RED, 0.95 * vis);
    rounded(cr, px, py, pw, ph, ph / 2.0);
    let _ = cr.fill();
    cr.select_font_face("sans-serif", FontSlant::Normal, FontWeight::Bold);
    cr.set_font_size(14.0);
    rgba(cr, DARK, vis);
    cr.move_to(px + (pw - advance(cr, "Stop")) / 2.0, py + 20.0);
    let _ = cr.show_text("Stop");
}

/// draw_panel draws what the agent shows, with a close button.
fn draw_panel(cr: &Context, s: &State) {
    let (Some(p), Some(((x, y, w, h), n)), Some((cx, cy, cw, ch))) = (s.panel.as_ref(), s.panel(), s.close()) else { return };
    rgba(cr, DARK, 0.95);
    rounded(cr, x, y, w, h, 14.0);
    let _ = cr.fill_preserve();
    let edge = cairo::LinearGradient::new(x, y, x + w, y + h);
    let (a, b) = (look().a, look().b);
    edge.add_color_stop_rgba(0.0, a.0, a.1, a.2, 0.95);
    edge.add_color_stop_rgba(1.0, b.0, b.1, b.2, 0.95);
    let _ = cr.set_source(&edge);
    cr.set_line_width(1.5);
    let _ = cr.stroke();
    cr.select_font_face("sans-serif", FontSlant::Normal, FontWeight::Bold);
    cr.set_font_size(17.0);
    rgba(cr, WHITE, 1.0);
    cr.move_to(x + 16.0, y + 34.0);
    let _ = cr.show_text(&p.title);
    // the close button: a cross in a circle
    rgba(cr, WHITE, 0.12);
    cr.arc(cx + cw / 2.0, cy + ch / 2.0, cw / 2.0, 0.0, 2.0 * PI);
    let _ = cr.fill();
    rgba(cr, WHITE, 0.85);
    cr.set_line_width(2.0);
    for (dx, dy) in [(1.0, 1.0), (1.0, -1.0)] {
        cr.move_to(cx + cw / 2.0 - 6.0 * dx, cy + ch / 2.0 - 6.0 * dy);
        cr.line_to(cx + cw / 2.0 + 6.0 * dx, cy + ch / 2.0 + 6.0 * dy);
    }
    let _ = cr.stroke();
    let mut ty = y + 60.0;
    if let Some(img) = &p.image {
        let ix = x + (w - img.width() as f64) / 2.0;
        cr.set_source_pixbuf(img, ix, ty);
        let _ = cr.paint();
        ty += img.height() as f64 + 12.0;
    }
    cr.select_font_face("monospace", FontSlant::Normal, FontWeight::Normal);
    cr.set_font_size(13.0);
    rgba(cr, WHITE, 0.9);
    for (i, l) in p.lines.iter().take(n).enumerate() {
        let l = if i + 1 == n && n < p.lines.len() { "…" } else { l.as_str() };
        cr.move_to(x + 16.0, ty + 14.0 + i as f64 * PANEL_LINE);
        let _ = cr.show_text(l);
    }
}

/// draw_bubble pops the agent's words in next to the cursor and types them
/// out.
fn draw_bubble(cr: &Context, s: &State, now: Instant, vis: f64) {
    if s.bubble.is_empty() {
        return;
    }
    cr.select_font_face("sans-serif", FontSlant::Normal, FontWeight::Normal);
    cr.set_font_size(15.0);
    let age = s.bubble_since.map_or(9.0, |t| now.duration_since(t).as_secs_f64());
    let pop = back(age / POP);
    let f = (age / 0.2).min(1.0) * vis;
    let lines = wrap(cr, &s.bubble, 340.0);
    let bw = lines.iter().map(|l| advance(cr, l)).fold(0.0, f64::max) + 28.0;
    let bh = 22.0 * lines.len() as f64 + 18.0;
    let (ax, ay) = s.bubble_at.unwrap_or((s.pos.0 + 26.0, s.pos.1 + 20.0));
    let bx = ax.min(s.size.0 - bw - 10.0).max(10.0);
    let by = ay.min(s.size.1 - bh - 10.0).max(10.0);
    let _ = cr.save();
    // grow from the corner nearest the cursor
    cr.translate(bx, by);
    cr.scale(0.85 + 0.15 * pop, 0.85 + 0.15 * pop);
    for (i, a) in [(3.0, 0.10), (6.0, 0.06), (10.0, 0.03)] {
        rgba(cr, (0.0, 0.0, 0.0), a * f);
        rounded(cr, -i * 0.3, 4.0 - i * 0.3, bw + i * 0.6, bh + i * 0.6, 12.0 + i * 0.3);
        let _ = cr.fill();
    }
    rgba(cr, DARK, 0.93 * f);
    rounded(cr, 0.0, 0.0, bw, bh, 12.0);
    let _ = cr.fill_preserve();
    let edge = cairo::LinearGradient::new(0.0, 0.0, bw, bh);
    let (a, b) = (look().a, look().b);
    edge.add_color_stop_rgba(0.0, a.0, a.1, a.2, 0.95 * f);
    edge.add_color_stop_rgba(1.0, b.0, b.1, b.2, 0.95 * f);
    let _ = cr.set_source(&edge);
    cr.set_line_width(1.5);
    let _ = cr.stroke();
    // type the words out, about 90 characters a second
    let mut left = (age * 90.0) as usize;
    rgba(cr, WHITE, f);
    for (i, l) in lines.iter().enumerate() {
        let shown: String = l.chars().take(left).collect();
        left = left.saturating_sub(l.chars().count() + 1);
        cr.move_to(14.0, 26.0 + 22.0 * i as f64);
        let _ = cr.show_text(&shown);
    }
    let _ = cr.restore();
}

/// draw_levels shows the microphone level above the text box in auto mode,
/// so that the human sees that the overlay hears them: a mirrored wave that
/// shifts from teal to violet.
fn draw_levels(cr: &Context, s: &State, t: f64) {
    if !s.voice.auto {
        return;
    }
    let (bx, by, bw, _) = s.text_box();
    let n = s.voice.levels.len();
    let step = bw / 40.0;
    let mid = by - 28.0;
    for (i, l) in s.voice.levels.iter().enumerate() {
        let shimmer = 0.5 + 0.5 * (t * 3.0 + i as f64 * 0.4).sin();
        let h = 3.0 + 22.0 * *l as f64 + 2.0 * shimmer;
        let x = bx + bw - (n - i) as f64 * step;
        let c = mix(i as f64 / 40.0);
        glow(cr, x + step * 0.3, mid, h * 0.9, c, 0.12 + 0.2 * *l as f64);
        rgba(cr, c, 0.55 + 0.45 * *l as f64);
        rounded(cr, x, mid - h / 2.0, step * 0.55, h, step * 0.27);
        let _ = cr.fill();
    }
}

/// draw_mark draws a circle or an arrow at a point, with its label. It
/// grows in, pulses and fades out.
fn draw_mark(cr: &Context, (x, y, arrow, label, at): &(f64, f64, bool, String, Instant), now: Instant, t: f64) {
    let (x, y) = (*x, *y);
    let age = now.duration_since(*at).as_secs_f64();
    let a = (age / 0.3).min(1.0).min((MARK - age) / 0.6).max(0.0);
    let grow = back((age / 0.4).min(1.0));
    let pulse = 1.0 + 0.06 * (t * 5.0).sin();
    let col = mix(0.5 + 0.5 * (t * 1.5).sin());
    cr.set_line_width(4.0);
    let (lx, ly) = if *arrow {
        // the arrow comes in from the lower right and stops short of the point
        let (fx, fy) = (x + 110.0, y + 80.0);
        let (tx, ty) = (x + (fx - x) * (1.0 - grow) + 10.0, y + (fy - y) * (1.0 - grow) + 8.0);
        glow(cr, tx, ty, 26.0, col, 0.5 * a);
        rgba(cr, col, a);
        cr.move_to(fx, fy);
        cr.line_to(tx, ty);
        let _ = cr.stroke();
        let ang = (fy - ty).atan2(fx - tx);
        cr.move_to(tx, ty);
        for d in [-0.45, 0.45] {
            cr.line_to(tx + 18.0 * (ang + d).cos(), ty + 18.0 * (ang + d).sin());
            cr.move_to(tx, ty);
        }
        let _ = cr.stroke();
        (fx + 6.0, fy + 10.0)
    } else {
        let r = 34.0 * grow * pulse;
        glow(cr, x, y, r + 18.0, col, 0.35 * a);
        rgba(cr, col, a);
        cr.arc(x, y, r.max(0.1), 0.0, 2.0 * PI);
        let _ = cr.stroke();
        (x - 20.0, y + r + 14.0)
    };
    if !label.is_empty() {
        cr.select_font_face("sans-serif", FontSlant::Normal, FontWeight::Bold);
        cr.set_font_size(14.0);
        let w = advance(cr, label) + 20.0;
        rgba(cr, DARK, 0.92 * a);
        rounded(cr, lx, ly, w, 28.0, 9.0);
        let _ = cr.fill_preserve();
        rgba(cr, col, a);
        cr.set_line_width(1.5);
        let _ = cr.stroke();
        rgba(cr, WHITE, a);
        cr.move_to(lx + 10.0, ly + 19.0);
        let _ = cr.show_text(label);
    }
}

fn draw_card(cr: &Context, s: &State) {
    cr.set_font_size(15.0);
    if let Some((text, _)) = &s.ask {
        let (cx, cy, cw, ch) = s.card();
        rgba(cr, DARK, 0.96);
        rounded(cr, cx, cy, cw, ch, 14.0);
        let _ = cr.fill_preserve();
        rgba(cr, AMBER, 1.0);
        cr.set_line_width(2.0);
        let _ = cr.stroke();
        cr.select_font_face("sans-serif", FontSlant::Normal, FontWeight::Bold);
        rgba(cr, WHITE, 1.0);
        for (i, l) in wrap(cr, text, cw - 40.0).iter().take(3).enumerate() {
            cr.move_to(cx + 20.0, cy + 30.0 + 20.0 * i as f64);
            let _ = cr.show_text(l);
        }
        let left = s.ask_until.map(|u| u.saturating_duration_since(Instant::now()).as_secs_f64());
        let go = left.map_or("Allow".to_string(), |l| format!("Do it now ({})", l.ceil() as u32));
        if let Some(l) = left {
            // the countdown bar shrinks along the card's bottom edge
            rgba(cr, AMBER, 0.9);
            rounded(cr, cx + 14.0, cy + ch - 8.0, (cw - 28.0) * (l / 3.0).min(1.0), 3.0, 1.5);
            let _ = cr.fill();
        }
        for (bx, label, col) in [(cx + 20.0, go.as_str(), look().a), (cx + 200.0, if left.is_some() { "Cancel" } else { "Deny" }, RED)] {
            rgba(cr, col, 1.0);
            rounded(cr, bx, cy + ch - 46.0, 160.0, 32.0, 8.0);
            let _ = cr.fill();
            rgba(cr, DARK, 1.0);
            cr.move_to(bx + 80.0 - advance(cr, label) / 2.0, cy + ch - 25.0);
            let _ = cr.show_text(label);
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn look_reads_colours_and_glide() {
        let l = Look::parse(&serde_json::json!({"colors": ["#ff0000", "nope"], "glide": 0.3}));
        assert_eq!((l.a, l.b, l.glide), ((1.0, 0.0, 0.0), (0.58, 0.47, 1.0), 0.3));
        let d = Look::parse(&Value::Null);
        assert_eq!((d.a, d.glide), ((0.18, 0.83, 0.75), 0.7));
        assert_eq!(Look::parse(&serde_json::json!({"glide": 60})).glide, 0.7, "a silly speed falls back");
        assert_eq!(l.css(l.a), "255,0,0");
    }
}
