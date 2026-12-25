package perceive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/hexadecimil/offstage/internal/headless"
	"github.com/hexadecimil/offstage/internal/wl"
)

func TestIdleAfter(t *testing.T) {
	const click = `{"name":"EventDispatch","args":{"data":{"type":"click"}}}`
	for _, tc := range []struct {
		name, events string
		want         bool
	}{
		{"only the click", click, true},
		{"the click has not arrived", `{"name":"EventDispatch","args":{"data":{"type":"mousedown"}}}`, false},
		{"empty trace", ``, false},
		{"a timer runs", click + `,{"name":"TimerInstall","pid":1,"args":{"data":{"timerId":2,"timeout":600,"singleShot":true}}}`, false},
		{"the timer has fired", click + `,{"name":"TimerInstall","pid":1,"args":{"data":{"timerId":2,"timeout":0,"singleShot":true}}},{"name":"TimerFire","pid":1,"args":{"data":{"timerId":2}}}`, true},
		{"the timer of another page has fired", click + `,{"name":"TimerInstall","pid":1,"args":{"data":{"timerId":2,"timeout":9,"singleShot":true}}},{"name":"TimerFire","pid":7,"args":{"data":{"timerId":2}}}`, false},
		{"a timer past the longest wait", click + `,{"name":"TimerInstall","args":{"data":{"timerId":2,"timeout":30000,"singleShot":true}}}`, true},
		{"an interval", click + `,{"name":"TimerInstall","args":{"data":{"timerId":2,"timeout":30000,"singleShot":false}}}`, false},
		{"a request", click + `,{"name":"ResourceSendRequest","args":{"data":{}}}`, false},
		{"a frame callback waits", click + `,{"name":"RequestAnimationFrame","args":{"data":{"id":1}}}`, false},
		{"a frame callback ran", click + `,{"name":"RequestAnimationFrame","args":{}},{"name":"FireAnimationFrame","args":{}}`, true},
		{"args of another shape", click + `,{"name":"NavigationRequest","args":{"data":"x"}}`, false},
	} {
		var raw []json.RawMessage
		if err := json.Unmarshal([]byte("["+tc.events+"]"), &raw); err != nil {
			t.Fatal(tc.name, err)
		}
		var evs []traceEvent
		for _, r := range raw {
			var e traceEvent
			_ = json.Unmarshal(r, &e)
			evs = append(evs, e)
		}
		if got := idleAfter(evs, "click"); got != tc.want {
			t.Errorf("%s: idle = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// lateServer serves a page where each button changes a control late, each in
// its own way, and answers slowly.
func lateServer(t *testing.T) string {
	const late = 450 * time.Millisecond
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprintf(w, `<!doctype html><title>t</title><style>#x{transition:opacity .45s}</style><div id=x>.</div>
<script>const add=()=>{const b=document.createElement('button');b.textContent='Late';document.body.append(b)};
const W=new WebSocket('ws://'+location.host+'/ws');W.onmessage=add;
const K=new Worker(URL.createObjectURL(new Blob(['onmessage=()=>{const e=Date.now()+450;while(Date.now()<e);postMessage(1)}'])));K.onmessage=add;
x.ontransitionend=add</script>
<button>nothing</button><button onclick="add()">now</button><button onclick="1+1">script</button><button onclick="setTimeout(add,450)">timer</button>
<button onclick="setTimeout(()=>setTimeout(add,250),150)">chain</button>
<button onclick="fetch('/slow').then(add)">fetch</button><button onclick="W.send('a')">socket</button>
<button onclick="K.postMessage(1)">worker</button><button onclick="x.style.opacity=0">transition</button>
<button onclick="location.href='/slow'">navigate</button><form action=/slow><button>submit</button></form>`)
		case "/ws":
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			for {
				if _, _, err := c.Read(r.Context()); err != nil {
					return
				}
				time.Sleep(late)
				_ = c.Write(r.Context(), websocket.MessageText, []byte("x"))
			}
		default:
			time.Sleep(late)
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "<button>Late</button>")
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// A click with no effect must end early, and every kind of late change must
// still show in the diff.
func TestActSeesLateChanges(t *testing.T) {
	ctx := context.Background()
	b, err := headless.Start(ctx, headless.Options{})
	if err != nil {
		t.Skip("no Chrome on this machine: " + err.Error())
	}
	defer b.Close()
	url := lateServer(t)
	quick := map[string]bool{"nothing": true, "script": true}
	for _, name := range []string{"nothing", "script", "timer", "chain", "fetch", "socket", "worker", "transition", "navigate", "submit", "nothing"} {
		if err := b.Navigate(ctx, url); err != nil {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Millisecond) // the socket and the worker start
		src, err := NewCDP(ctx, b.Port())
		if err != nil {
			t.Fatal(err)
		}
		tb := NewTable()
		_, nodes, err := Snapshot(ctx, src, tb, SnapOpts{})
		if err != nil {
			t.Fatal(err)
		}
		ref := ""
		for _, n := range nodes {
			if n.Name == name {
				ref = n.Ref
			}
		}
		begin := time.Now()
		d, err := Act(ctx, b, src, tb, ActOp{Ref: ref, Op: "click"})
		took := time.Since(begin)
		src.Close()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		late := false
		for _, n := range d.Added {
			late = late || n.Name == "Late"
		}
		t.Logf("%-10s %4d ms, late change seen: %v", name, took.Milliseconds(), late)
		if late == quick[name] {
			t.Errorf("%s: late change seen = %v", name, late)
		}
	}
}

// steps runs many acts on one source: an act that ends without a question to
// the watch must not take the proof from the next one.
func TestWatchIdleAfterAnEarlyChange(t *testing.T) {
	ctx := context.Background()
	b, err := headless.Start(ctx, headless.Options{})
	if err != nil {
		t.Skip("no Chrome on this machine: " + err.Error())
	}
	defer b.Close()
	if err := b.Navigate(ctx, lateServer(t)); err != nil {
		t.Fatal(err)
	}
	src, err := NewCDP(ctx, b.Port())
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	tb := NewTable()
	_, nodes, err := Snapshot(ctx, src, tb, SnapOpts{})
	if err != nil {
		t.Fatal(err)
	}
	refs := map[string]Node{}
	for _, n := range nodes {
		refs[n.Name] = n
	}
	if _, err := Act(ctx, b, src, tb, ActOp{Ref: refs["now"].Ref, Op: "click"}); err != nil {
		t.Fatal(err)
	}
	idle := src.(idleWatcher).WatchIdle(ctx, "click")
	time.Sleep(500 * time.Millisecond) // the trace has started
	n := refs["nothing"]
	if err := errors.Join(b.Move(n.X, n.Y), b.PressButton(wl.ButtonLeft, true), b.PressButton(wl.ButtonLeft, false)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(settleProbe)
	if !idle(ctx) {
		t.Error("no proof of idle on the second act of a source")
	}
}
