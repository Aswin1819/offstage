//! Ink is what the agent draws over the screen to show the human
//! something: marks on words that it found by their text, and shapes at
//! points. Each mark draws itself in, like a pen, one after another.

use super::*;

type Rect = (f64, f64, f64, f64);

/// A mark stays this long, unless the agent clears it first.
pub const LIFE: f64 = 90.0;
/// Marks fade out this fast.
pub const OUT: f64 = 0.3;
/// The next mark starts drawing this much later.
pub const STAGGER: f64 = 0.35;

pub struct Ink {
    kind: String,
    boxes: Vec<Rect>,
    points: Vec<(f64, f64)>,
    label: String,
    color: (f64, f64, f64),
    label_xy: (f64, f64), // where the label goes, picked off text
    pub at: Instant,
}

impl Ink {
    /// parse reads the marks of an ink message; o is the overlay's place on
    /// the screen. The first mark starts at start.
    pub fn parse(list: &[Value], o: (f64, f64), start: Instant, avoid: &[Rect]) -> Vec<Ink> {
        let f = |v: &Value| v.as_f64();
        let mut ink: Vec<Ink> = list.iter()
            .enumerate()
            .map(|(i, m)| Ink {
                kind: m["kind"].as_str().unwrap_or("highlight").into(),
                boxes: m["boxes"].as_array().into_iter().flatten().filter_map(|b| Some((f(&b[0])? - o.0, f(&b[1])? - o.1, f(&b[2])?, f(&b[3])?))).collect(),
                points: m["points"].as_array().into_iter().flatten().filter_map(|p| Some((f(&p[0])? - o.0, f(&p[1])? - o.1))).collect(),
                label: m["label"].as_str().unwrap_or("").chars().take(60).collect(),
                color: match m["color"].as_str() {
                    Some("violet") => mix(1.0),
                    Some("amber") => AMBER,
                    Some("red") => RED,
                    Some("green") => (0.4, 0.86, 0.48),
                    _ => mix(0.0),
                },
                label_xy: (0.0, 0.0),
                at: start + Duration::from_secs_f64(STAGGER * i as f64),
            })
            .collect();
        for i in ink.iter_mut().filter(|i| i.kind == "arrow" && !i.boxes.is_empty()) {
            i.points = arrow_to(&i.boxes, avoid);
        }
        for i in ink.iter_mut().filter(|i| !i.label.is_empty()) {
            i.label_xy = i.label_spot(avoid);
        }
        ink
    }

    /// The path the pen draws, in order. Text marks have one per line.
    fn strokes(&self) -> Vec<Vec<(f64, f64)>> {
        let ring = |cx: f64, cy: f64, rx: f64, ry: f64| -> Vec<(f64, f64)> {
            // a pen loop: it starts upper left and overlaps its start a little
            (0..=72).map(|i| -2.4 + 2.0 * PI * 1.06 * i as f64 / 72.0).map(|a| (cx + rx * a.cos(), cy + ry * a.sin())).collect()
        };
        let rect = |(x, y, w, h): Rect| vec![(x, y), (x + w, y), (x + w, y + h), (x, y + h), (x, y)];
        let p = &self.points;
        match self.kind.as_str() {
            "underline" => self.boxes.iter().map(|&(x, y, w, h)| vec![(x, y + h + 2.0), (x + w, y + h + 2.0)]).collect(),
            "box" if !self.boxes.is_empty() => self.boxes.iter().map(|&(x, y, w, h)| rect((x - 5.0, y - 3.0, w + 10.0, h + 6.0))).collect(),
            "circle" if !self.boxes.is_empty() => {
                let (x0, y0) = self.boxes.iter().fold((f64::MAX, f64::MAX), |a, b| (a.0.min(b.0), a.1.min(b.1)));
                let (x1, y1) = self.boxes.iter().fold((f64::MIN, f64::MIN), |a, b| (a.0.max(b.0 + b.2), a.1.max(b.1 + b.3)));
                let (x, y, w, h) = (x0, y0, x1 - x0, y1 - y0);
                vec![ring(x + w / 2.0, y + h / 2.0, w / 2.0 + 12.0, h / 2.0 + 6.0)]
            }
            "circle" if p.len() == 1 => vec![ring(p[0].0, p[0].1, 34.0, 34.0)],
            "circle" if p.len() >= 2 => {
                let (x, y, w, h) = corners(p[0], p[1]);
                vec![ring(x + w / 2.0, y + h / 2.0, w / 2.0, h / 2.0)]
            }
            "box" if p.len() >= 2 => vec![rect(corners(p[0], p[1]))],
            "box" if p.len() == 1 => vec![rect((p[0].0 - 30.0, p[0].1 - 22.0, 60.0, 44.0))],
            "arrow" if p.len() == 1 => vec![shorten(&[(p[0].0 + 120.0, p[0].1 + 84.0), p[0]])],
            "arrow" if p.len() >= 2 => vec![shorten(&p[..2])],
            "line" | "path" => vec![p.clone()],
            _ => vec![],
        }
    }

    /// bounds is the box around the mark.
    pub fn bounds(&self) -> Rect {
        let pts: Vec<(f64, f64)> = self.boxes.iter().flat_map(|&(x, y, w, h)| [(x, y), (x + w, y + h)]).chain(self.strokes().into_iter().flatten()).chain(self.points.iter().copied()).collect();
        if pts.is_empty() {
            return (0.0, 0.0, 0.0, 0.0);
        }
        let (x0, y0) = pts.iter().fold((f64::MAX, f64::MAX), |a, p| (a.0.min(p.0), a.1.min(p.1)));
        let (x1, y1) = pts.iter().fold((f64::MIN, f64::MIN), |a, p| (a.0.max(p.0), a.1.max(p.1)));
        (x0, y0, x1 - x0, y1 - y0)
    }

    /// keep_out is where the bubble and the panel must not go: the mark
    /// and its label.
    pub fn keep_out(&self) -> Rect {
        let (x, y, w, h) = self.bounds();
        (x - 10.0, y - 40.0, w.max(160.0) + 20.0, h + 80.0)
    }

    /// draw draws the mark as far as the pen got; closing is when the agent
    /// cleared the marks.
    pub fn draw(&self, cr: &Context, now: Instant, closing: Option<Instant>) {
        if now < self.at {
            return;
        }
        let age = now.duration_since(self.at).as_secs_f64();
        let left = if closing.is_some() { OUT - since(closing, now) } else { LIFE - age };
        let a = (left / OUT).clamp(0.0, 1.0) * (age / 0.12).min(1.0);
        let k = if calm() { 1.0 } else { ease_out((age / 0.5).min(1.0)) };
        let col = self.color;
        cr.set_line_cap(cairo::LineCap::Round);
        cr.set_line_join(cairo::LineJoin::Round);
        if self.kind == "highlight" {
            // a marker sweeps over the words, line after line
            let total: f64 = self.boxes.iter().map(|b| b.2).sum();
            let mut left = k * total;
            for &(x, y, w, h) in &self.boxes {
                let run = left.min(w);
                left -= run;
                if run <= 0.0 {
                    break;
                }
                rgba(cr, col, 0.30 * a);
                rounded(cr, x - 3.0, y - 1.0, run + 6.0, h + 2.0, 4.0);
                let _ = cr.fill();
                rgba(cr, col, 0.9 * a);
                cr.set_line_width(2.0);
                cr.move_to(x - 1.0, y + h + 1.0);
                cr.line_to(x + run + 1.0, y + h + 1.0);
                let _ = cr.stroke();
            }
        } else {
            let strokes = self.strokes();
            let total: f64 = strokes.iter().map(|s| length(s)).sum();
            let mut left = k * total;
            for s in &strokes {
                let run = left.min(length(s));
                left -= run;
                if run <= 0.0 {
                    break;
                }
                let part = cut(s, run);
                for (wide, alpha) in [(9.0, 0.18), (3.0, 1.0)] {
                    rgba(cr, col, alpha * a);
                    cr.set_line_width(wide);
                    cr.move_to(part[0].0, part[0].1);
                    for p in &part[1..] {
                        cr.line_to(p.0, p.1);
                    }
                    let _ = cr.stroke();
                }
                if self.kind == "arrow" && part.len() >= 2 {
                    // the head grows at the tip as the shaft arrives
                    let (t, b) = (part[part.len() - 1], part[part.len() - 2]);
                    let ang = (b.1 - t.1).atan2(b.0 - t.0);
                    let size = 16.0 * ((k - 0.6) / 0.4).clamp(0.0, 1.0);
                    rgba(cr, col, a);
                    cr.set_line_width(3.0);
                    for d in [-0.5, 0.5] {
                        cr.move_to(t.0, t.1);
                        cr.line_to(t.0 + size * (ang + d).cos(), t.1 + size * (ang + d).sin());
                    }
                    let _ = cr.stroke();
                }
            }
        }
        if !self.label.is_empty() {
            let la = a * ((age - 0.3) / 0.25).clamp(0.0, 1.0);
            cr.select_font_face("sans-serif", FontSlant::Normal, FontWeight::Bold);
            cr.set_font_size(14.0);
            let (lx, ly) = self.label_xy;
            let rise = 6.0 * (1.0 - ease_out(((age - 0.3) / 0.3).clamp(0.0, 1.0)));
            pill(cr, lx, ly + rise, &self.label, col, la);
        }
    }

    /// label_spot picks where the label goes: at the tail of an arrow, or
    /// next to the mark where it covers the least text.
    fn label_spot(&self, avoid: &[Rect]) -> (f64, f64) {
        let size = (8.5 * self.label.chars().count() as f64 + 20.0, 28.0);
        if matches!(self.kind.as_str(), "arrow" | "line" | "path") {
            let tail = self.strokes().first().and_then(|s| s.first().copied()).unwrap_or_default();
            return (tail.0 - 10.0, tail.1 + 6.0);
        }
        if self.kind == "label" {
            return self.points.first().copied().unwrap_or_default();
        }
        let (x, y, w, h) = self.bounds();
        let tries = [
            (x + w + 10.0, y + h / 2.0 - 14.0), // right
            (x, y - 36.0),                      // above
            (x, y + h + 8.0),                   // below
            (x - size.0 - 10.0, y + h / 2.0 - 14.0), // left
        ];
        let cost = |&(lx, ly): &(f64, f64)| -> f64 {
            let r = (lx, ly, size.0, size.1);
            (if lx < 0.0 || ly < 0.0 { 1e9 } else { 0.0 }) + avoid.iter().map(|&b| overlap(r, b)).sum::<f64>()
        };
        *tries.iter().min_by(|a, b| cost(a).total_cmp(&cost(b))).unwrap()
    }
}

/// arrow_to picks where an arrow to words comes from: the side whose
/// shaft crosses the least text, so that it does not point at the wrong
/// line. It returns the shaft's two ends.
fn arrow_to(boxes: &[Rect], avoid: &[Rect]) -> Vec<(f64, f64)> {
    let (x, y, _, h) = boxes[0];
    let (lx, ly, lw, lh) = boxes[boxes.len() - 1];
    let sides = [
        [(x - 120.0, y + h / 2.0 + 28.0), (x - 4.0, y + h / 2.0)],             // from the left
        [(lx + lw + 120.0, ly + lh / 2.0 + 28.0), (lx + lw + 4.0, ly + lh / 2.0)], // from the right
        [(x + 80.0, y + h + 100.0), (x + 20.0, y + h + 3.0)],                 // from below
        [(x + 80.0, y - 100.0), (x + 20.0, y - 3.0)],                         // from above
    ];
    let mine = |p: (f64, f64)| boxes.iter().any(|&b| inside((b.0 - 6.0, b.1 - 6.0, b.2 + 12.0, b.3 + 12.0), p.0, p.1));
    let cost = |s: &[(f64, f64); 2]| -> f64 {
        (0..=30)
            .map(|i| i as f64 / 30.0)
            .map(|k| (s[0].0 + (s[1].0 - s[0].0) * k, s[0].1 + (s[1].1 - s[0].1) * k))
            .map(|p| if p.0 < 0.0 || p.1 < 0.0 { 10.0 } else if !mine(p) && avoid.iter().any(|&b| inside(b, p.0, p.1)) { 1.0 } else { 0.0 })
            .sum()
    };
    let best = sides.iter().min_by(|a, b| cost(a).total_cmp(&cost(b))).unwrap();
    shorten(best)
}

/// pill draws a label in a dark rounded box with a coloured edge.
fn pill(cr: &Context, x: f64, y: f64, text: &str, col: (f64, f64, f64), a: f64) {
    let w = advance(cr, text) + 20.0;
    rgba(cr, DARK, 0.92 * a);
    rounded(cr, x, y, w, 28.0, 9.0);
    let _ = cr.fill_preserve();
    rgba(cr, col, a);
    cr.set_line_width(1.5);
    let _ = cr.stroke();
    rgba(cr, WHITE, a);
    cr.move_to(x + 10.0, y + 19.0);
    let _ = cr.show_text(text);
}

fn corners(a: (f64, f64), b: (f64, f64)) -> Rect {
    (a.0.min(b.0), a.1.min(b.1), (a.0 - b.0).abs(), (a.1 - b.1).abs())
}

/// shorten stops an arrow a little before its point, so that the tip does
/// not hide what it points at.
fn shorten(p: &[(f64, f64)]) -> Vec<(f64, f64)> {
    let (a, b) = (p[0], p[1]);
    let d = (b.0 - a.0).hypot(b.1 - a.1).max(1.0);
    let k = (d - 8.0).max(0.0) / d;
    vec![a, (a.0 + (b.0 - a.0) * k, a.1 + (b.1 - a.1) * k)]
}

fn length(s: &[(f64, f64)]) -> f64 {
    s.windows(2).map(|w| (w[1].0 - w[0].0).hypot(w[1].1 - w[0].1)).sum()
}

/// cut returns the first run pixels of the path s.
fn cut(s: &[(f64, f64)], mut run: f64) -> Vec<(f64, f64)> {
    let mut out = vec![s[0]];
    for w in s.windows(2) {
        let d = (w[1].0 - w[0].0).hypot(w[1].1 - w[0].1);
        if d >= run {
            let k = if d > 0.0 { run / d } else { 0.0 };
            out.push((w[0].0 + (w[1].0 - w[0].0) * k, w[0].1 + (w[1].1 - w[0].1) * k));
            return out;
        }
        run -= d;
        out.push(w[1]);
    }
    out
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn cut_stops_inside_a_segment() {
        let s = [(0.0, 0.0), (10.0, 0.0), (10.0, 10.0)];
        assert_eq!(cut(&s, 15.0), vec![(0.0, 0.0), (10.0, 0.0), (10.0, 5.0)]);
        assert_eq!(length(&s), 20.0);
    }

    #[test]
    fn parse_moves_marks_to_the_overlay() {
        let v: Value = serde_json::from_str(r#"[{"kind":"underline","boxes":[[110,220,50,20]]},{"kind":"arrow","points":[[5,6],[50,60]],"label":"here"}]"#).unwrap();
        let now = Instant::now();
        let ink = Ink::parse(v.as_array().unwrap(), (100.0, 200.0), now, &[]);
        assert_eq!(ink[0].boxes, vec![(10.0, 20.0, 50.0, 20.0)]);
        assert_eq!(ink[0].strokes(), vec![vec![(10.0, 42.0), (60.0, 42.0)]]);
        assert!(ink[1].at > now && ink[1].points[0] == (-95.0, -194.0));
        let v: Value = serde_json::from_str(r#"[{"kind":"circle","boxes":[[0,0,40,20]]}]"#).unwrap();
        let b = Ink::parse(v.as_array().unwrap(), (0.0, 0.0), now, &[])[0].bounds(); // the ring is sampled
        assert!((b.0 + 12.0).abs() < 0.1 && (b.2 - 64.0).abs() < 0.1 && (b.3 - 32.0).abs() < 0.1, "{b:?}");
    }

    #[test]
    fn arrow_comes_from_the_empty_side() {
        // text to the left of and under the words; empty space to the right
        let words = [(300.0, 100.0, 80.0, 20.0)];
        let text = [(0.0, 100.0, 290.0, 20.0), (0.0, 120.0, 400.0, 20.0), (0.0, 80.0, 700.0, 20.0)];
        let p = arrow_to(&words, &text);
        assert!(p[1].0 > 380.0, "{p:?}");
    }
}
