package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Overlay talks to offstage-overlay (contrib/overlay), which draws the
// agent's cursor, clicks, words and approval card on the human's screen.
// The methods of a nil Overlay do nothing.
type Overlay struct {
	conn    net.Conn
	answers chan bool
	granted chan struct{}
	Stopped chan struct{} // gets a value when the human presses Stop
	Tasks   chan string   // tasks that the human spoke or typed into the overlay
	Done    chan struct{} // closed when the overlay goes away

	mu    sync.Mutex
	drawn []string // the overlay's last texts, in ownKey form, so that OCR can skip them
}

// OverlaySocket is the socket path of offstage-overlay.
func OverlaySocket() string {
	if p := os.Getenv("OFFSTAGE_OVERLAY_SOCK"); p != "" {
		return p
	}
	return filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "offstage-overlay.sock")
}

// DialOverlay connects to a running offstage-overlay.
func DialOverlay(path string) (*Overlay, error) {
	conn, err := net.Dial("unix", path)
	if err != nil {
		return nil, err
	}
	o := &Overlay{conn: conn, answers: make(chan bool, 1), granted: make(chan struct{}, 1), Stopped: make(chan struct{}, 1),
		Tasks: make(chan string, 4), Done: make(chan struct{})}
	go func() {
		defer close(o.Done)
		sc := bufio.NewScanner(conn)
		for sc.Scan() {
			var m struct {
				Answer  string `json:"answer"`
				By      string `json:"by"` // click or countdown
				Stop    bool   `json:"stop"`
				Task    string `json:"task"`
				Granted bool   `json:"granted"`
				Suggest bool   `json:"suggest"`
			}
			if json.Unmarshal(sc.Bytes(), &m) != nil {
				continue
			}
			if m.Stop {
				o.signalStop()
			}
			if m.Answer != "" {
				if m.By == "" {
					m.By = "an overlay that does not say"
				}
				fmt.Fprintf(os.Stderr, "card answered %s by %s\n", m.Answer, m.By)
				o.answers <- m.Answer == "yes"
			}
			if m.Granted {
				select {
				case o.granted <- struct{}{}:
				default:
				}
			}
			if m.Suggest {
				m.Task = SuggestTask
			}
			if m.Task != "" {
				select {
				case o.Tasks <- m.Task:
				default: // the agent is busy and has tasks waiting
				}
			}
		}
	}()
	return o, nil
}

func (o *Overlay) signalStop() {
	select {
	case o.Stopped <- struct{}{}:
	default:
	}
}

func (o *Overlay) send(m map[string]any) {
	if o == nil {
		return
	}
	b, _ := json.Marshal(m)
	_, _ = o.conn.Write(append(b, '\n'))
	var texts []string
	if t, ok := m["say"].(string); ok {
		texts = append(texts, t)
	}
	if t, ok := m["ask"].(string); ok {
		texts = append(texts, t)
	}
	if sh, ok := m["show"].(map[string]any); ok {
		texts = append(texts, fmt.Sprint(sh["title"]), fmt.Sprint(sh["text"]))
	}
	if len(texts) > 0 {
		o.mu.Lock()
		for _, t := range texts {
			o.drawn = append(o.drawn, ownKey(t))
		}
		o.drawn = o.drawn[max(0, len(o.drawn)-8):]
		o.mu.Unlock()
	}
}

// ownKey keeps only the lower-case letters and digits of s: OCR gets
// spaces and punctuation wrong more often than letters.
func ownKey(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

var ocrLine = regexp.MustCompile(`^\s*\[o\d+\] \S+ "((?:[^"\\]|\\.)+)".*? \((-?\d+),(-?\d+)\)`)

// Unseen drops the OCR lines of view that read the overlay's own bubble,
// card or panel, so that the agent does not take its words for the app's.
// A line of 12 or more letters from the overlay's text marks the overlay's
// area. A shorter line drops only near such a line, so that a single word
// of the app, such as a button that the bubble names, stays.
func (o *Overlay) Unseen(view string) string {
	if o == nil {
		return view
	}
	o.mu.Lock()
	drawn := append([]string(nil), o.drawn...)
	o.mu.Unlock()
	ours := func(k string) bool {
		return len(k) >= 3 && slices.ContainsFunc(drawn, func(d string) bool { return strings.Contains(d, k) })
	}
	type at struct{ x, y int }
	var marks []at
	lines := strings.Split(view, "\n")
	for _, l := range lines {
		if m := ocrLine.FindStringSubmatch(l); m != nil && len(ownKey(m[1])) >= 12 && ours(ownKey(m[1])) {
			x, _ := strconv.Atoi(m[2])
			y, _ := strconv.Atoi(m[3])
			marks = append(marks, at{x, y})
		}
	}
	kept := lines[:0]
	for _, l := range lines {
		if m := ocrLine.FindStringSubmatch(l); m != nil && ours(ownKey(m[1])) {
			x, _ := strconv.Atoi(m[2])
			y, _ := strconv.Atoi(m[3])
			if slices.ContainsFunc(marks, func(p at) bool { return abs(p.x-x) < 300 && abs(p.y-y) < 60 }) {
				continue
			}
		}
		kept = append(kept, l)
	}
	return strings.Join(kept, "\n")
}

// SuggestTask is the task when the human calls the agent without words.
const SuggestTask = "I called you without saying anything. Look at the screen: the window with focus and what it shows. Suggest one to three useful things you could do for me right now, specific to what is on the screen, not general tips. Show them in a panel titled Suggestions as a numbered list, and say in one short sentence that I can say a number. Do not change anything."

// Say shows text in the bubble next to the agent cursor.
func (o *Overlay) Say(text string) { o.send(map[string]any{"say": noMarkdown(text)}) }

var (
	mdLink  = regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`)
	mdMarks = strings.NewReplacer("**", "", "__", "", "`", "")
	mdLine  = regexp.MustCompile(`(?m)^[ \t]*(#{1,6}|[-*•]|\d+\.)[ \t]+`)
)

// noMarkdown takes the markdown marks out of text: the bubble shows plain
// text, and the model writes markdown now and then.
func noMarkdown(text string) string {
	return mdLine.ReplaceAllString(mdMarks.Replace(mdLink.ReplaceAllString(text, "$1")), "")
}

// Avoid tells the overlay where the screen has text, so that the bubble
// and the panel keep off it. Each box is x, y, width, height.
func (o *Overlay) Avoid(boxes [][4]int) {
	if len(boxes) > 0 {
		o.send(map[string]any{"avoid": boxes})
	}
}

// Show opens a panel with a title, text and an optional image file.
func (o *Overlay) Show(title, text, image string) {
	o.send(map[string]any{"show": map[string]any{"title": title, "text": text, "image": image}})
}

// Click moves the agent cursor to the global point x,y and rings it.
func (o *Overlay) Click(x, y float64) {
	o.send(map[string]any{"cursor": []float64{x, y}})
	o.send(map[string]any{"click": []float64{x, y}})
}

// Ink draws marks over the screen; see annotateTool. Nil removes them.
func (o *Overlay) Ink(marks []map[string]any) { o.send(map[string]any{"ink": marks}) }

// Ask shows the approval card and waits for Allow or Deny. Stop denies.
func (o *Overlay) Ask(q string) bool {
	o.drainAnswers()
	o.send(map[string]any{"ask": q})
	select {
	case yes := <-o.answers:
		return yes
	case <-o.Stopped:
		o.signalStop() // the run still has to stop
		return false
	case <-o.Done:
		return false
	}
}

// drainAnswers drops an answer to an earlier card, such as a countdown
// that ran out after a Stop, so that it cannot answer the next card.
func (o *Overlay) drainAnswers() {
	select {
	case <-o.answers:
	default:
	}
}

// Countdown shows the card with a 3 s countdown: the action runs when
// the time is up, unless the human cancels it. Stop cancels it too.
func (o *Overlay) Countdown(q string) bool {
	o.drainAnswers()
	o.send(map[string]any{"ask": q, "countdown": 3})
	select {
	case yes := <-o.answers:
		return yes
	case <-o.Stopped:
		o.signalStop()
		return false
	case <-o.Done:
		return false
	}
}

// Glide is how long the overlay's cursor takes to reach a point.
const Glide = 700 * time.Millisecond

// Acquire waits until the agent may act on the screen: the overlay's text
// box must not hold the keyboard while Wispr types into it. After 15 s
// without the overlay's grant it fails: the agent must not type while the
// human talks or types into the box.
func (o *Overlay) Acquire(ctx context.Context) error {
	if o == nil {
		return nil
	}
	select { // a grant that came after an earlier Acquire gave up
	case <-o.granted:
	default:
	}
	o.send(map[string]any{"acquire": true})
	select {
	case <-o.granted:
	case <-time.After(15 * time.Second):
		o.Release() // drop the request, or the overlay grants it later
		return fmt.Errorf("the human is talking or typing into the overlay's box: try again in a moment")
	case <-o.Done:
		return fmt.Errorf("the overlay went away")
	case <-ctx.Done():
		return ctx.Err()
	}
	return nil
}

// Release ends the action that Acquire allowed.
func (o *Overlay) Release() { o.send(map[string]any{"release": true}) }

// Listen asks the overlay to take spoken or typed tasks from the human,
// and to stay open while this connection lasts.
func (o *Overlay) Listen() { o.send(map[string]any{"listen": true}) }

// Busy shows the Stop pill while a task runs, and fades the agent away
// after it.
func (o *Overlay) Busy(busy bool) { o.send(map[string]any{"busy": busy}) }

// Close drops the connection. The bubble keeps the last words until the
// overlay exits.
func (o *Overlay) Close() error {
	if o == nil {
		return nil
	}
	return o.conn.Close()
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
