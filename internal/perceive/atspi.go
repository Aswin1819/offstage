package perceive

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/godbus/dbus/v5"
	"github.com/hexadecimil/offstage/internal/screen"
)

// accessible is one AT-SPI object, as the walk needs it.
type accessible struct {
	Bus, Path, Parent string
	Role, Name        string
	Value, Range      string // Value interface or Text, and "min..max"
	Desc              string
	Label             string // name of the LABELLED_BY object, read when Name is empty
	States            []string
	NoStates          bool   // GetState failed: States is unknown, not empty
	Extents           [4]int // x, y, w, h in window coordinates; w == 0 when absent
	PID               int
}

// tree lists every object of the applications on the bus whose PID is in pids.
type tree interface {
	Walk(ctx context.Context, pids []int) ([]accessible, error)
	Scroll(ctx context.Context, bus, path string) error // Component.ScrollTo
	DoAction(ctx context.Context, bus, path string, i int) error
	Actions(ctx context.Context, bus, path string) ([]string, error) // the names of the Action interface
	InsertText(ctx context.Context, bus, path, text string) error    // at the caret, or at the end
}

const atspiHint = "start the a11y bus (at-spi-bus-launcher) or use source=ocr"

// errRefused means that ScrollTo or DoAction answered false.
var errRefused = errors.New("the object refused the request")

// atspiRoles maps AT-SPI role names to ARIA-style roles. Other roles keep
// their AT-SPI name with spaces replaced by "_".
var atspiRoles = map[string]string{
	"button": "button", "push button": "button", "toggle button": "button",
	"check box": "checkbox", "radio button": "radio",
	"text": "textbox", "entry": "textbox", "password text": "textbox",
	"combo box": "combobox", "list item": "option", "menu item": "menuitem", "menu": "menuitem",
	"check menu item": "menuitemcheckbox", "radio menu item": "menuitemradio",
	"page tab": "tab", "tree item": "treeitem", "heading": "heading",
	"dialog": "dialog", "link": "link", "slider": "slider", "spin button": "spinbutton",
}

// atspiStates maps AT-SPI state nicks to Node states.
var atspiStates = map[string]string{
	"focused": "focused", "checked": "checked", "expanded": "expanded", "selected": "selected",
	"required": "required", "invalid-entry": "invalid", "invalid": "invalid",
}

type atspiSource struct {
	t      tree
	pids   func() []int
	closer func() error
	mu     sync.Mutex
	last   map[string]accessible // by Key, from the last Nodes
	menu   map[string]bool       // the keys of the ActionOnly nodes of the last Nodes
	// place returns where the top-level window top sits: AT-SPI extents
	// are relative to it.
	place func(top accessible) (int, int)
	// only, when set, filters the walked objects: the desktop keeps the
	// top-level object of one window (windowTree).
	only func([]accessible) ([]accessible, error)
}

// NewATSPI connects to the a11y bus of the session. The source keeps only
// the applications whose PID belongs to the screen. w and h are the
// screen size.
func NewATSPI(ctx context.Context, screenName string, w, h int) (Source, error) {
	conn, err := dialA11y(ctx)
	if err != nil {
		return nil, screen.Errf(screen.CodeNoSource, atspiHint, "a11y bus: %v", err)
	}
	pids := func() []int { return screen.ScreenProcesses(screenName) }
	s := &atspiSource{t: &dbusTree{conn: conn}, pids: pids, closer: conn.Close, last: map[string]accessible{}, place: centred(w, h)}
	return s, nil
}

// newATSPIWith builds the source on t, filtered by pids, for a w x h screen.
func newATSPIWith(t tree, pids []int, w, h int) Source {
	return &atspiSource{t: t, pids: func() []int { return pids }, last: map[string]accessible{}, place: centred(w, h)}
}

// centred returns where cage puts a top-level window on a sw x sh screen:
// it centres a window smaller than the screen (a dialog).
func centred(sw, sh int) func(accessible) (int, int) {
	return func(top accessible) (int, int) {
		w, h := top.Extents[2], top.Extents[3]
		if w <= 0 || h <= 0 {
			return 0, 0
		}
		return max(sw-w, 0) / 2, max(sh-h, 0) / 2
	}
}

// HasApps reports whether any application on the bus belongs to the screen.
func HasApps(ctx context.Context, screenName string) bool {
	return PIDsHaveApps(ctx, screen.ScreenProcesses(screenName))
}

// PIDsHaveApps reports whether any application on the bus has a PID in pids.
func PIDsHaveApps(ctx context.Context, pids []int) bool {
	if len(pids) == 0 {
		return false
	}
	conn, err := dialA11y(ctx)
	if err != nil {
		return false
	}
	defer conn.Close()
	apps, err := (&dbusTree{conn: conn}).apps(ctx, pids)
	return err == nil && len(apps) > 0
}

func (s *atspiSource) Name() string { return "atspi" }

func atspiKey(bus, path string) string { return "atspi:" + bus + ":" + path }

// walk reads the tree and keeps the objects of the screen's processes, once each.
func (s *atspiSource) walk(ctx context.Context) ([]accessible, error) {
	pids := s.pids() // one /proc scan, for both filters
	objs, err := s.t.Walk(ctx, pids)
	if err != nil {
		var se *screen.Error
		if errors.As(err, &se) {
			return nil, err
		}
		return nil, screen.Errf(screen.CodeNoSource, atspiHint, "a11y walk: %v", err)
	}
	// The guarantee: whatever Walk returns, a foreign PID never leaves here.
	seen := make(map[string]bool, len(objs))
	dropped := map[string]bool{}
	out := objs[:0]
	for _, o := range objs {
		k := atspiKey(o.Bus, o.Path)
		if !slices.Contains(pids, o.PID) || seen[k] {
			continue
		}
		// ponytail: one pass, so a parent must come before its children (Walk is preorder).
		if !showing(o) || (o.Parent != "" && dropped[atspiKey(o.Bus, o.Parent)]) {
			dropped[k] = true
			continue
		}
		seen[k] = true
		out = append(out, o)
	}
	if s.only != nil {
		return s.only(out)
	}
	return out, nil
}

// showing reports whether o is on screen. An object without the showing
// state is hidden, and so is its subtree. The application root never has
// the state but holds the Parent chain. Unknown states keep the object.
func showing(o accessible) bool {
	return o.NoStates || o.Role == "application" || slices.Contains(o.States, "showing")
}

func (s *atspiSource) Nodes(ctx context.Context) ([]Node, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	objs, err := s.walk(ctx)
	if err != nil {
		return nil, err
	}
	s.last = make(map[string]accessible, len(objs))
	for _, o := range objs {
		s.last[atspiKey(o.Bus, o.Path)] = o
	}
	nodes := atspiNodes(objs, s.place)
	s.menu = map[string]bool{}
	for _, n := range nodes {
		if n.ActionOnly {
			s.menu[n.Key] = true
		}
	}
	return nodes, nil
}

// atspiNodes converts objs, which hold one entry per key. place gives the
// position of each top-level window.
func atspiNodes(objs []accessible, place func(top accessible) (int, int)) []Node {
	role := make(map[string]string, len(objs))
	parent := make(map[string]string, len(objs))
	byKey := make(map[string]accessible, len(objs))
	for _, o := range objs {
		k := atspiKey(o.Bus, o.Path)
		role[k] = o.Role
		byKey[k] = o
		if o.Parent != "" {
			parent[k] = atspiKey(o.Bus, o.Parent)
		}
	}
	// under reports whether k or one of its ancestors has one of the roles.
	under := func(k string, roles ...string) bool {
		for i := 0; k != "" && i <= len(objs); i++ { // the cap guards against a cycle
			if slices.Contains(roles, role[k]) {
				return true
			}
			k = parent[k]
		}
		return false
	}
	// offset returns the position of the top-level window of k: the child
	// of the application object. AT-SPI WINDOW extents are relative to it.
	offset := func(k string) (int, int) {
		for i := 0; k != "" && i <= len(objs); i++ {
			p := parent[k]
			if role[p] == "application" {
				return place(byKey[k])
			}
			k = p
		}
		return 0, 0
	}
	nodes := make([]Node, 0, len(objs))
	for _, o := range objs {
		k := atspiKey(o.Bus, o.Path)
		// Wayland gives AT-SPI no popup origin: the extents of an item in a
		// popup menu are relative to the popup, so act presses it instead.
		n := Node{Key: k, Parent: parent[k], Name: o.Name, Value: o.Value, Range: o.Range, Desc: o.Desc, ActionOnly: under(parent[k], "menu", "popup menu")}
		if n.Name == "" {
			n.Name = o.Label
		}
		switch r, ok := atspiRoles[o.Role]; {
		case ok:
			n.Role = r
		case o.Role == "table cell" && under(parent[k], "tree", "tree table"):
			n.Role = "treeitem"
		default:
			n.Role = strings.ReplaceAll(o.Role, " ", "_")
		}
		for _, st := range o.States {
			if m, ok := atspiStates[st]; ok && !slices.Contains(n.States, m) {
				n.States = append(n.States, m)
			}
		}
		if !o.NoStates { // unknown states: infer neither disabled nor readonly
			if !slices.Contains(o.States, "enabled") && !slices.Contains(o.States, "sensitive") {
				n.States = append(n.States, "disabled")
			}
			if n.Role == "textbox" && !slices.Contains(o.States, "editable") {
				n.States = append(n.States, "readonly")
			}
		}
		const hidden = -2147483648 // GTK3 extents of a widget that is not shown
		x, y, w, h := o.Extents[0], o.Extents[1], o.Extents[2], o.Extents[3]
		n.X, n.Y = x+w/2, y+h/2
		if n.Offscreen = w <= 0 || x == hidden || y == hidden; n.Offscreen {
			n.X, n.Y = 0, 0 // no usable centre
		} else if !n.ActionOnly { // act presses popup items: their centre stays as read
			dx, dy := offset(k)
			n.X, n.Y = n.X+dx, n.Y+dy
		}
		if !n.Offscreen {
			n.W, n.H = w, h
		}
		nodes = append(nodes, n)
	}
	return nodes
}

// known returns the object of key from the last Nodes.
func (s *atspiSource) known(key string) (accessible, error) {
	o, ok := s.last[key]
	if !ok {
		return o, screen.Errf(screen.CodeStaleRef, "take a new snapshot", "no AT-SPI object for %q", key)
	}
	return o, nil
}

// actErr maps an error of the object's application to stale_ref, and any
// other error to no_source. unsupported is the hint when the object refuses.
func actErr(key string, err error, unsupported string) error {
	if errors.Is(err, errRefused) {
		return screen.Errf(screen.CodeUnsupported, unsupported, "%s: %v", key, err)
	}
	var de dbus.Error
	if errors.As(err, &de) {
		switch de.Name {
		case "org.freedesktop.DBus.Error.UnknownMethod", "org.freedesktop.DBus.Error.UnknownInterface",
			"org.freedesktop.DBus.Error.UnknownProperty", "org.freedesktop.DBus.Error.InvalidArgs":
			return screen.Errf(screen.CodeUnsupported, unsupported, "%s: %v", key, err)
		}
		return screen.Errf(screen.CodeStaleRef, "take a new snapshot", "%s: %v", key, err)
	}
	return screen.Errf(screen.CodeNoSource, atspiHint, "%s: %v", key, err)
}

// noPosHint answers a refused Reveal or Press: act uses them only for a node
// without usable coordinates, so the pointer is no way out.
const noPosHint = "this element has no position; try key navigation"

func (s *atspiSource) Reveal(ctx context.Context, key string) (Node, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, err := s.known(key)
	if err != nil {
		return Node{}, err
	}
	if err := s.t.Scroll(ctx, o.Bus, o.Path); err != nil {
		return Node{}, actErr(key, err, noPosHint)
	}
	// ponytail: tree has no single-object read, so Reveal walks everything; add one if Reveal is slow.
	objs, err := s.walk(ctx)
	if err != nil {
		return Node{}, err
	}
	for i, n := range atspiNodes(objs, s.place) {
		if n.Key == key {
			s.last[key] = objs[i]
			return n, nil
		}
	}
	delete(s.last, key)
	return Node{}, screen.Errf(screen.CodeStaleRef, "take a new snapshot", "%s is gone", key)
}

func (s *atspiSource) Press(ctx context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, err := s.known(key)
	if err != nil {
		return err
	}
	if err := s.t.DoAction(ctx, o.Bus, o.Path, 0); err != nil {
		hint := noPosHint
		if s.menu[key] { // a popup item has no reliable coordinates for the pointer
			hint = "use key to navigate the menu"
		}
		return actErr(key, err, hint)
	}
	return nil
}

// errNoClick means that the node has no action that a click triggers.
var errNoClick = errors.New("the object has no click action")

// clickNames are the names, lower case, of the actions that a click triggers:
// GTK names them Click and Activate, Qt Press and Toggle.
var clickNames = []string{"click", "press", "activate", "toggle"}

// clickAction returns the index of the first action in names that a click
// triggers, or -1.
func clickAction(names []string) int {
	return slices.IndexFunc(names, func(n string) bool { return slices.Contains(clickNames, strings.ToLower(n)) })
}

// Click presses the node through its click action, without the pointer. A
// text field and the title of a menu bar are left to the pointer: their
// action does not do what a click does.
func (s *atspiSource) Click(ctx context.Context, key string) error {
	if menuTitle(s, key) {
		return errNoClick
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	o, err := s.known(key)
	if err != nil {
		return err
	}
	if atspiRoles[o.Role] == "textbox" {
		return errNoClick
	}
	names, err := s.t.Actions(ctx, o.Bus, o.Path)
	if err != nil {
		return err
	}
	i := clickAction(names)
	if i < 0 {
		return errNoClick
	}
	return s.t.DoAction(ctx, o.Bus, o.Path, i)
}

// Insert inserts text into the node through EditableText, without focus or keys.
func (s *atspiSource) Insert(ctx context.Context, key, text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, err := s.known(key)
	if err != nil {
		return err
	}
	if err := s.t.InsertText(ctx, o.Bus, o.Path, text); err != nil {
		return actErr(key, err, "the element takes no text; click it and use key")
	}
	return nil
}

func (s *atspiSource) Close() error {
	if s.closer == nil {
		return nil
	}
	return s.closer()
}

// dialA11y asks the session bus for the a11y bus address and connects to it.
func dialA11y(ctx context.Context) (*dbus.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	sess, err := dbus.SessionBusPrivate(dbus.WithContext(ctx))
	if err != nil {
		return nil, err
	}
	defer sess.Close()
	if err := sess.Auth(nil); err != nil {
		return nil, err
	}
	if err := sess.Hello(); err != nil {
		return nil, err
	}
	var addr string
	if err := sess.Object("org.a11y.Bus", "/org/a11y/bus").CallWithContext(ctx, "org.a11y.Bus.GetAddress", 0).Store(&addr); err != nil {
		return nil, err
	}
	// No WithContext here: it would close the connection when ctx ends.
	// Connect does Auth and Hello itself.
	return dbus.Connect(addr)
}

// AT-SPI constants, from /usr/include/at-spi-2.0/atspi/atspi-constants.h
// (at-spi2-core 2.60.6): AtspiStateType, AtspiCoordType, AtspiScrollType.
const (
	coordWindow    = 1
	scrollAnywhere = 6
	maxObjects     = 5000
	callTimeout    = 2 * time.Second
	maxText        = 200 // characters read from a Text node
	relLabelledBy  = 2   // AtspiRelationType
)

// valueRoles have a Value interface worth reading; textRoles have a Text
// interface worth reading. A password text is never read.
var (
	valueRoles = []string{"slider", "spin button", "scroll bar", "progress bar", "level bar", "dial"}
	textRoles  = []string{"entry", "text", "spin button"}
)

var stateBits = []struct {
	bit  uint
	nick string
}{
	{4, "checked"}, {7, "editable"}, {8, "enabled"}, {10, "expanded"}, {12, "focused"},
	{23, "selected"}, {24, "sensitive"}, {25, "showing"}, {33, "required"}, {36, "invalid-entry"},
}

// dbusTree walks the real a11y bus.
type dbusTree struct {
	conn *dbus.Conn
}

type atspiRef struct {
	Bus  string
	Path dbus.ObjectPath
}

func (d *dbusTree) call(ctx context.Context, bus, path, method string, out any, args ...any) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	c := d.conn.Object(bus, dbus.ObjectPath(path)).CallWithContext(ctx, method, 0, args...)
	if out == nil {
		return c.Err
	}
	return c.Store(out)
}

type atspiApp struct {
	root atspiRef
	pid  int
}

// apps lists the applications on the bus whose PID is in pids. The
// others are skipped before any of their objects is read.
func (d *dbusTree) apps(ctx context.Context, pids []int) ([]atspiApp, error) {
	var kids []atspiRef
	if err := d.call(ctx, "org.a11y.atspi.Registry", "/org/a11y/atspi/accessible/root",
		"org.a11y.atspi.Accessible.GetChildren", &kids); err != nil {
		return nil, err
	}
	var out []atspiApp
	for _, k := range kids {
		var pid uint32
		if d.call(ctx, "org.freedesktop.DBus", "/org/freedesktop/DBus",
			"org.freedesktop.DBus.GetConnectionUnixProcessID", &pid, k.Bus) != nil {
			continue
		}
		if slices.Contains(pids, int(pid)) {
			out = append(out, atspiApp{k, int(pid)})
		}
	}
	return out, nil
}

func (d *dbusTree) Walk(ctx context.Context, pids []int) ([]accessible, error) {
	apps, err := d.apps(ctx, pids)
	if err != nil {
		return nil, err
	}
	var out []accessible
	for _, app := range apps {
		objs, err := walkApp(ctx, app, maxObjects-len(out), walkWorkers, d.read, d.cached(ctx, app))
		if err != nil {
			return nil, err
		}
		out = append(out, objs...)
	}
	return out, nil
}

// walkWorkers bounds the concurrent object reads of one Walk.
const walkWorkers = 8

type readResult struct {
	o    accessible
	kids []atspiRef
	err  error
}

// walkApp lists up to limit showing objects of app in preorder, as a serial
// walk would. It prefetches level by level with up to workers reads at once
// into a cache; the preorder pass takes each object from the cache and reads
// it when it is missing (the prefetch stops at limit reads). pre holds
// objects already read, from the application cache; they are not read again.
func walkApp(ctx context.Context, app atspiApp, limit, workers int,
	read func(context.Context, atspiRef, int) (accessible, []atspiRef, error),
	pre map[atspiRef]readResult) ([]accessible, error) {
	cache := map[atspiRef]readResult{}
	for r, res := range pre {
		cache[r] = res
	}
	seen := map[atspiRef]bool{app.root: true}
	for frontier, reads := []atspiRef{app.root}, 0; len(frontier) > 0 && reads < limit; {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var miss []atspiRef
		for _, r := range frontier {
			if _, ok := cache[r]; !ok {
				miss = append(miss, r)
			}
		}
		miss = miss[:min(len(miss), limit-reads)]
		res := make([]readResult, len(miss))
		var wg sync.WaitGroup
		sem := make(chan struct{}, workers)
		for i, r := range miss {
			wg.Add(1)
			sem <- struct{}{}
			go func() {
				defer func() { <-sem; wg.Done() }()
				res[i].o, res[i].kids, res[i].err = read(ctx, r, app.pid)
			}()
		}
		wg.Wait()
		reads += len(miss)
		for i, r := range miss {
			cache[r] = res[i]
		}
		var next []atspiRef
		for _, r := range frontier {
			res, ok := cache[r]
			if !ok || res.err != nil || !showing(res.o) {
				continue
			}
			for _, k := range res.kids {
				// ponytail: a child on another bus is another process; the PID check covers only this bus.
				if !seen[k] && k.Bus == app.root.Bus {
					seen[k] = true
					next = append(next, k)
				}
			}
		}
		frontier = next
	}
	var out []accessible
	type item struct {
		ref    atspiRef
		parent string
	}
	stack := []item{{app.root, ""}}
	for len(stack) > 0 && len(out) < limit {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		it := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		r, ok := cache[it.ref]
		if !ok {
			r.o, r.kids, r.err = read(ctx, it.ref, app.pid)
		}
		if r.err != nil {
			continue // ponytail: an object that vanished mid-walk is skipped with its subtree.
		}
		if !showing(r.o) {
			continue // its subtree is not showing either
		}
		r.o.Parent = it.parent
		out = append(out, r.o)
		for i := len(r.kids) - 1; i >= 0; i-- {
			if r.kids[i].Bus == app.root.Bus {
				stack = append(stack, item{r.kids[i], string(it.ref.Path)})
			}
		}
	}
	return out, nil
}

// start sends a call without waiting for the answer. The caller waits for
// c.Done and must call cancel afterwards.
func (d *dbusTree) start(ctx context.Context, bus, path, method string, args ...any) (c *dbus.Call, cancel context.CancelFunc) {
	ctx, cancel = context.WithTimeout(ctx, callTimeout)
	return d.conn.Object(bus, dbus.ObjectPath(path)).GoWithContext(ctx, method, 0, make(chan *dbus.Call, 1), args...), cancel
}

// read reads one object and lists its children. It sends the five reads
// together: the application answers them in order, and the bus carries the
// next request while it works on the last.
func (d *dbusTree) read(ctx context.Context, r atspiRef, pid int) (accessible, []atspiRef, error) {
	const acc = "org.a11y.atspi.Accessible"
	bus, path := r.Bus, string(r.Path)
	o := accessible{Bus: bus, Path: path, PID: pid}
	role, c1 := d.start(ctx, bus, path, acc+".GetRoleName")
	props, c2 := d.start(ctx, bus, path, "org.freedesktop.DBus.Properties.GetAll", acc)
	state, c3 := d.start(ctx, bus, path, acc+".GetState")
	ext, c4 := d.start(ctx, bus, path, "org.a11y.atspi.Component.GetExtents", uint32(coordWindow))
	kids, c5 := d.start(ctx, bus, path, acc+".GetChildren")
	defer func() { c1(); c2(); c3(); c4(); c5() }()
	for _, c := range []*dbus.Call{role, props, state, ext, kids} {
		<-c.Done
	}
	if err := role.Store(&o.Role); err != nil {
		return o, nil, err
	}
	var pv map[string]dbus.Variant
	if props.Store(&pv) == nil {
		o.Name, _ = pv["Name"].Value().(string)
		o.Desc, _ = pv["Description"].Value().(string)
	}
	var st []uint32
	if state.Store(&st) != nil {
		o.NoStates = true
	} else {
		o.States = stateNicks(st)
	}
	var e struct{ X, Y, W, H int32 }
	if ext.Store(&e) == nil {
		o.Extents = [4]int{int(e.X), int(e.Y), int(e.W), int(e.H)}
	}
	d.readExtras(ctx, &o)
	var ks []atspiRef
	_ = kids.Store(&ks) // a leaf may not answer
	return o, ks, nil
}

// stateNicks lists the stateBits set in an AT-SPI state set.
func stateNicks(st []uint32) []string {
	var out []string
	for _, b := range stateBits {
		if int(b.bit/32) < len(st) && st[b.bit/32]&(1<<(b.bit%32)) != 0 {
			out = append(out, b.nick)
		}
	}
	return out
}

// cacheItem is one entry of org.a11y.atspi.Cache.GetItems, signature
// ((so)(so)(so)iiassusau) (at-spi2-core 2.60 atk-adaptor, GTK 4).
type cacheItem struct {
	Obj, App, Parent atspiRef
	Index, Count     int32
	Ifaces           []string
	Name             string
	Role             uint32
	Desc             string
	States           []uint32
}

// cached reads the whole object cache of app in one call and turns it into
// read results. It then reads the role, extents and extras of the showing
// objects, up to walkWorkers at once. The role comes from GetRoleName: the
// GTK 4 cache gives some objects another role number. It returns nil when
// the application has no cache or another signature (Qt 5): the walk then
// reads every object.
func (d *dbusTree) cached(ctx context.Context, app atspiApp) map[atspiRef]readResult {
	var items []cacheItem
	if d.call(ctx, app.root.Bus, "/org/a11y/atspi/cache", "org.a11y.atspi.Cache.GetItems", &items) != nil {
		return nil
	}
	pre := cacheResults(items, app)
	var todo []atspiRef
	for r, res := range pre {
		if showing(res.o) {
			todo = append(todo, r)
		}
	}
	done := make([]readResult, len(todo))
	var wg sync.WaitGroup
	sem := make(chan struct{}, walkWorkers)
	for i, r := range todo {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			done[i] = pre[r]
			o := &done[i].o
			role, c1 := d.start(ctx, o.Bus, o.Path, "org.a11y.atspi.Accessible.GetRoleName")
			ext, c2 := d.start(ctx, o.Bus, o.Path, "org.a11y.atspi.Component.GetExtents", uint32(coordWindow))
			defer func() { c1(); c2() }()
			<-role.Done
			<-ext.Done
			if role.Store(&o.Role) != nil {
				done[i].err = role.Err
				return
			}
			var e struct{ X, Y, W, H int32 }
			if ext.Store(&e) == nil {
				o.Extents = [4]int{int(e.X), int(e.Y), int(e.W), int(e.H)}
			}
			d.readExtras(ctx, o)
		}()
	}
	wg.Wait()
	for i, r := range todo {
		if done[i].err != nil {
			delete(pre, r) // the walk reads it again
		} else {
			pre[r] = done[i]
		}
	}
	return pre
}

// cacheResults turns cache items into read results, without role, extents
// and extras. An object whose children the cache does not all hold (a list
// that manages its descendants, an object not yet seen by the bridge) is
// left out: the walk reads it and lists its children itself.
func cacheResults(items []cacheItem, app atspiApp) map[atspiRef]readResult {
	kids := map[atspiRef][]cacheItem{}
	for _, it := range items {
		kids[it.Parent] = append(kids[it.Parent], it)
	}
	pre := map[atspiRef]readResult{}
	for _, it := range items {
		ks := kids[it.Obj]
		if it.Obj.Bus != app.root.Bus || len(ks) != int(it.Count) {
			continue
		}
		slices.SortFunc(ks, func(a, b cacheItem) int { return int(a.Index - b.Index) })
		refs := make([]atspiRef, len(ks))
		complete := true
		for i, k := range ks {
			complete = complete && int(k.Index) == i
			refs[i] = k.Obj
		}
		if !complete {
			continue
		}
		pre[it.Obj] = readResult{o: accessible{
			Bus: it.Obj.Bus, Path: string(it.Obj.Path), PID: app.pid,
			Name: it.Name, Desc: it.Desc, States: stateNicks(it.States),
		}, kids: refs}
	}
	return pre
}

// readExtras adds what only some roles have: the Value interface, the text
// of an entry and the label of an unnamed control. Each read is one bounded
// call, made only for the roles that can answer.
func (d *dbusTree) readExtras(ctx context.Context, o *accessible) {
	if slices.Contains(valueRoles, o.Role) {
		var v map[string]dbus.Variant
		if d.call(ctx, o.Bus, o.Path, "org.freedesktop.DBus.Properties.GetAll", &v, "org.a11y.atspi.Value") == nil {
			cur, ok := v["CurrentValue"].Value().(float64)
			if ok {
				o.Value = strconv.FormatFloat(cur, 'f', -1, 64)
			}
			lo, _ := v["MinimumValue"].Value().(float64)
			if hi, _ := v["MaximumValue"].Value().(float64); ok && hi > lo {
				o.Range = strconv.FormatFloat(lo, 'f', -1, 64) + ".." + strconv.FormatFloat(hi, 'f', -1, 64)
			}
		}
	}
	if o.Value == "" && slices.Contains(textRoles, o.Role) {
		var text string
		if d.call(ctx, o.Bus, o.Path, "org.a11y.atspi.Text.GetText", &text, int32(0), int32(maxText)) == nil {
			o.Value = text
		}
	}
	if o.Name == "" && Interactive(atspiRoles[o.Role]) {
		var rels []struct {
			Type    uint32
			Targets []atspiRef
		}
		if d.call(ctx, o.Bus, o.Path, "org.a11y.atspi.Accessible.GetRelationSet", &rels) != nil {
			return
		}
		for _, r := range rels {
			if r.Type != relLabelledBy {
				continue
			}
			for _, t := range r.Targets {
				var name dbus.Variant
				if d.call(ctx, t.Bus, string(t.Path), "org.freedesktop.DBus.Properties.Get", &name, "org.a11y.atspi.Accessible", "Name") == nil {
					if o.Label, _ = name.Value().(string); o.Label != "" {
						return
					}
				}
			}
		}
	}
}

func (d *dbusTree) Scroll(ctx context.Context, bus, path string) error {
	return d.ok(ctx, bus, path, "org.a11y.atspi.Component.ScrollTo", uint32(scrollAnywhere))
}

func (d *dbusTree) DoAction(ctx context.Context, bus, path string, i int) error {
	return d.ok(ctx, bus, path, "org.a11y.atspi.Action.DoAction", int32(i))
}

// Actions lists the names of the actions of an object. An object without the
// Action interface answers an error.
func (d *dbusTree) Actions(ctx context.Context, bus, path string) ([]string, error) {
	var acts []struct{ Name, Desc, Key string }
	if err := d.call(ctx, bus, path, "org.a11y.atspi.Action.GetActions", &acts); err != nil {
		return nil, err
	}
	names := make([]string, len(acts))
	for i, a := range acts {
		names[i] = a.Name
	}
	return names, nil
}

// InsertText inserts text at the caret. A caret of -1 (unknown) inserts at the end.
func (d *dbusTree) InsertText(ctx context.Context, bus, path, text string) error {
	args, err := insertArgs(text, func(prop string) (int32, error) {
		var v dbus.Variant
		if err := d.call(ctx, bus, path, "org.freedesktop.DBus.Properties.Get", &v, "org.a11y.atspi.Text", prop); err != nil {
			return 0, err
		}
		n, ok := v.Value().(int32)
		if !ok {
			return 0, errRefused
		}
		return n, nil
	})
	if err != nil {
		return err
	}
	return d.ok(ctx, bus, path, "org.a11y.atspi.EditableText.InsertText", args...)
}

// insertArgs returns the arguments of EditableText.InsertText: the caret,
// else the end when the caret is unknown or unreadable, the text, and its
// length in characters. get reads a Text property.
func insertArgs(text string, get func(prop string) (int32, error)) ([]any, error) {
	pos, err := get("CaretOffset")
	if err != nil || pos < 0 {
		if pos, err = get("CharacterCount"); err != nil {
			return nil, err
		}
	}
	return []any{pos, text, int32(utf8.RuneCountInString(text))}, nil
}

// ok calls a method that answers a boolean, and turns false into errRefused.
func (d *dbusTree) ok(ctx context.Context, bus, path, method string, args ...any) error {
	var done bool
	if err := d.call(ctx, bus, path, method, &done, args...); err != nil {
		return err
	}
	if !done {
		return errRefused
	}
	return nil
}

// A11yBusOK reports whether the session bus names the a11y bus and that bus
// accepts a connection.
func A11yBusOK(ctx context.Context) error {
	conn, err := dialA11y(ctx)
	if err != nil {
		return err
	}
	return conn.Close()
}

// EnableA11y turns on the session's accessibility switch
// (org.a11y.Status.IsEnabled), which Firefox and Chrome read when they
// start: without it they show no page tree. It reports whether the switch
// was off.
func EnableA11y(ctx context.Context) (bool, error) {
	sess, err := dbus.ConnectSessionBus(dbus.WithContext(ctx))
	if err != nil {
		return false, err
	}
	defer sess.Close()
	obj := sess.Object("org.a11y.Bus", "/org/a11y/bus")
	v, err := obj.GetProperty("org.a11y.Status.IsEnabled")
	if err != nil {
		return false, err
	}
	if on, _ := v.Value().(bool); on {
		return false, nil
	}
	return true, obj.SetProperty("org.a11y.Status.IsEnabled", dbus.MakeVariant(true))
}
