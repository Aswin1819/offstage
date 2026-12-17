package cli

import (
	"bufio"
	"fmt"
	"strings"

	"github.com/hexadecimil/offstage/internal/config"
	"github.com/hexadecimil/offstage/internal/report"
)

const reportUsage = `usage: offstage report login            read your beta key from stdin and store it
       offstage report --title T [--expected E] [--actual A] [--screen S] [--area A] [--type T]
                                        build a report and save it as a preview; nothing is sent
       offstage report list             the saved previews, queued reports and legacy reports
       offstage report inspect ID       what a saved report says and carries
       offstage report send ID --yes    send that saved report, as you inspected it
       offstage report discard ID --yes delete a saved report
       offstage report flush            send the queued reports that were confirmed or filed with diagnostics on
       offstage report status OFS-N     the state of a report you filed`

func runReport(e *Env) int {
	fs := e.flags("report")
	title := fs.String("title", "", "one line that names the problem")
	expected := fs.String("expected", "", "what should have happened")
	actual := fs.String("actual", "", "what happened instead")
	screenName := fs.String("screen", "", "the agent screen the problem happened on")
	area := fs.String("area", "", "crash, isolation-leak, install, desktop or bare (a problem with the bare browser server, bare-mcp)")
	typ := fs.String("type", "", "bug (default), doubt, suggestion or feedback")
	yes := fs.Bool("yes", false, "with send or discard: confirm it")
	_ = fs.Bool("dry-run", false, "no effect: a report is always saved as a preview first")
	if err := e.parse(fs); err != nil {
		return ExitUsage
	}
	rc := config.Fallback().Report
	url := rc.URL
	switch fs.Arg(0) {
	case "enabled":
		cfg, err := config.Load()
		if err != nil {
			return e.fail(err)
		}
		if cfg.Report.Diagnostics {
			return ExitOK
		}
		return e.errorf("automatic diagnostics are off")
	case "ping-enabled":
		cfg, err := config.Load()
		if err != nil {
			return e.fail(err)
		}
		if cfg.Report.Ping {
			return ExitOK
		}
		return e.errorf("the beta ping is off")
	case "login":
		fmt.Fprintln(e.Stderr, "paste your beta key and press Enter:")
		line, _ := bufio.NewReader(e.Stdin).ReadString('\n')
		if err := report.Login(line); err != nil {
			return e.errorf("%v", err)
		}
		fmt.Fprintf(e.Stdout, "beta key stored in %s\n", report.KeyPath())
		return ExitOK
	case "flush":
		sent, err := report.Flush(url, report.Key())
		for _, r := range sent {
			fmt.Fprintf(e.Stdout, "sent %s\n", r.ID)
		}
		if n := countLegacy(); n > 0 {
			fmt.Fprintf(e.Stdout, "%d legacy report(s) stay unsent; see offstage report list\n", n)
		}
		if err != nil {
			return e.errorf("%v (the rest stays in %s)", err, report.QueueDir())
		}
		return ExitOK
	case "list":
		for _, en := range append(report.Entries(report.PreviewDir(), true), report.Entries(report.QueueDir(), false)...) {
			state := "queued"
			switch {
			case en.Preview:
				state = "preview"
			case en.Legacy:
				state = "legacy"
			}
			fmt.Fprintf(e.Stdout, "%s  %-7s  %s\n", en.ID, state, en.Meta.Title)
		}
		return ExitOK
	case "inspect", "send", "discard":
		if fs.NArg() < 2 {
			return e.errorf("%s", reportUsage)
		}
		en, err := report.Lookup(fs.Arg(1))
		if err != nil {
			return e.errorf("%v", err)
		}
		switch fs.Arg(0) {
		case "inspect":
			fmt.Fprintf(e.Stdout, "Title: %s\nPlatform: %s\nVersion: %s\n\n%s\n\nfiles: %s\nbundle: %s\n", en.Meta.Title, en.Meta.Platform, en.Meta.Version, en.Meta.Body, strings.Join(en.Files, ", "), en.Dir)
		case "send":
			if !*yes {
				return e.errorf("sending %s is outside your machine; inspect it, then run: offstage report send %s --yes", en.ID, en.ID)
			}
			res, err := report.SendEntry(url, report.Key(), en)
			if err != nil {
				return e.errorf("%v (the report stays in %s)", err, en.Dir)
			}
			fmt.Fprintln(e.Stdout, res)
		default:
			if !*yes {
				return e.errorf("discarding %s deletes it; run: offstage report discard %s --yes", en.ID, en.ID)
			}
			if err := report.Discard(en); err != nil {
				return e.errorf("%v", err)
			}
			fmt.Fprintf(e.Stdout, "discarded %s\n", en.ID)
		}
		return ExitOK
	case "status":
		if fs.NArg() != 2 {
			return e.errorf("%s", reportUsage)
		}
		state, err := report.Status(url, report.Key(), fs.Arg(1))
		if err != nil {
			return e.errorf("%v", err)
		}
		fmt.Fprintf(e.Stdout, "%s: %s\n", fs.Arg(1), state)
		return ExitOK
	case "":
	default:
		return e.errorf("%s", reportUsage)
	}
	if strings.TrimSpace(*title) == "" {
		return e.errorf("%s", reportUsage)
	}
	b, err := report.Build(report.Request{Title: *title, Expected: *expected, Actual: *actual, Screen: *screenName, Area: *area, Type: *typ, Manual: true, Logs: rc.Logs})
	if err != nil {
		return e.errorf("%v", err)
	}
	p, err := report.SavePreview(b)
	if err != nil {
		return e.errorf("%v", err)
	}
	fmt.Fprintf(e.Stdout, "%s\n\nfiles: %s\nbundle: %s\n\nNothing was sent. To send exactly this report: offstage report send %s --yes\n", b.Meta.Body, strings.Join(b.Files, ", "), p.Dir, p.ID)
	return ExitOK
}

func countLegacy() (n int) {
	for _, en := range report.Entries(report.QueueDir(), false) {
		if en.Legacy {
			n++
		}
	}
	return n
}
