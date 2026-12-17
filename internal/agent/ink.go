package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// annotateTool is the tool definition that the model gets with an overlay.
var annotateTool = block{
	"name":        "annotate",
	"description": "Draw on the screen to show the human something. It changes nothing. Mark words by their text: the tool finds the exact words on the screen, also a few words inside a paragraph or a sentence that runs over lines, and marks only them. To mark words, always pass text, never points: text finds them exactly. Draw shapes at screen points only for things without words. The marks draw one after another and stay until the next task, or until you clear them. Use it when the human asks where something is, asks you to show, explain or point out something, or when a mark makes your answer clearer.",
	"input_schema": block{
		"type": "object",
		"properties": block{
			"marks": block{
				"type": "array",
				"items": block{
					"type": "object",
					"properties": block{
						"text":   block{"type": "string", "description": "the words to mark, as they are on the screen"},
						"nth":    block{"type": "integer", "description": "with text: which match, when the words are on the screen more than once; 1 is the first in reading order"},
						"style":  block{"type": "string", "enum": []string{"highlight", "underline", "box", "circle", "arrow"}, "description": "with text; default highlight; arrow points at the words"},
						"shape":  block{"type": "string", "enum": []string{"arrow", "line", "path", "circle", "box", "label"}, "description": "without text: arrow to one point, or from the first point to the second; line and path through the points; circle and box around one point or two corners; label puts the label at the point"},
						"points": block{"type": "array", "items": block{"type": "array", "items": block{"type": "number"}}, "description": "screen points [[x, y], ...] for shape"},
						"label":  block{"type": "string", "description": "a few words, optional"},
						"color":  block{"type": "string", "enum": []string{"teal", "violet", "amber", "red", "green"}},
					},
				},
			},
			"clear": block{"type": "boolean", "description": "remove the marks on the screen first"},
		},
	},
}

// annotate finds the words of the text marks on the screen and sends the
// marks to the overlay.
func annotate(ctx context.Context, o Options, args map[string]any) ([]block, bool) {
	logCall(o.Log, "annotate", args)
	if c, _ := args["clear"].(bool); c {
		o.Overlay.Ink(nil)
	}
	marks, _ := args["marks"].([]any)
	var ink []map[string]any
	var notes []string
	var words []word
	read := false
	for i, m := range marks {
		m, _ := m.(map[string]any)
		item := map[string]any{"label": m["label"], "color": m["color"]}
		if text, _ := m["text"].(string); text != "" {
			if !read {
				words, read = screenWords(ctx), true
				if words == nil {
					return []block{{"type": "text", "text": "Could not read the screen's words. Draw shapes at points instead."}}, true
				}
			}
			nth, _ := m["nth"].(float64)
			boxes, near := findPhrase(words, text, int(nth))
			if boxes == nil {
				notes = append(notes, fmt.Sprintf("mark %d: %q is not on the screen; the closest words are %q. Fix the text or draw a shape.", i+1, text, near))
				continue
			}
			style, _ := m["style"].(string)
			if style == "" {
				style = "highlight"
			}
			item["kind"], item["boxes"] = style, boxes
			notes = append(notes, fmt.Sprintf("mark %d: %s on %d line(s) at %v", i+1, style, len(boxes), boxes))
		} else {
			shape, _ := m["shape"].(string)
			pts, _ := m["points"].([]any)
			if shape == "" || len(pts) == 0 {
				notes = append(notes, fmt.Sprintf("mark %d: needs text, or a shape and points", i+1))
				continue
			}
			item["kind"], item["points"] = shape, pts
			notes = append(notes, fmt.Sprintf("mark %d: %s drawn", i+1, shape))
		}
		ink = append(ink, item)
	}
	if len(ink) > 0 {
		o.Overlay.Ink(ink)
	}
	return []block{{"type": "text", "text": strings.Join(append(notes, "The marks are on the screen. Do not list them in your answer: say in one short sentence what they show."), "\n")}}, len(ink) == 0 && len(marks) > 0
}

// word is one word that OCR read on the screen, in global logical pixels.
// Its box takes the height of its text line, so that marks on one line
// line up.
type word struct {
	text       string
	x, y, w, h int
	line       string
}

// screenWords reads the words on the focused monitor. It captures the
// monitor at twice its logical size: OCR reads small screen text much
// better then.
func screenWords(ctx context.Context) []word {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "hyprctl", "monitors", "-j").Output()
	if err != nil {
		return nil
	}
	var mons []struct {
		Name    string
		X, Y    int
		Focused bool
	}
	if json.Unmarshal(out, &mons) != nil {
		return nil
	}
	for _, m := range mons {
		if !m.Focused {
			continue
		}
		grim := exec.CommandContext(ctx, "grim", "-o", m.Name, "-s", "2", "-t", "png", "-")
		tess := exec.CommandContext(ctx, "tesseract", "stdin", "stdout", "--psm", "3", "tsv")
		tess.Stdin, _ = grim.StdoutPipe()
		if grim.Start() != nil {
			return nil
		}
		tsv, err := tess.Output()
		grim.Wait()
		if err != nil {
			return nil
		}
		return parseWords(string(tsv), 2, m.X, m.Y)
	}
	return nil
}

// parseWords reads tesseract TSV. It divides pixels by scale and adds the
// monitor's place.
func parseWords(tsv string, scale float64, ox, oy int) []word {
	lines := map[string][2]int{} // top and height of each text line
	var words []word
	for _, l := range strings.Split(tsv, "\n") {
		f := strings.Split(l, "\t")
		if len(f) < 12 {
			continue
		}
		n := make([]int, 10)
		for i := range n {
			n[i], _ = strconv.Atoi(f[i])
		}
		key := f[1] + "." + f[2] + "." + f[3] + "." + f[4]
		at := func(v, o int) int { return o + int(math.Round(float64(v)/scale)) }
		switch {
		case n[0] == 4:
			lines[key] = [2]int{at(n[7], oy), at(n[9], 0)}
		case n[0] == 5 && strings.TrimSpace(f[11]) != "":
			w := word{text: f[11], x: at(n[6], ox), y: at(n[7], oy), w: at(n[8], 0), h: at(n[9], 0), line: key}
			if ln, ok := lines[key]; ok {
				w.y, w.h = ln[0], ln[1]
			}
			words = append(words, w)
		}
	}
	return words
}

// norm keeps the letters and digits of s, in lower case.
func norm(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

// similar returns 1 for equal words and less the more letters differ.
func similar(a, b string) float64 {
	ra, rb := []rune(a), []rune(b)
	if len(ra) == 0 || len(rb) == 0 {
		return 0
	}
	prev := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur := make([]int, len(rb)+1)
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			c := 1
			if ra[i-1] == rb[j-1] {
				c = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+c)
		}
		prev = cur
	}
	return 1 - float64(prev[len(rb)])/float64(max(len(ra), len(rb)))
}

// findPhrase finds the words of text in words, which are in reading order,
// and returns one box per text line that the match covers. OCR misreads
// letters, so words only have to be similar. nth picks the nth match;
// 0 picks the best. Without a match it returns the closest words.
func findPhrase(words []word, text string, nth int) ([][4]int, string) {
	var want []string
	for _, t := range strings.Fields(text) {
		if t = norm(t); t != "" {
			want = append(want, t)
		}
	}
	var seq []word // the words with letters or digits
	for _, w := range words {
		if norm(w.text) != "" {
			seq = append(seq, w)
		}
	}
	if len(want) == 0 || len(seq) < len(want) {
		return nil, ""
	}
	type hit struct {
		at    int
		score float64
	}
	var hits []hit
	best := hit{-1, 0}
	for i := 0; i+len(want) <= len(seq); i++ {
		sum := 0.0
		for k, t := range want {
			sum += similar(t, norm(seq[i+k].text))
		}
		h := hit{i, sum / float64(len(want))}
		if h.score > best.score {
			best = h
		}
		if h.score >= 0.75 && (len(hits) == 0 || i >= hits[len(hits)-1].at+len(want)) {
			hits = append(hits, h)
		} else if h.score >= 0.75 && h.score > hits[len(hits)-1].score {
			hits[len(hits)-1] = h // an overlapping, better match
		}
	}
	pick := best
	if nth > 0 && nth <= len(hits) {
		pick = hits[nth-1]
	}
	if pick.score < 0.75 {
		if best.at < 0 {
			return nil, ""
		}
		var near []string
		for _, w := range seq[best.at : best.at+len(want)] {
			near = append(near, w.text)
		}
		return nil, strings.Join(near, " ")
	}
	var boxes [][4]int
	last := ""
	for _, w := range seq[pick.at : pick.at+len(want)] {
		if w.line != last {
			boxes = append(boxes, [4]int{w.x, w.y, w.w, w.h})
			last = w.line
			continue
		}
		b := &boxes[len(boxes)-1]
		right := max(b[0]+b[2], w.x+w.w)
		b[0] = min(b[0], w.x)
		b[2] = right - b[0]
	}
	return boxes, ""
}
