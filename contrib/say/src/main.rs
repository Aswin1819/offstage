//! offstage-say speaks text with a local voice (Supertonic, which reads
//! text without a phonemizer). It takes the text as
//! arguments, or one sentence per line on stdin, and plays it through
//! PipeWire as each sentence is ready. Nothing leaves the computer.
use sherpa_onnx::{GenerationConfig, OfflineTts, OfflineTtsConfig, OfflineTtsModelConfig, OfflineTtsSupertonicModelConfig};
use std::io::{BufRead, Write};
use std::path::PathBuf;
use std::process::{Command, Stdio};

/// voice returns the folder of the voice model: $OFFSTAGE_VOICE, else
/// ~/.local/share/offstage/voice.
fn voice() -> PathBuf {
    std::env::var_os("OFFSTAGE_VOICE").map(PathBuf::from).unwrap_or_else(|| {
        PathBuf::from(std::env::var_os("HOME").unwrap_or_default()).join(".local/share/offstage/voice")
    })
}

fn main() {
    let dir = voice();
    let f = |name: &str| {
        let mut p = dir.join(name);
        if !p.exists() {
            p = dir.join(name.replace(".onnx", ".int8.onnx"));
        }
        Some(p.to_string_lossy().into_owned())
    };
    let config = OfflineTtsConfig {
        model: OfflineTtsModelConfig {
            supertonic: OfflineTtsSupertonicModelConfig {
                duration_predictor: f("duration_predictor.onnx"),
                text_encoder: f("text_encoder.onnx"),
                vector_estimator: f("vector_estimator.onnx"),
                vocoder: f("vocoder.onnx"),
                tts_json: f("tts.json"),
                unicode_indexer: f("unicode_indexer.bin"),
                voice_style: f("voice.bin"),
            },
            num_threads: 2,
            ..Default::default()
        },
        max_num_sentences: 1,
        ..Default::default()
    };
    let Some(tts) = OfflineTts::create(&config) else {
        eprintln!("offstage-say: cannot load the voice in {}", dir.display());
        std::process::exit(2);
    };
    let rate = tts.sample_rate().to_string();
    let mut play = match Command::new("pw-cat")
        .args(["--playback", "--raw", "--format", "f32", "--channels", "1", "--rate", &rate, "-"])
        .stdin(Stdio::piped())
        .spawn()
    {
        Ok(p) => p,
        Err(e) => {
            eprintln!("offstage-say: pw-cat: {e}");
            std::process::exit(2);
        }
    };
    let mut out = play.stdin.take().unwrap();
    let args: Vec<String> = std::env::args().skip(1).collect();
    let lines: Box<dyn Iterator<Item = String>> = if args.is_empty() {
        Box::new(std::io::stdin().lock().lines().map_while(Result::ok))
    } else {
        Box::new(std::iter::once(args.join(" ")))
    };
    let opts = GenerationConfig { speed: 1.05, ..Default::default() };
    for line in lines {
        let line = line.trim();
        if line.is_empty() {
            continue;
        }
        let Some(audio) = tts.generate_with_config(line, &opts, None::<fn(&[f32], f32) -> bool>) else {
            continue;
        };
        let bytes: Vec<u8> = audio.samples().iter().flat_map(|x| x.to_le_bytes()).collect();
        if out.write_all(&bytes).is_err() {
            break; // the player stopped: someone pressed stop
        }
    }
    drop(out);
    let _ = play.wait();
}
