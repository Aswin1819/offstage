package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/hexadecimil/offstage/internal/agent"
	"github.com/hexadecimil/offstage/internal/perceive"
)

// alertState is what the alerts command keeps between runs.
type alertState struct {
	Hash    string               `json:"hash"`    // of the page text of the last model call
	Alerts  []agent.Alert        `json:"alerts"`  // its answer
	Pinged  map[string]time.Time `json:"pinged"`  // alert name and since, when it was sent
	Missing time.Time            `json:"missing"` // when the human last heard that the tab is gone
}

// runAlerts reads an alerts channel in a browser tab, also in the
// background, and tells the human about each alert that stays broken
// longer than -after. A timer runs it every few minutes.
func runAlerts(e *Env) int {
	fs := e.flags("alerts")
	page := fs.String("page", "8vox-alerts", "words of the title of the tab with the channel")
	after := fs.Duration("after", 30*time.Minute, "tell the human when an alert is broken this long")
	model := fs.String("model", "haiku", "haiku, sonnet, opus or a model id")
	if err := e.parse(fs); err != nil {
		return ExitUsage
	}
	base, key, err := apiConfig()
	if err != nil {
		return e.fail(err)
	}
	path := filepath.Join(filepath.Dir(agent.DefaultMemoryPath()), "alerts.json")
	var st alertState
	if b, err := os.ReadFile(path); err == nil {
		json.Unmarshal(b, &st)
	}
	if st.Pinged == nil {
		st.Pinged = map[string]time.Time{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	now := time.Now()
	text, found := alertPage(ctx, *page)
	if !found {
		if now.Sub(st.Missing) > 24*time.Hour {
			st.Missing = now
			tell(e, "alert", fmt.Sprintf("The %s tab is not open or not loaded in Firefox, so alerts are not watched. Open it once and pin it.", *page))
		}
		return saveAlerts(e, path, st)
	}
	sum := sha256.Sum256([]byte(text))
	if h := hex.EncodeToString(sum[:]); h != st.Hash {
		alerts, err := agent.Triage(ctx, agent.Options{Model: *model, BaseURL: base, Key: key}, text, now)
		if err != nil {
			return e.fail(err)
		}
		st.Hash, st.Alerts = h, alerts
	}
	for _, a := range st.Alerts {
		id := a.Name + " " + a.Since.Format(time.RFC3339)
		if _, sent := st.Pinged[id]; sent || a.Since.IsZero() || now.Sub(a.Since) < *after {
			continue
		}
		st.Pinged[id] = now
		tell(e, "alert", fmt.Sprintf("%s: %s broken since %s (%d min). Fix: %s",
			*page, a.Name, a.Since.Format("15:04"), int(now.Sub(a.Since).Minutes()), a.Fix))
	}
	for id, t := range st.Pinged {
		if now.Sub(t) > 7*24*time.Hour {
			delete(st.Pinged, id)
		}
	}
	return saveAlerts(e, path, st)
}

// alertPage finds the tab in each Firefox window.
func alertPage(ctx context.Context, page string) (string, bool) {
	d, err := openDesktop()
	if err != nil {
		return "", false
	}
	wins, err := d.Windows()
	if err != nil {
		return "", false
	}
	for _, w := range wins {
		if isFirefox(w.Class) {
			if text, ok, err := perceive.PageText(ctx, w.PID, page); err == nil && ok {
				return text, true
			}
		}
	}
	return "", false
}

// tell shows the message on the screen and sends it to the phone.
func tell(e *Env, kind, msg string) {
	fmt.Fprintln(e.Stdout, msg)
	exec.Command("notify-send", "-u", "critical", "-a", "offstage alerts", "Alert", msg).Run()
	if err := exec.Command("tg-notify", kind, msg).Run(); err != nil {
		fmt.Fprintln(e.Stderr, "tg-notify:", err)
	}
}

func saveAlerts(e *Env, path string, st alertState) int {
	b, _ := json.MarshalIndent(st, "", "  ")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return e.fail(err)
	}
	return ExitOK
}

// openAlerts lists the alerts that the last check found, for the inbox.
func openAlerts() string {
	var st alertState
	b, err := os.ReadFile(filepath.Join(filepath.Dir(agent.DefaultMemoryPath()), "alerts.json"))
	if err != nil || json.Unmarshal(b, &st) != nil {
		return "Alerts: no check has run on this machine."
	}
	if len(st.Alerts) == 0 {
		return "Alerts: none open."
	}
	var out strings.Builder
	out.WriteString("Open alerts:\n")
	for _, a := range st.Alerts {
		fmt.Fprintf(&out, "%s, failing since %s. Fix: %s\n", a.Name, a.Since.Local().Format("Jan 2 15:04"), a.Fix)
	}
	return out.String()
}
