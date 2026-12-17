package agent

import (
	"context"
	"fmt"
	"time"
)

// pinWait is how long an action waits for the human to come back to the
// task's window.
var pinWait, pinPoll = 20 * time.Second, 500 * time.Millisecond

// holdFocus keeps the task on its window. When the human moved to another
// window, the action waits until they come back, so that it neither types
// into their window nor takes the focus from them. After pinWait it fails,
// and the model decides: a window it opened itself needs window focus.
func holdFocus(ctx context.Context, o Options) error {
	if o.OnTask == nil || o.Window == "" {
		return nil
	}
	on, title := o.OnTask(o.Window)
	if on {
		return nil
	}
	fmt.Fprintf(o.Log, "  paused: focus is on %s\n", title)
	o.Overlay.Say("Paused while you use " + title + ". Go back to the task's window, and I go on.")
	end := time.Now().Add(pinWait)
	for time.Now().Before(end) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pinPoll):
		}
		if on, _ = o.OnTask(o.Window); on {
			o.Overlay.Say("Going on.")
			return nil
		}
	}
	return fmt.Errorf("the focus is on %s, not on the task's window. If you opened it, call window focus on it; else tell the human that you wait for the task's window", title)
}
