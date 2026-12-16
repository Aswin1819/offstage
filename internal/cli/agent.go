package cli

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/hexadecimil/offstage/internal/agent"
	"github.com/hexadecimil/offstage/internal/mcpserver"
	"github.com/hexadecimil/offstage/internal/proc"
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
	if err := e.parse(fs); err != nil {
		return ExitUsage
	}
	task := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if *scr == "" || task == "" {
		return e.errorf(`usage: offstage agent -screen NAME [-model opus] [-max-turns 20] [-timeout 3m] [-overlay] "task"`)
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
	key := os.Getenv("ANTHROPIC_API_KEY")
	if key == "" {
		return e.errorf("set ANTHROPIC_API_KEY (and ANTHROPIC_BASE_URL for a proxy)")
	}
	base := os.Getenv("ANTHROPIC_BASE_URL")
	if base == "" {
		base = "https://api.anthropic.com"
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
	answer, st, err := agent.Run(ctx, cs, task, agent.Options{Screen: *scr, Window: *window, Model: *model, MaxTurns: *turns,
		BaseURL: base, Key: key, Log: e.Stderr, Ask: ask, Overlay: ov})
	fmt.Fprintf(e.Stderr, "turns=%d screenshots=%d input_tokens=%d output_tokens=%d elapsed=%.1fs\n",
		st.Turns, st.Screenshots, st.InputTokens, st.OutputTokens, st.Elapsed.Seconds())
	if err != nil {
		return e.fail(err)
	}
	fmt.Fprintln(e.Stdout, answer)
	return ExitOK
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
	d, err := openDesktop()
	if err != nil {
		return "", err
	}
	wins, err := d.Windows()
	if err != nil {
		return "", err
	}
	best := -1
	for i, c := range wins {
		if strings.EqualFold(c.Class, w) && (best < 0 || c.FocusHistoryID < wins[best].FocusHistoryID) {
			best = i
		}
	}
	if best < 0 {
		return "", fmt.Errorf("no window of class %q (offstage desktop windows)", w)
	}
	return wins[best].Address, nil
}
