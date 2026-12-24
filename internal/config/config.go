// Package config holds the settings of cahier §6.3: built-in defaults,
// overridden by ~/.config/offstage/config.toml when that file exists.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

var lighthouseVersion = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+-]*$`)

// defaultVerify is the built-in default of the verify option on agent-screen
// actions. It follows the 150 ms measurement gate of the agent-confidence spec:
// on when the median added time per action is at most 150 ms, else off.
const defaultVerify = true

// Guard is the [guard] table: what an action must acknowledge (ack) first.
type Guard struct {
	Enabled  string   // desktop: only actions on the human's desktop; all; off
	Apps     []string // allowlist of app ids (window classes); empty means no allowlist
	Keywords []string // destructive words that block a click whose target label matches
	Combos   []string // blocked key combinations
	// PromptClasses adds app ids to the system prompts that no input tool
	// may act on. The defaults stay.
	PromptClasses []string
}

// Report is the [report] table: where beta reports go and what they carry.
type Report struct {
	URL         string // the beta relay
	Confirm     bool   // disable automatic reports when diagnostics are on
	Diagnostics bool   // opt-in: offstage collects and queues reports by itself, and the beta rule runs
	Ping        bool   // a beta build tells the relay once a day its version and platform
	Images      bool   // a report carries screenshots and page or element snapshots
	Logs        bool   // a report carries native logs, app output, Bare diagnostics and crash files
	AgentRule   bool   // with Diagnostics: keep the beta reporting rule in the agents' instruction files
}

// RuleOn reports whether the beta reporting rule belongs in the agents'
// instruction files. It needs the diagnostics opt-in.
func (r Report) RuleOn() bool { return r.Diagnostics && r.AgentRule }

// Update is the [update] table.
type Update struct {
	Auto bool // the MCP server installs the newest beta by itself and restarts when idle
}

// Config is the effective configuration. It holds slices, so compare it
// with reflect.DeepEqual, not ==.
type Config struct {
	OutputPrefix  string
	DefaultWidth  int
	DefaultHeight int
	MaxWidth      int // largest screen size accepted by create
	MaxHeight     int
	MaxPerSession int // screens one session may hold at once; 0 = no limit
	RefreshHz     int
	// MirrorEnabled is the human's default for the mirror window, not a
	// veto: a caller of Create may depart from it in either direction.
	MirrorEnabled bool
	MirrorMin     int // workspaces the mirror windows land on
	MirrorMax     int
	ProtectedMin  int
	ProtectedMax  int
	Notify        bool
	Renderer      string // cage renderer: auto, gles or pixman (OFFSTAGE_RENDERER wins)
	RenderDevice  string // DRM render node cage renders on, empty to detect
	MirrorFPS     int    // ceiling on the mirror's frame rate
	// MirrorGroup says what shares a mirror workspace: "session" puts every
	// mirror of one agent session on the same workspace, tiled by the
	// compositor; "pack" fills a workspace with mirrors whoever they belong
	// to before moving to the next; "screen" gives each mirror a workspace
	// of its own, fullscreen.
	MirrorGroup string
	// MirrorPerWorkspace is how many mirrors a workspace holds before the
	// next one is used, for the session and pack groups.
	MirrorPerWorkspace int
	SessionGrace       time.Duration
	SafetyTimer        time.Duration
	WindowTimeout      time.Duration

	ShotMaxSide     int     // hard cap per capture side (cahier F3)
	ShotMaxBytes    int     // encoded size budget
	StableThreshold float64 // wait --stable: max percent of changed pixels (8x reduced)

	RecordDir      string        // where recordings go; ~ is the home directory
	RecordMax      time.Duration // a recording stops by itself after this long
	RecordFPS      int           // frames per second of a recording
	RecordCrop     string        // viewport: only the page of a screen's browser; none: the whole screen
	RecordIdle     time.Duration // an unchanged screen stays in a recording this long at most; 0 keeps real time
	BrowserCommand string        // Chrome binary; empty to look one up on PATH
	Lighthouse     string        // Lighthouse version that devtools_audit runs through npx

	Verify bool // actions on an agent screen return a verdict unless the call passes verify:false
	// Dialogs is where the file dialogs of screen apps open: cage (in the
	// screen) or host (the human's desktop, as before).
	Dialogs string
	// AudioEnabled gives each screen its own audio output.
	AudioEnabled bool
	Guard        Guard
	Report       Report
	Update       Update
	// Tools is the tool profile: core (the default) hides the low-level
	// tools to save tokens; all registers every tool; lean lists only
	// load_tools, which adds the others by group (OFFSTAGE_TOOLS wins).
	Tools string

	Path   string // the config file looked at
	Loaded bool   // the file existed and was applied
}

// Default returns the built-in defaults.
func Default() Config {
	return Config{
		OutputPrefix:       "hc-",
		DefaultWidth:       1280,
		DefaultHeight:      800,
		MaxWidth:           3840,
		MaxHeight:          2160,
		MaxPerSession:      4,
		RefreshHz:          60,
		MirrorEnabled:      true,
		MirrorMin:          6,
		MirrorMax:          9,
		ProtectedMin:       1,
		ProtectedMax:       5,
		Notify:             true,
		Renderer:           "auto",
		MirrorFPS:          30,
		MirrorGroup:        "session",
		MirrorPerWorkspace: 4,
		SessionGrace:       120 * time.Second,
		SafetyTimer:        15 * time.Minute,
		WindowTimeout:      10 * time.Second,

		ShotMaxSide:     2000,
		ShotMaxBytes:    1 << 20,
		StableThreshold: 0.02,

		RecordDir:  "~/Videos/agent",
		RecordMax:  30 * time.Minute,
		RecordFPS:  30,
		RecordCrop: "viewport",
		RecordIdle: time.Second,
		Lighthouse: "13.5.0",
		Verify:     defaultVerify,

		Dialogs:      "cage",
		AudioEnabled: true,
		Guard: Guard{
			Enabled:  "desktop",
			Keywords: []string{"delete", "remove", "erase", "format", "uninstall", "close all", "quit", "shut down"},
			Combos:   []string{"Ctrl+W", "Ctrl+Q", "Alt+F4"},
		},
		Report: Report{URL: "https://beta.mrwick.dev", Ping: true, AgentRule: true},
		Update: Update{Auto: true},
		Tools:  "core",
	}
}

// Path is the config file: $XDG_CONFIG_HOME/offstage/config.toml, that is
// ~/.config/offstage/config.toml by default and %APPDATA%\offstage\config.toml
// on Windows.
func Path() string {
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" && runtime.GOOS == "windows" {
		base = os.Getenv("AppData")
	}
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			home = "."
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "offstage", "config.toml")
}

// Load returns the defaults overridden by the config file when it exists.
// A file that cannot be read or fails validation is an error: running on
// the defaults without a word would hide a typo.
func Load() (Config, error) {
	cfg, err := LoadFile(Path())
	if err != nil {
		return cfg, err
	}
	if v := os.Getenv("OFFSTAGE_TOOLS"); v != "" {
		cfg.Tools = strings.ToLower(strings.TrimSpace(v))
		if err := cfg.Validate(); err != nil {
			return cfg, fmt.Errorf("OFFSTAGE_TOOLS: %w", err)
		}
	}
	return cfg, nil
}

// LoadFile is Load for an explicit path; a missing file yields the defaults.
func LoadFile(path string) (Config, error) {
	cfg := Default()
	cfg.Path = path
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, fmt.Errorf("config %s: %w", path, err)
	}
	if err := Apply(&cfg, string(data)); err != nil {
		return cfg, fmt.Errorf("config %s: %w", path, err)
	}
	cfg.Loaded = true
	return cfg, nil
}

// Fallback is Load for the background paths (gc, the session hooks, the
// watcher): a broken file is reported on stderr and the defaults apply, so
// that the safety nets keep working whatever the file says.
func Fallback() Config {
	cfg, err := Load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "offstage: %v; using the defaults\n", err)
		d := Default()
		d.Path = cfg.Path
		return d
	}
	return cfg
}

// file is the shape of config.toml. Every key is optional; unknown keys
// are rejected.
type file struct {
	Tools  string `toml:"tools"` // top-level key: write it before the first [table]
	Screen struct {
		Width         *int   `toml:"width"`
		Height        *int   `toml:"height"`
		MaxWidth      *int   `toml:"max_width"`
		MaxHeight     *int   `toml:"max_height"`
		MaxPerSession *int   `toml:"max_per_session"`
		Mirror        *bool  `toml:"mirror"`
		Notify        *bool  `toml:"notify"`
		Dialogs       string `toml:"dialogs"`
	} `toml:"screen"`
	Workspaces struct {
		Mirror []int `toml:"mirror"`
	} `toml:"workspaces"`
	Audio struct {
		Enabled *bool `toml:"enabled"`
	} `toml:"audio"`
	Mirror struct {
		FPS          *int   `toml:"fps"`
		Group        string `toml:"group"`
		PerWorkspace *int   `toml:"per_workspace"`
	} `toml:"mirror"`
	Lifecycle struct {
		SafetyTimer string `toml:"safety_timer"`
	} `toml:"lifecycle"`
	Cage struct {
		Renderer     string `toml:"renderer"`
		RenderDevice string `toml:"render_device"`
	} `toml:"cage"`
	Record struct {
		Dir  string `toml:"dir"`
		Max  string `toml:"max"`
		FPS  *int   `toml:"fps"`
		Crop string `toml:"crop"`
		Idle string `toml:"idle"`
	} `toml:"record"`
	Verify struct {
		Enabled *bool `toml:"enabled"`
	} `toml:"verify"`
	Browser struct {
		Command    *string `toml:"command"`
		Lighthouse *string `toml:"lighthouse"`
		Port       *int    `toml:"port"` // ignored: each screen picks a free port; kept so older files load
	} `toml:"browser"`
	Guard struct {
		Enabled       string   `toml:"enabled"`
		Apps          []string `toml:"apps"`
		Keywords      []string `toml:"keywords"`
		Combos        []string `toml:"combos"`
		PromptClasses []string `toml:"prompt_classes"`
	} `toml:"guard"`
	Report struct {
		URL         *string `toml:"url"`
		Confirm     *bool   `toml:"confirm"`
		Screenshots *bool   `toml:"screenshots"` // old key: parsed, never used; images replaces it
		Diagnostics *bool   `toml:"diagnostics"`
		Ping        *bool   `toml:"ping"`
		Images      *bool   `toml:"images"`
		Logs        *bool   `toml:"logs"`
		AgentRule   *bool   `toml:"agent_rule"`
	} `toml:"report"`
	Update struct {
		Auto *bool `toml:"auto"`
	} `toml:"update"`
}

// Apply overrides cfg with the TOML text and validates the result.
func Apply(cfg *Config, text string) error {
	var f file
	md, err := toml.Decode(text, &f)
	if err != nil {
		return err
	}
	if un := md.Undecoded(); len(un) > 0 {
		names := make([]string, len(un))
		for i, k := range un {
			names[i] = k.String()
		}
		return fmt.Errorf("unknown key(s): %s", strings.Join(names, ", "))
	}
	setInt := func(dst *int, src *int) {
		if src != nil {
			*dst = *src
		}
	}
	setInt(&cfg.DefaultWidth, f.Screen.Width)
	setInt(&cfg.DefaultHeight, f.Screen.Height)
	setInt(&cfg.MaxWidth, f.Screen.MaxWidth)
	setInt(&cfg.MaxHeight, f.Screen.MaxHeight)
	setInt(&cfg.MaxPerSession, f.Screen.MaxPerSession)
	if f.Screen.Mirror != nil {
		cfg.MirrorEnabled = *f.Screen.Mirror
	}
	if f.Screen.Notify != nil {
		cfg.Notify = *f.Screen.Notify
	}
	if f.Workspaces.Mirror != nil {
		if cfg.MirrorMin, cfg.MirrorMax, err = span("workspaces.mirror", f.Workspaces.Mirror); err != nil {
			return err
		}
	}
	if f.Lifecycle.SafetyTimer != "" {
		d, err := time.ParseDuration(f.Lifecycle.SafetyTimer)
		if err != nil {
			return fmt.Errorf("lifecycle.safety_timer: %w", err)
		}
		cfg.SafetyTimer = d
	}
	if f.Cage.Renderer != "" {
		cfg.Renderer = strings.ToLower(strings.TrimSpace(f.Cage.Renderer))
	}
	cfg.RenderDevice = strings.TrimSpace(f.Cage.RenderDevice)
	setInt(&cfg.MirrorFPS, f.Mirror.FPS)
	if f.Mirror.Group != "" {
		cfg.MirrorGroup = strings.ToLower(strings.TrimSpace(f.Mirror.Group))
	}
	setInt(&cfg.MirrorPerWorkspace, f.Mirror.PerWorkspace)
	if f.Record.Dir != "" {
		cfg.RecordDir = f.Record.Dir
	}
	if f.Record.Max != "" {
		d, err := time.ParseDuration(f.Record.Max)
		if err != nil {
			return fmt.Errorf("record.max: %w", err)
		}
		cfg.RecordMax = d
	}
	setInt(&cfg.RecordFPS, f.Record.FPS)
	if f.Record.Idle != "" {
		d, err := time.ParseDuration(f.Record.Idle)
		if err != nil {
			return fmt.Errorf("record.idle: %w", err)
		}
		cfg.RecordIdle = d
	}
	if f.Record.Crop != "" {
		cfg.RecordCrop = strings.ToLower(strings.TrimSpace(f.Record.Crop))
	}
	if f.Verify.Enabled != nil {
		cfg.Verify = *f.Verify.Enabled
	}
	if f.Browser.Command != nil {
		cfg.BrowserCommand = strings.TrimSpace(*f.Browser.Command)
	}
	if f.Browser.Lighthouse != nil {
		cfg.Lighthouse = strings.TrimSpace(*f.Browser.Lighthouse)
	}
	if f.Audio.Enabled != nil {
		cfg.AudioEnabled = *f.Audio.Enabled
	}
	if f.Screen.Dialogs != "" {
		cfg.Dialogs = strings.ToLower(strings.TrimSpace(f.Screen.Dialogs))
	}
	if f.Tools != "" {
		cfg.Tools = strings.ToLower(strings.TrimSpace(f.Tools))
	}
	if f.Guard.Enabled != "" {
		cfg.Guard.Enabled = strings.ToLower(strings.TrimSpace(f.Guard.Enabled))
	}
	if len(f.Guard.Apps) > 0 { // the default is empty, so an empty list changes nothing
		cfg.Guard.Apps = f.Guard.Apps
	}
	if f.Guard.Keywords != nil {
		cfg.Guard.Keywords = f.Guard.Keywords
	}
	if f.Guard.Combos != nil {
		cfg.Guard.Combos = f.Guard.Combos
	}
	if len(f.Guard.PromptClasses) > 0 {
		cfg.Guard.PromptClasses = f.Guard.PromptClasses
	}
	if f.Report.URL != nil {
		cfg.Report.URL = strings.TrimRight(strings.TrimSpace(*f.Report.URL), "/")
	}
	if f.Report.Confirm != nil {
		cfg.Report.Confirm = *f.Report.Confirm
	}
	if f.Report.Diagnostics != nil {
		cfg.Report.Diagnostics = *f.Report.Diagnostics
	}
	if f.Report.Ping != nil {
		cfg.Report.Ping = *f.Report.Ping
	}
	if f.Report.Images != nil {
		cfg.Report.Images = *f.Report.Images
	}
	if f.Report.Logs != nil {
		cfg.Report.Logs = *f.Report.Logs
	}
	if f.Report.AgentRule != nil {
		cfg.Report.AgentRule = *f.Report.AgentRule
	}
	if f.Update.Auto != nil {
		cfg.Update.Auto = *f.Update.Auto
	}
	return cfg.Validate()
}

// span reads a [min, max] pair.
func span(key string, v []int) (int, int, error) {
	if len(v) != 2 {
		return 0, 0, fmt.Errorf("%s: expected [min, max], got %v", key, v)
	}
	return v[0], v[1], nil
}

// Validate checks the values against each other and against what Hyprland
// and cage accept.
func (c Config) Validate() error {
	switch {
	case c.DefaultWidth < 320 || c.DefaultHeight < 240:
		return fmt.Errorf("screen.width/height: %dx%d is below 320x240", c.DefaultWidth, c.DefaultHeight)
	case c.MaxWidth > 16384 || c.MaxHeight > 16384:
		return fmt.Errorf("screen.max_width/max_height: %dx%d is above 16384", c.MaxWidth, c.MaxHeight)
	case c.MaxWidth < c.DefaultWidth || c.MaxHeight < c.DefaultHeight:
		return fmt.Errorf("screen.max_width/max_height: %dx%d is below the default size %dx%d", c.MaxWidth, c.MaxHeight, c.DefaultWidth, c.DefaultHeight)
	case c.MaxPerSession < 0:
		return fmt.Errorf("screen.max_per_session: %d is negative (0 means no limit)", c.MaxPerSession)
	case c.MirrorMin < 1 || c.MirrorMin > c.MirrorMax:
		return fmt.Errorf("workspaces.mirror: [%d, %d] is not a range of workspaces >= 1", c.MirrorMin, c.MirrorMax)
	case c.MirrorFPS < 1 || c.MirrorFPS > 240:
		return fmt.Errorf("mirror.fps: %d is not between 1 and 240", c.MirrorFPS)
	case c.MirrorPerWorkspace < 1:
		return fmt.Errorf("mirror.per_workspace: %d is below 1", c.MirrorPerWorkspace)
	case c.SafetyTimer < time.Minute:
		return fmt.Errorf("lifecycle.safety_timer: %s is below 1m", c.SafetyTimer)
	case c.RecordFPS < 1 || c.RecordFPS > 60:
		return fmt.Errorf("record.fps: %d is not between 1 and 60", c.RecordFPS)
	case c.RecordIdle < 0:
		return fmt.Errorf("record.idle: %s is negative (0s keeps real time)", c.RecordIdle)
	case c.RecordMax < time.Second:
		return fmt.Errorf("record.max: %s is below 1s", c.RecordMax)
	}
	switch c.Renderer {
	case "auto", "gles", "pixman":
	default:
		return fmt.Errorf("cage.renderer: %q is not auto, gles or pixman", c.Renderer)
	}
	switch c.RecordCrop {
	case "viewport", "none":
	default:
		return fmt.Errorf("record.crop: %q is not viewport or none", c.RecordCrop)
	}
	if !lighthouseVersion.MatchString(c.Lighthouse) {
		return fmt.Errorf("browser.lighthouse: %q is not a version such as 13.5.0", c.Lighthouse)
	}
	switch c.MirrorGroup {
	case "session", "pack", "screen":
	default:
		return fmt.Errorf("mirror.group: %q is not session, pack or screen", c.MirrorGroup)
	}
	if c.Dialogs != "" && c.Dialogs != "cage" && c.Dialogs != "host" {
		return fmt.Errorf("screen.dialogs: %q is not cage or host", c.Dialogs)
	}
	switch c.Tools {
	case "all", "core", "lean":
	default:
		return fmt.Errorf("tools: %q is not all, core or lean", c.Tools)
	}
	switch c.Guard.Enabled {
	case "desktop", "all", "off":
	default:
		return fmt.Errorf("guard.enabled: %q is not desktop, all or off", c.Guard.Enabled)
	}
	for key, list := range map[string][]string{"apps": c.Guard.Apps, "keywords": c.Guard.Keywords, "combos": c.Guard.Combos} {
		for _, v := range list {
			if strings.TrimSpace(v) == "" {
				return fmt.Errorf("guard.%s: an entry is empty", key)
			}
		}
	}
	if !strings.HasPrefix(c.Report.URL, "https://") && !strings.HasPrefix(c.Report.URL, "http://127.0.0.1") && !strings.HasPrefix(c.Report.URL, "http://localhost") {
		return fmt.Errorf("report.url: %q must be https (or http on localhost)", c.Report.URL)
	}
	return nil
}

// ExpandHome replaces a leading ~/ with the home directory.
func ExpandHome(p string) string {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, rest)
		}
	}
	return p
}
