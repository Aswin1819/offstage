package cli

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/hexadecimil/offstage/internal/agent"
	"github.com/hexadecimil/offstage/internal/config"
	"github.com/hexadecimil/offstage/internal/desktop"
	"github.com/hexadecimil/offstage/internal/guard"
	"github.com/hexadecimil/offstage/internal/hypr"
	"github.com/hexadecimil/offstage/internal/mcpserver"
	"github.com/hexadecimil/offstage/internal/perceive"
	"github.com/hexadecimil/offstage/internal/proc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// runAgent gives a task to a Claude model that works on one screen through
// the offstage tools. ANTHROPIC_API_KEY and ANTHROPIC_BASE_URL configure the
// Messages API.
func runAgent(e *Env) int {
	fs := e.flags("agent")
	scr := fs.String("screen", "", "agent screen name, or desktop for the human's windows")
	model := fs.String("model", "opus", "haiku, sonnet, opus or a model id")
	turns := fs.Int("max-turns", 20, "most model calls")
	timeout := fs.Duration("timeout", 3*time.Minute, "most time for the whole task")
	window := fs.String("window", "", "with -screen desktop: the one window to work on, by address or app class")
	showOverlay := fs.Bool("overlay", false, "show the agent's cursor, words and approval card on the human's screen (needs offstage-overlay and -screen desktop)")
	serve := fs.Bool("serve", false, "stay running and take the tasks that the human speaks or types into the overlay; each works on the window that had focus (implies -screen desktop -overlay)")
	queue := fs.Bool("queue", false, "give the task to the agent that runs with -serve, as timed jobs do; with a locked screen it waits")
	cards := fs.Bool("confirm", false, "with -serve: wait for the human's yes on a card before sends, deletes and new timed jobs (default: full auto, no cards)")
	memPath := fs.String("context", "", "file that keeps earlier tasks for follow-ups; the model prunes it (default with -serve: "+agent.DefaultMemoryPath()+")")
	if err := e.parse(fs); err != nil {
		return ExitUsage
	}
	task := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if *queue {
		return queueTask(e, task)
	}
	if *serve && *memPath == "" {
		*memPath = agent.DefaultMemoryPath()
	}
	if *serve && task == "" && (*scr == "" || *scr == "desktop") && *window == "" {
		return serveAgent(e, *model, *turns, *timeout, *memPath, !*cards)
	}
	if *scr == "" || task == "" {
		return e.errorf(`usage: offstage agent -screen NAME [-model opus] [-max-turns 20] [-timeout 3m] [-overlay] [-context FILE] "task"
       offstage agent -serve [-model opus] [-context FILE]`)
	}
	if *showOverlay && (*scr != "desktop" || *window == "") {
		// a read of the whole output would also read the overlay's own words
		return e.errorf("the overlay draws on the human's screen: use it with -screen desktop -window")
	}
	if *window != "" {
		addr, err := desktopWindow(*window)
		if err != nil {
			return e.fail(err)
		}
		*window = addr
	}
	base, key, err := apiConfig()
	if err != nil {
		return e.fail(err)
	}
	var mem *agent.Memory
	if *memPath != "" {
		if mem, err = agent.LoadMemory(*memPath); err != nil {
			return e.fail(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	cs, err := mcpserver.Connect(ctx)
	if err != nil {
		return e.fail(err)
	}
	defer cs.Close()
	in := bufio.NewReader(e.Stdin)
	ask := func(q string) bool {
		if fi, err := os.Stdin.Stat(); err != nil || fi.Mode()&os.ModeCharDevice == 0 {
			return false // no terminal to ask: deny
		}
		fmt.Fprintf(e.Stderr, "Allow this action?\n%s\n[y/N] ", q)
		line, _ := in.ReadString('\n')
		return strings.EqualFold(strings.TrimSpace(line), "y") || strings.EqualFold(strings.TrimSpace(line), "yes")
	}
	var ov *agent.Overlay
	if *showOverlay {
		if ov, err = startOverlay(); err != nil {
			return e.fail(err)
		}
		defer ov.Close()
		ask = ov.Ask
		go func() {
			select {
			case <-ov.Stopped:
				fmt.Fprintln(e.Stderr, "stopped from the overlay")
				cancel()
			case <-ctx.Done():
			}
		}()
	}
	o := agent.Options{Screen: *scr, Window: *window, Model: *model, MaxTurns: *turns,
		BaseURL: base, Key: key, Log: e.Stderr, Ask: ask, Overlay: ov, Memory: mem}
	if *scr == "desktop" {
		desktopContext(&o)
	}
	answer, st, err := agent.Run(ctx, cs, task, o)
	fmt.Fprintf(e.Stderr, "turns=%d screenshots=%d input_tokens=%d output_tokens=%d elapsed=%.1fs\n",
		st.Turns, st.Screenshots, st.InputTokens, st.OutputTokens, st.Elapsed.Seconds())
	logUsage(e, st)
	if err != nil {
		return e.fail(err)
	}
	fmt.Fprintln(e.Stdout, answer)
	return ExitOK
}

// apiConfig reads the Messages API settings from the environment.
func apiConfig() (base, key string, _ error) {
	key = os.Getenv("ANTHROPIC_API_KEY")
	if key == "" {
		return "", "", fmt.Errorf("set ANTHROPIC_API_KEY (and ANTHROPIC_BASE_URL for a proxy)")
	}
	base = os.Getenv("ANTHROPIC_BASE_URL")
	if base == "" {
		base = "https://api.anthropic.com"
	}
	return base, key, nil
}

// serveAgent runs the tasks that the human gives through the overlay, one
// at a time, until it is killed. Each task works on the window that had
// focus when the human gave it, and sees the memory of earlier tasks.
func serveAgent(e *Env, model string, turns int, timeout time.Duration, memPath string, auto bool) int {
	base, key, err := apiConfig()
	if err != nil {
		return e.fail(err)
	}
	cs, err := mcpserver.Connect(context.Background())
	if err != nil {
		return e.fail(err)
	}
	defer cs.Close()
	if off, err := perceive.EnableA11y(context.Background()); err != nil {
		fmt.Fprintln(e.Stderr, "accessibility switch:", err)
	} else if off {
		fmt.Fprintln(e.Stderr, "turned on desktop accessibility: restart Firefox and Chrome once so that the agent reads their pages")
	}
	queued := listenQueue(e)
	var cur atomic.Pointer[agent.Overlay] // the overlay of now, for the watches
	watched := make(chan string, 8)
	w := newWatcher(watched, func(s string) {
		if ov := cur.Load(); ov != nil {
			ov.Say(s)
		}
	}, func(ctx context.Context, addr string) string {
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "snapshot", Arguments: map[string]any{"screen": "desktop", "window": addr, "source": "ocr"}})
		if err != nil || res.IsError {
			return ""
		}
		var b strings.Builder
		for _, c := range res.Content {
			if t, ok := c.(*mcp.TextContent); ok {
				b.WriteString(t.Text)
			}
		}
		return cur.Load().Unseen(b.String()) // not the bubble's own words
	})
	w.log = e.Stderr
	inboxExtra := func() string { return openAlerts() + "\n" + w.list() }
	for {
		ov, err := startOverlay()
		if err != nil {
			return e.fail(err)
		}
		cur.Store(ov)
		ov.Listen()
		fmt.Fprintln(e.Stderr, "waiting for tasks from the overlay")
	tasks:
		for {
			select {
			case task := <-ov.Tasks:
				serveTask(e, cs, ov, task, agent.Options{Screen: "desktop", Model: model, MaxTurns: turns,
					BaseURL: base, Key: key, Log: e.Stderr, Ask: ov.Countdown, Overlay: ov, More: moreSpeech(e, ov), Watch: w.call, Auto: auto, Inbox: inboxExtra}, timeout, memPath)
			case task := <-watched:
				serveTask(e, cs, ov, task, agent.Options{Screen: "desktop", Model: model, MaxTurns: turns,
					BaseURL: base, Key: key, Log: e.Stderr, Ask: ov.Countdown, Overlay: ov, More: moreSpeech(e, ov), Watch: w.call, Auto: auto, Inbox: inboxExtra}, timeout, memPath)
			case task := <-queued: // a job, such as a brief, reads more than one page: give it twice the budget
				serveTask(e, cs, ov, task, agent.Options{Screen: "desktop", Model: model, MaxTurns: 2 * turns,
					BaseURL: base, Key: key, Log: e.Stderr, Ask: ov.Countdown, Overlay: ov, More: moreSpeech(e, ov), Watch: w.call, Auto: auto, Inbox: inboxExtra}, 2*timeout, memPath)
			case <-ov.Done:
				break tasks
			}
		}
		ov.Close()
		fmt.Fprintln(e.Stderr, "the overlay went away: starting it again")
		time.Sleep(time.Second)
	}
}

// queueSock is the socket where the serving agent takes tasks from timed
// jobs.
func queueSock() string { return filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "offstage-agent.sock") }

// listenQueue returns the tasks that are sent to queueSock. A task waits
// while the screen is locked.
func listenQueue(e *Env) <-chan string {
	tasks := make(chan string, 8)
	os.Remove(queueSock())
	l, err := net.Listen("unix", queueSock())
	if err != nil {
		fmt.Fprintln(e.Stderr, "task queue:", err)
		return tasks
	}
	pending := make(chan string, 32)
	go func() { // one at a time, in the order they came
		for task := range pending {
			for sessionLocked() {
				time.Sleep(30 * time.Second)
			}
			tasks <- task
		}
	}()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			b, _ := io.ReadAll(io.LimitReader(c, 64<<10))
			c.Close()
			if task := strings.TrimSpace(string(b)); task != "" {
				pending <- task
			}
		}
	}()
	return tasks
}

// queueTask sends a task to the serving agent.
func queueTask(e *Env, task string) int {
	if strings.TrimSpace(task) == "" {
		return e.errorf(`usage: offstage agent -queue "task"`)
	}
	c, err := net.Dial("unix", queueSock())
	if err != nil {
		return e.errorf("no agent runs with -serve: %v", err)
	}
	defer c.Close()
	if _, err := io.WriteString(c, task); err != nil {
		return e.fail(err)
	}
	return ExitOK
}

// moreSpeech takes the sentences that the human said during a task, so
// that they join it instead of waiting for it to end.
func moreSpeech(e *Env, ov *agent.Overlay) func() []string {
	return func() []string {
		var said []string
		for {
			select {
			case s := <-ov.Tasks:
				fmt.Fprintf(e.Stderr, "heard: %s\n", s)
				said = append(said, s)
			default:
				return said
			}
		}
	}
}

func serveTask(e *Env, cs agent.Session, ov *agent.Overlay, task string, o agent.Options, timeout time.Duration, memPath string) {
	fmt.Fprintf(e.Stderr, "task: %s\n", task)
	fail := func(err error) {
		fmt.Fprintln(e.Stderr, "error:", err)
		ov.Say("Failed: " + err.Error())
	}
	select {
	case <-ov.Stopped: // a Stop from before this task
	default:
	}
	if sessionLocked() {
		fail(fmt.Errorf("the screen is locked"))
		return
	}
	o.Title = "none: no window is open"
	if win, err := focusedWindow(""); err == nil { // an empty workspace still takes tasks, such as opening an app
		o.Window, o.Title = win.Address, win.Class+": "+win.Title
	}
	desktopContext(&o)
	var err error
	if o.Memory, err = agent.LoadMemory(memPath); err != nil { // the human may have edited it
		fail(err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	go func() {
		select {
		case <-ov.Stopped:
			cancel()
		case <-ctx.Done():
		}
	}()
	ov.Busy(true)
	defer ov.Busy(false)
	if agent.IsResume(task) { // before this task joins the journal
		task = agent.ResumeTask(agent.DefaultJournalDir(), task)
	}
	var trace bytes.Buffer // for the journal
	o.Log = io.MultiWriter(o.Log, &trace)
	o.Journal = agent.DefaultJournalDir()
	start := time.Now()
	answer, st, err := agent.Run(ctx, cs, task, o)
	result := "done"
	switch {
	case ctx.Err() == context.Canceled:
		result = "stopped by the human"
	case err != nil:
		result = "failed: " + err.Error()
	}
	if jerr := agent.WriteJournal(o.Journal, agent.Entry{When: start, Task: task, Trace: trace.String(), Answer: answer,
		Result: result, Turns: st.Turns, Took: st.Elapsed}); jerr != nil {
		fmt.Fprintln(e.Stderr, "journal:", jerr)
	}
	fmt.Fprintf(e.Stderr, "turns=%d screenshots=%d input_tokens=%d output_tokens=%d elapsed=%.1fs\n",
		st.Turns, st.Screenshots, st.InputTokens, st.OutputTokens, st.Elapsed.Seconds())
	logUsage(e, st)
	switch {
	case ctx.Err() == context.Canceled:
		ov.Say("Stopped.")
	case err != nil:
		fail(err)
	default:
		fmt.Fprintln(e.Stderr, "answer:", answer)
	}
}

// t3Hosts are the machines with T3 Code: this one when it has T3 Code,
// and the name=ssh-target pairs of OFFSTAGE_T3_HOSTS, such as
// "archmachine=mrwick@archmachine".
func t3Hosts() map[string]string {
	hosts := map[string]string{}
	if home, _ := os.UserHomeDir(); home != "" {
		if _, err := os.Stat(filepath.Join(home, ".t3", "runtime")); err == nil {
			name, _ := os.Hostname()
			hosts[strings.ToLower(name)] = ""
		}
	}
	for _, pair := range strings.Split(os.Getenv("OFFSTAGE_T3_HOSTS"), ",") {
		if name, target, ok := strings.Cut(strings.TrimSpace(pair), "="); ok && name != "" && target != "" {
			hosts[strings.ToLower(name)] = target
		}
	}
	return hosts
}

// desktopContext gives the agent the human's desktop notes, such as
// shortcuts, and the open windows with their workspaces.
func desktopContext(o *agent.Options) {
	dir, _ := os.UserConfigDir()
	if b, err := os.ReadFile(filepath.Join(dir, "offstage", "desktop.md")); err == nil { // read each task: the human may edit it
		o.Notes = string(b)
	}
	o.Learned = filepath.Join(dir, "offstage", "learned.md")
	refreshInventory()
	o.SystemFiles = []string{inventoryPath()}
	if home, err := os.UserHomeDir(); err == nil { // the human's own notes on this machine, when they keep some
		if notes := filepath.Join(home, ".agents", "docs", "system.md"); fileExists(notes) {
			o.SystemFiles = append([]string{notes}, o.SystemFiles...)
		}
	}
	o.Howtos = filepath.Join(dir, "offstage", "howto")
	o.T3Hosts = t3Hosts()
	d, err := openDesktop()
	if err != nil {
		return
	}
	o.Windows, _, _ = windowList(d)
	o.Hotkey = func(keys []string) (string, string, error) {
		var combos []string
		for _, k := range keys {
			if !strings.HasPrefix(k, "type ") {
				combos = append(combos, k)
			}
		}
		if err := allowed(o, combos); err != nil {
			return "", "", err
		}
		before, focus, _ := windowList(d)
		if err := d.Hotkey(keys); err != nil {
			return "", "", err
		}
		// a launched app needs a moment for its window: wait for a change
		list, now, err := windowList(d)
		for end := time.Now().Add(5 * time.Second); err == nil && list == before && now.Address == focus.Address && time.Now().Before(end); {
			time.Sleep(100 * time.Millisecond)
			list, now, err = windowList(d)
		}
		settle(d)
		list, focus, err = windowList(d)
		if err != nil {
			return "", "", err
		}
		return focus.Address, fmt.Sprintf("Pressed. Focused window: %s: %s (workspace %s)\nOpen windows:\n%s%s", focus.Class, focus.Title, focus.Workspace.Name, list, menus(d)), nil
	}
	o.Manage = func(action, target string, ws int) (string, string, error) {
		if action == "close" {
			if err := allowed(o, []string{"Alt+F4"}); err != nil { // closing is what Alt+F4 does
				return "", "", err
			}
		}
		return manage(d, action, target, ws)
	}
	o.Clipboard = clipboard
	o.Text = func(addr string) (string, error) {
		wins, err := d.Windows()
		if err != nil {
			return "", err
		}
		for _, w := range wins {
			if w.Address == addr || w.Class == addr {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				return perceive.WindowText(ctx, w)
			}
		}
		return "", fmt.Errorf("window %s is gone", addr)
	}
	o.Origin = func(addr string) [2]int {
		w, err := findWindow(d, addr)
		if err != nil {
			return [2]int{}
		}
		return w.At
	}
	o.OnTask = func(addr string) (bool, string) {
		f, err := focusedWindow("")
		if err != nil || f.Address == addr {
			return true, ""
		}
		task, err := findWindow(d, addr)
		// a dialog of the task's app, or a task window that is gone, does not pause it
		return err != nil || f.PID == task.PID || f.Class == task.Class, f.Class + ": " + f.Title
	}
	o.Tabs = func() (string, error) { return tabList(d) }
	o.SwitchTab = func(addr string, n int) (bool, error) { return switchTab(d, addr, n) }
	o.Shell = true
	o.Browser = func(addr string) bool {
		wins, _ := d.Windows()
		for _, w := range wins {
			if w.Address == addr {
				return isBrowser(w.Class)
			}
		}
		return false
	}
}

// isBrowser reports whether a window class is a web browser.
func isBrowser(class string) bool {
	c := strings.ToLower(class)
	for _, b := range []string{"firefox", "chrome", "chromium", "brave", "edge", "vivaldi", "librewolf", "zen"} {
		if strings.Contains(c, b) {
			return true
		}
	}
	return false
}

// allowed checks key combinations against the [guard] of the configuration,
// as the MCP tools do. A blocked action asks the human; no answer denies.
func allowed(o *agent.Options, combos []string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	err = guard.New(cfg.Guard).Check(guard.Action{Desktop: true, Keys: combos}, "")
	if err == nil || (o.Ask != nil && o.Ask(err.Error())) {
		return nil
	}
	return fmt.Errorf("the human denied this action, do not retry it: %v", err)
}

// settle waits until no window moves: a new window slides and resizes the
// others, and the text view would get old coordinates.
func settle(d desktop.Desktop) {
	geom := func() string {
		wins, _ := d.Windows()
		return fmt.Sprint(wins)
	}
	for last, end := geom(), time.Now().Add(2*time.Second); time.Now().Before(end); {
		time.Sleep(150 * time.Millisecond)
		now := geom()
		if now == last {
			break
		}
		last = now
	}
}

// menus names the surfaces on Hyprland's overlay layer, such as an app
// launcher: the screen view shows only windows.
func menus(d desktop.Desktop) string {
	var mons map[string]struct {
		Levels map[string][]struct {
			Namespace string `json:"namespace"`
		} `json:"levels"`
	}
	if d.H.RequestJSON("layers", &mons) != nil {
		return ""
	}
	var names []string
	for _, m := range mons {
		for _, l := range m.Levels["3"] { // 3 is the overlay layer
			if l.Namespace != "offstage-overlay" {
				names = append(names, l.Namespace)
			}
		}
	}
	if len(names) == 0 {
		return ""
	}
	return "Open on top (type into it with hotkey): " + strings.Join(names, ", ") + "\n"
}

// windowList lists the desktop windows, one per line, with their workspace,
// and returns the focused one.
func windowList(d desktop.Desktop) (string, hypr.Client, error) {
	wins, err := d.Windows()
	if err != nil {
		return "", hypr.Client{}, err
	}
	var b strings.Builder
	var focus hypr.Client
	for _, w := range wins {
		fmt.Fprintf(&b, "- %s: %s (workspace %s)\n", w.Class, w.Title, w.Workspace.Name)
		if w.FocusHistoryID == 0 {
			focus = w
		}
	}
	return b.String(), focus, nil
}

// sessionLocked reports whether a screen locker runs. The agent must not
// work behind the lock screen.
func sessionLocked() bool {
	comms, _ := filepath.Glob("/proc/[0-9]*/comm")
	for _, c := range comms {
		b, _ := os.ReadFile(c)
		switch strings.TrimSpace(string(b)) {
		case "hyprlock", "swaylock", "gtklock", "waylock":
			return true
		}
	}
	return false
}

// startOverlay connects to offstage-overlay, and starts it from PATH when it
// does not run yet.
func startOverlay() (*agent.Overlay, error) {
	path := agent.OverlaySocket()
	if ov, err := agent.DialOverlay(path); err == nil {
		return ov, nil
	}
	bin, err := exec.LookPath("offstage-overlay")
	if err != nil {
		return nil, fmt.Errorf("offstage-overlay is not in PATH: build it with cargo install --path contrib/overlay")
	}
	cmd := exec.Command(bin)
	proc.Detach(cmd) // outlives the agent, so the answer stays on screen
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	go cmd.Wait()
	deadline := time.Now().Add(5 * time.Second)
	for {
		ov, err := agent.DialOverlay(path)
		if err == nil || time.Now().After(deadline) {
			return ov, err
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// desktopWindow returns the address of w: an address, or the app class of
// the most recently focused window of that class.
func desktopWindow(w string) (string, error) {
	if strings.HasPrefix(w, "0x") {
		return w, nil
	}
	c, err := focusedWindow(w)
	return c.Address, err
}

// focusedWindow returns the most recently focused window of the app class,
// or of any class when class is empty.
func focusedWindow(class string) (hypr.Client, error) {
	d, err := openDesktop()
	if err != nil {
		return hypr.Client{}, err
	}
	wins, err := d.Windows()
	if err != nil {
		return hypr.Client{}, err
	}
	best := -1
	for i, c := range wins {
		if (class == "" || strings.EqualFold(c.Class, class)) && (best < 0 || c.FocusHistoryID < wins[best].FocusHistoryID) {
			best = i
		}
	}
	if best < 0 {
		return hypr.Client{}, fmt.Errorf("no window of class %q (offstage desktop windows)", class)
	}
	return wins[best], nil
}

// logUsage adds the run to the day's usage file and logs the day's total.
func logUsage(e *Env, st agent.Stats) {
	u, err := agent.AddUsage(agent.DefaultUsagePath(), st, time.Now())
	if err != nil {
		fmt.Fprintln(e.Stderr, "usage:", err)
		return
	}
	fmt.Fprintf(e.Stderr, "today: tasks=%d input_tokens=%d output_tokens=%d\n", u.Tasks, u.Input, u.Output)
}
