package perceive

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hexadecimil/offstage/internal/screen"
	"github.com/hexadecimil/offstage/internal/wl"
)

// Timings of Act and Find. They are variables only so that tests can shrink them.
var (
	settlePoll       = 100 * time.Millisecond
	settleQuiet      = 150 * time.Millisecond
	settleFirstQuiet = time.Second // quiet before the first change: a navigation commits late
	settleTimeout    = 3 * time.Second
	findPoll         = 250 * time.Millisecond
	typeFocusWait    = time.Second           // how long type waits for the clicked field to report focused
	pointerSettle    = 80 * time.Millisecond // between the move and the press: Chrome drops a press that comes with the first enter
)

const defaultMaxNodes = 300

// SnapOpts selects what Snapshot renders.
type SnapOpts struct {
	Mode     Mode
	RootRef  string
	MaxNodes int // 0 means 300
	// HeaderExtra is appended to the header line.
	HeaderExtra string
}

// ActOp is one action on a ref.
type ActOp struct {
	Ref       string
	Op        string // click, double_click, open, type, fill, key, hover, scroll
	Text      string
	Keys      []string
	Direction string // scroll only, default "down"
	// MaxChanges caps the added and the removed lines of the diff: 0 is
	// DefaultMaxChanges, a negative value is no cap.
	MaxChanges int
}

// mode returns m, or ModeInteractive when m is empty. OCR nodes all have
// the role "text", which ModeInteractive drops, so OCR always reads in
// ModeFull.
func mode(src Source, m Mode) Mode {
	if src.Name() == "ocr" {
		return ModeFull
	}
	if m == "" {
		return ModeInteractive
	}
	return m
}

// Snapshot reads, filters, caps to MaxNodes in document order, assigns refs
// and renders.
func Snapshot(ctx context.Context, src Source, t *Table, o SnapOpts) (string, []Node, error) {
	rootKey := ""
	if o.RootRef != "" {
		root, ok := t.Lookup(o.RootRef)
		if !ok {
			return "", nil, screen.Errf(screen.CodeStaleRef, "take a new snapshot without root", "unknown ref %s", o.RootRef)
		}
		rootKey = root.Key
	}
	nodes, err := src.Nodes(ctx)
	if err != nil {
		return "", nil, err
	}
	if rootKey != "" && !slices.ContainsFunc(nodes, func(n Node) bool { return n.Key == rootKey }) {
		// no Assign: the refs of the last snapshot stay valid
		return "", nil, screen.Errf(screen.CodeStaleRef, "take a new snapshot without root", "root %s is gone", o.RootRef)
	}
	filtered := Filter(nodes, mode(src, o.Mode), rootKey)
	limit := o.MaxNodes
	if limit <= 0 {
		limit = defaultMaxNodes
	}
	capped := filtered[:min(limit, len(filtered))]
	t.Assign(capped)
	t.SetSource(src.Name())
	return Render(Header{Source: src.Name(), Nodes: len(capped), Truncated: len(filtered) > limit, Extra: o.HeaderExtra}, capped), capped, nil
}

// SnapshotRev is Snapshot with a revision. The first line is "rev: N". N
// counts the snapshots of the table. With since > 0 and since one of the last
// maxOutlines revisions, read with the same mode, root and cap, the reply is
// the diff against that outline. Any other since gets "since: unknown rev, full
// outline" and the full outline.
func SnapshotRev(ctx context.Context, src Source, t *Table, o SnapOpts, since int) (string, error) {
	prev, known := t.outlineSince(since, o)
	out, nodes, err := Snapshot(ctx, src, t, o)
	if err != nil {
		return "", err
	}
	rev := t.keepOutline(nodes, o)
	switch {
	case since == 0:
		return fmt.Sprintf("rev: %d\n%s", rev, out), nil
	case !known:
		return fmt.Sprintf("rev: %d\nsince: unknown rev, full outline\n%s", rev, out), nil
	}
	return fmt.Sprintf("rev: %d\n%s", rev, DiffNodes(prev, nodes).Cap(0)), nil
}

// inputter sends pointer and keyboard input. Tests replace the wl.Client.
type inputter interface {
	click(x, y, count int) error
	move(x, y int) error
	typeText(s string) error
	keys(combos []string) error
	scroll(x, y int, direction string, amount int) error
}

type wlInput struct{ cl screen.Surface }

func (w wlInput) click(x, y, count int) error {
	return screen.Click(w.cl, x, y, wl.ButtonLeft, count, nil)
}
func (w wlInput) move(x, y int) error        { return w.cl.Move(x, y) }
func (w wlInput) typeText(s string) error    { return w.cl.Type(s) }
func (w wlInput) keys(combos []string) error { return screen.Keys(w.cl, combos) }
func (w wlInput) scroll(x, y int, direction string, amount int) error {
	return screen.ScrollAt(w.cl, x, y, direction, amount)
}

// Act resolves the ref, reveals it when off screen, sends the input,
// waits for the tree to settle, and returns the diff. The op "key" sends
// the keys to the focused element: it does not click the node first.
func Act(ctx context.Context, cl screen.Surface, src Source, t *Table, op ActOp) (Diff, error) {
	return act(ctx, wlInput{cl}, src, t, op)
}

// open is click, then Return: a second double-click right after a view
// change is often lost (seen in Thunar), and Return opens the selection.
var ops = map[string]bool{"click": true, "double_click": true, "open": true, "type": true, "fill": true, "key": true, "hover": true, "scroll": true}

// ValidOp reports whether Act knows op.
func ValidOp(op string) bool { return ops[op] }

// editable are the roles whose text fill can replace.
var editable = map[string]bool{"textbox": true, "searchbox": true, "combobox": true, "spinbutton": true}

// checkFill refuses fill on a node that is not a writable text field. Select
// all plus typing on anything else could overwrite or trigger other content.
func checkFill(n Node) error {
	if !editable[n.Role] {
		return screen.Errf(screen.CodeUnsupported, "fill needs a text field; use click, then type",
			"%s %q is not a text field", n.Role, n.Name)
	}
	for _, s := range []string{"disabled", "readonly"} {
		if slices.Contains(n.States, s) {
			return screen.Errf(screen.CodeUnsupported, "look at the screen for what enables it", "%s %q is %s", n.Role, n.Name, s)
		}
	}
	return nil
}

// clicker is a Source that clicks a node through the application's own
// action, without the pointer. It answers an error when it cannot.
type clicker interface {
	Click(ctx context.Context, key string) error
}

func act(ctx context.Context, in inputter, src Source, t *Table, op ActOp) (Diff, error) {
	if a, ok := src.(actor); ok {
		return actWith(ctx, src, t, op, nil, func(n Node, _ bool) error { return a.Do(ctx, n.Key, op) })
	}
	var direct func(Node) error
	if c, ok := src.(clicker); ok && op.Op == "click" {
		direct = func(n Node) error { return c.Click(ctx, n.Key) }
	}
	return actWith(ctx, src, t, op, direct, func(n Node, press bool) error {
		var err error
		switch {
		case press:
			err = src.Press(ctx, n.Key)
		case op.Op == "click":
			err = pressAt(ctx, in, n, func() error { return in.click(n.X, n.Y, 1) })
		case op.Op == "double_click":
			err = pressAt(ctx, in, n, func() error { return in.click(n.X, n.Y, 2) })
		case op.Op == "open":
			if err = pressAt(ctx, in, n, func() error { return in.click(n.X, n.Y, 1) }); err == nil {
				err = in.keys([]string{"Return"})
			}
		case op.Op == "type" && op.Ref == "": // to the focus
			err = in.typeText(op.Text)
		case op.Op == "type":
			click := func() error { return pressAt(ctx, in, n, func() error { return in.click(n.X, n.Y, 1) }) }
			// OCR has no focus state: click, then type. Other sources click once
			// more, at a fresh stable centre, when the field does not report focused.
			// The second click passes the same guards as the first.
			if err = click(); err == nil && !isOCRKey(n.Key) && !waitFocus(ctx, src, n.Key) {
				if n, _, err = aim(ctx, src, n, op.Op); err == nil {
					if err = click(); err == nil {
						waitFocus(ctx, src, n.Key)
					}
				}
			}
			if err == nil {
				err = in.typeText(op.Text) // focused or not: the text goes out once
			}
		case op.Op == "fill":
			click := func() error { return pressAt(ctx, in, n, func() error { return in.click(n.X, n.Y, 1) }) }
			if err = click(); err != nil {
				break
			}
			if !waitFocus(ctx, src, n.Key) {
				if n, _, err = aim(ctx, src, n, op.Op); err != nil {
					break
				}
				if err = click(); err != nil {
					break
				}
				// Unlike type, fill replaces text: it must not run on another element.
				if !waitFocus(ctx, src, n.Key) {
					err = screen.Errf(screen.CodeUnsupported, "click the field, then use key ctrl+a and type",
						"%s %q did not take the focus, so its text was not replaced", n.Role, n.Name)
					break
				}
			}
			if err = in.keys([]string{"ctrl+a"}); err != nil {
				break
			}
			if op.Text == "" {
				err = in.keys([]string{"BackSpace"})
			} else {
				err = in.typeText(op.Text) // replaces the selection
			}
		case op.Op == "key":
			err = in.keys(op.Keys)
		case op.Op == "hover":
			err = in.move(n.X, n.Y)
		case op.Op == "scroll":
			err = pressAt(ctx, in, n, func() error { return in.scroll(n.X, n.Y, direction(op), 3) })
		}
		// A hover highlight or tooltip hides the text under the pointer, and
		// OCR reads only what it sees: move the pointer off the text.
		if err == nil && !press && isOCRKey(n.Key) && slices.Contains([]string{"click", "double_click", "open", "scroll"}, op.Op) {
			err = in.move(0, 0)
		}
		return err
	})
}

// direction is the scroll direction of op, "down" by default.
func direction(op ActOp) string {
	if op.Direction == "" {
		return "down"
	}
	return op.Direction
}

// actWith resolves and aims the ref as act does, runs send, waits for the
// tree to settle, and returns the diff. press tells send to use src.Press.
// The node is empty for the op "key" and for a type without a ref: both go
// to the element that has the focus. When direct is set and answers nil for
// the node, the op is done: there is no aim and no send, and the diff has
// Path "atspi". Any other answer goes on with aim and send.
func actWith(ctx context.Context, src Source, t *Table, op ActOp, direct func(n Node) error, send func(n Node, press bool) error) (Diff, error) {
	if !ops[op.Op] {
		return Diff{}, fmt.Errorf("unknown op %q (click, double_click, open, type, fill, key, hover, scroll)", op.Op)
	}
	atFocus := op.Op == "key" || (op.Op == "type" && op.Ref == "")
	old, ok := t.Lookup(op.Ref)
	if !ok && !(atFocus && op.Ref == "") {
		return Diff{}, screen.Errf(screen.CodeStaleRef, "take a new snapshot", "unknown ref %s", op.Ref)
	}
	m := mode(src, ModeInteractive)
	fresh, err := src.Nodes(ctx)
	if err != nil {
		return Diff{}, err
	}
	before := Filter(fresh, m, "")
	t.fillRefs(before) // so that the removed lines of the diff carry their refs
	var n Node
	press, done := false, false
	if !atFocus { // the focus gets the input: the node is not touched
		if n, err = resolve(old, fresh, before); err != nil {
			return Diff{}, err
		}
		if op.Op == "fill" {
			if err := checkFill(n); err != nil {
				return Diff{}, err
			}
		}
		if n.ActionOnly { // its coordinates are not reliable: no pointer input
			if op.Op != "click" && op.Op != "double_click" && op.Op != "open" {
				return Diff{}, screen.Errf(screen.CodeUnsupported, "use click on menu items, or key to navigate the menu",
					"%s %q has no reliable coordinates for %s", n.Role, n.Name, op.Op)
			}
			press = true
		} else if direct != nil && direct(n) == nil {
			done = true
		} else if n, press, err = aim(ctx, src, n, op.Op); err != nil {
			return Diff{}, err
		}
	}

	if !done {
		if err := send(n, press); err != nil {
			return Diff{}, err
		}
	}

	after, err := settle(ctx, src, m, before)
	if err != nil {
		return Diff{}, err
	}
	t.Assign(after)
	d := DiffNodes(before, after).Cap(op.MaxChanges)
	if done {
		d.Path = "atspi"
	}
	return d, nil
}

// aim readies n for the pointer input of op. It waits for a stable
// centre, reveals an off-screen node, and checks that no other element
// covers it. press is true when the caller must use src.Press instead of
// the pointer: an AT-SPI click on a node that Reveal cannot bring on screen.
func aim(ctx context.Context, src Source, n Node, op string) (Node, bool, error) {
	n, err := stable(ctx, src, n)
	if err != nil {
		return n, false, err
	}
	if n.Offscreen {
		r, err := src.Reveal(ctx, n.Key)
		switch {
		case err == nil && !r.Offscreen:
			n = r
		case strings.HasPrefix(src.Name(), "atspi") && !isOCRKey(n.Key) && (op == "click" || op == "open"):
			return n, true, nil // DoAction needs no coordinates
		case err != nil:
			return n, false, err
		default:
			return n, false, screen.Errf(screen.CodeRefOffscreen, "scroll the node into view, then take a new snapshot",
				"%s %q stays off screen", r.Role, r.Name)
		}
	}
	if h, ok := src.(hitTester); ok {
		if err := h.HitTest(ctx, n.Key); err != nil {
			return n, false, err
		}
	}
	return n, false, nil
}

// stable reads the nodes every settlePoll until the centre of n is the
// same on two reads in a row, or until typeFocusWait, and returns n from
// the last read that holds it. Right after a window maps, Chrome has not
// laid out its toolbar yet, so the first centre can be stale. OCR
// positions come from one screenshot, so an OCR n is returned as is. When
// no successful read holds n, it returns the last non-stale read error,
// else stale_ref: the node vanished and must not be clicked.
func stable(ctx context.Context, src Source, n Node) (Node, error) {
	if isOCRKey(n.Key) {
		return n, nil
	}
	seen := false
	var readErr error
	deadline := time.Now().Add(typeFocusWait)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return n, ctx.Err()
		case <-time.After(settlePoll):
		}
		nodes, err := src.Nodes(ctx)
		if err != nil {
			if !isStale(err) {
				readErr = err
			}
			continue
		}
		i := slices.IndexFunc(nodes, func(x Node) bool { return x.Key == n.Key })
		if i < 0 {
			continue
		}
		prev := n
		n, seen = nodes[i], true
		if n.X == prev.X && n.Y == prev.Y {
			return n, nil
		}
	}
	switch {
	case seen:
		return n, nil
	case readErr != nil:
		return n, readErr
	}
	return n, screen.Errf(screen.CodeStaleRef, "take a new snapshot", "%s %q is gone", n.Role, n.Name)
}

// pressAt moves the pointer to n, waits pointerSettle, then runs press.
// Chrome drops a button press that comes together with the pointer's
// first enter on a surface.
func pressAt(ctx context.Context, in inputter, n Node, press func() error) error {
	if err := in.move(n.X, n.Y); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(pointerSettle):
	}
	return press()
}

// waitFocus reads the nodes every settlePoll until the node key reports
// focused, or until typeFocusWait, and reports whether it did. A click can
// give the focus late, and text typed before it is lost.
func waitFocus(ctx context.Context, src Source, key string) bool {
	deadline := time.Now().Add(typeFocusWait)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(settlePoll):
		}
		nodes, err := src.Nodes(ctx)
		if err == nil && slices.ContainsFunc(nodes, func(x Node) bool {
			return x.Key == key && slices.Contains(x.States, "focused")
		}) {
			return true
		}
	}
	return false
}

// Fresh reads src and returns the node that ref names, with its box as it is
// now. It hands out no refs, so those of the last snapshot stay valid.
func Fresh(ctx context.Context, src Source, t *Table, ref string) (Node, error) {
	old, ok := t.Lookup(ref)
	if !ok {
		return Node{}, screen.Errf(screen.CodeStaleRef, "take a new snapshot", "unknown ref %s", ref)
	}
	nodes, err := src.Nodes(ctx)
	if err != nil {
		return Node{}, err
	}
	return resolve(old, nodes, Filter(nodes, mode(src, ModeInteractive), ""))
}

// resolve finds old in the fresh read. A missing Key goes through
// ReResolve against filtered. OCR keys are line positions, not identities:
// an OCR key whose line now has another role or name is re-resolved too,
// so that a layout shift never sends the input to another line.
func resolve(old Node, fresh, filtered []Node) (Node, error) {
	for _, f := range fresh {
		if f.Key != old.Key {
			continue
		}
		if !strings.HasPrefix(old.Key, "ocr:") || (f.Role == old.Role && f.Name == old.Name) {
			return f, nil
		}
		break
	}
	return ReResolve(old, filtered)
}

// settle reads the nodes every settlePoll, measured from the start of one
// read to the start of the next, until the tree has not changed for
// settleFirstQuiet (no change seen yet) or settleQuiet (after a change), or
// until settleTimeout. The quiet time counts from the start of the last read
// that saw a change. A timeout returns the last read.
func settle(ctx context.Context, src Source, m Mode, prev []Node) ([]Node, error) {
	start := time.Now()
	changed := start
	quiet := settleFirstQuiet
	for next := start; ; {
		next = next.Add(settlePoll)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Until(next)):
		}
		readAt := time.Now()
		nodes, err := src.Nodes(ctx)
		switch {
		case isStale(err):
			// a node vanished mid-read: try again next tick
		case err != nil:
			return nil, err
		default:
			cur := Filter(nodes, m, "")
			if !DiffNodes(prev, cur).Empty() {
				changed = readAt
				quiet = settleQuiet
			}
			prev = cur
		}
		if now := time.Now(); now.Sub(changed) >= quiet || now.Sub(start) >= settleTimeout {
			return prev, nil
		}
	}
}

func isStale(err error) bool {
	var se *screen.Error
	return errors.As(err, &se) && se.Code == screen.CodeStaleRef
}

// Find returns the nodes whose name or value matches re (and role, when set).
// It searches the interactive nodes first, then every node, page text included.
// With timeout > 0 it polls every 250 ms until a match appears, and a read
// that timed out on a busy page does not end the wait. A timeout
// returns an empty slice and no error.
func Find(ctx context.Context, src Source, t *Table, re *regexp.Regexp, role, root string, timeout time.Duration) ([]Node, error) {
	rootKey := ""
	if root != "" {
		n, ok := t.Lookup(root)
		if !ok {
			return nil, screen.Errf(screen.CodeStaleRef, "take a new snapshot", "unknown ref %s", root)
		}
		rootKey = n.Key
	}
	deadline := time.Now().Add(timeout)
	for {
		nodes, err := src.Nodes(ctx)
		if slowPage(err) && ctx.Err() == nil && time.Now().Before(deadline) {
			// A page that navigates answers again on a later poll.
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(findPoll):
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		var rootNode Node
		if rootKey != "" {
			i := slices.IndexFunc(nodes, func(n Node) bool { return n.Key == rootKey })
			if i < 0 {
				return nil, screen.Errf(screen.CodeStaleRef, "take a new snapshot", "root %s is gone", root)
			}
			rootNode = nodes[i]
		}
		hit := func(n Node) bool {
			return (role == "" || n.Role == role) && (re.MatchString(n.Name) || re.MatchString(n.Value))
		}
		// Interactive nodes match first. Only when none match does Find
		// search every node, so that page text (a status line, a paragraph)
		// can be found too.
		m := mode(src, ModeInteractive)
		scoped := Filter(nodes, m, rootKey)
		if !slices.ContainsFunc(scoped, hit) {
			if full := Filter(nodes, ModeFull, rootKey); slices.ContainsFunc(full, hit) {
				m, scoped = ModeFull, full
			}
		}
		// Assign the whole read, not only the matches, so that the refs of
		// the other nodes stay valid. The root stays too, for the next scoped find.
		assigned := Filter(nodes, m, "")
		if rootKey != "" && !slices.ContainsFunc(assigned, func(n Node) bool { return n.Key == rootKey }) {
			assigned = append(assigned, rootNode)
		}
		t.Assign(assigned)
		matches := []Node{}
		parents := make(map[string]Node, len(nodes))
		for _, n := range nodes {
			parents[n.Key] = n
		}
		refs := make(map[string]string, len(assigned))
		for _, n := range assigned {
			refs[n.Key] = n.Ref
		}
		for _, n := range scoped {
			if hit(n) {
				n.Ref = refs[n.Key]
				n.Group = groupOf(parents, n)
				matches = append(matches, n)
			}
		}
		if len(matches) > 0 {
			// A miss must not pin the table to a source that shows nothing.
			t.SetSource(src.Name())
		}
		if len(matches) > 0 || !time.Now().Before(deadline) {
			return matches, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(findPoll):
		}
	}
}

// groupRoles are the roles of the containers that name a match.
var groupRoles = map[string]bool{
	"panel": true, "frame": true, "dialog": true, "tool_bar": true, "menu_bar": true, "list": true,
	"table": true, "tree": true, "tree_table": true, "page_tab_list": true, "section": true,
	"group": true, "form": true, "region": true,
}

// groupOf returns the name of the nearest named container above the AT-SPI
// node n, "" for another source.
func groupOf(byKey map[string]Node, n Node) string {
	if !isATSPI(n) {
		return ""
	}
	for k, i := n.Parent, 0; k != "" && i <= len(byKey); i++ { // the cap guards against a cycle
		p := byKey[k]
		if groupRoles[p.Role] && p.Name != "" {
			return p.Name
		}
		k = p.Parent
	}
	return ""
}

// FindAuto is Find for a screen with no recorded source. An app that has
// just launched may not be on the a11y bus yet, so it runs choose again on
// every poll and closes each source after one read. A no_source error from
// choose or from the read also means "not up yet" and is retried until the
// timeout. Only a read with a match records its source in the table.
func FindAuto(ctx context.Context, choose func(context.Context) (Source, error), t *Table, re *regexp.Regexp, role, root string, timeout time.Duration) ([]Node, error) {
	deadline := time.Now().Add(timeout)
	for {
		matches := []Node{}
		src, err := choose(ctx)
		if err == nil {
			matches, err = Find(ctx, src, t, re, role, root, 0)
			src.Close()
		}
		var se *screen.Error
		switch {
		case errors.As(err, &se) && se.Code == screen.CodeNoSource:
			if !time.Now().Before(deadline) {
				return nil, err
			}
		case slowPage(err) && time.Now().Before(deadline):
		case err != nil:
			return nil, err
		}
		if len(matches) > 0 || !time.Now().Before(deadline) {
			return matches, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(findPoll):
		}
	}
}
