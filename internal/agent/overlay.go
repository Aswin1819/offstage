package agent

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"sync"
)

// Overlay talks to offstage-overlay (contrib/overlay), which draws the
// agent's cursor, clicks, words and approval card on the human's screen.
// The methods of a nil Overlay do nothing.
type Overlay struct {
	conn    net.Conn
	answers chan bool
	stop    sync.Once
	Stopped chan struct{} // closed when the human presses Stop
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
	o := &Overlay{conn: conn, answers: make(chan bool, 1), Stopped: make(chan struct{})}
	go func() {
		sc := bufio.NewScanner(conn)
		for sc.Scan() {
			var m struct {
				Answer string `json:"answer"`
				Stop   bool   `json:"stop"`
			}
			if json.Unmarshal(sc.Bytes(), &m) != nil {
				continue
			}
			if m.Stop {
				o.stop.Do(func() { close(o.Stopped) })
			}
			if m.Answer != "" {
				o.answers <- m.Answer == "yes"
			}
		}
	}()
	return o, nil
}

func (o *Overlay) send(m map[string]any) {
	if o == nil {
		return
	}
	b, _ := json.Marshal(m)
	_, _ = o.conn.Write(append(b, '\n'))
}

// Say shows text in the bubble next to the agent cursor.
func (o *Overlay) Say(text string) { o.send(map[string]any{"say": text}) }

// Click moves the agent cursor to the global point x,y and rings it.
func (o *Overlay) Click(x, y float64) {
	o.send(map[string]any{"cursor": []float64{x, y}})
	o.send(map[string]any{"click": []float64{x, y}})
}

// Ask shows the approval card and waits for Allow or Deny. Stop denies.
func (o *Overlay) Ask(q string) bool {
	o.send(map[string]any{"ask": q})
	select {
	case yes := <-o.answers:
		return yes
	case <-o.Stopped:
		return false
	}
}

// Close drops the connection. The bubble keeps the last words until the
// overlay exits.
func (o *Overlay) Close() error {
	if o == nil {
		return nil
	}
	return o.conn.Close()
}
