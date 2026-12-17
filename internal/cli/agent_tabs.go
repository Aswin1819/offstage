package cli

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hexadecimil/offstage/internal/desktop"
	"github.com/hexadecimil/offstage/internal/hypr"
	"github.com/hexadecimil/offstage/internal/perceive"
)

// browserTab is one open tab of a browser window.
type browserTab struct {
	title, url string
	selected   bool
}

// maxTabs caps the tabs listed for the model.
const maxTabs = 200

// tabList lists the open tabs of every browser window. Firefox tabs come
// from its session file, which Firefox writes within 15 s of a change;
// other browsers' tabs come from their tab strip over AT-SPI.
func tabList(d desktop.Desktop) (string, error) {
	wins, err := d.Windows()
	if err != nil {
		return "", err
	}
	ff := firefoxWindows(wins)
	var b strings.Builder
	n := 0
	for _, w := range wins {
		if !isBrowser(w.Class) {
			continue
		}
		tabs := stripTabs(w) // live titles; Firefox shows its strip only with accessibility on
		if len(tabs) == 0 {
			tabs = ff[w.Address]
		}
		fmt.Fprintf(&b, "- window %s, %s, workspace %s, shown now: %s\n", w.Address, w.Class, w.Workspace.Name, w.Title)
		if len(tabs) == 0 {
			b.WriteString("  (tabs unknown: only the shown tab is known, from the title)\n")
		}
		for i, t := range tabs {
			if n++; n > maxTabs {
				b.WriteString("  (more tabs left out)\n")
				break
			}
			mark := ""
			if t.selected {
				mark = " (shown)"
			}
			title := []rune(t.title)
			if len(title) > 80 {
				title = append(title[:80], '…')
			}
			fmt.Fprintf(&b, "  tab %d%s: %s", i+1, mark, string(title))
			if u, err := url.Parse(t.url); err == nil && u.Host != "" {
				fmt.Fprintf(&b, " [%s]", u.Host)
			}
			b.WriteByte('\n')
		}
	}
	if b.Len() == 0 {
		return "No browser window is open.", nil
	}
	return b.String(), nil
}

// switchTab shows tab n of a browser window and focuses the window. It
// sends the browser's own tab keys to that window only: ctrl+l first, as a
// page such as Teams takes alt+N for itself, then alt+N in Firefox or
// ctrl+N in other browsers, then ctrl+Page_Down past tab 8. It reports
// whether the window title changed.
func switchTab(d desktop.Desktop, addr string, n int) (bool, error) {
	w, err := findWindow(d, addr)
	if err != nil {
		return false, err
	}
	if !isBrowser(w.Class) {
		return false, fmt.Errorf("%s is not a browser window", w.Class)
	}
	if n < 1 {
		return false, errors.New("tabs start at 1")
	}
	mod := "ctrl"
	if isFirefox(w.Class) {
		mod = "alt"
	}
	keys := []string{fmt.Sprintf("%s+%d", mod, min(n, 8))}
	for range n - 8 {
		keys = append(keys, "ctrl+Page_Down")
	}
	if err := d.Focus(w.Address); err != nil {
		return false, err
	}
	for try := 0; try < 2; try++ { // a page may take the focus back from the address bar: try twice
		time.Sleep(150 * time.Millisecond)
		if err := d.Key(w.Address, []string{"ctrl+l"}); err != nil {
			return false, err
		}
		time.Sleep(150 * time.Millisecond)
		if err := d.Key(w.Address, keys); err != nil {
			return false, err
		}
		for end := time.Now().Add(time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
			if now, err := findWindow(d, w.Address); err == nil && now.Title != w.Title {
				return true, nil
			}
		}
	}
	return false, nil
}

func isFirefox(class string) bool {
	c := strings.ToLower(class)
	return strings.Contains(c, "firefox") || strings.Contains(c, "librewolf") || strings.Contains(c, "zen")
}

// stripTabs reads a window's tabs from its tab strip.
func stripTabs(w hypr.Client) []browserTab {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	titles, sel, err := perceive.WindowTabs(ctx, w)
	if err != nil {
		return nil
	}
	tabs := make([]browserTab, len(titles))
	for i, t := range titles {
		t, _, _ = strings.Cut(t, " - Memory usage - ") // Chrome's hover card text
		tabs[i] = browserTab{title: t, selected: i+1 == sel}
	}
	return tabs
}

// firefoxWindows maps Firefox windows to their tabs from the newest
// session file. A window matches the session window whose shown tab
// starts its title.
func firefoxWindows(wins []hypr.Client) map[string][]browserTab {
	out := map[string][]browserTab{}
	var ff []hypr.Client
	for _, w := range wins {
		if isFirefox(w.Class) {
			ff = append(ff, w)
		}
	}
	if len(ff) == 0 {
		return out
	}
	home, _ := os.UserHomeDir()
	var files []string
	for _, dir := range []string{".mozilla/firefox", ".config/mozilla/firefox"} {
		f, _ := filepath.Glob(filepath.Join(home, dir, "*", "sessionstore-backups", "recovery.jsonlz4"))
		files = append(files, f...)
	}
	newest, at := "", time.Time{}
	for _, f := range files {
		if st, err := os.Stat(f); err == nil && st.ModTime().After(at) {
			newest, at = f, st.ModTime()
		}
	}
	if newest == "" {
		return out
	}
	sess, err := readSession(newest)
	if err != nil {
		return out
	}
	for _, sw := range sess {
		shown := ""
		for _, t := range sw {
			if t.selected {
				shown = strings.TrimSpace(t.title)
			}
		}
		for _, w := range ff {
			if _, done := out[w.Address]; !done && hasShown(w, shown) {
				out[w.Address] = sw
				break
			}
		}
	}
	if len(ff) == 1 && len(sess) == 1 && len(out) == 0 { // the shown tab changed since the last write
		out[ff[0].Address] = sess[0]
	}
	return out
}

// hasShown reports whether a Firefox window shows the tab with this title.
func hasShown(w hypr.Client, title string) bool {
	return title != "" && strings.HasPrefix(uncounted(w.Title), uncounted(title))
}

// uncounted drops a "(3) " count of new items in front of a title.
func uncounted(s string) string {
	if strings.HasPrefix(s, "(") {
		if i := strings.Index(s, ") "); i > 0 && i < 6 {
			return s[i+2:]
		}
	}
	return s
}

// readSession returns the tabs of each open window in a Firefox session
// file.
func readSession(path string) ([][]browserTab, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	raw, err := mozLz4(b)
	if err != nil {
		return nil, err
	}
	var s struct {
		Windows []struct {
			Selected int `json:"selected"`
			Tabs     []struct {
				Index   int `json:"index"`
				Entries []struct {
					URL   string `json:"url"`
					Title string `json:"title"`
				} `json:"entries"`
			} `json:"tabs"`
		} `json:"windows"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, err
	}
	var out [][]browserTab
	for _, w := range s.Windows {
		var tabs []browserTab
		for i, t := range w.Tabs {
			bt := browserTab{selected: i+1 == w.Selected}
			if t.Index >= 1 && t.Index <= len(t.Entries) {
				e := t.Entries[t.Index-1]
				bt.title, bt.url = e.Title, e.URL
				if bt.title == "" {
					bt.title = e.URL
				}
			}
			tabs = append(tabs, bt)
		}
		out = append(out, tabs)
	}
	return out, nil
}

// mozLz4 decodes Firefox's mozLz40 format: a magic, the decoded size and
// one LZ4 block.
func mozLz4(b []byte) ([]byte, error) {
	bad := errors.New("not a mozLz40 file")
	if len(b) < 12 || string(b[:8]) != "mozLz40\x00" {
		return nil, bad
	}
	size := binary.LittleEndian.Uint32(b[8:12])
	if size > 256<<20 {
		return nil, bad
	}
	src, out := b[12:], make([]byte, 0, size)
	length := func(i int, n int) (int, int, bool) { // extends a 15 nibble
		if n != 15 {
			return i, n, true
		}
		for i < len(src) {
			x := int(src[i])
			i++
			n += x
			if x != 255 {
				return i, n, true
			}
		}
		return i, n, false
	}
	for i := 0; i < len(src); {
		tok := src[i]
		var lit, m int
		var ok bool
		i, lit, ok = length(i+1, int(tok>>4))
		if !ok || i+lit > len(src) {
			return nil, bad
		}
		out = append(out, src[i:i+lit]...)
		if i += lit; i >= len(src) {
			break
		}
		if i+2 > len(src) {
			return nil, bad
		}
		off := int(src[i]) | int(src[i+1])<<8
		i += 2
		if i, m, ok = length(i, int(tok&15)); !ok || off == 0 || off > len(out) {
			return nil, bad
		}
		for range m + 4 {
			out = append(out, out[len(out)-off])
		}
	}
	return out, nil
}
