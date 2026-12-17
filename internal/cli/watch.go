package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hexadecimil/offstage/internal/hypr"
	"github.com/hexadecimil/offstage/internal/notifyd"
	"github.com/hexadecimil/offstage/internal/perceive"
)

// watchSpec is one "watch for" of the human.
type watchSpec struct {
	What, Window, Tab, Then string
	Words                   []string
	Gone                    bool
	Until                   time.Time
}

// watcher runs the watches of the serving agent: one goroutine each, woken
// by Hyprland's window events and new notifications, with a read of the
// window's accessible text at most every few seconds and OCR as the last
// resort.
type watcher struct {
	mu      sync.Mutex
	next    int
	specs   map[int]watchSpec
	cancels map[int]context.CancelFunc
	tasks   chan<- string                                 // the next tasks, for "then"
	say     func(string)                                  // shows a line to the human
	ocr     func(ctx context.Context, addr string) string // OCR text of a window; nil skips it
	every   time.Duration                                 // the timed check
	log     io.Writer
}

func newWatcher(tasks chan<- string, say func(string), ocr func(context.Context, string) string) *watcher {
	return &watcher{specs: map[int]watchSpec{}, cancels: map[int]context.CancelFunc{}, tasks: tasks, say: say, ocr: ocr, every: 5 * time.Second, log: io.Discard}
}

// call does what the watch_for tool asks.
func (w *watcher) call(args map[string]any) (string, error) {
	str := func(k string) string { s, _ := args[k].(string); return strings.TrimSpace(s) }
	switch str("action") {
	case "list":
		return w.list(), nil
	case "stop":
		id, _ := args["id"].(float64)
		return w.stop(int(id)), nil
	}
	words := strings.Fields(strings.ToLower(str("words")))
	if len(words) == 0 {
		return "", fmt.Errorf("give the words that will show")
	}
	mins, _ := args["minutes"].(float64)
	if mins <= 0 {
		mins = 30
	}
	gone, _ := args["gone"].(bool)
	s := watchSpec{What: str("what"), Window: str("window"), Tab: str("tab"), Then: str("then"), Words: words, Gone: gone,
		Until: time.Now().Add(time.Duration(min(mins, 240) * float64(time.Minute)))}
	if s.What == "" {
		s.What = strings.Join(words, " ")
	}
	id := w.add(s)
	return fmt.Sprintf("Watching (watch %d) until %s. End the task now; the human hears when it happens.", id, s.Until.Format("15:04")), nil
}

func (w *watcher) add(s watchSpec) int {
	ctx, cancel := context.WithDeadline(context.Background(), s.Until)
	w.mu.Lock()
	w.next++
	id := w.next
	w.specs[id], w.cancels[id] = s, cancel
	w.mu.Unlock()
	fmt.Fprintf(w.log, "watch %d: %s in %q until %s\n", id, strings.Join(s.Words, " "), s.Window, s.Until.Format("15:04"))
	go w.run(ctx, id, s)
	return id
}

func (w *watcher) list() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.specs) == 0 {
		return "No watches run."
	}
	var ids []int
	for id := range w.specs {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	var b strings.Builder
	for _, id := range ids {
		s := w.specs[id]
		fmt.Fprintf(&b, "watch %d: %s, until %s (%.0f min left)\n", id, s.What, s.Until.Format("15:04"), time.Until(s.Until).Minutes())
	}
	return b.String()
}

// stop ends one watch, or all with id 0.
func (w *watcher) stop(id int) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for i, cancel := range w.cancels {
		if id == 0 || i == id {
			cancel()
			delete(w.cancels, i)
			delete(w.specs, i)
			n++
		}
	}
	return fmt.Sprintf("Stopped %d watches.", n)
}

func (w *watcher) done(id int) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, ok := w.specs[id]
	if cancel := w.cancels[id]; cancel != nil {
		cancel() // ends its Hyprland subscription now, not at the deadline
	}
	delete(w.specs, id)
	delete(w.cancels, id)
	return ok
}

// run checks the spec on each window event and new notification, and on a
// timer, until it holds or the time is up.
func (w *watcher) run(ctx context.Context, id int, s watchSpec) {
	wake := make(chan struct{}, 1)
	poke := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	if inst, err := hypr.Discover(); err == nil {
		go inst.Subscribe(ctx, func(ev hypr.Event) {
			switch ev.Name {
			case "windowtitlev2", "windowtitle", "closewindow", "openwindow", "activewindowv2":
				poke()
			}
		})
	}
	start := time.Now()
	notes := notifyd.Path()
	size := fileSize(notes)
	tick := time.NewTicker(w.every)
	defer tick.Stop()
	var last, lastOCR time.Time
	var ocrText string // the last OCR read: between reads it stands for the window
	seen := -1         // how often the words showed at the last check: a new one counts, not one that was there before
	for {
		select {
		case <-ctx.Done():
			if w.done(id) && ctx.Err() == context.DeadlineExceeded {
				w.tell(fmt.Sprintf("Stopped watching for %s: not seen in %.0f min.", s.What, time.Since(start).Minutes()))
			}
			return
		case <-wake:
			if time.Since(last) < time.Second { // titles change fast while a page loads
				continue
			}
		case <-tick.C:
		}
		last = time.Now()
		var text strings.Builder
		if n := fileSize(notes); n != size && !s.Gone {
			size = n
			if entries, err := notifyd.Read(notes); err == nil {
				for _, m := range notifyd.List(entries, start, "", nil) {
					text.WriteString(m.App + " " + m.Summary + " " + m.Body + "\n")
				}
			}
		}
		win, found := watchWindow(s.Window)
		observed := false // the window or tab was read: only then can words be gone
		if found {
			text.WriteString(win.Title + "\n")
			read, _ := perceive.WindowText(ctx, win)
			if s.Tab != "" { // only that tab counts, not the tab in front
				read, observed, _ = perceive.PageText(ctx, win.PID, s.Tab)
			}
			if s.Tab == "" && strings.TrimSpace(read) == "" && w.ocr != nil {
				if time.Since(lastOCR) > 15*time.Second {
					lastOCR = time.Now()
					ocrText = w.ocr(ctx, win.Address)
				}
				read = ocrText
			}
			text.WriteString(read)
			observed = observed || strings.TrimSpace(read) != ""
		}
		n := count(text.String(), s.Words)
		if n != seen {
			fmt.Fprintf(w.log, "watch %d: window found=%v, words show %d times\n", id, found, n)
		}
		hit := !s.Gone && seen >= 0 && n > seen || s.Gone && observed && n == 0
		seen = n
		if hit {
			if !w.done(id) {
				return // stopped meanwhile
			}
			msg := "Seen: " + s.What
			if s.Gone {
				msg = "Done: " + s.What
			}
			w.tell(msg)
			if s.Then != "" {
				w.tasks <- fmt.Sprintf("You watched for %s, and it happened (%s). Now: %s", s.What, strings.Join(s.Words, " "), s.Then)
			}
			return
		}
	}
}

// tell shows the line in the overlay and as a desktop notification.
func (w *watcher) tell(msg string) {
	fmt.Fprintln(w.log, "watch:", msg)
	if w.say != nil {
		w.say(msg)
	}
	exec.Command("notify-send", "-a", "offstage watch", "Watch", msg).Run()
}

// watchWindow finds the window by address or app class.
func watchWindow(target string) (hypr.Client, bool) {
	d, err := openDesktop()
	if err != nil || target == "" {
		return hypr.Client{}, false
	}
	c, err := findWindow(d, target)
	return c, err == nil
}

// count is how often the rarest of the words shows in text.
func count(text string, words []string) int {
	low := strings.ToLower(text)
	n := -1
	for _, w := range words {
		if c := strings.Count(low, w); n < 0 || c < n {
			n = c
		}
	}
	return max(n, 0)
}

func fileSize(path string) int64 {
	fi, err := os.Stat(path)
	if err != nil {
		return -1
	}
	return fi.Size()
}
