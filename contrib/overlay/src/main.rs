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
//!   {"quit":true}
//!   {"listen":true}    this client takes tasks: the Copilot key opens a
//!                      text box, offstage-stt writes the words into it as
//!                      the human talks, and the overlay sends
//!                      {"task":"text"} (see voice.rs)
//!   {"busy":bool}      with a listener: a task runs; the agent cursor,
//!                      bubble and Stop pill hide 10 s after it ends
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
use gtk4_layer_shell::{Edge, KeyboardMode, Layer, LayerShell};
use serde_json::Value;
use voice::{Action, Gesture};

mod voice;

const TEAL: (f64, f64, f64) = (0.18, 0.83, 0.75);
const WHITE: (f64, f64, f64) = (1.0, 1.0, 1.0);
const DARK: (f64, f64, f64) = (0.07, 0.08, 0.1);
const AMBER: (f64, f64, f64) = (1.0, 0.75, 0.2);
const RED: (f64, f64, f64) = (0.9, 0.35, 0.35);
const CARD: (f64, f64) = (380.0, 130.0);
const PILL: (f64, f64) = (84.0, 30.0);
const IDLE: Duration = Duration::from_secs(120);
const BOX: (f64, f64) = (560.0, 48.0);
const BOX_BOTTOM: f64 = 200.0;
/// How long to wait for the last words after the human stops talking.
const TRANSCRIBE: Duration = Duration::from_secs(5);

enum Event {
    Client(UnixStream),
    Message(Value, usize),
    Gone(usize),
    Key(bool),
    Stt(Value), // a line of offstage-stt
    SttGone,
}

#[derive(Default)]
struct State {
    pos: (f64, f64),
    from: (f64, f64),
    to: (f64, f64),
    moved: Option<Instant>,
    trail: Vec<(f64, f64, Instant)>,
    rings: Vec<(f64, f64, Instant)>,
    bubble: String,
    ask: Option<(String, usize)>,
    clients: Vec<Option<UnixStream>>,
    size: (f64, f64),
    origin: Option<(f64, f64)>, // global logical position of the overlay's monitor
    region_size: (f64, f64), // size when the input region was last set
    listeners: HashSet<usize>,
    busy: bool,
    shown_until: Option<Instant>, // with a listener and no task: show the agent until then
    gesture: Option<Gesture>,     // Some while the text box is open
    wait: Option<Instant>,        // the human stopped talking: waiting for the last words
    stt: Option<std::process::Child>,
    stt_run: u64,
    final_text: Option<String>,
    shown: bool,
}

impl State {
    fn card(&self) -> (f64, f64, f64, f64) {
        ((self.size.0 - CARD.0) / 2.0, self.size.1 - CARD.1 - 60.0, CARD.0, CARD.1)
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
    fn send(&mut self, client: usize, line: &str) {
        if let Some(Some(s)) = self.clients.get_mut(client) {
            if writeln!(s, "{line}").is_err() {
                self.clients[client] = None;
            }
        }
    }
}

fn main() -> glib::ExitCode {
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
    css.load_from_string(
        "window { background: transparent; }
         entry.voice { background: rgba(18,20,26,0.95); color: white; font-size: 16px;
           border: 2px solid rgb(46,212,191); border-radius: 12px; padding: 0 14px; }",
    );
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
    let press = gtk4::GestureClick::new();
    {
        let (state, win) = (state.clone(), win.clone());
        press.connect_pressed(move |_, _, x, y| {
            let mut s = state.borrow_mut();
            if inside(s.pill(), x, y) {
                for i in 0..s.clients.len() {
                    s.send(i, r#"{"stop":true}"#);
                }
                s.bubble = "Stopped.".into();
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
                s.ask = None;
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
    let request = Rc::new(Cell::new(None::<bool>)); // Some(true): send now (Enter); Some(false): close (Esc)
    {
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
    let stt_tx = tx.clone();
    let mut watching = false;
    if let Err(e) = serve(tx) {
        eprintln!("offstage-overlay: {}: {e}", socket_path());
        app.quit();
        return;
    }
    let mut last = Instant::now();
    let app = app.clone();
    glib::timeout_add_local(Duration::from_millis(16), move || {
        let mut s = state.borrow_mut();
        let mut region = false;
        if s.origin.is_none() {
            // the surface knows its monitor only after it enters an output
            let m = win.surface().zip(gdk::Display::default()).and_then(|(surface, d)| d.monitor_at_surface(&surface));
            s.origin = m.map(|m| (m.geometry().x() as f64, m.geometry().y() as f64));
        }
        while let Ok(ev) = rx.try_recv() {
            last = Instant::now();
            match ev {
                Event::Client(c) => s.clients.push(Some(c)),
                Event::Gone(id) => {
                    s.listeners.remove(&id);
                }
                Event::Key(down) => {
                    if s.listeners.is_empty() || (down && s.gesture.is_none() && voice::locked()) {
                        continue; // never talk to the agent from the lock screen
                    }
                    let (g, a) = s.gesture.unwrap_or(Gesture::Idle).key(down, Instant::now());
                    voice_action(&mut s, g, a, &entry, &win, &stt_tx);
                    region = true;
                }
                Event::SttGone => {
                    s.stt = None;
                    if s.gesture.is_some() {
                        s.bubble = "Speech to text stopped: run offstage-stt to see why.".into();
                        s.shown_until = Some(Instant::now() + Duration::from_secs(6));
                        close_box(&mut s, &entry, &win);
                        region = true;
                    }
                }
                Event::Stt(m) => {
                    if m["run"].as_u64() != Some(s.stt_run) || s.gesture.is_none() {
                        continue; // a run that was cancelled
                    }
                    if let Some(t) = m["text"].as_str() {
                        entry.set_text(t);
                        entry.set_position(-1);
                    }
                    if let Some(t) = m["final"].as_str() {
                        s.final_text = Some(t.into());
                    }
                    if let Some(t) = m["error"].as_str() {
                        s.bubble = t.into();
                        s.shown_until = Some(Instant::now() + Duration::from_secs(6));
                        close_box(&mut s, &entry, &win);
                        region = true;
                    }
                }
                Event::Message(m, id) => {
                    if m["listen"].as_bool() == Some(true) && s.listeners.insert(id) && !watching {
                        watching = true;
                        s.stt = start_stt(stt_tx.clone()).ok(); // load the model before the first word
                        let tx = key_tx.clone();
                        if voice::watch(move |down| {
                            let _ = tx.send(Event::Key(down));
                        }) == 0
                        {
                            s.bubble = "No keyboard has the Copilot key.".into();
                        }
                    }
                    if let Some(b) = m["busy"].as_bool() {
                        s.busy = b;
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
                        s.rings.push((x, y, Instant::now()));
                    }
                    if let Some(t) = m["say"].as_str() {
                        s.bubble = t.into();
                    }
                    if let Some(t) = m["ask"].as_str() {
                        s.ask = Some((t.into(), id));
                        region = true;
                    }
                    if m["quit"].as_bool() == Some(true) {
                        app.quit();
                    }
                }
            }
        }
        // voice: end a lone tap, then take the last words
        if let Some(g) = s.gesture {
            let (g, a) = g.tick(Instant::now());
            if a != Action::None {
                voice_action(&mut s, g, a, &entry, &win, &stt_tx);
                region = true;
            }
        }
        let req = request.take();
        if s.gesture.is_some() {
            let done = s.final_text.is_some() || s.wait.is_some_and(|w| w.elapsed() >= TRANSCRIBE);
            let text = match s.final_text.take() {
                Some(t) if !t.trim().is_empty() => t.trim().to_string(),
                _ => entry.text().trim().to_string(),
            };
            let send = req == Some(true) || (s.wait.is_some() && done);
            let close = req == Some(false);
            if send && !text.is_empty() {
                let line = serde_json::json!({ "task": text }).to_string();
                for id in s.listeners.clone() {
                    s.send(id, &line);
                }
                s.bubble = format!("\u{201c}{text}\u{201d}");
                s.shown_until = Some(Instant::now() + Duration::from_secs(10));
                close_box(&mut s, &entry, &win);
                region = true;
            } else if close || send {
                if !close {
                    s.bubble = "I didn't catch that.".into();
                    s.shown_until = Some(Instant::now() + Duration::from_secs(4));
                }
                close_box(&mut s, &entry, &win);
                region = true;
            }
        }
        let shown = s.show_agent(Instant::now());
        if shown != s.shown {
            s.shown = shown;
            region = true;
        }
        if s.size != s.region_size {
            s.region_size = s.size;
            region = true; // the first draw gives the size: place the pill's input
        }
        let now = Instant::now();
        if let Some(t) = s.moved {
            let k = (now.duration_since(t).as_secs_f64() / 0.3).min(1.0);
            let k = 1.0 - (1.0 - k).powi(3);
            s.pos = (s.from.0 + (s.to.0 - s.from.0) * k, s.from.1 + (s.to.1 - s.from.1) * k);
        }
        let pos = s.pos;
        s.trail.push((pos.0, pos.1, now));
        s.trail.retain(|p| now.duration_since(p.2).as_secs_f64() < 0.35);
        s.rings.retain(|r| now.duration_since(r.2).as_secs_f64() < 0.6);
        if s.ask.is_none() && s.listeners.is_empty() && now.duration_since(last) > IDLE {
            app.quit();
        }
        drop(s);
        if region {
            input_region(&win, &state.borrow());
        }
        area.queue_draw();
        glib::ControlFlow::Continue
    });
}

/// voice_action applies a step of the key gesture.
fn voice_action(s: &mut State, g: Gesture, a: Action, entry: &gtk4::Entry, win: &gtk4::ApplicationWindow, tx: &mpsc::Sender<Event>) {
    let was = s.gesture;
    s.gesture = Some(g);
    match a {
        Action::Start => {
            s.wait = None;
            s.final_text = None;
            entry.set_text("");
            entry.set_placeholder_text(Some("Listening\u{2026} let go of the key to send"));
            entry.set_visible(true);
            // the box takes the keyboard for Esc, Enter and typed corrections
            win.set_keyboard_mode(KeyboardMode::Exclusive);
            entry.grab_focus();
            s.stt_run += 1;
            if s.stt.is_none() {
                match start_stt(tx.clone()) {
                    Ok(child) => s.stt = Some(child),
                    Err(e) => entry.set_placeholder_text(Some(&format!("No speech to text ({e}): type the task and press Enter"))),
                }
            }
            let line = format!("start {}", s.stt_run);
            stt_command(s, &line);
        }
        Action::Send => {
            stt_command(s, "stop"); // offstage-stt then sends the final text
            s.wait = Some(Instant::now());
        }
        Action::Cancel => close_box(s, entry, win),
        Action::None => {
            if g == Gesture::HandsFree && was != Some(Gesture::HandsFree) {
                entry.set_placeholder_text(Some("Hands-free: tap the Copilot key to send"));
            }
        }
    }
}

/// start_stt runs offstage-stt, which keeps its model loaded, and passes
/// its lines on as Event::Stt.
fn start_stt(tx: mpsc::Sender<Event>) -> std::io::Result<std::process::Child> {
    use std::process::{Command, Stdio};
    let mut child = Command::new("offstage-stt").stdin(Stdio::piped()).stdout(Stdio::piped()).spawn()?;
    let out = child.stdout.take().expect("piped stdout");
    std::thread::spawn(move || {
        for line in BufReader::new(out).lines().map_while(Result::ok) {
            if let Ok(v) = serde_json::from_str::<Value>(&line) {
                if tx.send(Event::Stt(v)).is_err() {
                    return;
                }
            }
        }
        let _ = tx.send(Event::SttGone);
    });
    Ok(child)
}

fn stt_command(s: &mut State, line: &str) {
    if let Some(stdin) = s.stt.as_mut().and_then(|c| c.stdin.as_mut()) {
        let _ = writeln!(stdin, "{line}");
    }
}

/// close_box hides the text box, stops listening and gives the keyboard
/// back.
fn close_box(s: &mut State, entry: &gtk4::Entry, win: &gtk4::ApplicationWindow) {
    if s.wait.is_none() {
        stt_command(s, "stop");
    }
    s.stt_run += 1; // drop what the stopped run still sends
    s.gesture = None;
    s.wait = None;
    s.final_text = None;
    entry.set_visible(false);
    entry.set_text("");
    win.set_keyboard_mode(KeyboardMode::None);
}

fn point(v: &Value) -> Option<(f64, f64)> {
    Some((v.get(0)?.as_f64()?, v.get(1)?.as_f64()?))
}

fn inside((x, y, w, h): (f64, f64, f64, f64), px: f64, py: f64) -> bool {
    px >= x && px <= x + w && py >= y && py <= y + h
}

/// input_region lets the Stop pill and an open card take input; every other
/// pixel passes clicks through to the windows below.
fn input_region(win: &gtk4::ApplicationWindow, s: &State) {
    let Some(surface) = win.surface() else { return };
    let rect = |(x, y, w, h): (f64, f64, f64, f64)| RectangleInt::new(x as i32, y as i32, w as i32, h as i32);
    let region = Region::create();
    if s.size.0 > 0.0 {
        if s.shown {
            let _ = region.union_rectangle(&rect(s.pill()));
        }
        if s.gesture.is_some() {
            let _ = region.union_rectangle(&rect(s.text_box()));
        }
        if s.ask.is_some() {
            let _ = region.union_rectangle(&rect(s.card()));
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

fn draw(cr: &Context, s: &State) {
    let now = Instant::now();
    cr.set_operator(cairo::Operator::Clear);
    let _ = cr.paint();
    cr.set_operator(cairo::Operator::Over);
    for p in s.trail.windows(2) {
        let age = now.duration_since(p[1].2).as_secs_f64();
        rgba(cr, TEAL, 0.5 * (1.0 - age / 0.35));
        cr.set_line_width(4.0);
        cr.move_to(p[0].0, p[0].1);
        cr.line_to(p[1].0, p[1].1);
        let _ = cr.stroke();
    }
    for &(x, y, t) in &s.rings {
        let a = now.duration_since(t).as_secs_f64() / 0.6;
        rgba(cr, TEAL, 1.0 - a);
        cr.set_line_width(3.0);
        cr.arc(x, y, 10.0 + 30.0 * a, 0.0, 2.0 * PI);
        let _ = cr.stroke();
    }
    if !s.shown {
        return draw_card(cr, s);
    }
    let (x, y) = s.pos;
    rgba(cr, TEAL, 0.25);
    cr.arc(x, y, 16.0, 0.0, 2.0 * PI);
    let _ = cr.fill();
    rgba(cr, TEAL, 1.0);
    cr.arc(x, y, 7.0, 0.0, 2.0 * PI);
    let _ = cr.fill_preserve();
    rgba(cr, WHITE, 1.0);
    cr.set_line_width(2.0);
    let _ = cr.stroke();

    cr.select_font_face("sans-serif", FontSlant::Normal, FontWeight::Normal);
    cr.set_font_size(15.0);
    if !s.bubble.is_empty() {
        let lines = wrap(cr, &s.bubble, 340.0);
        let bw = lines.iter().map(|l| advance(cr, l)).fold(0.0, f64::max) + 28.0;
        let bh = 22.0 * lines.len() as f64 + 18.0;
        let bx = (x + 24.0).min(s.size.0 - bw - 10.0).max(10.0);
        let by = (y + 18.0).min(s.size.1 - bh - 10.0).max(10.0);
        rgba(cr, DARK, 0.92);
        rounded(cr, bx, by, bw, bh, 12.0);
        let _ = cr.fill_preserve();
        rgba(cr, TEAL, 0.9);
        cr.set_line_width(1.5);
        let _ = cr.stroke();
        rgba(cr, WHITE, 1.0);
        for (i, l) in lines.iter().enumerate() {
            cr.move_to(bx + 14.0, by + 26.0 + 22.0 * i as f64);
            let _ = cr.show_text(l);
        }
    }

    let (px, py, pw, ph) = s.pill();
    rgba(cr, RED, 0.95);
    rounded(cr, px, py, pw, ph, ph / 2.0);
    let _ = cr.fill();
    rgba(cr, DARK, 1.0);
    cr.move_to(px + (pw - advance(cr, "Stop")) / 2.0, py + 20.0);
    let _ = cr.show_text("Stop");
    draw_card(cr, s);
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
        for (bx, label, col) in [(cx + 20.0, "Allow", TEAL), (cx + 200.0, "Deny", RED)] {
            rgba(cr, col, 1.0);
            rounded(cr, bx, cy + ch - 46.0, 160.0, 32.0, 8.0);
            let _ = cr.fill();
            rgba(cr, DARK, 1.0);
            cr.move_to(bx + 80.0 - advance(cr, label) / 2.0, cy + ch - 25.0);
            let _ = cr.show_text(label);
        }
    }
}
