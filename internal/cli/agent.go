package cli

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/hexadecimil/offstage/internal/agent"
	"github.com/hexadecimil/offstage/internal/mcpserver"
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
	if err := e.parse(fs); err != nil {
		return ExitUsage
	}
	task := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if *scr == "" || task == "" {
		return e.errorf(`usage: offstage agent -screen NAME [-model opus] [-max-turns 20] [-timeout 3m] "task"`)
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
	answer, st, err := agent.Run(ctx, cs, task, agent.Options{Screen: *scr, Model: *model, MaxTurns: *turns,
		BaseURL: base, Key: key, Log: e.Stderr, Ask: ask})
	fmt.Fprintf(e.Stderr, "turns=%d screenshots=%d input_tokens=%d output_tokens=%d elapsed=%.1fs\n",
		st.Turns, st.Screenshots, st.InputTokens, st.OutputTokens, st.Elapsed.Seconds())
	if err != nil {
		return e.fail(err)
	}
	fmt.Fprintln(e.Stdout, answer)
	return ExitOK
}
