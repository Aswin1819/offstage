//! offstage-stt turns speech into text while the human talks, for
//! offstage-overlay. It records the microphone with pw-record and runs a
//! streaming sherpa-onnx model on the CPU.
//!
//! It loads the model once and then takes commands on stdin, one per line:
//!   start N   record the microphone for run N
//!   stop      stop recording
//! Output: JSON lines on stdout. {"run":N,"text":"..."} each time the text
//! changes, then {"run":N,"final":"..."} once after stop. It exits when
//! stdin closes.
//!
//! Usage: offstage-stt [-model DIR] [-wav FILE]
//! DIR holds a streaming transducer model (encoder, decoder and joiner .onnx
//! files and tokens.txt). The default is $OFFSTAGE_STT_MODEL, or the first
//! directory in ~/.local/share/offstage/stt. -wav reads a 16 kHz file
//! instead of the microphone and reports the time it took.

use std::io::{Read, Write};
use std::path::{Path, PathBuf};
use std::process::{Child, Command, Stdio};
use std::sync::mpsc;
use std::time::{Duration, Instant};

use serde_json::json;
use sherpa_onnx::{OnlineRecognizer, OnlineRecognizerConfig, OnlineStream, Wave};

const RATE: i32 = 16000;

fn main() {
    let args: Vec<String> = std::env::args().skip(1).collect();
    let flag = |name: &str| args.iter().position(|a| a == name).and_then(|i| args.get(i + 1)).cloned();
    let dir = flag("-model").map(PathBuf::from).or_else(default_model);
    let Some(dir) = dir else { die("no model: pass -model DIR or put one in ~/.local/share/offstage/stt") };
    let rec = load(&dir).unwrap_or_else(|e| die(&e));
    let stream = rec.create_stream();
    let mut out = Output::default();
    if let Some(wav) = flag("-wav") {
        let w = Wave::read(&wav).unwrap_or_else(|| die(&format!("{wav}: cannot read")));
        let start = Instant::now();
        for chunk in w.samples().chunks(w.sample_rate() as usize / 10) {
            stream.accept_waveform(w.sample_rate(), chunk);
            out.update(&rec, &stream);
        }
        out.finish(&rec, &stream);
        let audio = w.samples().len() as f64 / w.sample_rate() as f64;
        eprintln!("audio {audio:.1}s, decoded in {:.2}s", start.elapsed().as_secs_f64());
        return;
    }

    let (tx, rx) = mpsc::channel();
    let cmds = tx.clone();
    std::thread::spawn(move || {
        for line in std::io::stdin().lines().map_while(Result::ok) {
            let mut words = line.split_whitespace();
            let msg = match words.next() {
                Some("start") => Msg::Start(words.next().and_then(|n| n.parse().ok()).unwrap_or(0)),
                Some("stop") => Msg::Stop,
                _ => continue,
            };
            let _ = cmds.send(msg);
        }
        let _ = cmds.send(Msg::Quit);
    });
    let mut stream = rec.create_stream();
    let mut mic: Option<Child> = None;
    let mut run = 0;
    for msg in rx {
        match msg {
            Msg::Start(n) => {
                if let Some(mut m) = mic.take() {
                    let _ = m.kill();
                    let _ = m.wait();
                }
                run = n;
                stream = rec.create_stream();
                out = Output { run, ..Default::default() };
                match record(run, tx.clone()) {
                    Ok(m) => mic = Some(m),
                    Err(e) => say(json!({ "run": run, "error": format!("pw-record: {e}") })),
                }
            }
            Msg::Stop => {
                if let Some(m) = &mic {
                    // the last words are still on their way from the microphone
                    let pid = m.id();
                    std::thread::spawn(move || {
                        std::thread::sleep(Duration::from_millis(300));
                        let _ = Command::new("kill").arg(pid.to_string()).status();
                    });
                }
            }
            Msg::Audio(n, samples) if n == run => {
                stream.accept_waveform(RATE, &samples);
                out.update(&rec, &stream);
            }
            Msg::End(n) if n == run => {
                if let Some(mut m) = mic.take() {
                    let _ = m.wait();
                }
                out.finish(&rec, &stream);
            }
            Msg::Quit => break,
            _ => {} // audio of an older run
        }
    }
    if let Some(mut m) = mic {
        let _ = m.kill();
    }
}

enum Msg {
    Start(u64),
    Stop,
    Audio(u64, Vec<f32>),
    End(u64),
    Quit,
}

/// record starts pw-record and sends its audio for run as Msg::Audio, then
/// Msg::End.
fn record(run: u64, tx: mpsc::Sender<Msg>) -> std::io::Result<Child> {
    let mut mic = Command::new("pw-record")
        .args(["--raw", "--rate", &RATE.to_string(), "--channels", "1", "--format", "s16", "-"])
        .stdout(Stdio::piped())
        .spawn()?;
    let mut audio = mic.stdout.take().expect("pw-record stdout");
    std::thread::spawn(move || {
        let mut buf = vec![0u8; RATE as usize / 10 * 2]; // 100 ms
        loop {
            let n = match audio.read(&mut buf) {
                Ok(0) | Err(_) => break,
                Ok(n) => n & !1,
            };
            let samples = buf[..n].chunks_exact(2).map(|b| i16::from_le_bytes([b[0], b[1]]) as f32 / 32768.0).collect();
            if tx.send(Msg::Audio(run, samples)).is_err() {
                return;
            }
        }
        let _ = tx.send(Msg::End(run));
    });
    Ok(mic)
}

#[derive(Default)]
struct Output {
    run: u64,
    text: String,
}

impl Output {
    fn update(&mut self, rec: &OnlineRecognizer, stream: &OnlineStream) {
        while rec.is_ready(stream) {
            rec.decode(stream);
        }
        let text = rec.get_result(stream).map(|r| r.text.trim().to_string()).unwrap_or_default();
        if text != self.text {
            self.text = text;
            say(json!({ "run": self.run, "text": self.text }));
        }
    }

    fn finish(&mut self, rec: &OnlineRecognizer, stream: &OnlineStream) {
        // trailing silence lets the model emit the last word
        stream.accept_waveform(RATE, &vec![0.0; RATE as usize / 2]);
        stream.input_finished();
        self.update(rec, stream);
        say(json!({ "run": self.run, "final": self.text }));
    }
}

fn say(v: serde_json::Value) {
    let mut o = std::io::stdout().lock();
    let _ = writeln!(o, "{v}");
    let _ = o.flush();
}

fn die(msg: &str) -> ! {
    eprintln!("offstage-stt: {msg}");
    std::process::exit(1);
}

fn default_model() -> Option<PathBuf> {
    if let Ok(p) = std::env::var("OFFSTAGE_STT_MODEL") {
        return Some(p.into());
    }
    let root = PathBuf::from(std::env::var("HOME").ok()?).join(".local/share/offstage/stt");
    let mut dirs: Vec<PathBuf> = std::fs::read_dir(root).ok()?.flatten().map(|e| e.path()).filter(|p| p.is_dir()).collect();
    dirs.sort();
    dirs.into_iter().next()
}

/// load builds a recognizer from the transducer files in dir. It takes the
/// int8 file of a part when there is one.
fn load(dir: &Path) -> Result<OnlineRecognizer, String> {
    let files: Vec<String> = std::fs::read_dir(dir)
        .map_err(|e| format!("{}: {e}", dir.display()))?
        .flatten()
        .map(|e| e.file_name().to_string_lossy().into_owned())
        .collect();
    let pick = |part: &str| {
        let mut names: Vec<&String> = files.iter().filter(|f| f.starts_with(part) && f.ends_with(".onnx")).collect();
        names.sort_by_key(|f| !f.contains("int8"));
        names.first().map(|f| dir.join(f).to_string_lossy().into_owned())
    };
    let mut c = OnlineRecognizerConfig::default();
    c.model_config.transducer.encoder = pick("encoder");
    c.model_config.transducer.decoder = pick("decoder");
    c.model_config.transducer.joiner = pick("joiner");
    c.model_config.tokens = Some(dir.join("tokens.txt").to_string_lossy().into_owned());
    c.model_config.num_threads = std::thread::available_parallelism().map_or(2, |n| (n.get() / 2).max(1) as i32);
    c.decoding_method = Some("greedy_search".into());
    if c.model_config.transducer.encoder.is_none() || c.model_config.transducer.joiner.is_none() {
        return Err(format!("{}: no streaming transducer model (encoder, decoder, joiner .onnx)", dir.display()));
    }
    OnlineRecognizer::create(&c).ok_or_else(|| format!("{}: the model does not load", dir.display()))
}
