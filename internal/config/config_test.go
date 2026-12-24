package config

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLoadFileMissingGivesDefaults(t *testing.T) {
	cfg, err := LoadFile(filepath.Join(t.TempDir(), "none.toml"))
	if err != nil || cfg.Loaded || !reflect.DeepEqual(cfg, func() Config { d := Default(); d.Path = cfg.Path; return d }()) {
		t.Fatalf("missing file: err=%v loaded=%v", err, cfg.Loaded)
	}
}

func TestLoadFileOverrides(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte(`
[screen]
width = 1024
height = 640
max_width = 2560
max_height = 1440
max_per_session = 2
mirror = false
notify = false

[workspaces]
mirror = [7, 8]

[mirror]
group = "Screen"
per_workspace = 2

[lifecycle]
safety_timer = "30m"

[cage]
renderer = "Pixman"
`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Loaded || cfg.Path != p {
		t.Errorf("loaded=%v path=%s", cfg.Loaded, cfg.Path)
	}
	want := Default()
	want.Path = p
	want.Loaded = true
	want.DefaultWidth, want.DefaultHeight = 1024, 640
	want.MaxWidth, want.MaxHeight = 2560, 1440
	want.MaxPerSession = 2
	want.MirrorEnabled, want.Notify = false, false
	want.MirrorMin, want.MirrorMax = 7, 8
	want.SafetyTimer = 30 * time.Minute
	want.Renderer = "pixman"
	want.MirrorGroup = "screen"
	want.MirrorPerWorkspace = 2
	if !reflect.DeepEqual(cfg, want) {
		t.Errorf("got  %+v\nwant %+v", cfg, want)
	}
}

func TestApplyRejects(t *testing.T) {
	cases := map[string]string{
		`[screen]` + "\n" + `widht = 10`:               "unknown key",
		`[screen]` + "\n" + `width = 100`:              "below 320x240",
		`[screen]` + "\n" + `max_width = 800`:          "below the default size",
		`[screen]` + "\n" + `max_per_session = -1`:     "negative",
		`[workspaces]` + "\n" + `agent = [11, 99]`:     "unknown key",
		`[workspaces]` + "\n" + `mirror = [5]`:         "expected [min, max]",
		`[workspaces]` + "\n" + `mirror = [0, 9]`:      ">= 1",
		`[workspaces]` + "\n" + `mirror = [9, 6]`:      ">= 1",
		`[mirror]` + "\n" + `fps = 0`:                  "between 1 and 240",
		`[mirror]` + "\n" + `group = "human"`:          "not session, pack or screen",
		`[mirror]` + "\n" + `per_workspace = 0`:        "below 1",
		`[lifecycle]` + "\n" + `safety_timer = "soon"`: "safety_timer",
		`[lifecycle]` + "\n" + `safety_timer = "10s"`:  "below 1m",
		`[cage]` + "\n" + `renderer = "vulkan"`:        "not auto, gles or pixman",
		`screen = 3`:                                   "",
		`tools = "min"`:                                "not all, core or lean",
	}
	for text, want := range cases {
		cfg := Default()
		err := Apply(&cfg, text)
		if err == nil {
			t.Errorf("%q: expected an error", text)
			continue
		}
		if want != "" && !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %q, want it to mention %q", text, err, want)
		}
	}
}

func TestPathHonoursXDG(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/tmp/x")
	if got, want := Path(), filepath.Join("/tmp/x", "offstage", "config.toml"); got != want {
		t.Errorf("Path() = %s, want %s", got, want)
	}
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("AppData", `C:\Users\a\AppData\Roaming`)
	want := filepath.Join(".config", "offstage", "config.toml")
	if runtime.GOOS == "windows" {
		want = filepath.Join(`C:\Users\a\AppData\Roaming`, "offstage", "config.toml")
	}
	if got := Path(); !strings.HasSuffix(got, want) {
		t.Errorf("Path() = %s, want it to end with %s", got, want)
	}
}

func TestTemplateIsTheDefaults(t *testing.T) {
	cfg := Default()
	if err := Apply(&cfg, Template); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg, Default()) {
		t.Errorf("the template changes a default:\ngot  %+v\nwant %+v", cfg, Default())
	}
}

func TestWriteDefault(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	path, written, err := WriteDefault()
	if err != nil || !written || path != Path() {
		t.Fatalf("first write: path=%s written=%v err=%v", path, written, err)
	}
	if err := os.WriteFile(path, []byte("[screen]\nwidth = 1024\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, written, err := WriteDefault(); err != nil || written {
		t.Fatalf("second write: written=%v err=%v", written, err)
	}
	cfg, err := LoadFile(path)
	if err != nil || cfg.DefaultWidth != 1024 {
		t.Errorf("the existing file was touched: width=%d err=%v", cfg.DefaultWidth, err)
	}
}

func TestRecordAndBrowserKeys(t *testing.T) {
	cfg := Default()
	if cfg.RecordDir != "~/Videos/agent" || cfg.RecordMax != 30*time.Minute || cfg.RecordFPS != 30 {
		t.Fatalf("defaults: %+v", cfg)
	}
	err := Apply(&cfg, "[record]\ndir = \"/tmp/rec\"\nmax = \"5m\"\nfps = 5\n[browser]\ncommand = \"chromium\"\nport = 9333\n")
	if err != nil || cfg.RecordDir != "/tmp/rec" || cfg.RecordMax != 5*time.Minute || cfg.RecordFPS != 5 || cfg.BrowserCommand != "chromium" {
		t.Fatalf("overrides: %v %+v", err, cfg)
	}
	if d := Default(); d.Lighthouse != "13.5.0" {
		t.Errorf("lighthouse default %q", d.Lighthouse)
	}
	lc := Default()
	if err := Apply(&lc, "[browser]\nlighthouse = \"13.6.1\"\n"); err != nil || lc.Lighthouse != "13.6.1" {
		t.Errorf("lighthouse override: %v %q", err, lc.Lighthouse)
	}
	for _, bad := range []string{"[record]\nfps = 0", "[record]\ncrop = \"tabs\"", "[record]\nidle = \"-1s\"", "[record]\nfps = 61", "[record]\nmax = \"0s\"", "[browser]\nport = \"x\"", "[browser]\nlighthouse = \"\"", "[browser]\nlighthouse = \"--yes x\"", "[browser]\nlighthouse = \"1@2\""} {
		c := Default()
		if Apply(&c, bad) == nil {
			t.Errorf("%q: want an error", bad)
		}
	}
}

func TestExpandHome(t *testing.T) {
	t.Setenv("HOME", "/home/x")
	t.Setenv("USERPROFILE", "/home/x") // the home directory on Windows
	if got, want := ExpandHome("~/Videos/agent"), filepath.Join("/home/x", "Videos", "agent"); got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	if got := ExpandHome("/abs"); got != "/abs" {
		t.Errorf("got %s", got)
	}
}

func TestVerifyDefaultAndOverride(t *testing.T) {
	if !Default().Verify {
		t.Fatal("verify defaults to on when the 150 ms gate passes")
	}
	cfg := Default()
	if err := Apply(&cfg, "[verify]\nenabled = false\n"); err != nil || cfg.Verify {
		t.Fatalf("verify.enabled = false: err %v, verify %v", err, cfg.Verify)
	}
}

func TestGuardDefaults(t *testing.T) {
	g := Default().Guard
	if g.Enabled != "desktop" || len(g.Apps) != 0 {
		t.Errorf("enabled=%q apps=%v", g.Enabled, g.Apps)
	}
	for _, k := range []string{"delete", "remove", "erase", "format", "uninstall", "close all", "quit", "shut down"} {
		if !slices.Contains(g.Keywords, k) {
			t.Errorf("keyword %q missing from %v", k, g.Keywords)
		}
	}
	if want := []string{"Ctrl+W", "Ctrl+Q", "Alt+F4"}; !slices.Equal(g.Combos, want) {
		t.Errorf("combos = %v, want %v", g.Combos, want)
	}
}

func TestGuardOverrides(t *testing.T) {
	cfg := Default()
	err := Apply(&cfg, `
[guard]
enabled = "All"
apps = ["firefox"]
keywords = ["wipe"]
combos = ["Ctrl+Shift+Q"]
`)
	if err != nil {
		t.Fatal(err)
	}
	want := Guard{Enabled: "all", Apps: []string{"firefox"}, Keywords: []string{"wipe"}, Combos: []string{"Ctrl+Shift+Q"}}
	if !reflect.DeepEqual(cfg.Guard, want) {
		t.Errorf("got %+v, want %+v", cfg.Guard, want)
	}
}

func TestGuardRejects(t *testing.T) {
	for text, want := range map[string]string{
		"[guard]\nenabled = \"sometimes\"": "not desktop, all or off",
		"[guard]\ncombos = [\"\"]":         "empty",
		"[guard]\nkeywords = [\" \"]":      "empty",
		"[guard]\nmode = 1":                "unknown key",
	} {
		cfg := Default()
		if err := Apply(&cfg, text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want %q", text, err, want)
		}
	}
}

func TestToolsProfile(t *testing.T) {
	if got := Default().Tools; got != "core" {
		t.Errorf("default tools = %q, want core", got)
	}
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	path := filepath.Join(dir, "offstage", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("tools = \"all\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OFFSTAGE_TOOLS", "")
	if cfg, err := Load(); err != nil || cfg.Tools != "all" {
		t.Errorf("file: tools = %q, err = %v", cfg.Tools, err)
	}
	t.Setenv("OFFSTAGE_TOOLS", "CORE")
	if cfg, err := Load(); err != nil || cfg.Tools != "core" {
		t.Errorf("env wins: tools = %q, err = %v", cfg.Tools, err)
	}
	t.Setenv("OFFSTAGE_TOOLS", "min")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "not all, core or lean") {
		t.Errorf("bad env: err = %v", err)
	}
}

func TestOldReportConfigDoesNotOptIn(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.toml")
	old := "[report]\nurl = \"https://beta.mrwick.dev\"\nconfirm = false\nscreenshots = true\nagent_rule = true\n"
	if err := os.WriteFile(p, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if r := cfg.Report; r.Diagnostics || r.Images || r.Logs || r.RuleOn() {
		t.Errorf("an old config opted in: %+v", r)
	}
	if d := Default().Report; d.Diagnostics || d.Images || d.Logs || d.RuleOn() {
		t.Errorf("defaults opt in: %+v", d)
	}
	if !cfg.Report.Ping || !Default().Report.Ping {
		t.Errorf("the beta ping is off by default: %+v", cfg.Report)
	}
	if err := os.WriteFile(p, []byte("[report]\nping = false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if cfg, err := LoadFile(p); err != nil || cfg.Report.Ping {
		t.Errorf("ping = false: %+v %v", cfg.Report, err)
	}
	if err := os.WriteFile(p, []byte("[report]\ndiagnostics = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if cfg, _ := LoadFile(p); !cfg.Report.RuleOn() || cfg.Report.Images {
		t.Errorf("opt in: %+v", cfg.Report)
	}
}
