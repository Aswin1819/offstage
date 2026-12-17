package agent

import (
	"bufio"
	"context"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOverlayProtocol(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ov.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	lines := make(chan string, 8)
	var conn net.Conn
	accepted := make(chan struct{})
	go func() {
		conn, _ = ln.Accept()
		close(accepted)
		sc := bufio.NewScanner(conn)
		for sc.Scan() {
			lines <- sc.Text()
			if sc.Text() == `{"ask":"Delete?"}` {
				conn.Write([]byte("{\"answer\":\"yes\"}\n"))
			}
		}
	}()
	ov, err := DialOverlay(path)
	if err != nil {
		t.Fatal(err)
	}
	defer ov.Close()
	<-accepted
	ov.Click(10, 20)
	ov.Say("hi")
	ov.Ink([]map[string]any{{"kind": "arrow", "points": [][]int{{5, 6}}}})
	for _, want := range []string{`{"cursor":[10,20]}`, `{"click":[10,20]}`, `{"say":"hi"}`, `{"ink":[{"kind":"arrow","points":[[5,6]]}]}`} {
		if got := <-lines; got != want {
			t.Fatalf("line %q, want %q", got, want)
		}
	}
	if !ov.Ask("Delete?") {
		t.Fatal("Ask = false, want the overlay's yes")
	}
	go func() { conn.Write([]byte("{\"answer\":\"no\"}\n")) }()
	if ov.Countdown("Send?") {
		t.Fatal("Countdown = true, want the overlay's no")
	}
	<-lines // the Delete? ask
	if got := <-lines; got != `{"ask":"Send?","countdown":3}` {
		t.Fatalf("line %q", got)
	}
	conn.Write([]byte("{\"suggest\":true}\n"))
	if got := <-ov.Tasks; got != SuggestTask {
		t.Fatalf("task %q", got)
	}
	conn.Write([]byte("{\"stop\":true}\n"))
	select {
	case <-ov.Stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop did not close Stopped")
	}
	conn.Write([]byte("{\"task\":\"open beta\"}\n{\"stop\":true}\n"))
	select {
	case task := <-ov.Tasks:
		if task != "open beta" {
			t.Fatalf("task %q", task)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no task from the overlay")
	}
	if ov.Ask("again?") {
		t.Fatal("Ask after Stop = true")
	}
	select {
	case <-ov.Stopped: // Ask passes the Stop on to the run
	default:
		t.Fatal("Ask took the Stop away from the run")
	}
	// the agent waits for the overlay's grant before it acts
	done := make(chan error, 1)
	go func() { done <- ov.Acquire(context.Background()) }()
	for got := <-lines; got != `{"acquire":true}`; got = <-lines {
		if !strings.HasPrefix(got, `{"ask"`) {
			t.Fatalf("line %q, want acquire", got)
		}
	}
	select {
	case <-done:
		t.Fatal("Acquire returned before the grant")
	case <-time.After(100 * time.Millisecond):
	}
	conn.Write([]byte("{\"granted\":true}\n"))
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Acquire did not return after the grant")
	}
	var none *Overlay
	none.Say("nothing") // a nil overlay does nothing
	if err := none.Acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
}
