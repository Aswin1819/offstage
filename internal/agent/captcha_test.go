package agent

import (
	"context"
	"io"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// A human check pauses the agent until the screen no longer shows it, and
// the agent never acts on it.
func TestCaptchaHandoff(t *testing.T) {
	srv := mcp.NewServer(&mcp.Implementation{Name: "fake"}, nil)
	looks := 0
	mcp.AddTool(srv, &mcp.Tool{Name: "snapshot"}, func(_ context.Context, _ *mcp.CallToolRequest, in toolIn) (*mcp.CallToolResult, any, error) {
		looks++
		text := `[a1] checkbox "I'm not a robot"`
		if looks > 2 {
			text = `[a1] heading "Inbox"`
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil, nil
	})
	ct, st := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(context.Background(), st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "c"}, nil).Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	path := filepath.Join(t.TempDir(), "ov.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	said := make(chan string, 1)
	go func() {
		c, _ := ln.Accept()
		b, _ := io.ReadAll(c)
		said <- string(b)
	}()
	ov, err := DialOverlay(path)
	if err != nil {
		t.Fatal(err)
	}
	oldBin, oldPoll := sayBin, captchaPoll
	sayBin, captchaPoll = "true", 10*time.Millisecond
	t.Cleanup(func() { sayBin, captchaPoll = oldBin, oldPoll })
	o := Options{Screen: "desktop", Window: "0x1", Log: io.Discard, Overlay: ov}

	view := []block{{"type": "text", "text": `[a1] heading "Inbox"`}}
	if got := captchaHandoff(context.Background(), cs, o, "click", view); got[0]["text"] != view[0]["text"] {
		t.Fatalf("no check, got %v", got)
	}
	tabs := []block{{"type": "text", "text": "tab 1: reCAPTCHA demo [google.com]"}}
	if got := captchaHandoff(context.Background(), cs, o, "tabs", tabs); len(got) != 1 || looks != 0 {
		t.Fatalf("tab title paused the agent: %v", got)
	}
	check := []block{{"type": "text", "text": `[a1] checkbox "I'm not a robot"`}}
	got := captchaHandoff(context.Background(), cs, o, "click", check)
	if s, _ := got[0]["text"].(string); !strings.Contains(s, "The human cleared it") || !strings.Contains(s, "Inbox") {
		t.Fatalf("after the check: %v", got)
	}
	ov.Close()
	if s := <-said; !strings.Contains(s, "Please clear it") || !strings.Contains(s, "going on") {
		t.Fatalf("overlay got %q", s)
	}
}
